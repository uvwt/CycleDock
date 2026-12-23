package overview

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/uvwt/CycleDock/internal/store"
)

// 模型输出被拒的具体失败点。这些取值会进内部诊断日志，用来区分
// 「输入序列化失败」「JSON 不可解析」「字段/布局不合规」等不同原因；
// 它们只是枚举，不含任何模型正文，可以安全落日志。
const (
	ParseFailureJSONInvalid      = "json_invalid"
	ParseFailureTrailingContent  = "trailing_content"
	ParseFailureTextInvalid      = "text_invalid"
	ParseFailureMarkdownInvalid  = "markdown_invalid"
	ParseFailureItemsLimit       = "items_limit"
	ParseFailureItemDuplicate    = "item_duplicate"
	ParseFailureItemUnknown      = "item_unknown"
	ParseFailureRoutineLimit     = "routine_limit"
	ParseFailureRoutineInvalid   = "routine_invalid_card"
	ParseFailureRoutineUnknown   = "routine_unknown"
	ParseFailureRoutineDuplicate = "routine_duplicate"
	ParseFailureLayoutEmpty      = "layout_empty"
	ParseFailureLayoutLimit      = "layout_limit"
	ParseFailureLayoutComponent  = "layout_component"
	ParseFailureLayoutEmphasis   = "layout_emphasis"
	ParseFailureLayoutField      = "layout_field"
	// 判断块（assessment）的拒绝点：缺字段/文案非法、结论与事实矛盾、证据引用不真实、条目超上限。
	ParseFailureAssessmentInvalid  = "assessment_invalid"
	ParseFailureAssessmentVerdict  = "assessment_verdict"
	ParseFailureAssessmentEvidence = "assessment_evidence"
	ParseFailureAssessmentLimit    = "assessment_limit"
	// 判断自相矛盾：同一件事被拆成多条、把等放行说成已有负责人、放行建议没有依据、
	// 把停在放行的执行说成已完成。与「结论 vs 程序事实」的 verdict 冲突分开归类。
	ParseFailureAssessmentConflict = "assessment_conflict"
	ParseFailureUnknown            = "unknown"
)

// parseFailurePrefixes 把校验函数固定的错误前缀映射成稳定枚举。
// 这里只按我们自己的错误文案前缀匹配，不解析上游错误文本，
// 因此不会把模型输出或请求正文带出来。
var parseFailurePrefixes = []struct {
	prefix string
	kind   string
}{
	{"invalid overview JSON", ParseFailureJSONInvalid},
	{"unexpected trailing overview content", ParseFailureTrailingContent},
	{"overview items exceed limit", ParseFailureItemsLimit},
	{"overview item ", ParseFailureItemUnknown},
	{"overview routine notes exceed limit", ParseFailureRoutineLimit},
	{"overview routine note has invalid card_id", ParseFailureRoutineInvalid},
	{"overview routine note ", ParseFailureRoutineUnknown},
	{"overview layout has no sections", ParseFailureLayoutEmpty},
	{"overview layout exceeds", ParseFailureLayoutLimit},
	{"overview aside exceeds", ParseFailureLayoutLimit},
	{"overview layout references unknown component", ParseFailureLayoutComponent},
	{"overview layout uses disallowed emphasis", ParseFailureLayoutEmphasis},
	{"overview section ", ParseFailureLayoutField},
	{"overview assessment contradicts", ParseFailureAssessmentConflict},
	{"overview assessment verdict", ParseFailureAssessmentVerdict},
	{"overview assessment evidence", ParseFailureAssessmentEvidence},
	{"overview assessment exceeds", ParseFailureAssessmentLimit},
	{"overview assessment ", ParseFailureAssessmentInvalid},
	{"overview ", ParseFailureTextInvalid},
}

// ClassifyParseFailure 把解析/校验错误归到上面的枚举；无法归类的返回 unknown。
func ClassifyParseFailure(err error) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	switch {
	case strings.Contains(message, "is duplicated") && strings.HasPrefix(message, "overview item "):
		return ParseFailureItemDuplicate
	case strings.Contains(message, "is duplicated") && strings.HasPrefix(message, "overview routine note "):
		return ParseFailureRoutineDuplicate
	}
	for _, entry := range parseFailurePrefixes {
		if strings.HasPrefix(message, entry.prefix) {
			// 「overview item ...」既可能是重复也可能是未知引用，上面已单独处理重复。
			return entry.kind
		}
	}
	return ParseFailureUnknown
}

