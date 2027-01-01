package overview

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/store"
)

// varietyFixture 是一批固定事实：一个 critical 巡检、一个 healthy 巡检、一条可见回复。
// 三种风格的编排都引用同一批 item_id，用来证明“变化的是排布而不是事实”。
func varietyFixture(t *testing.T) (store.ProjectOverviewSource, []Fact, map[string]string) {
	t.Helper()
	alert := newCard("ongoing", "active", "磁盘巡检")
	alert.Health = "critical"
	healthy := newCard("ongoing", "active", "备份巡检")
	healthy.Health = "healthy"
	discussion := newCard("discussion", "active", "发布讨论")
	discussion.Messages = []store.OverviewMessage{{
		EventID:    uuid.New(),
		Sequence:   1,
		AuthorKind: "human",
		Content:    "今晚发版吗？",
		CreatedAt:  alert.UpdatedAt,
	}}
	source := newSource(alert, healthy, discussion)
	facts := BuildFacts(source)
	keys := map[string]string{
		"alertFact":  facts[0].Key,
		"alertCheck": idPrefixCheckin + alert.ID.String(),
		"routine":    idPrefixRoutine + healthy.ID.String(),
		"message":    idPrefixMessage + discussion.ID.String(),
	}
	return source, facts, keys
}

// railTemplate 是右栏用例的骨架：主区与 aside 分别用占位符替换，避免多重格式化。
const railTemplate = `{"summary":"先处理磁盘异常。","intro":"","items":[],"sections":__SECTIONS__,"aside":[__ASIDE__],"routine_notes":[]}`

func sectionSignature(sections []LayoutSection) string {
	parts := make([]string, 0, len(sections))
	for _, section := range sections {
		parts = append(parts, fmt.Sprintf("%s|%s|%s|%s", section.Component, section.Width, section.Height, section.Emphasis))
	}
	return strings.Join(parts, ">")
}

