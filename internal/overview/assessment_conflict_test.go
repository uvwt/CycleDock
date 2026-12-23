package overview

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/store"
)

// 这一组用例针对两类真实缺陷：
//   - 同一件事被拆成优先项 + 处理中，正文又把它拆开列一遍；
//   - 同一页一边说「清理脚本在等你放行」，一边说「它正在自主执行」。
// 全部是合成输入，不调用真实模型、不访问任何环境。

// blockedApprovalScenario 造一个「磁盘告警 + 一张卡挂着待放行且在跑 + 一个待验收」的项目。
type blockedApprovalScenario struct {
	source      store.ProjectOverviewSource
	alertCard   store.OverviewCard
	blockedCard store.OverviewCard
	reviewCard  store.OverviewCard
	alertKey    string
	approvalKey string
	blockedKey  string
	reviewKey   string
	now         time.Time
}

func newBlockedApprovalScenario() blockedApprovalScenario {
	now := time.Date(2026, 12, 22, 11, 0, 0, 0, time.UTC)

	alertCard := newCard("ongoing", "active", "存储节点磁盘巡检")
	alertCard.Health = "critical"
	alertCard.LastCheckinAt = now.Add(-40 * time.Minute)
	alertCard.UpdatedAt = now.Add(-40 * time.Minute)

	// 同一张卡：既有待人工放行的工具调用，Attempt 也还是 running。
	// 这正是页面同时说「等放行」和「正在执行」的来源。
	blockedCard := newCard("todo", "working", "清理脚本")
	blockedCard.PendingApprovals = 1
	blockedCard.CurrentAttemptStatus = StatusRunning
	blockedCard.CurrentAttemptStartedAt = now.Add(-3 * time.Minute)
	blockedCard.UpdatedAt = now.Add(-3 * time.Minute)

	reviewCard := newCard("todo", "review", "容量报表")
	reviewCard.UpdatedAt = now.Add(-20 * time.Minute)

	source := newSource(alertCard, blockedCard, reviewCard)
	return blockedApprovalScenario{
		source:      source,
		alertCard:   alertCard,
		blockedCard: blockedCard,
		reviewCard:  reviewCard,
		alertKey:    factKey("ongoing_alert", StatusCritical, alertCard.ID),
		approvalKey: factKey("pending_approval", StatusPending, blockedCard.ID),
		blockedKey:  factKey("running_attempt", StatusRunning, blockedCard.ID),
		reviewKey:   factKey("review_waiting", StatusReview, reviewCard.ID),
		now:         now,
	}
}

// conflictRaw 只改判断片段，其余字段保持结构完整：正文给一个不引用条目的文本区块，
// 这样这些用例验证的始终是判断规则本身，而不是顺带撞上布局校验。
func conflictRaw(t *testing.T, assessment string) string {
	t.Helper()
	return assessmentOutputJSON(assessment, `[{
		"component":"text_block","emphasis":"secondary","width":"full","height":"short",
		"title":"当前局势","hint":"","body":"先把判断里的事处理掉。","item_ids":[]}]`)
}

// assertAssessmentRejected 断言这次输出被冲突规则拒绝，并确认失败分类与纠正说明可用。
func assertAssessmentRejected(t *testing.T, b blockedApprovalScenario, assessment, wantMessage string) {
	t.Helper()
	_, err := ParseModelOutput(conflictRaw(t, assessment), b.source, BuildFacts(b.source))
	if err == nil {
		t.Fatalf("自相矛盾的判断应被拒绝，实际通过")
	}
	if !strings.Contains(err.Error(), wantMessage) {
		t.Fatalf("拒绝原因应指出具体冲突：%v", err)
	}
	kind := ClassifyParseFailure(err)
	if kind != ParseFailureAssessmentConflict {
		t.Fatalf("失败分类 = %q，期望 %q", kind, ParseFailureAssessmentConflict)
	}
	reason := RetryReasonAfterRejection(err)
	if reason != ParseFailureAssessmentConflict {
		t.Fatalf("重试原因 = %q，期望 %q", reason, ParseFailureAssessmentConflict)
	}
	instruction := OverviewRetryInstructionFor(reason)
	if instruction == "" {
		t.Fatalf("冲突拒绝必须带一次纠正说明")
	}
	// 纠正说明是固定文案：不回显任何条目 id 或模型正文。
	for _, leaked := range []string{b.alertKey, b.approvalKey, b.blockedKey, b.reviewKey} {
		if strings.Contains(instruction, leaked) {
			t.Fatalf("纠正说明不得回显条目 id: %s", leaked)
		}
	}
}

