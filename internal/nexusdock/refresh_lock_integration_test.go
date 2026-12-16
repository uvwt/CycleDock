package nexusdock

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/store/db"
	"github.com/uvwt/CycleDock/internal/testdb"
)

// refreshLockKey 与 Service.refreshLocked 使用的会话锁键保持一致。
// 回归用例据此只检查自己那把锁是否残留，不受同库其他 advisory lock 干扰。
func refreshLockKey(workspaceID uuid.UUID) string {
	return "cycledock/nexusdock/refresh/" + workspaceID.String()
}

// oauthStub 模拟 NexusDock 的 OAuth 元数据、注册与令牌端点。
// holdTokens 会把令牌端点挂住，用来制造「一次刷新在途、其他请求同时到达」的场景。
type oauthStub struct {
	server *httptest.Server

	mu            sync.Mutex
	tokenCalls    int
	registerCalls int
	tokenGate     chan struct{}
}

func newOAuthStub(t *testing.T) *oauthStub {
	t.Helper()
	stub := &oauthStub{}
	stub.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource/mcp":
			writeTestJSON(w, map[string]any{
				"resource":              stub.server.URL + "/mcp",
				"authorization_servers": []string{stub.server.URL},
			})
		case "/.well-known/oauth-authorization-server":
			writeTestJSON(w, map[string]any{
				"issuer":                                stub.server.URL,
				"authorization_endpoint":                stub.server.URL + "/oauth/authorize",
				"token_endpoint":                        stub.server.URL + "/oauth/token",
				"registration_endpoint":                 stub.server.URL + "/oauth/register",
				"revocation_endpoint":                   stub.server.URL + "/oauth/revoke",
				"code_challenge_methods_supported":      []string{"S256"},
				"token_endpoint_auth_methods_supported": []string{"none"},
				"scopes_supported":                      []string{"mcp"},
			})
		case "/oauth/register":
			stub.mu.Lock()
			stub.registerCalls++
			clientID := "client-" + strconv.Itoa(stub.registerCalls)
			stub.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"client_id": clientID})
		case "/oauth/token":
			stub.mu.Lock()
			stub.tokenCalls++
			call := stub.tokenCalls
			gate := stub.tokenGate
			stub.mu.Unlock()
			if gate != nil {
				select {
				case <-gate:
				case <-r.Context().Done():
					return
				}
			}
			writeTestJSON(w, map[string]any{
				"access_token":  fmt.Sprintf("access-%d", call),
				"refresh_token": fmt.Sprintf("refresh-%d", call),
				"token_type":    "Bearer",
				"expires_in":    3600,
				"sub":           "subject-1",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(stub.server.Close)
	return stub
}

// holdTokens 挂住令牌端点，返回的 release 关闭后令牌交换才会返回。
func (s *oauthStub) holdTokens() (release func()) {
	gate := make(chan struct{})
	s.mu.Lock()
	s.tokenGate = gate
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			s.tokenGate = nil
			s.mu.Unlock()
			close(gate)
		})
	}
}

func (s *oauthStub) calls() (token, register int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokenCalls, s.registerCalls
}

func waitForTokenCalls(t *testing.T, stub *oauthStub, want int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if token, _ := stub.calls(); token >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, register := stub.calls()
	t.Fatalf("token endpoint was not called %d times in 10s (register calls=%d)", want, register)
}

// openIsolatedPostgresPool 打开隔离 schema 的 PostgreSQL 测试库，并按用例需要收窄连接池上限。
// 池上限是这次事故的关键变量：pgxpool 默认只有 4 条连接，锁内再借连接就会闭环死锁。
func openIsolatedPostgresPool(t *testing.T, maxConns int) *sqldb.DB {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if raw == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	query := parsed.Query()
	query.Set("pool_max_conns", strconv.Itoa(maxConns))
	parsed.RawQuery = query.Encode()
	return testdb.OpenPostgres(t, parsed.String())
}

