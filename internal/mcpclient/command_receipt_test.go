package mcpclient

import (
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCompletedCommandReceipt(t *testing.T) {
	const success = `{"structuredContent":{"session_id":"session-demo","status":"exited","exit_code":0,"command_ok":true}}`
	for _, tc := range []struct {
		name, tool, json  string
		recorded, success bool
	}{
		{"success", "exec_command", success, true, true},
		{"fallback failure", "node_tool_call", `{"structuredContent":{"session_id":"session-demo","status":"exited","exit_code":7,"command_ok":false}}`, true, false},
		{"offline", "exec_command", `{"isError":true,"structuredContent":{"error":"offline"}}`, false, false},
		{"running", "exec_command", `{"structuredContent":{"session_id":"session-demo","status":"running"}}`, false, false},
		{"unrelated tool", "session_observe", success, false, false},
		{"text is not evidence", "exec_command", `{"content":[{"type":"text","text":"exited"}]}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var result mcp.CallToolResult
			if err := json.Unmarshal([]byte(tc.json), &result); err != nil {
				t.Fatal(err)
			}
			receipt := completedCommandReceipt(tc.tool, map[string]any{"node_id": "node_demo", "name": "exec_command"}, &result)
			if (receipt != nil) != tc.recorded || (receipt != nil && (receipt.Succeeded != tc.success || receipt.NodeID != "node_demo")) {
				t.Fatalf("receipt = %+v", receipt)
			}
		})
	}
}