// TestAssessmentRejectsSameCauseSplitAcrossEntries 是用户实际看到的那一版首屏：
// 告警与放行合成一件事写成优先项，同一张卡的处理中又单列一条。
func TestAssessmentRejectsSameCauseSplitAcrossEntries(t *testing.T) {
	b := newBlockedApprovalScenario()
	assessment := fmt.Sprintf(`{
		"verdict": "action_needed",
		"headline": "先确认磁盘告警，再放行清理脚本的 1 个工具调用。",
		"priorities": [{
			"title": "磁盘占用 92%% 卡住了清理脚本",
			"why": "磁盘巡检异常还没确认；清理脚本有一个工具调用正等人工放行。",
			"next_step": "先确认磁盘告警，再放行清理脚本。",
			"evidence_ids": ["%s", "%s"]
		}],
		"handling": [{
			"title": "清理脚本正在自主运行",
			"owner": "后台执行中",
			"next_step": "等这一轮跑完看结果",
				"evidence_ids": ["%s"]
		}]
	}`, b.alertKey, b.approvalKey, b.blockedKey)
	assertAssessmentRejected(t, b, assessment, "the same card is split into more than one entry")
}

// TestAssessmentRejectsHandlingOfBlockedApproval 拦住「把等你放行的事说成已有人处理」。
func TestAssessmentRejectsHandlingOfBlockedApproval(t *testing.T) {
	b := newBlockedApprovalScenario()
	assessment := fmt.Sprintf(`{
		"verdict": "action_needed",
		"headline": "先确认磁盘告警。",
		"priorities": [{
			"title": "磁盘告警还没确认",
			"next_step": "先确认磁盘告警。",
			"evidence_ids": ["%s"]
		}],
		"handling": [{
			"title": "清理脚本已经有人盯着",
			"owner": "巡检脚本会自己继续",
			"next_step": "不用你管",
			"evidence_ids": ["%s"]
		}]
	}`, b.alertKey, b.approvalKey)
	assertAssessmentRejected(t, b, assessment, "a handled item still waits for the user's release")
}

// TestAssessmentRejectsUnfoundedReleaseAdvice 拦住没有待放行条目却建议放行。
func TestAssessmentRejectsUnfoundedReleaseAdvice(t *testing.T) {
	b := newBlockedApprovalScenario()
	assessment := fmt.Sprintf(`{
		"verdict": "action_needed",
		"headline": "先确认磁盘告警。",
		"priorities": [{
			"title": "磁盘告警还没确认",
			"next_step": "确认后直接放行清理脚本。",
			"evidence_ids": ["%s"]
		}]
	}`, b.alertKey)
	assertAssessmentRejected(t, b, assessment, "release advice has no pending approval in evidence")
}

// TestAssessmentRejectsBlockedRunClaimedExecuted 拦住把停在放行的执行说成已经跑完。
func TestAssessmentRejectsBlockedRunClaimedExecuted(t *testing.T) {
	b := newBlockedApprovalScenario()
	assessment := fmt.Sprintf(`{
		"verdict": "action_needed",
		"headline": "清理脚本已执行，确认结果即可。",
		"priorities": [{
			"title": "清理脚本已执行完毕",
			"why": "执行完成，只差收尾。",
			"next_step": "确认结果。",
			"evidence_ids": ["%s", "%s"]
		}]
	}`, b.approvalKey, b.blockedKey)
	assertAssessmentRejected(t, b, assessment, "a blocked run is described as already executed")
}

