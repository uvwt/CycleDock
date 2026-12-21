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

// cappedOverviewScenario 是「同规模合成项目 → BuildModelInput → CapModelInput → 实际 payload」
// 的完整现场，供 schema 与严格校验对齐断言复用。所有文本均为合成占位。
type cappedOverviewScenario struct {
	source    store.ProjectOverviewSource
	facts     []Fact
	full      ModelInput
	capped    ModelInput
	trim      InputTrimStats
	payload   []byte
	ghostID   string
	firstFact string
}

func buildCappedOverviewScenario(t *testing.T) cappedOverviewScenario {
	t.Helper()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	pad := func(prefix string, runes int) string {
		if n := len([]rune(prefix)); n >= runes {
			return prefix
		}
		return prefix + strings.Repeat("字", runes-len([]rune(prefix)))
	}
	cards := make([]store.OverviewCard, 0, 62)
	for i := 0; i < 40; i++ {
		card := newCard("todo", "review", pad(fmt.Sprintf("合成待验收 %02d-", i), 150))
		card.UpdatedAt = now.Add(-time.Duration(i) * time.Minute)
		cards = append(cards, card)
	}
	for i := 0; i < 10; i++ {
		card := newCard("todo", "working", pad(fmt.Sprintf("合成运行中 %02d-", i), 60))
		card.CurrentAttemptStatus = "running"
		card.CurrentAttemptStartedAt = now.Add(-time.Duration(i+1) * 2 * time.Minute)
		card.UpdatedAt = now.Add(-time.Duration(100+i) * time.Minute)
		cards = append(cards, card)
	}
	for i := 0; i < 10; i++ {
		card := newCard("discussion", "active", pad(fmt.Sprintf("合成讨论 %02d-", i), 30))
		card.UpdatedAt = now.Add(-time.Duration(200+i) * time.Minute)
		card.Messages = []store.OverviewMessage{{
			EventID:    uuid.New(),
			Sequence:   int64(200 - i),
			AuthorKind: "human",
			AuthorName: "合成用户",
			Content:    pad(fmt.Sprintf("合成消息 %02d：", i), 300),
			CreatedAt:  now.Add(-time.Duration(200+i) * time.Minute),
		}}
		cards = append(cards, card)
	}
	for i, health := range []string{"warning", "healthy"} {
		card := newCard("ongoing", "active", fmt.Sprintf("合成巡检 %d", i))
		card.Health = health
		card.LastCheckinAt = now.Add(-time.Duration(i+1) * 5 * time.Minute)
		card.UpdatedAt = now.Add(-time.Duration(300+i) * time.Minute)
		cards = append(cards, card)
	}
	source := newSource(cards...)
	facts := BuildFacts(source)
	if len(facts) == 0 {
		t.Fatal("合成项目至少应有一条事实条目")
	}
	firstFact := facts[0].Key
	ghostID := "message:" + uuid.NewString()
	previous := Stored{
		Summary: "上一版摘要",
		Intro:   "上一版导语",
		Sections: []LayoutSection{{
			Component: ComponentAttentionList, Emphasis: EmphasisPrimary,
			Title: "上一版关注区", ItemIDs: []string{firstFact, ghostID},
		}},
		Aside: []LayoutSection{{
			Component: ComponentTimeline, Emphasis: EmphasisSecondary,
			Title: "上一版动态", ItemIDs: []string{firstFact},
		}},
	}
	full := BuildModelInput(source, facts, previous, now)
	// 上一版里的失效引用在进入模型前就必须被剔除，不能指望模型自己识别。
	if len(full.PreviousSections) != 1 || len(full.PreviousSections[0].ItemIDs) != 1 || full.PreviousSections[0].ItemIDs[0] != firstFact {
		t.Fatalf("上一版失效引用未被清理：%+v", full.PreviousSections)
	}
	capped, trim := CapModelInput(full, MaxModelInputBytes)
	payload, err := json.Marshal(capped)
	if err != nil {
		t.Fatalf("marshal capped input: %v", err)
	}
	return cappedOverviewScenario{
		source: source, facts: facts, full: full, capped: capped, trim: trim,
		payload: payload, ghostID: ghostID, firstFact: firstFact,
	}
}

