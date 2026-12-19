package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

type testClock struct {
	now time.Time
}

func (c *testClock) Now() time.Time { return c.now }

func (c *testClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

// testWorkspaceID 是单元测试里默认使用的工作区；跨工作区隔离用例会另建工作区。
var testWorkspaceID = uuid.MustParse("11111111-1111-4111-8111-111111111111")

// testSettingsStore 模拟按工作区隔离的配置存储，并记录每个工作区被读取的次数。
type testSettingsStore struct {
	mu          sync.Mutex
	byWorkspace map[uuid.UUID]Settings
	loads       map[uuid.UUID]int
	loadErr     error
}

func newTestSettingsStore() *testSettingsStore {
	return &testSettingsStore{byWorkspace: map[uuid.UUID]Settings{}, loads: map[uuid.UUID]int{}}
}

func (s *testSettingsStore) set(workspaceID uuid.UUID, settings Settings) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byWorkspace[workspaceID] = settings
}

func (s *testSettingsStore) loader() SettingsLoader {
	return func(ctx context.Context, workspaceID uuid.UUID) (Settings, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.loads[workspaceID]++
		if s.loadErr != nil {
			return Settings{}, s.loadErr
		}
		settings, ok := s.byWorkspace[workspaceID]
		if !ok {
			return Settings{}, nil
		}
		return settings, nil
	}
}

// newTestService 用一组带假端点的服务商构造单工作区测试服务。
func newTestService(providers []configuredProvider, clock *testClock) *Service {
	settings := Settings{Enabled: true, Keys: map[string]string{}}
	endpoints := map[string]string{}
	for _, provider := range providers {
		settings.Order = append(settings.Order, provider.name)
		settings.Keys[provider.name] = provider.apiKey
		endpoints[provider.name] = provider.endpoint
	}
	store := newTestSettingsStore()
	store.set(testWorkspaceID, settings)
	service := newService(store.loader(), defaultHTTPClient(), clock.Now)
	service.endpoints = endpoints
	return service
}

func testProvider(name, endpoint, credential string) configuredProvider {
	definition := providerDefinitions[name]
	return configuredProvider{name: name, endpoint: endpoint, apiKey: credential, search: definition.search}
}

// testCredential 在运行时生成假凭据，避免把任何像真凭据的静态字符串写进仓库和测试夹具。
func testCredential() string {
	return "fixture-" + uuid.NewString()
}

func newFakeProvider(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return server, &hits
}

func writeJSON(t *testing.T, w http.ResponseWriter, status int, payload any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		t.Errorf("encode fake response: %v", err)
	}
}

func newTestClock() *testClock {
	return &testClock{now: time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)}
}

func TestSearchTavilyNormalizesResults(t *testing.T) {
	credential := testCredential()
	server, hits := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("unexpected method: %s", r.Method)
		}
		if r.Header.Get("Authorization") != "Bearer "+credential {
			t.Errorf("unexpected Authorization header")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		if body["query"] != "golang release notes" || body["max_results"] != float64(2) {
			t.Errorf("unexpected request payload: %v", body)
		}
		for key := range body {
			switch key {
			case "query", "max_results", "search_depth", "include_answer", "include_raw_content":
			default:
				t.Errorf("request sent unexpected field %q", key)
			}
		}
		writeJSON(t, w, http.StatusOK, map[string]any{"results": []map[string]any{
			{"title": "Go Releases", "url": "https://go.dev/doc/devel/release", "content": "Release notes\nfor Go."},
			{"title": "Go Blog", "url": "https://go.dev/blog/", "content": "The Go blog."},
			{"title": "Extra", "url": "https://example.com/extra", "content": "trimmed by max_results"},
		}})
	})

	service := newTestService([]configuredProvider{testProvider("tavily", server.URL, credential)}, newTestClock())
	resp, err := service.Search(context.Background(), testWorkspaceID, "  golang release notes  ", 2)
	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if resp.Provider != "tavily" || resp.Query != "golang release notes" {
		t.Fatalf("unexpected response header: %+v", resp)
	}
	if len(resp.Results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(resp.Results))
	}
	first := resp.Results[0]
	if first.Title != "Go Releases" || first.URL != "https://go.dev/doc/devel/release" ||
		first.Snippet != "Release notes for Go." || first.Provider != "tavily" {
		t.Fatalf("unexpected first result: %+v", first)
	}
	if resp.Notice == "" {
		t.Fatal("expected untrusted content notice")
	}
	encoded, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	if strings.Contains(string(encoded), credential) {
		t.Fatal("credential leaked into response")
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 upstream request, got %d", hits.Load())
	}
}

