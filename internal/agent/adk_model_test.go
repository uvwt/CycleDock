package agent

import (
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

	"github.com/google/uuid"
	"google.golang.org/adk/v2/artifact"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/uvwt/CycleDock/internal/agentsession"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
)

func TestADKRouteModelFallsBackAfterHTTP402(t *testing.T) {
	var primaryCalls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		primaryCalls.Add(1)
		http.Error(w, "subscription quota exhausted", http.StatusPaymentRequired)
	}))
	defer primary.Close()

	var backupCalls atomic.Int32
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		backupCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		writeModelResponse(t, w, "backup route answered", nil)
	}))
	defer backup.Close()

	llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
		{Enabled: true, ProviderBaseUrl: primary.URL, Model: "primary"},
		{Enabled: true, ProviderBaseUrl: backup.URL, Model: "backup"},
	})
	if err != nil {
		t.Fatal(err)
	}

	var answer string
	for response, err := range llm.GenerateContent(context.Background(), &model.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText("你好", genai.RoleUser)},
	}, true) {
		if err != nil {
			t.Fatal(err)
		}
		if response.Partial {
			continue
		}
		if response.Content != nil {
			for _, part := range response.Content.Parts {
				answer += part.Text
			}
		}
	}

	if primaryCalls.Load() != 1 || backupCalls.Load() != 1 {
		t.Fatalf("route calls: primary=%d backup=%d, want 1/1", primaryCalls.Load(), backupCalls.Load())
	}
	if answer != "backup route answered" {
		t.Fatalf("answer=%q, want backup route answer", answer)
	}
}

// 生产 Trace a38e9edf：主路由把账号额度问题包在 HTTP 400 里返回。
// 这类错误必须切到备用路由继续，而不是像请求参数错误那样直接结束本轮；
// 同时校验切换后会话档位与用户上下文仍然完整传递，不因 failover 丢参数。
func TestADKRouteModelFailsOverAfterHTTP400QuotaError(t *testing.T) {
	const quotaBody = `{"error":{"message":"The ChatGPT user has reached their Subscription Sharing usage limit. Ask the user to try again after their usage limit resets or use an API key instead.","type":"invalid_request_error","param":null,"code":"subscription_sharing_usage_limit_exceeded"},"sequence_number":3}`

	var primaryCalls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		primaryCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, quotaBody)
	}))
	defer primary.Close()

	// 备用路由收到的请求体：用来确认会话档位和用户上下文跟着 failover 一起过去。
	var backupMu sync.Mutex
	var backupMessages []modelclient.Message
	var backupEffort, backupModel string
	var backupCalls atomic.Int32
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupCalls.Add(1)
		var input struct {
			Model           string                `json:"model"`
			Messages        []modelclient.Message `json:"messages"`
			ReasoningEffort string                `json:"reasoning_effort"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Errorf("decode backup request: %v", err)
		}
		backupMu.Lock()
		backupMessages, backupEffort, backupModel = input.Messages, input.ReasoningEffort, input.Model
		backupMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		writeModelResponse(t, w, "backup route answered", nil)
	}))
	defer backup.Close()

	// 两条路由都按标准 reasoning_effort 字段下发档位，用来检查切换前后档位一致。
	routes := []store.ModelRoute{
		{Enabled: true, ProviderType: "openai_compatible", ProviderBaseUrl: primary.URL, Model: "primary", ReasoningDelivery: modelclient.ReasoningDeliveryChatField},
		{Enabled: true, ProviderType: "openai_compatible", ProviderBaseUrl: backup.URL, Model: "backup", ReasoningDelivery: modelclient.ReasoningDeliveryChatField},
	}
	llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), routes)
	if err != nil {
		t.Fatal(err)
	}
	// 会话级档位在入队时定格，切换路由后仍然按这一档发请求。
	llm.setReasoningOverride("high")

	const question = "帮我查下今天的部署状态"
	var answer string
	for response, err := range llm.GenerateContent(context.Background(), &model.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText(question, genai.RoleUser)},
	}, true) {
		if err != nil {
			t.Fatal(err)
		}
		if response.Partial {
			continue
		}
		if response.Content != nil {
			for _, part := range response.Content.Parts {
				answer += part.Text
			}
		}
	}

	if primaryCalls.Load() != 1 || backupCalls.Load() != 1 {
		t.Fatalf("route calls: primary=%d backup=%d, want 1/1（额度 400 不在原路由重试）", primaryCalls.Load(), backupCalls.Load())
	}
	if answer != "backup route answered" {
		t.Fatalf("answer=%q, want backup route answer", answer)
	}

	backupMu.Lock()
	defer backupMu.Unlock()
	if backupEffort != "high" {
		t.Fatalf("备份路由收到 reasoning_effort=%q, want high（会话档位不能因切换丢失）", backupEffort)
	}
	if backupModel != "backup" {
		t.Fatalf("备份路由请求 model=%q, want backup", backupModel)
	}
	if !containsModelMessage(backupMessages, question) {
		t.Fatalf("备份路由请求丢了用户上下文: %+v", backupMessages)
	}
}

// 全部路由都因额度 400 失败时，最终错误必须保留真实状态码与上游错误体，便于定位。
func TestADKRouteModelMultiRouteErrorKeepsUpstream400Body(t *testing.T) {
	const quotaBody = `{"error":{"message":"The ChatGPT user has reached their Subscription Sharing usage limit.","type":"invalid_request_error","param":null,"code":"subscription_sharing_usage_limit_exceeded"},"sequence_number":3}`
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, quotaBody)
	}))
	defer upstream.Close()

	llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
		{Enabled: true, ProviderType: "openai_compatible", ProviderBaseUrl: upstream.URL, Model: "primary"},
		{Enabled: true, ProviderType: "openai_compatible", ProviderBaseUrl: upstream.URL, Model: "backup"},
	})
	if err != nil {
		t.Fatal(err)
	}

	var runErr error
	for _, err := range llm.GenerateContent(context.Background(), &model.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText("你好", genai.RoleUser)},
	}, false) {
		if err != nil {
			runErr = err
		}
	}
	if runErr == nil {
		t.Fatal("全部路由返回额度 400 时必须报错，不能当成成功")
	}
	var multiErr *MultiRouteError
	if !errors.As(runErr, &multiErr) {
		t.Fatalf("error=%v, want *MultiRouteError", runErr)
	}
	if len(multiErr.Entries) != 2 || calls.Load() != 2 {
		t.Fatalf("routes tried=%d calls=%d, want 2/2（每条路由各试一次）", len(multiErr.Entries), calls.Load())
	}
	for _, want := range []string{"HTTP 400", "subscription_sharing_usage_limit_exceeded", `"sequence_number":3`} {
		if !strings.Contains(runErr.Error(), want) {
			t.Fatalf("多路由错误丢了上游信息 %q: %v", want, runErr)
		}
	}
}

// upstream400ErrorBody 复刻生产中转在 HTTP 400 里返回的上游偶发失败错误体。
const upstream400ErrorBody = `{"error":{"message":"upstream request failed: no available channel","type":"new_api_error","param":null,"code":"upstream_error"}}`

// 生产 card 83261117：中转把上游偶发失败包装成 HTTP 400 code=upstream_error。
// 这类错误与请求内容无关：先在原路由按既有重试逻辑短退避重试一次，仍失败再
// 切备用路由；没有备用路由时必须报清晰错误，而不是让整轮悄悄失败。
func TestADKRouteModelHTTP400UpstreamErrorRetriesThenFailsOver(t *testing.T) {
	for _, test := range []struct {
		name        string
		persistent  bool
		backup      bool
		wantPrimary int32
		wantBackup  int32
		wantError   bool
	}{
		{name: "upstream error recovers on same route retry", wantPrimary: 2},
		{name: "upstream error keeps failing then fails over", persistent: true, backup: true, wantPrimary: 2, wantBackup: 1},
		{name: "upstream error without backup reports clear error", persistent: true, wantPrimary: 2, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var primaryCalls, backupCalls atomic.Int32
			primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				call := primaryCalls.Add(1)
				if call == 1 || test.persistent {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, upstream400ErrorBody)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				writeModelResponse(t, w, "primary recovered", nil)
			}))
			defer primary.Close()
			backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				backupCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				writeModelResponse(t, w, "backup recovered", nil)
			}))
			defer backup.Close()

			routes := []store.ModelRoute{{Enabled: true, ProviderBaseUrl: primary.URL, Model: "primary"}}
			if test.backup {
				routes = append(routes, store.ModelRoute{Enabled: true, ProviderBaseUrl: backup.URL, Model: "backup"})
			}
			llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), routes)
			if err != nil {
				t.Fatal(err)
			}
			var runErr error
			var answer string
			for response, err := range llm.GenerateContent(context.Background(), &model.LLMRequest{
				Contents: []*genai.Content{genai.NewContentFromText("retry me", genai.RoleUser)},
			}, true) {
				if err != nil {
					runErr = err
					break
				}
				if !response.Partial {
					answer = textFromADKContent(response.Content)
				}
			}
			if (runErr != nil) != test.wantError {
				t.Fatalf("error=%v, wantError=%v", runErr, test.wantError)
			}
			if primaryCalls.Load() != test.wantPrimary || backupCalls.Load() != test.wantBackup {
				t.Fatalf("calls=%d/%d, want %d/%d", primaryCalls.Load(), backupCalls.Load(), test.wantPrimary, test.wantBackup)
			}
			if test.wantError {
				for _, want := range []string{"HTTP 400", "upstream_error"} {
					if !strings.Contains(runErr.Error(), want) {
						t.Fatalf("error lost upstream detail %q: %v", want, runErr)
					}
				}
				return
			}
			if answer == "" {
				t.Fatal("missing recovered answer")
			}
		})
	}
}

// 真正的客户端错误必须保持不可重试：400 invalid_request 不重试、不切备用路由，
// 直接结束本轮并保留上游状态码与错误码，避免把参数错误误当成路由故障。
func TestADKRouteModelHTTP400InvalidRequestStopsWithoutFailover(t *testing.T) {
	for _, test := range []struct{ name, body string }{
		{"invalid request code", `{"error":{"message":"Invalid request: messages must not be empty","type":"invalid_request_error","param":"messages","code":"invalid_request"}}`},
		{"type only upstream error", `{"error":{"type":"invalid_request_error","message":"upstream error"}}`},
		{"type only upstream timeout", `{"error":{"type":"invalid_request_error","message":"upstream timeout"}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			checkInvalidRequestStopsWithoutFailover(t, test.body)
		})
	}
}

