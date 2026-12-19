package agent

import (
	"strings"

	"github.com/uvwt/CycleDock/internal/modelclient"
)

// 设备/命令工具的可选「目的」参数。
//
// 模型写一句「为什么在这个节点做这一步」，CycleDock 用它归并设备执行记录并在审批页展示。
// 上游 NexusDock 的工具 schema 不认这个字段，所以只在交给模型的结构上追加，
// 转发给 NexusDock MCP 与安全守卫评估前一律摘掉，上游工具合同保持原样。
const (
	toolPurposeFieldName  = "purpose"
	toolPurposeLimitRunes = 160

	toolPurposeFieldDescription = "可选。用一句中文写明为什么在这个节点做这一步（例如“确认服务是否已启动”）。" +
		"只在关键节点填写：同一目的下连续的排查步骤写同一句，换方案或转入验证时另起一句；" +
		"不填也能正常执行，记录里就只显示动作。"
)

// withToolPurposeSchema 返回追加了可选 purpose 字段的工具定义副本。
// 复制 properties 后再追加，不改动上游工具定义里的 schema（工具合同与哈希判断不受影响）。
func withToolPurposeSchema(definition modelclient.ToolDefinition) modelclient.ToolDefinition {
	schema := definition.Function.Parameters
	copied := make(map[string]any, len(schema)+1)
	for key, value := range schema {
		copied[key] = value
	}
	properties := map[string]any{}
	if existing, ok := copied["properties"].(map[string]any); ok {
		for key, value := range existing {
			properties[key] = value
		}
	}
	if _, exists := properties[toolPurposeFieldName]; exists {
		return definition
	}
	properties[toolPurposeFieldName] = map[string]any{
		"type":        "string",
		"description": toolPurposeFieldDescription,
	}
	copied["properties"] = properties
	if _, ok := copied["type"]; !ok {
		copied["type"] = "object"
	}
	definition.Function.Parameters = copied
	return definition
}

// normalizeToolPurpose 收下模型写的目的：折叠空白并按上限截断；非字符串或空白按未填写处理。
func normalizeToolPurpose(raw any) string {
	text, ok := raw.(string)
	if !ok {
		return ""
	}
	line := strings.Join(strings.Fields(text), " ")
	runes := []rune(line)
	if len(runes) > toolPurposeLimitRunes {
		line = strings.TrimSpace(string(runes[:toolPurposeLimitRunes-1])) + "…"
	}
	return line
}

// extractToolPurpose 从工具参数里取出模型写的目的。
func extractToolPurpose(args map[string]any) string {
	if args == nil {
		return ""
	}
	return normalizeToolPurpose(args[toolPurposeFieldName])
}

// stripToolPurpose 返回去掉 purpose 的参数副本；没有目的字段时原样返回，避免无谓复制。
func stripToolPurpose(args map[string]any) map[string]any {
	if args == nil {
		return nil
	}
	if _, ok := args[toolPurposeFieldName]; !ok {
		return args
	}
	clean := make(map[string]any, len(args))
	for key, value := range args {
		if key != toolPurposeFieldName {
			clean[key] = value
		}
	}
	return clean
}
