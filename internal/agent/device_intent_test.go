package agent

import (
	"strings"
	"testing"

	"github.com/uvwt/CycleDock/internal/modelclient"
)

func TestWithToolPurposeSchemaAddsOptionalFieldWithoutTouchingUpstream(t *testing.T) {
	upstreamProperties := map[string]any{
		"cmd":     map[string]any{"type": "string"},
		"node_id": map[string]any{"type": "string"},
	}
	definition := modelclient.ToolDefinition{
		Type: "function",
		Function: modelclient.ToolDefinitionFunc{
			Name:        "exec_command",
			Description: "Run command",
			Parameters: map[string]any{
				"type":       "object",
				"properties": upstreamProperties,
				"required":   []any{"cmd", "node_id"},
			},
		},
	}

	got := withToolPurposeSchema(definition)

	properties, ok := got.Function.Parameters["properties"].(map[string]any)
	if !ok {
		t.Fatalf("purpose schema missing properties: %#v", got.Function.Parameters)
	}
	purpose, ok := properties[toolPurposeFieldName].(map[string]any)
	if !ok {
		t.Fatalf("purpose field not injected: %#v", properties)
	}
	if purpose["type"] != "string" || !strings.Contains(purpose["description"].(string), "关键节点") {
		t.Fatalf("unexpected purpose field: %#v", purpose)
	}
	required, _ := got.Function.Parameters["required"].([]any)
	for _, item := range required {
		if item == toolPurposeFieldName {
			t.Fatalf("purpose must stay optional: %#v", required)
		}
	}
	// 原 schema 与上游工具定义保持不变，转发给上游时不会带出这个字段。
	if _, mutated := upstreamProperties[toolPurposeFieldName]; mutated {
		t.Fatalf("upstream properties mutated: %#v", upstreamProperties)
	}
	if _, mutated := definition.Function.Parameters["properties"].(map[string]any)[toolPurposeFieldName]; mutated {
		t.Fatalf("definition reused in place: %#v", definition.Function.Parameters)
	}
}

func TestWithToolPurposeSchemaHandlesEmptySchemaAndExistingField(t *testing.T) {
	empty := modelclient.ToolDefinition{Function: modelclient.ToolDefinitionFunc{Name: "node_tool_call"}}
	got := withToolPurposeSchema(empty)
	properties, ok := got.Function.Parameters["properties"].(map[string]any)
	if !ok || got.Function.Parameters["type"] != "object" {
		t.Fatalf("empty schema not initialized: %#v", got.Function.Parameters)
	}
	if _, ok := properties[toolPurposeFieldName]; !ok {
		t.Fatalf("purpose not injected into empty schema: %#v", properties)
	}

	existing := modelclient.ToolDefinition{Function: modelclient.ToolDefinitionFunc{
		Name: "custom",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{
			toolPurposeFieldName: map[string]any{"type": "string", "description": "keep me"},
		}},
	}}
	kept := withToolPurposeSchema(existing)
	keptProperty := kept.Function.Parameters["properties"].(map[string]any)[toolPurposeFieldName].(map[string]any)
	if keptProperty["description"] != "keep me" {
		t.Fatalf("existing purpose field overwritten: %#v", keptProperty)
	}
}

func TestExtractToolPurposeNormalizesAndTruncates(t *testing.T) {
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"missing", map[string]any{"cmd": "ls"}, ""},
		{"nil args", nil, ""},
		{"non string", map[string]any{toolPurposeFieldName: 42}, ""},
		{"blank", map[string]any{toolPurposeFieldName: "  \n\t "}, ""},
		{"collapsed", map[string]any{toolPurposeFieldName: "  确认\n服务\t是否已启动 "}, "确认 服务 是否已启动"},
		{"truncated", map[string]any{toolPurposeFieldName: strings.Repeat("字", toolPurposeLimitRunes+10)},
			strings.Repeat("字", toolPurposeLimitRunes-1) + "…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := extractToolPurpose(tc.args)
			if got != tc.want {
				t.Fatalf("extractToolPurpose(%#v) = %q, want %q", tc.args, got, tc.want)
			}
			if runes := []rune(got); len(runes) > toolPurposeLimitRunes {
				t.Fatalf("purpose exceeds limit: %d runes", len(runes))
			}
		})
	}
}

func TestStripToolPurposeReturnsCleanCopy(t *testing.T) {
	args := map[string]any{
		"node_id":               "node_a",
		"cmd":                   "docker ps",
		toolPurposeFieldName:    "查看服务是否已启动",
		"background_under_test": "keep",
	}
	clean := stripToolPurpose(args)
	if _, ok := clean[toolPurposeFieldName]; ok {
		t.Fatalf("purpose still present: %#v", clean)
	}
	if clean["node_id"] != "node_a" || clean["cmd"] != "docker ps" || clean["background_under_test"] != "keep" {
		t.Fatalf("forwarded args lost parameters: %#v", clean)
	}
	if args[toolPurposeFieldName] != "查看服务是否已启动" {
		t.Fatalf("original args mutated: %#v", args)
	}

	withoutPurpose := map[string]any{"node_id": "node_a", "cmd": "docker ps"}
	if same := stripToolPurpose(withoutPurpose); len(same) != len(withoutPurpose) {
		t.Fatalf("unexpected args: %#v", same)
	}
	if stripToolPurpose(nil) != nil {
		t.Fatalf("nil args should stay nil")
	}
}