func TestSearchAdapterPayloads(t *testing.T) {
	t.Run("exa", func(t *testing.T) {
		credential := testCredential()
		server, _ := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("x-api-key") != credential {
				t.Errorf("missing exa api key header")
			}
			var body struct {
				Query      string `json:"query"`
				NumResults int    `json:"numResults"`
				Contents   struct {
					Text struct {
						MaxCharacters int `json:"maxCharacters"`
					} `json:"text"`
				} `json:"contents"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode exa request: %v", err)
			}
			if body.Query != "exa query" || body.NumResults != 3 || body.Contents.Text.MaxCharacters == 0 {
				t.Errorf("unexpected exa payload: %+v", body)
			}
			writeJSON(t, w, http.StatusOK, map[string]any{"results": []map[string]any{
				{"title": "Exa Result", "url": "https://example.com/exa", "text": "exa snippet"},
				{"title": "Exa Summary", "url": "https://example.com/exa-summary", "summary": "summary snippet"},
			}})
		})
		service := newTestService([]configuredProvider{testProvider("exa", server.URL, credential)}, newTestClock())
		resp, err := service.Search(context.Background(), testWorkspaceID, "exa query", 3)
		if err != nil {
			t.Fatalf("exa search failed: %v", err)
		}
		if resp.Provider != "exa" || len(resp.Results) != 2 {
			t.Fatalf("unexpected exa response: %+v", resp)
		}
		if resp.Results[0].Snippet != "exa snippet" || resp.Results[1].Snippet != "summary snippet" {
			t.Fatalf("unexpected exa snippets: %+v", resp.Results)
		}
	})

	t.Run("firecrawl-v2", func(t *testing.T) {
		credential := testCredential()
		server, _ := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+credential {
				t.Errorf("unexpected firecrawl Authorization header")
			}
			var body struct {
				Query string `json:"query"`
				Limit int    `json:"limit"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode firecrawl request: %v", err)
			}
			if body.Query != "firecrawl query" || body.Limit != 4 {
				t.Errorf("unexpected firecrawl payload: %+v", body)
			}
			writeJSON(t, w, http.StatusOK, map[string]any{
				"success": true,
				"data": map[string]any{"web": []map[string]any{
					{"title": "Firecrawl Result", "url": "https://example.com/firecrawl", "description": "firecrawl snippet"},
				}},
			})
		})
		service := newTestService([]configuredProvider{testProvider("firecrawl", server.URL, credential)}, newTestClock())
		resp, err := service.Search(context.Background(), testWorkspaceID, "firecrawl query", 4)
		if err != nil {
			t.Fatalf("firecrawl search failed: %v", err)
		}
		if resp.Provider != "firecrawl" || len(resp.Results) != 1 || resp.Results[0].Snippet != "firecrawl snippet" {
			t.Fatalf("unexpected firecrawl response: %+v", resp)
		}
	})
}

func TestParseFirecrawlItemsSupportsLegacyArray(t *testing.T) {
	items, err := parseFirecrawlItems(json.RawMessage(`[{"title":"Legacy","url":"https://example.com","description":"old shape"}]`))
	if err != nil || len(items) != 1 || items[0].Title != "Legacy" {
		t.Fatalf("unexpected legacy parse result: items=%+v err=%v", items, err)
	}
}

func TestSearchRateLimitHonorsRetryAfterAndSwitches(t *testing.T) {
	var limited atomic.Bool
	limited.Store(true)
	tavilyServer, tavilyHits := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if limited.Load() {
			w.Header().Set("Retry-After", "2")
			writeJSON(t, w, http.StatusTooManyRequests, map[string]any{"detail": "rate limited"})
			return
		}
		writeJSON(t, w, http.StatusOK, map[string]any{"results": []map[string]any{
			{"title": "Tavily OK", "url": "https://example.com/tavily", "content": "tavily snippet"},
		}})
	})
	exaServer, exaHits := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"results": []map[string]any{
			{"title": "Exa OK", "url": "https://example.com/exa", "text": "exa snippet"},
		}})
	})
	clock := newTestClock()
	service := newTestService([]configuredProvider{
		testProvider("tavily", tavilyServer.URL, testCredential()),
		testProvider("exa", exaServer.URL, testCredential()),
	}, clock)

	resp, err := service.Search(context.Background(), testWorkspaceID, "query", 1)
	if err != nil || resp.Provider != "exa" {
		t.Fatalf("expected failover to exa, got resp=%+v err=%v", resp, err)
	}
	if tavilyHits.Load() != 1 || exaHits.Load() != 1 {
		t.Fatalf("unexpected hit counts after first search: tavily=%d exa=%d", tavilyHits.Load(), exaHits.Load())
	}

	// 冷却期内再次搜索：不再请求限流中的服务商。
	resp, err = service.Search(context.Background(), testWorkspaceID, "query", 1)
	if err != nil || resp.Provider != "exa" {
		t.Fatalf("expected exa while tavily cools down, got resp=%+v err=%v", resp, err)
	}
	if tavilyHits.Load() != 1 || exaHits.Load() != 2 {
		t.Fatalf("tavily should stay skipped during Retry-After cooldown: tavily=%d exa=%d", tavilyHits.Load(), exaHits.Load())
	}

	// Retry-After 到期后恢复尝试首个服务商。
	limited.Store(false)
	clock.Advance(3 * time.Second)
	resp, err = service.Search(context.Background(), testWorkspaceID, "query", 1)
	if err != nil || resp.Provider != "tavily" {
		t.Fatalf("expected tavily after Retry-After expiry, got resp=%+v err=%v", resp, err)
	}
	if tavilyHits.Load() != 2 || exaHits.Load() != 2 {
		t.Fatalf("unexpected hit counts after recovery: tavily=%d exa=%d", tavilyHits.Load(), exaHits.Load())
	}
}

