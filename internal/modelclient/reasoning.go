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

// 档位的下发方式与「模型支持哪些档位」是两件事，必须分开判断：
// 一个服务声明了档位，并不代表它接受 CPA 那种括号后缀写法。
const (
	// ReasoningDeliveryModelSuffix 用模型名后缀下发，仅用于用户实测过的 CPA 模型。
	ReasoningDeliveryModelSuffix = "model_suffix"
	// ReasoningDeliveryChatField 用 Chat Completions 的标准 reasoning_effort 字段下发。
	ReasoningDeliveryChatField = "chat_field"
	// ReasoningDeliveryResponsesField 用 Responses 协议的 reasoning.effort 字段下发。
	ReasoningDeliveryResponsesField = "responses_field"
)

// cpaSuffixReasoningLevels 记录「路由已确认接受 CPA 括号后缀」后可用的档位。
// 它存在的唯一理由是一些 CPA 部署的 /models 只返回模型 ID、不返回档位声明。
// 键为不含后缀的模型 ID；同名的其它 OpenAI 兼容服务不会命中这里的数据，
// 因为只有路由被确认为 CPA 兼容后才会查这张表。新增条目必须来自实测或明确目录证据。
var cpaSuffixReasoningLevels = map[string][]string{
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
// 上游声明的能力元数据是唯一通用证据；受控表只在路由确认为 CPA 兼容时补位，
// 否则同名的普通 OpenAI 兼容服务会被误判成支持档位。两者都没有时返回 nil，
// 调用方应保持原有手填能力并隐藏档位控件。
func ReasoningLevels(providerDeclared []string, modelID string, cpaSuffixCompatible bool) ([]string, string) {
	if levels := NormalizeReasoningLevels(providerDeclared); len(levels) > 0 {
		return levels, ReasoningSourceProvider
	}
	if !cpaSuffixCompatible {
		return nil, ""
	}
	base := BaseModelID(modelID)
	if levels, ok := cpaSuffixReasoningLevels[strings.ToLower(base)]; ok {
		return levels, ReasoningSourceBuiltin
	}
	return nil, ""
}

// SupportsReasoningLevel 判断某个档位是否在可用档位里，用于保存前的校验，
// 避免把用户选了但并不会生效的档位静默写入配置。
func SupportsReasoningLevel(levels []string, level string) bool {
	canonical := CanonicalReasoningLevel(level)
	if canonical == "" {
		return false
	}
	for _, candidate := range levels {
		if candidate == canonical {
			return true
		}
	}
	return false
}

// SplitLegacyReasoningSuffix 识别历史配置里手写的档位后缀，例如 gpt-6.3-astra(high)。
//
// 只在括号内容本身是标准档位、且去掉后缀的模型命中 CPA 受控表时才拆分，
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
	if _, ok := cpaSuffixReasoningLevels[strings.ToLower(base)]; !ok {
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

// RouteReasoningSuffixCompatible 判断已保存的路由是否接受「模型名括号后缀」这种 CPA 写法。
//
// 只读落库字段：一是保存时确认过的后缀下发方式，二是模型名里还留着的手写后缀。
// 因为不依赖 /models 缓存，进程冷启动或目录过期都不会让这个结论时有时无。
func RouteReasoningSuffixCompatible(modelID, delivery string) bool {
	if delivery == ReasoningDeliveryModelSuffix {
		return true
	}
	_, _, legacy := SplitLegacyReasoningSuffix(modelID)
	return legacy
}

// RouteReasoningPrior 是上一次保存时落库的档位结论，用来判断这次保存能不能沿用。
type RouteReasoningPrior struct {
	// Model 是已保存的模型名，历史配置可能还带手写后缀。
	Model string
	// BaseURL 是已保存的服务地址：地址变了就说明换了服务商，旧结论不再可信。
	BaseURL string
	// Delivery 是已保存的下发方式，model_suffix 表示这条路由确认过 CPA 括号后缀。
	Delivery string
}

// SameRoute 表示这次保存仍然指向同一个服务商的同一个模型。
func (p RouteReasoningPrior) SameRoute(modelID, baseURL string) bool {
	return strings.EqualFold(BaseModelID(p.Model), BaseModelID(modelID)) &&
		strings.EqualFold(normalizeBaseURL(p.BaseURL), normalizeBaseURL(baseURL))
}

// ResolveReasoningSuffixCompatible 判断本次保存的路由是否接受 CPA 括号后缀。
//
// 同名模型、或“看起来像 OpenAI 兼容服务”都不构成证据，只有下面三种情况算：
//  1. 模型名里还留着用户手写的后缀 —— 这是实测过的写法；
//  2. 用户在设置里显式勾选或取消（explicit 非空时直接采用）；
//  3. 上一版已落库 model_suffix，且服务地址与模型都没变 —— 重新保存（含冷启动）不会丢掉已确认能力。
//
// explicit 为空表示调用方没有表态（老客户端、脚本），此时按证据推导。
func ResolveReasoningSuffixCompatible(
	rawModelID, modelID, baseURL string,
	explicit *bool,
	prior RouteReasoningPrior,
) bool {
	if explicit != nil {
		return *explicit
	}
	// 手写后缀要用收到的原始模型名判断：调用方可能已经把 gpt-6.3-astra(high) 拆成了基础名 + 档位。
	for _, candidate := range []string{strings.TrimSpace(rawModelID), strings.TrimSpace(modelID)} {
		if _, _, legacy := SplitLegacyReasoningSuffix(candidate); legacy {
			return true
		}
	}
	return prior.Delivery == ReasoningDeliveryModelSuffix && prior.SameRoute(modelID, baseURL)
}

// normalizeBaseURL 只做比较用的归一化：去掉空白与结尾斜杠，忽略大小写由调用方处理。
func normalizeBaseURL(raw string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(raw), "/"))
}