// TestParseModelOutputReachesThreeDistinctLayouts 用三份固定响应对应三种版式主题，
// 证明在同一批事实与同一套受控组件下确实能产出结构明显不同的布局（不靠线上碰运气），
// 并且右栏 aside 走同一套校验、宽高被归纳为受控值。
func TestParseModelOutputReachesThreeDistinctLayouts(t *testing.T) {
	source, facts, keys := varietyFixture(t)

	layouts := map[string]string{
		// spotlight：单个重点区块 + 计数条 + 一句话说明 + 例行块，右栏放 1 个巡检看板。
		"spotlight": fmt.Sprintf(`{
			"summary":"磁盘异常，其余正常。",
			"intro":"今天只有一件事要处理。",
			"items":[],
			"sections":[
				{"component":"attention_list","emphasis":"primary","width":"full","height":"tall","title":"今天只有一件事","hint":"","item_ids":[%q],"actions":["open_card"]},
				{"component":"stat_strip","emphasis":"compact","width":"full","height":"short","title":"实时计数","hint":"","item_ids":[],"actions":[]},
				{"component":"text_block","emphasis":"secondary","width":"full","height":"short","title":"一句话","hint":"","body":"先清理磁盘告警","item_ids":[],"actions":[]},
				{"component":"routine_list","emphasis":"compact","width":"full","height":"short","title":"例行正常","hint":"","item_ids":[%q],"actions":["open_card"]}
			],
			"aside":[
				{"component":"checkin_board","emphasis":"compact","width":"full","height":"short","title":"巡检一览","hint":"","item_ids":[%q],"actions":["open_card"]}
			],
			"routine_notes":[]
		}`, keys["alertFact"], keys["routine"], keys["alertCheck"]),
		// split：四个半栏两两并排 + 计数条，右栏放一个要点块（宽度故意给 half，验证被归纳为整栏）。
		"split": fmt.Sprintf(`{
			"summary":"磁盘异常，发布在讨论中。",
			"intro":"两栏对照着看。",
			"items":[],
			"sections":[
				{"component":"attention_list","emphasis":"primary","width":"half","height":"normal","title":"需要处理","hint":"","item_ids":[%q],"actions":["open_card"]},
				{"component":"checkin_board","emphasis":"secondary","width":"half","height":"normal","title":"巡检状态","hint":"","item_ids":[%q],"actions":["open_card"]},
				{"component":"timeline","emphasis":"secondary","width":"half","height":"normal","title":"近期动态","hint":"","item_ids":[%q],"actions":["open_message"]},
				{"component":"routine_list","emphasis":"compact","width":"half","height":"normal","title":"例行正常","hint":"","item_ids":[%q],"actions":["open_card"]},
				{"component":"stat_strip","emphasis":"compact","width":"full","height":"short","title":"实时计数","hint":"","item_ids":[],"actions":[]}
			],
			"aside":[
				{"component":"bullet_list","emphasis":"compact","width":"half","height":"normal","title":"今日节奏","hint":"","bullets":["先处理磁盘告警","再确认发版讨论"],"item_ids":[],"actions":[]}
			],
			"routine_notes":[]
		}`, keys["alertFact"], keys["alertCheck"], keys["message"], keys["routine"]),
		// dashboard：计数条 + 两张数字卡 + 进度卡 + 要点，右栏留空（前端会自动收起整列）。
		"dashboard": fmt.Sprintf(`{
			"summary":"异常 1 个，其余健康。",
			"intro":"先看数字再看条目。",
			"items":[],
			"sections":[
				{"component":"stat_strip","emphasis":"compact","width":"full","height":"short","title":"实时计数","hint":"","item_ids":[],"actions":[]},
				{"component":"metric_card","emphasis":"primary","width":"half","height":"short","title":"异常数","hint":"","metric":"critical","item_ids":[],"actions":[]},
				{"component":"metric_card","emphasis":"secondary","width":"half","height":"short","title":"待验收","hint":"","metric":"review","item_ids":[],"actions":[]},
				{"component":"progress_card","emphasis":"secondary","width":"half","height":"short","title":"巡检健康","hint":"","progress":"checkin_healthy","item_ids":[],"actions":[]},
				{"component":"bullet_list","emphasis":"compact","width":"full","height":"normal","title":"下一步","hint":"","bullets":["放行清理脚本"],"item_ids":[],"actions":[]},
				{"component":"attention_list","emphasis":"primary","width":"full","height":"normal","title":"需要先处理","hint":"","item_ids":[%q,%q],"actions":["open_card"]}
			],
			"aside":[],
			"routine_notes":[]
		}`, keys["alertFact"], keys["message"]),
	}

	seen := make(map[string]string, len(layouts))
	for theme, raw := range layouts {
		stored, err := ParseModelOutput(raw, source, facts)
		if err != nil {
			t.Fatalf("%s layout rejected: %v", theme, err)
		}
		signature := sectionSignature(stored.Sections)
		if previous, ok := seen[signature]; ok {
			t.Fatalf("%s and %s produced the same arrangement %q", previous, theme, signature)
		}
		seen[signature] = theme
		for _, section := range stored.Aside {
			if section.Width != WidthFull {
				t.Fatalf("%s aside width should be normalized to full, got %q", theme, section.Width)
			}
		}
	}
	if len(seen) != 3 {
		t.Fatalf("expected 3 distinct arrangements, got %d", len(seen))
	}
}

