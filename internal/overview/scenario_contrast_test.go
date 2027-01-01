package overview

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/store"
)

func uidNew(n int) uuid.UUID {
	return uuid.MustParse(fmt.Sprintf("00000000-0000-4000-8000-%012d", n))
}

var scNowNew = time.Date(2026, 12, 22, 10, 30, 0, 0, time.UTC)

func scCardNew(n int, kind, state, title string, mutate func(*store.OverviewCard)) store.OverviewCard {
	c := store.OverviewCard{
		ID:        uidNew(n),
		Kind:      kind,
		State:     state,
		Title:     title,
		UpdatedAt: scNowNew.Add(-40 * time.Minute),
	}
	if mutate != nil {
		mutate(&c)
	}
	return c
}

func scSourceNew(name string, cards ...store.OverviewCard) store.ProjectOverviewSource {
	return store.ProjectOverviewSource{
		WorkspaceID: uidNew(900),
		ProjectID:   uidNew(901),
		ProjectName: name,
		Cards:       cards,
	}
}

type scNewCase struct {
	Name       string
	Source     store.ProjectOverviewSource
	Summary    string
	Intro      string
	Verdict    string
	Headline   string
	Limits     string
	Priorities []map[string]any
	Handling   []map[string]any
	Watch      []map[string]any
	BodyTitle  string
	BodyKeys   []string
	BodyBody   string
}

