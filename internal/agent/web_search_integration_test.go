package agent

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/testdb"
	"github.com/uvwt/CycleDock/internal/websearch"
)

type agentWebSearchCall struct {
	provider string
	key      string
}

type agentWebSearchUpstream struct {
	mu    sync.Mutex
	calls []agentWebSearchCall
	// limited 中的密钥返回 429 以触发故障切换。
	limited map[string]bool
}

func (u *agentWebSearchUpstream) recordAndCheck(provider, key string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.calls = append(u.calls, agentWebSearchCall{provider: provider, key: key})
	return u.limited[key]
}

func (u *agentWebSearchUpstream) snapshot() []agentWebSearchCall {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]agentWebSearchCall(nil), u.calls...)
}

func newAgentWebSearchUpstream(t *testing.T) (*agentWebSearchUpstream, map[string]string) {
	t.Helper()
	upstream := &agentWebSearchUpstream{limited: map[string]bool{}}
	serverFor := func(provider string, keyOf func(*http.Request) string) *httptest.Server {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if upstream.recordAndCheck(provider, keyOf(r)) {
				w.Header().Set("Retry-After", "120")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"detail":"rate limited"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch provider {
			case "tavily":
				_, _ = w.Write([]byte(`{"results":[{"title":"tavily title","url":"https://example.com/t","content":"tavily snippet"}]}`))
			default:
				_, _ = w.Write([]byte(`{"results":[{"title":"exa title","url":"https://example.com/e","text":"exa snippet"}]}`))
			}
		}))
		t.Cleanup(server.Close)
		return server
	}
	bearer := func(r *http.Request) string { return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") }
	tavily := serverFor("tavily", bearer)
	exa := serverFor("exa", func(r *http.Request) string { return r.Header.Get("x-api-key") })
	return upstream, map[string]string{"tavily": tavily.URL, "exa": exa.URL}
}

// TestWebSearchToolFollowsWorkspaceAcrossNormalAndScheduledTurns 在真实（隔离）数据库上验证：
// 普通轮次与定时/主动轮次都只使用卡片所在工作区的联网搜索配置，失败时按优先级切换，
// 未配置的工作区看不到工具也不会回落其他工作区的密钥。
func TestWebSearchToolFollowsWorkspaceAcrossNormalAndScheduledTurns(t *testing.T) {
	ctx := context.Background()
	pool := testdb.OpenDefault(t)
	dataStore := store.New(pool)
	if err := dataStore.ConfigureModelEncryption(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))); err != nil {
		t.Fatalf("configure model encryption: %v", err)
	}
	wsA, err := dataStore.CreateWorkspace(ctx, "Agent Web Search A")
	if err != nil {
		t.Fatalf("create workspace A: %v", err)
	}
	wsB, err := dataStore.CreateWorkspace(ctx, "Agent Web Search B")
	if err != nil {
		t.Fatalf("create workspace B: %v", err)
	}
	limitedKeyA := "fixture-" + uuid.NewString()
	exaKeyA := "fixture-" + uuid.NewString()
	upstream, endpoints := newAgentWebSearchUpstream(t)
	upstream.limited[limitedKeyA] = true

	service, err := websearch.NewService(websearch.SettingsFromStore(dataStore), endpoints)
	if err != nil {
		t.Fatalf("new web search service: %v", err)
	}
	if _, err := dataStore.SaveWebSearchSettings(ctx, wsA.ID, store.WebSearchInput{
		Enabled:       true,
		ProviderOrder: []string{"tavily", "exa"},
		APIKeys:       map[string]string{"tavily": limitedKeyA, "exa": exaKeyA},
	}); err != nil {
		t.Fatalf("save workspace A settings: %v", err)
	}

	normalDiscussion := store.AgentCardContext{WorkspaceID: wsA.ID, CardKind: domain.CardKindDiscussion}
	scheduledProactive := store.AgentCardContext{
		WorkspaceID: wsA.ID, CardKind: domain.CardKindDiscussion, IsMainDiscussion: true, IsBuiltInProactive: true,
	}
	for name, cardContext := range map[string]store.AgentCardContext{
		"normal":    normalDiscussion,
		"scheduled": scheduledProactive,
	} {
		if !containsToolName(builtInToolNamesWithWebSearch(t, cardContext, service), "web_search") {
			t.Fatalf("%s turn in configured workspace should mount web_search", name)
		}
		runtime := attemptToolRuntime{context: cardContext, webSearch: service}
		result, err := runtime.webSearchTool(dummyToolContext{ctx: ctx}, map[string]any{"query": "golang release"})
		if err != nil {
			t.Fatalf("%s turn handler should not fail the attempt: %v", name, err)
		}
		if message, failed := result["error"].(string); failed {
			t.Fatalf("%s turn web_search should succeed via failover, got error: %s", name, message)
		}
		if result["provider"] != "exa" {
			t.Fatalf("%s turn should fail over from rate-limited tavily to exa, got %v", name, result["provider"])
		}
		if notice, _ := result["notice"].(string); !strings.Contains(notice, "不可信") {
			t.Fatalf("%s turn must keep untrusted notice, got %q", name, notice)
		}
		items, _ := result["results"].([]map[string]any)
		if len(items) != 1 || items[0]["url"] != "https://example.com/e" {
			t.Fatalf("%s turn unexpected results: %v", name, result["results"])
		}
	}
	// 第一次普通轮次尝试限流的 tavily 并切换 exa；定时轮次复用工作区冷却，直接走 exa。
	calls := upstream.snapshot()
	if len(calls) != 3 {
		t.Fatalf("expected 3 upstream calls (tavily+exa, then exa), got %+v", calls)
	}
	if calls[0] != (agentWebSearchCall{provider: "tavily", key: limitedKeyA}) ||
		calls[1] != (agentWebSearchCall{provider: "exa", key: exaKeyA}) ||
		calls[2] != (agentWebSearchCall{provider: "exa", key: exaKeyA}) {
		t.Fatalf("unexpected upstream attribution: %+v", calls)
	}

	// 工作区 B 未配置：普通与定时轮次都不挂载，调用也明确失败且不产生上游请求。
	before := len(upstream.snapshot())
	for name, cardContext := range map[string]store.AgentCardContext{
		"normal":    {WorkspaceID: wsB.ID, CardKind: domain.CardKindDiscussion},
		"scheduled": {WorkspaceID: wsB.ID, CardKind: domain.CardKindDiscussion, IsMainDiscussion: true, IsBuiltInProactive: true},
	} {
		if containsToolName(builtInToolNamesWithWebSearch(t, cardContext, service), "web_search") {
			t.Fatalf("%s turn in unconfigured workspace must hide web_search", name)
		}
		runtime := attemptToolRuntime{context: cardContext, webSearch: service}
		result, err := runtime.webSearchTool(dummyToolContext{ctx: ctx}, map[string]any{"query": "golang release"})
		if err != nil {
			t.Fatalf("%s turn handler should return an error map: %v", name, err)
		}
		if message, _ := result["error"].(string); !strings.Contains(message, "未启用") && !strings.Contains(message, "尚未配置") {
			t.Fatalf("%s turn should explain workspace is not configured, got %v", name, result)
		}
	}
	if len(upstream.snapshot()) != before {
		t.Fatal("unconfigured workspace must never reach any search upstream")
	}
}