// TestAssessmentAcceptsStagedBlockedRun 反过来保护「确实分阶段时讲清楚」：
// 同一张卡先跑一半、下一条命令等放行，只要把阶段说明白就接受。
func TestAssessmentAcceptsStagedBlockedRun(t *testing.T) {
	b := newBlockedApprovalScenario()
	assessment := fmt.Sprintf(`{
		"verdict": "action_needed",
		"headline": "先确认磁盘告警，再放行清理脚本的 1 个工具调用。",
		"priorities": [{
			"title": "清理脚本停在放行前",
			"why": "已执行的前半段没有问题，最后一条设备命令在等你放行。",
			"impact": "不确认会一直停在放行前。",
			"next_step": "先确认磁盘告警，再放行这条命令。",
			"evidence_ids": ["%s", "%s"]
		}],
		"watch": [{
			"title": "容量报表等你验收",
			"why": "报表已经跑完，验收后才会归档。",
			"evidence_ids": ["%s"]
		}]
	}`, b.alertKey, b.approvalKey, b.reviewKey)
	stored, err := ParseModelOutput(conflictRaw(t, assessment), b.source, BuildFacts(b.source))
	if err != nil {
		t.Fatalf("分阶段说明应被接受: %v", err)
	}
	if stored.Assessment == nil || len(stored.Assessment.Priorities) != 1 {
		t.Fatalf("接受后应保留判断: %+v", stored.Assessment)
	}
}

// TestFactsMarkBlockedRunAsWaitingApproval 是展示层真正成因的回归：
// 同一张卡挂着待放行时，运行态事实与条目都不能再写「正在执行」。
func TestFactsMarkBlockedRunAsWaitingApproval(t *testing.T) {
	b := newBlockedApprovalScenario()
	var pending Fact
	for _, fact := range BuildFacts(b.source) {
		if fact.Key == b.approvalKey {
			pending = fact
		}
	}
	if !pending.WaitsApproval {
		t.Fatalf("待放行事实应标记为停在放行前: %+v", pending)
	}
	if strings.Contains(pending.Detail, "正在执行") {
		t.Fatalf("待放行事实不应说正在执行: %s", pending.Detail)
	}
	var running Fact
	for _, fact := range BuildRunningFacts(b.source) {
		if fact.Key == b.blockedKey {
			running = fact
		}
	}
	if !running.WaitsApproval || running.Detail != WaitsApprovalDetail {
		t.Fatalf("停在放行的运行态事实应使用统一措辞: %+v", running)
	}

	items, _, _ := buildRenderContent(b.source, BuildFacts(b.source), buildCandidateSet(b.source, BuildFacts(b.source)), store.ProjectOverviewSnapshot{}, false)
	blocked, ok := items[b.blockedKey]
	if !ok {
		t.Fatalf("运行态条目应存在")
	}
	if !blocked.WaitsForApproval || blocked.Detail != WaitsApprovalDetail {
		t.Fatalf("运行态条目必须显示「停在放行」而不是正在执行: %+v", blocked)
	}
	if blocked.ExecutionStatus != StatusRunning {
		t.Fatalf("真实 Attempt 状态仍应保留: %+v", blocked)
	}
	// 模型输入也带同一标记，提示词才有依据要求「不要把阶段写成已执行」。
	input := BuildModelInput(b.source, BuildFacts(b.source), Stored{}, b.now)
	raw := mustJSON(t, input)
	if !strings.Contains(raw, `"waits_for_approval":true`) {
		t.Fatalf("模型输入应带 waits_for_approval 标记")
	}
	if strings.Contains(raw, "正在执行，可以点开查看进度") {
		t.Fatalf("模型输入不应再把停在放行的执行描述成正在执行")
	}
}

