package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
)

// 假模型返回一份布局字段违规的回答：stat_strip 是受控的计数条组件，不接受 body。
// 严格校验必须整份拒绝（和线上一样），并且线上日志只留安全枚举：
// parse_kind=layout_field 之外，还要把具体分支（哪一类字段）用 parse_detail 说出来，
// 同时绝不能把模型写的正文或模型给的 ID 带进日志。
func newLayoutFieldViolationModelServer(t *testing.T) *httptest.Server {
	t.Helper()
	const leakMarker = "模型正文标记-不得进日志"
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		output, err := json.Marshal(map[string]any{
			"summary":       "AI 概要：合成摘要",
			"items":         []any{},
			"routine_notes": []any{},
			"sections": []any{map[string]any{
				"component": "stat_strip", "emphasis": "primary", "title": "实时计数",
				"body": leakMarker,
			}},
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

func TestOverviewRefreshLayoutFieldRejectionLogsSafeDetail(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Overview Layout Detail WS")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Layout Detail Project", "")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		discussion, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
		if err != nil {
			t.Fatalf("create discussion %d: %v", i, err)
		}
		insertOverviewComment(t, pool, workspace.ID, discussion.ID, human.ID, "合成进展")
	}

	modelHTTP := newLayoutFieldViolationModelServer(t)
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
	if snapshot.ErrorCode != overviewErrorInvalid || snapshot.FailureCount == 0 {
		t.Fatalf("layout violation must still fail the refresh: %+v\nlog:\n%s", snapshot, logs.String())
	}

	log := logs.String()
	if !strings.Contains(log, "Refresh project overview failed") {
		t.Fatalf("layout rejection must be logged:\n%s", log)
	}
	for _, want := range []string{
		"stage=parse",
		"reason=invalid_layout",
		"parse_kind=layout_field",
		"parse_detail=unexpected_body",
		"output_bytes=",
		// 调参后的新时间口径要能在失败日志里直接核对：总预算 240s、单路由 100s。
		"route_budget_ms=100000",
		"budget_ms=240000",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("failure log missing %q:\n%s", want, log)
		}
	}
	// 反向断言：模型正文与模型给的任何内容都不得进日志。
	for _, avoid := range []string{"模型正文标记-不得进日志", "合成进展", "raw_error=", "output_head=", "模型原文"} {
		if strings.Contains(log, avoid) {
			t.Fatalf("failure log leaked %q:\n%s", avoid, log)
		}
	}
}