func TestSearchQuotaExhaustedSwitchesProvider(t *testing.T) {
	var exhausted atomic.Bool
	exhausted.Store(true)
	tavilyServer, tavilyHits := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if exhausted.Load() {
			writeJSON(t, w, http.StatusPaymentRequired, map[string]any{"error": "payment required"})
			return
		}
		writeJSON(t, w, http.StatusOK, map[string]any{"results": []map[string]any{
			{"title": "Tavily OK", "url": "https://example.com/tavily", "content": "tavily snippet"},
		}})
	})
	exaServer, exaHits := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"results": []map[string]any{
			{"title": "Exa OK", "url": "https://example.com/exa", "text": "exa snippet"},
		}})
	})
	clock := newTestClock()
	service := newTestService([]configuredProvider{
		testProvider("tavily", tavilyServer.URL, testCredential()),
		testProvider("exa", exaServer.URL, testCredential()),
	}, clock)

	resp, err := service.Search(context.Background(), testWorkspaceID, "query", 1)
	if err != nil || resp.Provider != "exa" {
		t.Fatalf("expected switch to exa when tavily quota is exhausted, got resp=%+v err=%v", resp, err)
	}
	_, _ = service.Search(context.Background(), testWorkspaceID, "query", 1)
	if tavilyHits.Load() != 1 || exaHits.Load() != 2 {
		t.Fatalf("quota exhausted provider must stay cooling down: tavily=%d exa=%d", tavilyHits.Load(), exaHits.Load())
	}

	exhausted.Store(false)
	clock.Advance(quotaCooldown + time.Second)
	resp, err = service.Search(context.Background(), testWorkspaceID, "query", 1)
	if err != nil || resp.Provider != "tavily" {
		t.Fatalf("expected tavily after quota cooldown, got resp=%+v err=%v", resp, err)
	}
}

func TestSearchSingleProviderDoesNotSwitch(t *testing.T) {
	server, hits := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "5")
		writeJSON(t, w, http.StatusTooManyRequests, map[string]any{"error": "rate limited"})
	})
	service := newTestService([]configuredProvider{
		testProvider("tavily", server.URL, testCredential()),
	}, newTestClock())

	for i := 0; i < 2; i++ {
		resp, err := service.Search(context.Background(), testWorkspaceID, "query", 3)
		if err == nil {
			t.Fatalf("expected error from single failing provider, got %+v", resp)
		}
		if !strings.Contains(err.Error(), "tavily") || !strings.Contains(err.Error(), "限流") {
			t.Fatalf("error should identify provider and failure kind: %v", err)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("single provider must not retry during cooldown, got %d requests", hits.Load())
	}
}

func TestSearchAllProvidersFailReturnsActionableError(t *testing.T) {
	tavilyCredential, exaCredential := testCredential(), testCredential()
	tavilyServer, tavilyHits := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusUnauthorized, map[string]any{"error": "invalid api key " + tavilyCredential})
	})
	exaServer, exaHits := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusInternalServerError, map[string]any{"error": "upstream internal error"})
	})
	clock := newTestClock()
	service := newTestService([]configuredProvider{
		testProvider("tavily", tavilyServer.URL, tavilyCredential),
		testProvider("exa", exaServer.URL, exaCredential),
	}, clock)

	resp, err := service.Search(context.Background(), testWorkspaceID, "query", 3)
	if err == nil {
		t.Fatalf("expected error when all providers fail, got %+v", resp)
	}
	if resp.Provider != "" || len(resp.Results) != 0 {
		t.Fatalf("all-failed search must not fabricate results: %+v", resp)
	}
	message := err.Error()
	for _, expected := range []string{"tavily", "凭据无效或无权限", "exa", "暂时不可用"} {
		if !strings.Contains(message, expected) {
			t.Errorf("error message %q should contain %q", message, expected)
		}
	}
	for _, leaked := range []string{tavilyCredential, exaCredential, "invalid api key", "upstream internal error"} {
		if strings.Contains(message, leaked) {
			t.Errorf("error message leaked upstream detail %q: %s", leaked, message)
		}
	}
	if tavilyHits.Load() != 1 || exaHits.Load() != 1 {
		t.Fatalf("unexpected hit counts: tavily=%d exa=%d", tavilyHits.Load(), exaHits.Load())
	}

	// 立即重试：两家都在冷却，不再发起网络请求。
	_, err = service.Search(context.Background(), testWorkspaceID, "query", 3)
	if err == nil || !strings.Contains(err.Error(), "冷却中") {
		t.Fatalf("expected cooldown error on immediate retry, got %v", err)
	}
	if tavilyHits.Load() != 1 || exaHits.Load() != 1 {
		t.Fatalf("cooldown providers must not be called: tavily=%d exa=%d", tavilyHits.Load(), exaHits.Load())
	}

	// 超过临时故障冷却后只重试 exa，tavily 的凭据冷却仍在。
	clock.Advance(temporaryCooldown + time.Second)
	_, _ = service.Search(context.Background(), testWorkspaceID, "query", 3)
	if tavilyHits.Load() != 1 || exaHits.Load() != 2 {
		t.Fatalf("temporary failure should cool down shorter than auth failure: tavily=%d exa=%d", tavilyHits.Load(), exaHits.Load())
	}

	clock.Advance(authCooldown + time.Second)
	_, _ = service.Search(context.Background(), testWorkspaceID, "query", 3)
	if tavilyHits.Load() != 2 {
		t.Fatalf("auth-cooled provider should eventually retry once: tavily=%d", tavilyHits.Load())
	}
}