// 布局字段被拒的细分枚举（诊断字段 parse_detail）。layout_field 这一个值底下压着十几个
// 互不相同的拒绝分支（组件不接受的字段、要点条数、未知指标键、失效引用、动作白名单……），
// 只记一个大枚举在线上没法定位到底哪一支。这里把它们归到闭集小枚举，
// 取值只来自我们自己的代码，不含模型正文、模型给出的 ID 或请求内容。
const (
	ParseDetailSectionWidth             = "section_width"
	ParseDetailSectionHeight            = "section_height"
	ParseDetailSectionTitle             = "section_title"
	ParseDetailSectionHint              = "section_hint"
	ParseDetailSectionBody              = "section_body"
	ParseDetailUnexpectedBody           = "unexpected_body"
	ParseDetailUnexpectedBullets        = "unexpected_bullets"
	ParseDetailUnexpectedMetric         = "unexpected_metric"
	ParseDetailUnexpectedProgress       = "unexpected_progress"
	ParseDetailUnexpectedItemsOrActions = "unexpected_item_ids_or_actions"
	ParseDetailBodyRequired             = "body_required"
	ParseDetailBulletsCount             = "bullets_count"
	ParseDetailBulletEmpty              = "bullet_empty"
	ParseDetailMetricKeyUnknown         = "metric_key_unknown"
	ParseDetailProgressKeyUnknown       = "progress_key_unknown"
	ParseDetailItemsMissing             = "items_missing"
	ParseDetailItemsOverMax             = "items_over_max"
	ParseDetailItemReference            = "item_reference"
	ParseDetailItemDuplicated           = "item_duplicated"
	ParseDetailActionNotAllowed         = "action_not_allowed"
	// ParseDetailUnknown 是兜底：确实是布局字段拒绝，但没有细分标注（例如以后新增的分支）。
	ParseDetailUnknown = "unknown"
)

// ParseFailureDetail 返回一次布局校验失败的安全细分枚举；与布局无关的失败返回空串。
// 只读取我们自己错误类型里的闭集字段，不解析、不拼接任何模型输出文本。
func ParseFailureDetail(err error) string {
	if err == nil {
		return ""
	}
	var failure *layoutFieldFailure
	if errors.As(err, &failure) && failure.detail != "" {
		return failure.detail
	}
	if ClassifyParseFailure(err) == ParseFailureLayoutField {
		return ParseDetailUnknown
	}
	return ""
}

// 布局超限的诊断触发点（对外可见的闭集枚举，取值与内部 layoutLimitFailure 一致）。
const (
	ParseLimitSectionTotal    = layoutLimitSectionTotal
	ParseLimitAsideTotal      = layoutLimitAsideTotal
	ParseLimitComponentRepeat = layoutLimitComponentRepeat
)

// ParseLimitSurface 返回这次 layout_limit 具体触发的是哪一个上限；不是布局超限返回空串。
// 只读取我们自己错误类型里的闭集字段，不解析、不拼接任何模型输出文本或模型给出的组件名。
func ParseLimitSurface(err error) string {
	var failure *layoutLimitFailure
	if err != nil && errors.As(err, &failure) {
		return failure.surface
	}
	return ""
}

// ParseLimitComponent 返回这次 layout_limit 里「哪个组件重复超限」的组件 ID；
// 只在 component_repeat 时有值，其余情况返回空串。取值来自我们的受控目录
// （layoutLimitComponentError 只在 spec.ID 处调用），不是模型给出的文本，可以安全落日志。
func ParseLimitComponent(err error) string {
	var failure *layoutLimitFailure
	if err != nil && errors.As(err, &failure) {
		return failure.component
	}
	return ""
}

