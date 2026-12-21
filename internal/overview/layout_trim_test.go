package overview

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/store"
)

// 本文件钉住「布局超过硬上限」这条路径的确定性裁剪语义：
//   - 裁剪规则与顺序固定，只丢多余区块，不改动模型写的其它字段；
//   - 裁剪后仍然走同一套严格校验，救不回的输出照旧被如实拒绝；
//   - 提示词、纠正说明与 schema 里的上限与校验侧常量同源。

// layoutTrimFixture 造一份最小可用的候选集：四个讨论各带一条可见消息，提供 4 个真实条目
// id（attention_list 只能引用这些真实 id，不能凭空补）。
func layoutTrimFixture() (store.ProjectOverviewSource, []Fact, []string) {
	cards := make([]store.OverviewCard, 0, 4)
	for i := 0; i < 4; i++ {
		card := newCard("discussion", "active", fmt.Sprintf("讨论 %d", i))
		card.Messages = []store.OverviewMessage{{
			EventID: uuid.New(), Sequence: 3, AuthorKind: "human",
			Content: fmt.Sprintf("第 %d 条消息", i), CreatedAt: card.UpdatedAt,
		}}
		cards = append(cards, card)
	}
	source := newSource(cards...)
	facts := BuildFacts(source)
	// 讨论消息在候选集里以 message:<card_id> 的形式存在（不是事实事实体），
	// attention_list 只能引用这些真实 id。
	ids := make([]string, 0, len(cards))
	for _, card := range cards {
		ids = append(ids, idPrefixMessage+card.ID.String())
	}
	return source, facts, ids
}

func trimTextBlock(title, body string) map[string]any {
	return map[string]any{
		"component": "text_block", "emphasis": "secondary", "width": "half",
		"title": title, "hint": "", "body": body, "item_ids": []string{}, "actions": []string{},
	}
}

func trimBulletList(title string, bullets ...string) map[string]any {
	return map[string]any{
		"component": "bullet_list", "emphasis": "compact", "width": "half",
		"title": title, "hint": "", "bullets": bullets, "item_ids": []string{}, "actions": []string{},
	}
}

func trimStatStrip(title string) map[string]any {
	return map[string]any{
		"component": "stat_strip", "emphasis": "compact", "width": "full",
		"title": title, "hint": "", "item_ids": []string{}, "actions": []string{},
	}
}

func trimMetricCard(title, key string) map[string]any {
	return map[string]any{
		"component": "metric_card", "emphasis": "primary", "width": "half", "height": "short",
		"title": title, "hint": "", "metric": key, "item_ids": []string{}, "actions": []string{},
	}
}

func trimProgressCard(title, key string) map[string]any {
	return map[string]any{
		"component": "progress_card", "emphasis": "secondary", "width": "half", "height": "short",
		"title": title, "hint": "", "progress": key, "item_ids": []string{}, "actions": []string{},
	}
}

func trimAttentionList(title string, ids ...string) map[string]any {
	return map[string]any{
		"component": "attention_list", "emphasis": "primary", "width": "full",
		"title": title, "hint": "", "item_ids": ids, "actions": []string{"open_card"},
	}
}

// renderTrimOutput 把区块序列化成模型输出的形态；aside 为 nil 时下发空右栏。
func renderTrimOutput(t *testing.T, sections, aside []map[string]any) string {
	t.Helper()
	asideValue := aside
	if asideValue == nil {
		asideValue = []map[string]any{}
	}
	return mustJSON(t, map[string]any{
		"summary":       "合成概要：布局超限裁剪用例。",
		"intro":         "裁剪用例的隔离基准。",
		"items":         []any{},
		"routine_notes": []any{},
		"sections":      sections,
		"aside":         asideValue,
	})
}