func checkInvalidRequestStopsWithoutFailover(t *testing.T, invalidRequestBody string) {
	t.Helper()

	var primaryCalls, backupCalls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		primaryCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, invalidRequestBody)
	}))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		backupCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		writeModelResponse(t, w, "backup should not be used", nil)
	}))
	defer backup.Close()

	llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
		{Enabled: true, ProviderBaseUrl: primary.URL, Model: "primary"},
		{Enabled: true, ProviderBaseUrl: backup.URL, Model: "backup"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var runErr error
	for _, err := range llm.GenerateContent(context.Background(), &model.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText("retry me", genai.RoleUser)},
	}, true) {
		if err != nil {
			runErr = err
			break
		}
	}
	if primaryCalls.Load() != 1 || backupCalls.Load() != 0 {
		t.Fatalf("calls=%d/%d, want 1/0（参数错误不重试也不切路由）", primaryCalls.Load(), backupCalls.Load())
	}
	if runErr == nil {
		t.Fatal("invalid request must fail the turn instead of failing over")
	}
	for _, want := range []string{"HTTP 400", "invalid_request"} {
		if !strings.Contains(runErr.Error(), want) {
			t.Fatalf("error lost upstream detail %q: %v", want, runErr)
		}
	}
}

// 通过真实 HTTP 模型边界验证无进展死循环熔断与长任务正常推进，不人为截断工具调用预算。
func TestADKRouteModelToolLoopLimits(t *testing.T) {
	for _, test := range []struct {
		name         string
		stableArgs   bool
		stableResult bool
		finishAt     int
		wantCalls    int
		wantErr      error
	}{
		{name: "changing arguments can continue beyond 64 rounds", stableResult: true, finishAt: 71, wantCalls: 71},
		{name: "polling with changing results can continue beyond 64 rounds", stableArgs: true, finishAt: 71, wantCalls: 71},
		{name: "unchanged calls and results stop early", stableArgs: true, stableResult: true, wantCalls: 8, wantErr: errRunawayToolLoop},
		{name: "long tasks continue beyond former 256 limit without budget error", finishAt: 260, wantCalls: 260},
	} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%v", test.name, stream), func(t *testing.T) {
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					call := int(calls.Add(1))
					var request struct {
						Messages []modelclient.Message `json:"messages"`
					}
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Error(err)
						http.Error(w, "invalid request", http.StatusBadRequest)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					if call == test.finishAt {
						writeModelResponse(t, w, "本轮完成，已说明验证情况。", nil)
						return
					}
					argument := call
					if test.stableArgs {
						argument = 1
					}
					writeModelResponse(t, w, "", []modelclient.ToolCall{{
						ID: fmt.Sprintf("call-%d", call), Type: "function",
						Function: modelclient.ToolFunction{Name: "inspect", Arguments: fmt.Sprintf(`{"item":%d}`, argument)},
					}})
				}))
				defer server.Close()
				llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
					{Enabled: true, ProviderBaseUrl: server.URL, Model: "test"},
				})
				if err != nil {
					t.Fatal(err)
				}
				req := &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("执行任务", genai.RoleUser)}}
				var runErr error
				finished := false
				for round := 0; round <= 300; round++ {
					var content *genai.Content
					for response, err := range llm.GenerateContent(context.Background(), req, stream) {
						if err != nil {
							runErr = err
							break
						}
						if !response.Partial {
							content = response.Content
						}
					}
					if runErr != nil {
						break
					}
					if content == nil {
						t.Fatal("model returned no content")
					}
					req.Contents = append(req.Contents, content)
					var responses []*genai.Part
					for _, part := range content.Parts {
						if part.FunctionCall == nil {
							continue
						}
						result := int(calls.Load())
						if test.stableResult {
							result = 1
						}
						responses = append(responses, &genai.Part{FunctionResponse: &genai.FunctionResponse{
							ID: part.FunctionCall.ID, Name: part.FunctionCall.Name, Response: map[string]any{"result": result},
						}})
					}
					if len(responses) == 0 {
						finished = true
						break
					}
					req.Contents = append(req.Contents, genai.NewContentFromParts(responses, genai.RoleUser))
				}
				if !errors.Is(runErr, test.wantErr) {
					t.Fatalf("error=%v, want %v", runErr, test.wantErr)
				}
				if int(calls.Load()) != test.wantCalls {
					t.Fatalf("provider calls=%d, want %d", calls.Load(), test.wantCalls)
				}
				if finished != (test.wantErr == nil) {
					t.Fatalf("finished=%v, error=%v", finished, runErr)
				}
				if test.wantErr != nil && publicRunError(runErr) == publicRunError(errors.New("generic")) {
					t.Fatal("loop failure must have a specific public message")
				}
			})
		}
	}
}

