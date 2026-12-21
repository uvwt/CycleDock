package agent

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uvwt/CycleDock/internal/overview"
	"github.com/uvwt/CycleDock/internal/store"
)

// 本文件用受控 SSE 上游复现生产同规模输入（66 条目 / 8 消息 / 约 32KB）与同形态输出
// （4～6KB、finish_reason=stop），覆盖 layout_limit 的六个场景：
// ① 主区块超 10 → 确定性裁剪后落库；② 某组件重复超限 → 裁剪后落库；③ 右栏超 2 → 裁剪后落库；
// ④ 裁剪后仍不合法 → 如实失败并保留上次成功结果；⑤ 先超限后重试成功；⑥ 预算不足不重试。
// 全部证据来自本地 httptest 假上游，不取用任何模型凭据、不调用真实模型，属于模拟证据。

// layoutLimitAnswerLog 记录每次上游实际返回的答案字节数（4～6KB 输出形态的证据）。
type layoutLimitAnswerLog struct {
	mu    sync.Mutex
	sizes []int
}

func (l *layoutLimitAnswerLog) record(answer string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sizes = append(l.sizes, len(answer))
	return answer
}

func (l *layoutLimitAnswerLog) sizesSnapshot() []int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]int(nil), l.sizes...)
}

// layoutLimitPad 造一条定长中文字串，用来把输出撑到生产同量级（4～6KB）。
func layoutLimitPad(width int) string {
	runes := make([]rune, 0, width+3)
	for len(runes) < width {
		runes = append(runes, '摘', '要', '·')
	}
	return string(runes[:width])
}

func layoutLimitIDsByKind(input overview.ModelInput, kinds ...string) []string {
	ids := make([]string, 0, len(input.Items))
	for _, item := range input.Items {
		for _, kind := range kinds {
			if item.Kind == kind {
				ids = append(ids, item.ItemID)
				break
			}
		}
	}
	return ids
}

func layoutLimitAttention(title string, ids []string) map[string]any {
	return map[string]any{
		"component": "attention_list", "emphasis": "primary", "width": "full",
		"title": title, "hint": "", "item_ids": ids, "actions": []string{"open_card"},
	}
}

func layoutLimitRunning(title string, ids []string) map[string]any {
	return map[string]any{
		"component": "running_list", "emphasis": "secondary", "width": "full",
		"title": title, "hint": "", "item_ids": ids, "actions": []string{"open_card"},
	}
}

func layoutLimitStat(title string) map[string]any {
	return map[string]any{
		"component": "stat_strip", "emphasis": "compact", "width": "full",
		"title": title, "hint": "", "item_ids": []string{}, "actions": []string{},
	}
}

func layoutLimitMetric(title, key string) map[string]any {
	return map[string]any{
		"component": "metric_card", "emphasis": "primary", "width": "half", "height": "short",
		"title": title, "hint": "", "metric": key, "item_ids": []string{}, "actions": []string{},
	}
}

func layoutLimitProgress(title, key string) map[string]any {
	return map[string]any{
		"component": "progress_card", "emphasis": "secondary", "width": "half", "height": "short",
		"title": title, "hint": "", "progress": key, "item_ids": []string{}, "actions": []string{},
	}
}

func layoutLimitTextBlock(title, body string) map[string]any {
	return map[string]any{
		"component": "text_block", "emphasis": "secondary", "width": "half",
		"title": title, "hint": "", "body": body, "item_ids": []string{}, "actions": []string{},
	}
}

func layoutLimitBullets(title string, bullets ...string) map[string]any {
	return map[string]any{
		"component": "bullet_list", "emphasis": "compact", "width": "half",
		"title": title, "hint": "", "bullets": bullets, "item_ids": []string{}, "actions": []string{},
	}
}

