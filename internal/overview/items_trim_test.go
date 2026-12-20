package overview

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/uvwt/CycleDock/internal/store"
)

// syntheticMessageSource 造一个与生产同量级（默认 20 条消息候选）的合成项目来源：
// 所有标题与正文都是合成占位文本，不含任何真实业务内容。
func syntheticMessageSource(count int) (store.ProjectOverviewSource, []Fact, []string) {
	cards := make([]store.OverviewCard, 0, count)
	ids := make([]string, 0, count)
	for i := 0; i < count; i++ {
		card := newCard("ongoing", "active", fmt.Sprintf("合成巡检卡 %02d", i+1))
		// 关闭巡检 → 不产生异常事实，候选条目只剩消息，便于精确控制数量。
		card.CheckinDisabled = true
		card.Messages = []store.OverviewMessage{{
			Sequence:   int64(i + 1),
			AuthorKind: "human",
			AuthorName: "合成用户",
			Content:    fmt.Sprintf("合成消息正文 %02d", i+1),
		}}
		cards = append(cards, card)
		ids = append(ids, idPrefixMessage+card.ID.String())
	}
	source := newSource(cards...)
	return source, BuildFacts(source), ids
}

// itemsOutputJSON 组装一份模型输出：items 按给定候选 ID 顺序全量列出（可超出解析上限），
// sections 用 attention_list 引用前 maxSectionItems 个候选条目。mutate 用于注入单个违例。
func itemsOutputJSON(t *testing.T, ids []string, mutate func(output map[string]any)) string {
	t.Helper()
	items := make([]map[string]any, 0, len(ids))
	for i, id := range ids {
		items = append(items, map[string]any{
			"item_id":   id,
			"title":     fmt.Sprintf("合成标题 %02d", i+1),
			"next_step": fmt.Sprintf("合成下一步 %02d", i+1),
		})
	}
	sectionIDs := append([]string(nil), ids...)
	if len(sectionIDs) > maxSectionItems {
		sectionIDs = sectionIDs[:maxSectionItems]
	}
	output := map[string]any{
		"summary":       "合成摘要：有多项需要关注。",
		"items":         items,
		"routine_notes": []any{},
		"sections": []any{map[string]any{
			"component": "attention_list",
			"emphasis":  "primary",
			"title":     "合成区块",
			"hint":      "",
			"item_ids":  sectionIDs,
			"actions":   []string{},
		}},
	}
	if mutate != nil {
		mutate(output)
	}
	data, err := json.Marshal(output)
	if err != nil {
		t.Fatalf("marshal synthetic output: %v", err)
	}
	return string(data)
}

// 生产 2026-12-20 20:32:21 的真实故障：模型把输入里的 65 个条目都写进 items，
// 解析侧上限是 12，整份输出被判 invalid_layout/items_limit 而失败。
// 这里钉住最小修复：只把超出上限的 items 截到前 12 条，再走同一套严格校验；
// 被保留的条目与整份布局必须完全合规，而且这次成功必须被标记为「降级恢复」。
func TestParseModelOutputFlexibleTrimsItemsBeyondLimit(t *testing.T) {
	source, facts, ids := syntheticMessageSource(20)
	raw := itemsOutputJSON(t, ids[:15], nil)

	// 严格解析必须仍然拒绝超限输出：证明降级没有放宽上限本身。
	if _, err := ParseModelOutput(raw, source, facts); err == nil || ClassifyParseFailure(err) != ParseFailureItemsLimit {
		t.Fatalf("strict parse must still reject over-limit items, err=%v", err)
	}

	stored, recovery, err := ParseModelOutputFlexible(raw, source, facts)
	if err != nil {
		t.Fatalf("over-limit items should recover by bounded trim, got %v", err)
	}
	if !recovery.Recovered() || recovery.Kind != ParseRecoveryItemsTrimmed || recovery.TrimmedItems != 3 {
		t.Fatalf("recovery=%+v, want kind=%s trimmed=3", recovery, ParseRecoveryItemsTrimmed)
	}
	if len(stored.Items) != maxStoredItems {
		t.Fatalf("stored items=%d, want %d", len(stored.Items), maxStoredItems)
	}
	for i := 0; i < maxStoredItems; i++ {
		if stored.Items[i].Key != ids[i] {
			t.Fatalf("item[%d]=%q, want %q (前 %d 条必须原样保留)", i, stored.Items[i].Key, ids[i], maxStoredItems)
		}
		if stored.Items[i].Title != fmt.Sprintf("合成标题 %02d", i+1) {
			t.Fatalf("item[%d].title=%q", i, stored.Items[i].Title)
		}
	}
	// 布局引用的 8 个条目都在保留范围内，截断不会让布局引用失效。
	if len(stored.Sections) != 1 || len(stored.Sections[0].ItemIDs) != maxSectionItems {
		t.Fatalf("layout must stay intact after trim: %+v", stored.Sections)
	}
}