func TestADKRouteModelRetriesCurrentRouteBeforeFailover(t *testing.T) {
	for _, test := range []struct {
		name        string
		failure     string
		status      int
		persistent  bool
		backup      bool
		wantPrimary int32
		wantBackup  int32
		wantError   bool
	}{
		{name: "malformed then success", failure: "{invalid", wantPrimary: 2},
		{name: "empty content then success", failure: `{"choices":[{"message":{"content":""}}]}`, wantPrimary: 2},
		{name: "empty then success", failure: `{"choices":[]}`, wantPrimary: 2},
		{name: "interrupted stream then success", failure: "stream", wantPrimary: 2},
		{name: "server error then success", status: 503, wantPrimary: 2},
		{name: "rate limit then success", status: 429, wantPrimary: 2},
		{name: "request timeout then success", status: 408, wantPrimary: 2},
		{name: "one route fails twice", failure: "{invalid", persistent: true, wantPrimary: 2, wantError: true},
		{name: "both requests fail before backup", status: 503, persistent: true, backup: true, wantPrimary: 2, wantBackup: 1},
		{name: "bad request stops immediately", status: 400, persistent: true, backup: true, wantPrimary: 1, wantError: true},
		{name: "invalid authentication skips to backup", status: 401, persistent: true, backup: true, wantPrimary: 1, wantBackup: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var primaryCalls, backupCalls atomic.Int32
			primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				call := primaryCalls.Add(1)
				var input struct {
					Messages []modelclient.Message `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					t.Error(err)
				}
				if len(input.Messages) != 1 || input.Messages[0].Content != "retry me" {
					t.Errorf("retry changed input: %+v", input.Messages)
				}
				if call == 1 || test.persistent {
					if test.status != 0 {
						http.Error(w, "provider unavailable", test.status)
						return
					}
					if test.failure == "stream" {
						w.Header().Set("Content-Type", "text/event-stream")
						fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"draft","function":{"name":"reply_message","arguments":"{\"content\":\"draft"}}]}}]}`)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, test.failure)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				writeModelResponse(t, w, "current route recovered", nil)
			}))
			defer primary.Close()
			backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				backupCalls.Add(1)
				if primaryCalls.Load() != test.wantPrimary {
					t.Errorf("backup called before primary exhausted retries")
				}
				w.Header().Set("Content-Type", "application/json")
				writeModelResponse(t, w, "backup recovered", nil)
			}))
			defer backup.Close()
			routes := []store.ModelRoute{{Enabled: true, ProviderBaseUrl: primary.URL, Model: "primary"}}
			if test.backup {
				routes = append(routes, store.ModelRoute{Enabled: true, ProviderBaseUrl: backup.URL, Model: "backup"})
			}
			llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), routes)
			if err != nil {
				t.Fatal(err)
			}
			var runErr error
			var answer string
			var generations []string
			for response, err := range llm.GenerateContent(context.Background(), &model.LLMRequest{
				Contents: []*genai.Content{genai.NewContentFromText("retry me", genai.RoleUser)},
			}, true) {
				if err != nil {
					runErr = err
					break
				}
				if generation, ok := response.CustomMetadata[replyGenerationKey].(string); ok && response.Content != nil && len(response.Content.Parts) == 0 {
					generations = append(generations, generation)
				}
				if !response.Partial {
					answer = textFromADKContent(response.Content)
				}
			}
			if (runErr != nil) != test.wantError {
				t.Fatalf("error=%v, wantError=%v", runErr, test.wantError)
			}
			if primaryCalls.Load() != test.wantPrimary || backupCalls.Load() != test.wantBackup {
				t.Fatalf("calls=%d/%d, want %d/%d", primaryCalls.Load(), backupCalls.Load(), test.wantPrimary, test.wantBackup)
			}
			if !test.wantError && answer == "" {
				t.Fatal("missing recovered answer")
			}
			if test.wantPrimary == 2 && (len(generations) < 2 || generations[0] == generations[1]) {
				t.Fatalf("retry must reset preview generation: %v", generations)
			}
		})
	}
}

