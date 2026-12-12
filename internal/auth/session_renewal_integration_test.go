package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/testdb"
)

// 会话时间断言允许的误差：SQLite 与 PostgreSQL 的时间戳精度不同，写入与读回之间还隔着一次请求。
const sessionTimeTolerance = 2 * time.Second

func TestWebSessionRenewalOnlyWritesWhenThresholdCrossed(t *testing.T) {
	service, pool := newAuthIntegrationService(t, Config{AdminPassword: "local-admin-password"})
	ctx := context.Background()

	session, err := service.Login(ctx, "local-admin-password")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	createdAt, expiresAt := loadWebSessionTimes(t, pool)
	// 缺省配置下新会话仍然是 7 天到期，与改造前行为一致。
	if lifetime := expiresAt.Sub(createdAt); lifetime < DefaultSessionTTL-sessionTimeTolerance || lifetime > DefaultSessionTTL+sessionTimeTolerance {
		t.Fatalf("default session lifetime = %s, want about %s", lifetime, DefaultSessionTTL)
	}

	// 剩余有效期远超 TTL 一半：只读路径，不得写库。
	authenticated, err := service.Authenticate(ctx, session.Token)
	if err != nil {
		t.Fatalf("authenticate fresh session: %v", err)
	}
	if authenticated.Renewed {
		t.Fatal("fresh session renewed before reaching the renewal threshold")
	}
	if afterCreated, afterExpires := loadWebSessionTimes(t, pool); !afterCreated.Equal(createdAt) || !afterExpires.Equal(expiresAt) {
		t.Fatalf("unrenewed session must not write: created %s->%s expires %s->%s",
			createdAt, afterCreated, expiresAt, afterExpires)
	}

	// 剩余有效期低于 TTL 一半：续期到 now+TTL，并标记 Renewed 供 HTTP 层重设 Cookie。
	now := time.Now().UTC()
	storeWebSessionExpiry(t, pool, now.Add(time.Hour))
	authenticated, err = service.Authenticate(ctx, session.Token)
	if err != nil {
		t.Fatalf("authenticate near-expiry session: %v", err)
	}
	if !authenticated.Renewed {
		t.Fatal("session below the renewal threshold was not renewed")
	}
	renewedCreatedAt, renewedExpiresAt := loadWebSessionTimes(t, pool)
	if !renewedCreatedAt.Equal(createdAt) {
		t.Fatalf("renewal changed created_at: %s -> %s", createdAt, renewedCreatedAt)
	}
	if !renewedExpiresAt.After(now.Add(DefaultSessionTTL - sessionTimeTolerance)) {
		t.Fatalf("renewed expiry %s is not near now+%s", renewedExpiresAt, DefaultSessionTTL)
	}
	if authenticated.ExpiresAt.Sub(renewedExpiresAt) > sessionTimeTolerance || renewedExpiresAt.Sub(authenticated.ExpiresAt) > sessionTimeTolerance {
		t.Fatalf("renewed expiry returned to caller %s differs from stored %s", authenticated.ExpiresAt, renewedExpiresAt)
	}
}

func TestWebSessionRenewalRespectsAbsoluteLifetime(t *testing.T) {
	service, pool := newAuthIntegrationService(t, Config{AdminPassword: "local-admin-password"})
	ctx := context.Background()

	session, err := service.Login(ctx, "local-admin-password")
	if err != nil {
		t.Fatalf("login: %v", err)
	}

	// 会话已存活 27 天，绝对上限只剩 3 天；此时续期必须封顶在 created_at+30 天。
	now := time.Now().UTC()
	createdAt := now.Add(-27 * 24 * time.Hour)
	storeWebSessionWindow(t, pool, createdAt, now.Add(time.Hour))
	authenticated, err := service.Authenticate(ctx, session.Token)
	if err != nil {
		t.Fatalf("authenticate capped session: %v", err)
	}
	if !authenticated.Renewed {
		t.Fatal("session below the renewal threshold was not renewed")
	}
	_, expiresAt := loadWebSessionTimes(t, pool)
	if lifetime := expiresAt.Sub(createdAt); lifetime > DefaultSessionMaxLifetime+sessionTimeTolerance {
		t.Fatalf("renewed session lifetime %s exceeded absolute limit %s", lifetime, DefaultSessionMaxLifetime)
	}
	if !expiresAt.Before(now.Add(DefaultSessionTTL)) {
		t.Fatalf("renewed expiry %s was not capped below now+%s", expiresAt, DefaultSessionTTL)
	}

	// 再次落入阈值区间时仍只能停在同一个绝对上限，不会无限后延。
	storeWebSessionExpiry(t, pool, now.Add(time.Hour))
	authenticated, err = service.Authenticate(ctx, session.Token)
	if err != nil {
		t.Fatalf("authenticate capped session again: %v", err)
	}
	if !authenticated.Renewed {
		t.Fatal("capped session below the renewal threshold was not renewed")
	}
	_, expiresAt = loadWebSessionTimes(t, pool)
	if lifetime := expiresAt.Sub(createdAt); lifetime > DefaultSessionMaxLifetime+sessionTimeTolerance {
		t.Fatalf("repeated renewal pushed session past absolute limit: %s", lifetime)
	}
}

