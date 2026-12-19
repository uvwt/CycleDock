package websearch

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/testdb"
)

type recordedCall struct {
	provider string
	key      string
}

type fakeUpstreams struct {
	mu    sync.Mutex
	calls []recordedCall
	// limitedKeys 中的密钥返回 429 + Retry-After，其余返回成功结果。
	limitedKeys map[string]bool
}

func (f *fakeUpstreams) record(provider, key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, recordedCall{provider: provider, key: key})
}

func (f *fakeUpstreams) snapshot() []recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedCall(nil), f.calls...)
}

func (f *fakeUpstreams) countProvider(provider string) int {
	count := 0
	for _, call := range f.snapshot() {
		if call.provider == provider {
			count++
		}
	}
	return count
}

func newFakeUpstreams(t *testing.T) (*fakeUpstreams, map[string]string) {
	t.Helper()
	upstreams := &fakeUpstreams{limitedKeys: map[string]bool{}}
	serverFor := func(provider string, keyOf func(*http.Request) string) *httptest.Server {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := keyOf(r)
			upstreams.record(provider, key)
			upstreams.mu.Lock()
			limited := upstreams.limitedKeys[key]
			upstreams.mu.Unlock()
			if limited {
				w.Header().Set("Retry-After", "60")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"detail":"rate limited"}`))
				return
			}
			switch provider {
			case "tavily":
				writeJSON(t, w, http.StatusOK, map[string]any{
					"results": []map[string]any{{"title": "tavily result", "url": "https://example.com/tavily", "content": "tavily snippet"}},
				})
			case "exa":
				writeJSON(t, w, http.StatusOK, map[string]any{
					"results": []map[string]any{{"title": "exa result", "url": "https://example.com/exa", "text": "exa snippet"}},
				})
			case "firecrawl":
				writeJSON(t, w, http.StatusOK, map[string]any{
					"success": true,
					"data": map[string]any{
						"web": []map[string]any{{"title": "firecrawl result", "url": "https://example.com/firecrawl", "description": "firecrawl snippet"}},
					},
				})
			}
		}))
		t.Cleanup(server.Close)
		return server
	}
	bearer := func(r *http.Request) string { return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") }
	tavily := serverFor("tavily", bearer)
	exa := serverFor("exa", func(r *http.Request) string { return r.Header.Get("x-api-key") })
	firecrawl := serverFor("firecrawl", bearer)
	return upstreams, map[string]string{"tavily": tavily.URL, "exa": exa.URL, "firecrawl": firecrawl.URL}
}

func TestWorkspaceWebSearchSettingsPersistIsolateAndApplyImmediately(t *testing.T) {
	ctx := context.Background()
	pool := testdb.OpenDefault(t)
	dataStore := store.New(pool)
	if err := dataStore.ConfigureModelEncryption(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))); err != nil {
		t.Fatalf("configure model encryption: %v", err)
	}
	wsA, err := dataStore.CreateWorkspace(ctx, "Web Search A")
	if err != nil {
		t.Fatalf("create workspace A: %v", err)
	}
	wsB, err := dataStore.CreateWorkspace(ctx, "Web Search B")
	if err != nil {
		t.Fatalf("create workspace B: %v", err)
	}
	wsUnconfigured, err := dataStore.CreateWorkspace(ctx, "Web Search Unconfigured")
	if err != nil {
		t.Fatalf("create unconfigured workspace: %v", err)
	}
	upstreams, endpoints := newFakeUpstreams(t)
	service, err := NewService(SettingsFromStore(dataStore), endpoints)
	if err != nil {
		t.Fatalf("new web search service: %v", err)
	}

	limitedKeyA := "fixture-" + uuid.NewString()
	exaKeyA := "fixture-" + uuid.NewString()
	tavilyKeyB := "fixture-" + uuid.NewString()
	rotatedKeyA := "fixture-" + uuid.NewString()
	upstreams.limitedKeys[limitedKeyA] = true

	// 1. 未配置工作区：不启用、不挂载、不发任何上游请求。
	if service.Available(ctx, wsUnconfigured.ID) {
		t.Fatal("unconfigured workspace must not expose web_search")
	}
	if _, err := service.Search(ctx, wsUnconfigured.ID, "query", 3); err == nil {
		t.Fatal("unconfigured workspace search must fail")
	}

	// 2. 保存工作区 A：开启 + 优先级 tavily→exa + 两家密钥。
	savedA, err := dataStore.SaveWebSearchSettings(ctx, wsA.ID, store.WebSearchInput{
		Enabled:       true,
		ProviderOrder: []string{"tavily", "exa"},
		APIKeys:       map[string]string{"tavily": limitedKeyA, "exa": exaKeyA},
	})
	if err != nil {
		t.Fatalf("save workspace A settings: %v", err)
	}
	if !savedA.Enabled || savedA.Configured["tavily"] != true || savedA.Configured["exa"] != true || savedA.Configured["firecrawl"] {
		t.Fatalf("unexpected workspace A settings: %+v", savedA)
	}
	// 3. 保存工作区 B：开启 + 仅 tavily。
	if _, err := dataStore.SaveWebSearchSettings(ctx, wsB.ID, store.WebSearchInput{
		Enabled:       true,
		ProviderOrder: []string{"tavily"},
		APIKeys:       map[string]string{"tavily": tavilyKeyB},
	}); err != nil {
		t.Fatalf("save workspace B settings: %v", err)
	}

	// 4. 工作区 A：tavily 429 → 冷却 → 切换 exa；请求携带 A 自己的密钥。
	respA, err := service.Search(ctx, wsA.ID, "workspace a query", 2)
	if err != nil {
		t.Fatalf("workspace A search: %v", err)
	}
	if respA.Provider != "exa" || len(respA.Results) != 1 || respA.Results[0].Title != "exa result" {
		t.Fatalf("workspace A should fail over to exa, got %+v", respA)
	}
	if respA.Notice != untrustedResultNotice {
		t.Fatalf("response must keep untrusted notice, got %q", respA.Notice)
	}
	calls := upstreams.snapshot()
	if len(calls) != 2 || calls[0] != (recordedCall{provider: "tavily", key: limitedKeyA}) || calls[1] != (recordedCall{provider: "exa", key: exaKeyA}) {
		t.Fatalf("unexpected workspace A upstream attribution: %+v", calls)
	}

	// 5. 同一工作区后续调用共享配置和冷却：跳过限流的 tavily。
	respAgain, err := service.Search(ctx, wsA.ID, "workspace a query 2", 2)
	if err != nil || respAgain.Provider != "exa" {
		t.Fatalf("workspace A repeat should reuse cooldown and hit exa: %+v err=%v", respAgain, err)
	}
	if got := upstreams.countProvider("tavily"); got != 1 {
		t.Fatalf("workspace A cooldown should prevent a second tavily request, got %d", got)
	}

	// 6. 工作区 B 使用自己的配置与密钥，不受 A 冷却影响。
	respB, err := service.Search(ctx, wsB.ID, "workspace b query", 2)
	if err != nil {
		t.Fatalf("workspace B search: %v", err)
	}
	if respB.Provider != "tavily" || len(respB.Results) != 1 || respB.Results[0].Title != "tavily result" {
		t.Fatalf("workspace B should use its own tavily config, got %+v", respB)
	}
	calls = upstreams.snapshot()
	last := calls[len(calls)-1]
	if last != (recordedCall{provider: "tavily", key: tavilyKeyB}) {
		t.Fatalf("workspace B request must carry workspace B key, got %+v", last)
	}

	// 7. 已保存密钥可被服务端解密（连接测试用），未配置工作区返回 ErrNotFound。
	keyA, err := dataStore.WebSearchKey(ctx, wsA.ID, "tavily")
	if err != nil || keyA != limitedKeyA {
		t.Fatalf("saved workspace A key should decrypt for server-side use, got %q err=%v", keyA, err)
	}
	if _, err := dataStore.WebSearchKey(ctx, wsUnconfigured.ID, "tavily"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unconfigured workspace should report ErrNotFound, got %v", err)
	}

	// 8. 换钥 + 清理冷却（保存后会调用 ResetWorkspace）：后续调用立即用新密钥，无需重启。
	if _, err := dataStore.SaveWebSearchSettings(ctx, wsA.ID, store.WebSearchInput{
		Enabled:       true,
		ProviderOrder: []string{"tavily", "exa"},
		APIKeys:       map[string]string{"tavily": rotatedKeyA},
	}); err != nil {
		t.Fatalf("rotate workspace A tavily key: %v", err)
	}
	service.ResetWorkspace(wsA.ID)
	respRotated, err := service.Search(ctx, wsA.ID, "after rotation", 2)
	if err != nil {
		t.Fatalf("search after rotation: %v", err)
	}
	if respRotated.Provider != "tavily" || respRotated.Results[0].Title != "tavily result" {
		t.Fatalf("rotation should take effect immediately and use healthy tavily, got %+v", respRotated)
	}
	calls = upstreams.snapshot()
	last = calls[len(calls)-1]
	if last != (recordedCall{provider: "tavily", key: rotatedKeyA}) {
		t.Fatalf("rotated request must use the new workspace A key, got %+v", last)
	}
	if before := upstreams.countProvider("exa"); before != 2 {
		t.Fatalf("exa should not be called when tavily recovered, got %d", before)
	}

	// 9. 清除 tavily 密钥：exa 仍可用，A 的请求只走 exa。
	clearedA, err := dataStore.SaveWebSearchSettings(ctx, wsA.ID, store.WebSearchInput{
		Enabled:       true,
		ProviderOrder: []string{"tavily", "exa"},
		ClearAPIKeys:  []string{"tavily"},
	})
	if err != nil {
		t.Fatalf("clear workspace A tavily key: %v", err)
	}
	if clearedA.Configured["tavily"] || !clearedA.Configured["exa"] {
		t.Fatalf("unexpected configured flags after clearing tavily: %+v", clearedA)
	}
	service.ResetWorkspace(wsA.ID)
	respCleared, err := service.Search(ctx, wsA.ID, "after clearing tavily", 2)
	if err != nil || respCleared.Provider != "exa" {
		t.Fatalf("search after clearing tavily should use exa only: %+v err=%v", respCleared, err)
	}
	if upstreams.countProvider("tavily") != 3 { // A(limited) + B(ok) + A(rotated)
		t.Fatalf("cleared tavily key must not be used again, got tavily calls=%d", upstreams.countProvider("tavily"))
	}

	// 10. 关闭工作区 A：不挂载、不请求；工作区 B 仍正常。
	if _, err := dataStore.SaveWebSearchSettings(ctx, wsA.ID, store.WebSearchInput{
		Enabled:       false,
		ProviderOrder: []string{"tavily", "exa"},
	}); err != nil {
		t.Fatalf("disable workspace A: %v", err)
	}
	service.ResetWorkspace(wsA.ID)
	if service.Available(ctx, wsA.ID) {
		t.Fatal("disabled workspace must not expose web_search")
	}
	totalBefore := len(upstreams.snapshot())
	if _, err := service.Search(ctx, wsA.ID, "disabled query", 2); err == nil || !strings.Contains(err.Error(), "未启用") {
		t.Fatalf("disabled workspace should return disabled error, got %v", err)
	}
	if len(upstreams.snapshot()) != totalBefore {
		t.Fatal("disabled workspace must not send upstream requests")
	}
	if !service.Available(ctx, wsB.ID) {
		t.Fatal("disabling workspace A must not affect workspace B")
	}

	// 11. 校验非法输入。
	if _, err := dataStore.SaveWebSearchSettings(ctx, wsA.ID, store.WebSearchInput{
		Enabled: true, ProviderOrder: []string{"brave"},
	}); err == nil {
		t.Fatal("unsupported provider must be rejected")
	}
	if _, err := dataStore.SaveWebSearchSettings(ctx, wsA.ID, store.WebSearchInput{
		Enabled: true, ProviderOrder: []string{"tavily"},
		APIKeys:      map[string]string{"tavily": "fixture-new"},
		ClearAPIKeys: []string{"tavily"},
	}); err == nil {
		t.Fatal("setting and clearing the same provider key together must be rejected")
	}
}

func TestWebSearchConnectionTestWithSavedWorkspaceKey(t *testing.T) {
	ctx := context.Background()
	pool := testdb.OpenDefault(t)
	dataStore := store.New(pool)
	if err := dataStore.ConfigureModelEncryption(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))); err != nil {
		t.Fatalf("configure model encryption: %v", err)
	}
	wsA, err := dataStore.CreateWorkspace(ctx, "Connection Test A")
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	wsB, err := dataStore.CreateWorkspace(ctx, "Connection Test B")
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	upstreams, endpoints := newFakeUpstreams(t)
	service, err := NewService(SettingsFromStore(dataStore), endpoints)
	if err != nil {
		t.Fatalf("new web search service: %v", err)
	}

	savedKey := "fixture-" + uuid.NewString()
	if _, err := dataStore.SaveWebSearchSettings(ctx, wsA.ID, store.WebSearchInput{
		Enabled: true, ProviderOrder: []string{"tavily", "exa"},
		APIKeys: map[string]string{"tavily": savedKey},
	}); err != nil {
		t.Fatalf("save workspace A settings: %v", err)
	}

	// 用已保存密钥测试（即使工作区尚未开启也允许读取本工作区自己的凭据）。
	key, err := dataStore.WebSearchKey(ctx, wsA.ID, "tavily")
	if err != nil {
		t.Fatalf("load saved key: %v", err)
	}
	result := service.TestProvider(ctx, "tavily", key)
	if !result.OK || result.Status != "ok" {
		t.Fatalf("connection test with saved key should succeed, got %+v", result)
	}
	calls := upstreams.snapshot()
	if len(calls) != 1 || calls[0] != (recordedCall{provider: "tavily", key: savedKey}) {
		t.Fatalf("connection test must use workspace A saved key, got %+v", calls)
	}
	// 工作区 B 没有保存密钥，不应能取到 A 的凭据。
	if _, err := dataStore.WebSearchKey(ctx, wsB.ID, "tavily"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("workspace B must not see workspace A key, got %v", err)
	}
	// 连接测试不会写入配置、不会消耗/污染冷却。
	settingsB, err := dataStore.GetWebSearchSettings(ctx, wsB.ID)
	if err != nil {
		t.Fatalf("read workspace B settings: %v", err)
	}
	if settingsB.Exists || len(settingsB.Configured) != 0 {
		t.Fatalf("connection test must not create settings for other workspace: %+v", settingsB)
	}
	if len(service.cooldowns) != 0 {
		t.Fatalf("connection test must not mutate cooldown state: %+v", service.cooldowns)
	}
}

func TestWebSearchCiphertextIsBoundToWorkspace(t *testing.T) {
	ctx := context.Background()
	pool := testdb.OpenDefault(t)
	dataStore := store.New(pool)
	if err := dataStore.ConfigureModelEncryption(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))); err != nil {
		t.Fatalf("configure model encryption: %v", err)
	}
	wsA, err := dataStore.CreateWorkspace(ctx, "Binding A")
	if err != nil {
		t.Fatalf("create workspace A: %v", err)
	}
	wsB, err := dataStore.CreateWorkspace(ctx, "Binding B")
	if err != nil {
		t.Fatalf("create workspace B: %v", err)
	}
	if _, err := dataStore.SaveWebSearchSettings(ctx, wsA.ID, store.WebSearchInput{
		Enabled: true, ProviderOrder: []string{"tavily"},
		APIKeys: map[string]string{"tavily": "fixture-" + uuid.NewString()},
	}); err != nil {
		t.Fatalf("save workspace A settings: %v", err)
	}
	// 模拟把 A 的密文直接搬到 B 的行里：AAD 绑定 workspace_id + provider，解密必须失败。
	query := sqldb.Rebind(pool.Dialect(), `
		INSERT INTO workspace_web_search_settings (workspace_id, enabled, provider_order, tavily_key_ciphertext, exa_key_ciphertext, firecrawl_key_ciphertext)
		SELECT $1, enabled, provider_order, tavily_key_ciphertext, exa_key_ciphertext, firecrawl_key_ciphertext
		FROM workspace_web_search_settings WHERE workspace_id = $2`)
	if _, err := pool.Exec(ctx, query, wsB.ID, wsA.ID); err != nil {
		t.Fatalf("copy ciphertext row: %v", err)
	}
	if _, err := dataStore.LoadWebSearchConfig(ctx, wsB.ID); err == nil {
		t.Fatal("ciphertext moved to another workspace must not decrypt")
	}
	if _, err := dataStore.LoadWebSearchConfig(ctx, wsA.ID); err != nil {
		t.Fatalf("workspace A own ciphertext should still decrypt: %v", err)
	}
}