func TestADKRouteModelCancellationStopsRetryBackoff(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		http.Error(w, "temporary error", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{{Enabled: true, ProviderBaseUrl: server.URL, Model: "test"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var runErr error
	for response, err := range llm.GenerateContent(ctx, &model.LLMRequest{}, true) {
		if err != nil {
			runErr = err
			break
		}
		if response.CustomMetadata[modelStageKey] == "模型请求暂时失败，正在重试当前模型" {
			cancel()
		}
	}
	if !errors.Is(runErr, context.Canceled) || calls.Load() != 1 {
		t.Fatalf("error=%v calls=%d", runErr, calls.Load())
	}
}

func TestPrioritizeRoutes(t *testing.T) {
	id1 := uuid.New()
	id2 := uuid.New()
	id3 := uuid.New()

	routes := []store.ModelRoute{
		{ID: id1, Model: "model-1"},
		{ID: id2, Model: "model-2"},
		{ID: id3, Model: "model-3"},
	}

	// 1. 无任何优先配置，保持原顺序
	res := prioritizeRoutes(routes, uuid.NullUUID{}, uuid.NullUUID{}, uuid.NullUUID{})
	if len(res) != 3 || res[0].ID != id1 || res[1].ID != id2 || res[2].ID != id3 {
		t.Fatalf("expected original order, got %+v", res)
	}

	// 2. 只有工作区默认 id3
	res = prioritizeRoutes(routes, uuid.NullUUID{}, uuid.NullUUID{}, uuid.NullUUID{UUID: id3, Valid: true})
	if len(res) != 3 || res[0].ID != id3 || res[1].ID != id1 || res[2].ID != id2 {
		t.Fatalf("expected id3 first, got %+v", res)
	}

	// 3. 场景默认 id2 覆盖工作区默认 id3
	res = prioritizeRoutes(routes, uuid.NullUUID{}, uuid.NullUUID{UUID: id2, Valid: true}, uuid.NullUUID{UUID: id3, Valid: true})
	if len(res) != 3 || res[0].ID != id2 || res[1].ID != id3 || res[2].ID != id1 {
		t.Fatalf("expected id2 first, id3 second, got %+v", res)
	}

	// 4. 用户指定 preferredID(id1) 覆盖场景默认 id2 与工作区默认 id3
	res = prioritizeRoutes(routes, uuid.NullUUID{UUID: id1, Valid: true}, uuid.NullUUID{UUID: id2, Valid: true}, uuid.NullUUID{UUID: id3, Valid: true})
	if len(res) != 3 || res[0].ID != id1 || res[1].ID != id2 || res[2].ID != id3 {
		t.Fatalf("expected id1 first, id2 second, id3 third, got %+v", res)
	}
}

func TestADKRouteModelUsageActualEstimatedAndFailoverRouteTracking(t *testing.T) {
	primaryID := uuid.New()
	backupID := uuid.New()
	relayID := uuid.New()

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "quota exhausted", http.StatusPaymentRequired)
	}))
	defer primary.Close()

	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"choices":[{"message":{"content":"backup response with usage"}}],
			"usage":{
				"prompt_tokens":420,
				"completion_tokens":85,
				"prompt_tokens_details":{"cached_tokens":120},
				"completion_tokens_details":{"reasoning_tokens":30}
			}
		}`))
	}))
	defer backup.Close()

	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"relay response without usage"}}]}`))
	}))
	defer relay.Close()

	llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
		{ID: primaryID, Enabled: true, ProviderType: "openai_compatible", ProviderBaseUrl: primary.URL, Model: "primary-model"},
		{ID: backupID, Enabled: true, ProviderType: "openai_compatible", ProviderBaseUrl: backup.URL, Model: "backup-model"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if obs, ok := llm.LastObservation(); ok || obs.UsageSource != TokenUsageSourceUnknown {
		t.Fatalf("initial observation=%+v ok=%v, want unknown/false", obs, ok)
	}

	var finalResp *model.LLMResponse
	for resp, err := range llm.GenerateContent(context.Background(), &model.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText("测试故障切换后的真实 Token 统计与路由记录", genai.RoleUser)},
	}, false) {
		if err != nil {
			t.Fatal(err)
		}
		if !resp.Partial {
			finalResp = resp
		}
	}
	if finalResp == nil || finalResp.UsageMetadata == nil {
		t.Fatalf("finalResp=%+v, expected UsageMetadata", finalResp)
	}
	if finalResp.UsageMetadata.PromptTokenCount != 420 ||
		finalResp.UsageMetadata.CandidatesTokenCount != 85 ||
		finalResp.UsageMetadata.CachedContentTokenCount != 120 ||
		finalResp.UsageMetadata.ThoughtsTokenCount != 30 ||
		finalResp.UsageMetadata.TotalTokenCount != 505 {
		t.Fatalf("unexpected UsageMetadata=%+v", finalResp.UsageMetadata)
	}
	if finalResp.ModelVersion != "backup-model" {
		t.Fatalf("ModelVersion=%q, want backup-model", finalResp.ModelVersion)
	}
	if finalResp.CustomMetadata[tokenUsageSourceKey] != string(TokenUsageSourceActual) {
		t.Fatalf("token_usage_source=%v, want actual", finalResp.CustomMetadata[tokenUsageSourceKey])
	}
	if finalResp.CustomMetadata[modelRouteIDKey] != backupID.String() {
		t.Fatalf("model_route_id=%v, want %s", finalResp.CustomMetadata[modelRouteIDKey], backupID)
	}

	activeRoute, ok := llm.ActiveRoute()
	if !ok || activeRoute.ID != backupID || llm.ActiveModel() != "backup-model" {
		t.Fatalf("ActiveRoute=%+v ActiveModel=%q, want backup route %s", activeRoute, llm.ActiveModel(), backupID)
	}
	obs, ok := llm.LastObservation()
	if !ok || obs.RouteIndex != 1 || obs.RouteID != backupID || obs.Model != "backup-model" || obs.UsageSource != TokenUsageSourceActual || obs.Usage.InputTokens != 420 {
		t.Fatalf("LastObservation=%+v ok=%v", obs, ok)
	}

	// 验证中转不返回 Usage 时，回退为本地估算（estimated）并同样写入 UsageMetadata。
	relayLLM, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
		{ID: relayID, Enabled: true, ProviderType: "openai_compatible", ProviderBaseUrl: relay.URL, Model: "relay-model"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var relayResp *model.LLMResponse
	for resp, err := range relayLLM.GenerateContent(context.Background(), &model.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText("这是一段需要本地估算 Token 用量的输入内容", genai.RoleUser)},
	}, false) {
		if err != nil {
			t.Fatal(err)
		}
		if !resp.Partial {
			relayResp = resp
		}
	}
	if relayResp == nil || relayResp.UsageMetadata == nil {
		t.Fatalf("relayResp=%+v, expected estimated UsageMetadata", relayResp)
	}
	if relayResp.UsageMetadata.PromptTokenCount <= 0 || relayResp.UsageMetadata.CandidatesTokenCount <= 0 {
		t.Fatalf("estimated UsageMetadata must be positive: %+v", relayResp.UsageMetadata)
	}
	if relayResp.CustomMetadata[tokenUsageSourceKey] != string(TokenUsageSourceEstimated) {
		t.Fatalf("token_usage_source=%v, want estimated", relayResp.CustomMetadata[tokenUsageSourceKey])
	}
	relayObs, ok := relayLLM.LastObservation()
	if !ok || relayObs.RouteID != relayID || relayObs.UsageSource != TokenUsageSourceEstimated || relayObs.Usage.InputTokens <= 0 {
		t.Fatalf("relay LastObservation=%+v ok=%v", relayObs, ok)
	}
}

func TestEstimateADKRequestTokens_SystemToolsAndNonASCII(t *testing.T) {
	if got := estimateADKRequestTokens(nil); got != 0 {
		t.Fatalf("nil request tokens=%d, want 0", got)
	}

	// 即使 Contents 为空，SystemInstruction 与 Tools 定义也应计入估算。
	reqOnlyConfig := &model.LLMRequest{
		Config: &genai.GenerateContentConfig{
			SystemInstruction: genai.NewContentFromText(strings.Repeat("S", 400), genai.RoleUser),
			Tools: []*genai.Tool{
				{
					FunctionDeclarations: []*genai.FunctionDeclaration{
						{
							Name:        "exec_command",
							Description: strings.Repeat("D", 400),
							ParametersJsonSchema: map[string]any{
								"type": "object",
								"properties": map[string]any{
									"cmd": map[string]any{
										"type":        "string",
										"description": strings.Repeat("P", 400),
									},
								},
							},
						},
					},
				},
			},
		},
	}
	configTokens := estimateADKRequestTokens(reqOnlyConfig)
	if configTokens < 300 {
		t.Fatalf("configTokens=%d, want >= 300 when SystemInstruction and Tools schema are present", configTokens)
	}

	// 非 ASCII（中文）字符密度高于纯 ASCII 1/4 token，1000 个汉字应估算为 1500 tokens（而非 250）。
	reqChinese := &model.LLMRequest{
		Contents: []*genai.Content{
			genai.NewContentFromText(strings.Repeat("中", 1000), genai.RoleUser),
		},
	}
	chineseTokens := estimateADKRequestTokens(reqChinese)
	if chineseTokens != 1500 {
		t.Fatalf("chineseTokens=%d, want 1500 for 1000 Chinese runes", chineseTokens)
	}

	// Thought part 不应计入输入估算。
	thoughtPart := genai.NewPartFromText(strings.Repeat("中", 1000))
	thoughtPart.Thought = true
	reqWithThought := &model.LLMRequest{
		Contents: []*genai.Content{
			{Role: genai.RoleModel, Parts: []*genai.Part{thoughtPart, genai.NewPartFromText("ok")}},
		},
	}
	if thoughtTokens := estimateADKRequestTokens(reqWithThought); thoughtTokens != 1 {
		t.Fatalf("thoughtTokens=%d, want 1 (thought parts must be ignored)", thoughtTokens)
	}
}

