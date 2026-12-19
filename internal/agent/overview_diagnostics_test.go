package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
)

// 诊断文本必须在进日志前就抹掉凭据：上游错误正文里常常整段回显请求头或 key。
func TestOverviewDiagnosticTextRedactsCredentials(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  []string
		avoid []string
	}{
		{
			name:  "authorization header",
			input: "model request failed: Authorization: Bearer abcdefgh12345678 rejected",
			want:  []string{"Bearer [redacted]", "rejected"},
			avoid: []string{"abcdefgh12345678"},
		},
		{
			name:  "api key assignment",
			input: `openai error: api_key=sk-live-9f8f8f8f8f8f8f8f`,
			want:  []string{"[redacted]"},
			avoid: []string{"sk-live-9f8f8f8f8f8f8f8f"},
		},
		{
			name:  "json credential field",
			input: `{"token":"short-lived-abc","message":"boom"}`,
			want:  []string{"[redacted]", "boom"},
			avoid: []string{"short-lived-abc"},
		},
		{
			name:  "cookie header",
			input: "set-cookie: session=zzzzzzzzzzzz; upstream 502",
			want:  []string{"502"},
			avoid: []string{"zzzzzzzzzzzz"},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got := overviewDiagnosticText(test.input, 600)
			for _, want := range test.want {
				if !strings.Contains(got, want) {
					t.Fatalf("diagnostic %q missing %q", got, want)
				}
			}
			for _, avoid := range test.avoid {
				if strings.Contains(got, avoid) {
					t.Fatalf("diagnostic leaked secret %q in %q", avoid, got)
				}
			}
		})
	}
}

// 长正文只保留可辨识的头部，避免一条日志被整段模型输出撑爆。
func TestOverviewDiagnosticTextTruncates(t *testing.T) {
	got := overviewDiagnosticText(strings.Repeat("错", 400), 40)
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("expected truncation marker, got %q", got)
	}
	if len([]rune(got)) > 41 {
		t.Fatalf("truncated text too long: %d runes", len([]rune(got)))
	}
}

// nil 诊断必须安全：调用方会无条件把 logArgs 拼进日志参数。
func TestOverviewFailureDiagnosticsLogArgsNilSafe(t *testing.T) {
	var diag *overviewFailureDiagnostics
	if args := diag.logArgs(); len(args) != 0 {
		t.Fatalf("nil diagnostics must not emit args, got %v", args)
	}
	diag = &overviewFailureDiagnostics{
		Stage:        overviewStageRequest,
		Reason:       overviewReasonDeadline,
		DurationMS:   130001,
		BudgetMS:     130000,
		InputBytes:   8123,
		InputItems:   48,
		OutputBytes:  0,
		FinishReason: "length",
		Routes:       "route#0 deepseek-chat (openai_compatible): timeout",
		RawError:     "context deadline exceeded",
	}
	args := diag.logArgs()
	for _, key := range []string{"stage", "reason", "duration_ms", "budget_ms", "input_bytes", "input_items",
		"output_bytes", "finish_reason", "routes", "raw_error"} {
		if !containsKey(args, key) {
			t.Fatalf("log args missing %q: %v", key, args)
		}
	}
}

func containsKey(args []any, key string) bool {
	for i := 0; i+1 < len(args); i += 2 {
		if value, ok := args[i].(string); ok && value == key {
			return true
		}
	}
	return false
}

func TestOverviewFailureDiagnosticsStopRecordsElapsed(t *testing.T) {
	diag := (&overviewFailureDiagnostics{}).stop(time.Now().Add(-2 * time.Second))
	if diag.DurationMS < 2000 {
		t.Fatalf("duration_ms=%d, want >= 2000", diag.DurationMS)
	}
}

