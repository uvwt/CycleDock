package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/auth"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/testdb"
	"github.com/uvwt/CycleDock/internal/websearch"
)

type webSearchFakeCall struct {
	provider string
	key      string
}

type webSearchFakeUpstream struct {
	mu    sync.Mutex
	calls []webSearchFakeCall
}

func (f *webSearchFakeUpstream) record(provider, key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, webSearchFakeCall{provider: provider, key: key})
}

func (f *webSearchFakeUpstream) snapshot() []webSearchFakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]webSearchFakeCall(nil), f.calls...)
}

func newWebSearchFakeUpstream(t *testing.T) (*webSearchFakeUpstream, map[string]string) {
	t.Helper()
	upstream := &webSearchFakeUpstream{}
	makeServer := func(provider string, keyOf func(*http.Request) string) *httptest.Server {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstream.record(provider, keyOf(r))
			w.Header().Set("Content-Type", "application/json")
			switch provider {
			case "tavily":
				_, _ = w.Write([]byte(`{"results":[{"title":"tavily","url":"https://example.com/t","content":"snippet"}]}`))
			case "exa":
				_, _ = w.Write([]byte(`{"results":[{"title":"exa","url":"https://example.com/e","text":"snippet"}]}`))
			default:
				_, _ = w.Write([]byte(`{"success":true,"data":{"web":[{"title":"firecrawl","url":"https://example.com/f","description":"snippet"}]}}`))
			}
		}))
		t.Cleanup(server.Close)
		return server
	}
	bearer := func(r *http.Request) string { return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") }
	tavily := makeServer("tavily", bearer)
	exa := makeServer("exa", func(r *http.Request) string { return r.Header.Get("x-api-key") })
	firecrawl := makeServer("firecrawl", bearer)
	return upstream, map[string]string{"tavily": tavily.URL, "exa": exa.URL, "firecrawl": firecrawl.URL}
}

func newWebSearchHTTPIntegration(t *testing.T) (http.Handler, *sqldb.DB, *store.Store, *websearch.Service, *webSearchFakeUpstream, map[string]string) {
	t.Helper()
	pool := testdb.OpenDefault(t)
	authService, err := auth.New(pool, auth.Config{AdminPassword: httpIntegrationPassword})
	if err != nil {
		t.Fatalf("create auth service: %v", err)
	}
	dataStore := store.New(pool)
	modelKey := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	if err := dataStore.ConfigureMCPEncryption(modelKey); err != nil {
		t.Fatalf("configure MCP encryption: %v", err)
	}
	if err := dataStore.ConfigureModelEncryption(modelKey); err != nil {
		t.Fatalf("configure model encryption: %v", err)
	}
	upstream, endpoints := newWebSearchFakeUpstream(t)
	service, err := websearch.NewService(websearch.SettingsFromStore(dataStore), endpoints)
	if err != nil {
		t.Fatalf("new web search service: %v", err)
	}
	return NewRouter(pool, dataStore, authService, Config{WebSearch: service}), pool, dataStore, service, upstream, endpoints
}

func assertBodyOmitsKeys(t *testing.T, body string, keys ...string) {
	t.Helper()
	for _, key := range keys {
		if key != "" && strings.Contains(body, key) {
			t.Fatalf("response must never expose API keys, body=%s", body)
		}
	}
}