// RetryReasonAfterRejection 判断一次解析失败是否值得一次有界重试，并返回闭集的
// 重试原因枚举；不需要重试时返回空串。
//
// 只重试三类确定可纠正的「模型没有遵守已声明契约」问题：
//   - items_missing：条目类区块漏写必填的 item_ids；
//   - item_unknown：items 改写清单里出现不属于事实/消息条目的 item_id（例如把运行中、
//     巡检、例行或编造的 id 写进改写清单）。这不是区块引用错误（item_reference）。
//   - layout_limit：布局超过硬上限（主区块 >10、右栏 >2 或某组件重复超过自身 max_sections）。
//     先做确定性裁剪；裁剪救不回时，用一次带「保持紧凑」纠正说明的重试补回来。
//
// 校验规则本身一条不放宽：三类输出仍然被严格解析拒绝，只是允许在同一份输入、同一份
// schema、同一总预算内追加一次纠正说明重试。其它拒绝（item_reference、条目重复/超限、
// 文本越界、JSON 崩坏、上游错误）重试只会重复花钱，还可能拿到另一份同样不合规的输出，
// 因此既不重试也不放宽任何校验。
func RetryReasonAfterRejection(err error) string {
	switch {
	case ParseFailureDetail(err) == ParseDetailItemsMissing:
		return ParseDetailItemsMissing
	case ClassifyParseFailure(err) == ParseFailureItemUnknown:
		return ParseFailureItemUnknown
	case ClassifyParseFailure(err) == ParseFailureLayoutLimit:
		return ParseFailureLayoutLimit
	case ClassifyParseFailure(err) == ParseFailureAssessmentVerdict,
		ClassifyParseFailure(err) == ParseFailureAssessmentEvidence,
		ClassifyParseFailure(err) == ParseFailureAssessmentLimit,
		ClassifyParseFailure(err) == ParseFailureAssessmentConflict:
		// 判断块的「结论自相矛盾 / 证据不真实 / 条目超上限」属于模型没有遵守已声明契约，
		// 同一份输入同一份 schema 内允许一次纠正重试；文案非法或含不安全标记与既有文本校验
		// 一样不重试，避免把不合规内容再送一轮。
		return ClassifyParseFailure(err)
	default:
		return ""
	}
}

// ShouldRetryAfterLayoutRejection 保留布尔形式：只要 RetryReasonAfterRejection 给出
// 闭集原因就允许一次有界重试。
func ShouldRetryAfterLayoutRejection(err error) bool {
	return RetryReasonAfterRejection(err) != ""
}

// OverviewRetryInstruction 追加在一次有界重试的系统提示后：只重申 item_ids 的必填规则，
// 不改校验、不改 schema、不向模型暴露上一版原始输出（避免把不合规内容再带进上下文）。
const OverviewRetryInstruction = "Correction: your previous JSON was rejected by the layout validator because a section that lists items " +
	"had no item_ids. Every section must include item_ids: components with requires_items=true need 1..8 real item ids " +
	"taken from the input, and stat_strip, text_block, bullet_list, metric_card and progress_card must send an empty " +
	"item_ids array. Return the complete JSON object again."

// OverviewItemUnknownRetryInstruction 针对 items 改写清单里出现非法 item_id 的一次纠正说明：
// 只重申规则并指向输入里的 kind 字段，不回显上一版输出或任何写错的 id，也不允许编造。
const OverviewItemUnknownRetryInstruction = "Correction: your previous JSON was rejected by the validator because the top-level " +
	"items rewrite list contained an item_id that is not allowed there. In items, every item_id must be copied exactly from " +
	"this input's items whose kind is fact or message; never use running ids, never use checkin, routine or card ids, never " +
	"invent an id, and never copy an id that is not present in this input. Omit an entry from items if it does not need a " +
	"title or next_step refinement; sections still reference the full candidate set. Return the complete JSON object again."

// componentRepeatRange 返回受控目录里可被 AI 选择的组件的 max_sections 取值区间。
// 提示词与纠正说明都要写出这个区间，写死数字会在目录调整后失配，所以从目录推导。
func componentRepeatRange() (int, int) {
	lo, hi := 0, 0
	for _, spec := range componentCatalog {
		if !spec.AIEnabled || spec.MaxSections <= 0 {
			continue
		}
		if lo == 0 || spec.MaxSections < lo {
			lo = spec.MaxSections
		}
		if spec.MaxSections > hi {
			hi = spec.MaxSections
		}
	}
	return lo, hi
}

