package modelclient

import (
	"strings"
)

// 思考强度（reasoning effort）的跨协议适配。
//
// 背景：不同上游暴露档位的协议不同。
// - OpenAI 兼容的 Chat Completions（例如 CPA /v1/chat/completions）用模型名后缀表达档位，
//   用户实测 gpt-6.3-astra(high) 生效；请求体里没有 reasoning_effort 这类扩展字段的位置。
// - Responses 协议有正式的 reasoning.effort 字段。
// 所以档位只在请求构造处按传输协议生成一次，配置侧统一保存“基础模型 + 档位”，不保存拼接后的名字。

// canonicalReasoningLevels 是用户可见的标准档位顺序；
// 上游目录里的 ultra / persistent 属于模式而不是档位，不在其中。
var canonicalReasoningLevels = []string{"low", "medium", "high", "xhigh", "max"}

const (
	// ReasoningSourceProvider 表示档位来自上游 /models 声明的能力元数据。
	ReasoningSourceProvider = "provider"
	// ReasoningSourceBuiltin 表示档位来自 CycleDock 内置的受控兼容表。
	ReasoningSourceBuiltin = "builtin"
)

// builtinReasoningLevels 是受控兼容表：只收录已经确认过的模型，键为不含后缀的模型 ID。
// 它存在的唯一理由是一些 CPA 部署的 /models 只返回模型 ID、不返回档位声明。
// 不能把它推广成“所有 OpenAI 兼容服务都支持档位”，新增条目必须来自实测或明确目录证据。
var builtinReasoningLevels = map[string][]string{
	"gpt-6.3-astra": {"low", "medium", "high", "xhigh", "max"},
}

// CanonicalReasoningLevel 归一化单个档位字符串；无法识别时返回空字符串。
// 上游目录可能用大写或带空白的写法，这里统一成小写标准档位。
func CanonicalReasoningLevel(raw string) string {
	level := strings.ToLower(strings.TrimSpace(raw))
	for _, candidate := range canonicalReasoningLevels {
		if level == candidate {
			return candidate
		}
	}
	return ""
}

// NormalizeReasoningLevels 把上游声明的档位列表整理成标准顺序，未知项直接丢弃。
func NormalizeReasoningLevels(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	for _, item := range raw {
		if level := CanonicalReasoningLevel(item); level != "" {
			seen[level] = true
		}
	}
	if len(seen) == 0 {
		return nil
	}
	levels := make([]string, 0, len(seen))
	for _, level := range canonicalReasoningLevels {
		if seen[level] {
			levels = append(levels, level)
		}
	}
	return levels
}

// ReasoningLevels 解析某个模型可选的思考档位。
// 优先采用上游声明的能力元数据，其次回退到内置受控表；两者都没有时返回 nil，
// 调用方应保持原有手填能力并隐藏档位控件。
func ReasoningLevels(providerDeclared []string, modelID string) ([]string, string) {
	if levels := NormalizeReasoningLevels(providerDeclared); len(levels) > 0 {
		return levels, ReasoningSourceProvider
	}
	base := BaseModelID(modelID)
	if levels, ok := builtinReasoningLevels[strings.ToLower(base)]; ok {
		return levels, ReasoningSourceBuiltin
	}
	return nil, ""
}

// SupportsReasoningLevel 判断模型是否支持某个档位，用于保存前的校验，
// 避免把用户选了但并不会生效的档位静默写入配置。
func SupportsReasoningLevel(providerDeclared []string, modelID, level string) bool {
	canonical := CanonicalReasoningLevel(level)
	if canonical == "" {
		return false
	}
	levels, _ := ReasoningLevels(providerDeclared, modelID)
	for _, candidate := range levels {
		if candidate == canonical {
			return true
		}
	}
	return false
}

// SplitLegacyReasoningSuffix 识别历史配置里手写的档位后缀，例如 gpt-6.3-astra(high)。
//
// 只在括号内容本身是标准档位、且去掉后缀的模型命中受控表时才拆分，
// 避免把 gpt-5(2024-06) 这类正常含括号的自定义模型名误判成档位。
func SplitLegacyReasoningSuffix(modelID string) (string, string, bool) {
	trimmed := strings.TrimSpace(modelID)
	closing := strings.LastIndex(trimmed, ")")
	if closing != len(trimmed)-1 {
		return trimmed, "", false
	}
	opening := strings.LastIndex(trimmed[:closing], "(")
	if opening < 0 {
		return trimmed, "", false
	}
	base := strings.TrimSpace(trimmed[:opening])
	level := CanonicalReasoningLevel(trimmed[opening+1 : closing])
	if base == "" || level == "" {
		return trimmed, "", false
	}
	if _, ok := builtinReasoningLevels[strings.ToLower(base)]; !ok {
		return trimmed, "", false
	}
	return base, level, true
}

// BaseModelID 返回不含历史档位后缀的模型 ID。
func BaseModelID(modelID string) string {
	if base, _, ok := SplitLegacyReasoningSuffix(modelID); ok {
		return base
	}
	return strings.TrimSpace(modelID)
}

// ResolveRouteReasoning 统一解析路由上的模型名与思考档位：
// 显式配置的档位优先，历史手写后缀作为兼容来源；返回的基础模型名不含后缀。
func ResolveRouteReasoning(modelID, effort string) (string, string) {
	base, legacyLevel, legacyOK := SplitLegacyReasoningSuffix(modelID)
	if !legacyOK {
		base = strings.TrimSpace(modelID)
	}
	if level := CanonicalReasoningLevel(effort); level != "" {
		return base, level
	}
	return base, legacyLevel
}

// ComposeModelWithReasoning 生成实际发往 Chat Completions 的模型名。
// 档位为空时返回原模型名，保持未配置请求的原有行为；
// BaseModelID 会先剥掉历史后缀，因此这里只会生成一次后缀，不会出现 (high)(high)。
func ComposeModelWithReasoning(modelID, level string) string {
	base := BaseModelID(modelID)
	canonical := CanonicalReasoningLevel(level)
	if canonical == "" {
		return base
	}
	return base + "(" + canonical + ")"
}

// chatRequestModel 决定实际发往 Chat Completions 的模型名。
// 档位没有能力证据时保持原模型名：宁可不改写，也不要把不支持的等级静默当成已生效。
func (c *Client) chatRequestModel(baseURL, baseModel, level string) string {
	if level == "" {
		return baseModel
	}
	var declared []string
	if c != nil {
		declared, _ = c.CachedProviderReasoningLevels(baseURL, baseModel)
	}
	if !SupportsReasoningLevel(declared, baseModel, level) {
		return baseModel
	}
	return ComposeModelWithReasoning(baseModel, level)
}