func TestCappedInputSchemaMatchesPostTrimCandidates(t *testing.T) {
	scenario := buildCappedOverviewScenario(t)
	capped := scenario.capped
	trim := scenario.trim
	if !trim.Applied {
		t.Fatal("合成同规模夹具应触发裁剪，否则覆盖不到裁剪后候选")
	}
	if trim.DroppedPrevious == 0 {
		t.Fatalf("裁剪第一步应丢弃上一版参考，got %+v", trim)
	}
	if trim.DroppedItems == 0 {
		t.Fatalf("夹具应裁掉部分条目，got %+v", trim)
	}
	if trim.StillOverBudget || trim.BytesAfter > MaxModelInputBytes || len(scenario.payload) > MaxModelInputBytes {
		t.Fatalf("裁剪后仍超出预算：stats=%+v payload=%d max=%d", trim, len(scenario.payload), MaxModelInputBytes)
	}
	if len(capped.PreviousSections) != 0 || len(capped.PreviousAside) != 0 || capped.PreviousSummary != "" || capped.PreviousIntro != "" {
		t.Fatalf("触发裁剪后上一版参考必须已从 payload 移除：%+v", capped)
	}
	body := string(scenario.payload)
	if strings.Contains(body, "previous_sections") || strings.Contains(body, "previous_aside") || strings.Contains(body, "previous_summary") {
		t.Fatal("裁剪后 payload 不应含 previous_* 字段")
	}
	if strings.Contains(body, scenario.ghostID) {
		t.Fatal("上一版失效引用不得出现在发往模型的 payload 中")
	}

	schema := OverviewOutputSchemaForInput(capped)
	rewriteEnum := nestedEnum(t, schema, "properties", "items", "items", "properties", "item_id")
	sectionEnum := nestedEnum(t, schema, "properties", "sections", "items", "properties", "item_ids", "items")
	asideEnum := nestedEnum(t, schema, "properties", "aside", "items", "properties", "item_ids", "items")

	wantRewrite := make([]string, 0, len(capped.Items))
	wantSection := make([]string, 0, len(capped.Items)+len(capped.Checkins)+len(capped.Routine))
	for _, item := range capped.Items {
		wantSection = append(wantSection, item.ItemID)
		if item.Kind == "fact" || item.Kind == "message" {
			wantRewrite = append(wantRewrite, item.ItemID)
		}
	}
	for _, c := range capped.Checkins {
		wantSection = append(wantSection, c.ItemID)
	}
	for _, r := range capped.Routine {
		wantSection = append(wantSection, r.ItemID)
	}
	if !equalStrings(rewriteEnum, wantRewrite) {
		t.Fatalf("裁剪后改写清单枚举 %d 项，期望裁剪后 fact/message %d 项", len(rewriteEnum), len(wantRewrite))
	}
	if !equalStrings(sectionEnum, wantSection) {
		t.Fatalf("裁剪后区块枚举 %d 项，期望裁剪后候选 %d 项", len(sectionEnum), len(wantSection))
	}
	if !equalStrings(asideEnum, wantSection) {
		t.Fatalf("裁剪后 aside 枚举应与 sections 一致")
	}

	kept := make(map[string]bool, len(capped.Items))
	for _, item := range capped.Items {
		kept[item.ItemID] = true
	}
	dropped := make([]string, 0)
	for _, item := range scenario.full.Items {
		if !kept[item.ItemID] {
			dropped = append(dropped, item.ItemID)
		}
	}
	if len(dropped) == 0 {
		t.Fatal("裁剪统计称少了条目，但全量输入里找不到被裁掉的 id")
	}
	for _, id := range dropped {
		if containsID(rewriteEnum, id) || containsID(sectionEnum, id) {
			t.Fatalf("被裁掉的真实候选 %q 仍留在 schema 枚举里", id)
		}
		if strings.Contains(body, id) {
			t.Fatalf("被裁掉的真实候选 %q 仍出现在发送 payload 里", id)
		}
	}
	for _, c := range capped.Checkins {
		if !containsID(sectionEnum, c.ItemID) || containsID(rewriteEnum, c.ItemID) {
			t.Fatalf("巡检候选 %q 只能出现在区块枚举而不是改写清单", c.ItemID)
		}
	}
	for _, r := range capped.Routine {
		if !containsID(sectionEnum, r.ItemID) || containsID(rewriteEnum, r.ItemID) {
			t.Fatalf("例行候选 %q 只能出现在区块枚举而不是改写清单", r.ItemID)
		}
	}
	if containsID(sectionEnum, scenario.ghostID) || containsID(rewriteEnum, scenario.ghostID) {
		t.Fatal("失效引用不得进入任何枚举")
	}

	// 组件约束：每个区块必填 item_ids；不声明 minItems（文本/统计类组件显式 [] 合法）；上限与解析一致。
	for _, key := range []string{"sections", "aside"} {
		itemSchema := nestedObject(t, schema, "properties", key, "items")
		if !strings.Contains(fmt.Sprint(itemSchema["required"]), "item_ids") {
			t.Fatalf("%s 区块 schema 仍须把 item_ids 列为必填：%v", key, itemSchema["required"])
		}
		if itemSchema["additionalProperties"] != false {
			t.Fatalf("%s 区块必须保持 additionalProperties=false", key)
		}
		ids := itemSchema["properties"].(map[string]any)["item_ids"].(map[string]any)
		if _, hasMin := ids["minItems"]; hasMin {
			t.Fatalf("%s item_ids 不应声明 minItems", key)
		}
		if got := ids["maxItems"]; got != maxSectionItems {
			t.Fatalf("%s item_ids maxItems = %v, want %d", key, got, maxSectionItems)
		}
	}
	if topItems := nestedObject(t, schema, "properties", "items"); topItems["maxItems"] != maxStoredItems {
		t.Fatalf("items 改写清单 maxItems = %v, want %d", topItems["maxItems"], maxStoredItems)
	}

	// 枚举必须经过 JSON 往返完整保留（真实请求体还要序列化一次）。
	encoded, err := json.Marshal(schema)
	if err != nil {
		t.Fatalf("marshal schema: %v", err)
	}
	var roundTripped map[string]any
	if err := json.Unmarshal(encoded, &roundTripped); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	if got := nestedEnum(t, roundTripped, "properties", "items", "items", "properties", "item_id"); !equalStrings(got, rewriteEnum) {
		t.Fatalf("JSON 往返后改写枚举变化：%d → %d", len(rewriteEnum), len(got))
	}
	if got := nestedEnum(t, roundTripped, "properties", "sections", "items", "properties", "item_ids", "items"); !equalStrings(got, sectionEnum) {
		t.Fatalf("JSON 往返后区块枚举变化：%d → %d", len(sectionEnum), len(got))
	}
}