// twelveSections 造 12 块全部合规的主区：每块都在自身 max_sections 之内，
// 超出的只是主区总块数。裁剪必须按顺序丢掉最后两块。
func twelveSections(ids []string) []map[string]any {
	return []map[string]any{
		trimAttentionList("先处理这些", ids[0]),
		trimMetricCard("异常数", "critical"),
		trimMetricCard("待放行", "pending_approvals"),
		trimMetricCard("待验收", "review"),
		trimProgressCard("巡检健康", "checkin_healthy"),
		trimProgressCard("运行中", "running_elapsed"),
		trimTextBlock("本周重点", "## 重点\n- 先处理磁盘告警"),
		trimTextBlock("说明", "只做受控 Markdown 摘要。"),
		trimBulletList("下一步", "放行清理脚本", "确认发布时间窗口"),
		trimStatStrip("实时计数"),
		trimTextBlock("附加说明一", "第 11 块：超出主区上限的冗余块。"),
		trimTextBlock("附加说明二", "第 12 块：超出主区上限的冗余块。"),
	}
}

func countSectionsOfComponent(sections []LayoutSection, component string) int {
	count := 0
	for _, section := range sections {
		if section.Component == component {
			count++
		}
	}
	return count
}

// 生产失败形态 ①：主区块超过 10 块。严格解析照旧拒绝；确定性裁剪把顺序靠前的 10 块留下，
// 重新序列化后再走同一套校验并成功落库，同时留下裁剪条数。
func TestParseModelOutputFlexibleTrimsExcessSections(t *testing.T) {
	source, facts, ids := layoutTrimFixture()
	raw := renderTrimOutput(t, twelveSections(ids), nil)

	_, strictErr := ParseModelOutput(raw, source, facts)
	if strictErr == nil {
		t.Fatal("12 块主区必须被严格校验拒绝")
	}
	if kind := ClassifyParseFailure(strictErr); kind != ParseFailureLayoutLimit {
		t.Fatalf("parse_kind=%q, want %q", kind, ParseFailureLayoutLimit)
	}
	if surface := ParseLimitSurface(strictErr); surface != ParseLimitSectionTotal {
		t.Fatalf("parse_limit=%q, want %q", surface, ParseLimitSectionTotal)
	}

	stored, recovery, err := ParseModelOutputFlexible(raw, source, facts)
	if err != nil {
		t.Fatalf("确定性裁剪后应当通过严格校验, err=%v", err)
	}
	if len(stored.Sections) != maxSections {
		t.Fatalf("kept sections=%d, want %d", len(stored.Sections), maxSections)
	}
	if recovery.Kind != ParseRecoveryLayoutTrimmed || recovery.Repair != ParseRecoveryLayoutTrimmed {
		t.Fatalf("recovery=%+v, want layout_trim", recovery)
	}
	if recovery.DroppedSections != 2 {
		t.Fatalf("dropped_sections=%d, want 2", recovery.DroppedSections)
	}
	if !recovery.Recovered() {
		t.Fatalf("裁剪后成功必须标记为发生过降级: %+v", recovery)
	}
	// 保留顺序靠前的块，且模型写的字段不被改动。
	if stored.Sections[0].Component != ComponentAttentionList || stored.Sections[9].Component != ComponentStatStrip {
		t.Fatalf("裁剪必须保留顺序靠前的区块: %+v", stored.Sections)
	}
	if stored.Sections[6].Body != "## 重点\n- 先处理磁盘告警" {
		t.Fatalf("裁剪不得改动模型写的区块正文: %q", stored.Sections[6].Body)
	}
}

