package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/v2/session"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelauth"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/testdb"
)

func testRunnerSettings(modelURL, model string) store.AgentSettingsInput {
	return store.AgentSettingsInput{
		Routes: []store.ModelRouteInput{{
			Enabled: true, ProviderType: "openai_compatible",
			ProviderBaseURL: modelURL, Model: model,
		}},
	}
}

func TestRetryableModelRouteErrorClassification(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "rate limit", err: &modelclient.APIError{StatusCode: 429}, want: true},
		{name: "provider payment or quota", err: &modelclient.APIError{StatusCode: 402}, want: true},
		{name: "provider unavailable", err: &modelclient.APIError{StatusCode: 503}, want: true},
		{name: "bad request", err: &modelclient.APIError{StatusCode: 400}, want: false},
		// 生产 Trace a38e9edf：额度包在 400 里，属于当前路由自身不可用，必须继续切换备用路由。
		{name: "400 subscription sharing usage limit", err: &modelclient.APIError{
			StatusCode: 400,
			Body:       `{"error":{"message":"The ChatGPT user has reached their Subscription Sharing usage limit. Ask the user to try again after their usage limit resets or use an API key instead.","type":"invalid_request_error","param":null,"code":"subscription_sharing_usage_limit_exceeded"},"sequence_number":3}`,
		}, want: true},
		{name: "400 insufficient quota", err: &modelclient.APIError{
			StatusCode: 400,
			Body:       `{"error":{"message":"You exceeded your current quota","type":"insufficient_quota","code":"insufficient_quota"}}`,
		}, want: true},
		{name: "400 context length exceeded", err: &modelclient.APIError{
			StatusCode: 400,
			Body:       `{"error":{"message":"This model's maximum context length is 128000 tokens","type":"invalid_request_error","code":"context_length_exceeded"}}`,
		}, want: false},
		{name: "400 invalid parameter", err: &modelclient.APIError{
			StatusCode: 400,
			Body:       `{"error":{"message":"Missing required parameter: 'messages'","type":"invalid_request_error","param":"messages","code":null}}`,
		}, want: false},
		// 生产 card 83261117：中转把上游偶发失败包装成 HTTP 400，code 明确写着
		// upstream_error；这类 provider 侧故障必须继续切换备用路由。
		{name: "400 upstream error", err: &modelclient.APIError{
			StatusCode: 400,
			Body:       `{"error":{"message":"upstream request failed: no available channel","type":"new_api_error","param":null,"code":"upstream_error"}}`,
		}, want: true},
		{name: "400 upstream timeout", err: &modelclient.APIError{
			StatusCode: 400,
			Body:       `{"error":{"message":"upstream timed out while contacting provider","type":"new_api_error","code":"upstream_timeout"}}`,
		}, want: true},
		{name: "400 invalid request stays fatal", err: &modelclient.APIError{
			StatusCode: 400,
			Body:       `{"error":{"message":"Invalid request: messages must not be empty","type":"invalid_request_error","param":"messages","code":"invalid_request"}}`,
		}, want: false},
		{name: "task error", err: domain.ErrInvalidTransition, want: false},
		{name: "model auth unavailable", err: modelauth.ErrUnavailable, want: true},
		{name: "reauth", err: modelauth.ErrReauthRequired, want: true},
		{name: "malformed response", err: modelclient.ErrMalformedResponse, want: true},
		{name: "cancelled", err: context.Canceled, want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := isRetryableModelRouteError(ctx, test.err); got != test.want {
				t.Fatalf("retryable=%v, want %v for %v", got, test.want, test.err)
			}
		})
	}
}

// 额度类 400 只能换路由：在原路由重试既不会恢复额度，也会继续打同一个不可用账号。
func TestRetryableModelRequestErrorKeepsQuota400OutOfSameRouteRetry(t *testing.T) {
	ctx := context.Background()
	quota := &modelclient.APIError{
		StatusCode: 400,
		Body:       `{"error":{"message":"The ChatGPT user has reached their Subscription Sharing usage limit.","type":"invalid_request_error","code":"subscription_sharing_usage_limit_exceeded"}}`,
	}
	if !isRetryableModelRouteError(ctx, quota) {
		t.Fatal("quota 400 must be retryable on another route")
	}
	if isRetryableModelRequestError(ctx, quota) {
		t.Fatal("quota 400 must not be retried on the same route")
	}
	// 真正的短暂故障仍然在原路由重试。
	for _, status := range []int{408, 429, 503} {
		if !isRetryableModelRequestError(ctx, &modelclient.APIError{StatusCode: status}) {
			t.Fatalf("status %d should still retry on the same route", status)
		}
	}
}

