package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/uvwt/CycleDock/internal/agentsession"
)

func TestFormatFullSessionRoundsTruncationAndSanitization(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	t.Run("small rounds remain untruncated with sequence and image placeholder preserved", func(t *testing.T) {
		rounds := []agentsession.SessionRound{
			{
				Sequence:     42,
				EventID:      "evt-1",
				InvocationID: "inv-1",
				OccurredAt:   now,
				Author:       "cycle_agent",
				Role:         "model",
				Text:         "检查完成",
				ToolCalls: []map[string]any{
					{"id": "call-1", "name": "view_image", "args": map[string]any{"path": "shot.png"}},
				},
				ToolResults: []map[string]any{
					{
						"id":   "call-1",
						"name": "view_image",
						"response": map[string]any{
							"ok":            true,
							"inline_images": []any{map[string]any{"data": "RAW_BASE64_SHOULD_NOT_LEAK"}},
						},
					},
				},
			},
		}

		views, fieldTruncated, budgetDropped := formatFullSessionRounds(rounds, defaultFullSessionLimits)
		if fieldTruncated || budgetDropped {
			t.Fatalf("expected untruncated, got fieldTruncated=%v budgetDropped=%v", fieldTruncated, budgetDropped)
		}
		if len(views) != 1 || views[0].Sequence != 42 {
			t.Fatalf("expected 1 round with sequence=42, got %+v", views)
		}
		respMap, ok := views[0].ToolResults[0]["response"].(map[string]any)
		if !ok {
			t.Fatalf("unexpected tool result response: %#v", views[0].ToolResults[0]["response"])
		}
		if respMap["inline_images"] != imagePayloadOmittedPlaceholder {
			t.Fatalf("inline_images=%v, want %q", respMap["inline_images"], imagePayloadOmittedPlaceholder)
		}
	})

	t.Run("oversized fields trigger per-field truncation without dropping rounds", func(t *testing.T) {
		longCN := strings.Repeat("中文日志片段", 200)
		rounds := []agentsession.SessionRound{
			{
				Sequence:     43,
				EventID:      "evt-2",
				InvocationID: "inv-2",
				OccurredAt:   now,
				Author:       "cycle_agent",
				Role:         "model",
				Text:         longCN,
				ToolCalls: []map[string]any{
					{"id": "call-2", "name": "exec_command", "args": map[string]any{"cmd": longCN}},
				},
				ToolResults: []map[string]any{
					{
						"id":   "call-2",
						"name": "exec_command",
						"response": map[string]any{
							"stdout":        longCN,
							"exit_code":     0,
							"inline_images": imagePayloadOmittedPlaceholder,
						},
					},
				},
			},
		}

		limits := fullSessionLimits{
			maxTextRunes:       120,
			maxToolCallRunes:   200,
			maxToolResultRunes: 260,
			maxTotalRunes:      4000,
		}
		views, fieldTruncated, budgetDropped := formatFullSessionRounds(rounds, limits)
		if !fieldTruncated || budgetDropped {
			t.Fatalf("expected fieldTruncated=true budgetDropped=false, got %v/%v", fieldTruncated, budgetDropped)
		}
		if len(views) != 1 {
			t.Fatalf("expected 1 round, got %d", len(views))
		}
		if !utf8.ValidString(views[0].Text) || !strings.HasSuffix(views[0].Text, truncatedSuffix) {
			t.Fatalf("text not properly truncated: %q", views[0].Text)
		}
		respJSON, err := json.Marshal(views[0].ToolResults[0]["response"])
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(respJSON), imagePayloadOmittedPlaceholder) {
			t.Fatalf("truncated tool_results lost inline_images placeholder: %s", respJSON)
		}
		if !strings.Contains(string(respJSON), truncatedSuffix) {
			t.Fatalf("truncated tool_results missing truncation suffix: %s", respJSON)
		}
	})

	t.Run("total response budget keeps newest rounds and flags budgetDropped for paging", func(t *testing.T) {
		rounds := make([]agentsession.SessionRound, 0, 5)
		for i := 1; i <= 5; i++ {
			rounds = append(rounds, agentsession.SessionRound{
				Sequence:   int64(100 + i),
				EventID:    "evt-" + string(rune('0'+i)),
				OccurredAt: now.Add(time.Duration(i) * time.Second),
				Author:     "cycle_agent",
				Role:       "model",
				Text:       strings.Repeat("x", 180),
			})
		}

		limits := fullSessionLimits{
			maxTextRunes:       300,
			maxToolCallRunes:   300,
			maxToolResultRunes: 300,
			maxTotalRunes:      650,
		}
		views, _, budgetDropped := formatFullSessionRounds(rounds, limits)
		if !budgetDropped {
			t.Fatal("expected budgetDropped=true when exceeding total budget")
		}
		if len(views) < 1 || len(views) >= len(rounds) {
			t.Fatalf("expected partial tail rounds, got %d of %d", len(views), len(rounds))
		}
		if views[len(views)-1].EventID != "evt-5" {
			t.Fatalf("expected newest round evt-5 to be preserved, got %s", views[len(views)-1].EventID)
		}
		if len(views) > 1 && views[0].Sequence >= views[len(views)-1].Sequence {
			t.Fatalf("rounds should remain in chronological sequence order: %+v", views)
		}
	})
}

func TestSessionToolsDiscoveredAndInstructionsDocumentGuidance(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "cycledock", Version: "test"}, &mcp.ServerOptions{
		Instructions: serverInstructions,
	})
	registerTools(server, nil, nil)
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ctx := context.Background()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer serverSession.Close()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "test"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	initResult := session.InitializeResult()
	if initResult == nil {
		t.Fatal("missing InitializeResult")
	}
	for _, want := range []string{"get_card", "get_card_session(mode=simple)", "mode=full", "before_sequence", "attempt_id", "search_card_session"} {
		if !strings.Contains(initResult.Instructions, want) {
			t.Fatalf("server Instructions missing %q: %s", want, initResult.Instructions)
		}
	}

	discovered, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	required := map[string]bool{
		"get_card_session":    false,
		"search_card_session": false,
	}
	for _, tool := range discovered.Tools {
		if _, ok := required[tool.Name]; ok {
			required[tool.Name] = true
			if tool.InputSchema == nil {
				t.Fatalf("tool %s missing InputSchema", tool.Name)
			}
			if tool.Name == "get_card_session" {
				if strings.Contains(strings.ToLower(tool.Description), "with thinking") {
					t.Fatalf("get_card_session description still claims thinking is returned: %q", tool.Description)
				}
				schemaRaw, err := json.Marshal(tool.InputSchema)
				if err != nil {
					t.Fatal(err)
				}
				for _, field := range []string{"before_sequence", "attempt_id", "invocation_id"} {
					if !strings.Contains(string(schemaRaw), `"`+field+`"`) {
						t.Fatalf("get_card_session InputSchema missing %q: %s", field, string(schemaRaw))
					}
				}
			}
		}
	}
	for name, found := range required {
		if !found {
			t.Fatalf("missing tool %s in MCP ListTools", name)
		}
	}
}
