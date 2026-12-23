package overview

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/store"
)

// assessmentScenarioSource 构造一组覆盖五类判断素材的合成事实：
// 异常巡检卡（critical）、等待人工放行的工具调用、待验收任务、健康巡检、运行中任务与有新回复的讨论。
type assessmentScenario struct {
	source         store.ProjectOverviewSource
	alertCard      store.OverviewCard
	approvalCard   store.OverviewCard
	reviewCard     store.OverviewCard
	healthyCard    store.OverviewCard
	runningCard    store.OverviewCard
	discussionCard store.OverviewCard
	alertKey       string
	approvalKey    string
	reviewKey      string
	routineKey     string
	runningKey     string
	messageKey     string
}

func newAssessmentScenario() assessmentScenario {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	alertCard := newCard("ongoing", "active", "证书过期巡检")
	alertCard.Health = "critical"
	alertCard.LastCheckinAt = now.Add(-30 * time.Minute)

	approvalCard := newCard("todo", "working", "生产发布脚本")
	approvalCard.PendingApprovals = 2

	reviewCard := newCard("todo", "review", "移动端底部导航")

	healthyCard := newCard("ongoing", "active", "每小时健康备份")
	healthyCard.Health = "healthy"
	healthyCard.LastCheckinAt = now.Add(-15 * time.Minute)

	runningCard := newCard("todo", "working", "文档站构建")
	runningCard.CurrentAttemptStatus = "running"
	runningCard.CurrentAttemptStartedAt = now.Add(-12 * time.Minute)

	discussionCard := newCard("discussion", "active", "发布窗口讨论")
	discussionCard.Messages = []store.OverviewMessage{{
		EventID:    uuid.New(),
		Sequence:   7,
		AuthorKind: "human",
		Content:    "发布窗口我还没确认，等运维回复。",
		CreatedAt:  now.Add(-20 * time.Minute),
	}}

	source := newSource(alertCard, approvalCard, reviewCard, healthyCard, runningCard, discussionCard)
	return assessmentScenario{
		source:         source,
		alertCard:      alertCard,
		approvalCard:   approvalCard,
		reviewCard:     reviewCard,
		healthyCard:    healthyCard,
		runningCard:    runningCard,
		discussionCard: discussionCard,
		alertKey:       factKey("ongoing_alert", StatusCritical, alertCard.ID),
		approvalKey:    factKey("pending_approval", StatusPending, approvalCard.ID),
		reviewKey:      factKey("review_waiting", StatusReview, reviewCard.ID),
		routineKey:     idPrefixRoutine + healthyCard.ID.String(),
		runningKey:     factKey("running_attempt", StatusRunning, runningCard.ID),
		messageKey:     idPrefixMessage + discussionCard.ID.String(),
	}
}

// assessmentStoredLayout 把载荷写成当前布局对象格式（含判断），模拟落库后重读。
func assessmentStoredLayout(t *testing.T, stored Stored) string {
	t.Helper()
	return mustJSON(t, StoredLayout{
		Version:    LayoutVersion,
		Theme:      "test-theme",
		Intro:      stored.Intro,
		Sections:   stored.Sections,
		Aside:      stored.Aside,
		Assessment: stored.Assessment,
	})
}

func assessmentSnapshot(t *testing.T, source store.ProjectOverviewSource, stored Stored, generatedAt time.Time) store.ProjectOverviewSnapshot {
	t.Helper()
	fingerprint := FingerprintSource(source)
	return store.ProjectOverviewSnapshot{
		Exists:              true,
		ComputedFingerprint: fingerprint,
		AttemptFingerprint:  fingerprint,
		Summary:             stored.Summary,
		ItemsJSON:           mustJSON(t, stored.Items),
		RoutineJSON:         mustJSON(t, stored.RoutineNotes),
		LayoutJSON:          assessmentStoredLayout(t, stored),
		GeneratedAt:         generatedAt,
	}
}

// assessmentOutputJSON 写一份结构完整、结论与证据都自洽的模型输出；assessment 片段由调用方替换以测试拒绝分支。
func assessmentOutputJSON(assessment string, sections string) string {
	if sections == "" {
		sections = `[]`
	}
	return fmt.Sprintf(`{
		"summary": "证书巡检异常卡着发布，另有 2 个工具调用等你放行。",
		"intro": "先处理证书巡检异常。",
		"assessment": %s,
		"items": [],
		"sections": %s,
		"routine_notes": []
	}`, assessment, sections)
}

