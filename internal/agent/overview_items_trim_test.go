package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelauth"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/overview"
)

// argIntValue 取日志参数里的整数字段：trimmed_items 是数字，不是字符串枚举。
func argIntValue(args []any, key string) (int, bool) {
	for i := 0; i+1 < len(args); i += 2 {
		if args[i] == key {
			if value, ok := args[i+1].(int); ok {
				return value, true
			}
		}
	}
	return 0, false
}

// 生产 20:30:11 的失败链里第三条路由（grok-4.7）落在 unknown，无法判断是
// 「上下文容量不足被跳过」「凭据不可用」还是真正的未知错误。这里钉住分类：
// 容量与凭据各有独立枚举，普通未知错误仍归 unknown，不再混成一团。
func TestOverviewProviderErrorKindClassifiesCapacityAndCredential(t *testing.T) {
	cases := []struct {
		name string
		err  error
		kind string
	}{
		{
			name: "pre-request capacity rejection",
			err:  fmt.Errorf("route skipped: %w", ErrRouteContextCapacityExceeded),
			kind: overviewKindRouteCapacity,
		},
		{
			name: "unknown capacity",
			err:  fmt.Errorf("route skipped: %w", ErrRouteContextCapacityUnknown),
			kind: overviewKindRouteCapacity,
		},
		{
			name: "credential not connected",
			err:  fmt.Errorf("load route credential: %w", modelauth.ErrNotConnected),
			kind: overviewKindRouteCredential,
		},
		{
			name: "credential refresh failed",
			err:  fmt.Errorf("refresh credential: %w", modelauth.ErrCredentialRefresh),
			kind: overviewKindRouteCredential,
		},
		{
			name: "genuinely unknown",
			err:  errors.New("synthetic unknown failure"),
			kind: overviewKindUnknown,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			kind, status := overviewProviderErrorKind(test.err)
			if kind != test.kind || status != 0 {
				t.Fatalf("kind=%q status=%d, want kind=%q status=0", kind, status, test.kind)
			}
			// 归类结果必须是闭集里的短标识，能直接进日志。
			if strings.ContainsAny(kind, " \n\t{}[]\"") {
				t.Fatalf("kind %q must be a bare enumeration", kind)
			}
		})
	}
}

// 多路由失败链要把新的容量/凭据枚举摊到每条路由上，并且不得带出原始错误正文。
func TestOverviewRouteFailureChainRendersCapacityAndCredential(t *testing.T) {
	err := &MultiRouteError{Entries: []RouteFailureEntry{
		{RouteIndex: 0, Model: "deepseek-v4.1-flash", Provider: "openai_compatible", Err: context.DeadlineExceeded},
		{RouteIndex: 1, Model: "gpt-6.3-astra", Provider: "openai_compatible", Err: context.DeadlineExceeded},
		{RouteIndex: 2, Model: "grok-4.7", Provider: "openai_compatible",
			Err: fmt.Errorf("route skipped: %w", ErrRouteContextCapacityExceeded)},
		{RouteIndex: 3, Model: "synthetic-cred", Provider: "openai_compatible",
			Err: fmt.Errorf("load credential: %w", modelauth.ErrCredentialRefresh)},
	}}
	got := overviewRouteFailureChain(err)
	for _, want := range []string{
		"route#0 deepseek-v4.1-flash (openai_compatible): timeout",
		"route#2 grok-4.7 (openai_compatible): route_capacity",
		"route#3 synthetic-cred (openai_compatible): route_credential",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("route chain missing %q: %q", want, got)
		}
	}
	for _, avoid := range []string{"synthetic unknown", "context deadline exceeded", "load credential"} {
		if strings.Contains(got, avoid) {
			t.Fatalf("route chain leaked raw text %q: %q", avoid, got)
		}
	}
	if strings.Contains(got, "unknown") {
		t.Fatalf("route chain must not collapse classified routes into unknown: %q", got)
	}
}

// 条目截断的恢复诊断要落成可聚合的数字与枚举，且不出现任何原始文本字段。
func TestOverviewDiagnosticsLogTrimmedItems(t *testing.T) {
	diag := &overviewFailureDiagnostics{
		Stage:          overviewStageParse,
		Reason:         overviewReasonRecoveredOutput,
		ParseKind:      "items_trimmed",
		ParseRecovered: true,
		TrimmedItems:   3,
	}
	args := diag.logArgs()
	if got, ok := argIntValue(args, "trimmed_items"); !ok || got != 3 {
		t.Fatalf("trimmed_items=%d ok=%v, want 3 (args=%v)", got, ok, args)
	}
	if argValue(args, "parse_kind") != "items_trimmed" || argValue(args, "reason") != "output_recovered" {
		t.Fatalf("unexpected recovery enums in %v", args)
	}
	recovered := false
	for i := 0; i+1 < len(args); i += 2 {
		if args[i] == "parse_recovered" {
			if value, ok := args[i+1].(bool); ok && value {
				recovered = true
			}
		}
	}
	if !recovered {
		t.Fatalf("parse_recovered=true missing in %v", args)
	}
	for _, key := range []string{"raw_error", "error", "output_head", "prompt", "input_text", "output_text"} {
		if containsKey(args, key) {
			t.Fatalf("diagnostics must not log %q: %v", key, args)
		}
	}
	// 普通成功（无降级）不得出现截断或恢复字段，避免正常日志被污染。
	plain := (&overviewFailureDiagnostics{Stage: overviewStageRequest}).logArgs()
	if containsKey(plain, "trimmed_items") || containsKey(plain, "parse_recovered") {
		t.Fatalf("plain diagnostics must not carry recovery fields: %v", plain)
	}
}