func scNewScenarios() []scNewCase {
	needDecision := scSourceNew("客户门户发布",
		scCardNew(1, "ongoing", "active", "证书过期巡检", func(c *store.OverviewCard) {
			c.Health = "critical"
			c.LastCheckinAt = scNowNew.Add(-30 * time.Minute)
			c.UpdatedAt = scNowNew.Add(-30 * time.Minute)
		}),
		scCardNew(2, "todo", "working", "生产发布脚本", func(c *store.OverviewCard) {
			c.PendingApprovals = 2
			c.UpdatedAt = scNowNew.Add(-8 * time.Minute)
		}),
		scCardNew(3, "todo", "review", "移动端底部导航", func(c *store.OverviewCard) {
			c.UpdatedAt = scNowNew.Add(-55 * time.Minute)
		}),
		scCardNew(4, "todo", "working", "文档站构建", func(c *store.OverviewCard) {
			c.CurrentAttemptStatus = "running"
			c.CurrentAttemptStartedAt = scNowNew.Add(-12 * time.Minute)
			c.UpdatedAt = scNowNew.Add(-12 * time.Minute)
		}),
		scCardNew(5, "ongoing", "active", "每小时健康备份", func(c *store.OverviewCard) {
			c.Health = "healthy"
			c.LastCheckinAt = scNowNew.Add(-15 * time.Minute)
			c.UpdatedAt = scNowNew.Add(-15 * time.Minute)
		}),
		scCardNew(6, "discussion", "active", "发布窗口讨论", func(c *store.OverviewCard) {
			c.Messages = []store.OverviewMessage{{
				EventID:    uidNew(60),
				Sequence:   7,
				AuthorKind: "human",
				Content:    "发布窗口我还没确认，等运维回复。",
				CreatedAt:  scNowNew.Add(-20 * time.Minute),
			}}
			c.LatestMessageSeq = 7
			c.UpdatedAt = scNowNew.Add(-20 * time.Minute)
		}),
	)

	sameCause := scSourceNew("内容运营",
		scCardNew(11, "todo", "working", "补齐模型路由的 API Key", func(c *store.OverviewCard) {
			c.UpdatedAt = scNowNew.Add(-3 * time.Hour)
		}),
		scCardNew(12, "ongoing", "active", "晨间简报巡检", func(c *store.OverviewCard) {
			c.Health = "critical"
			c.LastCheckinAt = scNowNew.Add(-50 * time.Minute)
			c.UpdatedAt = scNowNew.Add(-50 * time.Minute)
		}),
		scCardNew(13, "ongoing", "active", "竞品动态巡检", func(c *store.OverviewCard) {
			c.Health = "critical"
			c.LastCheckinAt = scNowNew.Add(-55 * time.Minute)
			c.UpdatedAt = scNowNew.Add(-55 * time.Minute)
		}),
		scCardNew(14, "ongoing", "active", "周报素材巡检", func(c *store.OverviewCard) {
			c.Health = "warning"
			c.LastCheckinAt = scNowNew.Add(-1 * time.Hour)
			c.UpdatedAt = scNowNew.Add(-1 * time.Hour)
		}),
	)

	routineProgress := scSourceNew("文档站",
		scCardNew(21, "todo", "review", "API 参考页改版", func(c *store.OverviewCard) {
			c.UpdatedAt = scNowNew.Add(-2 * time.Hour)
		}),
		scCardNew(22, "todo", "review", "搜索索引说明", func(c *store.OverviewCard) {
			c.UpdatedAt = scNowNew.Add(-90 * time.Minute)
		}),
		scCardNew(23, "todo", "working", "文档站构建", func(c *store.OverviewCard) {
			c.CurrentAttemptStatus = "running"
			c.CurrentAttemptStartedAt = scNowNew.Add(-8 * time.Minute)
			c.UpdatedAt = scNowNew.Add(-8 * time.Minute)
		}),
		scCardNew(24, "ongoing", "active", "每小时代理检查", func(c *store.OverviewCard) {
			c.Health = "healthy"
			c.LastCheckinAt = scNowNew.Add(-5 * time.Minute)
			c.UpdatedAt = scNowNew.Add(-5 * time.Minute)
		}),
	)

	allClear := scSourceNew("个人笔记",
		scCardNew(31, "ongoing", "active", "每日备份", func(c *store.OverviewCard) {
			c.Health = "healthy"
			c.LastCheckinAt = scNowNew.Add(-10 * time.Minute)
			c.UpdatedAt = scNowNew.Add(-10 * time.Minute)
		}),
		scCardNew(32, "discussion", "active", "资料归档", func(c *store.OverviewCard) {
			c.UpdatedAt = scNowNew.Add(-3 * time.Hour)
		}),
	)

	sparse := scSourceNew("刚建的项目",
		scCardNew(41, "discussion", "active", "项目说明草稿", func(c *store.OverviewCard) {
			c.UpdatedAt = scNowNew.Add(-4 * time.Hour)
		}),
	)

	alert1 := "ongoing_alert:critical:" + uidNew(1).String()
	approval2 := "pending_approval:pending:" + uidNew(2).String()
	running4 := "running_attempt:running:" + uidNew(4).String()
	review3 := "review_waiting:review:" + uidNew(3).String()
	message6 := idPrefixMessage + uidNew(6).String()
	alert12 := "ongoing_alert:critical:" + uidNew(12).String()
	alert13 := "ongoing_alert:critical:" + uidNew(13).String()
	alert14 := "ongoing_alert:warning:" + uidNew(14).String()
	review21 := "review_waiting:review:" + uidNew(21).String()
	review22 := "review_waiting:review:" + uidNew(22).String()
	running23 := "running_attempt:running:" + uidNew(23).String()

	return []scNewCase{
		{Name: "有急事且需要你拍板", Source: needDecision,
			Summary:  "证书巡检异常、2 个待放行工具调用和 1 个待验收任务在等你看，另有 1 个任务运行中。",
			Intro:    "先处理证书过期巡检，再放行生产发布脚本。",
			Verdict:  "action_needed",
			Headline: "先处理证书过期巡检，再放行生产发布脚本的 2 个工具调用。",
			Priorities: []map[string]any{{
				"title":        "证书过期巡检异常卡住了发布",
				"why":          "证书巡检最近一次为异常且没有确认；生产发布脚本有 2 个工具调用正等人工放行，和它在同一条发布线上。",
				"impact":       "这两件不推进，发布验证无法收口。",
				"next_step":    "先打开证书过期巡检确认异常，再打开生产发布脚本放行 2 个工具调用。",
				"evidence_ids": []string{alert1, approval2},
			}},
			Handling: []map[string]any{{
				"title":        "文档站构建正在自主运行",
				"owner":        "当前执行正在运行，已经跑了 12 分钟",
				"next_step":    "等这一轮跑完看结果即可",
				"evidence_ids": []string{running4},
			}},
			Watch: []map[string]any{{
				"title":        "移动端底部导航等待验收",
				"why":          "这是普通待验收，不急着现在处理；发布窗口在讨论里也还没确认。",
				"evidence_ids": []string{review3, message6},
			}},
			BodyTitle: "先处理",
			BodyKeys:  []string{alert1, approval2},
		},
		{Name: "同因多卡", Source: sameCause,
			Summary:  "3 张定时巡检卡出现异常或预警，另有 1 张待办卡正在处理。",
			Intro:    "三张巡检卡多半是同一个原因，先看根因。",
			Verdict:  "action_needed",
			Headline: "为模型路由补齐 API Key，这一件事能解开 3 张巡检卡的异常。",
			Priorities: []map[string]any{{
				"title":        "三张巡检卡同因：模型路由缺少 API Key",
				"why":          "晨间简报、竞品动态、周报素材三张定时巡检卡在相近时间先后转为异常或预警，而「补齐模型路由的 API Key」这张待办还在进行中。",
				"impact":       "不补 Key，这三张巡检会持续拿不到模型结果，后面的巡检记录也收不齐。",
				"next_step":    "先完成「补齐模型路由的 API Key」，再回看这三张巡检是否恢复。",
				"evidence_ids": []string{alert12, alert13, alert14},
			}},
			BodyTitle: "同因的三张巡检卡",
			BodyKeys:  []string{alert12, alert13, alert14},
		},
		{Name: "普通待验收与自主处理中", Source: routineProgress,
			Summary:  "2 个任务待验收、1 个构建运行中，1 张巡检卡健康。",
			Intro:    "没有要你拍板的事，构建在自主运行。",
			Verdict:  "watch",
			Headline: "文档站构建正在自主运行，另有 2 个任务待验收。",
			Handling: []map[string]any{{
				"title":        "文档站构建正在自主运行",
				"owner":        "当前执行正在运行，已经跑了 8 分钟",
				"next_step":    "等这一轮跑完看结果即可",
				"evidence_ids": []string{running23},
			}},
			Watch: []map[string]any{{
				"title":        "两个文档任务等待验收",
				"why":          "普通待验收，有空再看即可。",
				"evidence_ids": []string{review21, review22},
			}},
			BodyTitle: "正在自主处理",
			BodyKeys:  []string{running23},
		},
		{Name: "无事", Source: allClear,
			Summary:   "每日备份巡检健康，没有需要处理的事项。",
			Intro:     "今天没有需要你处理的事。",
			Verdict:   "all_clear",
			Headline:  "每日备份巡检健康，其余没有变化。",
			BodyBody:  "每日备份巡检健康；资料归档讨论没有新回复。",
			BodyTitle: "今天的情况",
		},
		{Name: "信息不足", Source: sparse,
			Summary:   "当前只有一张讨论卡，没有足够信息判断局势。",
			Intro:     "只能看到一张没有事实可核实的讨论卡。",
			Verdict:   "insufficient_info",
			Headline:  "这个项目目前只有 1 张讨论卡，还看不出需要处理的事。",
			Limits:    "项目里只有一张没有待办、巡检与运行记录的讨论卡，无法判断进度或风险。",
			BodyBody:  "目前只看到一张讨论卡，没有任何待办、巡检或运行中的任务。",
			BodyTitle: "能看到什么",
		},
	}
}

