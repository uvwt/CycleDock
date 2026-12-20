package modelclient

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// 上游在出正文之前先连发几块思考增量：观测必须如实记下块数与首块耗时，
// 并且最终正文仍是这些块的聚合结果。这正是「静默超时能不能用」的前提事实。
func TestStreamProgressReportsChunksBeforeFinalAnswer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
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

	var observed []StreamProgress
	completion, err := New().Complete(context.Background(), Config{
		BaseURL:     server.URL,
		Model:       "relay-model",
		OnTextDelta: func(string) {},
		OnStreamProgress: func(progress StreamProgress) {
			observed = append(observed, progress)
		},
	}, []Message{{Role: "user", Content: "hi"}}, nil)
	if err != nil {
		t.Fatalf("streaming call failed: %v", err)
	}
	if completion.Content != "final" {
		t.Fatalf("aggregated content=%q, want final", completion.Content)
	}
	if len(observed) != 4 {
		t.Fatalf("progress callbacks=%d, want 4 (3 thinking chunks + 1 final chunk)", len(observed))
	}
	first := observed[0]
	if first.Chunks != 1 || first.Bytes <= 0 {
		t.Fatalf("first progress=%+v, want chunk 1 with positive bytes", first)
	}
	if first.FirstChunkLatency <= 0 {
		t.Fatalf("first chunk latency=%v, want > 0", first.FirstChunkLatency)
	}
	last := observed[len(observed)-1]
	if last.Chunks != 4 {
		t.Fatalf("last progress chunks=%d, want 4", last.Chunks)
	}
	if last.Bytes <= first.Bytes {
		t.Fatalf("byte count did not grow: first=%d last=%d", first.Bytes, last.Bytes)
	}
	if last.FirstChunkLatency != 0 {
		t.Fatalf("first-chunk latency leaked into later callbacks: %v", last.FirstChunkLatency)
	}
}

// 上游只把响应头回来、之后一直静默：观测必须明确记成「零块」。
// 这是与上一种情况相反的结论，也是不能用静默超时的那种情形。
func TestStreamProgressReportsZeroChunksWhenUpstreamNeverSendsData(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		time.Sleep(50 * time.Millisecond)
	}))
	defer server.Close()

	progressCalls := 0
	_, err := New().Complete(context.Background(), Config{
		BaseURL:     server.URL,
		Model:       "relay-model",
		OnTextDelta: func(string) {},
		OnStreamProgress: func(StreamProgress) {
			progressCalls++
		},
	}, []Message{{Role: "user", Content: "hi"}}, nil)
	if err == nil {
		t.Fatal("silent upstream must not be reported as a successful completion")
	}
	if progressCalls != 0 {
		t.Fatalf("progress callbacks=%d, want 0 when the upstream never sends a data chunk", progressCalls)
	}
}

// 上游不支持流式（直接回 JSON）：这是必须保留的降级路径。
// 观测不该被触发，正文仍要能正常解析。
func TestStreamProgressStaysQuietWhenUpstreamReturnsPlainJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"model":"relay-model","choices":[{"message":{"content":"plain"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	progressCalls := 0
	completion, err := New().Complete(context.Background(), Config{
		BaseURL:     server.URL,
		Model:       "relay-model",
		OnTextDelta: func(string) {},
		OnStreamProgress: func(StreamProgress) {
			progressCalls++
		},
	}, []Message{{Role: "user", Content: "hi"}}, nil)
	if err != nil {
		t.Fatalf("plain JSON fallback failed: %v", err)
	}
	if completion.Content != "plain" {
		t.Fatalf("content=%q, want plain", completion.Content)
	}
	if progressCalls != 0 {
		t.Fatalf("progress callbacks=%d, want 0 for a non-streaming upstream", progressCalls)
	}
}