// OverviewLayoutRetryInstruction 是「布局超过硬上限」的一次纠正说明：只重申硬上限并
// 要求整体更紧凑。与另外两段纠正说明一样，它不回显上一版输出、不复述任何条目或组件 id，
// 也不允许编造组件；上限数字取自同一份常量与目录，避免提示词和校验口径跑偏。
var OverviewLayoutRetryInstruction = func() string {
	lo, hi := componentRepeatRange()
	return fmt.Sprintf("Correction: your previous JSON was rejected by the layout validator because the layout "+
		"exceeded the block caps. Keep the page compact: sections at most %d blocks in total, aside at most %d "+
		"blocks, and the same component may appear at most its max_sections value (%d to %d) counted across "+
		"sections and aside together. Drop the redundant blocks instead of adding new components, keep every "+
		"item_ids array pointing at the same real ids, and return the complete JSON object again.",
		maxSections, maxAsideSections, lo, hi)
}()

// OverviewAssessmentVerdictRetryInstruction 针对「判断结论与条目或程序事实自相矛盾」的纠正说明。
var OverviewAssessmentVerdictRetryInstruction = "Correction: your previous JSON was rejected because the assessment " +
	"verdict contradicted its own entries or the program-verified facts. Use priorities only with verdict " +
	"action_needed, write limits when verdict is insufficient_info, use action_needed whenever a tool approval is " +
	"waiting or an unacknowledged check-in alert is critical, and never claim all_clear or insufficient_info while " +
	"unacknowledged check-in alerts or pending approvals exist. Return the complete JSON object again."

// OverviewAssessmentEvidenceRetryInstruction 针对「判断引用了不存在或超范围的条目」的纠正说明：
// 不回显写错的 id，只重申证据必须来自本轮输入的真实候选 id。
var OverviewAssessmentEvidenceRetryInstruction = fmt.Sprintf("Correction: your previous JSON was rejected because an "+
	"assessment entry carried evidence_ids that are empty, more than %d, or not present among this input's real "+
	"candidate item ids. Copy 1..%d exact ids from this input for every entry; never invent an id or reuse an id "+
	"from another run. Return the complete JSON object again.", maxAssessmentEvidence, maxAssessmentEvidence)

// OverviewAssessmentConflictRetryInstruction 针对「同一页两种说法不能同时成立」的纠正说明。
// 与其它纠正说明一样是固定文案：不回显上一版输出、不复述任何条目或卡片 id，
// 只重申「同一件事一条、停在放行的阶段要说清楚、放行建议要有依据」。
var OverviewAssessmentConflictRetryInstruction = "Correction: your previous JSON was rejected because the assessment " +
	"contradicted itself. Keep one card inside a single entry: merge a task and its blocked step instead of listing the same " +
	"card under priorities and handling. An item marked waits_for_approval has not run the operation it authorizes yet, so " +
	"never describe it as already executed or running unattended, and never present the same card as both waiting for a release " +
	"and moving on its own; say which stage it is at instead. Only suggest releasing or approving when the pending approval is " +
	"among the cited evidence. Return the complete JSON object again."

// OverviewAssessmentLimitRetryInstruction 针对「判断条目超过上限」的纠正说明。
var OverviewAssessmentLimitRetryInstruction = fmt.Sprintf("Correction: your previous JSON was rejected because the "+
	"assessment block exceeded its entry caps. Keep it focused: priorities at most %d entries, handling at most %d, "+
	"watch at most %d, and merge entries that describe the same problem instead of listing every card. "+
	"Return the complete JSON object again.", maxAssessmentPriorities, maxAssessmentHandling, maxAssessmentWatch)

// OverviewRetryInstructionFor 返回某类可重试拒绝对应的纠正说明；未知原因返回空串，
// 调用方据此放弃重试。返回值是固定文案，不拼接任何模型输出或模型给出的 id。
func OverviewRetryInstructionFor(reason string) string {
	switch reason {
	case ParseDetailItemsMissing:
		return OverviewRetryInstruction
	case ParseFailureItemUnknown:
		return OverviewItemUnknownRetryInstruction
	case ParseFailureLayoutLimit:
		return OverviewLayoutRetryInstruction
	case ParseFailureAssessmentVerdict:
		return OverviewAssessmentVerdictRetryInstruction
	case ParseFailureAssessmentEvidence:
		return OverviewAssessmentEvidenceRetryInstruction
	case ParseFailureAssessmentLimit:
		return OverviewAssessmentLimitRetryInstruction
	case ParseFailureAssessmentConflict:
		return OverviewAssessmentConflictRetryInstruction
	default:
		return ""
	}
}

