package modelclient

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// 上游在出正文之前先连发几块思考增量：观测必须记成 stream_chunks，
// 带块数与首块耗时（从发出请求算起），并且最终正文仍是这些块的聚合结果。
func TestTransportObservationStreamChunksBeforeFinalAnswer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(10 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; i < 3; i++ {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"think-%d\"}}]}\n\n", i)
			w.(http.Flusher).Flush()
			time.Sleep(10 * time.Millisecond)
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"final\"}}]}\n\n")
		w.(http.Flusher).Flush()
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	var observed []TransportObservation
	completion, err := New().Complete(context.Background(), Config{
		BaseURL:     server.URL,
		Model:       "relay-model",
		OnTextDelta: func(string) {},
		OnTransportObserved: func(observation TransportObservation) {
			observed = append(observed, observation)
		},
	}, []Message{{Role: "user", Content: "hi"}}, nil)
	if err != nil {
		t.Fatalf("streaming call failed: %v", err)
	}
	if completion.Content != "final" {
		t.Fatalf("aggregated content=%q, want final", completion.Content)
	}
	if len(observed) != 1 {
		t.Fatalf("observations=%d, want exactly 1 per request attempt", len(observed))
	}
	got := observed[0]
	if got.Outcome != TransportStreamChunks {
		t.Fatalf("outcome=%s, want %s", got.Outcome, TransportStreamChunks)
	}
	if got.Chunks != 4 || got.Bytes <= 0 {
		t.Fatalf("chunks=%d bytes=%d, want 4 chunks with positive bytes", got.Chunks, got.Bytes)
	}
	if got.FirstChunkLatency <= 0 {
		t.Fatalf("first chunk latency=%v, want > 0", got.FirstChunkLatency)
	}
	if got.HTTPStatus != http.StatusOK {
		t.Fatalf("status=%d, want 200", got.HTTPStatus)
	}
}

// 上游只把响应头回来、之后一直静默：必须记成 stream_empty 且块数为 0，
// 与「连响应都没拿到」严格区分——这是不能启用静默超时的那种情形。
func TestTransportObservationStreamEmptyWhenUpstreamNeverSendsData(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		time.Sleep(50 * time.Millisecond)
	}))
	defer server.Close()

	var observed []TransportObservation
	_, err := New().Complete(context.Background(), Config{
		BaseURL:     server.URL,
		Model:       "relay-model",
		OnTextDelta: func(string) {},
		OnTransportObserved: func(observation TransportObservation) {
			observed = append(observed, observation)
		},
	}, []Message{{Role: "user", Content: "hi"}}, nil)
	if err == nil {
		t.Fatal("a silent upstream must not be reported as a successful completion")
	}
	if len(observed) != 1 {
		t.Fatalf("observations=%d, want exactly 1", len(observed))
	}
	if observed[0].Outcome != TransportStreamEmpty || observed[0].Chunks != 0 {
		t.Fatalf("observation=%+v, want stream_empty with 0 chunks", observed[0])
	}
	if observed[0].HTTPStatus != http.StatusOK {
		t.Fatalf("status=%d, want 200 (the response header did arrive)", observed[0].HTTPStatus)
	}
}

// 上游不支持流式直接回 JSON：必须记成 json（不是 stream_empty），
// 正文仍要能正常解析——这条降级路径不能因为观测而改变行为。
func TestTransportObservationJSONFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"model":"relay-model","choices":[{"message":{"content":"plain"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	var observed []TransportObservation
	completion, err := New().Complete(context.Background(), Config{
		BaseURL:     server.URL,
		Model:       "relay-model",
		OnTextDelta: func(string) {},
		OnTransportObserved: func(observation TransportObservation) {
			observed = append(observed, observation)
		},
	}, []Message{{Role: "user", Content: "hi"}}, nil)
	if err != nil {
		t.Fatalf("plain JSON fallback failed: %v", err)
	}
	if completion.Content != "plain" {
		t.Fatalf("content=%q, want plain", completion.Content)
	}
	if len(observed) != 1 || observed[0].Outcome != TransportJSON {
		t.Fatalf("observations=%+v, want a single json observation", observed)
	}
}

// 连不上上游：必须记成 no_response（而不是 stream_empty）。
// 「没拿到响应」与「上游回了空流」对路由是否可用的结论相反。
func TestTransportObservationNoResponseWhenConnectFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	var observed []TransportObservation
	_, err := New().Complete(context.Background(), Config{
		BaseURL:     url,
		Model:       "relay-model",
		OnTextDelta: func(string) {},
		OnTransportObserved: func(observation TransportObservation) {
			observed = append(observed, observation)
		},
	}, []Message{{Role: "user", Content: "hi"}}, nil)
	if err == nil {
		t.Fatal("a closed upstream must not be reported as success")
	}
	if len(observed) != 1 || observed[0].Outcome != TransportNoResponse {
		t.Fatalf("observations=%+v, want a single no_response observation", observed)
	}
}

// 上游拒收请求：必须记成 http_error 并带状态码，且「降级重发」本身也要各算一次尝试。
func TestTransportObservationHTTPErrorAndResendAreSeparateAttempts(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			// 第一次：明确拒绝 stream_options，触发既有的降级重发逻辑。
			http.Error(w, `{"error":{"message":"unknown field stream_options"}}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()

	var observed []TransportObservation
	completion, err := New().Complete(context.Background(), Config{
		BaseURL:     server.URL,
		Model:       "relay-model",
		OnTextDelta: func(string) {},
		OnTransportObserved: func(observation TransportObservation) {
			observed = append(observed, observation)
		},
	}, []Message{{Role: "user", Content: "hi"}}, nil)
	if err != nil {
		t.Fatalf("expected the resend to succeed: %v", err)
	}
	if completion.Content != "ok" {
		t.Fatalf("content=%q, want ok", completion.Content)
	}
	if len(observed) != 2 {
		t.Fatalf("observations=%d, want 2 (rejected attempt + resent attempt)", len(observed))
	}
	if observed[0].Outcome != TransportHTTPError || observed[0].HTTPStatus != http.StatusBadRequest {
		t.Fatalf("first observation=%+v, want http_error 400", observed[0])
	}
	if observed[1].Outcome != TransportStreamChunks {
		t.Fatalf("second observation=%+v, want stream_chunks", observed[1])
	}
}

// 没要求流式（回复链路）：观测仍然如实记为 json，不会伪装成流式零块。
func TestTransportObservationNonStreamRequestIsJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"reply"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	var observed []TransportObservation
	if _, err := New().Complete(context.Background(), Config{
		BaseURL: server.URL,
		Model:   "reply-model",
		OnTransportObserved: func(observation TransportObservation) {
			observed = append(observed, observation)
		},
	}, []Message{{Role: "user", Content: "hi"}}, nil); err != nil {
		t.Fatalf("non-stream call failed: %v", err)
	}
	if len(observed) != 1 || observed[0].Outcome != TransportJSON {
		t.Fatalf("observations=%+v, want a single json observation", observed)
	}
}
