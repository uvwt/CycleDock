package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/sqldb"
)

// TestTodoNotificationPreferencesMigrationUpgradeKeepsLegacyCards 验证从 000018 升级到 000019 的兼容性：
// 旧卡片保留原有静音状态，新增的 todo_notification_mode 一律落为跟随默认（default），
// 且没保存过偏好的工作区仍按「默认关闭」生效——不因为升级把旧卡打开通知。
func TestTodoNotificationPreferencesMigrationUpgradeKeepsLegacyCards(t *testing.T) {
	ctx := context.Background()
	db, err := sqldb.OpenURL(ctx, "sqlite://"+filepath.Join(t.TempDir(), "upgrade.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := sqldb.MigrateUpTo(ctx, db, "", 18); err != nil {
		t.Fatalf("migrate to 18: %v", err)
	}

	workspaceID := uuid.New()
	projectID := uuid.New()
	sourceID := uuid.New()
	cardID := uuid.New()
	if _, err := db.Exec(ctx, `INSERT INTO workspaces (id, name) VALUES ($1, 'Upgrade Workspace')`, workspaceID); err != nil {
		t.Fatalf("insert workspace: %v", err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO projects (id, workspace_id, name) VALUES ($1, $2, 'Upgrade Project')`, projectID, workspaceID); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO sources (id, workspace_id, kind, name) VALUES ($1, $2, 'human', 'Owner')`, sourceID, workspaceID); err != nil {
		t.Fatalf("insert source: %v", err)
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO cards (id, workspace_id, project_id, kind, title, todo_state, created_by_source_id, notifications_muted)
		VALUES ($1, $2, $3, 'todo', '旧待办', 'working', $4, 1)
	`, cardID, workspaceID, projectID, sourceID); err != nil {
		t.Fatalf("insert legacy card: %v", err)
	}

	if err := sqldb.MigrateUp(ctx, db, ""); err != nil {
		t.Fatalf("migrate to latest: %v", err)
	}

	var mode string
	var muted bool
	if err := db.QueryRow(ctx,
		`SELECT todo_notification_mode, notifications_muted FROM cards WHERE id = $1`, cardID,
	).Scan(&mode, &muted); err != nil {
		t.Fatalf("read migrated card: %v", err)
	}
	if mode != TodoNotificationModeDefault {
		t.Fatalf("legacy card todo_notification_mode = %q, want %q", mode, TodoNotificationModeDefault)
	}
	if !muted {
		t.Fatalf("legacy card notifications_muted lost during upgrade")
	}

	s := New(db)
	prefs, err := s.GetNotificationPreferences(ctx, workspaceID)
	if err != nil {
		t.Fatalf("get notification preferences: %v", err)
	}
	if prefs.TodoCompletionNotificationsEnabled {
		t.Fatalf("workspace without saved preference must default off, got %+v", prefs)
	}

	// 打开工作区默认后，跟随默认的旧卡也生效；卡片级静音状态依旧保留。
	if _, err := s.SetTodoCompletionNotificationsEnabled(ctx, workspaceID, true); err != nil {
		t.Fatalf("enable workspace preference: %v", err)
	}
	card, err := s.SetCardNotificationPreferences(ctx, workspaceID, cardID, nil, ptrString(TodoNotificationModeOff))
	if err != nil {
		t.Fatalf("set card todo notification mode: %v", err)
	}
	if card.TodoNotificationMode != TodoNotificationModeOff || !card.NotificationsMuted {
		t.Fatalf("card override write must keep mute state, got mode=%q muted=%v", card.TodoNotificationMode, card.NotificationsMuted)
	}
}

func ptrString(value string) *string { return &value }