// TestRenderDoesNotRepeatCoveredItemsKeepsIndependentOnes 验证展示链路的去重：
// 已归入判断的事项不再作为待办重复列出，独立的紧急事项一条都不能少。
func TestRenderDoesNotRepeatCoveredItemsKeepsIndependentOnes(t *testing.T) {
	b := newBlockedApprovalScenario()
	// 一张独立告警卡：不参与判断，必须继续出现在正文里。
	independent := newCard("ongoing", "active", "证书过期巡检")
	independent.Health = "critical"
	independent.LastCheckinAt = b.now.Add(-10 * time.Minute)
	independent.UpdatedAt = b.now.Add(-10 * time.Minute)
	source := newSource(b.alertCard, b.blockedCard, b.reviewCard, independent)

	independentKey := factKey("ongoing_alert", StatusCritical, independent.ID)
	stored := Stored{
		Summary: "磁盘告警卡着清理脚本。",
		Intro:   "先确认磁盘告警。",
		Assessment: &Assessment{
			Verdict:  VerdictActionNeeded,
			Headline: "先确认磁盘告警，再放行清理脚本的 1 个工具调用。",
			Priorities: []AssessmentEntry{{
				Title:       "磁盘告警卡住清理脚本",
				Why:         "巡检异常未确认，清理脚本的工具调用在等你放行。",
				NextStep:    "先确认磁盘告警，再放行这条命令。",
				EvidenceIDs: []string{b.alertKey, b.approvalKey},
			}},
		},
		Sections: []LayoutSection{{
			Component: ComponentAttentionList,
			Emphasis:  EmphasisPrimary,
			Width:     WidthFull,
			Height:    HeightNormal,
			Title:     "先处理",
			ItemIDs:   []string{b.alertKey, b.approvalKey, independentKey},
		}},
	}
	snapshot := assessmentSnapshot(t, source, stored, b.now.Add(-2*time.Minute))
	view := Render(source, snapshot, true, b.now)

	covered := assessmentCoverage(view.Assessment)
	if !covered[b.alertKey] || !covered[b.approvalKey] {
		t.Fatalf("优先项证据应计入已归入判断: %v", covered)
	}
	bodyKeys := map[string]bool{}
	for _, section := range view.Layout.Sections {
		for _, item := range section.Items {
			bodyKeys[item.Key] = true
			if covered[item.Key] {
				t.Fatalf("已归入判断的事项 %q 不应在正文区块「%s」重复展示", item.Key, section.Title)
			}
		}
	}
	if !bodyKeys[independentKey] {
		t.Fatalf("独立告警事项必须继续出现在正文里: %v", sectionTitles(view))
	}
	// 判断里的证据仍可追溯到原卡：去重只去掉重复的待办列表，不摘掉证据入口。
	evidence := view.Assessment.Priorities[0].Evidence
	if len(evidence) != 2 || evidence[0].CardID != b.alertCard.ID.String() || evidence[1].CardID != b.blockedCard.ID.String() {
		t.Fatalf("证据应仍然指向原卡: %+v", evidence)
	}
	if !evidence[1].WaitsForApproval {
		t.Fatalf("待放行证据应带「停在放行」标记: %+v", evidence[1])
	}
	// 未进正文、也未归入判断的待验收事项，仍收在可追溯区块里。
	trace := sectionByComponent(view, ComponentTimeline)
	if len(trace) != 1 || len(trace[0].Items) == 0 {
		t.Fatalf("独立事项应保留在可追溯区块: %+v", sectionTitles(view))
	}
	traceKeys := map[string]bool{}
	for _, item := range trace[0].Items {
		traceKeys[item.Key] = true
		if !strings.Contains(item.Detail, WaitsApprovalDetail) && item.WaitsForApproval {
			t.Fatalf("停在放行的条目应使用统一措辞: %+v", item)
		}
	}
	if !traceKeys[b.reviewKey] {
		t.Fatalf("待验收事项应出现在可追溯区块: %v", traceKeys)
	}
	// 停在放行的运行态事项没有被判断引用，它就是独立事项：必须继续出现，
	// 并且只能写「停在放行」，不能再写「正在执行」。
	if !traceKeys[b.blockedKey] {
		t.Fatalf("未被判断引用的运行态事项应保留在可追溯区块: %v", traceKeys)
	}
	for _, item := range trace[0].Items {
		if item.Key != b.blockedKey {
			continue
		}
		if !item.WaitsForApproval || item.Detail != WaitsApprovalDetail {
			t.Fatalf("停在放行的运行态事项应显示「停在放行」: %+v", item)
		}
	}
}