// ResolveReasoningDelivery 决定某个路由应该怎样下发档位。
//
// 这里刻意把「支持哪些档位」与「怎么把档位传下去」分开：
//   - Responses 协议有正式的 reasoning.effort 字段，按字段下发。
//   - Chat Completions 只有确认过 CPA 括号后缀的路由才用模型名后缀；
//     同名模型本身不构成证据，避免把普通服务拼成 gpt-6.3-astra(high)。
//   - 其余声明了档位的服务走标准 reasoning_effort 字段，不猜后缀。
//
// 返回空字符串表示没有可用且可信的下发方式，调用方应保持原请求不变。
func ResolveReasoningDelivery(
	transport Transport,
	cpaSuffixCompatible bool,
	providerLevels []string,
) string {
	if transport == TransportResponses {
		return ReasoningDeliveryResponsesField
	}
	if cpaSuffixCompatible {
		return ReasoningDeliveryModelSuffix
	}
	if len(NormalizeReasoningLevels(providerLevels)) > 0 {
		return ReasoningDeliveryChatField
	}
	return ""
}

// chatRequestModel 决定实际发往 Chat Completions 的模型名。
//
// delivery 由保存配置时解析并落库，这里不再回查 /models 缓存：
// 缓存过期或进程冷启动都不应该让已保存的档位被静默丢弃。
func chatRequestModel(delivery, baseModel, level string) string {
	if level == "" || delivery != ReasoningDeliveryModelSuffix {
		return baseModel
	}
	return ComposeModelWithReasoning(baseModel, level)
}

// JoinReasoningLevels 把档位列表存成逗号分隔的单个文本列。
// 数据库里没有数组列，配置读取处再用 SplitReasoningLevels 还原。
func JoinReasoningLevels(levels []string) string {
	normalized := NormalizeReasoningLevels(levels)
	if len(normalized) == 0 {
		return ""
	}
	return strings.Join(normalized, ",")
}

// SplitReasoningLevels 还原 JoinReasoningLevels 存下的档位列表；
// 传入无法识别的文本时返回 nil，调用方按“没有档位证据”处理。
func SplitReasoningLevels(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return NormalizeReasoningLevels(strings.Split(raw, ","))
}