// cappedOverviewAnswer 基于裁剪后的输入构造一份严格合法的回答；mutate 用于注入单点违例。
func cappedOverviewAnswer(t *testing.T, input ModelInput, mutate func(output map[string]any)) string {
	t.Helper()
	items := make([]map[string]any, 0, 12)
	for _, item := range input.Items {
		if len(items) >= 12 {
			break
		}
		if item.Kind != "fact" && item.Kind != "message" {
			continue
		}
		items = append(items, map[string]any{
			"item_id": item.ItemID, "title": "改写：合成标题", "next_step": "合成下一步",
		})
	}
	attention := make([]string, 0, maxSectionItems)
	running := make([]string, 0, maxSectionItems)
	for _, item := range input.Items {
		switch item.Kind {
		case "fact":
			if len(attention) < maxSectionItems {
				attention = append(attention, item.ItemID)
			}
		case "running":
			if len(running) < maxSectionItems {
				running = append(running, item.ItemID)
			}
		}
	}
	if len(attention) == 0 {
		t.Fatal("夹具至少需要一条 fact 候选来构造 attention_list")
	}
	sections := []any{
		map[string]any{
			"component": ComponentAttentionList, "emphasis": EmphasisPrimary,
			"title": "合成关注区", "item_ids": attention, "actions": []string{ActionOpenCard},
		},
		map[string]any{
			"component": ComponentTextBlock, "emphasis": EmphasisSecondary,
			"title": "合成说明", "body": "合成文本块正文。", "item_ids": []string{},
		},
		map[string]any{
			"component": ComponentStatStrip, "emphasis": EmphasisCompact,
			"title": "合成计数条", "item_ids": []string{},
		},
	}
	if len(running) > 0 {
		sections = append(sections, map[string]any{
			"component": ComponentRunningList, "emphasis": EmphasisSecondary,
			"title": "合成运行中", "item_ids": running, "actions": []string{ActionOpenCard},
		})
	}
	if len(input.Checkins) > 0 {
		ids := make([]string, 0, len(input.Checkins))
		for _, c := range input.Checkins {
			ids = append(ids, c.ItemID)
		}
		sections = append(sections, map[string]any{
			"component": ComponentCheckinBoard, "emphasis": EmphasisSecondary,
			"title": "合成巡检", "item_ids": ids, "actions": []string{ActionOpenCard},
		})
	}
	if len(input.Routine) > 0 {
		ids := make([]string, 0, len(input.Routine))
		for _, r := range input.Routine {
			ids = append(ids, r.ItemID)
		}
		sections = append(sections, map[string]any{
			"component": ComponentRoutineList, "emphasis": EmphasisSecondary,
			"title": "合成例行", "item_ids": ids, "actions": []string{ActionOpenCard},
		})
	}
	output := map[string]any{
		"summary":       "合成摘要：裁剪后仍严格合法的样本。",
		"intro":         "",
		"items":         items,
		"routine_notes": []any{},
		"sections":      sections,
	}
	if mutate != nil {
		mutate(output)
	}
	encoded, err := json.Marshal(output)
	if err != nil {
		t.Fatalf("marshal synthetic capped output: %v", err)
	}
	return string(encoded)
}

