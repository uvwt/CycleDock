package overview

import (
	"encoding/json"
	"fmt"
	"strings"
)

// 首页概要的核心从「把每张卡排成区块」改成「先回答要不要用户出手，再说明局势」。
// assessment 就是这份判断：模型只负责给出结论与证据引用，页面上的状态、标题与事实
// 永远由后端按当前真实数据重新解析（模型文本不会变成状态）。
const (
	// VerdictActionNeeded：有必须由用户拍板或亲自处理的事，priorities 按先后顺序列出。
	VerdictActionNeeded = "action_needed"
	// VerdictWatch：用户此刻不必出手，但有带时限风险、由别人处理中或值得盯着的瓶颈。
	VerdictWatch = "watch"
	// VerdictAllClear：没有需要用户介入的事，正文说明进展、瓶颈或值得关注的变化。
	VerdictAllClear = "all_clear"
	// VerdictInsufficient：输入不足以判断，必须在 limits 里写明局限。
	VerdictInsufficient = "insufficient_info"
)

// assessment 的条目与证据上限：有界才能保证单次输出体积可控、首屏不变成新的逐卡清单。
const (
	maxAssessmentPriorities    = 3
	maxAssessmentHandling      = 3
	maxAssessmentWatch         = 3
	maxAssessmentEvidence      = 6
	maxAssessmentHeadlineRunes = 120
	maxAssessmentTitleRunes    = 60
	maxAssessmentWhyRunes      = 160
	maxAssessmentImpactRunes   = 160
	maxAssessmentNextStepRunes = 120
	maxAssessmentOwnerRunes    = 80
	maxAssessmentLimitsRunes   = 200
)

// assessmentVerdicts 是 verdict 的闭集枚举；提示词、schema 与校验共用这一份。
var assessmentVerdicts = []string{VerdictActionNeeded, VerdictWatch, VerdictAllClear, VerdictInsufficient}

// AssessmentEntry 是判断里的一条：优先处理项、已有负责人处理的急事或值得关注的变化。
// EvidenceIDs 只引用输入里真实存在的候选条目 id，渲染时由后端重新解析成可点击的原卡入口。
type AssessmentEntry struct {
	Title       string   `json:"title"`
	Why         string   `json:"why,omitempty"`
	Impact      string   `json:"impact,omitempty"`
	NextStep    string   `json:"next_step,omitempty"`
	Owner       string   `json:"owner,omitempty"`
	EvidenceIDs []string `json:"evidence_ids"`
}

// Assessment 是持久化在布局快照里的跨卡判断。旧快照没有这个字段时按 nil 处理，
// 渲染退回旧的摘要 + 区块行为，保证已存概要照常显示。
type Assessment struct {
	Verdict    string            `json:"verdict"`
	Headline   string            `json:"headline"`
	Priorities []AssessmentEntry `json:"priorities,omitempty"`
	Handling   []AssessmentEntry `json:"handling,omitempty"`
	Watch      []AssessmentEntry `json:"watch,omitempty"`
	Limits     string            `json:"limits,omitempty"`
}

// assessmentEntryRule 描述一类条目的必填文案：优先级必须给下一步，处理中必须给负责人/状态。
type assessmentEntryRule struct {
	requiredNextStep bool
	requiredOwner    bool
}

// validateAssessment 严格校验模型给出的判断：
//   - verdict 只能取闭集枚举，headline 必填；
//   - 结论与条目必须自洽：action_needed 必须有 priorities，其余结论不得带 priorities；
//     insufficient_info 必须写明 limits；
//   - 每条证据必须是本轮输入里真实候选条目的 item_id（与区块校验同一口径，不允许编造或跨范围）；
//   - 判断不得与程序核实的阻塞事实矛盾：有待人工放行的工具调用或异常级别巡检时不能说无事。
//
// 所有规则只收紧「自洽与证据真实性」，不校验模型对局势的看法本身——那属于质量问题，
// 由提示词约束，代码不假装能机械判断。
func validateAssessment(raw *Assessment, set candidateSet, facts []Fact) (*Assessment, error) {
	if raw == nil {
		return nil, nil
	}
	verdict := strings.TrimSpace(raw.Verdict)
	if !containsString(assessmentVerdicts, verdict) {
		return nil, fmt.Errorf("overview assessment verdict is not allowed")
	}
	headline, err := validateModelText("assessment headline", raw.Headline, maxAssessmentHeadlineRunes, true)
	if err != nil {
		return nil, err
	}
	priorities, err := validateAssessmentEntries("priorities", raw.Priorities, maxAssessmentPriorities, set, assessmentEntryRule{requiredNextStep: true})
	if err != nil {
		return nil, err
	}
	handling, err := validateAssessmentEntries("handling", raw.Handling, maxAssessmentHandling, set, assessmentEntryRule{requiredOwner: true})
	if err != nil {
		return nil, err
	}
	watch, err := validateAssessmentEntries("watch", raw.Watch, maxAssessmentWatch, set, assessmentEntryRule{})
	if err != nil {
		return nil, err
	}
	limits, err := validateModelText("assessment limits", raw.Limits, maxAssessmentLimitsRunes, false)
	if err != nil {
		return nil, err
	}

	if verdict == VerdictActionNeeded && len(priorities) == 0 {
		return nil, fmt.Errorf("overview assessment verdict requires priorities")
	}
	if verdict != VerdictActionNeeded && len(priorities) > 0 {
		return nil, fmt.Errorf("overview assessment verdict does not accept priorities")
	}
	if verdict == VerdictInsufficient && limits == "" {
		return nil, fmt.Errorf("overview assessment verdict requires limits")
	}
	if !assessmentVerdictAllowsFacts(verdict, facts) {
		return nil, fmt.Errorf("overview assessment verdict contradicts blocking facts")
	}
	return &Assessment{
		Verdict:    verdict,
		Headline:   headline,
		Priorities: priorities,
		Handling:   handling,
		Watch:      watch,
		Limits:     limits,
	}, nil
}

