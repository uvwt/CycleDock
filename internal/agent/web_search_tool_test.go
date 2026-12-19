package agent

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/websearch"
)

// workspaceWebSearchSettings 模拟工作区级联网搜索配置，并记录每次解析请求的工作区归属。
type workspaceWebSearchSettings struct {
	mu        sync.Mutex
	enabled   map[uuid.UUID]bool
	keys      map[uuid.UUID]map[string]string
	loadErr   error
	requested []uuid.UUID
}

func newWorkspaceWebSearchSettings() *workspaceWebSearchSettings {
	return &workspaceWebSearchSettings{enabled: map[uuid.UUID]bool{}, keys: map[uuid.UUID]map[string]string{}}
}

func (s *workspaceWebSearchSettings) configure(workspaceID uuid.UUID, enabled bool, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enabled[workspaceID] = enabled
	if key != "" {
		s.keys[workspaceID] = map[string]string{"tavily": key}
	} else {
		s.keys[workspaceID] = map[string]string{}
	}
}

func (s *workspaceWebSearchSettings) loader() websearch.SettingsLoader {
	return func(ctx context.Context, workspaceID uuid.UUID) (websearch.Settings, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.requested = append(s.requested, workspaceID)
		if s.loadErr != nil {
			return websearch.Settings{}, s.loadErr
		}
		return websearch.Settings{
			Enabled: s.enabled[workspaceID],
			Order:   []string{"tavily", "exa", "firecrawl"},
			Keys:    s.keys[workspaceID],
		}, nil
	}
}

func (s *workspaceWebSearchSettings) requestedWorkspaces() []uuid.UUID {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]uuid.UUID(nil), s.requested...)
}

func mustNewWebSearchService(t *testing.T, loader websearch.SettingsLoader) *websearch.Service {
	t.Helper()
	service, err := websearch.NewService(loader, nil)
	if err != nil {
		t.Fatalf("new web search service: %v", err)
	}
	return service
}

func testWorkspaceWebSearchService(workspaceID uuid.UUID, enabled bool, key string, settings *workspaceWebSearchSettings) *websearch.Service {
	if settings == nil {
		settings = newWorkspaceWebSearchSettings()
	}
	settings.configure(workspaceID, enabled, key)
	service, err := websearch.NewService(settings.loader(), nil)
	if err != nil {
		panic(err)
	}
	return service
}

func builtInToolNamesWithWebSearch(t *testing.T, ctx store.AgentCardContext, service *websearch.Service) []string {
	t.Helper()
	tools, err := buildADKTools(context.Background(), attemptToolRuntime{context: ctx, webSearch: service})
	if err != nil {
		t.Fatalf("build tools: %v", err)
	}
	names := make([]string, 0, len(tools))
	for _, item := range tools {
		names = append(names, item.Name())
	}
	sort.Strings(names)
	return names
}

func containsToolName(names []string, target string) bool {
	for _, name := range names {
		if name == target {
			return true
		}
	}
	return false
}

func TestWebSearchToolMountedOnlyForConfiguredWorkspace(t *testing.T) {
	workspaceA := uuid.MustParse("11111111-1111-4111-8111-111111111111")
	workspaceB := uuid.MustParse("22222222-2222-4222-8222-222222222222")
	workspaceC := uuid.MustParse("33333333-3333-4333-8333-333333333333")

	settings := newWorkspaceWebSearchSettings()
	settings.configure(workspaceA, true, "fixture-"+uuid.NewString())
	settings.configure(workspaceB, true, "") // 开启但未保存任何服务商密钥
	settings.configure(workspaceC, false, "fixture-"+uuid.NewString())
	service := mustNewWebSearchService(t, settings.loader())

	contexts := func(workspaceID uuid.UUID) map[string]store.AgentCardContext {
		return map[string]store.AgentCardContext{
			"discussion": {WorkspaceID: workspaceID, CardKind: domain.CardKindDiscussion},
			"todo":       {WorkspaceID: workspaceID, CardKind: domain.CardKindTodo},
			"ongoing":    {WorkspaceID: workspaceID, CardKind: domain.CardKindOngoing},
			// 定时/主动轮次：使用所在工作区的联网搜索配置。
			"proactive": {WorkspaceID: workspaceID, CardKind: domain.CardKindDiscussion, IsMainDiscussion: true, IsBuiltInProactive: true},
		}
	}

	for name, ctx := range contexts(workspaceA) {
		if !containsToolName(builtInToolNamesWithWebSearch(t, ctx, service), "web_search") {
			t.Errorf("configured workspace A should mount web_search for %s", name)
		}
	}
	for name, ctx := range contexts(workspaceB) {
		if containsToolName(builtInToolNamesWithWebSearch(t, ctx, service), "web_search") {
			t.Errorf("workspace B without any provider key must hide web_search for %s", name)
		}
	}
	for name, ctx := range contexts(workspaceC) {
		if containsToolName(builtInToolNamesWithWebSearch(t, ctx, service), "web_search") {
			t.Errorf("disabled workspace C must hide web_search for %s", name)
		}
	}
	for _, ws := range settings.requestedWorkspaces() {
		if ws != workspaceA && ws != workspaceB && ws != workspaceC {
			t.Fatalf("workspace resolution must only use card workspace, saw %s", ws)
		}
	}

	// 未注入服务（例如非内置测试路径）时也不挂载。
	unwired, err := buildADKTools(context.Background(), attemptToolRuntime{context: contexts(workspaceA)["discussion"]})
	if err != nil {
		t.Fatalf("build tools without web search service: %v", err)
	}
	for _, item := range unwired {
		if item.Name() == "web_search" {
			t.Fatal("web_search must not be mounted without a configured service")
		}
	}
}

