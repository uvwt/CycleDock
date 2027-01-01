package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/auth"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/overview"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/testdb"
)

// stubOverviewRefresher 只记录「有多少次显式请求走到生成入口」，
// 用来证明只读刷新入口零触发，而显式 POST 每次都会被受理。
type stubOverviewRefresher struct {
	mu      sync.Mutex
	calls   int
	started bool
	err     error
}

func (s *stubOverviewRefresher) RequestManualOverviewRefresh(
	_ context.Context, _, _ uuid.UUID,
) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return s.started, s.err
}

func (s *stubOverviewRefresher) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func (s *stubOverviewRefresher) setStarted(started bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started = started
}

func newOverviewRefreshIntegration(t *testing.T, refresher OverviewRefresher) (http.Handler, *store.Store) {
	t.Helper()
	pool := testdb.OpenDefault(t)
	authService, err := auth.New(pool, auth.Config{AdminPassword: httpIntegrationPassword})
	if err != nil {
		t.Fatalf("create auth service: %v", err)
	}
	dataStore := store.New(pool)
	if err := dataStore.ConfigureMCPEncryption(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))); err != nil {
		t.Fatalf("configure MCP encryption: %v", err)
	}
	if err := dataStore.ConfigureModelEncryption(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))); err != nil {
		t.Fatalf("configure model encryption: %v", err)
	}
	return NewRouter(pool, dataStore, authService, Config{OverviewRefresh: refresher}), dataStore
}

func loginOverviewRefreshSession(t *testing.T, handler http.Handler) (*http.Cookie, uuid.UUID, uuid.UUID) {
	t.Helper()
	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]any{"password": httpIntegrationPassword}, nil, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("login status=%d body=%s", login.Code, login.Body.String())
	}
	var person identityResponse
	decodeRecorder(t, login, &person)
	return login.Result().Cookies()[0], uuid.MustParse(person.Workspace.ID), uuid.MustParse(person.Source.ID)
}

type overviewRefreshBody struct {
	Status string `json:"status"`
}