// ParseRecovery 描述一次「严格解析本会失败、经有界降级后接受」的结果。
// 零值表示严格解析一次通过、没有发生任何降级。
// Kind 只取闭集枚举：
//   - ParseFailureJSONInvalid：剥掉了代码块/说明文字包装后严格校验通过；
//   - ParseRecoveryItemsTrimmed：items 条数超过 maxStoredItems，截到前 maxStoredItems 条后严格校验通过。
//
// TrimmedItems 是这次被截掉的条目改写条数（不含被拒绝的非法条目）。
type ParseRecovery struct {
	Kind         string
	TrimmedItems int
	// Repair 记录这次尝试过哪一种确定性修复。成功降级时与 Kind 相同；修复后仍被拒时也写，
	// 供诊断日志记录「做过修复但没救回」，此时 Kind 为空、不影响任何成功判定。
	Repair          string
	DroppedSections int
	// ResidualKind 是「确定性修复之后仍然被拒」的具体枚举；修复成功时为空。
	// 它不改变对外失败口径，只用于诊断。
	ResidualKind string
	// Limit / LimitComponent 记录首次拒绝时具体触发的是哪条上限：生产上只有
	// parse_kind=layout_limit 等于没写，必须能指认到「总区块数 / 右栏 / 哪个组件重复」。
	Limit          string
	LimitComponent string
	// DroppedAssessment 是判断条目超过上限时被裁掉的条目数。
	DroppedAssessment int
}

// ParseRecoveryItemsTrimmed 是「条目改写清单超上限被有界截断」这一降级的枚举。
const ParseRecoveryItemsTrimmed = "items_trimmed"

// ParseRecoveryLayoutTrimmed 是「布局超过硬上限被确定性裁剪到上限内」这一降级的枚举。
const ParseRecoveryLayoutTrimmed = "layout_trim"

// ParseRecoveryAssessmentTrimmed 是「判断条目超过上限被确定性裁到上限内」这一降级的枚举。
const ParseRecoveryAssessmentTrimmed = "assessment_trim"

// Recovered 表示这次成功确实经过了降级：上层据此记录一条只含枚举的异常成功日志。
// 它不用于放宽任何校验，也不能被当作「普通成功」。
func (r ParseRecovery) Recovered() bool {
	return r.Kind != "" || r.TrimmedItems > 0 || r.DroppedAssessment > 0
}

// trimExcessItems 把 items 截到前 limit 条后重新序列化，交给 ParseModelOutput 重新走完整校验。
//
// 为什么可以截：items 只是模型对已有事实/消息条目的「改写清单」（title / next_step 覆盖），
// 页面上的条目本身来自程序事实，sections 的 item_ids 也只按候选集校验、不依赖这份清单。
// 因此超出上限的部分丢掉不会少展示任何真实事项，也不会放宽任何引用/权限校验。
//
// 为什么只截这个：清单里被保留的每一条、以及整份布局，仍会经过原来的逐项严格校验；
// 未知/越权 ID、重复条目、不安全文本、非法组件仍会被拒绝。其余数组（routine_notes、
// sections、aside、每块 item_ids、bullets）都是不可替代的内容，保持整体拒绝不变。
func trimExcessItems(raw string, limit int) (string, int, bool) {
	var output modelOutput
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&output); err != nil {
		return "", 0, false
	}
	if len(output.Items) <= limit {
		return "", 0, false
	}
	trimmed := len(output.Items) - limit
	output.Items = output.Items[:limit]
	encoded, err := json.Marshal(output)
	if err != nil {
		return "", 0, false
	}
	return string(encoded), trimmed, true
}

// trimSectionRepeats 是 trimExcessLayout 的确定性裁剪规则：按校验顺序逐块处理，
// 同一组件出现次数用满它的 max_sections 时丢掉这一次，块数超过本区上限时丢掉后面的块。
// counts 跨主区与右栏共享，与 validateSections 的口径完全一致；保留顺序靠前的块。
// 组件不在受控目录或不允许 AI 选择时不知道它的上限，这里不猜：原样保留，交给严格校验拒绝。
func trimSectionRepeats(entries []modelOutputSection, limit int, counts map[string]int) ([]modelOutputSection, int) {
	kept := make([]modelOutputSection, 0, len(entries))
	for _, entry := range entries {
		spec, ok := componentSpec(strings.TrimSpace(entry.Component))
		if !ok || !spec.AIEnabled {
			kept = append(kept, entry)
			continue
		}
		if counts != nil && spec.MaxSections > 0 && counts[spec.ID] >= spec.MaxSections {
			continue
		}
		if len(kept) >= limit {
			continue
		}
		if counts != nil {
			counts[spec.ID]++
		}
		kept = append(kept, entry)
	}
	return kept, len(entries) - len(kept)
}