// TestRenderAllClearDoesNotNag 验证没有急事时不催人：没有优先项，判断里的事项也不在正文重复。
func TestRenderAllClearDoesNotNag(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	reviewCard := newCard("todo", "review", "文档站构建日志整理")
	reviewCard.UpdatedAt = now.Add(-2 * time.Hour)
	healthy := newCard("ongoing", "active", "每小时代理检查")
	healthy.Health = "healthy"
	healthy.LastCheckinAt = now.Add(-5 * time.Minute)
	healthy.UpdatedAt = now.Add(-5 * time.Minute)
	source := newSource(reviewCard, healthy)

	reviewKey := factKey("review_waiting", StatusReview, reviewCard.ID)
	if _, err := ParseModelOutput(conflictRaw(t, fmt.Sprintf(`{
		"verdict": "all_clear",
		"headline": "今天没有需要你出手的事，文档站构建日志还在整理。",
		"watch": [{
			"title": "文档站构建日志整理还没收尾",
			"why": "整理完才会归档，不影响其他进度。",
			"evidence_ids": ["%s"]
		}]
	}`, reviewKey)), source, BuildFacts(source)); err != nil {
		t.Fatalf("无急事的判断应被接受: %v", err)
	}
	stored := Stored{
		Summary: "今天没有需要你出手的事。",
		Intro:   "例行任务都正常。",
		Assessment: &Assessment{
			Verdict:  VerdictAllClear,
			Headline: "今天没有需要你出手的事，文档站构建日志还在整理。",
			Watch: []AssessmentEntry{{
				Title:       "文档站构建日志整理还没收尾",
				Why:         "整理完才会归档，不影响其他进度。",
				EvidenceIDs: []string{reviewKey},
			}},
		},
	}
	snapshot := assessmentSnapshot(t, source, stored, now.Add(-5*time.Minute))
	view := Render(source, snapshot, true, now)
	if view.Assessment == nil || view.Assessment.Verdict != VerdictAllClear {
		t.Fatalf("应带出 all_clear 判断: %+v", view.Assessment)
	}
	if len(view.Assessment.Priorities) != 0 {
		t.Fatalf("没有急事时不应列出优先项: %+v", view.Assessment.Priorities)
	}
	covered := assessmentCoverage(view.Assessment)
	for _, section := range view.Layout.Sections {
		if section.Component == ComponentAttentionList {
			t.Fatalf("无急事时不应出现「先处理」列表: %+v", sectionTitles(view))
		}
		for _, item := range section.Items {
			if covered[item.Key] {
				t.Fatalf("已归入判断的事项 %q 不应在正文重复展示", item.Key)
			}
		}
	}
	// 待验收事项仍能作为「值得留意」的证据追溯到原卡，只是不再被当成催办。
	if len(view.Assessment.Watch) != 1 || len(view.Assessment.Watch[0].Evidence) != 1 {
		t.Fatalf("值得留意的事项应保留可追溯证据: %+v", view.Assessment.Watch)
	}
}

// TestAssessmentConflictRejectionIsRepeatable 保留冲突输入的回归：同一份输入重复解析，
// 每次都稳定被拒绝，不会时松时紧。
func TestAssessmentConflictRejectionIsRepeatable(t *testing.T) {
	b := newBlockedApprovalScenario()
	assessment := fmt.Sprintf(`{
		"verdict": "action_needed",
		"headline": "先确认磁盘告警，再放行清理脚本。",
		"priorities": [{
			"title": "磁盘告警还没确认",
			"next_step": "先确认磁盘告警。",
			"evidence_ids": ["%s", "%s"]
		}],
		"handling": [{
			"title": "清理脚本正在自主运行",
			"owner": "后台执行中",
			"next_step": "等跑完",
			"evidence_ids": ["%s"]
		}]
	}`, b.alertKey, b.approvalKey, b.blockedKey)
	raw := conflictRaw(t, assessment)
	for attempt := 0; attempt < 3; attempt++ {
		if _, err := ParseModelOutput(raw, b.source, BuildFacts(b.source)); err == nil {
			t.Fatalf("第 %d 次解析不应通过", attempt+1)
		} else if ClassifyParseFailure(err) != ParseFailureAssessmentConflict {
			t.Fatalf("第 %d 次解析分类 = %q", attempt+1, ClassifyParseFailure(err))
		}
	}
	_ = uuid.Nil
}