func TestWebSearchToolHandlerUsesCardWorkspace(t *testing.T) {
	workspaceA := uuid.MustParse("11111111-1111-4111-8111-111111111111")
	workspaceB := uuid.MustParse("22222222-2222-4222-8222-222222222222")
	// A 已开启但未保存任何密钥，B 未开启：两者都只解析自己工作区的配置，不联网也不串用 A。
	settings := newWorkspaceWebSearchSettings()
	settings.configure(workspaceA, true, "")
	settings.configure(workspaceB, false, "")
	service := mustNewWebSearchService(t, settings.loader())

	handler, err := (attemptToolRuntime{}).internalHandler("web_search")
	if err != nil {
		t.Fatalf("internal handler: %v", err)
	}
	result, err := handler(dummyToolContext{ctx: context.Background()}, map[string]any{"query": "example"})
	if err != nil {
		t.Fatalf("handler should return an error map instead of failing the turn: %v", err)
	}
	if message, _ := result["error"].(string); !strings.Contains(message, "未启用") {
		t.Fatalf("unexpected unconfigured message: %v", result)
	}

	runtime := attemptToolRuntime{
		context:   store.AgentCardContext{WorkspaceID: workspaceA},
		webSearch: service,
	}
	result, err = runtime.webSearchTool(dummyToolContext{ctx: context.Background()}, map[string]any{"query": "   "})
	if err != nil {
		t.Fatalf("input validation should stay a tool result: %v", err)
	}
	if message, _ := result["error"].(string); !strings.Contains(message, "不能为空") {
		t.Fatalf("expected empty-query error map, got %v", result)
	}
	result, err = runtime.webSearchTool(dummyToolContext{ctx: context.Background()}, map[string]any{"query": "example"})
	if err != nil {
		t.Fatalf("enabled workspace without keys should return an error map: %v", err)
	}
	if message, _ := result["error"].(string); !strings.Contains(message, "尚未配置") {
		t.Fatalf("workspace A should resolve its own enabled-but-unconfigured setting, got %v", result)
	}

	otherRuntime := attemptToolRuntime{
		context:   store.AgentCardContext{WorkspaceID: workspaceB},
		webSearch: service,
	}
	result, err = otherRuntime.webSearchTool(dummyToolContext{ctx: context.Background()}, map[string]any{"query": "example"})
	if err != nil {
		t.Fatalf("unconfigured workspace should return an error map: %v", err)
	}
	if message, _ := result["error"].(string); !strings.Contains(message, "未启用") {
		t.Fatalf("workspace B must resolve its own disabled setting, got %v", result)
	}

	requested := settings.requestedWorkspaces()
	if len(requested) == 0 {
		t.Fatal("expected service to resolve settings for the card workspace")
	}
	seenA, seenB := false, false
	for _, ws := range requested {
		if ws == workspaceA {
			seenA = true
		}
		if ws == workspaceB {
			seenB = true
		}
		if ws != workspaceA && ws != workspaceB {
			t.Fatalf("unexpected workspace resolved: %s", ws)
		}
	}
	if !seenA || !seenB {
		t.Fatalf("expected both card workspaces resolved, saw %v", requested)
	}
}