// 截断绝不放宽校验：只要保留下来的前 12 条里有一处违规，整份输出仍然被拒，
// 且错误必须指出真正的失败点（不是笼统的 items_limit）。
func TestParseModelOutputFlexibleTrimStillRejectsInvalidRetainedContent(t *testing.T) {
	source, facts, ids := syntheticMessageSource(20)

	cases := []struct {
		name   string
		mutate func(output map[string]any)
		kind   string
	}{
		{
			name: "unknown item inside retained window",
			mutate: func(output map[string]any) {
				items := output["items"].([]map[string]any)
				items[0]["item_id"] = "message:00000000-0000-0000-0000-000000000000"
			},
			kind: ParseFailureItemUnknown,
		},
		{
			name: "duplicate item inside retained window",
			mutate: func(output map[string]any) {
				items := output["items"].([]map[string]any)
				items[1]["item_id"] = items[0]["item_id"]
			},
			kind: ParseFailureItemDuplicate,
		},
		{
			name: "unsafe text inside retained window",
			mutate: func(output map[string]any) {
				items := output["items"].([]map[string]any)
				items[2]["title"] = "<script>alert(1)</script>"
			},
			// 既有分类把「overview item title ...」前缀归到 item_unknown（与未知引用同前缀），
			// 这里只钉住它被真实拒绝、且不再笼统报成 items_limit。
			kind: "",
		},
		{
			name: "unknown component in layout",
			mutate: func(output map[string]any) {
				sections := output["sections"].([]any)
				sections[0].(map[string]any)["component"] = "giant_banner"
			},
			kind: ParseFailureLayoutComponent,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			raw := itemsOutputJSON(t, ids[:15], test.mutate)
			_, recovery, err := ParseModelOutputFlexible(raw, source, facts)
			if err == nil {
				t.Fatal("invalid content must stay rejected even when items are over limit")
			}
			if recovery.Recovered() {
				t.Fatalf("rejected output must not be marked recovered: %+v", recovery)
			}
			got := ClassifyParseFailure(err)
			if got == ParseFailureItemsLimit {
				t.Fatalf("trimmed output must fail on real content problem, not items_limit (err=%v)", err)
			}
			if test.kind != "" && got != test.kind {
				t.Fatalf("kind=%q, want %q (err=%v)", got, test.kind, err)
			}
		})
	}
}

// 其余数组超限仍然整份拒绝：只有 items（模型对已有条目的改写清单）做有界截断，
// routine_notes 这类不可替代内容超限不会被悄悄丢掉。
func TestParseModelOutputFlexibleStillRejectsOtherOverLimitArrays(t *testing.T) {
	source, facts, ids := syntheticMessageSource(20)
	raw := itemsOutputJSON(t, ids[:2], func(output map[string]any) {
		notes := make([]map[string]any, 0, maxRoutineNotes+1)
		for i := 0; i < maxRoutineNotes+1; i++ {
			// 用真实卡片 ID 填满超限清单：越界在条目内容校验前就会先被条数上限拦住。
			card := source.Cards[i]
			notes = append(notes, map[string]any{"card_id": card.ID.String(), "note": "合成例行进展"})
		}
		output["routine_notes"] = notes
	})

	_, recovery, err := ParseModelOutputFlexible(raw, source, facts)
	if err == nil {
		t.Fatal("over-limit routine_notes must stay rejected")
	}
	if recovery.Recovered() {
		t.Fatalf("rejected output must not be marked recovered: %+v", recovery)
	}
	if got := ClassifyParseFailure(err); got != ParseFailureRoutineLimit {
		t.Fatalf("kind=%q, want %q (err=%v)", got, ParseFailureRoutineLimit, err)
	}
}

// 提示里的硬上限数字、schema 里的 maxItems 与解析侧常量必须同源一致：
// 否则模型会按提示写、被解析拒，或者 schema 允许的量与校验对不上。
func TestOverviewOutputSchemaAndPromptMatchParseLimits(t *testing.T) {
	schema := OverviewOutputSchema()
	props := schema["properties"].(map[string]any)
	maxItems := func(entry map[string]any) int {
		value, ok := entry["maxItems"].(int)
		if !ok {
			t.Fatalf("schema entry missing maxItems: %+v", entry)
		}
		return value
	}
	if got := maxItems(props["items"].(map[string]any)); got != maxStoredItems {
		t.Fatalf("schema items.maxItems=%d, want %d", got, maxStoredItems)
	}
	if got := maxItems(props["sections"].(map[string]any)); got != maxSections {
		t.Fatalf("schema sections.maxItems=%d, want %d", got, maxSections)
	}
	if got := maxItems(props["aside"].(map[string]any)); got != maxAsideSections {
		t.Fatalf("schema aside.maxItems=%d, want %d", got, maxAsideSections)
	}
	if got := maxItems(props["routine_notes"].(map[string]any)); got != maxRoutineNotes {
		t.Fatalf("schema routine_notes.maxItems=%d, want %d", got, maxRoutineNotes)
	}
	sectionProps := props["sections"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	if got := maxItems(sectionProps["item_ids"].(map[string]any)); got != maxSectionItems {
		t.Fatalf("schema item_ids.maxItems=%d, want %d", got, maxSectionItems)
	}
	if got := maxItems(sectionProps["bullets"].(map[string]any)); got != maxBullets {
		t.Fatalf("schema bullets.maxItems=%d, want %d", got, maxBullets)
	}
	if got := maxItems(sectionProps["actions"].(map[string]any)); got != 2 {
		t.Fatalf("schema actions.maxItems=%d, want 2", got)
	}

	for _, want := range []string{
		fmt.Sprintf("items may list at most %d entries", maxStoredItems),
		fmt.Sprintf("routine_notes at most %d entries", maxRoutineNotes),
		fmt.Sprintf("sections at most %d blocks", maxSections),
		fmt.Sprintf("aside at most %d blocks", maxAsideSections),
		fmt.Sprintf("item_ids at most %d per block", maxSectionItems),
		fmt.Sprintf("bullets at most %d per bullet_list", maxBullets),
		"actions at most 2 per block",
	} {
		if !strings.Contains(OverviewSystemPrompt, want) {
			t.Fatalf("system prompt missing cap %q", want)
		}
	}
}