// 多路由失败链必须把每条路由的模型、provider 与原始错误都摊出来，否则无法归因到具体上游。
func TestOverviewRouteFailureChainRendersRoutes(t *testing.T) {
	err := &MultiRouteError{Entries: []RouteFailureEntry{
		{
			RouteIndex: 0,
			RouteID:    uuid.New(),
			Model:      "deepseek-reasoner",
			Provider:   "openai_compatible",
			Err:        fmt.Errorf("create model request: %w", context.DeadlineExceeded),
		},
		{
			RouteIndex: 1,
			RouteID:    uuid.New(),
			Model:      "gpt-6.3-astra",
			Provider:   "openai_compatible",
			Err:        fmt.Errorf("read chat stream: %w", io.ErrUnexpectedEOF),
		},
	}}
	got := overviewRouteFailureChain(err)
	if !strings.Contains(got, "route#0 deepseek-reasoner (openai_compatible)") {
		t.Fatalf("missing first route in %q", got)
	}
	if !strings.Contains(got, "route#1 gpt-6.3-astra (openai_compatible)") {
		t.Fatalf("missing second route in %q", got)
	}
	if !strings.Contains(got, "unexpected EOF") {
		t.Fatalf("missing raw route error in %q", got)
	}
	if got := overviewRouteFailureChain(errors.New("plain")); got != "" {
		t.Fatalf("non multi-route error must render empty chain, got %q", got)
	}
}

// 诊断与错误码必须能从包装里取回：refreshOverviews 只拿到最外层的错误。
func TestOverviewGenerationErrorCarriesCodeAndDiagnostics(t *testing.T) {
	diag := &overviewFailureDiagnostics{Stage: overviewStageParse, Reason: overviewReasonInvalidJSON}
	err := &overviewGenerationError{
		code: overviewErrorInvalid,
		err:  fmt.Errorf("wrap: %w", errors.New("boom")),
		diag: diag,
	}
	if got := overviewErrorCode(err); got != overviewErrorInvalid {
		t.Fatalf("error_code=%q, want %q", got, overviewErrorInvalid)
	}
	if got := overviewFailureDiagnosticsOf(fmt.Errorf("outer: %w", err)); got == nil || got.Reason != overviewReasonInvalidJSON {
		t.Fatalf("wrapped diagnostics lost: %v", got)
	}
	if got := overviewFailureDiagnosticsOf(errors.New("boom")); got != nil {
		t.Fatalf("unexpected diagnostics for plain error: %v", got)
	}
	if got := overviewErrorCode(errors.New("boom")); got != overviewErrorModel {
		t.Fatalf("plain error must fall back to model_error, got %q", got)
	}
}

func TestOverviewErrorCodePrefersTimeoutClassification(t *testing.T) {
	if !isTimeoutRunError(fmt.Errorf("create model request: %w", context.DeadlineExceeded)) {
		t.Fatal("wrapped deadline must count as timeout")
	}
	if !isTimeoutRunError(&net.OpError{Op: "read", Net: "tcp", Err: timeoutNetError{}}) {
		t.Fatal("net timeout must count as timeout")
	}
	if isTimeoutRunError(errors.New("boom")) {
		t.Fatal("plain error must not count as timeout")
	}
}

// timeoutNetError 模拟 net/http 自己抛出的超时：只满足 net.Error(Timeout()==true)，
// 不携带 context.DeadlineExceeded。
type timeoutNetError struct{}

func (timeoutNetError) Error() string   { return "i/o timeout" }
func (timeoutNetError) Timeout() bool   { return true }
func (timeoutNetError) Temporary() bool { return true }