// TestParseModelOutputKeepsAsideControlled 确认右栏没有放宽任何校验：
// 数量上限、组件白名单、枚举、条目存在性与跨区域去重全部沿用主区规则。
func TestParseModelOutputKeepsAsideControlled(t *testing.T) {
	source, facts, keys := varietyFixture(t)
	mainSections := fmt.Sprintf(`[
			{"component":"attention_list","emphasis":"primary","width":"full","height":"normal","title":"需要处理","hint":"","item_ids":[%q],"actions":["open_card"]},
			{"component":"stat_strip","emphasis":"compact","width":"full","height":"short","title":"实时计数","hint":"","item_ids":[],"actions":[]}
		]`, keys["alertFact"])
	build := func(aside string) string {
		return strings.ReplaceAll(strings.ReplaceAll(railTemplate, "__SECTIONS__", mainSections), "__ASIDE__", aside)
	}

	ok := fmt.Sprintf(`{"component":"checkin_board","emphasis":"compact","width":"full","height":"short","title":"巡检一览","hint":"","item_ids":[%q],"actions":["open_card"]}`, keys["alertCheck"])
	if _, err := ParseModelOutput(build(ok), source, facts); err != nil {
		t.Fatalf("valid aside rejected: %v", err)
	}

	cases := map[string]string{
		"too many rail blocks": fmt.Sprintf(`%s,%s,%s`,
			fmt.Sprintf(`{"component":"checkin_board","emphasis":"compact","width":"full","title":"巡检","item_ids":[%q],"actions":["open_card"]}`, keys["alertCheck"]),
			fmt.Sprintf(`{"component":"bullet_list","emphasis":"compact","width":"full","title":"要点","bullets":["先处理磁盘"],"item_ids":[],"actions":[]}`),
			fmt.Sprintf(`{"component":"text_block","emphasis":"compact","width":"full","title":"说明","body":"先处理磁盘","item_ids":[],"actions":[]}`),
		),
		"unknown component":       `{"component":"markdown_html","emphasis":"compact","width":"full","title":"x","item_ids":[],"actions":[]}`,
		"unknown item id":         `{"component":"checkin_board","emphasis":"compact","width":"full","title":"巡检","item_ids":["checkin:not-a-card"],"actions":["open_card"]}`,
		"duplicate with main":     fmt.Sprintf(`{"component":"attention_list","emphasis":"compact","width":"full","title":"重复","item_ids":[%q],"actions":["open_card"]}`, keys["alertFact"]),
		"disallowed emphasis":     fmt.Sprintf(`{"component":"checkin_board","emphasis":"hero","width":"full","title":"巡检","item_ids":[%q],"actions":["open_card"]}`, keys["alertCheck"]),
		"disallowed action":       fmt.Sprintf(`{"component":"checkin_board","emphasis":"compact","width":"full","title":"巡检","item_ids":[%q],"actions":["open_message"]}`, keys["alertCheck"]),
		"unsafe markdown in rail": `{"component":"text_block","emphasis":"compact","width":"full","title":"说明","body":"<script>alert(1)</script>","item_ids":[],"actions":[]}`,
	}
	for name, aside := range cases {
		if stored, err := ParseModelOutput(build(aside), source, facts); err == nil {
			t.Fatalf("aside case %q must be rejected, got %+v", name, stored.Aside)
		}
	}
}

// TestRenderShowsRailOnlyFromAIContent 覆盖右栏的三种展示前提：
// AI 布局可用且有 aside 时渲染右栏；主区已经用过的条目不重复进右栏；AI 不可用时右栏为空。
func TestRenderShowsRailOnlyFromAIContent(t *testing.T) {
	source, facts, keys := varietyFixture(t)
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	stored := Stored{
		Summary: "磁盘异常，其余正常。",
		Sections: []LayoutSection{
			{Component: ComponentAttentionList, Emphasis: EmphasisPrimary, Width: WidthFull, Height: HeightNormal, Title: "需要处理", ItemIDs: []string{keys["alertFact"]}, Actions: []string{ActionOpenCard}},
			{Component: ComponentStatStrip, Emphasis: EmphasisCompact, Width: WidthFull, Height: HeightShort, Title: "实时计数"},
		},
		Aside: []LayoutSection{
			{Component: ComponentCheckinBoard, Emphasis: EmphasisCompact, Width: WidthFull, Height: HeightShort, Title: "巡检一览", ItemIDs: []string{keys["alertCheck"]}, Actions: []string{ActionOpenCard}},
		},
	}
	// 模型输出本身也要能通过校验，确保夹具与真实生成路径一致。
	if _, err := ParseModelOutput(mustJSON(t, map[string]any{
		"summary":       stored.Summary,
		"intro":         "",
		"items":         []any{},
		"sections":      stored.Sections,
		"aside":         stored.Aside,
		"routine_notes": []any{},
	}), source, facts); err != nil {
		t.Fatalf("fixture layout rejected: %v", err)
	}

	snapshot := snapshotWithRail(t, source, stored, now)
	view := Render(source, snapshot, true, now.Add(time.Minute))
	if view.State != StateReady {
		t.Fatalf("expected ready state, got %s", view.State)
	}
	if len(view.Layout.Aside) != 1 || view.Layout.Aside[0].Component != ComponentCheckinBoard {
		t.Fatalf("rail not rendered from AI aside: %+v", view.Layout.Aside)
	}
	if len(view.Layout.Aside[0].Items) != 1 {
		t.Fatalf("rail items should resolve real checkin, got %+v", view.Layout.Aside[0].Items)
	}

	// 主区已经渲染的条目不会在右栏重复出现；只剩重复项时整块被丢掉，右栏为空。
	duplicated := stored
	duplicated.Aside = []LayoutSection{
		{Component: ComponentAttentionList, Emphasis: EmphasisCompact, Width: WidthFull, Height: HeightShort, Title: "重复", ItemIDs: []string{keys["alertFact"]}, Actions: []string{ActionOpenCard}},
	}
	dupView := Render(source, snapshotWithRail(t, source, duplicated, now), true, now.Add(time.Minute))
	if len(dupView.Layout.Aside) != 0 {
		t.Fatalf("rail must not repeat items already shown in the main area: %+v", dupView.Layout.Aside)
	}

	// 没有可用模型路由但已有上一版 AI 概览时，整页（含右栏）继续展示上一版，不闪回程序布局。
	noModel := Render(source, snapshot, false, now.Add(time.Minute))
	if len(noModel.Layout.Aside) != 1 {
		t.Fatalf("previous AI rail must stay visible without a model route: %+v", noModel.Layout.Aside)
	}
	// 从来没有成功生成过快照时才算没有 AI 内容，右栏整列为空，前端据此收起。
	neverGenerated := Render(source, store.ProjectOverviewSnapshot{}, false, now.Add(time.Minute))
	if len(neverGenerated.Layout.Aside) != 0 {
		t.Fatalf("rail must be empty without any AI overview: %+v", neverGenerated.Layout.Aside)
	}
}