// 上游偶发失败虽然也是 400，但与 5xx 同性质：先在原路由短退避重试一次，
// 无备用路由时也能自愈；参数类 400 仍然不可重试，避免整轮被无效重试拖住。
func TestRetryableModelRequestErrorAllowsUpstream400SameRouteRetry(t *testing.T) {
	ctx := context.Background()
	upstream := &modelclient.APIError{
		StatusCode: 400,
		Body:       `{"error":{"message":"upstream request failed: no available channel","type":"new_api_error","code":"upstream_error"}}`,
	}
	if !isRetryableModelRouteError(ctx, upstream) {
		t.Fatal("upstream 400 must be retryable on another route")
	}
	if !isRetryableModelRequestError(ctx, upstream) {
		t.Fatal("upstream 400 must be retried once on the same route")
	}
	invalid := &modelclient.APIError{
		StatusCode: 400,
		Body:       `{"error":{"message":"Invalid request: messages must not be empty","type":"invalid_request_error","code":"invalid_request"}}`,
	}
	if isRetryableModelRouteError(ctx, invalid) {
		t.Fatal("invalid request 400 must stay fatal instead of failing over")
	}
	if isRetryableModelRequestError(ctx, invalid) {
		t.Fatal("invalid request 400 must not be retried")
	}
}