// trimExcessLayout 把「布局超过硬上限」的模型输出按确定性规则裁到上限内，再重新序列化，
// 交给 ParseModelOutput 走同一套严格校验重新判定。
//
// 规则全部确定、与模型的具体内容无关：
//  1. 主区与右栏按校验顺序（先 sections 后 aside）合并计数，同一组件超过 catalog 里该组件的
//     max_sections 时丢掉这一次（保留顺序靠前的）；
//  2. 主区保留顺序靠前的 maxSections 块，右栏保留顺序靠前的 maxAsideSections 块；
//  3. 其它字段（summary/intro/items/routine_notes 与保留下来的区块本身）原样不动。
//
// 只裁「超出上限的多余区块」，既不补任何 id、也不改任何字段、更不放宽任何校验：
// 被留下的区块仍要逐项通过原来的严格校验，因此裁剪救不回的输出依旧会被如实拒绝。
func trimExcessLayout(raw string) (string, int, bool) {
	var output modelOutput
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&output); err != nil {
		return "", 0, false
	}
	counts := make(map[string]int)
	keptSections, droppedSections := trimSectionRepeats(output.Sections, maxSections, counts)
	keptAside, droppedAside := trimSectionRepeats(output.Aside, maxAsideSections, counts)
	dropped := droppedSections + droppedAside
	if dropped == 0 {
		return "", 0, false
	}
	output.Sections = keptSections
	output.Aside = keptAside
	encoded, err := json.Marshal(output)
	if err != nil {
		return "", 0, false
	}
	return string(encoded), dropped, true
}

