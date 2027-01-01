package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/overview"
)

// newStreamingOverviewModelServer 起一个只走 SSE 的假上游：
//   - mode=chunks：先发 reasoning 增量（带泄漏标记），再发正文，最后 [DONE]；
//   - mode=truncated：先发两块 reasoning 增量，然后直接断连（没有 [DONE]）；
//   - mode=silent：只回响应头，一个数据块都不发就断连。
//
// 三种形态对应「有块」「有块但没算完」「完全静默」，日志必须能分开。
func newStreamingOverviewModelServer(t *testing.T, mode string) *httptest.Server {
	t.Helper()
	const reasoningLeakMarker = "思考内容不得进日志"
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

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		if mode == "silent" {
			// 只有响应头，然后断开：块数为 0。
			time.Sleep(30 * time.Millisecond)
			return
		}
		for i := 0; i < 2; i++ {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"%s-%d\"}}]}\n\n", reasoningLeakMarker, i)
			w.(http.Flusher).Flush()
		}
		if mode == "truncated" {
			// 有块但没算完：连接直接断，读流会以「没等到 [DONE]」收尾。
			return
		}
		answer := overviewStructuredAnswer(input)
		encoded, err := json.Marshal(map[string]any{"choices": []any{map[string]any{
			"delta": map[string]any{"content": answer},
		}}})
		if err != nil {
			t.Errorf("marshal synthetic stream chunk: %v", err)
			return
		}
		fmt.Fprintf(w, "data: %s\n\n", encoded)
		w.(http.Flusher).Flush()
		fmt.Fprint(w, "data: [DONE]\n\n")
		w.(http.Flusher).Flush()
	}))
}

func TestOverviewRefreshLogsTransportAttemptsOnSuccess(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Overview Transport Success WS")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Transport Success Project", "")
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

	modelHTTP := newStreamingOverviewModelServer(t, "chunks")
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
	if snapshot.ErrorCode != "" {
		t.Fatalf("streamed refresh must succeed: %+v\nlog:\n%s", snapshot, logs.String())
	}

	log := logs.String()
	// 成功路径也必须留下传输形态：否则永远查不到「这次成功是流式收到了块还是 JSON 回退」。
	if !strings.Contains(log, "Overview generation transport observed") {
		t.Fatalf("success path must record the transport shape:\n%s", log)
	}
	for _, want := range []string{
		"transport_attempts=",
		"route#0",
		"outcome=stream_chunks",
		"chunks=3",
		"first_ms=",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("success log missing %q:\n%s", want, log)
		}
	}
	// 反向断言：思考增量与正文都不得进日志。
	for _, avoid := range []string{"思考内容不得进日志", "AI 概要：", "raw_error="} {
		if strings.Contains(log, avoid) {
			t.Fatalf("success log leaked %q:\n%s", avoid, log)
		}
	}
}

func TestOverviewRefreshLogsTransportAttemptsOnSilentFailure(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Overview Transport Silent WS")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Transport Silent Project", "")
	if err != nil {
		t.Fatal(err)
	}
	discussion, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}
	insertOverviewComment(t, pool, workspace.ID, discussion.ID, human.ID, "合成进展")

	modelHTTP := newStreamingOverviewModelServer(t, "silent")
	defer modelHTTP.Close()
	if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelHTTP.URL, "deepseek-reasoner")); err != nil {
		t.Fatalf("save agent settings: %v", err)
	}

	logs := &recordingLog{}
	dispatcher := NewDispatcher(dataStore, modelclient.New(), slog.New(slog.NewTextHandler(logs, nil)), DispatcherConfig{})
	dispatcher.refreshOverviews(ctx)

	log := logs.String()
	if !strings.Contains(log, "Refresh project overview failed") {
		t.Fatalf("silent upstream must fail the refresh:\n%s", log)
	}
	// 关键区分：零块要记成 stream_empty，而不是被当成「没拿到响应」。
	for _, want := range []string{"transport_attempts=", "outcome=stream_empty"} {
		if !strings.Contains(log, want) {
			t.Fatalf("failure log missing %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "outcome=stream_chunks") {
		t.Fatalf("silent upstream must not be reported as receiving chunks:\n%s", log)
	}
}

func TestOverviewRefreshLogsTransportAttemptsWhenChunksArrivedBeforeCut(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Overview Transport Cut WS")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Transport Cut Project", "")
	if err != nil {
		t.Fatal(err)
	}
	discussion, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}
	insertOverviewComment(t, pool, workspace.ID, discussion.ID, human.ID, "合成进展")

	modelHTTP := newStreamingOverviewModelServer(t, "truncated")
	defer modelHTTP.Close()
	if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelHTTP.URL, "deepseek-reasoner")); err != nil {
		t.Fatalf("save agent settings: %v", err)
	}

	logs := &recordingLog{}
	dispatcher := NewDispatcher(dataStore, modelclient.New(), slog.New(slog.NewTextHandler(logs, nil)), DispatcherConfig{})
	dispatcher.refreshOverviews(ctx)

	log := logs.String()
	if !strings.Contains(log, "Refresh project overview failed") {
		t.Fatalf("truncated stream must fail the refresh:\n%s", log)
	}
	// 这是「能在算、只是没算完」的正样本：必须记成收到过块，并带上块数。
	for _, want := range []string{"transport_attempts=", "outcome=stream_chunks", "chunks=2"} {
		if !strings.Contains(log, want) {
			t.Fatalf("failure log missing %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "思考内容不得进日志") {
		t.Fatalf("reasoning content leaked into the log:\n%s", log)
	}
}