func TestCommentWakesDispatcherWithoutWaitingForPoll(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	modelHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		writeModelResponse(t, w, "woke without the ticker", nil)
	}))
	defer modelHTTP.Close()

	workspace, _ := dataStore.CreateWorkspace(ctx, "Wake Workspace")
	human, _ := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	project, _ := dataStore.CreateProject(ctx, workspace.ID, "Project", "")
	card, _ := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID, "Card", "", uuid.NullUUID{}, 1)
	if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelHTTP.URL, "fake-model")); err != nil {
		t.Fatal(err)
	}

	// Polling and maintenance are deliberately far beyond the assertion window;
	// a fast completion therefore proves SubmitSessionComment triggered Wake.
	runCtx, cancel := context.WithCancel(ctx)
	dispatcher := NewDispatcher(dataStore, modelclient.New(), nil, DispatcherConfig{
		PollInterval: time.Hour, MaintenanceEvery: time.Hour,
		MaxConcurrent: 1, LeaseDuration: time.Minute,
		SessionService: session.InMemoryService(),
	})
	dataStore.SetWorkReadyNotifier(dispatcher.Wake)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := dispatcher.Run(runCtx); err != nil {
			t.Errorf("dispatcher: %v", err)
		}
	}()

	turn, err := dataStore.SubmitSessionComment(ctx, store.SubmitSessionCommentParams{
		WorkspaceID: workspace.ID, CardID: card.ID, AuthorSourceID: human.ID,
		Content: "start now", IdempotencyKey: "wake-turn",
		DispatchMode: domain.DispatchModeEnqueue,
	})
	if err != nil {
		cancel()
		wg.Wait()
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	var status string
	var scanErr error
	for {
		scanErr = pool.QueryRow(ctx,
			"SELECT status FROM turn_attempts WHERE workspace_id=$1 AND turn_id=$2",
			workspace.ID, turn.TurnID,
		).Scan(&status)
		if scanErr == nil && status == string(domain.AttemptStatusCompleted) {
			break
		}
		if scanErr != nil && !errors.Is(scanErr, sqldb.ErrNoRows) {
			cancel()
			wg.Wait()
			t.Fatal(scanErr)
		}
		if time.Now().After(deadline) {
			cancel()
			wg.Wait()
			t.Fatalf("comment was not claimed without the poll, status=%q err=%v", status, scanErr)
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	wg.Wait()
}

func TestTwoDispatchersExecuteOneTurnOnce(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	var modelCalls int
	var mu sync.Mutex
	modelHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		modelCalls++
		mu.Unlock()
		time.Sleep(40 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		writeModelResponse(t, w, "one dispatcher result", nil)
	}))
	defer modelHTTP.Close()

	workspace, _ := dataStore.CreateWorkspace(ctx, "Dispatcher Workspace")
	human, _ := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	project, _ := dataStore.CreateProject(ctx, workspace.ID, "Project", "")
	card, _ := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID, "Card", "", uuid.NullUUID{}, 1)
	if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelHTTP.URL, "fake-model")); err != nil {
		t.Fatal(err)
	}
	turn, err := dataStore.SubmitSessionComment(ctx, store.SubmitSessionCommentParams{
		WorkspaceID: workspace.ID, CardID: card.ID, AuthorSourceID: human.ID,
		Content: "execute exactly once", IdempotencyKey: "dispatcher-turn",
		DispatchMode: domain.DispatchModeEnqueue,
	})
	if err != nil {
		t.Fatal(err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	dispatcherConfig := DispatcherConfig{
		PollInterval: 10 * time.Millisecond, MaintenanceEvery: time.Second,
		MaxConcurrent: 1, LeaseDuration: time.Minute,
		SessionService: session.InMemoryService(),
	}
	dispatchers := []*Dispatcher{
		NewDispatcher(dataStore, modelclient.New(), nil, dispatcherConfig),
		NewDispatcher(dataStore, modelclient.New(), nil, dispatcherConfig),
	}
	var wg sync.WaitGroup
	for _, dispatcher := range dispatchers {
		wg.Add(1)
		go func(d *Dispatcher) {
			defer wg.Done()
			if err := d.Run(runCtx); err != nil {
				t.Errorf("dispatcher: %v", err)
			}
		}(dispatcher)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		var status string
		err := pool.QueryRow(ctx,
			"SELECT status FROM turn_attempts WHERE workspace_id=$1 AND turn_id=$2",
			workspace.ID, turn.TurnID,
		).Scan(&status)
		if err == nil && status == string(domain.AttemptStatusCompleted) {
			break
		}
		if err != nil && !errors.Is(err, sqldb.ErrNoRows) {
			cancel()
			wg.Wait()
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			cancel()
			wg.Wait()
			t.Fatalf("turn did not complete, last status=%q err=%v", status, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	wg.Wait()

	mu.Lock()
	calls := modelCalls
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("two dispatchers executed one turn %d times", calls)
	}
}

func TestRunnerLateModelResponseAfterInterruptCannotPersistResult(t *testing.T) {

	dataStore, _ := newAgentIntegrationStore(t)
	ctx := context.Background()

	t.Run("provider timeout", func(t *testing.T) {
		modelHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(1200 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			writeModelResponse(t, w, "late response", nil)
		}))
		defer modelHTTP.Close()
		status, summary, _, _ := runFailureScenario(t, dataStore, ctx, modelHTTP.URL, time.Second, "")
		if status != string(domain.AttemptStatusFailed) || summary != "Built-in Agent operation timed out." {
			t.Fatalf("status=%q summary=%q", status, summary)
		}
	})

	t.Run("malformed provider response", func(t *testing.T) {
		modelHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{not-json"))
		}))
		defer modelHTTP.Close()
		status, summary, _, _ := runFailureScenario(t, dataStore, ctx, modelHTTP.URL, 0, "")
		if status != string(domain.AttemptStatusFailed) || summary != "Model provider returned an invalid response." {
			t.Fatalf("status=%q summary=%q", status, summary)
		}
	})

	t.Run("runaway tool loop guard", func(t *testing.T) {
		modelHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			writeModelResponse(t, w, "", []modelclient.ToolCall{{
				ID: "loop", Type: "function",
				Function: modelclient.ToolFunction{Name: "unknown_loop_tool", Arguments: "{}"},
			}})
		}))
		defer modelHTTP.Close()
		status, summary, _, _ := runFailureScenario(t, dataStore, ctx, modelHTTP.URL, 0, "")
		if status != string(domain.AttemptStatusFailed) ||
			summary != "Built-in Agent stopped after 8 consecutive identical tool rounds with unchanged results." {
			t.Fatalf("status=%q summary=%q", status, summary)
		}
	})

	t.Run("MCP initialize failure does not block ordinary reply", func(t *testing.T) {
		modelHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			raw, _ := io.ReadAll(r.Body)
			if !bytes.Contains(raw, []byte("failtool")) || !bytes.Contains(raw, []byte("401")) {
				t.Error("model did not receive unavailable connection context")
			}
			if bytes.Contains(raw, []byte("private-mcp-token")) {
				t.Error("remote error body leaked into model context")
			}
			writeModelResponse(t, w, "普通对话仍可继续", nil)
		}))
		defer modelHTTP.Close()
		mcpHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "private-mcp-token", http.StatusUnauthorized)
		}))
		defer mcpHTTP.Close()

		status, summary, workspaceID, cardID := runFailureScenario(t, dataStore, ctx, modelHTTP.URL, 0, mcpHTTP.URL)
		if status != string(domain.AttemptStatusCompleted) || summary != "" {
			t.Fatalf("status=%q summary=%q", status, summary)
		}
		events, err := dataStore.ListCardEvents(ctx, workspaceID, cardID)
		if err != nil {
			t.Fatal(err)
		}
		var warning, answer bool
		for _, event := range events {
			warning = warning || (strings.Contains(event.Content, "failtool") && strings.Contains(event.Content, "/settings/mcp") && strings.Contains(event.Content, "401"))
			answer = answer || strings.Contains(event.Content, "普通对话仍可继续")
		}
		if warning || !answer {
			t.Fatalf("warning=%v answer=%v", warning, answer)
		}
	})

	t.Run("MCP tool transport failure", func(t *testing.T) {
		mcpServer := mcp.NewServer(&mcp.Implementation{Name: "failure-test", Version: "1.0.0"}, nil)
		type input struct {
			Value string `json:"value"`
		}
		type output struct {
			Value string `json:"value"`
		}
		mcp.AddTool(mcpServer, &mcp.Tool{Name: "boom"},
			func(context.Context, *mcp.CallToolRequest, input) (*mcp.CallToolResult, output, error) {
				return nil, output{Value: "unexpected"}, nil
			},
		)
		streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpServer }, nil)
		mcpHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, "read failed", http.StatusInternalServerError)
				return
			}
			_ = r.Body.Close()
			r.Body = io.NopCloser(bytes.NewReader(raw))
			if bytes.Contains(raw, []byte(`"method":"tools/call"`)) {
				http.Error(w, "tool transport failed", http.StatusBadGateway)
				return
			}
			streamable.ServeHTTP(w, r)
		}))
		defer mcpHTTP.Close()

		var modelCalls int
		modelHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			modelCalls++
			if modelCalls == 1 {
				writeModelResponse(t, w, "", []modelclient.ToolCall{{
					ID: "external-failure", Type: "function",
					Function: modelclient.ToolFunction{
						Name:      "call_mcp_tool",
						Arguments: `{"tool_id":"failtool:boom","arguments":{"value":"x"}}`,
					},
				}})
				return
			}
			writeModelResponse(t, w, "", []modelclient.ToolCall{{
				ID: "explain-failure", Type: "function",
				Function: modelclient.ToolFunction{
					Name:      "reply_message",
					Arguments: `{"type":"text","content":"这次没做成，工具连接中断了。","end_turn":true,"idempotency_key":"explain-mcp-failure"}`,
				},
			}})
		}))
		defer modelHTTP.Close()

		status, summary, workspaceID, cardID := runFailureScenario(t, dataStore, ctx, modelHTTP.URL, 0, mcpHTTP.URL)
		if status != string(domain.AttemptStatusCompleted) || summary != "" {
			t.Fatalf("status=%q summary=%q", status, summary)
		}
		events, err := dataStore.ListCardEvents(ctx, workspaceID, cardID)
		if err != nil {
			t.Fatal(err)
		}
		var explained bool
		for _, event := range events {
			if strings.Contains(event.Content, "这次没做成，工具连接中断了。") {
				explained = true
			}
		}
		if !explained {
			t.Fatal("transport failure was not explained in a reply")
		}
	})
}