// newItemsOverflowModelServer 模拟生产那种「把输入里每条消息都写进 items」的模型输出：
// 条目清单 15 条超过解析上限 12，但布局本身合规（单区块只引用前 8 条）。
// 这样失败的唯一原因就是 items 超限，用于验证有界截断这一条降级路径。
func newItemsOverflowModelServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body modelRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode overview model request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		var payload string
		for _, message := range body.Messages {
			if message.Role == "user" {
				payload = message.PlainText()
			}
		}
		var input overview.ModelInput
		if err := json.Unmarshal([]byte(payload), &input); err != nil {
			t.Errorf("overview model input is not structured JSON: %v", err)
			http.Error(w, "bad payload", http.StatusBadRequest)
			return
		}
		ids := make([]string, 0, len(input.Items))
		items := make([]map[string]any, 0, len(input.Items))
		for _, item := range input.Items {
			if item.Kind != "message" {
				continue
			}
			ids = append(ids, item.ItemID)
			items = append(items, map[string]any{
				"item_id":   item.ItemID,
				"title":     "合成改写标题",
				"next_step": "合成改写下一步",
			})
		}
		sectionIDs := ids
		if len(sectionIDs) > 8 {
			sectionIDs = sectionIDs[:8]
		}
		output, err := json.Marshal(map[string]any{
			"summary": "AI 概要：合成摘要",
			"items":   items,
			"sections": []any{map[string]any{
				"component": "attention_list", "emphasis": "secondary", "title": "合成区块",
				"hint": "", "item_ids": sectionIDs, "actions": []string{"open_message"},
			}},
			"routine_notes": []any{},
		})
		if err != nil {
			t.Errorf("marshal synthetic answer: %v", err)
			http.Error(w, "encode", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"index":         0,
			"message":       map[string]any{"content": string(output)},
			"finish_reason": "stop",
		}}}); err != nil {
			t.Errorf("encode model response: %v", err)
		}
	}))
}

// 端到端：合成 15 条消息候选（与生产同量级），假模型把全部候选都写进 items。
// 严格解析本会以 items_limit 整份拒绝；修复后应截到 12 条并成功落库，
// 同时留下只含枚举与规模数字的恢复日志，且 15 条程序事实一条都不少。
func TestOverviewRefreshTrimsExcessItemsAndLogsRecovery(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Overview Trim WS")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Trim Project", "")
	if err != nil {
		t.Fatal(err)
	}
	const messageCards = 15
	for i := 0; i < messageCards; i++ {
		discussion, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
		if err != nil {
			t.Fatalf("create discussion %d: %v", i, err)
		}
		insertOverviewComment(t, pool, workspace.ID, discussion.ID, human.ID, fmt.Sprintf("合成进展 %02d", i+1))
	}

	modelHTTP := newItemsOverflowModelServer(t)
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
	if snapshot.ErrorCode != "" || snapshot.FailureCount != 0 {
		t.Fatalf("trimmed recovery must not be counted as failure: %+v\nlog:\n%s", snapshot, logs.String())
	}

	// 程序事实一条都不能少：截断只影响模型改写清单，不影响页面上的真实条目。
	view := renderOverviewForTest(t, dataStore, workspace.ID, project.ID)
	if view.State != overview.StateReady || view.SummarySource != "ai" {
		t.Fatalf("expected ready AI overview, got %+v", view)
	}
	if len(view.Items) != messageCards {
		t.Fatalf("view items=%d, want %d (截断不得丢失已核实的真实条目)", len(view.Items), messageCards)
	}

	log := logs.String()
	if !strings.Contains(log, "Refresh project overview recovered incompatible output") {
		t.Fatalf("trimmed recovery must be logged:\n%s", log)
	}
	for _, want := range []string{
		"stage=parse",
		"reason=output_recovered",
		"parse_kind=items_trimmed",
		"parse_recovered=true",
		"trimmed_items=3",
		"duration_ms=",
		"input_bytes=",
		"output_bytes=",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("recovery log missing %q:\n%s", want, log)
		}
	}
	// 反向断言：合成消息正文与模型改写文案都不得进日志。
	for _, avoid := range []string{"合成进展", "等你回复：", "raw_error=", "output_head="} {
		if strings.Contains(log, avoid) {
			t.Fatalf("recovery log leaked %q:\n%s", avoid, log)
		}
	}
}
