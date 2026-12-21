package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/store"
)

// collectMetadata 跑一次 GenerateContent 并返回所有响应的自定义元数据。
func collectMetadata(t *testing.T, llm *adkRouteModel, prompt string) []map[string]any {
	t.Helper()
	var metadata []map[string]any
	for response, err := range llm.GenerateContent(context.Background(), &model.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText(prompt, genai.RoleUser)},
	}, false) {
		if err != nil {
			t.Fatalf("generate failed: %v", err)
		}
		if response != nil && response.CustomMetadata != nil {
			metadata = append(metadata, response.CustomMetadata)
		}
	}
	return metadata
}

// 后台生成开启流式后：请求体必须真的带 stream=true，成功响应也要带上传输形态摘要，
// 这样「这次成功到底有没有收到数据块」才查得到。
func TestBackgroundStreamingSendsStreamRequestAndRecordsObservations(t *testing.T) {
	var sawStream bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Stream bool `json:"stream"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		sawStream = payload.Stream
		if !payload.Stream {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"content":"non-stream"},"finish_reason":"stop"}]}`)
			return
		}
		time.Sleep(5 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; i < 2; i++ {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"step-%d\"}}]}\n\n", i)
			w.(http.Flusher).Flush()
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"{\\\"intro\\\":\\\"ok\\\"}\"}}]}\n\n")
		w.(http.Flusher).Flush()
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
		{Enabled: true, ProviderBaseUrl: upstream.URL, Model: "overview-model"},
	})
	if err != nil {
		t.Fatal(err)
	}
	llm = llm.withStreamingBackground()

	metadata := collectMetadata(t, llm, "生成概要")
	if !sawStream {
		t.Fatal("background streaming must send stream=true in the request body")
	}
	if len(metadata) == 0 {
		t.Fatal("no response metadata was produced")
	}
	summary, _ := metadata[len(metadata)-1][modelTransportObservationsKey].(string)
	if !strings.Contains(summary, "outcome=stream_chunks") {
		t.Fatalf("transport summary=%q, want it to report stream_chunks", summary)
	}
	if !strings.Contains(summary, "chunks=3") {
		t.Fatalf("transport summary=%q, want chunk count 3", summary)
	}
	if !strings.Contains(summary, "first_ms=") {
		t.Fatalf("transport summary=%q, want first-chunk latency", summary)
	}
}

// 首路有块、随后切到第二路：两路的观测都必须留下，
// 只取最后一路会把「第一路其实收到过字节」这个关键事实抹掉。
func TestTransportObservationsKeepEveryRouteAttempt(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(5 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		// 先吐两块思考增量，然后中途断开：模拟「有字节但没算完就被切断」。
		for i := 0; i < 2; i++ {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"think-%d\"}}]}\n\n", i)
			w.(http.Flusher).Flush()
		}
		w.(http.Flusher).Flush()
	}))
	defer primary.Close()

	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"backup\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer backup.Close()

	llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
		{Enabled: true, ProviderBaseUrl: primary.URL, Model: "primary"},
		{Enabled: true, ProviderBaseUrl: backup.URL, Model: "backup"},
	})
	if err != nil {
		t.Fatal(err)
	}
	llm = llm.withStreamingBackground()

	collectMetadata(t, llm, "生成概要")

	observations := llm.lastTransportObservations()
	if len(observations) < 2 {
		t.Fatalf("observations=%d, want at least 2 (one per route attempt)", len(observations))
	}
	first := observations[0]
	if first.RouteIndex != 0 {
		t.Fatalf("first observation route=%d, want 0", first.RouteIndex)
	}
	if !first.Observation.Streamed() || first.Observation.Chunks != 2 {
		t.Fatalf("first observation=%+v, want stream_chunks with 2 chunks", first.Observation)
	}
	if !transportObservationStreamedAny(observations) {
		t.Fatal("flow must report that at least one attempt received chunks")
	}
	last := observations[len(observations)-1]
	if last.RouteIndex != 1 {
		t.Fatalf("last observation route=%d, want 1 (the backup route)", last.RouteIndex)
	}
	summary := transportObservationSummary(observations)
	if !strings.Contains(summary, "route#0") || !strings.Contains(summary, "route#1") {
		t.Fatalf("summary=%q, want both route attempts", summary)
	}
}