func TestParseModelOutputAcceptsAssessmentAndPreservesEvidenceTruth(t *testing.T) {
	scenario := newAssessmentScenario()
	facts := BuildFacts(scenario.source)
	now := time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC)
	_ = now

	raw := fmt.Sprintf(`{
		"summary": "证书巡检异常卡着发布，另有 2 个待放行工具调用。",
		"intro": "先处理证书巡检异常，再放行发布脚本。",
		"assessment": {
			"verdict": "action_needed",
			"headline": "需要你先处理证书巡检异常，然后放行发布脚本的 2 个工具调用。",
			"priorities": [
				{
					"title": "证书到期导致巡检异常",
					"why": "最近一次巡检为异常且尚未确认，发布脚本同时在等放行。",
					"impact": "继续拖延会让发布验证无法收口。",
					"next_step": "先确认证书巡检异常，再决定是否放行发布脚本。",
					"evidence_ids": ["%s", "%s"]
				}
			],
			"handling": [
				{
					"title": "文档站构建进行中",
					"owner": "当前执行正在运行，已持续 12 分钟",
					"next_step": "等这一轮构建结束再看结果",
					"evidence_ids": ["%s"]
				}
			],
			"watch": [
				{
					"title": "发布窗口还没确认",
					"why": "讨论里说在等运维回复。",
					"evidence_ids": ["%s", "%s"]
				}
			]
		},
		"items": [],
		"sections": [
			{
				"component": "attention_list",
				"emphasis": "primary",
				"width": "full",
				"height": "normal",
				"title": "先处理",
				"item_ids": ["%s"]
			}
		],
		"routine_notes": []
	}`,
		scenario.alertKey, scenario.approvalKey,
		scenario.runningKey,
		scenario.messageKey, scenario.reviewKey,
		scenario.approvalKey,
	)

	stored, err := ParseModelOutput(raw, scenario.source, facts)
	if err != nil {
		t.Fatalf("合法判断应被接受: %v", err)
	}
	if stored.Assessment == nil {
		t.Fatalf("模型给出判断时应保留")
	}
	if stored.Assessment.Verdict != VerdictActionNeeded {
		t.Fatalf("verdict 被改写: %q", stored.Assessment.Verdict)
	}
	if len(stored.Assessment.Priorities) != 1 || len(stored.Assessment.Handling) != 1 || len(stored.Assessment.Watch) != 1 {
		t.Fatalf("条目数量不符: %+v", stored.Assessment)
	}
	if got := stored.Assessment.Priorities[0].EvidenceIDs; len(got) != 2 || got[0] != scenario.alertKey {
		t.Fatalf("证据顺序应保持输入顺序: %v", got)
	}
	// 重读持久化布局后判断字段仍在，且证据不依赖模型改写状态。
	decoded := DecodeStoredLayout(assessmentStoredLayout(t, stored))
	if decoded.Assessment == nil || decoded.Assessment.Headline == "" {
		t.Fatalf("落库布局应保留判断")
	}
}