func TestRunnerModelRetryKeepsAttemptAndExecutedTools(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch calls.Add(1) {
		case 1:
			writeModelResponse(t, w, "", []modelclient.ToolCall{{
				ID: "progress", Type: "function", Function: modelclient.ToolFunction{
					Name: "reply_message", Arguments: `{"type":"text","content":"已执行的进度消息","end_turn":false,"idempotency_key":"progress"}`,
				},
			}})
		case 2:
			fmt.Fprint(w, "{invalid")
		default:
			writeModelResponse(t, w, "重试恢复后正常完成", nil)
		}
	}))
	defer server.Close()
	status, summary, workspaceID, cardID := runFailureScenario(t, dataStore, ctx, server.URL, 0, "")
	if status != string(domain.AttemptStatusCompleted) || summary != "" || calls.Load() != 3 {
		t.Fatalf("status=%s summary=%s calls=%d", status, summary, calls.Load())
	}
	var attempts, turns int
	if err := pool.QueryRow(ctx, `SELECT
  (SELECT count(*) FROM turn_attempts WHERE workspace_id=$1 AND card_id=$2),
  (SELECT count(*) FROM card_turns WHERE workspace_id=$1 AND card_id=$2)`, workspaceID, cardID).Scan(&attempts, &turns); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || turns != 1 {
		t.Fatalf("retry created extra work: attempts=%d turns=%d", attempts, turns)
	}
	events, err := dataStore.ListCardEvents(ctx, workspaceID, cardID)
	if err != nil {
		t.Fatal(err)
	}
	progress := 0
	for _, event := range events {
		if event.Content == "已执行的进度消息" {
			progress++
		}
	}
	if progress != 1 {
		t.Fatalf("executed tool was repeated: progress messages=%d", progress)
	}
}