// 生产上第二次失败只得到「run failed before completion」这种无信息量句子，
// 因为公开错误分类漏掉了网络层超时、连接失败和流被掐断三类。这里把三类都钉住。
func TestPublicRunErrorExplainsTransportFailures(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "wrapped context deadline",
			err:  fmt.Errorf("create model request: %w", &url.Error{Op: "Post", URL: "https://api.example.com/v1/chat", Err: context.DeadlineExceeded}),
			want: "Built-in Agent operation timed out.",
		},
		{
			name: "http client timeout without deadline sentinel",
			err:  fmt.Errorf("model request: %w", &url.Error{Op: "Post", URL: "https://api.example.com/v1/chat", Err: timeoutNetError{}}),
			want: "Built-in Agent operation timed out.",
		},
		{
			name: "stream cut mid response",
			err:  fmt.Errorf("read chat stream: %w", io.ErrUnexpectedEOF),
			want: "Model provider closed the connection before the response finished.",
		},
		{
			name: "connection refused",
			err:  fmt.Errorf("create model request: %w", &url.Error{Op: "Post", URL: "https://api.example.com/v1/chat", Err: syscall.ECONNREFUSED}),
			want: "Model provider connection failed.",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := publicRunError(test.err); got != test.want {
				t.Fatalf("public summary=%q, want %q", got, test.want)
			}
		})
	}
	// 多路由链里出现的同类错误同样要透出可读结论，而不是落进默认分支。
	multi := &MultiRouteError{Entries: []RouteFailureEntry{{
		RouteIndex: 0,
		RouteID:    uuid.New(),
		Model:      "deepseek-reasoner",
		Provider:   "openai_compatible",
		Err:        fmt.Errorf("read chat stream: %w", io.ErrUnexpectedEOF),
	}}}
	if got := publicRunError(multi); got != "Model provider closed the connection before the response finished." {
		t.Fatalf("multi-route stream cut summary=%q", got)
	}
	// APIError 仍然优先按状态码说明，不能被网络层分类抢走。
	if got := publicRunError(&modelclient.APIError{StatusCode: 400}); got != "Model provider request failed with HTTP 400." {
		t.Fatalf("api error summary=%q", got)
	}
}

// 端到端：上游把连接掐断时，失败日志必须自带归因（阶段、原因、耗时、输入规模、
// 原始错误、所用路由/模型），而不是只留一句对外摘要。
func TestOverviewRefreshLogsAttributableFailure(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Overview Diagnostics WS")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Diagnostics Project", "")
	if err != nil {
		t.Fatal(err)
	}
	discussion, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}
	insertOverviewComment(t, pool, workspace.ID, discussion.ID, human.ID, "第一轮进展")

	probe := &overviewModelProbe{mode: "cut"}
	modelHTTP := newOverviewModelServer(t, probe)
	defer modelHTTP.Close()
	if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelHTTP.URL, "deepseek-reasoner")); err != nil {
		t.Fatalf("save agent settings: %v", err)
	}

	logs := &recordingLog{}
	dispatcher := NewDispatcher(dataStore, modelclient.New(), slog.New(slog.NewTextHandler(logs, nil)), DispatcherConfig{})
	dispatcher.refreshOverviews(ctx)

	snapshot, err := dataStore.GetProjectOverviewSnapshot(ctx, workspace.ID, project.ID)
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	// 连接被掐断不是超时，也不是模型拒绝了内容，只能算模型侧失败。
	if snapshot.ErrorCode != overviewErrorModel || snapshot.FailureCount != 1 {
		t.Fatalf("expected model_error counted once, got %+v", snapshot)
	}

	failureLog := logs.String()
	if !strings.Contains(failureLog, "Refresh project overview failed") {
		t.Fatalf("failure must still warn:\n%s", failureLog)
	}
	for _, want := range []string{
		"error_code=model_error",
		"stage=request",
		"reason=stream_cut",
		"duration_ms=",
		"budget_ms=",
		"input_bytes=",
		"input_items=",
		"raw_error=",
		"routes=",
		"route#0 deepseek-reasoner",
	} {
		if !strings.Contains(failureLog, want) {
			t.Fatalf("failure log missing %q:\n%s", want, failureLog)
		}
	}
	// 公开摘要也要说清是上游断流，而不是「run failed before completion」。
	if !strings.Contains(failureLog, "closed the connection before the response finished") {
		t.Fatalf("public summary must explain the cut stream:\n%s", failureLog)
	}
	// 日志里不得出现完整 prompt：模型输入只报规模，不报内容。
	if strings.Contains(failureLog, "第一轮进展") {
		t.Fatalf("failure log leaked conversation content:\n%s", failureLog)
	}
}