// layoutLimitAnswer 用同一份 items 改写清单（来自合法的 good answer）拼出指定布局，
// 保证除了布局之外没有任何差别。
func layoutLimitAnswer(input overview.ModelInput, summary string, sections, aside []map[string]any) string {
	var doc map[string]any
	if err := json.Unmarshal([]byte(sameScaleGoodAnswer(input, summary)), &doc); err != nil {
		panic(err)
	}
	if aside == nil {
		aside = []map[string]any{}
	}
	doc["sections"] = sections
	doc["aside"] = aside
	raw, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// layoutLimitPaddedGoodAnswer 在合法 good answer 末尾补一块合规的 bullet_list，
// 让输出回到生产同量级（4～6KB）而不改变合法性。
func layoutLimitPaddedGoodAnswer(input overview.ModelInput, summary string) string {
	var doc map[string]any
	if err := json.Unmarshal([]byte(sameScaleGoodAnswer(input, summary)), &doc); err != nil {
		panic(err)
	}
	pad := layoutLimitPad(200)
	sections, _ := doc["sections"].([]any)
	doc["sections"] = append(sections, layoutLimitBullets("补充说明", pad, pad, pad))
	raw, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// layoutLimitExcessSectionsAnswer 造 14 块主区（超标只体现在总块数；放宽后主区上限是 12，
// attention_list 用 3 次正好在它自己的上限 3 之内），并按生产输出量级用 bullet_list 撑到 4～6KB。
func layoutLimitExcessSectionsAnswer(input overview.ModelInput, summary string) string {
	attention := layoutLimitIDsByKind(input, "fact", "message")
	running := layoutLimitIDsByKind(input, "running")
	// 主区加到 14 块后总长度会往上走，逐条填充相应收短，保证仍落在生产的 4～6KB 量级。
	pad := layoutLimitPad(130)
	sections := []map[string]any{
		layoutLimitAttention("先处理这些", attention[:1]),
		layoutLimitRunning("正在执行", running[:1]),
		layoutLimitStat("实时计数"),
		layoutLimitMetric("异常数", "critical"),
		layoutLimitMetric("待放行", "pending_approvals"),
		layoutLimitMetric("待验收", "review"),
		layoutLimitProgress("巡检健康", "checkin_healthy"),
		layoutLimitProgress("运行中", "running_elapsed"),
		layoutLimitTextBlock("本周重点", "## 重点\n- 先处理磁盘告警"),
		layoutLimitTextBlock("说明", "只做受控 Markdown 摘要。"),
		layoutLimitBullets("下一步", pad, pad, pad),
		layoutLimitBullets("再看一遍", "确认发布时间窗口"),
		layoutLimitAttention("第 13 块：超出主区总块数上限", attention[1:2]),
		layoutLimitAttention("第 14 块：超出主区总块数上限", attention[2:3]),
	}
	return layoutLimitAnswer(input, summary, sections, nil)
}

// layoutLimitRepeatedComponentAnswer 造「同一组件重复 5 次」（attention_list 的 max_sections
// 仍是 3，第 4 次就超限；裁剪后保留前 3 块，所以 dropped_sections=2）。
func layoutLimitRepeatedComponentAnswer(input overview.ModelInput, summary string) string {
	attention := layoutLimitIDsByKind(input, "fact", "message")
	running := layoutLimitIDsByKind(input, "running")
	sections := []map[string]any{
		layoutLimitAttention("待处理一", attention[0:1]),
		layoutLimitAttention("待处理二", attention[1:2]),
		layoutLimitAttention("待处理三", attention[2:3]),
		layoutLimitAttention("待处理四", attention[3:4]),
		layoutLimitAttention("待处理五（超出 max_sections）", attention[4:5]),
		layoutLimitRunning("正在执行", running[:1]),
		layoutLimitStat("实时计数"),
		layoutLimitMetric("异常数", "critical"),
		layoutLimitProgress("巡检健康", "checkin_healthy"),
	}
	return layoutLimitAnswer(input, summary, sections, nil)
}

// layoutLimitExcessAsideAnswer 造「右栏 3 块」（上限 2 块）。
func layoutLimitExcessAsideAnswer(input overview.ModelInput, summary string) string {
	attention := layoutLimitIDsByKind(input, "fact", "message")
	running := layoutLimitIDsByKind(input, "running")
	sections := []map[string]any{
		layoutLimitAttention("先处理这些", attention[:1]),
		layoutLimitRunning("正在执行", running[:1]),
		layoutLimitStat("实时计数"),
	}
	aside := []map[string]any{
		layoutLimitTextBlock("今日重点", "只留最需要看的一行。"),
		layoutLimitBullets("风险雷达", "磁盘告警", "待放行审批"),
		layoutLimitTextBlock("等你处理", "右栏第 3 块：超出上限。"),
	}
	return layoutLimitAnswer(input, summary, sections, aside)
}

// layoutLimitUnrepairableAnswer 造「总块数超限 + 保留块里仍有非法内容」的输出：
// 确定性裁剪能裁到 12 块，但留下来的 metric_card 用了不存在的指标键，必须仍被拒绝。
func layoutLimitUnrepairableAnswer(input overview.ModelInput, summary string) string {
	answer := layoutLimitExcessSectionsAnswer(input, summary)
	var doc map[string]any
	if err := json.Unmarshal([]byte(answer), &doc); err != nil {
		panic(err)
	}
	sections := doc["sections"].([]any)
	sections[3] = layoutLimitMetric("乱写指标", "made_up_metric")
	doc["sections"] = sections
	raw, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func layoutLimitSchemaMaxItems(t *testing.T, record streamCallRecord, key string) int {
	t.Helper()
	if record.Schema == nil {
		t.Fatalf("request must carry a structured output schema")
	}
	props, ok := record.Schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("schema missing properties: %+v", record.Schema)
	}
	entry, ok := props[key].(map[string]any)
	if !ok {
		t.Fatalf("schema missing %q: %+v", key, props)
	}
	value, ok := entry["maxItems"].(float64)
	if !ok {
		if intValue, okInt := entry["maxItems"].(int); okInt {
			return intValue
		}
		t.Fatalf("schema %s.maxItems missing: %+v", key, entry)
	}
	return int(value)
}

// assertLayoutLimitRequestShape 断言真实请求里带着这次要证明的约束：
// 产物 schema 的 maxItems 与校验常量一致、提示词写明三个上限、输入 Limits 表确实进了请求体。
func assertLayoutLimitRequestShape(t *testing.T, record streamCallRecord, label string) {
	t.Helper()
	// 放宽后的上限：主区 12 块（原 10），右栏仍 2 块。
	if got := layoutLimitSchemaMaxItems(t, record, "sections"); got != 12 {
		t.Fatalf("%s: schema sections.maxItems=%d, want 12", label, got)
	}
	if got := layoutLimitSchemaMaxItems(t, record, "aside"); got != 2 {
		t.Fatalf("%s: schema aside.maxItems=%d, want 2", label, got)
	}
	for _, want := range []string{
		"sections at most 12 blocks",
		"aside at most 2 blocks",
		"a component may appear at most its own max_sections times",
		"Per-component repeat cap:",
		"attention_list 3",
	} {
		if !strings.Contains(record.System, want) {
			t.Fatalf("%s: system prompt missing cap %q", label, want)
		}
	}
	if record.Input.Limits["max_sections"] != 12 || record.Input.Limits["max_aside_sections"] != 2 {
		t.Fatalf("%s: input limits map missing caps: %+v", label, record.Input.Limits)
	}
}

// 场景 ①：主区块超上限（放宽后是 12，这里给 14 块）。裁剪在本地完成，只花一次请求就落库
// （这是「修复前失败、修复后落库」里修复后的那一半）。
func TestStreamingLayoutLimitTrimsExcessSectionsAndPersists(t *testing.T) {
	env := newSameScaleOverviewEnv(t, 180)
	probe := &overviewStreamProbe{}
	sizes := &layoutLimitAnswerLog{}
	const goodSummary = "裁剪后落库的同规模合成概要"
	var answer string
	probe.setScript(func(_ int, input overview.ModelInput) string {
		answer = layoutLimitExcessSectionsAnswer(input, goodSummary)
		return sizes.record(answer)
	})
	server := newOverviewStreamServer(t, probe)
	defer server.Close()
	env.setRoutes(t, server.URL)

	snapshot := env.refresh(t)
	if probe.count() != 1 {
		t.Fatalf("确定性裁剪必须在本地完成，不得追加请求, got %d calls", probe.count())
	}
	if snapshot.ErrorCode != "" || snapshot.FailureCount != 0 || snapshot.Summary != goodSummary {
		t.Fatalf("裁剪后必须真的落库成功, got %+v\n%s", snapshot, env.logs.String())
	}
	records := probe.records()
	assertSameScaleSchema(t, records[0], "first request")
	assertLayoutLimitRequestShape(t, records[0], "first request")
	if len(records[0].Input.Items) != 66 || len(records[0].Input.ContextMessages) != 8 {
		t.Fatalf("same-scale fixture drifted: items=%d messages=%d", len(records[0].Input.Items), len(records[0].Input.ContextMessages))
	}
	if len(records[0].Payload) < 32000 || len(records[0].Payload) > overview.MaxModelInputBytes {
		t.Fatalf("same-scale payload bytes=%d outside production-sized range", len(records[0].Payload))
	}
	outputSizes := sizes.sizesSnapshot()
	if len(outputSizes) != 1 || outputSizes[0] < 4000 || outputSizes[0] > 6200 {
		t.Fatalf("output size %v outside production-shaped 4~6KB range", outputSizes)
	}
	// 把「生产输出体积 ↔ 主区块数」的对应关系留成可核实的证据：这就是放宽 10→12 的依据。
	blocks := strings.Count(answer, `"component":`)
	if blocks != 14 {
		t.Fatalf("same-scale 夹具主区块数=%d, want 14", blocks)
	}
	t.Logf("same-scale 超限输出：%d 字节 / %d 块主区；生产三次失败分别是 4398 / 5481 / 5824 字节", outputSizes[0], blocks)
	line := env.waitLogLine(t, "parse_kind=layout_trim")
	for _, want := range []string{
		"parse_kind=layout_trim",
		"parse_repair=layout_trim",
		// 触发点必须能指认到具体上限，否则线上仍旧看不出超的是总块数还是右栏。
		"parse_limit=section_total",
		"dropped_sections=2",
		"parse_recovered=true",
		"finish_reason=stop",
		fmt.Sprintf("output_bytes=%d", outputSizes[0]),
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("裁剪成功日志缺少 %q: %s", want, line)
		}
	}
	// 落库的布局必须是裁到 12 块之后的那份：超出的第 13、14 块不再出现，保留的块仍在。
	view := renderOverviewForTest(t, store.New(env.pool), env.workspaceID, env.projectID)
	if view.State != overview.StateReady || view.SummarySource != "ai" || view.Summary != goodSummary {
		t.Fatalf("reopened read must use the trimmed persisted overview, got %+v", view)
	}
	textBlocks := 0
	for _, section := range view.Layout.Sections {
		if strings.Contains(section.Title, "超出主区总块数上限") {
			t.Fatalf("被裁掉的第 13、14 块不应出现在落库布局: %+v", section)
		}
		if fmt.Sprintf("%s", section.Component) == "text_block" {
			textBlocks++
		}
	}
	if textBlocks != 2 {
		t.Fatalf("保留的两块 text_block 应当落库, got %d", textBlocks)
	}
}

// 场景 ②：某组件重复超限（attention_list 5 次 > 它的 max_sections 3）。
func TestStreamingLayoutLimitTrimsRepeatedComponentAndPersists(t *testing.T) {
	env := newSameScaleOverviewEnv(t, 180)
	probe := &overviewStreamProbe{}
	sizes := &layoutLimitAnswerLog{}
	const goodSummary = "重复组件裁剪后落库的同规模合成概要"
	probe.setScript(func(_ int, input overview.ModelInput) string {
		return sizes.record(layoutLimitRepeatedComponentAnswer(input, goodSummary))
	})
	server := newOverviewStreamServer(t, probe)
	defer server.Close()
	env.setRoutes(t, server.URL)

	snapshot := env.refresh(t)
	if probe.count() != 1 {
		t.Fatalf("组件重复超限应当本地裁剪，不得追加请求, got %d calls", probe.count())
	}
	if snapshot.ErrorCode != "" || snapshot.Summary != goodSummary {
		t.Fatalf("裁剪后必须落库成功, got %+v", snapshot)
	}
	assertLayoutLimitRequestShape(t, probe.records()[0], "first request")
	line := env.waitLogLine(t, "parse_kind=layout_trim")
	for _, want := range []string{
		"parse_limit=component_repeat",
		"parse_limit_component=attention_list",
		"dropped_sections=2",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("组件重复裁剪日志缺少 %q: %s", want, line)
		}
	}
}