// ParseModelOutputFlexible 在严格解析失败时做有限的、有界的降级，再走同一套严格校验：
//
//  1. 只处理「上游把合法 JSON 包在代码块或前后加了一段说明」：精确取出成对的顶层 JSON 对象；
//  2. 只处理「items 改写清单超过 maxStoredItems 条」：截到前 maxStoredItems 条后重新校验。
//  3. 只处理「布局超过硬上限」：按顺序丢掉多余区块（主区截到 maxSections、右栏截到
//     maxAsideSections、同一组件超过自身 max_sections 的重复块）后重新校验。
//
// 它不会放宽字段、ID 引用、权限、布局或文本校验，也不会猜测缺失内容；
// 未知/越权 ID、重复条目、非法组件、routine_notes 或布局超限等仍然整体拒绝。
//
// 第二个返回值是 ParseRecovery：零值表示严格解析一次通过；非零值表示这次成功经过了降级，
// 由调用方记一条只含安全枚举的日志。没有恢复时返回零值和原始错误。
func ParseModelOutputFlexible(raw string, source store.ProjectOverviewSource, facts []Fact) (Stored, ParseRecovery, error) {
	stored, err := ParseModelOutput(raw, source, facts)
	if err == nil {
		return stored, ParseRecovery{}, nil
	}
	originalKind := ClassifyParseFailure(err)
	switch originalKind {
	case ParseFailureItemsLimit:
		if trimmedRaw, trimmedCount, ok := trimExcessItems(raw, maxStoredItems); ok {
			trimmedStored, trimErr := ParseModelOutput(trimmedRaw, source, facts)
			if trimErr == nil {
				return trimmedStored, ParseRecovery{Kind: ParseRecoveryItemsTrimmed, TrimmedItems: trimmedCount}, nil
			}
			// 截断后仍被拒：返回这次更具体的失败点（例如未知组件），不掩盖真正的问题。
			return Stored{}, ParseRecovery{}, trimErr
		}
		return Stored{}, ParseRecovery{}, err
	case ParseFailureLayoutLimit:
		trimmedRaw, droppedSections, ok := trimExcessLayout(raw)
		if !ok {
			return Stored{}, ParseRecovery{}, err
		}
		limit := ParseLimitSurface(err)
		limitComponent := ParseLimitComponent(err)
		trimmedStored, trimErr := ParseModelOutput(trimmedRaw, source, facts)
		if trimErr == nil {
			return trimmedStored, ParseRecovery{
				Kind:            ParseRecoveryLayoutTrimmed,
				Repair:          ParseRecoveryLayoutTrimmed,
				DroppedSections: droppedSections,
				Limit:           limit,
				LimitComponent:  limitComponent,
			}, nil
		}
		// 裁剪后仍不合法：保持「超限」这个首次失败点（它正是上层那一次有界重试要纠正的问题），
		// 同时把残留的具体原因留在诊断里；不在这里掩盖，也不放宽任何校验。
		return Stored{}, ParseRecovery{
			Repair:          ParseRecoveryLayoutTrimmed,
			DroppedSections: droppedSections,
			ResidualKind:    ClassifyParseFailure(trimErr),
			Limit:           limit,
			LimitComponent:  limitComponent,
		}, err
	case ParseFailureAssessmentLimit:
		trimmedRaw, dropped, ok := trimExcessAssessment(raw)
		if !ok {
			return Stored{}, ParseRecovery{}, err
		}
		trimmedStored, trimErr := ParseModelOutput(trimmedRaw, source, facts)
		if trimErr == nil {
			return trimmedStored, ParseRecovery{
				Kind:              ParseRecoveryAssessmentTrimmed,
				Repair:            ParseRecoveryAssessmentTrimmed,
				DroppedAssessment: dropped,
			}, nil
		}
		// 裁剪后仍不合法：保留「超限」这一首次失败点，同时把残留原因留在诊断里。
		return Stored{}, ParseRecovery{
			Repair:            ParseRecoveryAssessmentTrimmed,
			DroppedAssessment: dropped,
			ResidualKind:      ClassifyParseFailure(trimErr),
		}, err
	case ParseFailureJSONInvalid:
		candidate, ok := extractTopLevelJSONObject(raw)
		if !ok {
			return Stored{}, ParseRecovery{}, err
		}
		stored, retryErr := ParseModelOutput(candidate, source, facts)
		if retryErr == nil {
			return stored, ParseRecovery{Kind: originalKind}, nil
		}
		// 剥离包装后仍失败时，返回这次校验的错误：它指出的是具体失败点
		// （未知组件、未知条目引用等），比「开头有反引号」可归因得多。
		if ClassifyParseFailure(retryErr) == ParseFailureItemsLimit {
			if trimmedRaw, trimmedCount, ok := trimExcessItems(candidate, maxStoredItems); ok {
				if trimmedStored, trimErr := ParseModelOutput(trimmedRaw, source, facts); trimErr == nil {
					return trimmedStored, ParseRecovery{Kind: originalKind, TrimmedItems: trimmedCount}, nil
				}
			}
		}
		return Stored{}, ParseRecovery{}, retryErr
	default:
		return Stored{}, ParseRecovery{}, err
	}
}

// extractTopLevelJSONObject 从文本里取出第一个成对的顶层 JSON 对象。
// 只做括号配对（识别字符串与转义），不解析语义；取到的文本仍会走完整校验。
func extractTopLevelJSONObject(raw string) (string, bool) {
	start := strings.Index(raw, "{")
	if start < 0 {
		return "", false
	}
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(raw); i++ {
		char := raw[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case char == '\\':
				escaped = true
			case char == '"':
				inString = false
			}
			continue
		}
		switch char {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				candidate := raw[start : i+1]
				// 只有确实是「被包裹的 JSON」才降级：原样就是这段文本时不算兼容场景。
				if candidate == strings.TrimSpace(raw) {
					return "", false
				}
				// 概要输出必然带摘要字段；否则多半是说明里举的例子，不去猜。
				if !strings.Contains(candidate, `"summary"`) {
					return "", false
				}
				return candidate, true
			}
		}
	}
	return "", false
}

// ParseFailureError 保留一个稳定可判等的包装，便于调用方用 errors.As 拿到枚举，
// 而不依赖错误文案。
type ParseFailureError struct {
	Kind string
	Err  error
}

func (e *ParseFailureError) Error() string {
	if e == nil || e.Err == nil {
		return "overview output rejected"
	}
	return e.Err.Error()
}

func (e *ParseFailureError) Unwrap() error { return e.Err }

// ParseFailureKindOf 优先从包装里取枚举，退化到文案前缀匹配。
func ParseFailureKindOf(err error) string {
	var failure *ParseFailureError
	if errors.As(err, &failure) && failure.Kind != "" {
		return failure.Kind
	}
	return ClassifyParseFailure(err)
}