// assessmentVerdictAllowsFacts 判断结论与程序核实事实是否矛盾：
//   - 等待人工放行的工具调用、异常级别（critical）的未确认巡检只能 action_needed；
//   - 需留意（warning）的未确认巡检至少不能是 all_clear 或 insufficient_info。
//
// 待验收、新回复、运行中都不是阻塞事实：用户明确说过这些本身不算紧急，模型可以自主判断。
func assessmentVerdictAllowsFacts(verdict string, facts []Fact) bool {
	for _, fact := range facts {
		switch fact.Type {
		case "pending_approval":
			if verdict != VerdictActionNeeded {
				return false
			}
		case "ongoing_alert":
			if fact.Status == StatusCritical {
				if verdict != VerdictActionNeeded {
					return false
				}
				continue
			}
			if verdict == VerdictAllClear || verdict == VerdictInsufficient {
				return false
			}
		}
	}
	return true
}

// validateAssessmentEntries 校验一组判断条目：数量上限、文案长度/安全性、证据引用真实性。
func validateAssessmentEntries(group string, entries []AssessmentEntry, limit int, set candidateSet, rule assessmentEntryRule) ([]AssessmentEntry, error) {
	if len(entries) > limit {
		return nil, fmt.Errorf("overview assessment exceeds %s limit %d", group, limit)
	}
	out := make([]AssessmentEntry, 0, len(entries))
	for _, entry := range entries {
		title, err := validateModelText("assessment title", entry.Title, maxAssessmentTitleRunes, true)
		if err != nil {
			return nil, err
		}
		why, err := validateModelText("assessment why", entry.Why, maxAssessmentWhyRunes, false)
		if err != nil {
			return nil, err
		}
		impact, err := validateModelText("assessment impact", entry.Impact, maxAssessmentImpactRunes, false)
		if err != nil {
			return nil, err
		}
		nextStep, err := validateModelText("assessment next_step", entry.NextStep, maxAssessmentNextStepRunes, rule.requiredNextStep)
		if err != nil {
			return nil, err
		}
		owner, err := validateModelText("assessment owner", entry.Owner, maxAssessmentOwnerRunes, rule.requiredOwner)
		if err != nil {
			return nil, err
		}
		if len(entry.EvidenceIDs) == 0 {
			return nil, fmt.Errorf("overview assessment evidence is missing for %s", group)
		}
		if len(entry.EvidenceIDs) > maxAssessmentEvidence {
			return nil, fmt.Errorf("overview assessment exceeds evidence limit %d", maxAssessmentEvidence)
		}
		evidence := make([]string, 0, len(entry.EvidenceIDs))
		seen := make(map[string]bool, len(entry.EvidenceIDs))
		for _, rawID := range entry.EvidenceIDs {
			id := strings.TrimSpace(rawID)
			if !set.allowsAnyItemID(id) {
				return nil, fmt.Errorf("overview assessment evidence references unknown item")
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			evidence = append(evidence, id)
		}
		out = append(out, AssessmentEntry{
			Title:       title,
			Why:         why,
			Impact:      impact,
			NextStep:    nextStep,
			Owner:       owner,
			EvidenceIDs: evidence,
		})
	}
	return out, nil
}

// trimExcessAssessment 把判断里超出上限的条目按顺序裁到上限内后重新序列化，
// 交给 ParseModelOutput 走同一套严格校验（与布局裁剪同一思路，见 parse_failure.go）。
// 只裁「超出数量的尾部条目」，不补内容、不改字段、不放宽校验：
// 被留下的条目仍要逐项通过证据真实性、文案与结论一致性校验。
func trimExcessAssessment(raw string) (string, int, bool) {
	var output modelOutput
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&output); err != nil {
		return "", 0, false
	}
	if output.Assessment == nil {
		return "", 0, false
	}
	dropped := 0
	trimmed := func(entries []AssessmentEntry, limit int) []AssessmentEntry {
		if len(entries) <= limit {
			return entries
		}
		dropped += len(entries) - limit
		return entries[:limit]
	}
	output.Assessment.Priorities = trimmed(output.Assessment.Priorities, maxAssessmentPriorities)
	output.Assessment.Handling = trimmed(output.Assessment.Handling, maxAssessmentHandling)
	output.Assessment.Watch = trimmed(output.Assessment.Watch, maxAssessmentWatch)
	if dropped == 0 {
		return "", 0, false
	}
	encoded, err := json.Marshal(output)
	if err != nil {
		return "", 0, false
	}
	return string(encoded), dropped, true
}

// assessmentEntryIDs 返回判断里引用的全部条目 id（保持出现顺序、去重），供诊断与测试使用。
func assessmentEntryIDs(assessment *Assessment) []string {
	if assessment == nil {
		return nil
	}
	seen := make(map[string]bool)
	ids := make([]string, 0)
	appendGroup := func(entries []AssessmentEntry) {
		for _, entry := range entries {
			for _, id := range entry.EvidenceIDs {
				if seen[id] {
					continue
				}
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	appendGroup(assessment.Priorities)
	appendGroup(assessment.Handling)
	appendGroup(assessment.Watch)
	return ids
}
