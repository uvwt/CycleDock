package overview

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/store"
)

// snapshotWithLayout 与 snapshotFor 相同，但按新布局文档（含 intro）保存，用来验证放宽后的组件与文本。
func snapshotWithLayout(t *testing.T, source store.ProjectOverviewSource, stored Stored, generatedAt time.Time) store.ProjectOverviewSnapshot {
	t.Helper()
	fingerprint := FingerprintSource(source)
	layout := StoredLayout{Version: LayoutVersion, Intro: stored.Intro, Sections: stored.Sections}
	return store.ProjectOverviewSnapshot{
		Exists:              true,
		ComputedFingerprint: fingerprint,
		AttemptFingerprint:  fingerprint,
		Summary:             stored.Summary,
		ItemsJSON:           mustJSON(t, stored.Items),
		RoutineJSON:         mustJSON(t, stored.RoutineNotes),
		LayoutJSON:          mustJSON(t, layout),
		GeneratedAt:         generatedAt,
	}
}

func TestSanitizeMarkdownWhitelistAndDegradesUnsafeLinks(t *testing.T) {
	alert := newCard("ongoing", "active", "磁盘巡检")
	alert.Health = "critical"
	discussion := newCard("discussion", "active", "发布讨论")
	eventID := uuid.New()
	discussion.Messages = []store.OverviewMessage{{EventID: eventID, Sequence: 1, AuthorKind: "human", Content: "hi", CreatedAt: alert.UpdatedAt}}
	source := newSource(alert, discussion)
	resolver := buildMarkdownResolver(source)
	project := source.ProjectID.String()
	discussionID := discussion.ID.String()

	// 允许的受限 Markdown：标题、列表、加粗、行内代码、站内链接（含真实消息锚点）原样保留。
	allowed := fmt.Sprintf("## 本周重点\n- **先处理**磁盘告警\n- 入口 `overview`\n- 见 [会话](/chat/%s/%s) 与 [回复](/chat/%s/%s?event=%s)", project, discussionID, project, discussionID, eventID.String())
	got, err := sanitizeMarkdown("section body", allowed, maxTextBlockRunes, resolver)
	if err != nil {
		t.Fatalf("allowed markdown rejected: %v", err)
	}
	for _, want := range []string{"## 本周重点", "- **先处理**磁盘告警", "`overview`", "[会话](/chat/" + project + "/" + discussionID + ")", "?event=" + eventID.String()} {
		if !strings.Contains(got, want) {
			t.Fatalf("whitelist markdown lost %q in %q", want, got)
		}
	}

	// 解析不到真实卡片/消息的站内链接降级为纯文字标签，不保留可点链接。
	cases := map[string]string{
		"unknown card":  fmt.Sprintf("[幽灵](/chat/%s/%s)", project, uuid.New().String()),
		"wrong project": fmt.Sprintf("[越权](/chat/%s/%s)", uuid.New().String(), discussionID),
		"wrong section": fmt.Sprintf("[错区](/plans/%s/%s)", project, discussionID),
		"bad event":     fmt.Sprintf("[坏锚点](/chat/%s/%s?event=not-a-uuid)", project, discussionID),
		"unknown event": fmt.Sprintf("[坏锚点](/chat/%s/%s?event=%s)", project, discussionID, uuid.New().String()),
	}
	for name, input := range cases {
		out, err := sanitizeMarkdown("section body", input, maxTextBlockRunes, resolver)
		if err != nil {
			t.Fatalf("%s should degrade instead of failing: %v", name, err)
		}
		if strings.Contains(out, "](") || strings.Contains(out, "/chat/") || strings.Contains(out, "/plans/") {
			t.Fatalf("%s leaked a link: %q", name, out)
		}
		if strings.TrimSpace(out) == "" {
			t.Fatalf("%s dropped the label entirely: %q", name, out)
		}
	}

	// 原始 HTML、脚本协议、外部 URL、图片、样式属性一律整体拒绝。
	rejected := map[string]string{
		"html tag":       "正常文字 <img src=x onerror=alert(1)> 后面",
		"script tag":     "<script>alert(2)</script>",
		"external link":  "[外链](https://evil.example/x)",
		"protocol link":  "[协议](//evil.example/x)",
		"javascript url": "[脚本](javascript:alert(1))",
		"data url":       "[数据](data:text/html;base64,PHNjcmlwdD4=)",
		"image":          "![图](x)",
		"style attr":     "<span style=\"color:red\">x</span>",
		"code fence":     "```js\nalert(1)\n```",
		"entity escape":  "&#60;script&#62;",
	}
	for name, input := range rejected {
		if out, err := sanitizeMarkdown("section body", input, maxTextBlockRunes, resolver); err == nil {
			t.Fatalf("%s must be rejected, got %q", name, out)
		}
	}

	// 超长输入被裁剪到上限（含省略号），不会无界渲染。
	long, err := sanitizeMarkdown("section body", strings.Repeat("长", 900), maxTextBlockRunes, resolver)
	if err != nil {
		t.Fatalf("long text should be truncated, not rejected: %v", err)
	}
	if runes := []rune(long); len(runes) > maxTextBlockRunes+1 {
		t.Fatalf("long text not truncated: %d runes", len(runes))
	}
}