func TestADKRouteModelCapacityInterception_SystemToolsAndChinese(t *testing.T) {
	t.Run("SystemInstruction 与 Tools Schema 叠加超限时在发送前拦截", func(t *testing.T) {
		var routeCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			routeCalls.Add(1)
			http.Error(w, "should not be reached", http.StatusBadRequest)
		}))
		defer srv.Close()

		// EffectiveInputLimit = min(10000, 16000-4000) = 10000
		llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
			{
				ID:                  uuid.New(),
				Enabled:             true,
				ProviderBaseUrl:     srv.URL,
				Model:               "capped-10k-model",
				ContextWindowTokens: sqldb.Int4{Int32: 16000, Valid: true},
				MaxInputTokens:      sqldb.Int4{Int32: 10000, Valid: true},
				MaxOutputTokens:     sqldb.Int4{Int32: 4000, Valid: true},
				LimitsSource:        modelclient.LimitsSourceUser,
			},
		})
		if err != nil {
			t.Fatal(err)
		}

		// Contents 很小（~500 tokens），但 SystemInstruction (~6000) + Tools (~6000) 总计超过 10000
		req := &model.LLMRequest{
			Contents: []*genai.Content{
				genai.NewContentFromText(strings.Repeat("A", 2000), genai.RoleUser),
			},
			Config: &genai.GenerateContentConfig{
				SystemInstruction: genai.NewContentFromText(strings.Repeat("S", 24000), genai.RoleUser),
				Tools: []*genai.Tool{
					{
						FunctionDeclarations: []*genai.FunctionDeclaration{
							{
								Name:        "large_schema_tool",
								Description: strings.Repeat("T", 12000),
								ParametersJsonSchema: map[string]any{
									"type": "object",
									"properties": map[string]any{
										"payload": map[string]any{
											"type":        "string",
											"description": strings.Repeat("J", 12000),
										},
									},
								},
							},
						},
					},
				},
			},
		}

		var gotErr error
		for _, err := range llm.GenerateContent(context.Background(), req, false) {
			if err != nil {
				gotErr = err
				break
			}
		}
		if !errors.Is(gotErr, ErrRouteContextCapacityExceeded) {
			t.Fatalf("gotErr=%v, want ErrRouteContextCapacityExceeded", gotErr)
		}
		if routeCalls.Load() != 0 {
			t.Fatalf("routeCalls=%d, want 0 (oversized SystemInstruction+Tools must be blocked before HTTP request)", routeCalls.Load())
		}
	})

	t.Run("高密度中文输入不再因按4字符除算漏判而绕过容量校验", func(t *testing.T) {
		var smallCalls, largeCalls atomic.Int32
		smallSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			smallCalls.Add(1)
			http.Error(w, "small route should not be called", http.StatusBadRequest)
		}))
		defer smallSrv.Close()

		largeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			largeCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			writeModelResponse(t, w, "大窗口备用路由成功接管中文长上下文", nil)
		}))
		defer largeSrv.Close()

		// 30,000 个汉字按 1.5 token/字符 ≈ 45,000 tokens；
		// 旧逻辑按 rune/4 仅算 7,500 tokens，会错误命中 32K 小路由；新逻辑应跳过 32K 路由直接命中 200K 路由。
		llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
			{
				ID:                  uuid.New(),
				Enabled:             true,
				ProviderBaseUrl:     smallSrv.URL,
				Model:               "small-32k",
				ContextWindowTokens: sqldb.Int4{Int32: 40000, Valid: true},
				MaxInputTokens:      sqldb.Int4{Int32: 32000, Valid: true},
				MaxOutputTokens:     sqldb.Int4{Int32: 4000, Valid: true},
				LimitsSource:        modelclient.LimitsSourceUser,
			},
			{
				ID:              uuid.New(),
				Enabled:         true,
				ProviderBaseUrl: largeSrv.URL,
				Model:           "claude-sonnet-4-5", // 200K registry window
			},
		})
		if err != nil {
			t.Fatal(err)
		}

		var answer string
		for resp, err := range llm.GenerateContent(context.Background(), &model.LLMRequest{
			Contents: []*genai.Content{
				genai.NewContentFromText(strings.Repeat("汉", 30000), genai.RoleUser),
			},
		}, false) {
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !resp.Partial {
				answer = textFromADKContent(resp.Content)
			}
		}
		if smallCalls.Load() != 0 {
			t.Fatalf("smallCalls=%d, want 0 (45K estimated Chinese prompt must skip 32K route)", smallCalls.Load())
		}
		if largeCalls.Load() != 1 {
			t.Fatalf("largeCalls=%d, want 1", largeCalls.Load())
		}
		if answer != "大窗口备用路由成功接管中文长上下文" {
			t.Fatalf("answer=%q", answer)
		}
	})
}

func TestADKRouteModelMultiRouteErrorPreservesPrimaryFailureOverSmallBackupCapacityError(t *testing.T) {
	var primaryCalls atomic.Int32
	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		primaryCalls.Add(1)
		http.Error(w, "upstream gateway timeout", http.StatusBadGateway)
	}))
	defer primarySrv.Close()

	var backupCalls atomic.Int32
	backupSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		backupCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		writeModelResponse(t, w, "unexpected backup call", nil)
	}))
	defer backupSrv.Close()

	llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
		{
			ID:                  uuid.New(),
			Enabled:             true,
			ProviderBaseUrl:     primarySrv.URL,
			Model:               "gpt-5.4",
			ContextWindowTokens: sqldb.Int4{Int32: 400000, Valid: true},
			MaxInputTokens:      sqldb.Int4{Int32: 400000, Valid: true},
			MaxOutputTokens:     sqldb.Int4{Int32: 16000, Valid: true},
			LimitsSource:        modelclient.LimitsSourceUser,
		},
		{
			ID:                  uuid.New(),
			Enabled:             true,
			ProviderBaseUrl:     backupSrv.URL,
			Model:               "grok-4.7-backup",
			ContextWindowTokens: sqldb.Int4{Int32: 239000, Valid: true},
			MaxInputTokens:      sqldb.Int4{Int32: 239000, Valid: true},
			MaxOutputTokens:     sqldb.Int4{Int32: 16000, Valid: true},
			LimitsSource:        modelclient.LimitsSourceUser,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 构造约 245K tokens 的大 Prompt：主路由 400K 容量放行但返回 HTTP 502，备用路由 239K 预检跳过。
	var gotErr error
	for _, runErr := range llm.GenerateContent(context.Background(), &model.LLMRequest{
		Contents: []*genai.Content{
			genai.NewContentFromText(strings.Repeat("a", 245000*4), genai.RoleUser),
		},
	}, false) {
		if runErr != nil {
			gotErr = runErr
		}
	}
	if gotErr == nil {
		t.Fatal("expected multi-route error, got nil")
	}
	if primaryCalls.Load() < 1 {
		t.Fatalf("primaryCalls=%d, want >= 1", primaryCalls.Load())
	}
	if backupCalls.Load() != 0 {
		t.Fatalf("backupCalls=%d, want 0 (oversized prompt must be rejected before HTTP)", backupCalls.Load())
	}

	// 错误文本应同时汇总主路由 HTTP 502 与备用路由容量跳过信息，供运维日志直接定位。
	errText := gotErr.Error()
	if !strings.Contains(errText, "route#0") || !strings.Contains(errText, "502") {
		t.Fatalf("expected primary route HTTP 502 in aggregated error, got %q", errText)
	}
	if !strings.Contains(errText, "route#1") || !strings.Contains(errText, "grok-4.7-backup") {
		t.Fatalf("expected backup route capacity skip in aggregated error, got %q", errText)
	}

	// Unwrap() []error 同时保留所有失败路由哨兵，供调用侧按需检索 APIError 与容量哨兵。
	if !errors.Is(gotErr, ErrRouteContextCapacityExceeded) {
		t.Fatalf("expected errors.Is(gotErr, ErrRouteContextCapacityExceeded)=true via MultiRouteError.Unwrap()")
	}
	var apiErr *modelclient.APIError
	if !errors.As(gotErr, &apiErr) || apiErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected errors.As APIError status 502, got %+v", apiErr)
	}
	// 公开运行错误应同时反映主路由真实 HTTP 502 故障与备用路由窗口无法接管，而非吞掉主路由错误。
	if gotPublic := publicRunError(gotErr); gotPublic != "Model provider request failed with HTTP 502 (backup route context window could not accommodate failover)." {
		t.Fatalf("publicRunError=%q, want HTTP 502 with backup window note instead of misleading pure context window error", gotPublic)
	}
}