// 全程没有任何字节、最终超时：观测必须记成零块，且「最后一次尝试」与
// 「是否曾经收到过块」都明确为否——这是不能启用静默超时的那种情形。
func TestTransportObservationsReportEmptyStreamOnTimeout(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer upstream.Close()

	llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
		{Enabled: true, ProviderBaseUrl: upstream.URL, Model: "silent"},
	})
	if err != nil {
		t.Fatal(err)
	}
	llm = llm.withStreamingBackground()
	llm.requestTimeout = 50 * time.Millisecond

	var sawErr bool
	for _, err := range llm.GenerateContent(context.Background(), &model.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText("生成概要", genai.RoleUser)},
	}, false) {
		if err != nil {
			sawErr = true
		}
	}
	if !sawErr {
		t.Fatal("a silent upstream must end in an error")
	}
	observations := llm.lastTransportObservations()
	if len(observations) == 0 {
		t.Fatal("timeout path lost all transport observations")
	}
	if got := transportObservationKind(observations); got != modelclient.TransportStreamEmpty {
		t.Fatalf("final outcome=%s, want %s", got, modelclient.TransportStreamEmpty)
	}
	if transportObservationStreamedAny(observations) {
		t.Fatal("no attempt received a chunk, but the flow reports streamed")
	}
	if summary := transportObservationSummary(observations); !strings.Contains(summary, "outcome=stream_empty") {
		t.Fatalf("summary=%q, want stream_empty", summary)
	}
}

// 正常成功且一次走通：观测必须只有一次尝试并记为 stream_chunks，
// 不能因为「成功」就丢掉传输形态。
func TestTransportObservationsRecordSuccessAttempt(t *testing.T) {
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()

	llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
		{Enabled: true, ProviderBaseUrl: upstream.URL, Model: "healthy"},
	})
	if err != nil {
		t.Fatal(err)
	}
	llm = llm.withStreamingBackground()
	collectMetadata(t, llm, "生成概要")

	observations := llm.lastTransportObservations()
	if len(observations) != 1 || calls != 1 {
		t.Fatalf("observations=%d calls=%d, want a single successful attempt", len(observations), calls)
	}
	if got := transportObservationKind(observations); got != modelclient.TransportStreamChunks {
		t.Fatalf("outcome=%s, want %s", got, modelclient.TransportStreamChunks)
	}
}

// 上游不支持流式、直接回 JSON：观测必须记为 json（不是 stream_empty），
// 正文聚合照常，成功路径不受影响。
func TestTransportObservationsRecordJSONFallback(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"plain"},"finish_reason":"stop"}]}`)
	}))
	defer upstream.Close()

	llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
		{Enabled: true, ProviderBaseUrl: upstream.URL, Model: "no-stream"},
	})
	if err != nil {
		t.Fatal(err)
	}
	llm = llm.withStreamingBackground()
	collectMetadata(t, llm, "生成概要")

	observations := llm.lastTransportObservations()
	if len(observations) != 1 {
		t.Fatalf("observations=%d, want 1", len(observations))
	}
	if got := transportObservationKind(observations); got != modelclient.TransportJSON {
		t.Fatalf("outcome=%s, want %s", got, modelclient.TransportJSON)
	}
}

// 回复链路不能受这个开关影响：没有显式开启时请求体必须仍然是 stream=false，
// 也不产生任何后台观测。
func TestReplyPathKeepsNonStreamingRequest(t *testing.T) {
	var sawStream bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Stream bool `json:"stream"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		sawStream = payload.Stream
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"reply answer"},"finish_reason":"stop"}]}`)
	}))
	defer upstream.Close()

	llm, err := newADKRouteModel(modelclient.New(), nil, nil, uuid.New(), []store.ModelRoute{
		{Enabled: true, ProviderBaseUrl: upstream.URL, Model: "reply-model"},
	})
	if err != nil {
		t.Fatal(err)
	}
	collectMetadata(t, llm, "你好")
	if sawStream {
		t.Fatal("the reply path must not switch to streaming without the background flag")
	}
	if observations := llm.lastTransportObservations(); len(observations) != 0 {
		t.Fatalf("observations=%d, want none for the reply path", len(observations))
	}
}