func TestSearchProviderTimeoutIsBoundedAndFailsOver(t *testing.T) {
	slowServer, slowHits := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(300 * time.Millisecond):
		}
	})
	fastServer, _ := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"results": []map[string]any{
			{"title": "Exa OK", "url": "https://example.com/exa", "text": "exa snippet"},
		}})
	})
	service := newTestService([]configuredProvider{
		testProvider("tavily", slowServer.URL, testCredential()),
		testProvider("exa", fastServer.URL, testCredential()),
	}, newTestClock())
	service.providerTimeout = 50 * time.Millisecond

	start := time.Now()
	resp, err := service.Search(context.Background(), testWorkspaceID, "timeout query", 1)
	elapsed := time.Since(start)
	if err != nil || resp.Provider != "exa" {
		t.Fatalf("expected timeout to fail over to exa, got resp=%+v err=%v", resp, err)
	}
	if elapsed > time.Second {
		t.Fatalf("provider timeout was not bounded: %s", elapsed)
	}
	if slowHits.Load() != 1 {
		t.Fatalf("timeout provider should be called once, got %d", slowHits.Load())
	}
}

func TestSearchTimeoutWithoutFallbackReturnsError(t *testing.T) {
	slowServer, slowHits := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(300 * time.Millisecond):
		}
	})
	service := newTestService([]configuredProvider{
		testProvider("tavily", slowServer.URL, testCredential()),
	}, newTestClock())
	service.providerTimeout = 50 * time.Millisecond

	if _, err := service.Search(context.Background(), testWorkspaceID, "timeout query", 1); err == nil || !strings.Contains(err.Error(), "请求超时") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if _, err := service.Search(context.Background(), testWorkspaceID, "timeout query", 1); err == nil || !strings.Contains(err.Error(), "冷却中") {
		t.Fatalf("expected cooldown error on immediate retry, got %v", err)
	}
	if slowHits.Load() != 1 {
		t.Fatalf("timed-out provider must not be retried in a loop, got %d requests", slowHits.Load())
	}
}

func TestSearchBlocksUnsafeRedirect(t *testing.T) {
	redirectServer, redirectHits := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "file:///etc/passwd")
		w.WriteHeader(http.StatusFound)
	})
	fallbackServer, _ := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"results": []map[string]any{
			{"title": "Exa OK", "url": "https://example.com/exa", "text": "exa snippet"},
		}})
	})
	service := newTestService([]configuredProvider{
		testProvider("tavily", redirectServer.URL, testCredential()),
		testProvider("exa", fallbackServer.URL, testCredential()),
	}, newTestClock())

	resp, err := service.Search(context.Background(), testWorkspaceID, "redirect query", 1)
	if err != nil || resp.Provider != "exa" {
		t.Fatalf("unsafe redirect should fail the provider and switch, got resp=%+v err=%v", resp, err)
	}
	if redirectHits.Load() != 1 {
		t.Fatalf("redirecting provider should be called once, got %d", redirectHits.Load())
	}
}