// TestRenderStillRejectsInvalidStoredLayout 确认存量的非法布局仍然回退程序布局，不因新增主题/右栏而放宽。
func TestRenderStillRejectsInvalidStoredLayout(t *testing.T) {
	source, _, _ := varietyFixture(t)
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	stored := Stored{
		Summary: "非法布局。",
		Sections: []LayoutSection{
			{Component: "raw_html_block", Emphasis: EmphasisPrimary, Width: WidthFull, Title: "非法"},
		},
	}
	view := Render(source, snapshotWithRail(t, source, stored, now), true, now.Add(time.Minute))
	if view.Layout.Source != LayoutSourceProgram {
		t.Fatalf("invalid stored layout should fall back to program layout, got %s", view.Layout.Source)
	}
	if len(view.Layout.Aside) != 0 {
		t.Fatalf("invalid layout must not render an rail: %+v", view.Layout.Aside)
	}
}

func snapshotWithRail(t *testing.T, source store.ProjectOverviewSource, stored Stored, generatedAt time.Time) store.ProjectOverviewSnapshot {
	t.Helper()
	fingerprint := FingerprintSource(source)
	layout := StoredLayout{Version: LayoutVersion, Intro: stored.Intro, Sections: stored.Sections, Aside: stored.Aside}
	return store.ProjectOverviewSnapshot{
		Exists:              true,
		ComputedFingerprint: fingerprint,
		AttemptFingerprint:  fingerprint,
		Summary:             stored.Summary,
		ItemsJSON:           mustJSON(t, stored.Items),
		RoutineJSON:         mustJSON(t, stored.RoutineNotes),
		LayoutJSON:          mustJSON(t, layout),
		GeneratedAt:         generatedAt,
		AttemptedAt:         generatedAt,
	}
}

// TestLayoutThemeRotatesByDay 确认主题按 UTC 自然日轮换：同一天稳定、跨天必换、一个周期覆盖全部主题。
func TestLayoutThemeRotatesByDay(t *testing.T) {
	project := uuid.New()
	day := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	seen := make(map[string]bool, len(LayoutThemes()))
	for i := 0; i < len(LayoutThemes()); i++ {
		current := day.Add(time.Duration(i) * 24 * time.Hour)
		theme := LayoutThemeForDay(project, current)
		if theme.ID == "" || theme.Guidance == "" {
			t.Fatalf("theme %d is empty: %+v", i, theme)
		}
		if seen[theme.ID] {
			t.Fatalf("theme %q repeated inside one rotation cycle", theme.ID)
		}
		seen[theme.ID] = true
		if again := LayoutThemeForDay(project, current.Add(23*time.Hour)); again.ID != theme.ID {
			t.Fatalf("theme changed within the same day: %s vs %s", again.ID, theme.ID)
		}
	}
	if len(seen) != len(LayoutThemes()) {
		t.Fatalf("rotation should cover all %d themes, saw %d", len(LayoutThemes()), len(seen))
	}

	// 不同项目在同一天也会错开（避免所有首页长成同一版）。
	sameTheme := true
	theme := LayoutThemeForDay(uuid.New(), day).ID
	for i := 0; i < 12; i++ {
		if LayoutThemeForDay(uuid.New(), day).ID != theme {
			sameTheme = false
			break
		}
	}
	if sameTheme {
		t.Fatal("all projects ended up on the same theme for one day")
	}
}