// 生产失败形态 ②：同一组件重复超过自身 max_sections。
func TestParseModelOutputFlexibleTrimsRepeatedComponent(t *testing.T) {
	source, facts, ids := layoutTrimFixture()
	sections := []map[string]any{
		trimAttentionList("待处理一", ids[0]),
		trimAttentionList("待处理二", ids[1]),
		trimAttentionList("待处理三", ids[2]),
		trimAttentionList("待处理四（超出 max_sections）", ids[3]),
		trimStatStrip("实时计数"),
	}
	raw := renderTrimOutput(t, sections, nil)

	_, strictErr := ParseModelOutput(raw, source, facts)
	if strictErr == nil {
		t.Fatal("同一组件重复 4 次必须被严格校验拒绝")
	}
	if surface := ParseLimitSurface(strictErr); surface != ParseLimitComponentRepeat {
		t.Fatalf("parse_limit=%q, want %q", surface, ParseLimitComponentRepeat)
	}
	stored, recovery, err := ParseModelOutputFlexible(raw, source, facts)
	if err != nil {
		t.Fatalf("裁剪重复组件后应当通过: %v", err)
	}
	if len(stored.Sections) != 4 {
		t.Fatalf("kept sections=%d, want 4", len(stored.Sections))
	}
	if recovery.DroppedSections != 1 || recovery.Repair != ParseRecoveryLayoutTrimmed {
		t.Fatalf("recovery=%+v, want layout_trim/dropped=1", recovery)
	}
	// 保留顺序靠前的三次出现。
	if got := countSectionsOfComponent(stored.Sections, ComponentAttentionList); got != 3 {
		t.Fatalf("attention_list 必须裁到 max_sections=3, got %d (%+v)", got, stored.Sections)
	}
}

// 生产失败形态 ③：右栏超过 2 块。
func TestParseModelOutputFlexibleTrimsExcessAside(t *testing.T) {
	source, facts, ids := layoutTrimFixture()
	sections := []map[string]any{trimAttentionList("先处理这些", ids[0]), trimStatStrip("实时计数")}
	aside := []map[string]any{
		trimTextBlock("今日重点", "只留最需要看的一行。"),
		trimBulletList("风险雷达", "磁盘告警", "待放行审批"),
		trimTextBlock("等你处理", "第 3 块：超出右栏上限。"),
	}
	raw := renderTrimOutput(t, sections, aside)

	_, strictErr := ParseModelOutput(raw, source, facts)
	if strictErr == nil {
		t.Fatal("右栏 3 块必须被严格校验拒绝")
	}
	if kind := ClassifyParseFailure(strictErr); kind != ParseFailureLayoutLimit {
		t.Fatalf("parse_kind=%q, want %q", kind, ParseFailureLayoutLimit)
	}
	if surface := ParseLimitSurface(strictErr); surface != ParseLimitAsideTotal {
		t.Fatalf("parse_limit=%q, want %q", surface, ParseLimitAsideTotal)
	}
	stored, recovery, err := ParseModelOutputFlexible(raw, source, facts)
	if err != nil {
		t.Fatalf("右栏裁到上限后应当通过: %v", err)
	}
	if len(stored.Aside) != maxAsideSections {
		t.Fatalf("kept aside=%d, want %d", len(stored.Aside), maxAsideSections)
	}
	if recovery.DroppedSections != 1 || recovery.Kind != ParseRecoveryLayoutTrimmed {
		t.Fatalf("recovery=%+v, want layout_trim/dropped=1", recovery)
	}
}

// 生产失败形态 ④：裁剪后仍然不合法。裁剪不补 id、不改字段、不放宽校验，
// 因此残留的非法内容必须照旧被拒，并且首次失败点仍是「超限」以交给上层那一次有界重试。
func TestParseModelOutputFlexibleKeepsStrictRejectionWhenTrimStillInvalid(t *testing.T) {
	source, facts, ids := layoutTrimFixture()
	sections := twelveSections(ids)
	// 把一块保留下来的 metric_card 改成不存在的指标键：裁剪后这一块仍在，必须被拒。
	sections[1] = trimMetricCard("乱写指标", "made_up_metric")
	raw := renderTrimOutput(t, sections, nil)

	stored, recovery, err := ParseModelOutputFlexible(raw, source, facts)
	if err == nil {
		t.Fatalf("裁剪后仍含非法指标的输出必须被拒绝, stored=%+v", stored)
	}
	if kind := ClassifyParseFailure(err); kind != ParseFailureLayoutLimit {
		t.Fatalf("首次失败点必须是 layout_limit, got %q (%v)", kind, err)
	}
	if recovery.Repair != ParseRecoveryLayoutTrimmed || recovery.DroppedSections != 2 {
		t.Fatalf("recovery=%+v, want layout_trim/dropped=2", recovery)
	}
	if recovery.ResidualKind != ParseFailureLayoutField {
		t.Fatalf("residual_kind=%q, want %q", recovery.ResidualKind, ParseFailureLayoutField)
	}
	if recovery.Recovered() {
		t.Fatalf("被拒绝的输出不得标记为已恢复: %+v", recovery)
	}
}

