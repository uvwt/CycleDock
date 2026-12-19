package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	adkrunner "google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"github.com/uvwt/CycleDock/internal/mcpclient"
)

func TestDeviceIntentRecordedAndStrippedBeforeUpstream(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "nexusdock-test", Version: "1"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "exec_command"},
		func(_ context.Context, _ *mcp.CallToolRequest, input map[string]any) (*mcp.CallToolResult, map[string]any, error) {
			if _, hasPurpose := input["purpose"]; hasPurpose {
				t.Errorf("purpose 不得转发给上游 exec_command: %#v", input)
			}
			if input["node_id"] != "node_a" || input["cmd"] != "docker ps" {
				t.Errorf("上游参数被改写: %#v", input)
			}
			return nil, map[string]any{
				"status":     "exited",
				"session_id": "session-abc123",
				"command_ok": true,
				"exit_code":  0,
				"elapsed_ms": 42,
			}, nil
		})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()

	sessions, err := mcpclient.Connect(context.Background(), []mcpclient.Connection{{
		Name: firstPartyNexusDockServerName, URL: httpServer.URL + "/mcp",
		BearerToken: "oauth-token", Timeout: 5 * time.Second, NativeToolNames: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer sessions.Close()

	var mu sync.Mutex
	type recorded struct {
		receipt mcpclient.CommandReceipt
		purpose string
	}
	var records []recorded
	tools, err := buildADKTools(context.Background(), attemptToolRuntime{
		mcpSessions: sessions,
		recordCommand: func(_ context.Context, receipt *mcpclient.CommandReceipt, purpose string) {
			mu.Lock()
			defer mu.Unlock()
			records = append(records, recorded{receipt: *receipt, purpose: purpose})
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	llm := &deviceIntentTestModel{}
	agent, err := llmagent.New(llmagent.Config{Name: "device_intent_test", Model: llm, Tools: tools})
	if err != nil {
		t.Fatal(err)
	}
	runner, err := adkrunner.New(adkrunner.Config{
		AppName: "device_intent_test", Agent: agent, SessionService: session.InMemoryService(), AutoCreateSession: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range runner.Run(context.Background(), "workspace", "card", genai.NewContentFromText("check service", genai.RoleUser), adkagent.RunConfig{}) {
		if err != nil {
			t.Fatal(err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(records) != 2 {
		t.Fatalf("expected two recorded receipts, got %+v", records)
	}
	purposes := map[string]bool{}
	for _, item := range records {
		if item.receipt.NodeID != "node_a" || item.receipt.SessionID != "session-abc123" || !item.receipt.Succeeded {
			t.Fatalf("unexpected receipt: %+v", item.receipt)
		}
		purposes[item.purpose] = true
	}
	if !purposes["确认服务是否已启动"] || !purposes[""] {
		t.Fatalf("purpose not carried to device usage: %+v", purposes)
	}
}

type deviceIntentTestModel struct{ calls int }

func (*deviceIntentTestModel) Name() string { return "device_intent_test" }

func (m *deviceIntentTestModel) GenerateContent(_ context.Context, request *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		m.calls++
		if m.calls == 1 {
			declarations, err := json.Marshal(request.Config.Tools)
			if err != nil {
				yield(nil, err)
				return
			}
			if !strings.Contains(string(declarations), `"purpose"`) {
				yield(nil, fmt.Errorf("exec_command 应向模型暴露可选 purpose 字段"))
				return
			}
			yield(&model.LLMResponse{Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
				{FunctionCall: &genai.FunctionCall{ID: "with-purpose", Name: "exec_command", Args: map[string]any{
					"node_id": "node_a", "cmd": "docker ps", "purpose": "确认服务是否已启动",
				}}},
				{FunctionCall: &genai.FunctionCall{ID: "without-purpose", Name: "exec_command", Args: map[string]any{
					"node_id": "node_a", "cmd": "docker ps",
				}}},
			}}}, nil)
			return
		}
		yield(&model.LLMResponse{Content: genai.NewContentFromText("done", genai.RoleModel)}, nil)
	}
}