func TestResolveAttemptCompactionThresholdCapsAtBackupRouteBudget(t *testing.T) {
	policy := DefaultCompactionBudgetPolicy()
	runner := &Runner{
		model:                  modelclient.New(),
		compactionBudgetPolicy: policy,
	}

	t.Run("caps primary 256K soft threshold to backup route 239K compaction budget", func(t *testing.T) {
		routes := []store.ModelRoute{
			{
				ID:                  uuid.New(),
				Enabled:             true,
				ProviderBaseUrl:     "https://primary.example/v1",
				Model:               "gpt-5.4-large",
				ContextWindowTokens: sqldb.Int4{Int32: 400000, Valid: true},
				MaxInputTokens:      sqldb.Int4{Int32: 400000, Valid: true},
				MaxOutputTokens:     sqldb.Int4{Int32: 16000, Valid: true},
				LimitsSource:        modelclient.LimitsSourceUser,
			},
			{
				ID:                  uuid.New(),
				Enabled:             true,
				ProviderBaseUrl:     "https://backup.example/v1",
				Model:               "grok-4.7",
				ContextWindowTokens: sqldb.Int4{Int32: 239000, Valid: true},
				MaxInputTokens:      sqldb.Int4{Int32: 239000, Valid: true},
				MaxOutputTokens:     sqldb.Int4{Int32: 16000, Valid: true},
				LimitsSource:        modelclient.LimitsSourceUser,
			},
		}

		got := runner.resolveAttemptCompactionThreshold(routes)
		backupBudget := ComputeRouteCompactionBudget(ResolveRouteModelLimits(routes[1], runner.model), policy)
		if got != backupBudget.CompactAtTokens {
			t.Fatalf("resolveAttemptCompactionThreshold=%d, want backup CompactAtTokens %d (< 239000)", got, backupBudget.CompactAtTokens)
		}
		if got >= 239000 {
			t.Fatalf("threshold %d must stay strictly below backup 239K window", got)
		}
	})

	t.Run("ignores tiny auxiliary backup route below half of primary threshold", func(t *testing.T) {
		routes := []store.ModelRoute{
			{
				ID:                  uuid.New(),
				Enabled:             true,
				ProviderBaseUrl:     "https://primary.example/v1",
				Model:               "gpt-5.4-large",
				ContextWindowTokens: sqldb.Int4{Int32: 400000, Valid: true},
				MaxInputTokens:      sqldb.Int4{Int32: 400000, Valid: true},
				MaxOutputTokens:     sqldb.Int4{Int32: 16000, Valid: true},
				LimitsSource:        modelclient.LimitsSourceUser,
			},
			{
				ID:                  uuid.New(),
				Enabled:             true,
				ProviderBaseUrl:     "https://tiny.example/v1",
				Model:               "tiny-32k",
				ContextWindowTokens: sqldb.Int4{Int32: 32000, Valid: true},
				MaxInputTokens:      sqldb.Int4{Int32: 32000, Valid: true},
				MaxOutputTokens:     sqldb.Int4{Int32: 4000, Valid: true},
				LimitsSource:        modelclient.LimitsSourceUser,
			},
		}

		primaryBudget := ComputeRouteCompactionBudget(ResolveRouteModelLimits(routes[0], runner.model), policy)
		got := runner.resolveAttemptCompactionThreshold(routes)
		if got != primaryBudget.CompactAtTokens {
			t.Fatalf("resolveAttemptCompactionThreshold=%d, want primary CompactAtTokens %d when backup route is tiny", got, primaryBudget.CompactAtTokens)
		}
	})
}

func TestADKRequestToModelClientHydratesRecentToolImagesAndPreservesToolPairing(t *testing.T) {
	ctx := context.Background()
	artifactService := artifact.InMemoryService()
	workspaceID := uuid.New()
	cardID := uuid.New()
	appName, userID, sessionID := agentsession.Identity(workspaceID, cardID)

	saveImage := func(name, mimeType string, data []byte) int64 {
		resp, err := artifactService.Save(ctx, &artifact.SaveRequest{
			AppName:   appName,
			UserID:    userID,
			SessionID: sessionID,
			FileName:  name,
			Part:      genai.NewPartFromBytes(data, mimeType),
		})
		if err != nil {
			t.Fatalf("save image artifact %s: %v", name, err)
		}
		return resp.Version
	}

	var contents []*genai.Content
	// 构造 4 轮工具图片（超过 maxPromptToolImageCount=3），验证最早一张会被自动跳过水合，仅保留最近 3 张，
	// 且平行工具调用批次中的所有 role="tool" 响应会完整配对后才插入 user 多模态图片消息。
	for round := 1; round <= 4; round++ {
		callID := fmt.Sprintf("call-img-%d", round)
		imgName := fmt.Sprintf("tool-image-%d.png", round)
		ver := saveImage(imgName, "image/png", []byte{0x89, 0x50, 0x4e, 0x47, byte(round)})
		fc := genai.NewPartFromFunctionCall("view_image", map[string]any{"round": round})
		fc.FunctionCall.ID = callID

		var modelParts []*genai.Part
		modelParts = append(modelParts, fc)
		var respParts []*genai.Part
		respParts = append(respParts, &genai.Part{
			FunctionResponse: &genai.FunctionResponse{
				ID:   callID,
				Name: "view_image",
				Response: map[string]any{
					"status": "ok",
					imageArtifactsFieldKey: []map[string]any{{
						imageArtifactRefKey:     imgName,
						imageArtifactVersionKey: ver,
						imageArtifactMIMEKey:    "image/png",
						imageArtifactBytesKey:   5,
					}},
				},
			},
		})
		if round == 4 {
			// 在第 4 轮加入第二个并行普通工具调用，验证同一批次的两个 tool 响应必须连续相邻，
			// 多模态图片 user 消息只能跟在整批 tool 响应之后。
			fc2 := genai.NewPartFromFunctionCall("phone_device_status", map[string]any{})
			fc2.FunctionCall.ID = "call-status-4"
			modelParts = append(modelParts, fc2)
			respParts = append(respParts, &genai.Part{
				FunctionResponse: &genai.FunctionResponse{
					ID:       "call-status-4",
					Name:     "phone_device_status",
					Response: map[string]any{"battery": 95},
				},
			})
		}
		contents = append(contents,
			&genai.Content{Role: genai.RoleModel, Parts: modelParts},
			&genai.Content{Role: genai.RoleUser, Parts: respParts},
		)
	}

	req := &model.LLMRequest{Contents: contents}
	messages, _, err := adkRequestToModelClientWithArtifacts(ctx, req, artifactService, workspaceID, cardID)
	if err != nil {
		t.Fatalf("adkRequestToModelClientWithArtifacts failed: %v", err)
	}

	var imageUserMsgs int
	for i, msg := range messages {
		if msg.HasImageParts() {
			imageUserMsgs++
			if msg.Role != "user" {
				t.Fatalf("message[%d] role=%q, want user", i, msg.Role)
			}
			if i == 0 || messages[i-1].Role != "tool" {
				t.Fatalf("message[%d] multimodal user message must immediately follow tool responses, prev=%+v", i, messages[i-1])
			}
		}
		if msg.Role == "assistant" && len(msg.ToolCalls) == 2 {
			if i+2 >= len(messages) || messages[i+1].Role != "tool" || messages[i+2].Role != "tool" {
				t.Fatalf("parallel tool responses broken around index %d: %+v", i, messages[i:])
			}
			if messages[i+1].ToolCallID != "call-img-4" || messages[i+2].ToolCallID != "call-status-4" {
				t.Fatalf("unexpected tool response order: %s, %s", messages[i+1].ToolCallID, messages[i+2].ToolCallID)
			}
			if i+3 >= len(messages) || !messages[i+3].HasImageParts() {
				t.Fatalf("expected multimodal user image message right after parallel tool batch at %d", i+3)
			}
		}
	}
	if imageUserMsgs != 3 {
		t.Fatalf("hydrated image user messages=%d, want 3 (capped by maxPromptToolImageCount)", imageUserMsgs)
	}

	// 验证估算 Token：应计入保留的 3 张图片估算开销（约 3 * 1100 = 3300），而非原始二进制字节。
	tokens := estimateADKRequestTokens(req)
	if tokens < 3300 || tokens > 5000 {
		t.Fatalf("estimateADKRequestTokens=%d, want around 3300..5000 for 3 images + metadata", tokens)
	}

	if repeatedToolLoop(messages) {
		t.Fatalf("distinct tool arguments should not trigger repeatedToolLoop")
	}
}