func TestParseModelOutputAcceptsNewComponentsAndRejectsViolations(t *testing.T) {
	alert := newCard("ongoing", "active", "磁盘巡检")
	alert.Health = "critical"
	healthy := newCard("ongoing", "active", "备份巡检")
	healthy.Health = "healthy"
	discussion := newCard("discussion", "active", "发布讨论")
	eventID := uuid.New()
	discussion.Messages = []store.OverviewMessage{{EventID: eventID, Sequence: 1, AuthorKind: "human", Content: "hi", CreatedAt: alert.UpdatedAt}}
	source := newSource(alert, healthy, discussion)
	facts := BuildFacts(source)
	checkinKey := idPrefixCheckin + healthy.ID.String()
	project := source.ProjectID.String()

	valid := fmt.Sprintf(`{
		"summary": "磁盘异常先处理，巡检其余正常。",
		"intro": "**先处理**磁盘告警；详见 [发布讨论](/chat/%s/%s)。",
		"items": [],
		"sections": [
			{"component":"metric_card","emphasis":"primary","width":"half","height":"short","title":"异常数","hint":"","metric":"critical","item_ids":[],"actions":[]},
			{"component":"progress_card","emphasis":"secondary","width":"half","height":"short","title":"巡检健康","hint":"","progress":"checkin_healthy","item_ids":[],"actions":[]},
			{"component":"text_block","emphasis":"secondary","width":"half","title":"说明","hint":"","body":"## 本周重点\n- **先处理**磁盘告警\n- 入口说明","item_ids":[],"actions":[]},
			{"component":"bullet_list","emphasis":"compact","width":"half","title":"下一步","hint":"","bullets":["放行清理脚本","查看 [回复](/chat/%s/%s?event=%s)"],"item_ids":[],"actions":[]},
			{"component":"attention_list","emphasis":"primary","title":"需要先处理","hint":"","item_ids":[%q],"actions":["open_card","open_message"]},
			{"component":"timeline","emphasis":"secondary","title":"近期动态","hint":"","item_ids":[%q],"actions":["open_card"]},
			{"component":"checkin_board","emphasis":"secondary","title":"巡检状态","hint":"","item_ids":[%q],"actions":["open_card"]},
			{"component":"stat_strip","emphasis":"compact","title":"实时计数","hint":"","item_ids":[],"actions":[]}
		],
		"routine_notes": []
	}`, project, discussion.ID.String(), project, discussion.ID.String(), eventID.String(), facts[0].Key, routineKeyFor(healthy), checkinKey)

	stored, err := ParseModelOutput(valid, source, facts)
	if err != nil {
		t.Fatalf("valid v2 layout rejected: %v", err)
	}
	if len(stored.Sections) != 8 || !strings.Contains(stored.Intro, "[发布讨论](/chat/"+project+"/"+discussion.ID.String()+")") {
		t.Fatalf("unexpected stored v2 layout: %+v", stored)
	}
	if stored.Sections[0].Metric != "critical" || stored.Sections[1].Progress != "checkin_healthy" {
		t.Fatalf("metric/progress keys not kept: %+v", stored.Sections[:2])
	}
	if stored.Sections[0].Width != WidthHalf || stored.Sections[0].Height != HeightShort {
		t.Fatalf("width/height not kept: %+v", stored.Sections[0])
	}
	if len(stored.Sections[3].Bullets) != 2 || stored.Sections[3].Body != "" {
		t.Fatalf("bullets not parsed: %+v", stored.Sections[3])
	}

	// 越界与非法输入整体拒绝，由上层回退程序布局。
	invalid := map[string]string{
		"unknown metric key":   `{"component":"metric_card","emphasis":"primary","title":"瞎写","metric":"made_up_metric","item_ids":[],"actions":[]}`,
		"unknown progress key": `{"component":"progress_card","emphasis":"secondary","title":"瞎写","progress":"made_up_progress","item_ids":[],"actions":[]}`,
		"too many bullets":     `{"component":"bullet_list","emphasis":"compact","title":"要点","bullets":["1","2","3","4","5","6","7"],"item_ids":[],"actions":[]}`,
		"bad width":            `{"component":"text_block","emphasis":"secondary","width":"wide","title":"说明","body":"正文","item_ids":[],"actions":[]}`,
		"bad height":           `{"component":"text_block","emphasis":"secondary","height":"huge","title":"说明","body":"正文","item_ids":[],"actions":[]}`,
		"empty body":           `{"component":"text_block","emphasis":"secondary","title":"说明","body":"   ","item_ids":[],"actions":[]}`,
		"html in body":         `{"component":"text_block","emphasis":"secondary","title":"说明","body":"<img src=x onerror=alert(1)>","item_ids":[],"actions":[]}`,
		"external link":        `{"component":"text_block","emphasis":"secondary","title":"说明","body":"[外链](https://evil.example/x)","item_ids":[],"actions":[]}`,
		"action on text":       `{"component":"text_block","emphasis":"secondary","title":"说明","body":"正文","item_ids":[],"actions":["open_card"]}`,
	}
	for name, section := range invalid {
		raw := fmt.Sprintf(`{"summary":"磁盘异常先处理。","intro":"","items":[],"sections":[%s],"routine_notes":[]}`, section)
		if out, err := ParseModelOutput(raw, source, facts); err == nil {
			t.Fatalf("%s must be rejected, got %+v", name, out)
		}
	}
}