// 场景 ③：右栏超 2 块。
func TestStreamingLayoutLimitTrimsExcessAsideAndPersists(t *testing.T) {
	env := newSameScaleOverviewEnv(t, 180)
	probe := &overviewStreamProbe{}
	const goodSummary = "右栏裁剪后落库的同规模合成概要"
	probe.setScript(func(_ int, input overview.ModelInput) string {
		return layoutLimitExcessAsideAnswer(input, goodSummary)
	})
	server := newOverviewStreamServer(t, probe)
	defer server.Close()
	env.setRoutes(t, server.URL)

	snapshot := env.refresh(t)
	if probe.count() != 1 {
		t.Fatalf("右栏超限应当本地裁剪，不得追加请求, got %d calls", probe.count())
	}
	if snapshot.ErrorCode != "" || snapshot.Summary != goodSummary {
		t.Fatalf("裁剪后必须落库成功, got %+v", snapshot)
	}
	line := env.waitLogLine(t, "parse_kind=layout_trim")
	for _, want := range []string{"parse_limit=aside_total", "dropped_sections=1"} {
		if !strings.Contains(line, want) {
			t.Fatalf("右栏裁剪日志缺少 %q: %s", want, line)
		}
	}
}

// 场景 ④：裁剪后仍不合法（保留块里还有非法指标键）。裁剪不放宽校验，
// 有界重试也救不回来时如实失败，并保留上次成功结果；日志要同时给出触发上限、裁剪动作与残留原因。
func TestStreamingLayoutLimitUnrepairableFailsAndPreservesLastSuccess(t *testing.T) {
	env := newSameScaleOverviewEnv(t, 180)
	probe := &overviewStreamProbe{}
	const firstSummary = "上一次成功的同规模合成概要"
	probe.setScript(func(call int, input overview.ModelInput) string {
		if call == 1 {
			return layoutLimitPaddedGoodAnswer(input, firstSummary)
		}
		return layoutLimitUnrepairableAnswer(input, "裁剪后仍不合规的同规模合成概要")
	})
	server := newOverviewStreamServer(t, probe)
	defer server.Close()
	env.setRoutes(t, server.URL)

	first := env.refresh(t)
	if first.ErrorCode != "" || first.Summary != firstSummary {
		t.Fatalf("第一次生成应当成功, got %+v", first)
	}
	firstItems, firstLayout, firstAt := first.ItemsJSON, first.LayoutJSON, first.GeneratedAt

	insertOverviewComment(t, env.pool, env.workspaceID, env.dialogIDs[0], env.humanID, "裁剪失败用例的新可见消息")
	second := env.refresh(t)
	if probe.count() != 3 {
		t.Fatalf("首次失败后只允许一次有界重试（1+1+1 次调用）, got %d", probe.count())
	}
	if second.ErrorCode != "invalid_output" || second.FailureCount != 1 {
		t.Fatalf("裁剪后仍不合规必须如实失败, got %+v", second)
	}
	if second.Summary != first.Summary || second.ItemsJSON != firstItems || second.LayoutJSON != firstLayout || !second.GeneratedAt.Equal(firstAt) {
		t.Fatalf("失败必须保留上次成功结果")
	}
	records := probe.records()
	if records[1].Payload != records[2].Payload || !reflect.DeepEqual(records[1].Schema, records[2].Schema) {
		t.Fatalf("重试请求必须与首次请求除纠正说明外逐字节一致")
	}
	if strings.Contains(records[1].System, overview.OverviewLayoutRetryInstruction) {
		t.Fatalf("首次请求不应携带纠正说明")
	}
	if !strings.Contains(records[2].System, overview.OverviewLayoutRetryInstruction) {
		t.Fatalf("重试请求必须携带 layout 纠正说明")
	}
	line := env.waitLogLine(t, "parse_retry=layout_limit,retry_rejected")
	for _, want := range []string{
		"parse_kind=layout_limit",
		"parse_limit=section_total",
		"parse_repair=layout_trim",
		"dropped_sections=2",
		"parse_residual=layout_field",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("失败日志缺少 %q: %s", want, line)
		}
	}
}

