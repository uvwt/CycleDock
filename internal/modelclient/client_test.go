package modelclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCompleteSendsBearerAndDecodesToolCall(t *testing.T) {
	var authorization string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"","tool_calls":[{"id":"call-1","type":"function","function":{"name":"echo","arguments":"{\"value\":\"ok\"}"}}]}}]}`))
	}))
	defer server.Close()

	result, err := New().Complete(context.Background(), Config{
		BaseURL: server.URL, Model: "test-model", APIKey: "test-secret",
	}, []Message{{Role: "user", Content: "test"}}, []ToolDefinition{{
		Type: "function",
		Function: ToolDefinitionFunc{
			Name: "echo", Parameters: map[string]any{"type": "object"},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if authorization != "Bearer test-secret" {
		t.Fatalf("authorization=%q", authorization)
	}
	if len(result.ToolCalls) != 1 || result.ToolCalls[0].Function.Name != "echo" {
		t.Fatalf("tool calls=%+v", result.ToolCalls)
	}
}

func TestCompleteHonorsContextTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"late"}}]}`))
	}))
	defer server.Close()

	started := time.Now()
	_, err := New().Complete(context.Background(), Config{
		BaseURL: server.URL, Model: "test", Timeout: 40 * time.Millisecond,
	}, []Message{{Role: "user", Content: "wait"}}, nil)
	if err == nil {
		t.Fatal("expected timeout")
	}
	if time.Since(started) > time.Second {
		t.Fatalf("timeout was not bounded: %v", time.Since(started))
	}
}

func TestCompleteRejectsOversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", "5000000")
		_, _ = w.Write([]byte("{}"))
	}))
	defer server.Close()

	_, err := New().Complete(context.Background(), Config{
		BaseURL: server.URL, Model: "test",
	}, []Message{{Role: "user", Content: "test"}}, nil)
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("error=%v", err)
	}
}

func TestCompleteBoundsProviderErrorBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, strings.Repeat("provider detail ", 100), http.StatusBadGateway)
	}))
	defer server.Close()

	_, err := New().Complete(context.Background(), Config{
		BaseURL: server.URL, Model: "test",
	}, []Message{{Role: "user", Content: "test"}}, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("error=%v", err)
	}
	if len([]rune(apiErr.Body)) > 503 {
		t.Fatalf("provider error body was not bounded: %d", len([]rune(apiErr.Body)))
	}
}

func TestCompleteDecodesChatCompletionsUsage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"choices":[{"message":{"content":"done"}}],
			"usage":{
				"prompt_tokens":1280,
				"completion_tokens":340,
				"prompt_tokens_details":{"cached_tokens":512},
				"completion_tokens_details":{"reasoning_tokens":96}
			}
		}`))
	}))
	defer server.Close()

	result, err := New().Complete(context.Background(), Config{
		BaseURL: server.URL, Model: "test-model",
	}, []Message{{Role: "user", Content: "check usage"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Usage == nil {
		t.Fatal("expected non-nil Usage")
	}
	want := TokenUsage{
		InputTokens:           1280,
		OutputTokens:          340,
		CachedInputTokens:     512,
		ReasoningOutputTokens: 96,
	}
	if *result.Usage != want {
		t.Fatalf("usage=%+v, want %+v", *result.Usage, want)
	}
}

func TestCompleteStreamingFallsBackWhenStreamOptionsUnsupported(t *testing.T) {
	calls := 0
	var sawStreamOptions []bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		raw, _ := readBounded(r.Body, r.ContentLength, maxResponseBytes)
		hasStreamOptions := strings.Contains(string(raw), `"stream_options"`)
		sawStreamOptions = append(sawStreamOptions, hasStreamOptions)
		if hasStreamOptions {
			http.Error(w, `{"error":{"message":"unknown field stream_options"}}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	defer server.Close()

	client := New()
	first, err := client.Complete(context.Background(), Config{
		BaseURL:     server.URL,
		Model:       "relay-model",
		OnTextDelta: func(string) {},
	}, []Message{{Role: "user", Content: "first"}}, nil)
	if err != nil {
		t.Fatalf("first streaming call failed: %v", err)
	}
	if first.Content != "ok" || first.Usage != nil {
		t.Fatalf("first completion=%+v", first)
	}

	second, err := client.Complete(context.Background(), Config{
		BaseURL:     server.URL,
		Model:       "relay-model",
		OnTextDelta: func(string) {},
	}, []Message{{Role: "user", Content: "second"}}, nil)
	if err != nil {
		t.Fatalf("second streaming call failed: %v", err)
	}
	if second.Content != "ok" {
		t.Fatalf("second completion=%+v", second)
	}
	if calls != 3 {
		t.Fatalf("server calls=%d, want 3 (1 rejected with stream_options + 1 retry + 1 cached no-stream_options)", calls)
	}
	if len(sawStreamOptions) != 3 || !sawStreamOptions[0] || sawStreamOptions[1] || sawStreamOptions[2] {
		t.Fatalf("sawStreamOptions=%v, want [true false false]", sawStreamOptions)
	}
}

