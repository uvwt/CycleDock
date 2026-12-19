package store

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/uvwt/CycleDock/internal/domain"
)

func TestToolApprovalStoresPurposeSeparatelyFromArguments(t *testing.T) {
	s := requireIntegration(t)
	ctx := context.Background()
	f := newFixture(t, s, domain.CardKindTodo)

	approval, err := s.CreateToolApproval(ctx, CreateToolApprovalParams{
		WorkspaceID: f.WorkspaceID,
		CardID:      f.CardID,
		ToolCallID:  "call-purpose",
		ToolName:    "exec_command",
		Arguments:   map[string]any{"node_id": "node_a", "cmd": "systemctl restart nginx"},
		RiskLevel:   "high",
		Reversible:  false,
		Reason:      "重启线上服务需要确认",
		Purpose:     "  重启网关以应用新配置\n并确认端口监听 ",
	})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := s.GetToolApproval(ctx, f.WorkspaceID, f.CardID, approval.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Purpose != "重启网关以应用新配置 并确认端口监听" {
		t.Fatalf("purpose not normalized: %q", stored.Purpose)
	}
	var args map[string]any
	if err := json.Unmarshal(stored.Arguments, &args); err != nil {
		t.Fatal(err)
	}
	if _, ok := args["purpose"]; ok {
		t.Fatalf("approval arguments must stay upstream-clean: %s", stored.Arguments)
	}

	legacy, err := s.CreateToolApproval(ctx, CreateToolApprovalParams{
		WorkspaceID: f.WorkspaceID,
		CardID:      f.CardID,
		ToolCallID:  "call-legacy",
		ToolName:    "exec_command",
		Arguments:   map[string]any{"cmd": "echo hi"},
		RiskLevel:   "high",
		Reason:      "需确认",
		Purpose:     strings.Repeat("目", deviceUsagePurposeLimit+5),
	})
	if err != nil {
		t.Fatal(err)
	}
	if runes := []rune(legacy.Purpose); len(runes) > deviceUsagePurposeLimit || !strings.HasSuffix(legacy.Purpose, "…") {
		t.Fatalf("purpose not truncated: %d runes %q", len(runes), legacy.Purpose)
	}
}
