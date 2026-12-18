package modelclient

import (
	"fmt"
	"strings"
)

// 思考强度（reasoning effort）的跨协议适配。
//
// 背景：不同上游暴露档位的协议不同。
// - OpenAI 兼容的 Chat Completions 用标准 reasoning_effort 字段；部分 CPA 中转站只接受模型名后缀，
//   例如把 deepseek-v4.1-flash 写成 deepseek-v4.1-flash(high)。
// - Responses 协议有正式的 reasoning.effort 字段。
// 所以档位只在请求构造处按传输协议生成一次，配置侧统一保存“基础模型 + 档位”，不保存拼接后的名字。
//
// 能力来源只有三种，且都不依赖按模型名硬编码的内置表：
//   - provider：上游 /models 明确声明的档位；
//   - probe：路由已确认兼容 CPA 括号后缀时，用非法后缀做一次最小探测，从上游错误体里明确列出的合法档位；
//   - manual：用户在路由配置里手动指定的档位，优先于以上两种自动结果。
// 自动证据拿不到时档位为空，界面显示“未知”并保留手动填写入口，不猜档位。

// canonicalReasoningLevels 是用户可见的标准档位顺序；
// 上游目录里的 ultra / persistent 属于模式而不是档位，不在其中。
var canonicalReasoningLevels = []string{"low", "medium", "high", "xhigh", "max"}

const (
	// ReasoningSourceProvider 表示档位来自上游 /models 声明的能力元数据。
	ReasoningSourceProvider = "provider"
	// ReasoningSourceProbe 表示档位来自后缀校验探测：上游错误体明确列出了合法档位。
	ReasoningSourceProbe = "probe"
	// ReasoningSourceManual 表示档位由用户在路由配置里手动指定。
	ReasoningSourceManual = "manual"
	// legacyReasoningSourceBuiltin 是已退休的内置模型档位表的来源标记。
	// 它只用于识别并丢弃存量快照：旧表不再构成任何能力证据。
	legacyReasoningSourceBuiltin = "builtin"
)

// 档位的下发方式与「模型支持哪些档位」是两件事，必须分开判断：
// 一个服务声明了档位，并不代表它接受 CPA 那种括号后缀写法。
const (
	// ReasoningDeliveryModelSuffix 用模型名后缀下发，仅用于路由已确认接受 CPA 括号后缀时。
	ReasoningDeliveryModelSuffix = "model_suffix"
	// ReasoningDeliveryChatField 用 Chat Completions 的标准 reasoning_effort 字段下发。
	ReasoningDeliveryChatField = "chat_field"
	// ReasoningDeliveryResponsesField 用 Responses 协议的 reasoning.effort 字段下发。
	ReasoningDeliveryResponsesField = "responses_field"
)

// CanonicalReasoningLevel 归一化单个档位字符串；无法识别时返回空字符串。
// 上游目录和用户手填都可能用大写或带空白的写法，这里统一成小写标准档位。
func CanonicalReasoningLevel(raw string) string {
	level := strings.ToLower(strings.TrimSpace(raw))
	for _, candidate := range canonicalReasoningLevels {
		if level == candidate {
			return candidate
		}
	}
	return ""
}

// NormalizeReasoningLevels 把档位列表整理成标准顺序，未知项直接丢弃。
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