// TestBuildModelInputCarriesThemePreference 确认主题偏好与右栏上下文真的进了模型输入（且可序列化）。
func TestBuildModelInputCarriesThemePreference(t *testing.T) {
	source, facts, keys := varietyFixture(t)
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	previous := Stored{
		Summary:  "上一版结论。",
		Sections: []LayoutSection{{Component: ComponentStatStrip, Emphasis: EmphasisCompact, Width: WidthFull, Height: HeightShort, Title: "计数"}},
		Aside:    []LayoutSection{{Component: ComponentCheckinBoard, Emphasis: EmphasisCompact, Width: WidthFull, Height: HeightShort, Title: "巡检", ItemIDs: []string{keys["alertCheck"]}}},
	}
	input := BuildModelInput(source, facts, previous, now)
	want := LayoutThemeForDay(source.ProjectID, now)
	if input.LayoutPreference.Theme != want.ID || input.LayoutPreference.Guidance != want.Guidance {
		t.Fatalf("model input should carry today's theme, got %+v", input.LayoutPreference)
	}
	if len(input.LayoutPreference.Themes) != len(LayoutThemes()) {
		t.Fatalf("model input should list all themes, got %d", len(input.LayoutPreference.Themes))
	}
	if len(input.PreviousAside) != 1 || input.PreviousAside[0].Title != "巡检" {
		t.Fatalf("previous aside not propagated: %+v", input.PreviousAside)
	}
	if input.Limits["max_aside_sections"] != maxAsideSections {
		t.Fatalf("rail limit missing from model input: %+v", input.Limits)
	}
	payload, err := json.Marshal(input)
	if err != nil {
		t.Fatalf("marshal model input: %v", err)
	}
	if !strings.Contains(string(payload), `"layout_preference"`) || !strings.Contains(string(payload), want.ID) {
		t.Fatalf("model input JSON lost the layout preference: %s", payload)
	}
}

// TestEvaluateRegeneratesOncePerDayWhenFactsStayQuiet 覆盖「按天换样」的边界：
func TestEvaluateRegeneratesOncePerDayWhenFactsStayQuiet(t *testing.T) {
	source, _, _ := varietyFixture(t)
	fingerprint := FingerprintSource(source)
	day := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	noon := day.Add(12 * time.Hour)
	stored := Stored{
		Summary: "磁盘异常，其余正常。",
		Sections: []LayoutSection{
			{Component: ComponentAttentionList, Emphasis: EmphasisPrimary, Width: WidthFull, Height: HeightNormal, Title: "需要处理"},
		},
	}
	today := snapshotWithRail(t, source, stored, noon)

	// 同一天内反复读取：不重复触发生成。
	for i := 0; i < 3; i++ {
		result := Evaluate(today, fingerprint, true, noon.Add(time.Duration(i)*time.Hour))
		if result.State != StateReady || result.Refreshing {
			t.Fatalf("same-day read %d should stay ready, got %+v", i, result)
		}
	}

	yesterday := today
	yesterday.GeneratedAt = noon.Add(-24 * time.Hour)
	yesterday.AttemptedAt = noon.Add(-24 * time.Hour)
	// 跨过 UTC 自然日边界：允许重新生成一次。
	result := Evaluate(yesterday, fingerprint, true, day.Add(time.Minute))
	if result.State != StateOutdated || !result.Refreshing {
		t.Fatalf("day rollover should refresh once, got %+v", result)
	}

	// 今天已经尝试过但失败了：当天不再重试（一天最多一次），事实没变就继续展示昨天的快照并保持 ready。
	failedToday := yesterday
	failedToday.AttemptFingerprint = fingerprint
	failedToday.ErrorCode = "timeout"
	failedToday.AttemptedAt = day.Add(2 * time.Minute)
	result = Evaluate(failedToday, fingerprint, true, day.Add(3*time.Hour))
	if result.State != StateReady || result.Refreshing {
		t.Fatalf("failed daily refresh must not retry the same day, got %+v", result)
	}

	// 第二天再允许一次（跨日后重新回到每日一次）。
	result = Evaluate(failedToday, fingerprint, true, day.Add(25*time.Hour))
	if result.State != StateOutdated || !result.Refreshing {
		t.Fatalf("next day should refresh again, got %+v", result)
	}

	// 已有的失败退避仍然生效：退避窗口内不发起新的生成。
	if backoff := Evaluate(failedToday, fingerprint, true, day.Add(2*time.Minute+RetryBackoff/2)); backoff.Refreshing {
		t.Fatalf("retry backoff should still apply, got %+v", backoff)
	}
}