func TestParseModelOutputRejectsAssessmentContradictionsAndFakeEvidence(t *testing.T) {
	scenario := newAssessmentScenario()
	facts := BuildFacts(scenario.source)

	cases := []struct {
		name         string
		assessment   string
		wantKind     string
		wantRetry    bool
		wantRetryMsg string
	}{
		{
			name: "blocking facts cannot be all_clear",
			assessment: fmt.Sprintf(`{"verdict":"all_clear","headline":"暂时没事。",
				"watch":[{"title":"证书巡检","evidence_ids":["%s"]}]}`, scenario.alertKey),
			wantKind:  ParseFailureAssessmentVerdict,
			wantRetry: true,
		},
		{
			name: "critical alert cannot be watch",
			assessment: fmt.Sprintf(`{"verdict":"watch","headline":"稍微留意证书巡检。",
				"watch":[{"title":"证书巡检","evidence_ids":["%s"]}]}`, scenario.alertKey),
			wantKind:  ParseFailureAssessmentVerdict,
			wantRetry: true,
		},
		{
			name:       "action_needed needs priorities",
			assessment: `{"verdict":"action_needed","headline":"需要你处理。"}`,
			wantKind:   ParseFailureAssessmentVerdict,
			wantRetry:  true,
		},
		{
			name: "watch cannot carry priorities",
			assessment: fmt.Sprintf(`{"verdict":"watch","headline":"盯着点。",
				"priorities":[{"title":"证书巡检","next_step":"看看","evidence_ids":["%s"]}]}`, scenario.alertKey),
			wantKind:  ParseFailureAssessmentVerdict,
			wantRetry: true,
		},
		{
			name:       "insufficient_info needs limits",
			assessment: `{"verdict":"insufficient_info","headline":"信息不足。"}`,
			wantKind:   ParseFailureAssessmentVerdict,
			wantRetry:  true,
		},
		{
			name: "fabricated evidence id",
			assessment: fmt.Sprintf(`{"verdict":"action_needed","headline":"先处理证书巡检。",
				"priorities":[{"title":"证书巡检","next_step":"去确认","evidence_ids":["%s","made-up-id"]}]}`, scenario.alertKey),
			wantKind:  ParseFailureAssessmentEvidence,
			wantRetry: true,
		},
		{
			name: "priority without evidence",
			assessment: `{"verdict":"action_needed","headline":"先处理证书巡检。",
				"priorities":[{"title":"证书巡检","next_step":"去确认","evidence_ids":[]}]}`,
			wantKind:  ParseFailureAssessmentEvidence,
			wantRetry: true,
		},
		{
			name: "unsafe markup in headline",
			assessment: fmt.Sprintf(`{"verdict":"action_needed","headline":"<script>x</script>",
				"priorities":[{"title":"证书巡检","next_step":"去确认","evidence_ids":["%s"]}]}`, scenario.alertKey),
			wantKind:  ParseFailureAssessmentInvalid,
			wantRetry: false,
		},
		{
			name:       "unknown verdict value",
			assessment: `{"verdict":"urgent","headline":"快看。"}`,
			wantKind:   ParseFailureAssessmentVerdict,
			wantRetry:  true,
		},
		{
			name: "too many priorities",
			assessment: fmt.Sprintf(`{"verdict":"action_needed","headline":"先处理。",
				"priorities":[
					{"title":"a","next_step":"n","evidence_ids":["%s"]},
					{"title":"b","next_step":"n","evidence_ids":["%s"]},
					{"title":"c","next_step":"n","evidence_ids":["%s"]},
					{"title":"d","next_step":"n","evidence_ids":["%s"]}
				]}`, scenario.alertKey, scenario.approvalKey, scenario.reviewKey, scenario.messageKey),
			wantKind:  ParseFailureAssessmentLimit,
			wantRetry: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := assessmentOutputJSON(tc.assessment, "")
			_, err := ParseModelOutput(raw, scenario.source, facts)
			if err == nil {
				t.Fatalf("应当被拒绝")
			}
			if got := ClassifyParseFailure(err); got != tc.wantKind {
				t.Fatalf("失败分类 = %q，期望 %q（err=%v）", got, tc.wantKind, err)
			}
			reason := RetryReasonAfterRejection(err)
			if tc.wantRetry && reason == "" {
				t.Fatalf("应允许一次纠正重试")
			}
			if !tc.wantRetry && reason != "" {
				t.Fatalf("不应重试，得到 %q", reason)
			}
			instruction := OverviewRetryInstructionFor(reason)
			if tc.wantRetry && instruction == "" {
				t.Fatalf("可重试原因必须有纠正说明")
			}
			if strings.Contains(instruction, scenario.alertKey) || strings.Contains(instruction, "made-up-id") {
				t.Fatalf("纠正说明不得回显模型给出的 id")
			}
		})
	}
}