// openSiblingPostgresPool 在同一个隔离 schema 上再开一个连接池，模拟另一台应用实例。
// 会话级 advisory lock 是数据库级的，两个池之间仍应互斥。
func openSiblingPostgresPool(t *testing.T, database *sqldb.DB, maxConns int) *sqldb.DB {
	t.Helper()
	var schema string
	if err := database.QueryRow(context.Background(), "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatalf("read current schema: %v", err)
	}
	parsed, err := url.Parse(strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")))
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	query.Set("pool_max_conns", strconv.Itoa(maxConns))
	parsed.RawQuery = query.Encode()
	sibling, err := sqldb.OpenURL(context.Background(), parsed.String())
	if err != nil {
		t.Fatalf("open sibling pool: %v", err)
	}
	t.Cleanup(func() { _ = sibling.Close() })
	return sibling
}

func newNexusDockService(t *testing.T, pool *sqldb.DB, stub *oauthStub) *Service {
	t.Helper()
	service, err := New(pool, Config{
		MCPURL:        stub.server.URL + "/mcp",
		WebURL:        stub.server.URL,
		PublicURL:     stub.server.URL,
		EncryptionKey: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x2a}, 32)),
		HTTPClient:    stub.server.Client(),
	})
	if err != nil {
		t.Fatalf("new NexusDock service: %v", err)
	}
	return service
}

func newLockTestService(t *testing.T, pool *sqldb.DB, stub *oauthStub) (*Service, uuid.UUID) {
	t.Helper()
	service := newNexusDockService(t, pool, stub)
	workspace, err := store.New(pool).CreateWorkspace(context.Background(), "NexusDock 会话锁回归")
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	return service, workspace.ID
}

// seedNexusDockConnection 写入一条已有的授权记录；expiresIn 传负值表示访问令牌已过期。
func seedNexusDockConnection(t *testing.T, service *Service, pool *sqldb.DB, workspaceID uuid.UUID, expiresIn time.Duration) {
	t.Helper()
	access, err := service.encryptToken(workspaceID, "access", "stale-access")
	if err != nil {
		t.Fatalf("encrypt access token: %v", err)
	}
	refresh, err := service.encryptToken(workspaceID, "refresh", "stale-refresh")
	if err != nil {
		t.Fatalf("encrypt refresh token: %v", err)
	}
	_, err = db.New(pool).UpsertWorkspaceNexusDockConnection(context.Background(), db.UpsertWorkspaceNexusDockConnectionParams{
		WorkspaceID:           workspaceID,
		Resource:              service.mcpURL,
		ClientID:              "client-existing",
		AccessTokenCiphertext: access, RefreshTokenCiphertext: refresh,
		AccessExpiresAt:   sqldb.Timestamptz{Time: time.Now().UTC().Add(expiresIn), Valid: true},
		AuthorizedSubject: "subject-1",
	})
	if err != nil {
		t.Fatalf("seed NexusDock connection: %v", err)
	}
}

