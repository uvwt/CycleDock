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

// 后台生成（概要）开启流式后：请求体必须真的带 stream=true，
// 并且增量观测要能记到块数——这是「上游在出结果之前有没有字节」的唯一证据来源。
func TestBackgroundStreamingSendsStreamRequestAndRecordsProgress(t *testing.T) {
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
		// 上游先安静一小会儿再开始出块，首块耗时才有可断言的值。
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

	var answer strings.Builder
	for response, err := range llm.GenerateContent(context.Background(), &model.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText("生成概要", genai.RoleUser)},
	}, false) {
		if err != nil {
			t.Fatalf("generate failed: %v", err)
		}
		if response != nil && response.Content != nil {
			answer.WriteString(textFromADKContent(response.Content))
		}
	}
	if !sawStream {
		t.Fatal("background streaming must send stream=true in the request body")
	}
	if got := answer.String(); got != `{"intro":"ok"}` {
		t.Fatalf("aggregated answer=%q, want the concatenated deltas", got)
	}
	progress, ok := llm.lastStreamProgress()
	if !ok {
		t.Fatal("stream progress was not recorded")
	}
	if progress.Chunks != 3 {
		t.Fatalf("stream chunks=%d, want 3", progress.Chunks)
	}
	if progress.FirstChunkLatency <= 0 {
		t.Fatalf("first chunk latency=%v, want > 0", progress.FirstChunkLatency)
	}
}

// 回复链路不能受这个开关影响：没有显式开启时，请求体必须仍然是 stream=false。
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

	for _, err := range llm.GenerateContent(context.Background(), &model.LLMRequest{
		Contents: []*genai.Content{genai.NewContentFromText("你好", genai.RoleUser)},
	}, false) {
		if err != nil {
			t.Fatalf("generate failed: %v", err)
		}
	}
	if sawStream {
		t.Fatal("the reply path must not switch to streaming without the background flag")
	}
}