func TestFlexibleParseTrimsExcessAssessmentEntries(t *testing.T) {
	scenario := newAssessmentScenario()
	facts := BuildFacts(scenario.source)
	// 四条优先项各引用一件不同的事实：这里要验证的是「超上限能被确定性裁剪」，
	// 不是同一张卡被拆成多条（那属于判断自相矛盾，另有拦法）。
	evidence := scenario.alertKey
	raw := assessmentOutputJSON(fmt.Sprintf(`{
		"verdict": "action_needed",
		"headline": "四件事按顺序处理。",
		"priorities": [
			{"title":"a","next_step":"n","evidence_ids":["%s"]},
			{"title":"b","next_step":"n","evidence_ids":["%s"]},
			{"title":"c","next_step":"n","evidence_ids":["%s"]},
			{"title":"d","next_step":"n","evidence_ids":["%s"]}
		]
	}`, scenario.alertKey, scenario.approvalKey, scenario.reviewKey, scenario.runningKey), fmt.Sprintf(`[{
		"component":"attention_list","emphasis":"primary","width":"full","height":"normal",
		"title":"先处理","item_ids":["%s"]}]`, evidence))

	stored, recovery, err := ParseModelOutputFlexible(raw, scenario.source, facts)
	if err != nil {
		t.Fatalf("超上限判断应被确定性裁剪后接受: %v", err)
	}
	if stored.Assessment == nil || len(stored.Assessment.Priorities) != maxAssessmentPriorities {
		t.Fatalf("priorities 应裁到 %d 条: %+v", maxAssessmentPriorities, stored.Assessment)
	}
	if recovery.Kind != ParseRecoveryAssessmentTrimmed || recovery.DroppedAssessment != 1 {
		t.Fatalf("应记录判断裁剪降级: %+v", recovery)
	}
	if !recovery.Recovered() {
		t.Fatalf("裁剪降级应被标记为 recovered")
	}
}

func TestAssessmentEvidenceMustStayWithinCandidates(t *testing.T) {
	scenario := newAssessmentScenario()
	facts := BuildFacts(scenario.source)
	set := buildCandidateSet(scenario.source, facts)
	// 巡检、例行与运行中条目都是真实候选，可以作为证据引用（不是只能引用 attention）。
	for _, id := range []string{scenario.routineKey, scenario.runningKey, scenario.messageKey, scenario.alertKey} {
		if !set.allowsAnyItemID(id) {
			t.Fatalf("真实候选 %q 应允许作为证据", id)
		}
	}
	if set.allowsAnyItemID("checkin:" + uuid.NewString()) {
		t.Fatalf("不存在的条目不得作为证据")
	}
}