func scNewTitles(sc scNewCase) map[string]string {
	titles := map[string]string{}
	for _, f := range BuildFacts(sc.Source) {
		titles[f.Key] = f.CardTitle
	}
	for _, f := range BuildRunningFacts(sc.Source) {
		titles[f.Key] = f.CardTitle
	}
	for _, c := range sc.Source.Cards {
		titles[idPrefixCheckin+c.ID.String()] = c.Title
		titles[idPrefixRoutine+c.ID.String()] = c.Title
		titles[idPrefixMessage+c.ID.String()] = c.Title
	}
	return titles
}

// 改后模型输出：同一组输入，模型给出顶层判断 + 只选进正文的少量区块；其余事实由程序收进可追溯区块。
func scNewRaw(t *testing.T, sc scNewCase) string {
	titles := scNewTitles(sc)
	items := []map[string]any{}
	for _, f := range BuildFacts(sc.Source) {
		items = append(items, map[string]any{
			"item_id":   f.Key,
			"title":     titles[f.Key],
			"next_step": DefaultNextStep(f.Status),
		})
	}
	assessment := map[string]any{
		"verdict":    sc.Verdict,
		"headline":   sc.Headline,
		"priorities": sc.Priorities,
		"handling":   sc.Handling,
		"watch":      sc.Watch,
	}
	if sc.Limits != "" {
		assessment["limits"] = sc.Limits
	}
	if assessment["priorities"] == nil {
		assessment["priorities"] = []any{}
	}
	if assessment["handling"] == nil {
		assessment["handling"] = []any{}
	}
	if assessment["watch"] == nil {
		assessment["watch"] = []any{}
	}
	sections := []map[string]any{}
	switch {
	case len(sc.BodyKeys) > 0 && sc.Name == "普通待验收与自主处理中":
		sections = append(sections, map[string]any{
			"component": ComponentRunningList, "emphasis": EmphasisSecondary, "width": WidthFull, "height": HeightNormal,
			"title": sc.BodyTitle, "hint": "", "item_ids": sc.BodyKeys,
		})
	case len(sc.BodyKeys) > 0:
		sections = append(sections, map[string]any{
			"component": ComponentAttentionList, "emphasis": EmphasisPrimary, "width": WidthFull, "height": HeightNormal,
			"title": sc.BodyTitle, "hint": "", "item_ids": sc.BodyKeys,
		})
	default:
		sections = append(sections, map[string]any{
			"component": ComponentTextBlock, "emphasis": EmphasisSecondary, "width": WidthFull, "height": HeightShort,
			"title": sc.BodyTitle, "hint": "", "body": sc.BodyBody, "item_ids": []string{},
		})
	}
	out := map[string]any{
		"summary": sc.Summary, "intro": sc.Intro, "assessment": assessment,
		"items": items, "sections": sections, "routine_notes": []any{},
	}
	raw, _ := json.Marshal(out)
	return string(raw)
}