// TestRefreshOnSingleConnectionPool 是事故最小的复现条件：池只有 1 条连接时，
// 锁内的连接记录读写必须复用持锁连接，否则刷新永远等不到第二条连接。
func TestRefreshOnSingleConnectionPool(t *testing.T) {
	stub := newOAuthStub(t)
	pool := openIsolatedPostgresPool(t, 1)
	service, workspaceID := newLockTestService(t, pool, stub)
	seedNexusDockConnection(t, service, pool, workspaceID, -time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	connection, err := service.Runtime(ctx, workspaceID)
	if err != nil {
		t.Fatalf("refresh on single connection pool: %v", err)
	}
	if connection.AccessToken != "access-1" {
		t.Fatalf("access token = %q, want access-1", connection.AccessToken)
	}
	if token, _ := stub.calls(); token != 1 {
		t.Fatalf("token exchanges = %d, want 1", token)
	}
}

// TestOAuthClientRegistrationOnSingleConnectionPool 覆盖同一模式的 OAuth 客户端注册路径。
func TestOAuthClientRegistrationOnSingleConnectionPool(t *testing.T) {
	stub := newOAuthStub(t)
	pool := openIsolatedPostgresPool(t, 1)
	service := newNexusDockService(t, pool, stub)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	metadata, err := service.discover(ctx)
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	clientID, err := service.ensureOAuthClient(ctx, metadata)
	if err != nil {
		t.Fatalf("register OAuth client on single connection pool: %v", err)
	}
	if clientID != "client-1" {
		t.Fatalf("client id = %q, want client-1", clientID)
	}
	saved, err := db.New(pool).GetNexusDockOAuthClient(ctx, metadata.Resource)
	if err != nil {
		t.Fatalf("reload registered client: %v", err)
	}
	if saved.ClientID != clientID {
		t.Fatalf("persisted client id = %q, want %q", saved.ClientID, clientID)
	}
}

// TestConcurrentRefreshCoalescesOnFourConnectionPool 覆盖线上形态：
// 4 条连接的池 + 同 workspace 4 个并发刷新，应当只做一次令牌交换，
// 期间普通查询仍能拿到连接，结束后不残留锁、连接全部归还。
func TestConcurrentRefreshCoalescesOnFourConnectionPool(t *testing.T) {
	stub := newOAuthStub(t)
	pool := openIsolatedPostgresPool(t, 4)
	service, workspaceID := newLockTestService(t, pool, stub)
	seedNexusDockConnection(t, service, pool, workspaceID, -time.Minute)

	release := stub.holdTokens()
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	const callers = 4
	var refresh sync.WaitGroup
	refreshErrs := make([]error, callers)
	for i := 0; i < callers; i++ {
		refresh.Add(1)
		go func(i int) {
			defer refresh.Done()
			_, refreshErrs[i] = service.Runtime(ctx, workspaceID)
		}(i)
	}

	// 领跑者已经卡在令牌端点；等待者仍然在进程内合并队列里，不应该占住连接池。
	waitForTokenCalls(t, stub, 1)
	probeCtx, cancelProbe := context.WithTimeout(context.Background(), 5*time.Second)
	_, probeErr := pool.Exec(probeCtx, "SELECT 1")
	cancelProbe()
	if probeErr != nil {
		t.Fatalf("ordinary query blocked while refresh was in flight: %v", probeErr)
	}

	time.Sleep(100 * time.Millisecond)
	release()
	refresh.Wait()
	for i, err := range refreshErrs {
		if err != nil {
			t.Fatalf("caller %d refresh: %v", i, err)
		}
	}
	if token, _ := stub.calls(); token != 1 {
		t.Fatalf("concurrent refresh made %d token exchanges, want 1", token)
	}
	testdb.WaitNoAdvisoryLock(t, pool, refreshLockKey(workspaceID))

	// 连接全部归还：4 条并发普通查询都能拿到连接并立刻完成。
	var plain sync.WaitGroup
	plainErrs := make([]error, callers)
	for i := 0; i < callers; i++ {
		plain.Add(1)
		go func(i int) {
			defer plain.Done()
			queryCtx, cancelQuery := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancelQuery()
			_, plainErrs[i] = pool.Exec(queryCtx, "SELECT 1")
		}(i)
	}
	plain.Wait()
	for i, err := range plainErrs {
		if err != nil {
			t.Fatalf("query %d after refresh did not get a pooled connection: %v", i, err)
		}
	}
}

// TestForceRefreshDoesNotReuseInFlightRefresh 覆盖 401 语义：
// 上游 401 触发的强制刷新必须自己换一次令牌，不能复用正在进行的普通刷新结果。
func TestForceRefreshDoesNotReuseInFlightRefresh(t *testing.T) {
	stub := newOAuthStub(t)
	pool := openIsolatedPostgresPool(t, 4)
	service, workspaceID := newLockTestService(t, pool, stub)
	seedNexusDockConnection(t, service, pool, workspaceID, -time.Minute)

	release := stub.holdTokens()
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	type outcome struct {
		token string
		err   error
	}
	ordinaryDone := make(chan outcome, 1)
	go func() {
		connection, err := service.Runtime(ctx, workspaceID)
		ordinaryDone <- outcome{token: connection.AccessToken, err: err}
	}()
	waitForTokenCalls(t, stub, 1)

	forceDone := make(chan outcome, 1)
	go func() {
		connection, err := service.ForceRefresh(ctx, workspaceID)
		forceDone <- outcome{token: connection.AccessToken, err: err}
	}()

	time.Sleep(100 * time.Millisecond)
	release()

	ordinary := <-ordinaryDone
	if ordinary.err != nil {
		t.Fatalf("ordinary refresh: %v", ordinary.err)
	}
	force := <-forceDone
	if force.err != nil {
		t.Fatalf("force refresh: %v", force.err)
	}
	if ordinary.token != "access-1" {
		t.Fatalf("ordinary refresh token = %q, want access-1", ordinary.token)
	}
	if force.token != "access-2" {
		t.Fatalf("forced refresh token = %q, want access-2 (reused the in-flight refresh)", force.token)
	}
	if token, _ := stub.calls(); token != 2 {
		t.Fatalf("token exchanges = %d, want 2 (one ordinary + one forced)", token)
	}
}

// TestRefreshWaiterCancellationKeepsSharedRefreshRunning 覆盖「等待者可取消、且不拖垮其他请求」：
// 一个请求取消不会中断共享刷新，另一个等待者仍能拿到新令牌。
func TestRefreshWaiterCancellationKeepsSharedRefreshRunning(t *testing.T) {
	stub := newOAuthStub(t)
	pool := openIsolatedPostgresPool(t, 4)
	service, workspaceID := newLockTestService(t, pool, stub)
	seedNexusDockConnection(t, service, pool, workspaceID, -time.Minute)

	release := stub.holdTokens()
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	slowCtx, cancelSlow := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancelSlow()
	slowDone := make(chan error, 1)
	go func() {
		_, err := service.Runtime(slowCtx, workspaceID)
		slowDone <- err
	}()
	waitForTokenCalls(t, stub, 1)

	type outcome struct {
		token string
		err   error
	}
	fastDone := make(chan outcome, 1)
	go func() {
		connection, err := service.Runtime(ctx, workspaceID)
		fastDone <- outcome{token: connection.AccessToken, err: err}
	}()

	time.Sleep(150 * time.Millisecond)
	if err := <-slowDone; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelled waiter error = %v, want deadline exceeded", err)
	}

	release()
	faster := <-fastDone
	if faster.err != nil {
		t.Fatalf("second waiter refresh: %v", faster.err)
	}
	if faster.token != "access-1" {
		t.Fatalf("second waiter token = %q, want access-1", faster.token)
	}
	if token, _ := stub.calls(); token != 1 {
		t.Fatalf("token exchanges = %d, want 1 (cancel must not restart the shared refresh)", token)
	}
}