func TestExpiredWebSessionIsUnauthorized(t *testing.T) {
	service, pool := newAuthIntegrationService(t, Config{AdminPassword: "local-admin-password"})
	ctx := context.Background()

	session, err := service.Login(ctx, "local-admin-password")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	storeWebSessionExpiry(t, pool, time.Now().UTC().Add(-time.Hour))
	// 过期会话不能被续期逻辑救活，必须继续返回 401 对应的 ErrUnauthorized。
	if _, err := service.Authenticate(ctx, session.Token); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expired session authenticate: got %v want ErrUnauthorized", err)
	}
}

func TestSessionLifetimeDefaultsAndClamp(t *testing.T) {
	pool := testdb.OpenDefault(t)

	defaults, err := New(pool, Config{AdminPassword: "local-admin-password"})
	if err != nil {
		t.Fatalf("new auth service with defaults: %v", err)
	}
	if defaults.sessionTTL != DefaultSessionTTL || defaults.sessionMaxLifetime != DefaultSessionMaxLifetime {
		t.Fatalf("default session windows = ttl %s lifetime %s, want %s / %s",
			defaults.sessionTTL, defaults.sessionMaxLifetime, DefaultSessionTTL, DefaultSessionMaxLifetime)
	}

	// 配置的续期窗口大于绝对上限时按上限收敛，不允许出现超过绝对上限的会话。
	clamped, err := New(pool, Config{AdminPassword: "local-admin-password", SessionTTL: 40 * 24 * time.Hour})
	if err != nil {
		t.Fatalf("new auth service with oversized TTL: %v", err)
	}
	if clamped.sessionTTL != DefaultSessionMaxLifetime || clamped.sessionMaxLifetime != DefaultSessionMaxLifetime {
		t.Fatalf("oversized TTL clamp = ttl %s lifetime %s, want both %s",
			clamped.sessionTTL, clamped.sessionMaxLifetime, DefaultSessionMaxLifetime)
	}

	configured, err := New(pool, Config{
		AdminPassword:      "local-admin-password",
		SessionTTL:         24 * time.Hour,
		SessionMaxLifetime: 3 * 24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("new auth service with custom windows: %v", err)
	}
	if configured.sessionTTL != 24*time.Hour || configured.sessionMaxLifetime != 3*24*time.Hour {
		t.Fatalf("custom session windows = ttl %s lifetime %s", configured.sessionTTL, configured.sessionMaxLifetime)
	}
}

func loadWebSessionTimes(t *testing.T, pool *sqldb.DB) (createdAt, expiresAt time.Time) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), "SELECT created_at, expires_at FROM web_sessions").
		Scan(&createdAt, &expiresAt); err != nil {
		t.Fatalf("load web session timestamps: %v", err)
	}
	return createdAt.UTC(), expiresAt.UTC()
}

func storeWebSessionExpiry(t *testing.T, pool *sqldb.DB, expiresAt time.Time) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), "UPDATE web_sessions SET expires_at = $1", expiresAt.UTC()); err != nil {
		t.Fatalf("update web session expiry: %v", err)
	}
}

func storeWebSessionWindow(t *testing.T, pool *sqldb.DB, createdAt, expiresAt time.Time) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), "UPDATE web_sessions SET created_at = $1, expires_at = $2", createdAt.UTC(), expiresAt.UTC()); err != nil {
		t.Fatalf("update web session window: %v", err)
	}
}