func TestCappedInputStrictValidationStaysTightAndMatchesSchema(t *testing.T) {
	scenario := buildCappedOverviewScenario(t)
	if !scenario.trim.Applied || scenario.trim.DroppedItems == 0 {
		t.Fatalf("夹具应裁掉部分条目，got %+v", scenario.trim)
	}
	capped := scenario.capped

	// 裁剪后的合法回答走同一套严格校验：通过且无降级。
	valid := cappedOverviewAnswer(t, capped, nil)
	stored, recovery, err := ParseModelOutputFlexible(valid, scenario.source, scenario.facts)
	if err != nil {
		t.Fatalf("裁剪后合法回答必须通过严格校验：%v\n%s", err, valid)
	}
	if recovery.Recovered() {
		t.Fatalf("合法回答不应触发降级：%+v", recovery)
	}
	// 模拟落库→重开读取：Stored 经 JSON 往返后布局引用仍一致。
	encodedStored, err := json.Marshal(stored)
	if err != nil {
		t.Fatalf("marshal stored: %v", err)
	}
	var reopened Stored
	if err := json.Unmarshal(encodedStored, &reopened); err != nil {
		t.Fatalf("reopen stored: %v", err)
	}
	if reopened.Summary != stored.Summary || len(reopened.Sections) != len(stored.Sections) {
		t.Fatalf("重开读取不一致：%+v vs %+v", reopened, stored)
	}

	runningID := ""
	for _, item := range scenario.full.Items {
		if item.Kind == "running" {
			runningID = item.ItemID
			break
		}
	}
	if runningID == "" {
		t.Fatal("夹具应包含运行中条目")
	}

	// 合法 JSON 但 items.item_id 非法（运行中条目；以及一个真实存在但被裁剪掉的候选）：严格拒绝。
	for _, illegalID := range []string{runningID, "running:invented-by-model"} {
		bad := cappedOverviewAnswer(t, capped, func(output map[string]any) {
			items := output["items"].([]map[string]any)
			items[0]["item_id"] = illegalID
		})
		_, _, err := ParseModelOutputFlexible(bad, scenario.source, scenario.facts)
		if err == nil {
			t.Fatalf("items.item_id=%q 必须仍被严格拒绝", illegalID)
		}
		if got := ClassifyParseFailure(err); got != ParseFailureItemUnknown {
			t.Fatalf("items.item_id=%q 应归为 item_unknown，got %q (%v)", illegalID, got, err)
		}
		if got := RetryReasonAfterRejection(err); got != ParseFailureItemUnknown {
			t.Fatalf("item_unknown 应允许一次有界重试，reason=%q", got)
		}
		if instruction := OverviewRetryInstructionFor(ParseFailureItemUnknown); strings.Contains(instruction, illegalID) {
			t.Fatalf("纠正说明不得回显模型写错的 id %q", illegalID)
		}
	}

	// 裁剪/状态变化后的旧引用（不在当前来源里）→ layout_field/item_reference，不放宽、不重试。
	stale := cappedOverviewAnswer(t, capped, func(output map[string]any) {
		sections := output["sections"].([]any)
		sections[0].(map[string]any)["item_ids"] = []string{scenario.ghostID}
	})
	if _, _, err := ParseModelOutputFlexible(stale, scenario.source, scenario.facts); err == nil {
		t.Fatalf("旧引用 %q 必须被拒绝", scenario.ghostID)
	} else if detail := ParseFailureDetail(err); detail != ParseDetailItemReference {
		t.Fatalf("旧引用 detail = %q, want %q (%v)", detail, ParseDetailItemReference, err)
	} else if RetryReasonAfterRejection(err) != "" {
		t.Fatalf("item_reference 不属于闭集可重试原因，got %q", RetryReasonAfterRejection(err))
	}

	// 区块缺 item_ids → items_missing，仍严格拒绝但允许一次重试。
	missing := cappedOverviewAnswer(t, capped, func(output map[string]any) {
		sections := output["sections"].([]any)
		delete(sections[0].(map[string]any), "item_ids")
	})
	if _, _, err := ParseModelOutputFlexible(missing, scenario.source, scenario.facts); err == nil {
		t.Fatal("缺 item_ids 必须仍被严格拒绝")
	} else if detail := ParseFailureDetail(err); detail != ParseDetailItemsMissing {
		t.Fatalf("缺 item_ids detail = %q, want %q", detail, ParseDetailItemsMissing)
	} else if RetryReasonAfterRejection(err) != ParseDetailItemsMissing {
		t.Fatalf("items_missing 应允许一次有界重试")
	}

	// 组件约束仍由严格校验兜底：文本区块不得引用条目；条目区块不得超过 8 条。
	textWithItems := cappedOverviewAnswer(t, capped, func(output map[string]any) {
		sections := output["sections"].([]any)
		sections[1].(map[string]any)["item_ids"] = []string{capped.Items[0].ItemID}
	})
	if _, _, err := ParseModelOutputFlexible(textWithItems, scenario.source, scenario.facts); err == nil {
		t.Fatal("text_block 携带 item_ids 必须被拒绝")
	} else if detail := ParseFailureDetail(err); detail != ParseDetailUnexpectedItemsOrActions {
		t.Fatalf("text_block 非法 item_ids detail = %q, want %q", detail, ParseDetailUnexpectedItemsOrActions)
	}

	nine := make([]string, 0, maxSectionItems+1)
	seenFacts := 0
	for _, item := range capped.Items {
		if item.Kind == "fact" {
			nine = append(nine, item.ItemID)
			seenFacts++
			if seenFacts == maxSectionItems+1 {
				break
			}
		}
	}
	if len(nine) == maxSectionItems+1 {
		tooMany := cappedOverviewAnswer(t, capped, func(output map[string]any) {
			sections := output["sections"].([]any)
			sections[0].(map[string]any)["item_ids"] = nine
		})
		if _, _, err := ParseModelOutputFlexible(tooMany, scenario.source, scenario.facts); err == nil {
			t.Fatal("条目区块超过上限仍必须被拒绝")
		} else if detail := ParseFailureDetail(err); detail != ParseDetailItemsOverMax {
			t.Fatalf("超条目上限 detail = %q, want %q", detail, ParseDetailItemsOverMax)
		}
	}
}