// TestRefreshIsExclusiveAcrossInstances 用两个独立连接池模拟两台应用实例：
// 数据库会话锁必须保证只有一个实例真的做 OAuth 交换，另一个直接复用新令牌。
func TestRefreshIsExclusiveAcrossInstances(t *testing.T) {
	stub := newOAuthStub(t)
	localPool := openIsolatedPostgresPool(t, 4)
	service, workspaceID := newLockTestService(t, localPool, stub)
	seedNexusDockConnection(t, service, localPool, workspaceID, -time.Minute)

	siblingPool := openSiblingPostgresPool(t, localPool, 4)
	sibling := newNexusDockService(t, siblingPool, stub)

	release := stub.holdTokens()
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	type outcome struct {
		token string
		err   error
	}
	firstDone := make(chan outcome, 1)
	go func() {
		connection, err := service.Runtime(ctx, workspaceID)
		firstDone <- outcome{token: connection.AccessToken, err: err}
	}()
	waitForTokenCalls(t, stub, 1)

	secondDone := make(chan outcome, 1)
	go func() {
		connection, err := sibling.Runtime(ctx, workspaceID)
		secondDone <- outcome{token: connection.AccessToken, err: err}
	}()

	time.Sleep(100 * time.Millisecond)
	release()

	first := <-firstDone
	if first.err != nil {
		t.Fatalf("first instance refresh: %v", first.err)
	}
	second := <-secondDone
	if second.err != nil {
		t.Fatalf("second instance refresh: %v", second.err)
	}
	if first.token != "access-1" || second.token != "access-1" {
		t.Fatalf("instance tokens = %q / %q, want both access-1", first.token, second.token)
	}
	if token, _ := stub.calls(); token != 1 {
		t.Fatalf("token exchanges = %d, want 1 (session lock must span instances)", token)
	}
	testdb.WaitNoAdvisoryLock(t, localPool, refreshLockKey(workspaceID))
}

// TestRefreshAndRegistrationOnSQLite 是 SQLite 回归：进程内互斥路径同样要能刷新与注册。
func TestRefreshAndRegistrationOnSQLite(t *testing.T) {
	stub := newOAuthStub(t)
	pool := testdb.OpenSQLite(t)
	service, workspaceID := newLockTestService(t, pool, stub)
	seedNexusDockConnection(t, service, pool, workspaceID, -time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	connection, err := service.Runtime(ctx, workspaceID)
	if err != nil {
		t.Fatalf("sqlite refresh: %v", err)
	}
	if connection.AccessToken != "access-1" {
		t.Fatalf("sqlite access token = %q, want access-1", connection.AccessToken)
	}
	metadata, err := service.discover(ctx)
	if err != nil {
		t.Fatalf("sqlite discover: %v", err)
	}
	clientID, err := service.ensureOAuthClient(ctx, metadata)
	if err != nil {
		t.Fatalf("sqlite OAuth client registration: %v", err)
	}
	if clientID != "client-1" {
		t.Fatalf("sqlite client id = %q, want client-1", clientID)
	}
}