// 场景 ⑤：先超限、裁剪救不回，用一次有界重试把概要补回来并落库。
func TestStreamingLayoutLimitRetriesOnceAndRecovers(t *testing.T) {
	env := newSameScaleOverviewEnv(t, 180)
	probe := &overviewStreamProbe{}
	sizes := &layoutLimitAnswerLog{}
	const goodSummary = "重试恢复的同规模合成概要"
	probe.setScript(func(call int, input overview.ModelInput) string {
		if call == 1 {
			return layoutLimitUnrepairableAnswer(input, "裁剪后仍不合规的同规模合成概要")
		}
		return sizes.record(layoutLimitPaddedGoodAnswer(input, goodSummary))
	})
	server := newOverviewStreamServer(t, probe)
	defer server.Close()
	env.setRoutes(t, server.URL)

	snapshot := env.refresh(t)
	if probe.count() != 2 {
		t.Fatalf("超限裁剪救不回时必须恰好重试一次, got %d calls", probe.count())
	}
	if snapshot.ErrorCode != "" || snapshot.FailureCount != 0 || snapshot.Summary != goodSummary {
		t.Fatalf("重试恢复后必须落库成功, got %+v\n%s", snapshot, env.logs.String())
	}
	records := probe.records()
	assertLayoutLimitRequestShape(t, records[0], "first request")
	assertLayoutLimitRequestShape(t, records[1], "retry request")
	if records[0].Payload != records[1].Payload || !reflect.DeepEqual(records[0].Schema, records[1].Schema) {
		t.Fatalf("重试请求必须复用同一份输入与 schema")
	}
	if strings.Contains(records[0].System, overview.OverviewLayoutRetryInstruction) {
		t.Fatalf("首次请求不应携带纠正说明")
	}
	if !strings.Contains(records[1].System, overview.OverviewLayoutRetryInstruction) {
		t.Fatalf("重试请求必须携带 layout 纠正说明")
	}
	outputSizes := sizes.sizesSnapshot()
	if len(outputSizes) != 1 || outputSizes[0] < 4000 || outputSizes[0] > 6400 {
		t.Fatalf("重试恢复的输出应在生产量级 4~6KB, got %v", outputSizes)
	}
	line := env.waitLogLine(t, "retry_repair=layout_trim")
	if !strings.Contains(line, "parse_retry=layout_limit,retry_recovered") ||
		!strings.Contains(line, "retry_limit=section_total") ||
		!strings.Contains(line, "retry_dropped_sections=2") {
		t.Fatalf("恢复日志应保留触发重试那次的裁剪证据: %s", line)
	}
	view := renderOverviewForTest(t, store.New(env.pool), env.workspaceID, env.projectID)
	if view.State != overview.StateReady || view.SummarySource != "ai" || view.Summary != goodSummary {
		t.Fatalf("reopened read should use persisted retry result, got %+v", view)
	}
}