// ParseManualReasoningLevels 校验并归一用户手填的档位列表。
// 允许一次输入多个档位（逗号、顿号或空白分隔）；未知取值直接报错，重复项去重后按标准顺序输出。
// 返回空列表表示用户清空了手填，交回自动识别。
func ParseManualReasoningLevels(raw []string) ([]string, error) {
	var tokens []string
	for _, item := range raw {
		parts := strings.FieldsFunc(item, func(r rune) bool {
			switch r {
			case ',', '，', '、', ';', '；', ' ', '\t', '\n', '\r':
				return true
			}
			return false
		})
		for _, part := range parts {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			if CanonicalReasoningLevel(trimmed) == "" {
				return nil, fmt.Errorf("unknown reasoning level %q", trimmed)
			}
			tokens = append(tokens, trimmed)
		}
	}
	return NormalizeReasoningLevels(tokens), nil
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
// 只有结尾括号里是标准档位时才拆分，内容不是档位的一律按普通模型名保留（例如 gpt-5(2024-06)）。
// 这里只做格式识别、不判断模型能力：内置档位表已退休，手写后缀只用于兼容旧配置和避免重复拼接后缀。
func SplitLegacyReasoningSuffix(modelID string) (string, string, bool) {
	trimmed := strings.TrimSpace(modelID)
	closing := strings.LastIndex(trimmed, ")")
	// closing < 0 覆盖空模型名与完全没有右括号的模型名，避免对空串取切片。
	if closing < 0 || closing != len(trimmed)-1 {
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

// RouteReasoningPrior 是上一次保存时落库的自动档位结论，用来判断这次保存能不能沿用。
type RouteReasoningPrior struct {
	// Model 是已保存的模型名，历史配置可能还带手写后缀。
	Model string
	// BaseURL 是已保存的服务地址：地址变了就说明换了服务商，旧结论不再可信。
	BaseURL string
	// Transport 是已保存路由的传输协议：协议变了，档位的下发方式也跟着变。
	Transport Transport
	// Delivery 是已保存的下发方式，model_suffix 表示这条路由确认过 CPA 括号后缀。
	Delivery string
	// Levels 与 Source 是上一版落库的自动档位快照（provider / probe），只在没拿到新证据时成对沿用。
	Levels []string
	Source string
	// Manual 是上一版用户手填的档位：请求没带这个字段时沿用，避免老客户端把已填的档位清掉。
	Manual []string
}

// SameUpstream 表示这次保存仍指向同一个服务商的同一个模型、同一种协议。
// 三者任何一个变了，上一版的能力与下发方式都不再适用。
func (p RouteReasoningPrior) SameUpstream(modelID, baseURL string, transport Transport) bool {
	if p.Transport != "" && transport != "" && p.Transport != transport {
		return false
	}
	return strings.EqualFold(BaseModelID(p.Model), BaseModelID(modelID)) &&
		strings.EqualFold(normalizeBaseURL(p.BaseURL), normalizeBaseURL(baseURL))
}

// ResolveReasoningSuffixCompatible 判断本次保存的路由是否接受 CPA 括号后缀。
//
// 同名模型、或“看起来像 OpenAI 兼容服务”都不构成证据，只有下面三种情况算：
//  1. 模型名里还留着用户手写的后缀 —— 这是历史配置里的实测写法；
//  2. 调用方通过 API 显式传入的开或关（explicit 非空时直接采用）——设置页已取消这个
//     勾选步骤，explicit 只保留给老客户端、脚本与测试的兼容；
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
	// 上一版已经确认后缀兼容时，只有仍是同一个服务、同一个模型、同一种协议才继续沿用。
	return prior.Delivery == ReasoningDeliveryModelSuffix &&
		prior.SameUpstream(modelID, baseURL, TransportChatCompletions)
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
//   - 其余有可用档位的服务走标准 reasoning_effort 字段，不猜后缀。
//
// 返回空字符串表示没有可用且可信的下发方式，调用方应保持原请求不变。
func ResolveReasoningDelivery(
	transport Transport,
	cpaSuffixCompatible bool,
	levels []string,
) string {
	if transport == TransportResponses {
		return ReasoningDeliveryResponsesField
	}
	if cpaSuffixCompatible {
		return ReasoningDeliveryModelSuffix
	}
	if len(NormalizeReasoningLevels(levels)) > 0 {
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

// ReasoningProfileInput 汇总一次路由保存或重探能拿到的档位证据。
//
// 三种上游声明状态必须分开，混在一起就会把已确认的能力误判成不支持，或把已关闭的授权留下去：
//   - ProviderLevels 非空：上游这次明确声明了档位；
//   - ProviderKnown 且 ProviderLevels 为空：目录读到了，但上游确实没有声明；
//   - ProviderKnown=false：这次没拿到目录证据（探测失败、目录不可用），能力未知。
type ReasoningProfileInput struct {
	Transport        Transport
	ModelID          string
	SuffixCompatible bool
	ProviderLevels   []string
	ProviderKnown    bool
	// ProbeLevels 是后缀校验探测明确列出的合法档位；为空表示这次没有识别成功
	// （没探测、上游返回成功响应、未知错误或超时），一律不算能力证据。
	ProbeLevels []string
	// ManualLevels 是用户在路由配置里手填的档位；非空时优先于自动识别结果。
	ManualLevels []string
	// Prior 是上一版落库的自动档位快照，只有 PriorApplicable 时才可作为证据。
	Prior           RouteReasoningPrior
	PriorApplicable bool
}

// ReasoningProfile 把「自动识别出的档位」「用户手填档位」和「档位怎么下发」分开给出。
//
// 自动快照与手填分开落库：手填清空后还能回到自动结果，自动失败时也不会把手填配置盖掉。
type ReasoningProfile struct {
	// Levels/Source 是自动识别出的档位快照（provider / probe / 空）。
	Levels []string
	Source string
	// Manual 是用户手填的档位；为空表示跟随自动。
	Manual []string
	// Delivery 是实际生效档位的下发方式。
	Delivery string
}

// EffectiveLevels 返回实际生效的档位：手填优先，其次自动；两者都没有时为空（界面显示未知）。
func (p ReasoningProfile) EffectiveLevels() []string {
	if len(p.Manual) > 0 {
		return p.Manual
	}
	return p.Levels
}

// EffectiveSource 返回实际生效档位的来源；没有档位时为空字符串。
func (p ReasoningProfile) EffectiveSource() string {
	if len(p.Manual) > 0 {
		return ReasoningSourceManual
	}
	return p.Source
}

// ResolveReasoningProfile 按证据解析一次保存或重探的档位能力与下发方式。
//
// 自动证据优先级：
//  1. 本次上游 /models 声明 —— 最可信，直接采用；
//  2. 路由已确认兼容 CPA 后缀、且目录没有声明时，后缀校验探测明确列出的合法档位；
//  3. 都没拿到新证据时，只沿用同一服务、同一模型、同一协议的上一版自动快照；
//     旧内置表的 builtin 快照不再作为证据；目录明确不再声明时，旧的 provider 快照作废。
//
// 手填档位不影响自动快照的解析，但会优先决定实际生效档位与下发方式。
func ResolveReasoningProfile(in ReasoningProfileInput) ReasoningProfile {
	detectedLevels, detectedSource := resolveDetectedReasoningLevels(in)
	manual := NormalizeReasoningLevels(in.ManualLevels)
	effective := detectedLevels
	if len(manual) > 0 {
		effective = manual
	}
	return ReasoningProfile{
		Levels:   detectedLevels,
		Source:   detectedSource,
		Manual:   manual,
		Delivery: ResolveReasoningDelivery(in.Transport, in.SuffixCompatible, effective),
	}
}

// resolveDetectedReasoningLevels 只解析自动来源（上游声明 / 后缀探测 / 可沿用的旧快照）。
func resolveDetectedReasoningLevels(in ReasoningProfileInput) ([]string, string) {
	if levels := NormalizeReasoningLevels(in.ProviderLevels); len(levels) > 0 {
		return levels, ReasoningSourceProvider
	}
	// 后缀探测只在已确认兼容 CPA 后缀的 Chat Completions 路由上成立。
	if in.SuffixCompatible && in.Transport == TransportChatCompletions {
		if levels := NormalizeReasoningLevels(in.ProbeLevels); len(levels) > 0 {
			return levels, ReasoningSourceProbe
		}
	}
	if !in.PriorApplicable {
		return nil, ""
	}
	priorLevels := NormalizeReasoningLevels(in.Prior.Levels)
	if len(priorLevels) == 0 {
		return nil, ""
	}
	switch in.Prior.Source {
	case ReasoningSourceProvider:
		// 这次目录读到了却不再声明档位：旧的声明快照已经过时，不能继续沿用。
		if in.ProviderKnown {
			return nil, ""
		}
		return priorLevels, ReasoningSourceProvider
	case ReasoningSourceProbe:
		// 后缀授权被收回后，探测结果不再适用。
		if !in.SuffixCompatible || in.Transport != TransportChatCompletions {
			return nil, ""
		}
		return priorLevels, ReasoningSourceProbe
	default:
		// 包括已退休的 builtin 快照：一律不再作为能力证据。
		return nil, ""
	}
}

// StoredReasoningSnapshot 过滤落库的自动档位快照，只放行仍然有效的来源。
//
// 旧版按模型名硬编码的内置表会把档位连同 builtin 来源写进数据库；这张表已经退休，
// 读取存量行时不能继续把它当成能力证据。所以所有「不重新保存就直接读」的路径
// （设置页回显、卡片详情的聊天选择器、发送选档校验）都统一走这里：
//   - provider：上游 /models 明确声明过的档位，保留；
//   - probe：后缀校验探测明确列出的档位，只有路由仍被确认兼容 CPA 括号后缀时才有效；
//   - builtin 及其它无法识别的来源：丢弃，按“没有自动证据”处理（界面显示未知可手填）。
//
// 用户手填的档位不在这里判断：那是用户明确配置，由调用方优先使用，不受过滤影响。
func StoredReasoningSnapshot(levels []string, source string, suffixCompatible bool) ([]string, string) {
	normalized := NormalizeReasoningLevels(levels)
	if len(normalized) == 0 {
		return nil, ""
	}
	switch source {
	case ReasoningSourceProvider:
		return normalized, ReasoningSourceProvider
	case ReasoningSourceProbe:
		if !suffixCompatible {
			return nil, ""
		}
		return normalized, ReasoningSourceProbe
	default:
		// 包括已退休的 builtin 快照：不再作为能力证据。
		return nil, ""
	}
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
