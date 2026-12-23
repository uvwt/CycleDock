package overview

import (
	"strings"
	"testing"
	"time"

	"github.com/uvwt/CycleDock/internal/store"
)

// 这一组用例盯着首页回归的本质：判断（assessment）覆盖只允许影响正文展示，
// 真实存在的事项必须留在「完整事项目录」里，否则侧栏计数和关键词检索会因为
// 事项被正文摘掉而变成 0，用户看得见首屏却搜不到、数不到。

func catalogKeys(view View) map[string]ViewItem {
	keys := make(map[string]ViewItem, len(view.Catalog))
	for _, item := range view.Catalog {
		keys[item.Key] = item
	}
	return keys
}

func bodyItemKeys(view View) []string {
	keys := make([]string, 0, len(view.Catalog))
	for _, section := range view.Layout.Sections {
		for _, item := range section.Items {
			keys = append(keys, item.Key)
		}
	}
	return keys
}

// TestCatalogKeepsJudgedItemsSearchable 复现并锁住回归：
// 判断引用过的告警/待放行/运行中事项会被正文去重（后端也不再补进区块），
// 但目录必须一条不少，前端才能把它们数进分类计数、搜得到、点得开。
func TestCatalogKeepsJudgedItemsSearchable(t *testing.T) {
	scenario := newAssessmentScenario()
	now := time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC)
	stored := Stored{
		Summary: "证书巡检异常卡着发布，2 个工具调用等你放行。",
		Assessment: &Assessment{
			Verdict:  VerdictActionNeeded,
			Headline: "先确认证书巡检异常，再放行发布脚本。",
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
		// 正文只剩判断没讲的两件事：后端已把覆盖项从区块里摘掉（回归现场就是这样）。
		Sections: []LayoutSection{{
			Component: ComponentTimeline,
			Emphasis:  EmphasisCompact,
			Width:     WidthFull,
			Height:    HeightNormal,
			Title:     "其余事项（可追溯）",
			ItemIDs:   []string{scenario.reviewKey, scenario.messageKey},
		}},
	}
	snapshot := assessmentSnapshot(t, scenario.source, stored, now.Add(-5*time.Minute))
	view := Render(scenario.source, snapshot, true, now)
	if view.State != StateReady || view.Assessment == nil {
		t.Fatalf("渲染应就绪并带出判断，状态 %q", view.State)
	}

	covered := assessmentCoverage(view.Assessment)
	for _, key := range []string{scenario.alertKey, scenario.approvalKey, scenario.runningKey} {
		if !covered[key] {
			t.Fatalf("事项 %q 应归入判断", key)
		}
	}

	// 正文仍然去重：已被判断讲清楚的事项不在区块里重复出现。
	for _, key := range bodyItemKeys(view) {
		if covered[key] {
			t.Fatalf("已归入判断的事项 %q 仍在正文重复展示", key)
		}
	}

	catalog := catalogKeys(view)
	if len(catalog) != len(view.Catalog) {
		t.Fatalf("目录按真实身份去重，不应出现重复 key: %d 条 / %d 个 key", len(view.Catalog), len(catalog))
	}
	// 覆盖项不在正文，却必须仍在目录里——这正是侧栏计数为 0 的根因。
	for _, key := range []string{scenario.alertKey, scenario.approvalKey, scenario.runningKey} {
		if _, ok := catalog[key]; !ok {
			t.Fatalf("被判断引用的事项 %q 必须留在完整目录里，否则计数与检索会凭空丢失", key)
		}
	}
	for _, key := range []string{scenario.reviewKey, scenario.messageKey, scenario.routineKey} {
		if _, ok := catalog[key]; !ok {
			t.Fatalf("真实事项 %q 应出现在完整目录里", key)
		}
	}
	checkinKey := idPrefixCheckin + scenario.alertCard.ID.String()
	if _, ok := catalog[checkinKey]; !ok {
		t.Fatalf("巡检类事项 %q 应出现在完整目录里", checkinKey)
	}

	// 目录里的类别与状态来自当前事实，前端据此分组，不做猜测。
	if item := catalog[scenario.alertKey]; item.Kind != "attention" || item.Status != StatusCritical {
		t.Fatalf("告警条目类别/状态不符: %+v", item)
	}
	if item := catalog[checkinKey]; item.Kind != "checkin" || item.CheckinAt == nil {
		t.Fatalf("巡检条目应带真实巡检时间: %+v", item)
	}
	if item := catalog[scenario.runningKey]; item.Kind != "running" || item.CardID != scenario.runningCard.ID.String() {
		t.Fatalf("运行中条目应保留原卡入口: %+v", item)
	}
	if item := catalog[scenario.messageKey]; item.MessageEventID == "" {
		t.Fatalf("新回复条目应保留具体消息入口: %+v", item)
	}
	if item := catalog[scenario.approvalKey]; !item.WaitsForApproval {
		t.Fatalf("待放行条目应标明停在等人工放行: %+v", item)
	}

	// items 仍是「待处理事项」的对外口径：只含 attention，且顺序沿用待处理排序。
	attention := 0
	for _, item := range view.Items {
		if item.Kind != "attention" {
			t.Fatalf("items 不应混入非待处理事项: %+v", item)
		}
		attention++
	}
	if attention != 4 {
		t.Fatalf("待处理事项应为告警/待放行/待验收/新回复 4 条，得到 %d: %+v", attention, view.Items)
	}
}