// 场景 ⑥：剩余预算不足一次完整生成时不重试（共享同一个重试预算），按首次拒绝记失败并保留上次成功。
func TestStreamingLayoutLimitSkipsRetryWhenBudgetInsufficient(t *testing.T) {
	env := newSameScaleOverviewEnv(t, 180)
	probe := &overviewStreamProbe{}
	const firstSummary = "预算不足前保留的同规模合成概要"
	probe.setScript(func(call int, input overview.ModelInput) string {
		if call == 1 {
			return layoutLimitPaddedGoodAnswer(input, firstSummary)
		}
		return layoutLimitUnrepairableAnswer(input, "预算不足时的超限输出")
	})
	server := newOverviewStreamServer(t, probe)
	defer server.Close()
	env.setRoutes(t, server.URL)

	first := env.refresh(t)
	if first.ErrorCode != "" || first.Summary != firstSummary {
		t.Fatalf("第一次生成应当成功, got %+v", first)
	}
	firstItems, firstLayout := first.ItemsJSON, first.LayoutJSON

	insertOverviewComment(t, env.pool, env.workspaceID, env.dialogIDs[0], env.humanID, "预算不足用例的新可见消息")
	// 总预算压到 10s（低于重试最小剩余预算 45s）：首次拒绝后不应再发第二次请求。
	env.dispatcher.overviewTimeout = 10 * time.Second
	second := env.refresh(t)
	if probe.count() != 2 {
		t.Fatalf("预算不足必须跳过重试（1+1 次调用）, got %d", probe.count())
	}
	if second.ErrorCode != "invalid_output" || second.FailureCount != 1 {
		t.Fatalf("跳过重试后仍应按首次拒绝失败, got %+v", second)
	}
	if second.Summary != first.Summary || second.ItemsJSON != firstItems || second.LayoutJSON != firstLayout {
		t.Fatalf("跳过重试的失败必须保留上次成功结果")
	}
	line := env.waitLogLine(t, "parse_retry=layout_limit,retry_skipped_budget")
	for _, want := range []string{"parse_kind=layout_limit", "parse_limit=section_total", "parse_repair=layout_trim"} {
		if !strings.Contains(line, want) {
			t.Fatalf("跳过重试日志缺少 %q: %s", want, line)
		}
	}
}