func TestSearchSanitizesResultFields(t *testing.T) {
	longTitle := strings.Repeat("标", maxTitleRunes+30)
	longSnippet := strings.Repeat("文", maxSnippetRunes+30)
	server, _ := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"results": []map[string]any{
			{"title": "Bad JS", "url": "javascript:alert(1)", "content": "dropped"},
			{"title": "Bad FTP", "url": "ftp://example.com/file", "content": "dropped"},
			{"title": "With Userinfo", "url": "https://user:pass@example.com/doc", "content": "kept"},
			{"title": "Duplicate", "url": "https://example.com/doc", "content": "deduped"},
			{"title": longTitle, "url": "https://example.com/long", "content": longSnippet},
			{"title": "", "url": "https://example.com/untitled", "content": "no title"},
		}})
	})
	service := newTestService([]configuredProvider{
		testProvider("tavily", server.URL, testCredential()),
	}, newTestClock())

	resp, err := service.Search(context.Background(), testWorkspaceID, "sanitize", 10)
	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if len(resp.Results) != 3 {
		t.Fatalf("expected 3 sanitized results, got %d: %+v", len(resp.Results), resp.Results)
	}
	if resp.Results[0].URL != "https://example.com/doc" || resp.Results[0].Title != "With Userinfo" {
		t.Fatalf("userinfo must be stripped while keeping the link: %+v", resp.Results[0])
	}
	if utf8.RuneCountInString(resp.Results[1].Title) > maxTitleRunes+1 || !strings.HasSuffix(resp.Results[1].Title, "…") {
		t.Fatalf("long title should be truncated: runes=%d", utf8.RuneCountInString(resp.Results[1].Title))
	}
	if utf8.RuneCountInString(resp.Results[1].Snippet) > maxSnippetRunes+1 || !strings.HasSuffix(resp.Results[1].Snippet, "…") {
		t.Fatalf("long snippet should be truncated: runes=%d", utf8.RuneCountInString(resp.Results[1].Snippet))
	}
	if resp.Results[2].Title != "https://example.com/untitled" {
		t.Fatalf("untitled result should fall back to its URL: %+v", resp.Results[2])
	}
}

func TestSearchMalformedAndOversizedResponsesFailOver(t *testing.T) {
	for _, test := range []struct {
		name    string
		handler http.HandlerFunc
	}{
		{
			name: "malformed-json",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"results":"not-an-array"}`))
			},
		},
		{
			name: "oversized-response",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(bytes.Repeat([]byte("a"), maxProviderRespBytes+1))
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			badServer, badHits := newFakeProvider(t, test.handler)
			goodServer, _ := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSON(t, w, http.StatusOK, map[string]any{"results": []map[string]any{
					{"title": "Exa OK", "url": "https://example.com/exa", "text": "exa snippet"},
				}})
			})
			service := newTestService([]configuredProvider{
				testProvider("tavily", badServer.URL, testCredential()),
				testProvider("exa", goodServer.URL, testCredential()),
			}, newTestClock())

			resp, err := service.Search(context.Background(), testWorkspaceID, "query", 1)
			if err != nil || resp.Provider != "exa" {
				t.Fatalf("expected fallback after %s, got resp=%+v err=%v", test.name, resp, err)
			}
			// 结构异常按临时故障短期冷却，紧接着的搜索不再打坏服务商。
			_, _ = service.Search(context.Background(), testWorkspaceID, "query", 1)
			if badHits.Load() != 1 {
				t.Fatalf("malformed provider should be cooled down, got %d hits", badHits.Load())
			}
		})
	}
}

func TestSearchInputValidationAndResultLimit(t *testing.T) {
	var lastMax atomic.Int32
	server, hits := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MaxResults int `json:"max_results"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		lastMax.Store(int32(body.MaxResults))
		writeJSON(t, w, http.StatusOK, map[string]any{"results": []map[string]any{}})
	})
	service := newTestService([]configuredProvider{
		testProvider("tavily", server.URL, testCredential()),
	}, newTestClock())

	if _, err := service.Search(context.Background(), testWorkspaceID, "   ", 3); err == nil || !strings.Contains(err.Error(), "不能为空") {
		t.Fatalf("expected empty-query error, got %v", err)
	}
	tooLong := strings.Repeat("长", maxQueryRunes+1)
	if _, err := service.Search(context.Background(), testWorkspaceID, tooLong, 3); err == nil || !strings.Contains(err.Error(), "过长") {
		t.Fatalf("expected oversized-query error, got %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("invalid input must not reach providers, got %d hits", hits.Load())
	}

	if _, err := service.Search(context.Background(), testWorkspaceID, "ok", 0); err != nil {
		t.Fatalf("search with default size failed: %v", err)
	}
	if lastMax.Load() != DefaultMaxResults {
		t.Fatalf("expected default max_results %d, got %d", DefaultMaxResults, lastMax.Load())
	}
	if _, err := service.Search(context.Background(), testWorkspaceID, "ok", 100); err != nil {
		t.Fatalf("search with oversized limit failed: %v", err)
	}
	if lastMax.Load() != MaxResultsLimit {
		t.Fatalf("expected clamped max_results %d, got %d", MaxResultsLimit, lastMax.Load())
	}
}