func runFailureScenario(
	t *testing.T,
	dataStore *store.Store,
	ctx context.Context,
	modelURL string,
	modelTimeout time.Duration,
	mcpURL string,
) (string, string, uuid.UUID, uuid.UUID) {
	t.Helper()
	workspace, err := dataStore.CreateWorkspace(ctx, "Failure "+uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Project", "")
	if err != nil {
		t.Fatal(err)
	}
	card, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID, "Failure card", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelURL, "failure-model"))
	if err != nil {
		t.Fatal(err)
	}
	if mcpURL != "" {
		if _, err := dataStore.SaveMCPConnection(ctx, workspace.ID, store.MCPConnectionInput{
			Name: "failtool", URL: mcpURL, Enabled: true, TimeoutMS: 2000,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := dataStore.CreateHumanTurn(
		ctx, workspace.ID, card.ID, human.ID,
		"exercise failure recovery", "failure-"+uuid.NewString(), domain.DispatchModeEnqueue,
	); err != nil {
		t.Fatal(err)
	}
	claim, err := dataStore.ClaimNextTurnAttempt(
		ctx, workspace.ID, settings.SourceID, time.Now().UTC(), time.Minute,
	)
	if err != nil {
		t.Fatal(err)
	}
	if claim.Attempt.RunnerSourceID != settings.SourceID {
		t.Fatalf("claim source=%s settings source=%s", claim.Attempt.RunnerSourceID, settings.SourceID)
	}

	dispatcher := NewDispatcher(dataStore, modelclient.New(), nil, DispatcherConfig{
		MaxConcurrent: 1, LeaseDuration: time.Minute,
		SessionService: session.InMemoryService(),
	})
	runCtx := ctx
	cancel := func() {}
	if modelTimeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, modelTimeout)
	}
	defer cancel()
	dispatcher.runAttempt(runCtx, *claim)
	attempt, err := dataStore.GetAttempt(ctx, workspace.ID, claim.Attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	return string(attempt.Status), attempt.ErrorSummary, workspace.ID, card.ID
}

type modelRequest struct {
	Model    string                `json:"model"`
	Messages []modelclient.Message `json:"messages"`
	Tools    []any                 `json:"tools"`
}

func requestIncludesTool(request modelRequest, name string) bool {
	raw, err := json.Marshal(request.Tools)
	if err != nil {
		return false
	}
	return bytes.Contains(raw, []byte(`"name":"`+name+`"`))
}

func writeModelResponse(t *testing.T, w http.ResponseWriter, content string, toolCalls []modelclient.ToolCall) {
	t.Helper()
	response := map[string]any{
		"choices": []any{map[string]any{
			"message": map[string]any{
				"content":    content,
				"tool_calls": toolCalls,
			},
		}},
	}
	if err := json.NewEncoder(w).Encode(response); err != nil {
		t.Errorf("encode model response: %v", err)
	}
}

func containsMessage(messages []modelclient.Message, needle string) bool {
	return containsModelMessage(messages, needle)
}

func containsModelMessage(messages []modelclient.Message, needle string) bool {
	for _, message := range messages {
		if strings.Contains(message.Content, needle) {
			return true
		}
	}
	return false
}

func newAgentIntegrationStore(t *testing.T) (*store.Store, *sqldb.DB) {
	t.Helper()
	pool := testdb.OpenDefault(t)
	return store.New(pool), pool
}
