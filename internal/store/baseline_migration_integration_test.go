package store

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pressly/goose/v3"
)

func TestFinalBaselineUsesOnlyTurnAttemptExecutionSchema(t *testing.T) {
	s := requirePostgresIntegration(t)
	ctx := context.Background()

	var cardTurns, turnAttempts, triggers, agentRuns *string
	if err := s.pool.QueryRow(ctx, `
		SELECT
			to_regclass('card_turns')::text,
			to_regclass('turn_attempts')::text,
			to_regclass('triggers')::text,
			to_regclass('agent_runs')::text
	`).Scan(&cardTurns, &turnAttempts, &triggers, &agentRuns); err != nil {
		t.Fatal(err)
	}
	if cardTurns == nil || *cardTurns != "card_turns" {
		t.Fatalf("card_turns missing: %v", cardTurns)
	}
	if turnAttempts == nil || *turnAttempts != "turn_attempts" {
		t.Fatalf("turn_attempts missing: %v", turnAttempts)
	}
	if triggers != nil || agentRuns != nil {
		t.Fatalf("legacy execution tables still exist: triggers=%v agent_runs=%v", triggers, agentRuns)
	}

	var legacyRunColumnCount int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*)
		FROM information_schema.columns
		WHERE table_schema=current_schema()
		  AND table_name='events'
		  AND column_name='run_id'
	`).Scan(&legacyRunColumnCount); err != nil {
		t.Fatal(err)
	}
	if legacyRunColumnCount != 0 {
		t.Fatalf("events.run_id still exists")
	}
	var attemptColumnCount int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*)
		FROM information_schema.columns
		WHERE table_schema=current_schema()
		  AND table_name='events'
		  AND column_name='attempt_id'
	`).Scan(&attemptColumnCount); err != nil {
		t.Fatal(err)
	}
	if attemptColumnCount != 1 {
		t.Fatalf("events.attempt_id count=%d want 1", attemptColumnCount)
	}

	var resultColumnCount int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.columns
		WHERE table_schema=current_schema() AND table_name='turn_attempts'
		  AND column_name='result_summary'
	`).Scan(&resultColumnCount); err != nil {
		t.Fatal(err)
	}
	if resultColumnCount != 0 {
		t.Fatal("turn_attempts still stores a duplicate reply summary")
	}

	var migrationVersion int64
	if err := s.pool.QueryRow(ctx, `
		SELECT version_id
		FROM goose_db_version
		WHERE is_applied
		ORDER BY id DESC
		LIMIT 1
	`).Scan(&migrationVersion); err != nil {
		t.Fatal(err)
	}
	if want := latestPostgresMigrationVersion(t); migrationVersion != want {
		t.Fatalf("migration version=%d want %d", migrationVersion, want)
	}
}

// latestPostgresMigrationVersion 从迁移目录读出实际最新版本号。
// 硬编码版本号会让每次新增迁移都变成一次无关的测试失败，这里直接对齐目录内容。
func latestPostgresMigrationVersion(t *testing.T) int64 {
	t.Helper()
	_, filename, _, _ := runtime.Caller(0)
	dir := filepath.Join(filepath.Dir(filename), "..", "..", "db", "migrations", "postgres")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read migrations dir: %v", err)
	}
	var latest int64
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		prefix, _, ok := strings.Cut(entry.Name(), "_")
		if !ok {
			continue
		}
		version, err := strconv.ParseInt(prefix, 10, 64)
		if err != nil {
			continue
		}
		if version > latest {
			latest = version
		}
	}
	if latest == 0 {
		t.Fatalf("no numbered migrations found in %s", dir)
	}
	return latest
}

func TestMigration000057CardBuiltInAgentEnabledUpDownUp(t *testing.T) {
	s := requirePostgresIntegration(t)
	ctx := context.Background()

	schema := "mig57_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quotedSchema := pgx.Identifier{schema}.Sanitize()
	if _, err := s.pool.Exec(ctx, "CREATE SCHEMA "+quotedSchema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), "DROP SCHEMA "+quotedSchema+" CASCADE")
	})

	sqlDB := openPostgresMigrationDB(t, schema)

	_, filename, _, _ := runtime.Caller(0)
	migrations := filepath.Join(filepath.Dir(filename), "..", "..", "db", "migrations", "postgres")
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err := goose.Up(sqlDB, migrations); err != nil {
		t.Fatalf("initial goose up: %v", err)
	}
	if err := goose.DownTo(sqlDB, migrations, 56); err != nil {
		t.Fatalf("goose down-to 56: %v", err)
	}
	var colCount int
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT count(*)
		FROM information_schema.columns
		WHERE table_schema = $1
		  AND table_name = 'cards'
		  AND column_name = 'builtin_agent_enabled'
	`, schema).Scan(&colCount); err != nil {
		t.Fatal(err)
	}
	if colCount != 0 {
		t.Fatalf("cards.builtin_agent_enabled column still exists after down-to 56: count=%d", colCount)
	}
	if err := goose.Up(sqlDB, migrations); err != nil {
		t.Fatalf("goose re-up to 57: %v", err)
	}
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT count(*)
		FROM information_schema.columns
		WHERE table_schema = $1
		  AND table_name = 'cards'
		  AND column_name = 'builtin_agent_enabled'
	`, schema).Scan(&colCount); err != nil {
		t.Fatal(err)
	}
	if colCount != 1 {
		t.Fatalf("cards.builtin_agent_enabled column missing after re-up to 57: count=%d", colCount)
	}
}

func TestMigration000056BuiltInAgentEnabledUpDownUp(t *testing.T) {
	s := requirePostgresIntegration(t)
	ctx := context.Background()

	schema := "mig56_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quotedSchema := pgx.Identifier{schema}.Sanitize()
	if _, err := s.pool.Exec(ctx, "CREATE SCHEMA "+quotedSchema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), "DROP SCHEMA "+quotedSchema+" CASCADE")
	})

	sqlDB := openPostgresMigrationDB(t, schema)

	_, filename, _, _ := runtime.Caller(0)
	migrations := filepath.Join(filepath.Dir(filename), "..", "..", "db", "migrations", "postgres")
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err := goose.Up(sqlDB, migrations); err != nil {
		t.Fatalf("initial goose up: %v", err)
	}
	if err := goose.DownTo(sqlDB, migrations, 55); err != nil {
		t.Fatalf("goose down-to 55: %v", err)
	}
	var colCount int
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT count(*)
		FROM information_schema.columns
		WHERE table_schema = $1
		  AND table_name = 'workspace_agent_settings'
		  AND column_name = 'builtin_agent_enabled'
	`, schema).Scan(&colCount); err != nil {
		t.Fatal(err)
	}
	if colCount != 0 {
		t.Fatalf("builtin_agent_enabled column still exists after down-to 55: count=%d", colCount)
	}
	if err := goose.Up(sqlDB, migrations); err != nil {
		t.Fatalf("goose re-up to 56: %v", err)
	}
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT count(*)
		FROM information_schema.columns
		WHERE table_schema = $1
		  AND table_name = 'workspace_agent_settings'
		  AND column_name = 'builtin_agent_enabled'
	`, schema).Scan(&colCount); err != nil {
		t.Fatal(err)
	}
	if colCount != 1 {
		t.Fatalf("builtin_agent_enabled column missing after re-up to 56: count=%d", colCount)
	}
}

func TestMigration000051CompositeSetNullFKsUpDownUp(t *testing.T) {
	s := requirePostgresIntegration(t)
	ctx := context.Background()

	schema := "mig51_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quotedSchema := pgx.Identifier{schema}.Sanitize()
	if _, err := s.pool.Exec(ctx, "CREATE SCHEMA "+quotedSchema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), "DROP SCHEMA "+quotedSchema+" CASCADE")
	})

	sqlDB := openPostgresMigrationDB(t, schema)

	_, filename, _, _ := runtime.Caller(0)
	migrations := filepath.Join(filepath.Dir(filename), "..", "..", "db", "migrations", "postgres")
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err := goose.Up(sqlDB, migrations); err != nil {
		t.Fatalf("initial goose up: %v", err)
	}

	// 检查整个 schema 中不存在 ON DELETE SET NULL 命中 NOT NULL 列的联合外键。
	queryBrokenFKs := `
		SELECT c.conrelid::regclass::text || '.' || c.conname || '(' || a.attname || ')'
		FROM pg_constraint c
		JOIN pg_namespace n ON n.oid = c.connamespace
		JOIN pg_attribute a
		  ON a.attrelid = c.conrelid
		 AND a.attnum = ANY(COALESCE(c.confdelsetcols, c.conkey))
		WHERE n.nspname = $1
		  AND c.contype = 'f'
		  AND c.confdeltype = 'n'
		  AND a.attnotnull
		ORDER BY 1
	`
	listBrokenFKs := func() []string {
		rows, err := sqlDB.QueryContext(ctx, queryBrokenFKs, schema)
		if err != nil {
			t.Fatalf("query broken set-null FKs: %v", err)
		}
		defer rows.Close()
		var broken []string
		for rows.Next() {
			var item string
			if err := rows.Scan(&item); err != nil {
				t.Fatal(err)
			}
			broken = append(broken, item)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return broken
	}

	if broken := listBrokenFKs(); len(broken) != 0 {
		t.Fatalf("unexpected ON DELETE SET NULL FKs targeting NOT NULL columns after up to 51: %v", broken)
	}
	if err := goose.DownTo(sqlDB, migrations, 50); err != nil {
		t.Fatalf("goose down-to 50: %v", err)
	}
	if broken := listBrokenFKs(); len(broken) == 0 {
		t.Fatalf("expected legacy broken composite SET NULL FKs to be restored at version 50")
	}
	if err := goose.Up(sqlDB, migrations); err != nil {
		t.Fatalf("goose re-up to 51: %v", err)
	}
	if broken := listBrokenFKs(); len(broken) != 0 {
		t.Fatalf("unexpected ON DELETE SET NULL FKs targeting NOT NULL columns after re-up to 51: %v", broken)
	}
}

func TestMigration000050PrimaryPushRouteUpDownUp(t *testing.T) {
	s := requirePostgresIntegration(t)
	ctx := context.Background()

	schema := "mig50_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quotedSchema := pgx.Identifier{schema}.Sanitize()
	if _, err := s.pool.Exec(ctx, "CREATE SCHEMA "+quotedSchema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), "DROP SCHEMA "+quotedSchema+" CASCADE")
	})

	sqlDB := openPostgresMigrationDB(t, schema)

	_, filename, _, _ := runtime.Caller(0)
	migrations := filepath.Join(filepath.Dir(filename), "..", "..", "db", "migrations", "postgres")
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err := goose.Up(sqlDB, migrations); err != nil {
		t.Fatalf("initial goose up: %v", err)
	}
	if err := goose.DownTo(sqlDB, migrations, 49); err != nil {
		t.Fatalf("goose down-to 49: %v", err)
	}
	var colCount int
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT count(*)
		FROM information_schema.columns
		WHERE table_schema = $1
		  AND table_name = 'projects'
		  AND column_name IN ('primary_push_mode', 'primary_push_channel_id')
	`, schema).Scan(&colCount); err != nil {
		t.Fatal(err)
	}
	if colCount != 0 {
		t.Fatalf("primary_push columns still exist after down-to 49: count=%d", colCount)
	}
	if err := goose.Up(sqlDB, migrations); err != nil {
		t.Fatalf("goose re-up to 50: %v", err)
	}
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT count(*)
		FROM information_schema.columns
		WHERE table_schema = $1
		  AND table_name = 'projects'
		  AND column_name IN ('primary_push_mode', 'primary_push_channel_id')
	`, schema).Scan(&colCount); err != nil {
		t.Fatal(err)
	}
	if colCount != 2 {
		t.Fatalf("primary_push columns missing after re-up to 50: count=%d", colCount)
	}
}

func TestMigration000047MarkedUnreadUpDownUp(t *testing.T) {
	s := requirePostgresIntegration(t)
	ctx := context.Background()

	schema := "mig47_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quotedSchema := pgx.Identifier{schema}.Sanitize()
	if _, err := s.pool.Exec(ctx, "CREATE SCHEMA "+quotedSchema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), "DROP SCHEMA "+quotedSchema+" CASCADE")
	})

	sqlDB := openPostgresMigrationDB(t, schema)

	_, filename, _, _ := runtime.Caller(0)
	migrations := filepath.Join(filepath.Dir(filename), "..", "..", "db", "migrations", "postgres")
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err := goose.Up(sqlDB, migrations); err != nil {
		t.Fatalf("initial goose up: %v", err)
	}
	if err := goose.DownTo(sqlDB, migrations, 46); err != nil {
		t.Fatalf("goose down-to 46: %v", err)
	}
	var colCount int
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT count(*)
		FROM information_schema.columns
		WHERE table_schema = $1
		  AND table_name = 'card_read_cursors'
		  AND column_name = 'marked_unread'
	`, schema).Scan(&colCount); err != nil {
		t.Fatal(err)
	}
	if colCount != 0 {
		t.Fatalf("marked_unread column still exists after down-to 46: count=%d", colCount)
	}
	if err := goose.Up(sqlDB, migrations); err != nil {
		t.Fatalf("goose re-up to 47: %v", err)
	}
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT count(*)
		FROM information_schema.columns
		WHERE table_schema = $1
		  AND table_name = 'card_read_cursors'
		  AND column_name = 'marked_unread'
	`, schema).Scan(&colCount); err != nil {
		t.Fatal(err)
	}
	if colCount != 1 {
		t.Fatalf("marked_unread column missing after re-up to 47: count=%d", colCount)
	}
}