// 只读入口（打开页面、轮询、浏览器刷新）都是 GET，绝不能因此调用模型；
// 只有显式 POST 才受理一次生成，且已在途时只回 in_flight。
func TestProjectOverviewRefreshEndpointOnlyExplicitPostGenerates(t *testing.T) {
	refresher := &stubOverviewRefresher{started: true}
	handler, dataStore := newOverviewRefreshIntegration(t, refresher)
	cookie, workspaceID, humanID := loginOverviewRefreshSession(t, handler)
	ctx := context.Background()

	project, err := dataStore.CreateProject(ctx, workspaceID, "手动刷新的项目", "")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	path := "/api/v1/projects/" + project.ID.String() + "/overview"

	// 1. 反复读概要（等价于打开页面、轮询、浏览器刷新）：必须零触发。
	for i := 0; i < 3; i++ {
		resp := doJSON(t, handler, http.MethodGet, path, nil, cookie, nil)
		if resp.Code != http.StatusOK {
			t.Fatalf("overview status=%d body=%s", resp.Code, resp.Body.String())
		}
	}
	if calls := refresher.callCount(); calls != 0 {
		t.Fatalf("read-only overview reads must never trigger generation, calls=%d", calls)
	}

	// 2. 显式 POST：本次真的启动了一次生成。
	resp := doJSON(t, handler, http.MethodPost, path+"/refresh", map[string]any{}, cookie, nil)
	if resp.Code != http.StatusAccepted {
		t.Fatalf("refresh status=%d body=%s", resp.Code, resp.Body.String())
	}
	var body overviewRefreshBody
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode refresh response: %v body=%s", err, resp.Body.String())
	}
	if body.Status != overviewRefreshStarted {
		t.Fatalf("expected started, got %q", body.Status)
	}

	// 3. 同一项目已经在生成：只回 in_flight，不追加生成。
	refresher.setStarted(false)
	resp = doJSON(t, handler, http.MethodPost, path+"/refresh", map[string]any{}, cookie, nil)
	if resp.Code != http.StatusAccepted {
		t.Fatalf("in-flight refresh status=%d body=%s", resp.Code, resp.Body.String())
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode refresh response: %v body=%s", err, resp.Body.String())
	}
	if body.Status != overviewRefreshInFlight {
			t.Fatalf("expected in_flight, got %q", body.Status)
	}
	if calls := refresher.callCount(); calls != 2 {
		t.Fatalf("each explicit click must reach the refresher once, calls=%d", calls)
	}

	// 4. 只读响应把「真实在途」与「refreshing」分开给页面：此时没有租约，in_flight 必须是 false。
	resp = doJSON(t, handler, http.MethodGet, path, nil, cookie, nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("overview status=%d body=%s", resp.Code, resp.Body.String())
	}
	var payload struct {
		overview.View
		Refresh overview.RefreshView `json:"refresh"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode overview payload: %v body=%s", err, resp.Body.String())
	}
	if payload.Refresh.InFlight {
		t.Fatalf("no generation is running, in_flight must be false: %+v", payload.Refresh)
	}

	// 5. 跨工作区隔离：别人的项目必须走真实的 404，而不是串到本工作区的结果。
	otherWorkspace, err := dataStore.CreateWorkspace(ctx, "另一个工作区")
	if err != nil {
		t.Fatalf("create other workspace: %v", err)
	}
	foreignProject, err := dataStore.CreateProject(ctx, otherWorkspace.ID, "别人的项目", "")
	if err != nil {
		t.Fatalf("create foreign project: %v", err)
	}
	refresher.err = domain.ErrNotFound
	resp = doJSON(t, handler, http.MethodPost, "/api/v1/projects/"+foreignProject.ID.String()+"/overview/refresh", map[string]any{}, cookie, nil)
	if resp.Code != http.StatusNotFound {
		t.Fatalf("foreign project refresh status=%d body=%s", resp.Code, resp.Body.String())
	}
	_ = humanID
}

// 无模型、未装配刷新能力都要明确报错，不能静默成功——页面才能给出可理解的反馈。
func TestProjectOverviewRefreshEndpointReportsExplicitErrors(t *testing.T) {
	// 未装配刷新能力：503。
	handler, dataStore := newOverviewRefreshIntegration(t, nil)
	cookie, workspaceID, _ := loginOverviewRefreshSession(t, handler)
	ctx := context.Background()
	project, err := dataStore.CreateProject(ctx, workspaceID, "未装配刷新能力的项目", "")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	resp := doJSON(t, handler, http.MethodPost, "/api/v1/projects/"+project.ID.String()+"/overview/refresh", map[string]any{}, cookie, nil)
	if resp.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired refresh status=%d body=%s", resp.Code, resp.Body.String())
	}
	if !containsErrorCode(resp.Body.Bytes(), "overview_refresh_unavailable") {
		t.Fatalf("unwired refresh must report overview_refresh_unavailable: %s", resp.Body.String())
	}

	// 工作区没有可用模型：409，并明确给出无模型错误码。
	noModel := &stubOverviewRefresher{err: overview.ErrModelUnavailable}
	noModelHandler, noModelStore := newOverviewRefreshIntegration(t, noModel)
	noModelCookie, noModelWorkspace, _ := loginOverviewRefreshSession(t, noModelHandler)
	noModelProject, err := noModelStore.CreateProject(ctx, noModelWorkspace, "没有模型的项目", "")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	resp = doJSON(t, noModelHandler, http.MethodPost, "/api/v1/projects/"+noModelProject.ID.String()+"/overview/refresh", map[string]any{}, noModelCookie, nil)
	if resp.Code != http.StatusConflict {
		t.Fatalf("no-model refresh status=%d body=%s", resp.Code, resp.Body.String())
	}
	if !containsErrorCode(resp.Body.Bytes(), "overview_no_model") {
		t.Fatalf("no-model refresh must report overview_no_model: %s", resp.Body.String())
	}
}

func containsErrorCode(body []byte, code string) bool {
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return false
	}
	return payload.Error.Code == code
}
