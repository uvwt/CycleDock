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
	"github.com/uvwt/CycleDock/internal/overview"
)

func TestOverviewFailureDiagnosticsLogArgsNilSafe(t *testing.T) {
	var diag *overviewFailureDiagnostics
	if args := diag.logArgs(); len(args) != 0 {
		t.Fatalf("nil diagnostics must not emit args, got %v", args)
	}
	diag = &overviewFailureDiagnostics{
		Stage:          overviewStageRequest,
		Reason:         overviewReasonDeadline,
		ErrorKind:      overviewKindTimeout,
		DurationMS:     130001,
		BudgetMS:       130000,
		InputBytes:     8123,
		InputItems:     48,
		OutputBytes:    0,
		FinishReason:   "length",
		ParseKind:      overview.ParseFailureJSONInvalid,
		ParseRecovered: true,
		Routes:         "route#0 deepseek-chat (openai_compatible): timeout",
	}
	args := diag.logArgs()
	for _, key := range []string{"stage", "reason", "duration_ms", "budget_ms", "input_bytes", "input_items",
		"output_bytes", "finish_reason", "routes", "error_kind", "parse_kind", "parse_recovered"} {
		if !containsKey(args, key) {
			t.Fatalf("log args missing %q: %v", key, args)
		}
	}
}

// 诊断里不允许出现任何原始异常文本字段：上游异常可能整段回显模型输出、请求正文或凭据。
func TestOverviewDiagnosticsEmitOnlySafeEnumerations(t *testing.T) {
	diag := &overviewFailureDiagnostics{
		Stage:     overviewStageParse,
		Reason:    overviewReasonInvalidJSON,
		ErrorKind: overviewKindProviderErr,
		ParseKind: overview.ParseFailureJSONInvalid,
		Routes:    "route#1 grok-4.7 (openai_compatible): stream_cut",
	}
	args := diag.logArgs()
	for _, key := range []string{"raw_error", "error", "output_head", "prompt", "input_text", "output_text"} {
		if containsKey(args, key) {
			t.Fatalf("diagnostics must not log %q: %v", key, args)
		}
	}
	// 枚举值本身必须是闭集里的短标识，能被检索与聚合。
	for _, key := range []string{"error_kind", "parse_kind"} {
		value := argValue(args, key)
		if value == "" {
			t.Fatalf("missing %q in %v", key, args)
		}
		if strings.ContainsAny(value, " \n\t{}[]\"") {
			t.Fatalf("%q must be a bare enumeration, got %q", key, value)
		}
	}
}

func argValue(args []any, key string) string {
	for i := 0; i+1 < len(args); i += 2 {
		if args[i] == key {
			if value, ok := args[i+1].(string); ok {
				return value
			}
		}
	}
	return ""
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

// 多路由失败链必须把每条路由的模型与 provider 摊出来，并用安全枚举说明各自怎么失败的；
// 链里不允许出现上游原始错误正文。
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
	if !strings.Contains(got, "route#0 deepseek-reasoner (openai_compatible): timeout") {
		t.Fatalf("missing first route in %q", got)
	}
	if !strings.Contains(got, "route#1 gpt-6.3-astra (openai_compatible): stream_cut") {
		t.Fatalf("missing second route in %q", got)
	}
	if strings.Contains(got, "unexpected EOF") || strings.Contains(got, "context deadline exceeded") {
		t.Fatalf("route chain must not carry raw error text: %q", got)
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
		"error_kind=stream_cut",
		"duration_ms=",
		"budget_ms=",
		"input_bytes=",
		"input_items=",
		"routes=",
		"route#0 deepseek-reasoner",
	} {
		if !strings.Contains(failureLog, want) {
			t.Fatalf("failure log missing %q:\n%s", want, failureLog)
		}
	}
	// 原始异常正文不得进日志：里面有可能是上游回显的模型输出、请求正文或凭据。
	for _, avoid := range []string{"raw_error=", "unexpected EOF", "output_head="} {
		if strings.Contains(failureLog, avoid) {
			t.Fatalf("failure log must not carry raw error text %q:\n%s", avoid, failureLog)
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

// 落库错误码必须能把「输入没能构造出来」与「模型输出不合规」分开：
// 生产快照里只看到 invalid_output 时，过去无法判断到底是哪一类。
func TestOverviewErrorCodesSeparateInputFromInvalidOutput(t *testing.T) {
	if overviewErrorInput == overviewErrorInvalid {
		t.Fatal("input_error must not reuse invalid_output")
	}
	if overviewErrorCode(&overviewGenerationError{code: overviewErrorInput, err: errors.New("marshal")}) != overviewErrorInput {
		t.Fatal("input failure must persist input_error")
	}
	parseErr := fmt.Errorf("invalid overview JSON: %w", errors.New("bad token"))
	if got := overviewErrorCode(&overviewGenerationError{code: overviewErrorInvalid, err: parseErr}); got != overviewErrorInvalid {
		t.Fatalf("parse failure must persist invalid_output, got %q", got)
	}
	if got := overview.ClassifyParseFailure(parseErr); got != overview.ParseFailureJSONInvalid {
		t.Fatalf("parse failure kind must be json_invalid, got %q", got)
	}
	if overviewErrorCode(errors.New("boom")) != overviewErrorModel {
		t.Fatal("default must stay model_error")
	}
}