func TestRenderCuratedBodyKeepsUnplacedFactsTraceable(t *testing.T) {
	scenario := newAssessmentScenario()
	now := time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC)
	stored := Stored{
		Summary: "证书巡检异常卡着发布，2 个工具调用等你放行。",
		Intro:   "先处理证书巡检异常。",
		Assessment: &Assessment{
			Verdict:  VerdictActionNeeded,
			Headline: "需要你先处理证书巡检异常，再放行发布脚本。",
			Priorities: []AssessmentEntry{{
				Title:       "证书到期导致巡检异常并卡住发布",
				Why:         "证书巡检异常尚未确认，发布脚本正在等放行。",
				Impact:      "继续拖延会让发布验证无法收口。",
				NextStep:    "先确认证书巡检异常，再决定是否放行发布脚本。",
				EvidenceIDs: []string{scenario.alertKey, scenario.approvalKey},
			}},
			Handling: []AssessmentEntry{{
				Title:       "文档站构建进行中",
				Owner:       "当前执行运行中，已持续 12 分钟",
				NextStep:    "等这一轮构建结束看结果",
				EvidenceIDs: []string{scenario.runningKey},
			}},
		},
		Sections: []LayoutSection{{
			Component: ComponentAttentionList,
			Emphasis:  EmphasisPrimary,
			Width:     WidthFull,
			Height:    HeightNormal,
			Title:     "先处理",
			ItemIDs:   []string{scenario.alertKey},
		}},
	}
	snapshot := assessmentSnapshot(t, scenario.source, stored, now.Add(-5*time.Minute))
	view := Render(scenario.source, snapshot, true, now)
	if view.State != StateReady {
		t.Fatalf("快照应与当前事实匹配，得到状态 %q", view.State)
	}
	if view.Assessment == nil {
		t.Fatalf("渲染应带出判断")
	}
	if view.Assessment.Verdict != VerdictActionNeeded || len(view.Assessment.Priorities) != 1 {
		t.Fatalf("判断内容不符: %+v", view.Assessment)
	}
	evidence := view.Assessment.Priorities[0].Evidence
	if len(evidence) != 2 || evidence[0].CardID != scenario.alertCard.ID.String() || evidence[0].Status != StatusCritical {
		t.Fatalf("证据应由当前真实条目解析: %+v", evidence)
	}
	if evidence[1].Category != CategoryApproval || evidence[1].Title == "" {
		t.Fatalf("待放行证据应带真实状态与标题: %+v", evidence[1])
	}

	// 正文只保留 AI 选中的区块：不再按类别逐块补齐，例行健康卡与健康巡检都不出现。
	components := make([]string, 0, len(view.Layout.Sections))
	for _, section := range view.Layout.Sections {
		components = append(components, section.Component)
	}
	if len(sectionByComponent(view, ComponentRoutineList)) != 0 || len(sectionByComponent(view, ComponentCheckinBoard)) != 0 {
		t.Fatalf("健康巡检与例行卡不应逐块铺到首屏: %v", components)
	}
	if len(sectionByComponent(view, ComponentStatStrip)) != 1 {
		t.Fatalf("实时计数条应保留: %v", components)
	}

	// 没进正文、也没归入判断的独立事项仍可追溯，并合并进一个紧凑区块。
	trace := sectionByComponent(view, ComponentTimeline)
	if len(trace) != 1 || trace[0].Emphasis != EmphasisCompact || len(trace[0].Items) == 0 {
		t.Fatalf("应有且仅有一个紧凑的可追溯区块: %+v", trace)
	}
	keys := map[string]bool{}
	for _, item := range trace[0].Items {
		keys[item.Key] = true
	}
	for _, want := range []string{scenario.reviewKey, scenario.messageKey} {
		if !keys[want] {
			t.Fatalf("未进入正文的真实事项 %q 应保留在可追溯区块: %v", want, keys)
		}
	}
	if keys[scenario.routineKey] {
		t.Fatalf("例行健康巡检不应进入可追溯区块")
	}
	// 已经归入判断的事项（优先项与处理中）不再作为同一条待办重复展示：
	// 上面已经讲清楚，原卡入口留在证据胶囊上。
	covered := assessmentCoverage(view.Assessment)
	for _, key := range []string{scenario.alertKey, scenario.approvalKey, scenario.runningKey} {
		if !covered[key] {
			t.Fatalf("事项 %q 应归入判断", key)
		}
		if keys[key] {
			t.Fatalf("已归入判断的事项 %q 不应在可追溯区块重复列出", key)
		}
	}
}

// 判断只收走它用证据讲清的那几件事：同一张卡上的其他紧急事项、以及与它无关的独立紧急项
// 必须照常出现在可追溯区块里，不能被去重吞掉。
func TestRenderKeepsIndependentUrgentFactsOutsideJudgement(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC)

	certCard := newCard("ongoing", "active", "证书过期巡检")
	certCard.Health = "critical"
	certCard.LastCheckinAt = now.Add(-30 * time.Minute)

	publishCard := newCard("todo", "working", "生产发布脚本")
	publishCard.PendingApprovals = 2

	diskCard := newCard("ongoing", "active", "存储节点磁盘告警")
	diskCard.Health = "critical"
	diskCard.LastCheckinAt = now.Add(-10 * time.Minute)

	source := newSource(certCard, publishCard, diskCard)
	alertKey := factKey("ongoing_alert", StatusCritical, certCard.ID)
	approvalKey := factKey("pending_approval", StatusPending, publishCard.ID)
	diskKey := factKey("ongoing_alert", StatusCritical, diskCard.ID)

	stored := Stored{
		Summary: "证书异常卡着发布，另有磁盘告警未确认。",
		Assessment: &Assessment{
			Verdict:  VerdictActionNeeded,
			Headline: "先确认证书异常，再放行发布脚本。",
			Priorities: []AssessmentEntry{{
				Title:       "证书到期导致巡检异常并卡住发布",
				Why:         "证书巡检异常尚未确认，发布脚本有 2 个工具调用在等放行。",
				Impact:      "不推进则发布验证无法收口。",
				NextStep:    "先确认证书巡检异常，再放行发布脚本。",
				EvidenceIDs: []string{alertKey, approvalKey},
			}},
		},
		Sections: []LayoutSection{{
			Component: ComponentAttentionList,
			Emphasis:  EmphasisPrimary,
			Width:     WidthFull,
			Height:    HeightNormal,
			Title:     "先处理",
			ItemIDs:   []string{alertKey, diskKey},
		}},
	}
	snapshot := assessmentSnapshot(t, source, stored, now.Add(-5*time.Minute))
	view := Render(source, snapshot, true, now)
	if view.State != StateReady || view.Assessment == nil {
		t.Fatalf("渲染应就绪并带出判断，状态 %q", view.State)
	}
	covered := assessmentCoverage(view.Assessment)

	// 判断引用的两条归入判断；独立磁盘告警与同卡告警都不算归入。
	for _, key := range []string{alertKey, approvalKey} {
		if !covered[key] {
			t.Fatalf("事项 %q 应归入判断", key)
		}
	}
	if covered[diskKey] {
		t.Fatalf("独立紧急事项 %q 不应被判断覆盖", diskKey)
	}

	// 正文里只剩独立事项，且一条都不少。
	var bodyKeys []string
	for _, section := range view.Layout.Sections {
		for _, item := range section.Items {
			bodyKeys = append(bodyKeys, item.Key)
			if covered[item.Key] {
				t.Fatalf("已归入判断的事项 %q 仍在正文重复展示", item.Key)
			}
		}
	}
	found := map[string]bool{}
	for _, key := range bodyKeys {
		found[key] = true
	}
	if !found[diskKey] {
		t.Fatalf("独立紧急事项应留在正文可追溯区块: %v", bodyKeys)
	}
	if found[alertKey] || found[approvalKey] {
		t.Fatalf("已归入判断的事项不应留在正文: %v", bodyKeys)
	}
}