func scFormatNew(view View) string {
	var b strings.Builder
	fmt.Fprintf(&b, "一句话结论：%s\n", view.Summary)
	if view.Layout.Intro != "" {
		fmt.Fprintf(&b, "导语：%s\n", view.Layout.Intro)
	}
	if a := view.Assessment; a != nil {
		label := map[string]string{
			"action_needed": "需要你出手", "watch": "值得你盯", "all_clear": "暂时无事", "insufficient_info": "信息不足",
		}[a.Verdict]
		fmt.Fprintf(&b, "判断：%s —— %s\n", label, a.Headline)
		writeEntry := func(tag string, entries []ViewAssessmentEntry) {
			for i, e := range entries {
				fmt.Fprintf(&b, "%s%d. %s\n", tag, i+1, e.Title)
				if e.Why != "" {
					fmt.Fprintf(&b, "   为什么：%s\n", e.Why)
				}
				if e.Impact != "" {
					fmt.Fprintf(&b, "   拖延影响：%s\n", e.Impact)
				}
				if e.Owner != "" {
					fmt.Fprintf(&b, "   谁在管：%s\n", e.Owner)
				}
				if e.NextStep != "" {
					fmt.Fprintf(&b, "   下一步：%s\n", e.NextStep)
				}
				parts := make([]string, 0, len(e.Evidence))
				for _, ev := range e.Evidence {
					parts = append(parts, fmt.Sprintf("[%s] %s → 卡片 %s", ev.Status, ev.Title, ev.CardID))
				}
				fmt.Fprintf(&b, "   证据：%s\n", strings.Join(parts, "；"))
			}
		}
		if len(a.Priorities) > 0 {
			writeEntry("优先", a.Priorities)
		}
		if len(a.Handling) > 0 {
			writeEntry("已在处理", a.Handling)
		}
		if len(a.Watch) > 0 {
			writeEntry("值得留意", a.Watch)
		}
		if a.Limits != "" {
			fmt.Fprintf(&b, "看不清的地方：%s\n", a.Limits)
		}
	}
	for _, section := range view.Layout.Sections {
		if section.Component == ComponentStatStrip {
			continue
		}
		fmt.Fprintf(&b, "【%s】（%s）\n", section.Title, section.Component)
		if section.Body != "" {
			fmt.Fprintf(&b, "   %s\n", section.Body)
		}
		for _, item := range section.Items {
			fmt.Fprintf(&b, "   - %s（%s）→ 卡片 %s\n", item.Title, item.Status, item.CardID)
		}
	}
	return b.String()
}

