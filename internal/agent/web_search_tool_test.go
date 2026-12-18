package agent

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/websearch"
)

func setWebSearchEnv(t *testing.T, keyName, credential string) {
	t.Helper()
	for _, key := range []string{
		"TAVILY_API_KEY", "EXA_API_KEY", "FIRECRAWL_API_KEY",
		websearch.EnvEnabled, websearch.EnvProviders,
	} {
		t.Setenv(key, "")
	}
	if keyName != "" {
		t.Setenv(keyName, credential)
	}
}

func builtInToolNamesWithWebSearch(t *testing.T, ctx store.AgentCardContext, service *websearch.Service) []string {
	t.Helper()
	tools, err := buildADKTools(attemptToolRuntime{context: ctx, webSearch: service})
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

func TestWebSearchToolMountedOnlyWhenConfigured(t *testing.T) {
	discussion := store.AgentCardContext{CardKind: domain.CardKindDiscussion}
	todo := store.AgentCardContext{CardKind: domain.CardKindTodo}
	ongoing := store.AgentCardContext{CardKind: domain.CardKindOngoing}
	proactive := store.AgentCardContext{
		CardKind:           domain.CardKindDiscussion,
		IsMainDiscussion:   true,
		IsBuiltInProactive: true,
	}

	setWebSearchEnv(t, "", "")
	unconfigured, err := websearch.NewFromEnv()
	if err != nil {
		t.Fatalf("build unconfigured service: %v", err)
	}
	if containsToolName(builtInToolNamesWithWebSearch(t, discussion, unconfigured), "web_search") {
		t.Fatal("web_search must be hidden when no provider is configured")
	}

	setWebSearchEnv(t, "TAVILY_API_KEY", "fixture-"+uuid.NewString())
	configured, err := websearch.NewFromEnv()
	if err != nil {
		t.Fatalf("build configured service: %v", err)
	}
	for name, ctx := range map[string]store.AgentCardContext{
		"discussion": discussion,
		"todo":       todo,
		"ongoing":    ongoing,
	} {
		if !containsToolName(builtInToolNamesWithWebSearch(t, ctx, configured), "web_search") {
			t.Errorf("web_search should be mounted for %s", name)
		}
	}
	if containsToolName(builtInToolNamesWithWebSearch(t, proactive, configured), "web_search") {
		t.Fatal("built-in proactive turn should not mount web_search in this phase")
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

	setWebSearchEnv(t, "TAVILY_API_KEY", "fixture-"+uuid.NewString())
	service, err := websearch.NewFromEnv()
	if err != nil {
		t.Fatalf("build configured service: %v", err)
	}
	runtime := attemptToolRuntime{webSearch: service}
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
