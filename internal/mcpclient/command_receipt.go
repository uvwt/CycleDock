package mcpclient

import (
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const FirstPartyNexusDockServerName = "__nexusdock_first_party"

// CommandReceipt 只保留已结束命令的执行证据，不携带命令内容。
type CommandReceipt struct {
	NodeID    string
	SessionID string
	Succeeded bool
}

func completedCommandReceipt(name string, args map[string]any, result *mcp.CallToolResult) *CommandReceipt {
	if name == "node_tool_call" {
		name, _ = args["name"].(string)
	}
	if name != "exec_command" || result == nil || result.IsError {
		return nil
	}
	fields, ok := result.StructuredContent.(map[string]any)
	if !ok || fields["status"] != "exited" {
		return nil
	}
	sessionID, _ := fields["session_id"].(string)
	nodeID, _ := args["node_id"].(string)
	succeeded, hasStatus := fields["command_ok"].(bool)
	_, hasExitCode := fields["exit_code"].(float64)
	if !hasStatus || !hasExitCode || !strings.HasPrefix(sessionID, "session-") || len(sessionID) > 128 || strings.TrimSpace(nodeID) == "" || len(nodeID) > 128 {
		return nil
	}
	return &CommandReceipt{NodeID: strings.TrimSpace(nodeID), SessionID: sessionID, Succeeded: succeeded}
}