// TestScenarioReadableContrast 用同一组合成输入（事故现场、同因多卡、普通待验收+自主运行、无事、信息不足）
// 校验改后概要是「有证据的跨卡判断」而不是逐卡汇报：每份输出写成可读文本，并断言它先回答
// 要不要出手、优先项带真实证据、例行健康卡不再铺到正文、没进正文的事项仍可追溯。
// SCENARIO_OUT 指向文件时把可读概要落盘，便于和 main 基线的输出做同输入对照。
func TestScenarioReadableContrast(t *testing.T) {
	out := os.Getenv("SCENARIO_OUT")
	var report strings.Builder
	for _, sc := range scNewScenarios() {
		facts := BuildFacts(sc.Source)
		raw := scNewRaw(t, sc)
		stored, err := ParseModelOutput(raw, sc.Source, facts)
		if err != nil {
			t.Fatalf("%s 解析失败: %v", sc.Name, err)
		}
		snapshot := assessmentSnapshot(t, sc.Source, stored, scNowNew.Add(-2*time.Minute))
		view := Render(sc.Source, snapshot, true, scNowNew)
		if view.State != StateReady {
			t.Fatalf("%s 渲染状态 = %s", sc.Name, view.State)
		}
		text := scFormatNew(view)
		fmt.Fprintf(&report, "=== %s ===\n%s\n", sc.Name, text)

		if view.Assessment == nil {
			t.Fatalf("%s 缺少判断块", sc.Name)
		}
		if view.Assessment.Verdict != sc.Verdict {
			t.Fatalf("%s 结论 = %q，期望 %q", sc.Name, view.Assessment.Verdict, sc.Verdict)
		}
		if !strings.Contains(text, "判断：") || !strings.Contains(text, view.Assessment.Headline) {
			t.Fatalf("%s 可读概要应先给出结论与判断标题:\n%s", sc.Name, text)
		}
		// 判断必须可追溯到真实卡片：每条证据都要落到具体 card_id 上。
		for _, e := range view.Assessment.Priorities {
			if len(e.Evidence) == 0 {
				t.Fatalf("%s 优先项没有可核实证据: %+v", sc.Name, e)
			}
			for _, ev := range e.Evidence {
				if ev.CardID == "" {
					t.Fatalf("%s 证据缺 card_id: %+v", sc.Name, ev)
				}
			}
		}
		// 例行健康卡不再逐块出现在正文里（旧版即使无事也会摆巡检/例行两个区块）。
		for _, component := range []string{ComponentRoutineList} {
			if sections := sectionByComponent(view, component); len(sections) != 0 {
				t.Fatalf("%s 不应再逐块铺 %s: %+v", sc.Name, component, sections)
			}
		}
		if len(sectionByComponent(view, ComponentCheckinBoard)) != 0 {
			t.Fatalf("%s 不应再逐块铺巡检面板", sc.Name)
		}
		// 已归入判断的事项不再作为同一条待办重复列出：正文里只剩真正独立的事项。
		covered := assessmentCoverage(view.Assessment)
		for _, section := range view.Layout.Sections {
			for _, item := range section.Items {
				if covered[item.Key] {
					t.Fatalf("%s 已归入判断的事项 %q 不应在正文区块「%s」重复展示", sc.Name, item.Key, section.Title)
				}
			}
		}
		// 除了全无事实的场景，未进正文、也没归入判断的独立事项都应在可追溯区块里。
		if sc.Name == "无事" || sc.Name == "信息不足" {
			if len(sc.BodyKeys) != 0 {
				t.Fatalf("%s 场景定义不应有正文条目", sc.Name)
			}
			// 无事时不该催人：没有优先项，判断里的事项（如值得留意）也不在正文重复。
			if len(view.Assessment.Priorities) != 0 {
				t.Fatalf("%s 无急事却列出优先项: %+v", sc.Name, view.Assessment.Priorities)
			}
			continue
		}
		trace := sectionByComponent(view, ComponentTimeline)
		placedKeys := map[string]bool{}
		for _, section := range view.Layout.Sections {
			for _, item := range section.Items {
				placedKeys[item.Key] = true
			}
		}
		leftover := 0
		for _, fact := range BuildFacts(sc.Source) {
			if !covered[fact.Key] && !placedKeys[fact.Key] {
				leftover++
			}
		}
		for _, fact := range BuildRunningFacts(sc.Source) {
			if !covered[fact.Key] && !placedKeys[fact.Key] {
				leftover++
			}
		}
		if leftover == 0 {
			// 所有真实事项都已进入正文或已归入判断时，不需要再补一个可追溯区块。
			if len(trace) != 0 {
				t.Fatalf("%s 没有剩余事项时不应出现多余的可追溯区块: %+v", sc.Name, sectionTitles(view))
			}
			continue
		}
		if len(trace) != 1 {
			t.Fatalf("%s 还有 %d 件独立事项未展示，应有可追溯区块: %+v", sc.Name, leftover, sectionTitles(view))
		}
		for _, item := range trace[0].Items {
			if item.CardID == "" {
				t.Fatalf("%s 可追溯条目缺原卡入口: %+v", sc.Name, item)
			}
		}
	}
	if strings.Contains(report.String(), "每小时健康备份") || strings.Contains(report.String(), "每小时代理检查") {
		t.Fatalf("例行健康卡不应出现在可读概要里:\n%s", report.String())
	}
	if out != "" {
		if err := os.WriteFile(out, []byte(report.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