func TestADKRequestToModelClientSupportsDirectImagePartsAndGracefulFallback(t *testing.T) {
	req := &model.LLMRequest{
		Contents: []*genai.Content{
			{
				Role: genai.RoleUser,
				Parts: []*genai.Part{
					genai.NewPartFromText("Look at this:"),
					genai.NewPartFromBytes([]byte{0x89, 0x50, 0x4e, 0x47}, "image/png"),
					genai.NewPartFromBytes([]byte("audio-bytes"), "audio/mp3"),
				},
			},
		},
	}
	messages, _, err := adkRequestToModelClient(req)
	if err != nil {
		t.Fatalf("adkRequestToModelClient failed: %v", err)
	}
	if len(messages) != 1 || !messages[0].HasImageParts() {
		t.Fatalf("messages=%+v", messages)
	}
	if len(messages[0].Parts) != 3 {
		t.Fatalf("parts len=%d, want 3 (text + image + placeholder)", len(messages[0].Parts))
	}
	if !strings.Contains(messages[0].Parts[2].Text, "non-image inline media") {
		t.Fatalf("unexpected fallback placeholder: %q", messages[0].Parts[2].Text)
	}
}

func TestADKRouteModelIntraTurnReasoningPassthroughFailoverAndIsolation(t *testing.T) {
	t.Run("replays reasoning and thought_signature within same route without leaking to ADK parts", func(t *testing.T) {
		var capturedRequests [][]modelclient.Message
		call := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			call++
			var req struct {
				Messages []modelclient.Message `json:"messages"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode request: %v", err)
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			capturedRequests = append(capturedRequests, req.Messages)
			w.Header().Set("Content-Type", "application/json")
			if call == 1 {
				_, _ = w.Write([]byte(`{
					"choices":[{
						"message":{
							"role":"assistant",
							"reasoning_content":"step 1 internal reasoning",
							"tool_calls":[{
								"id":"call-step-1",
								"type":"function",
								"function":{"name":"inspect","arguments":"{\"id\":1}"},
								"extra_content":{"google":{"thought_signature":"sig-step-1"}}
							}]
						}
					}]
				}`))
				return
			}
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","reasoning_content":"final thought","content":"verified"}}]}`))
		}))
		defer server.Close()

		routeID := uuid.New()
		llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
			{ID: routeID, Enabled: true, ProviderType: "openai_compatible", ProviderBaseUrl: server.URL, Model: "gemini-thinking"},
		})
		if err != nil {
			t.Fatal(err)
		}

		req := &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("inspect item 1", genai.RoleUser)}}
		var firstResp *model.LLMResponse
		for resp, err := range llm.GenerateContent(context.Background(), req, false) {
			if err != nil {
				t.Fatalf("step 1 failed: %v", err)
			}
			if !resp.Partial {
				firstResp = resp
			}
		}
		if firstResp == nil || firstResp.Content == nil {
			t.Fatal("missing step 1 response")
		}
		// 严格验证 ADK LLMResponse 中绝不混入 Thought 或 ThoughtSignature，确保不会进入持久化会话或压缩摘要。
		for _, p := range firstResp.Content.Parts {
			if p.Thought || len(p.ThoughtSignature) > 0 {
				t.Fatalf("reasoning leaked into ADK response part: %+v", p)
			}
		}

		// 模拟 ADK 工具执行后发起本 Turn 第二步调用。
		req.Contents = append(req.Contents,
			firstResp.Content,
			genai.NewContentFromParts([]*genai.Part{{
				FunctionResponse: &genai.FunctionResponse{
					ID: "call-step-1", Name: "inspect", Response: map[string]any{"status": "ok"},
				},
			}}, genai.RoleUser),
		)
		var secondResp *model.LLMResponse
		for resp, err := range llm.GenerateContent(context.Background(), req, false) {
			if err != nil {
				t.Fatalf("step 2 failed: %v", err)
			}
			if !resp.Partial {
				secondResp = resp
			}
		}
		if secondResp == nil || textFromADKContent(secondResp.Content) != "verified" {
			t.Fatalf("unexpected step 2 response: %+v", secondResp)
		}
		if len(capturedRequests) != 2 || len(capturedRequests[1]) != 3 {
			t.Fatalf("capturedRequests=%+v", capturedRequests)
		}
		assistantMsg := capturedRequests[1][1]
		if assistantMsg.Reasoning == nil || assistantMsg.Reasoning.Text != "step 1 internal reasoning" {
			t.Fatalf("step 2 assistant message missing replayed reasoning: %+v", assistantMsg)
		}
		if len(assistantMsg.ToolCalls) != 1 || assistantMsg.ToolCalls[0].ThoughtSignature != "sig-step-1" {
			t.Fatalf("step 2 assistant tool_call missing replayed thought_signature: %+v", assistantMsg.ToolCalls)
		}

		// 验证跨 Turn 隔离：新 Turn 创建新的 adkRouteModel 实例，即使历史中含上一 Turn 工具调用，也不会回填任何思考。
		nextTurnLLM, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
			{ID: routeID, Enabled: true, ProviderType: "openai_compatible", ProviderBaseUrl: server.URL, Model: "gemini-thinking"},
		})
		if err != nil {
			t.Fatal(err)
		}
		nextReq := &model.LLMRequest{
			Contents: append(req.Contents,
				secondResp.Content,
				genai.NewContentFromText("follow up turn", genai.RoleUser),
			),
		}
		for _, err := range nextTurnLLM.GenerateContent(context.Background(), nextReq, false) {
			if err != nil {
				t.Fatalf("next turn failed: %v", err)
			}
		}
		if len(capturedRequests) != 3 {
			t.Fatalf("expected 3 server calls, got %d", len(capturedRequests))
		}
		prevTurnAssistant := capturedRequests[2][1]
		if prevTurnAssistant.Reasoning != nil || (len(prevTurnAssistant.ToolCalls) > 0 && prevTurnAssistant.ToolCalls[0].ThoughtSignature != "") {
			t.Fatalf("new turn leaked prior turn reasoning: %+v", prevTurnAssistant)
		}
	})

	t.Run("drops foreign route reasoning on mid-turn failover and preserves new route reasoning", func(t *testing.T) {
		var primaryCalls atomic.Int32
		primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if primaryCalls.Add(1) == 1 {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{
					"choices":[{
						"message":{
							"role":"assistant",
							"reasoning_content":"primary route private thought",
							"tool_calls":[{
								"id":"call-primary-1",
								"type":"function",
								"function":{"name":"step_a","arguments":"{}"},
								"extra_content":{"google":{"thought_signature":"sig-primary-1"}}
							}]
						}
					}]
				}`))
				return
			}
			http.Error(w, "primary down", http.StatusServiceUnavailable)
		}))
		defer primary.Close()

		var backupReqs [][]modelclient.Message
		backupCalls := 0
		backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			backupCalls++
			var req struct {
				Messages []modelclient.Message `json:"messages"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode backup request: %v", err)
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			backupReqs = append(backupReqs, req.Messages)
			w.Header().Set("Content-Type", "application/json")
			if backupCalls == 1 {
				_, _ = w.Write([]byte(`{
					"choices":[{
						"message":{
							"role":"assistant",
							"reasoning_content":"backup route step 2 thought",
							"tool_calls":[{
								"id":"call-backup-2",
								"type":"function",
								"function":{"name":"step_b","arguments":"{}"}
							}]
						}
					}]
				}`))
				return
			}
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"backup finished"}}]}`))
		}))
		defer backup.Close()

		llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
			{ID: uuid.New(), Enabled: true, ProviderType: "openai_compatible", ProviderBaseUrl: primary.URL, Model: "primary-model"},
			{ID: uuid.New(), Enabled: true, ProviderType: "openai_compatible", ProviderBaseUrl: backup.URL, Model: "backup-model"},
		})
		if err != nil {
			t.Fatal(err)
		}

		req := &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("run workflow", genai.RoleUser)}}
		stepCall := func() *genai.Content {
			t.Helper()
			var out *genai.Content
			for resp, err := range llm.GenerateContent(context.Background(), req, false) {
				if err != nil {
					t.Fatalf("GenerateContent failed: %v", err)
				}
				if !resp.Partial {
					out = resp.Content
				}
			}
			return out
		}

		// Step 1: 命中 Primary
		c1 := stepCall()
		req.Contents = append(req.Contents, c1, genai.NewContentFromParts([]*genai.Part{{
			FunctionResponse: &genai.FunctionResponse{ID: "call-primary-1", Name: "step_a", Response: map[string]any{"ok": true}},
		}}, genai.RoleUser))

		// Step 2: Primary 故障，切换到 Backup；发往 Backup 的请求不能带 Primary 的思考或签名。
		c2 := stepCall()
		if len(backupReqs) != 1 {
			t.Fatalf("expected 1 backup call on step 2, got %d", len(backupReqs))
		}
		primaryAssistantOnBackup := backupReqs[0][1]
		if primaryAssistantOnBackup.Reasoning != nil || primaryAssistantOnBackup.ToolCalls[0].ThoughtSignature != "" {
			t.Fatalf("failover leaked primary reasoning/signature to backup route: %+v", primaryAssistantOnBackup)
		}

		// Step 3: 继续停留在 Backup；Backup 自己的 Step 2 思考应当回传，Primary 的 Step 1 仍保持剥离。
		req.Contents = append(req.Contents, c2, genai.NewContentFromParts([]*genai.Part{{
			FunctionResponse: &genai.FunctionResponse{ID: "call-backup-2", Name: "step_b", Response: map[string]any{"ok": true}},
		}}, genai.RoleUser))
		c3 := stepCall()
		if textFromADKContent(c3) != "backup finished" {
			t.Fatalf("unexpected step 3 answer: %q", textFromADKContent(c3))
		}
		if len(backupReqs) != 2 || len(backupReqs[1]) != 5 {
			t.Fatalf("unexpected backupReqs on step 3: %+v", backupReqs)
		}
		if backupReqs[1][1].Reasoning != nil {
			t.Fatalf("step 3 leaked primary reasoning: %+v", backupReqs[1][1])
		}
		if backupReqs[1][3].Reasoning == nil || backupReqs[1][3].Reasoning.Text != "backup route step 2 thought" {
			t.Fatalf("step 3 missing backup route own reasoning: %+v", backupReqs[1][3])
		}
	})

	t.Run("drops optional reasoning instead of failing route when base prompt fits capacity", func(t *testing.T) {
		var sawReasoning []bool
		call := 0
		hugeThought := strings.Repeat("长思考内容", 4000)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			call++
			var req struct {
				Messages []modelclient.Message `json:"messages"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode request: %v", err)
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			hasReasoning := false
			for _, m := range req.Messages {
				if m.Reasoning != nil && m.Reasoning.Text != "" {
					hasReasoning = true
				}
			}
			sawReasoning = append(sawReasoning, hasReasoning)
			w.Header().Set("Content-Type", "application/json")
			if call == 1 {
				payload, _ := json.Marshal(map[string]any{
					"choices": []map[string]any{{
						"message": map[string]any{
							"role":              "assistant",
							"reasoning_content": hugeThought,
							"tool_calls": []map[string]any{{
								"id":       "call-cap-1",
								"type":     "function",
								"function": map[string]any{"name": "inspect", "arguments": `{}`},
							}},
						},
					}},
				})
				_, _ = w.Write(payload)
				return
			}
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"completed within budget"}}]}`))
		}))
		defer server.Close()

		llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{{
			ID:                  uuid.New(),
			Enabled:             true,
			ProviderType:        "openai_compatible",
			ProviderBaseUrl:     server.URL,
			Model:               "tight-window-model",
			ContextWindowTokens: sqldb.Int4{Int32: 4096, Valid: true},
			MaxInputTokens:      sqldb.Int4{Int32: 2000, Valid: true},
			LimitsSource:        "user",
		}})
		if err != nil {
			t.Fatal(err)
		}

		req := &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("short prompt", genai.RoleUser)}}
		var first *genai.Content
		for resp, err := range llm.GenerateContent(context.Background(), req, false) {
			if err != nil {
				t.Fatalf("step 1 failed: %v", err)
			}
			if !resp.Partial {
				first = resp.Content
			}
		}
		req.Contents = append(req.Contents, first, genai.NewContentFromParts([]*genai.Part{{
			FunctionResponse: &genai.FunctionResponse{ID: "call-cap-1", Name: "inspect", Response: map[string]any{"ok": true}},
		}}, genai.RoleUser))
		var second *genai.Content
		for resp, err := range llm.GenerateContent(context.Background(), req, false) {
			if err != nil {
				t.Fatalf("step 2 should drop huge optional reasoning instead of failing capacity check: %v", err)
			}
			if !resp.Partial {
				second = resp.Content
			}
		}
		if textFromADKContent(second) != "completed within budget" {
			t.Fatalf("unexpected step 2 output: %q", textFromADKContent(second))
		}
		if len(sawReasoning) != 2 || sawReasoning[0] || sawReasoning[1] {
			t.Fatalf("expected reasoning omitted on step 2 due to tight capacity, sawReasoning=%v", sawReasoning)
		}
	})
}
