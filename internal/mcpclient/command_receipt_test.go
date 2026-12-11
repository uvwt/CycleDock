package mcpclient

import (
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCompletedCommandReceipt(t *testing.T) {
	const success = `{"structuredContent":{"session_id":"session-demo","status":"exited","exit_code":0,"command_ok":true,"elapsed_ms":2918}}`
	for _, tc := range []struct {
		name, tool, json  string
		recorded, success bool
		durationMS        int64
	}{
		{"success", "exec_command", success, true, true, 2918},
		{"fallback failure", "node_tool_call", `{"structuredContent":{"session_id":"session-demo","status":"exited","exit_code":7,"command_ok":false,"elapsed_ms":1200}}`, true, false, 1200},
		{"missing duration", "exec_command", `{"structuredContent":{"session_id":"session-demo","status":"exited","exit_code":0,"command_ok":true}}`, true, true, 0},
		{"offline", "exec_command", `{"isError":true,"structuredContent":{"error":"offline"}}`, false, false, 0},
		{"running", "exec_command", `{"structuredContent":{"session_id":"session-demo","status":"running"}}`, false, false, 0},
		{"unrelated tool", "session_observe", success, false, false, 0},
		{"text is not evidence", "exec_command", `{"content":[{"type":"text","text":"exited"}]}`, false, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var result mcp.CallToolResult
			if err := json.Unmarshal([]byte(tc.json), &result); err != nil {
				t.Fatal(err)
			}
			receipt := completedCommandReceipt(tc.tool, map[string]any{"node_id": "node_demo", "name": "exec_command"}, &result)
			if (receipt != nil) != tc.recorded || (receipt != nil && (receipt.Succeeded != tc.success || receipt.NodeID != "node_demo" || receipt.DurationMS != tc.durationMS)) {
				t.Fatalf("receipt = %+v", receipt)
			}
		})
	}
}