func TestWebSearchToolHandlerSurfacesLoaderFailureAsToolResult(t *testing.T) {
	workspaceID := uuid.MustParse("44444444-4444-4444-8444-444444444444")
	settings := newWorkspaceWebSearchSettings()
	settings.loadErr = errors.New("database unavailable: secret internal detail")
	service := mustNewWebSearchService(t, settings.loader())
	runtime := attemptToolRuntime{context: store.AgentCardContext{WorkspaceID: workspaceID}, webSearch: service}
	result, err := runtime.webSearchTool(dummyToolContext{ctx: context.Background()}, map[string]any{"query": "example"})
	if err != nil {
		t.Fatalf("loader failure should stay a tool result: %v", err)
	}
	message, _ := result["error"].(string)
	if !strings.Contains(message, "配置读取失败") || strings.Contains(message, "secret internal detail") {
		t.Fatalf("unexpected loader failure message: %q", message)
	}
}

func TestWebSearchToolDefinitionSchemaAndGuard(t *testing.T) {
	var found bool
	for _, definition := range internalToolDefinitions() {
		if definition.Function.Name != "web_search" {
			continue
		}
		found = true
		if !strings.Contains(definition.Function.Description, "untrusted") ||
			!strings.Contains(definition.Function.Description, "cite the original url") {
			t.Fatalf("web_search description should carry source/untrusted guidance: %s", definition.Function.Description)
		}
		required, _ := definition.Function.Parameters["required"].([]string)
		if len(required) != 1 || required[0] != "query" {
			t.Fatalf("web_search should only require query, got %v", definition.Function.Parameters["required"])
		}
		properties, _ := definition.Function.Parameters["properties"].(map[string]any)
		maxResults, _ := properties["max_results"].(map[string]any)
		if maxResults["type"] != "integer" || maxResults["minimum"] != 1 || maxResults["maximum"] != 10 {
			t.Fatalf("unexpected max_results schema: %#v", maxResults)
		}
	}
	if !found {
		t.Fatal("web_search definition is missing")
	}
	if !isSafeReadOnlyTool("web_search", map[string]any{"query": "example"}) {
		t.Fatal("web_search should be treated as a safe read-only built-in tool")
	}
}

func TestWebSearchToolHandlerReturnsActionableErrorMap(t *testing.T) {
	handler, err := (attemptToolRuntime{}).internalHandler("web_search")
	if err != nil {
		t.Fatalf("internal handler: %v", err)
	}
	result, err := handler(dummyToolContext{ctx: context.Background()}, map[string]any{"query": "example"})
	if err != nil {
		t.Fatalf("handler should return an error map instead of failing the turn: %v", err)
	}
	message, _ := result["error"].(string)
	if !strings.Contains(message, "未启用") {
		t.Fatalf("unexpected unconfigured message: %v", result)
	}

	service := testWorkspaceWebSearchService(uuid.MustParse("77777777-7777-4777-8777-777777777777"), true, "fixture-"+uuid.NewString(), nil)
	runtime := attemptToolRuntime{context: store.AgentCardContext{WorkspaceID: uuid.MustParse("77777777-7777-4777-8777-777777777777")}, webSearch: service}
	result, err = runtime.webSearchTool(dummyToolContext{ctx: context.Background()}, map[string]any{"query": "   "})
	if err != nil {
		t.Fatalf("input validation should stay a tool result: %v", err)
	}
	message, _ = result["error"].(string)
	if !strings.Contains(message, "不能为空") {
		t.Fatalf("expected empty-query error map, got %v", result)
	}
}

func TestWebSearchResultMap(t *testing.T) {
	mapped := webSearchResultMap(websearch.Response{
		Query:    "q",
		Provider: "tavily",
		Results: []websearch.Result{
			{Title: "T", URL: "https://example.com", Snippet: "S", Provider: "tavily"},
		},
		Notice: "untrusted",
	})
	if mapped["query"] != "q" || mapped["provider"] != "tavily" || mapped["notice"] != "untrusted" {
		t.Fatalf("unexpected mapped header: %v", mapped)
	}
	results, _ := mapped["results"].([]map[string]any)
	if len(results) != 1 {
		t.Fatalf("expected 1 mapped result, got %v", mapped["results"])
	}
	item := results[0]
	if item["title"] != "T" || item["url"] != "https://example.com" || item["snippet"] != "S" || item["provider"] != "tavily" {
		t.Fatalf("unexpected mapped item: %v", item)
	}
}