// 提示词、纠正说明与 schema 里的上限必须同源：模型按提示写、校验按同一套常量判定。
func TestLayoutLimitPromptSchemaAndRetryInstructionStayInSync(t *testing.T) {
	for _, want := range []string{
		fmt.Sprintf("sections at most %d blocks", maxSections),
		fmt.Sprintf("aside at most %d blocks", maxAsideSections),
		"a component may appear at most max_sections times",
		"counted across sections and aside together (1 to 3",
	} {
		if !strings.Contains(OverviewSystemPrompt, want) {
			t.Fatalf("系统提示缺少单组件重复上限说明 %q", want)
		}
	}
	lo, hi := componentRepeatRange()
	if lo != 1 || hi != 3 {
		t.Fatalf("component repeat range=%d..%d, want 1..3（与 catalog 的 max_sections 一致）", lo, hi)
	}
	for _, want := range []string{
		fmt.Sprintf("sections at most %d blocks in total", maxSections),
		fmt.Sprintf("aside at most %d blocks", maxAsideSections),
		fmt.Sprintf("(%d to %d)", lo, hi),
	} {
		if !strings.Contains(OverviewLayoutRetryInstruction, want) {
			t.Fatalf("纠正说明缺少上限 %q: %s", want, OverviewLayoutRetryInstruction)
		}
	}
	// 纠正说明是固定文案：不回显模型输出，也不复述任何 id 或组件名。
	for _, forbidden := range []string{"uuid", "{", "}", "component="} {
		if strings.Contains(OverviewLayoutRetryInstruction, forbidden) {
			t.Fatalf("纠正说明不得回显原始输出，命中 %q", forbidden)
		}
	}
	if got := OverviewRetryInstructionFor(ParseFailureLayoutLimit); got != OverviewLayoutRetryInstruction {
		t.Fatalf("layout_limit 必须映射到固定纠正说明: %q", got)
	}
	if got := OverviewRetryInstructionFor(ParseFailureRoutineLimit); got != "" {
		t.Fatalf("routine_limit 不应有纠正说明: %q", got)
	}
	// 上限常量与 schema 的 maxItems 必须一致（schema 侧已有专门用例，这里再锁本次新增的触发点）。
	props := OverviewOutputSchema()["properties"].(map[string]any)
	if got := props["sections"].(map[string]any)["maxItems"]; got != maxSections {
		t.Fatalf("schema sections.maxItems=%v, want %d", got, maxSections)
	}
	if got := props["aside"].(map[string]any)["maxItems"]; got != maxAsideSections {
		t.Fatalf("schema aside.maxItems=%v, want %d", got, maxAsideSections)
	}
}

// 布局超限的诊断触发点是闭集；非布局超限的失败不得凭空带出这个字段。
func TestParseLimitSurfaceIsClosedSet(t *testing.T) {
	source, facts, _ := layoutTrimFixture()
	_, err := validateSections(
		[]modelOutputSection{
			{Component: ComponentStatStrip, Emphasis: EmphasisCompact, Title: "计数"},
			{Component: ComponentStatStrip, Emphasis: EmphasisCompact, Title: "计数二"},
		},
		false, buildCandidateSet(source, facts), buildMarkdownResolver(source),
		map[string]bool{}, make(map[string]int), make(map[string]bool),
	)
	if err == nil {
		t.Fatal("同一组件重复超限必须被拒绝")
	}
	if surface := ParseLimitSurface(err); surface != ParseLimitComponentRepeat {
		t.Fatalf("parse_limit=%q, want %q", surface, ParseLimitComponentRepeat)
	}
	unknown := fmt.Errorf("overview layout references unknown component %q", "mystery_box")
	if surface := ParseLimitSurface(unknown); surface != "" {
		t.Fatalf("非布局超限的失败不得带 parse_limit: %q", surface)
	}
}