func TestRenderLegacySnapshotWithoutAssessmentKeepsProgramCompletion(t *testing.T) {
	scenario := newAssessmentScenario()
	now := time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC)
	// 旧快照：布局里没有 assessment 字段，且 AI 只排了一个区块。
	fingerprint := FingerprintSource(scenario.source)
	legacyLayout := mustJSON(t, StoredLayout{
		Version: LayoutVersion,
		Intro:   "旧版导语",
		Sections: []LayoutSection{{
			Component: ComponentAttentionList,
			Emphasis:  EmphasisPrimary,
			Width:     WidthFull,
			Height:    HeightNormal,
			Title:     "旧版先处理",
			ItemIDs:   []string{scenario.alertKey},
		}},
	})
	snapshot := store.ProjectOverviewSnapshot{
		Exists:              true,
		ComputedFingerprint: fingerprint,
		AttemptFingerprint:  fingerprint,
		Summary:             "旧版一句话结论。",
		ItemsJSON:           "[]",
		RoutineJSON:         "[]",
		LayoutJSON:          legacyLayout,
		GeneratedAt:         now.Add(-5 * time.Minute),
	}
	view := Render(scenario.source, snapshot, true, now)
	if view.Assessment != nil {
		t.Fatalf("旧快照不应凭空出现判断")
	}
	if len(sectionByComponent(view, ComponentCheckinBoard)) == 0 || len(sectionByComponent(view, ComponentRoutineList)) == 0 {
		t.Fatalf("旧快照应保持原来的逐类程序补齐行为")
	}
	if len(sectionByComponent(view, ComponentTimeline)) != 0 {
		t.Fatalf("旧快照不应出现新策略的可追溯区块")
	}
}

func TestResolveAssessmentDropsStaleEvidenceWithoutFakeClaims(t *testing.T) {
	items := map[string]SectionItem{
		"fact:a": {Key: "fact:a", Kind: "attention", Status: StatusPending, Title: "发布脚本", CardID: "card-1", CardKind: "todo", Category: CategoryApproval},
		"fact:b": {Key: "fact:b", Kind: "attention", Status: StatusReview, Title: "待验收任务", CardID: "card-2", CardKind: "todo", Category: CategoryReview},
	}
	raw := &Assessment{
		Verdict:  VerdictActionNeeded,
		Headline: "先放行发布脚本。",
		Priorities: []AssessmentEntry{{
			Title:       "发布脚本等待放行",
			NextStep:    "打开卡片放行",
			EvidenceIDs: []string{"fact:a", "fact:gone"},
		}, {
			Title:       "只剩无效证据的条目",
			NextStep:    "无",
			EvidenceIDs: []string{"fact:gone"},
		}},
	}
	view := resolveAssessment(raw, items)
	if view == nil || len(view.Priorities) != 1 {
		t.Fatalf("只剩无效证据的条目应被剔除: %+v", view)
	}
	if got := view.Priorities[0].Evidence; len(got) != 1 || got[0].Key != "fact:a" || got[0].Title != "发布脚本" {
		t.Fatalf("证据应只保留命中的真实条目: %+v", got)
	}
	// action_needed 却没有任何可核实证据：整块判断不成立，退回旧摘要。
	raw.Priorities[0].EvidenceIDs = []string{"fact:gone"}
	if view := resolveAssessment(raw, items); view != nil {
		t.Fatalf("无证据的 action_needed 判断不应展示: %+v", view)
	}
}