func TestChatCompletionsSerializesMultimodalAndPreservesStringContentWhenTextOnly(t *testing.T) {
	var capturedRaw []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedRaw, _ = readBounded(r.Body, r.ContentLength, maxResponseBytes)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"saw screenshot"}}]}`))
	}))
	defer server.Close()

	messages := []Message{
		{
			Role: "user",
			Parts: []ContentPart{
				NewTextPart("plain text via parts"),
			},
		},
		{
			Role: "user",
			Parts: []ContentPart{
				NewTextPart("inspect this tool image:"),
				NewImagePartFromBytes("image/png", []byte{0x89, 0x50, 0x4e, 0x47}),
			},
		},
	}

	result, err := New().Complete(context.Background(), Config{
		BaseURL: server.URL,
		Model:   "vision-model",
	}, messages, nil)
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if result.Content != "saw screenshot" {
		t.Fatalf("result.Content=%q, want saw screenshot", result.Content)
	}

	var wireReq struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(capturedRaw, &wireReq); err != nil {
		t.Fatalf("decode wire request: %v", err)
	}
	if len(wireReq.Messages) != 2 {
		t.Fatalf("wire message count=%d, want 2", len(wireReq.Messages))
	}
	// 无图像时必须保持纯字符串序列化以完全向后兼容。
	if string(wireReq.Messages[0].Content) != `"plain text via parts"` {
		t.Fatalf("text-only message content=%s, want string literal", string(wireReq.Messages[0].Content))
	}

	var multimodalParts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(wireReq.Messages[1].Content, &multimodalParts); err != nil {
		t.Fatalf("decode multimodal content array: %v (raw=%s)", err, string(wireReq.Messages[1].Content))
	}
	if len(multimodalParts) != 2 {
		t.Fatalf("multimodalParts len=%d, want 2", len(multimodalParts))
	}
	if multimodalParts[0].Type != "text" || multimodalParts[0].Text != "inspect this tool image:" {
		t.Fatalf("part[0]=%+v", multimodalParts[0])
	}
	if multimodalParts[1].Type != "image_url" || multimodalParts[1].ImageURL.URL != "data:image/png;base64,iVBORw==" {
		t.Fatalf("part[1]=%+v", multimodalParts[1])
	}

	var roundTrip struct {
		Messages []Message `json:"messages"`
	}
	if err := json.Unmarshal(capturedRaw, &roundTrip); err != nil {
		t.Fatalf("unmarshal into []Message failed: %v", err)
	}
	if !roundTrip.Messages[1].HasImageParts() || roundTrip.Messages[1].PlainText() != "inspect this tool image:" {
		t.Fatalf("roundTrip message[1]=%+v", roundTrip.Messages[1])
	}
}

func TestCompleteParsesResponseModel(t *testing.T) {
	t.Run("captures trimmed response model", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"model":" gpt-5-2026-01-15 ","choices":[{"message":{"content":"ok"}}]}`))
		}))
		defer server.Close()

		got, err := New().Complete(context.Background(), Config{
			BaseURL: server.URL,
			Model:   "gpt-5",
		}, []Message{{Role: "user", Content: "hi"}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got.ResponseModel != "gpt-5-2026-01-15" {
			t.Fatalf("ResponseModel=%q, want gpt-5-2026-01-15", got.ResponseModel)
		}
	})

	t.Run("empty when upstream omits model", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
		}))
		defer server.Close()

		got, err := New().Complete(context.Background(), Config{
			BaseURL: server.URL,
			Model:   "gpt-5",
		}, []Message{{Role: "user", Content: "hi"}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got.ResponseModel != "" {
			t.Fatalf("ResponseModel=%q, want empty string", got.ResponseModel)
		}
	})
}