func TestServiceUsesWorkspaceSettingsAndIsolatesWorkspaces(t *testing.T) {
	workspaceA := uuid.MustParse("11111111-1111-4111-8111-111111111111")
	workspaceB := uuid.MustParse("22222222-2222-4222-8222-222222222222")
	credentialA := testCredential()
	credentialB := testCredential()

	type hitLog struct {
		mu     sync.Mutex
		tokens []string
		labels []string
	}
	var hits hitLog
	record := func(label, token string) {
		hits.mu.Lock()
		defer hits.mu.Unlock()
		hits.labels = append(hits.labels, label)
		hits.tokens = append(hits.tokens, token)
	}

	tavilyA, _ := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		record("tavily-a", r.Header.Get("Authorization"))
		writeJSON(t, w, http.StatusOK, map[string]any{
			"results": []map[string]any{{"title": "A result", "url": "https://example.com/a", "content": "from workspace A"}},
		})
	})
	exaB, _ := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		record("exa-b", r.Header.Get("x-api-key"))
		writeJSON(t, w, http.StatusOK, map[string]any{
			"results": []map[string]any{{"title": "B result", "url": "https://example.com/b", "text": "from workspace B"}},
		})
	})

	store := newTestSettingsStore()
	store.set(workspaceA, Settings{Enabled: true, Order: []string{"tavily", "exa"}, Keys: map[string]string{"tavily": credentialA}})
	store.set(workspaceB, Settings{Enabled: true, Order: []string{"exa", "tavily"}, Keys: map[string]string{"exa": credentialB}})

	service := newService(store.loader(), defaultHTTPClient(), newTestClock().Now)
	service.endpoints = map[string]string{"tavily": tavilyA.URL, "exa": exaB.URL}

	if !service.Available(context.Background(), workspaceA) || !service.Available(context.Background(), workspaceB) {
		t.Fatal("both configured workspaces should be available")
	}
	if got := strings.Join(service.ProviderNames(context.Background(), workspaceA), ","); got != "tavily" {
		t.Fatalf("workspace A should only route to its configured tavily provider, got %s", got)
	}
	if got := strings.Join(service.ProviderNames(context.Background(), workspaceB), ","); got != "exa" {
		t.Fatalf("workspace B should only route to its configured exa provider, got %s", got)
	}

	respA, err := service.Search(context.Background(), workspaceA, "query shared by both", 3)
	if err != nil {
		t.Fatalf("workspace A search: %v", err)
	}
	if respA.Provider != "tavily" || len(respA.Results) != 1 || respA.Results[0].Title != "A result" {
		t.Fatalf("unexpected workspace A response: %+v", respA)
	}
	respB, err := service.Search(context.Background(), workspaceB, "query shared by both", 3)
	if err != nil {
		t.Fatalf("workspace B search: %v", err)
	}
	if respB.Provider != "exa" || len(respB.Results) != 1 || respB.Results[0].Title != "B result" {
		t.Fatalf("unexpected workspace B response: %+v", respB)
	}

	hits.mu.Lock()
	defer hits.mu.Unlock()
	if len(hits.tokens) != 2 {
		t.Fatalf("expected exactly two upstream calls (one per workspace), got %d", len(hits.tokens))
	}
	if hits.labels[0] != "tavily-a" || hits.tokens[0] != "Bearer "+credentialA {
		t.Fatalf("workspace A request must use only workspace A credential, got %s / %q", hits.labels[0], hits.tokens[0])
	}
	if hits.labels[1] != "exa-b" || hits.tokens[1] != credentialB {
		t.Fatalf("workspace B request must use only workspace B credential, got %s / %q", hits.labels[1], hits.tokens[1])
	}
}

func TestWorkspaceWithoutConfigIsDisabledAndNeverFallsBack(t *testing.T) {
	configuredWorkspace := uuid.MustParse("11111111-1111-4111-8111-111111111111")
	emptyWorkspace := uuid.MustParse("33333333-3333-4333-8333-333333333333")
	disabledWorkspace := uuid.MustParse("44444444-4444-4444-8444-444444444444")
	credential := testCredential()
	server, hits := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{
			"results": []map[string]any{{"title": "ok", "url": "https://example.com/ok", "content": "ok"}},
		})
	})

	store := newTestSettingsStore()
	store.set(configuredWorkspace, Settings{Enabled: true, Order: []string{"tavily"}, Keys: map[string]string{"tavily": credential}})
	store.set(disabledWorkspace, Settings{Enabled: false, Order: []string{"tavily"}, Keys: map[string]string{"tavily": credential}})
	service := newService(store.loader(), defaultHTTPClient(), newTestClock().Now)
	service.endpoints = map[string]string{"tavily": server.URL}

	if service.Available(context.Background(), emptyWorkspace) {
		t.Fatal("workspace without saved settings must not expose web_search")
	}
	if service.Available(context.Background(), disabledWorkspace) {
		t.Fatal("disabled workspace must not expose web_search")
	}
	if _, err := service.Search(context.Background(), emptyWorkspace, "query", 3); err == nil || !strings.Contains(err.Error(), "未启用") {
		t.Fatalf("expected disabled/unconfigured error for empty workspace, got %v", err)
	}
	if _, err := service.Search(context.Background(), disabledWorkspace, "query", 3); err == nil || !strings.Contains(err.Error(), "未启用") {
		t.Fatalf("expected disabled error, got %v", err)
	}
	if _, err := service.Search(context.Background(), uuid.Nil, "query", 3); err == nil {
		t.Fatal("search without trusted workspace must fail instead of using any global config")
	}
	if hits.Load() != 0 {
		t.Fatalf("unconfigured or disabled workspace must not call any provider, got %d calls", hits.Load())
	}
	// 已配置工作区仍按自己的凭据工作，说明上面的失败没有污染共享冷却或配置。
	if _, err := service.Search(context.Background(), configuredWorkspace, "query", 3); err != nil {
		t.Fatalf("configured workspace should still work: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected exactly one upstream call, got %d", hits.Load())
	}
}