func TestModelInputCarriesCrossCardSignalsAndAssessmentContract(t *testing.T) {
	scenario := newAssessmentScenario()
	facts := BuildFacts(scenario.source)
	now := time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC)
	input := BuildModelInput(scenario.source, facts, Stored{}, now)

	var reviewState, runningState, messageAt string
	for _, item := range input.Items {
		switch item.ItemID {
		case scenario.reviewKey:
			reviewState = item.CardState
		case scenario.runningKey:
			runningState = item.CardState
		}
	}
	for _, message := range input.ContextMessages {
		if message.Sequence == 7 {
			messageAt = message.CreatedAt
		}
	}
	if reviewState != "review" || runningState != "working" {
		t.Fatalf("条目应带卡片自身状态以区分待验收与处理中: review=%q running=%q", reviewState, runningState)
	}
	if messageAt == "" {
		t.Fatalf("上下文消息应带可观察的创建时间")
	}
	if len(input.AssessmentVerdicts) != len(assessmentVerdicts) {
		t.Fatalf("输入应带判断结论枚举: %v", input.AssessmentVerdicts)
	}
	if input.Limits["max_assessment_priorities"] != maxAssessmentPriorities ||
		input.Limits["max_assessment_evidence"] != maxAssessmentEvidence {
		t.Fatalf("输入 limits 应重复判断上限: %v", input.Limits)
	}

	// 提示词要明确写出跨卡判断的规则，而不是只换措辞。
	for _, want := range []string{
		"top-level assessment object",
		"merge cards that describe the same problem",
		"already owned by someone or already running",
		"is not by itself an emergency",
		"do not have to place every card",
		"never invent causality, deadlines",
		fmt.Sprintf("priorities at most %d entries", maxAssessmentPriorities),
		fmt.Sprintf("sections at most %d blocks", maxSections),
	} {
		if !strings.Contains(OverviewSystemPrompt, want) {
			t.Fatalf("系统提示词缺少关键约束 %q", want)
		}
	}

	schema := OverviewOutputSchemaForInput(input)
	properties, _ := schema["properties"].(map[string]any)
	assessmentSchema, ok := properties["assessment"].(map[string]any)
	if !ok {
		t.Fatalf("schema 应包含 assessment 对象")
	}
	required, _ := schema["required"].([]string)
	if !containsString(required, "assessment") {
		t.Fatalf("schema 应把 assessment 列为必填")
	}
	assessmentProps, _ := assessmentSchema["properties"].(map[string]any)
	verdictProp, _ := assessmentProps["verdict"].(map[string]any)
	verdictEnum, _ := verdictProp["enum"].([]string)
	if len(verdictEnum) != len(assessmentVerdicts) {
		t.Fatalf("verdict 应为闭集枚举: %v", verdictEnum)
	}
	prioritiesProp, _ := assessmentProps["priorities"].(map[string]any)
	entrySchema, _ := prioritiesProp["items"].(map[string]any)
	entryProps, _ := entrySchema["properties"].(map[string]any)
	evidenceProp, _ := entryProps["evidence_ids"].(map[string]any)
	evidenceItems, _ := evidenceProp["items"].(map[string]any)
	evidenceEnum, _ := evidenceItems["enum"].([]string)
	if !containsString(evidenceEnum, scenario.alertKey) || !containsString(evidenceEnum, scenario.routineKey) {
		t.Fatalf("证据枚举应注入本轮真实候选 id: %v", evidenceEnum)
	}
}