func TestChatCompletionsReasoningPassthroughAndUnsupportedFallback(t *testing.T) {
	t.Run("parses and echoes reasoning_content and tool thought_signature", func(t *testing.T) {
		var capturedReq []byte
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			capturedReq, _ = readBounded(r.Body, r.ContentLength, maxResponseBytes)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"choices":[{
					"message":{
						"role":"assistant",
						"reasoning":"next step reasoning",
						"content":"",
						"tool_calls":[{
							"id":"call_2",
							"type":"function",
							"function":{"name":"verify","arguments":"{}"},
							"extra_content":{"google":{"thought_signature":"sig-2"}}
						}]
					}
				}]
			}`))
		}))
		defer server.Close()

		got, err := New().Complete(context.Background(), Config{
			BaseURL: server.URL,
			Model:   "reasoning-model",
		}, []Message{
			{Role: "user", Content: "check"},
			{
				Role:      "assistant",
				Reasoning: &MessageReasoning{Text: "first step thought", Field: ReasoningFieldContent},
				ToolCalls: []ToolCall{{
					ID:               "call_1",
					Type:             "function",
					Function:         ToolFunction{Name: "inspect", Arguments: `{}`},
					ThoughtSignature: "sig-1",
				}},
			},
			{Role: "tool", ToolCallID: "call_1", Content: `{"ok":true}`},
		}, nil)
		if err != nil {
			t.Fatalf("Complete failed: %v", err)
		}
		if got.Reasoning == nil || got.Reasoning.Field != ReasoningFieldText || got.Reasoning.Text != "next step reasoning" {
			t.Fatalf("unexpected parsed reasoning: %+v", got.Reasoning)
		}
		if len(got.ToolCalls) != 1 || got.ToolCalls[0].ThoughtSignature != "sig-2" {
			t.Fatalf("unexpected parsed tool calls: %+v", got.ToolCalls)
		}

		var wire struct {
			Messages []map[string]any `json:"messages"`
		}
		if err := json.Unmarshal(capturedReq, &wire); err != nil {
			t.Fatalf("decode captured request: %v", err)
		}
		if wire.Messages[1]["reasoning_content"] != "first step thought" {
			t.Fatalf("expected reasoning_content on assistant message, got %+v", wire.Messages[1])
		}
		if _, hasAlt := wire.Messages[1]["reasoning"]; hasAlt {
			t.Fatalf("unexpected duplicate reasoning field: %+v", wire.Messages[1])
		}
		if !strings.Contains(string(capturedReq), `"thought_signature":"sig-1"`) {
			t.Fatalf("expected extra_content.google.thought_signature in wire request: %s", string(capturedReq))
		}
	})

	t.Run("strips reasoning input on 400 rejection and caches unsupported model", func(t *testing.T) {
		var sawReasoning []bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := readBounded(r.Body, r.ContentLength, maxResponseBytes)
			hasReasoning := strings.Contains(string(raw), `"reasoning_content"`) || strings.Contains(string(raw), `"thought_signature"`)
			sawReasoning = append(sawReasoning, hasReasoning)
			if hasReasoning {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"Unsupported field: reasoning_content is not accepted"}}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"recovered"}}]}`))
		}))
		defer server.Close()

		client := NewWithHTTPClient(server.Client())
		msgs := []Message{
			{Role: "user", Content: "hi"},
			{
				Role:      "assistant",
				Reasoning: &MessageReasoning{Text: "internal step", Field: ReasoningFieldContent},
				ToolCalls: []ToolCall{{
					ID: "call_1", Type: "function",
					Function:         ToolFunction{Name: "inspect", Arguments: `{}`},
					ThoughtSignature: "sig-1",
				}},
			},
			{Role: "tool", ToolCallID: "call_1", Content: `{"ok":true}`},
		}
		cfg := Config{BaseURL: server.URL, Model: "strict-model"}
		if _, err := client.Complete(context.Background(), cfg, msgs, nil); err != nil {
			t.Fatalf("first call failed: %v", err)
		}
		if _, err := client.Complete(context.Background(), cfg, msgs, nil); err != nil {
			t.Fatalf("second call failed: %v", err)
		}
		if len(sawReasoning) != 3 || !sawReasoning[0] || sawReasoning[1] || sawReasoning[2] {
			t.Fatalf("sawReasoning=%v, want [true false false]", sawReasoning)
		}
	})
}