func TestWebSearchSettingsHTTPFlowPermissionsAndIsolation(t *testing.T) {
	handler, pool, dataStore, service, upstream, endpoints := newWebSearchHTTPIntegration(t)
	ctx := context.Background()

	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"password": httpIntegrationPassword,
	}, nil, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("login status=%d body=%s", login.Code, login.Body.String())
	}
	cookie := responseCookie(t, login, sessionCookieName)
	var identity identityResponse
	decodeRecorder(t, login, &identity)
	workspaceID := uuid.MustParse(identity.Workspace.ID)
	humanID := uuid.MustParse(identity.HumanAccountID)

	var settings webSearchSettingsResponse
	initial := doJSON(t, handler, http.MethodGet, "/api/v1/agent/web-search", nil, cookie, nil)
	if initial.Code != http.StatusOK {
		t.Fatalf("get settings status=%d body=%s", initial.Code, initial.Body.String())
	}
	decodeRecorder(t, initial, &settings)
	if !settings.Enabled || strings.Join(settings.ProviderOrder, ",") != "tavily,exa,firecrawl" || len(settings.ActiveProviders) != 0 {
		t.Fatalf("unexpected default settings: %+v", settings)
	}
	for _, provider := range []string{"tavily", "exa", "firecrawl"} {
		if settings.Configured[provider] {
			t.Fatalf("default settings must not report %s configured", provider)
		}
	}
	if service.Available(ctx, workspaceID) {
		t.Fatal("workspace without saved keys must not enable web_search")
	}
	if settings.WorkspaceID != workspaceID.String() {
		t.Fatalf("settings response must carry the authenticated workspace id, got %q", settings.WorkspaceID)
	}

	tavilyKey := "fixture-" + uuid.NewString()
	exaKey := "fixture-" + uuid.NewString()
	saved := doJSON(t, handler, http.MethodPut, "/api/v1/agent/web-search", map[string]any{
		"workspace_id":   workspaceID.String(),
		"enabled":        true,
		"provider_order": []string{"tavily", "exa"},
		"api_keys":       map[string]string{"tavily": tavilyKey, "exa": exaKey},
		"clear_api_keys": []string{},
	}, cookie, nil)
	if saved.Code != http.StatusOK {
		t.Fatalf("save settings status=%d body=%s", saved.Code, saved.Body.String())
	}
	assertBodyOmitsKeys(t, saved.Body.String(), tavilyKey, exaKey)
	decodeRecorder(t, saved, &settings)
	if !settings.Configured["tavily"] || !settings.Configured["exa"] || settings.Configured["firecrawl"] {
		t.Fatalf("unexpected configured flags: %+v", settings)
	}
	if strings.Join(settings.ActiveProviders, ",") != "tavily,exa" {
		t.Fatalf("unexpected active providers: %+v", settings.ActiveProviders)
	}

	// 保存后无需重启：同一进程内已挂载的服务立即按新配置生效；新建的服务实例也只从存储读取。
	if !service.Available(ctx, workspaceID) {
		t.Fatal("saved configuration should enable web_search immediately")
	}
	reloaded, err := websearch.NewService(websearch.SettingsFromStore(dataStore), endpoints)
	if err != nil {
		t.Fatalf("new reloaded service: %v", err)
	}
	relResp, err := reloaded.Search(ctx, workspaceID, "http test query", 2)
	if err != nil || relResp.Provider != "tavily" {
		t.Fatalf("configuration saved over HTTP should be visible to a new service instance: %+v err=%v", relResp, err)
	}
	calls := upstream.snapshot()
	if len(calls) != 1 || calls[0] != (webSearchFakeCall{provider: "tavily", key: tavilyKey}) {
		t.Fatalf("search must use the workspace key saved via HTTP, got %+v", calls)
	}

	// 连接测试：不带密钥时使用已保存密钥；带候选密钥时用候选值；都不回显密钥。
	testSavedKey := doJSON(t, handler, http.MethodPost, "/api/v1/agent/web-search/test", map[string]any{
		"provider": "exa",
	}, cookie, nil)
	if testSavedKey.Code != http.StatusOK {
		t.Fatalf("test connection status=%d body=%s", testSavedKey.Code, testSavedKey.Body.String())
	}
	assertBodyOmitsKeys(t, testSavedKey.Body.String(), exaKey)
	var testResult websearch.ConnectionTestResult
	decodeRecorder(t, testSavedKey, &testResult)
	if !testResult.OK || testResult.Status != "ok" {
		t.Fatalf("connection test with saved key should succeed, got %+v", testResult)
	}
	candidate := "fixture-" + uuid.NewString()
	testCandidate := doJSON(t, handler, http.MethodPost, "/api/v1/agent/web-search/test", map[string]any{
		"provider": "firecrawl", "api_key": candidate,
	}, cookie, nil)
	if testCandidate.Code != http.StatusOK {
		t.Fatalf("test candidate key status=%d body=%s", testCandidate.Code, testCandidate.Body.String())
	}
	assertBodyOmitsKeys(t, testCandidate.Body.String(), candidate)
	decodeRecorder(t, testCandidate, &testResult)
	if !testResult.OK {
		t.Fatalf("connection test with candidate key should succeed, got %+v", testResult)
	}
	calls = upstream.snapshot()
	if len(calls) != 3 || calls[1] != (webSearchFakeCall{provider: "exa", key: exaKey}) ||
		calls[2] != (webSearchFakeCall{provider: "firecrawl", key: candidate}) {
		t.Fatalf("connection tests must attribute the right key per call, got %+v", calls)
	}

	invalid := doJSON(t, handler, http.MethodPost, "/api/v1/agent/web-search/test", map[string]any{
		"provider": "brave", "api_key": candidate,
	}, cookie, nil)
	decodeRecorder(t, invalid, &testResult)
	if invalid.Code != http.StatusOK || testResult.OK || testResult.Status != "invalid_request" {
		t.Fatalf("unsupported provider should be rejected without contacting upstream: %d %+v", invalid.Code, testResult)
	}

	// 换钥：替换 tavily，其他服务商保持原密文；后续搜索立即使用新密钥。
	rotatedKey := "fixture-" + uuid.NewString()
	rotated := doJSON(t, handler, http.MethodPut, "/api/v1/agent/web-search", map[string]any{
		"enabled":        true,
		"provider_order": []string{"tavily", "exa"},
		"api_keys":       map[string]string{"tavily": rotatedKey},
		"clear_api_keys": []string{},
	}, cookie, nil)
	if rotated.Code != http.StatusOK {
		t.Fatalf("rotate key status=%d body=%s", rotated.Code, rotated.Body.String())
	}
	assertBodyOmitsKeys(t, rotated.Body.String(), rotatedKey, exaKey)
	decodeRecorder(t, rotated, &settings)
	if !settings.Configured["tavily"] || !settings.Configured["exa"] {
		t.Fatalf("rotation should keep exa key: %+v", settings)
	}
	if _, err := service.Search(ctx, workspaceID, "after rotate", 2); err != nil {
		t.Fatalf("search after rotation: %v", err)
	}
	calls = upstream.snapshot()
	last := calls[len(calls)-1]
	if last != (webSearchFakeCall{provider: "tavily", key: rotatedKey}) {
		t.Fatalf("rotated key should be used for subsequent searches, got %+v", last)
	}

	// 删除 exa 密钥：仅剩 tavily；再删除 tavily 后工作区不再启用工具。
	clearedExa := doJSON(t, handler, http.MethodPut, "/api/v1/agent/web-search", map[string]any{
		"enabled":        true,
		"provider_order": []string{"tavily", "exa"},
		"clear_api_keys": []string{"exa"},
	}, cookie, nil)
	if clearedExa.Code != http.StatusOK {
		t.Fatalf("clear exa status=%d body=%s", clearedExa.Code, clearedExa.Body.String())
	}
	decodeRecorder(t, clearedExa, &settings)
	if settings.Configured["exa"] || !settings.Configured["tavily"] || strings.Join(settings.ActiveProviders, ",") != "tavily" {
		t.Fatalf("unexpected settings after clearing exa: %+v", settings)
	}
	clearedTavily := doJSON(t, handler, http.MethodPut, "/api/v1/agent/web-search", map[string]any{
		"enabled":        true,
		"provider_order": []string{"tavily", "exa"},
		"clear_api_keys": []string{"tavily"},
	}, cookie, nil)
	if clearedTavily.Code != http.StatusOK {
		t.Fatalf("clear tavily status=%d body=%s", clearedTavily.Code, clearedTavily.Body.String())
	}
	decodeRecorder(t, clearedTavily, &settings)
	if settings.Configured["tavily"] || len(settings.ActiveProviders) != 0 {
		t.Fatalf("unexpected settings after clearing all keys: %+v", settings)
	}
	if service.Available(ctx, workspaceID) {
		t.Fatal("clearing all keys should unmount web_search")
	}
	notConfigured := doJSON(t, handler, http.MethodPost, "/api/v1/agent/web-search/test", map[string]any{
		"provider": "tavily",
	}, cookie, nil)
	decodeRecorder(t, notConfigured, &testResult)
	if notConfigured.Code != http.StatusOK || testResult.OK || testResult.Status != "not_configured" {
		t.Fatalf("connection test without saved key should report not_configured: %d %+v", notConfigured.Code, testResult)
	}

	// 旧标签页带着已加载的工作区 A 草稿提交，但会话已切到其他工作区：拒绝保存和测试，避免密钥写到别的区。
	otherWorkspace, err := dataStore.CreateWorkspace(ctx, "Stale Tab Workspace")
	if err != nil {
		t.Fatalf("create stale tab workspace: %v", err)
	}
	otherSource, err := dataStore.CreateSource(ctx, otherWorkspace.ID, domain.SourceKindHuman, "Other Owner")
	if err != nil {
		t.Fatalf("create stale tab source: %v", err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO workspace_memberships (workspace_id, human_account_id, source_id, role, is_personal) VALUES ($1, $2, $3, 'owner', false)", otherWorkspace.ID, humanID, otherSource.ID); err != nil {
		t.Fatalf("add stale tab membership: %v", err)
	}
	if switchedOther := doJSON(t, handler, http.MethodPost, "/api/v1/workspaces/"+otherWorkspace.ID.String()+"/switch", map[string]any{}, cookie, nil); switchedOther.Code != http.StatusOK {
		t.Fatalf("switch to other workspace status=%d body=%s", switchedOther.Code, switchedOther.Body.String())
	}
	staleKey := "fixture-" + uuid.NewString()
	staleSave := doJSON(t, handler, http.MethodPut, "/api/v1/agent/web-search", map[string]any{
		"workspace_id": workspaceID.String(), "enabled": true, "provider_order": []string{"tavily"},
		"api_keys": map[string]string{"tavily": staleKey},
	}, cookie, nil)
	if staleSave.Code != http.StatusConflict || !strings.Contains(staleSave.Body.String(), "workspace_changed") {
		t.Fatalf("stale workspace save should be rejected: %d %s", staleSave.Code, staleSave.Body.String())
	}
	assertBodyOmitsKeys(t, staleSave.Body.String(), staleKey)
	staleTest := doJSON(t, handler, http.MethodPost, "/api/v1/agent/web-search/test", map[string]any{
		"workspace_id": workspaceID.String(), "provider": "tavily", "api_key": staleKey,
	}, cookie, nil)
	if staleTest.Code != http.StatusConflict || !strings.Contains(staleTest.Body.String(), "workspace_changed") {
		t.Fatalf("stale workspace test should be rejected: %d %s", staleTest.Code, staleTest.Body.String())
	}
	sameWorkspace := doJSON(t, handler, http.MethodPut, "/api/v1/agent/web-search", map[string]any{
		"workspace_id": otherWorkspace.ID.String(), "enabled": true, "provider_order": []string{"exa"},
		"api_keys": map[string]string{"exa": staleKey},
	}, cookie, nil)
	if sameWorkspace.Code != http.StatusOK {
		t.Fatalf("matching workspace save should pass: %d %s", sameWorkspace.Code, sameWorkspace.Body.String())
	}
	if switchedBack := doJSON(t, handler, http.MethodPost, "/api/v1/workspaces/"+workspaceID.String()+"/switch", map[string]any{}, cookie, nil); switchedBack.Code != http.StatusOK {
		t.Fatalf("switch back status=%d body=%s", switchedBack.Code, switchedBack.Body.String())
	}

	// 校验错误输入：返回 400 且不泄露密钥。
	badProvider := doJSON(t, handler, http.MethodPut, "/api/v1/agent/web-search", map[string]any{
		"enabled":        true,
		"provider_order": []string{"brave"},
	}, cookie, nil)
	if badProvider.Code != http.StatusBadRequest || !strings.Contains(badProvider.Body.String(), "invalid_web_search_settings") {
		t.Fatalf("unsupported provider should be rejected with 400: %d %s", badProvider.Code, badProvider.Body.String())
	}
	badKey := "fixture-" + uuid.NewString()
	badKeyResp := doJSON(t, handler, http.MethodPut, "/api/v1/agent/web-search", map[string]any{
		"enabled":        true,
		"provider_order": []string{"tavily"},
		"api_keys":       map[string]string{"tavily": badKey + "\nnext-line"},
	}, cookie, nil)
	if badKeyResp.Code != http.StatusBadRequest {
		t.Fatalf("key with newline should be rejected: %d %s", badKeyResp.Code, badKeyResp.Body.String())
	}
	assertBodyOmitsKeys(t, badKeyResp.Body.String(), badKey)

	// 权限：成员（非 owner）不能读取、修改或测试工作区联网搜索设置。
	if _, err := pool.Exec(ctx, "UPDATE workspace_memberships SET role='member' WHERE workspace_id=$1 AND human_account_id=$2", workspaceID, humanID); err != nil {
		t.Fatalf("demote to member: %v", err)
	}
	for _, request := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/agent/web-search", nil},
		{http.MethodPut, "/api/v1/agent/web-search", map[string]any{"enabled": true, "provider_order": []string{"tavily"}}},
		{http.MethodPost, "/api/v1/agent/web-search/test", map[string]any{"provider": "tavily", "api_key": tavilyKey}},
	} {
		response := doJSON(t, handler, request.method, request.path, request.body, cookie, nil)
		if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "owner_required") {
			t.Fatalf("member should be forbidden for %s %s: %d %s", request.method, request.path, response.Code, response.Body.String())
		}
	}
	if _, err := pool.Exec(ctx, "UPDATE workspace_memberships SET role='owner' WHERE workspace_id=$1 AND human_account_id=$2", workspaceID, humanID); err != nil {
		t.Fatalf("restore owner role: %v", err)
	}

	// 跨工作区隔离：同一账号在另一个工作区保存不同配置，两边互不可见、互不回落。
	originalKey := "fixture-" + uuid.NewString()
	restored := doJSON(t, handler, http.MethodPut, "/api/v1/agent/web-search", map[string]any{
		"enabled":        true,
		"provider_order": []string{"tavily"},
		"api_keys":       map[string]string{"tavily": originalKey},
	}, cookie, nil)
	if restored.Code != http.StatusOK {
		t.Fatalf("restore workspace settings status=%d body=%s", restored.Code, restored.Body.String())
	}

	otherWorkspace, err = dataStore.CreateWorkspace(ctx, "Other Web Search Workspace")
	if err != nil {
		t.Fatalf("create other workspace: %v", err)
	}
	otherSource, err = dataStore.CreateSource(ctx, otherWorkspace.ID, domain.SourceKindHuman, "Other Owner")
	if err != nil {
		t.Fatalf("create other workspace source: %v", err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO workspace_memberships (workspace_id, human_account_id, source_id, role, is_personal) VALUES ($1, $2, $3, 'owner', false)", otherWorkspace.ID, humanID, otherSource.ID); err != nil {
		t.Fatalf("add other workspace membership: %v", err)
	}
	switched := doJSON(t, handler, http.MethodPost, "/api/v1/workspaces/"+otherWorkspace.ID.String()+"/switch", map[string]any{}, cookie, nil)
	if switched.Code != http.StatusOK {
		t.Fatalf("switch workspace status=%d body=%s", switched.Code, switched.Body.String())
	}
	otherInitial := doJSON(t, handler, http.MethodGet, "/api/v1/agent/web-search", nil, cookie, nil)
	decodeRecorder(t, otherInitial, &settings)
	if len(settings.ActiveProviders) != 0 || settings.Configured["tavily"] {
		t.Fatalf("other workspace must not see first workspace settings: %+v", settings)
	}
	otherKey := "fixture-" + uuid.NewString()
	otherSaved := doJSON(t, handler, http.MethodPut, "/api/v1/agent/web-search", map[string]any{
		"enabled":        true,
		"provider_order": []string{"exa"},
		"api_keys":       map[string]string{"exa": otherKey},
	}, cookie, nil)
	if otherSaved.Code != http.StatusOK {
		t.Fatalf("save other workspace settings status=%d body=%s", otherSaved.Code, otherSaved.Body.String())
	}
	assertBodyOmitsKeys(t, otherSaved.Body.String(), otherKey, originalKey)
	if _, err := service.Search(ctx, otherWorkspace.ID, "other workspace query", 2); err != nil {
		t.Fatalf("other workspace search: %v", err)
	}
	calls = upstream.snapshot()
	last = calls[len(calls)-1]
	if last != (webSearchFakeCall{provider: "exa", key: otherKey}) {
		t.Fatalf("other workspace must use only its own key, got %+v", last)
	}
	// 切回原工作区，配置仍是原工作区自己的 tavily。
	back := doJSON(t, handler, http.MethodPost, "/api/v1/workspaces/"+workspaceID.String()+"/switch", map[string]any{}, cookie, nil)
	if back.Code != http.StatusOK {
		t.Fatalf("switch back status=%d body=%s", back.Code, back.Body.String())
	}
	backSettings := doJSON(t, handler, http.MethodGet, "/api/v1/agent/web-search", nil, cookie, nil)
	decodeRecorder(t, backSettings, &settings)
	if !settings.Configured["tavily"] || settings.Configured["exa"] || strings.Join(settings.ActiveProviders, ",") != "tavily" {
		t.Fatalf("switching back must show original workspace settings: %+v", settings)
	}
	otherSearch, err := service.Search(ctx, workspaceID, "first workspace again", 2)
	if err != nil || otherSearch.Provider != "tavily" {
		t.Fatalf("first workspace should still use its own tavily config: %+v err=%v", otherSearch, err)
	}
	calls = upstream.snapshot()
	last = calls[len(calls)-1]
	if last != (webSearchFakeCall{provider: "tavily", key: originalKey}) {
		t.Fatalf("first workspace must not borrow other workspace key, got %+v", last)
	}

	// 原始响应中任何位置都不包含明文密钥。
	for _, call := range calls {
		if call.key == "" {
			t.Fatal("upstream call without credential")
		}
	}
	raw, _ := json.Marshal(settings)
	if strings.Contains(string(raw), originalKey) || strings.Contains(string(raw), otherKey) {
		t.Fatalf("settings response leaked key: %s", raw)
	}
}