func TestCoolingStateIsSharedWithinWorkspaceAndIsolatedAcrossWorkspaces(t *testing.T) {
	workspaceA := uuid.MustParse("11111111-1111-4111-8111-111111111111")
	workspaceB := uuid.MustParse("22222222-2222-4222-8222-222222222222")
	credentialA := testCredential()
	credentialB := testCredential()
	clock := newTestClock()

	limited, limitedHits := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"detail":{"error":"rate limited"}}`))
	})
	healthy, healthyHits := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{
			"results": []map[string]any{{"title": "ok", "url": "https://example.com/ok", "content": "ok"}},
		})
	})

	store := newTestSettingsStore()
	store.set(workspaceA, Settings{Enabled: true, Order: []string{"tavily", "exa"}, Keys: map[string]string{"tavily": credentialA, "exa": credentialA}})
	store.set(workspaceB, Settings{Enabled: true, Order: []string{"tavily", "exa"}, Keys: map[string]string{"tavily": credentialB, "exa": credentialB}})
	service := newService(store.loader(), defaultHTTPClient(), clock.Now)
	service.endpoints = map[string]string{"tavily": limited.URL, "exa": healthy.URL}

	if _, err := service.Search(context.Background(), workspaceA, "query", 1); err != nil {
		t.Fatalf("first workspace A search should fail over to exa: %v", err)
	}
	if limitedHits.Load() != 1 || healthyHits.Load() != 1 {
		t.Fatalf("expected tavily then exa for workspace A, got %d/%d", limitedHits.Load(), healthyHits.Load())
	}

	// 同一工作区的后续调用共享冷却：不再打限流的 tavily，直接走 exa。
	resp, err := service.Search(context.Background(), workspaceA, "query", 1)
	if err != nil {
		t.Fatalf("second workspace A search: %v", err)
	}
	if resp.Provider != "exa" || limitedHits.Load() != 1 || healthyHits.Load() != 2 {
		t.Fatalf("workspace A should reuse its cooldown, got provider=%s hits=%d/%d", resp.Provider, limitedHits.Load(), healthyHits.Load())
	}

	// 另一个工作区有独立冷却，仍会先尝试自己的 tavily。
	respB, err := service.Search(context.Background(), workspaceB, "query", 1)
	if err != nil {
		t.Fatalf("workspace B search: %v", err)
	}
	if respB.Provider != "exa" || limitedHits.Load() != 2 || healthyHits.Load() != 3 {
		t.Fatalf("workspace B should try its own tavily first, got provider=%s hits=%d/%d", respB.Provider, limitedHits.Load(), healthyHits.Load())
	}
	// 再次调用 workspace B 时也进入自己的冷却（同工作区共享）。
	if _, err := service.Search(context.Background(), workspaceB, "query", 1); err != nil {
		t.Fatalf("workspace B repeat search: %v", err)
	}
	if limitedHits.Load() != 2 || healthyHits.Load() != 4 {
		t.Fatalf("workspace B should reuse its own cooldown, got hits=%d/%d", limitedHits.Load(), healthyHits.Load())
	}

	// 保存/换钥后清理 workspace A 冷却，下一次调用立即重新尝试 tavily。
	service.ResetWorkspace(workspaceA)
	_, _ = service.Search(context.Background(), workspaceA, "query", 1)
	if limitedHits.Load() != 3 {
		t.Fatalf("ResetWorkspace should clear only the target workspace cooldown, got tavily hits=%d", limitedHits.Load())
	}

	// workspace B 的冷却不受 ResetWorkspace(workspaceA) 影响。
	_, _ = service.Search(context.Background(), workspaceB, "query", 1)
	if limitedHits.Load() != 3 {
		t.Fatalf("workspace B cooldown must survive workspace A reset, got tavily hits=%d", limitedHits.Load())
	}

	// 冷却过期后自动恢复。
	clock.Advance(31 * time.Second)
	_, _ = service.Search(context.Background(), workspaceB, "query", 1)
	if limitedHits.Load() != 4 {
		t.Fatalf("workspace B cooldown should expire after retry-after, got tavily hits=%d", limitedHits.Load())
	}
}

func TestSettingsLoaderFailureAndMissingWorkspaceStayDisabled(t *testing.T) {
	workspaceID := uuid.MustParse("55555555-5555-4555-8555-555555555555")
	store := newTestSettingsStore()
	store.loadErr = errors.New("database unavailable")
	service := newService(store.loader(), defaultHTTPClient(), newTestClock().Now)

	if service.Available(context.Background(), workspaceID) {
		t.Fatal("loader failure must keep web_search unmounted")
	}
	if _, err := service.Search(context.Background(), workspaceID, "query", 3); err == nil || !strings.Contains(err.Error(), "配置读取失败") {
		t.Fatalf("expected configuration read failure, got %v", err)
	}
	if strings.Contains(fmt.Sprint(store.loads), "") && store.loads[workspaceID] == 0 {
		t.Fatal("loader should be called for the requested workspace")
	}

	noLoader, err := NewService(nil, nil)
	if err != nil {
		t.Fatalf("new service without loader: %v", err)
	}
	if noLoader.Available(context.Background(), workspaceID) {
		t.Fatal("service without loader must stay disabled")
	}
}

func TestProviderNamesSkipUnconfiguredAndDisabledWorkspace(t *testing.T) {
	workspaceID := uuid.MustParse("66666666-6666-4666-8666-666666666666")
	store := newTestSettingsStore()
	store.set(workspaceID, Settings{
		Enabled: true,
		Order:   []string{"firecrawl", "exa", "tavily"},
		Keys:    map[string]string{"exa": testCredential(), "tavily": testCredential()},
	})
	service := newService(store.loader(), defaultHTTPClient(), newTestClock().Now)
	if got := strings.Join(service.ProviderNames(context.Background(), workspaceID), ","); got != "exa,tavily" {
		t.Fatalf("unconfigured provider should be skipped and saved order respected, got %s", got)
	}
	store.set(workspaceID, Settings{Enabled: false, Order: []string{"tavily"}, Keys: map[string]string{"tavily": testCredential()}})
	if names := service.ProviderNames(context.Background(), workspaceID); len(names) != 0 {
		t.Fatalf("disabled workspace must not report providers, got %v", names)
	}
}

func TestTestProviderUsesCandidateKeyAndNeverMutatesCooldown(t *testing.T) {
	candidate := testCredential()
	var gotAuth atomic.Value
	server, _ := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store(r.Header.Get("Authorization"))
		writeJSON(t, w, http.StatusOK, map[string]any{
			"results": []map[string]any{{"title": "ok", "url": "https://example.com/ok", "content": "ok"}},
		})
	})
	clock := newTestClock()
	service := newService(nil, defaultHTTPClient(), clock.Now)
	service.endpoints = map[string]string{"tavily": server.URL}

	result := service.TestProvider(context.Background(), "tavily", candidate)
	if !result.OK || result.Status != "ok" {
		t.Fatalf("expected successful connection test, got %+v", result)
	}
	if got := fmt.Sprint(gotAuth.Load()); got != "Bearer "+candidate {
		t.Fatalf("connection test must use candidate key, got %q", got)
	}
	encoded, _ := json.Marshal(result)
	if strings.Contains(string(encoded), candidate) {
		t.Fatal("connection test result must never echo the API key")
	}
	if len(service.cooldowns) != 0 {
		t.Fatalf("connection test must not touch cooldown state, got %d entries", len(service.cooldowns))
	}

	invalid := service.TestProvider(context.Background(), "brave", candidate)
	if invalid.OK || invalid.Status != "invalid_request" {
		t.Fatalf("unsupported provider should be rejected, got %+v", invalid)
	}
	missingKey := service.TestProvider(context.Background(), "tavily", "   ")
	if missingKey.OK || missingKey.Status != "invalid_request" {
		t.Fatalf("empty key should be rejected, got %+v", missingKey)
	}

	failing, _ := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"detail":"invalid key ` + candidate + `"}`))
	})
	service.endpoints = map[string]string{"tavily": failing.URL}
	failed := service.TestProvider(context.Background(), "tavily", candidate)
	if failed.OK || failed.Status != "auth_failed" {
		t.Fatalf("expected auth failure classification, got %+v", failed)
	}
	encodedFailure, _ := json.Marshal(failed)
	if strings.Contains(string(encodedFailure), candidate) || strings.Contains(string(encodedFailure), "invalid key") {
		t.Fatalf("failure result must not leak upstream body or key: %s", encodedFailure)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	if got := parseRetryAfter("30", now); got != 30*time.Second {
		t.Fatalf("expected 30s, got %s", got)
	}
	when := now.Add(2 * time.Minute).Format(http.TimeFormat)
	if got := parseRetryAfter(when, now); got != 2*time.Minute {
		t.Fatalf("expected 2m from HTTP date, got %s", got)
	}
	if got := parseRetryAfter("garbage", now); got != 0 {
		t.Fatalf("expected 0 for invalid header, got %s", got)
	}
	if got := parseRetryAfter("0", now); got != 0 {
		t.Fatalf("expected 0 for zero header, got %s", got)
	}
}