// TestCatalogKeepsSameCardActionsApart 锁住「按真实身份去重」：
// 同一张卡上的巡检异常、待放行动作与运行中执行是三条独立事项，
// 不能因为卡 ID 相同就被合并成一条，也不能反过来按卡片把批次全部吞掉。
func TestCatalogKeepsSameCardActionsApart(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC)

	card := newCard("ongoing", "active", "存储清理脚本")
	card.Health = "critical"
	card.LastCheckinAt = now.Add(-20 * time.Minute)
	card.PendingApprovals = 1
	card.CurrentAttemptStatus = StatusRunning
	card.CurrentAttemptStartedAt = now.Add(-5 * time.Minute)

	source := newSource(card)
	// 旧快照没有判断：正文走完整程序布局，目录口径必须与正文一致，不能多也不能少。
	view := Render(source, store.ProjectOverviewSnapshot{}, false, now)
	if view.Assessment != nil {
		t.Fatalf("没有判断时不应渲染判断块")
	}

	alertKey := factKey("ongoing_alert", StatusCritical, card.ID)
	approvalKey := factKey("pending_approval", StatusPending, card.ID)
	runningKey := factKey("running_attempt", StatusRunning, card.ID)
	checkinKey := idPrefixCheckin + card.ID.String()

	catalog := catalogKeys(view)
	for _, key := range []string{alertKey, approvalKey, runningKey, checkinKey} {
		if _, ok := catalog[key]; !ok {
			t.Fatalf("同卡不同动作的事项 %q 应各占一条", key)
		}
	}
	if len(catalog) != len(view.Catalog) {
		t.Fatalf("目录出现重复 key: %d 条 / %d 个 key", len(view.Catalog), len(catalog))
	}
	for _, key := range []string{alertKey, approvalKey, runningKey, checkinKey} {
		if item := catalog[key]; item.CardID != card.ID.String() {
			t.Fatalf("事项 %q 应指回原卡: %+v", key, item)
		}
	}
	if item := catalog[runningKey]; item.Kind != "running" || item.ExecutionStatus != StatusRunning {
		t.Fatalf("运行中条目应带真实执行状态: %+v", item)
	}
	if item := catalog[approvalKey]; item.Kind != "attention" || !item.WaitsForApproval {
		t.Fatalf("待放行条目应标明等待放行: %+v", item)
	}

	// 正文程序布局把所有真实事项都列出来，目录与正文 key 集合必须一致。
	bodyKeys := strings.Join(bodyItemKeys(view), ",")
	for _, key := range []string{alertKey, approvalKey, runningKey, checkinKey} {
		if !strings.Contains(bodyKeys, key) {
			t.Fatalf("程序布局应包含事项 %q: %s", key, bodyKeys)
		}
	}
}