func TestRenderNewComponentsUseBackendNumbersAndSanitizedText(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	alert := newCard("ongoing", "active", "磁盘巡检")
	alert.Health = "critical"
	alert.LastCheckinAt = now.Add(-5 * time.Minute)
	healthy := newCard("ongoing", "active", "备份巡检")
	healthy.Health = "healthy"
	healthy.LastCheckinAt = now.Add(-10 * time.Minute)
	discussion := newCard("discussion", "active", "发布讨论")
	eventID := uuid.New()
	discussion.Messages = []store.OverviewMessage{{EventID: eventID, Sequence: 1, AuthorKind: "human", Content: "hi", CreatedAt: alert.UpdatedAt}}
	source := newSource(alert, healthy, discussion)
	facts := BuildFacts(source)
	project := source.ProjectID.String()
	checkinKey := idPrefixCheckin + healthy.ID.String()

	ghostID := uuid.New()
	stored := Stored{
		Summary: "模型概要",
		Intro:   fmt.Sprintf("**先处理**磁盘告警；详见 [发布讨论](/chat/%s/%s)。", project, discussion.ID.String()),
		Items: []StoredItem{
			{Key: facts[0].Key, FactKey: facts[0].Key, CardID: alert.ID.String(), Title: "模型标题：磁盘告急", NextStep: "先确认写入"},
		},
		Sections: []LayoutSection{
			{Component: ComponentMetricCard, Emphasis: EmphasisPrimary, Width: WidthHalf, Height: HeightShort, Title: "异常数", Metric: "critical"},
			{Component: ComponentProgressCard, Emphasis: EmphasisSecondary, Width: WidthHalf, Height: HeightShort, Title: "巡检健康", Progress: "checkin_healthy"},
			// 旧快照/坏快照可能带着未知指标键与未解析链接：渲染时必须丢弃或降级，不渲染编造数字。
			{Component: ComponentMetricCard, Emphasis: EmphasisSecondary, Title: "幽灵数字", Metric: "made_up_metric"},
			{Component: ComponentTextBlock, Emphasis: EmphasisSecondary, Width: WidthHalf, Title: "编排说明", Body: fmt.Sprintf("## 本周\n- **先处理**磁盘告警\n- 见 [会话](/chat/%s/%s) 与 [幽灵](/chat/%s/%s)", project, discussion.ID.String(), project, ghostID.String())},
			{Component: ComponentBulletList, Emphasis: EmphasisSecondary, Width: WidthHalf, Title: "要点", Bullets: []string{"放行清理脚本", "查看 [回复](/chat/" + project + "/" + discussion.ID.String() + "?event=" + eventID.String() + ")"}},
			{Component: ComponentAttentionList, Emphasis: EmphasisPrimary, Title: "需要先处理", ItemIDs: []string{facts[0].Key}, Actions: []string{ActionOpenCard}},
			{Component: ComponentTimeline, Emphasis: EmphasisSecondary, Title: "近期动态", ItemIDs: []string{checkinKey}, Actions: []string{ActionOpenCard}},
		},
		RoutineNotes: []StoredRoutineNote{},
	}
	view := Render(source, snapshotWithLayout(t, source, stored, now.Add(-time.Minute)), true, now)
	if view.State != StateReady || view.Layout.Source != LayoutSourceAI {
		t.Fatalf("matching v2 layout should be used: %+v", view)
	}
	if !strings.Contains(view.Layout.Intro, "[发布讨论](/chat/"+project+"/"+discussion.ID.String()+")") {
		t.Fatalf("intro markdown not rendered: %q", view.Layout.Intro)
	}

	metrics := sectionByComponent(view, ComponentMetricCard)
	if len(metrics) != 1 {
		t.Fatalf("unknown metric key section must be dropped: %+v", metrics)
	}
	if metrics[0].Metric == nil || metrics[0].Metric.Key != "critical" || metrics[0].Metric.Value != view.Counts.Critical {
		t.Fatalf("metric card must use backend-computed value: %+v", metrics[0].Metric)
	}
	if metrics[0].Width != WidthHalf || metrics[0].Height != HeightShort {
		t.Fatalf("width/height must survive render: %+v", metrics[0])
	}

	progress := sectionByComponent(view, ComponentProgressCard)
	if len(progress) != 1 || progress[0].Progress == nil {
		t.Fatalf("progress card missing: %+v", progress)
	}
	if progress[0].Progress.Kind != "ratio" || progress[0].Progress.Percent == nil {
		t.Fatalf("checkin_healthy progress should be a backend-computed ratio: %+v", progress[0].Progress)
	}
	if *progress[0].Progress.Percent < 0 || *progress[0].Progress.Percent > 100 {
		t.Fatalf("percent out of range: %d", *progress[0].Progress.Percent)
	}

	text := sectionByComponent(view, ComponentTextBlock)
	if len(text) != 1 {
		t.Fatalf("text block missing: %+v", text)
	}
	if !strings.Contains(text[0].Body, "## 本周") || !strings.Contains(text[0].Body, "**先处理**") {
		t.Fatalf("allowed markdown lost: %q", text[0].Body)
	}
	if !strings.Contains(text[0].Body, "[会话](/chat/"+project+"/"+discussion.ID.String()+")") {
		t.Fatalf("real site link lost: %q", text[0].Body)
	}
	if strings.Contains(text[0].Body, ghostID.String()) || strings.Contains(text[0].Body, "[幽灵](") {
		t.Fatalf("unresolved link must degrade to label: %q", text[0].Body)
	}

	bullets := sectionByComponent(view, ComponentBulletList)
	if len(bullets) != 1 || len(bullets[0].Bullets) != 2 || !strings.Contains(bullets[0].Bullets[1], "?event="+eventID.String()) {
		t.Fatalf("bullets not rendered with resolved link: %+v", bullets)
	}

	timeline := sectionByComponent(view, ComponentTimeline)
	if len(timeline) != 1 || len(timeline[0].Items) != 1 || timeline[0].Items[0].Key != checkinKey {
		t.Fatalf("timeline must resolve cited real items: %+v", timeline)
	}

	// 模型没提到的真实异常（待确认等）仍由程序补回，不因模型只挑了一半而消失。
	found := false
	for _, section := range view.Layout.Sections {
		for _, item := range section.Items {
			if item.Key == facts[0].Key {
				found = true
				if item.Status != StatusCritical {
					t.Fatalf("status must stay backend truth: %+v", item)
				}
			}
		}
	}
	if !found {
		t.Fatalf("critical fact vanished from layout: %+v", sectionTitles(view))
	}
}

func routineKeyFor(card store.OverviewCard) string {
	return idPrefixRoutine + card.ID.String()
}
