package overview

import (
	"encoding/json"
	"testing"
)

func inputSize(t *testing.T, input ModelInput) int {
	t.Helper()
	payload, err := json.Marshal(input)
	if err != nil {
		t.Fatalf("marshal model input: %v", err)
	}
	return len(payload)
}

// 输入超过上界时必须被压到上界以内，而且保底内容不能被裁空：
// 上下文消息留最近 8 条、条目留 6 条、组件规格与限制表一项不少。
func TestCapModelInputTrimsWithinBudgetAndKeepsEssentials(t *testing.T) {
	input := ModelInput{
		ProjectName: "裁剪项目",
		Now:         "2026-12-19T19:07:40Z",
		Components:  SelectableComponents(),
		Limits:      map[string]int{"max_items": maxStoredItems},
		Metrics:     append([]string(nil), metricKeys...),
	}
	for i := 0; i < 80; i++ {
		input.Items = append(input.Items, ModelItem{
			ItemID:    "fact:" + string(rune('a'+i%26)) + itoa(i),
			Kind:      "fact",
			Type:      "todo",
			CardTitle: "一个足够长的卡片标题用来占体积",
			Detail:    "一段更长的明细说明用来把输入撑到超过上界，重复几遍也能看出来。",
		})
	}
	for i := 0; i < 60; i++ {
		input.ContextMessages = append(input.ContextMessages, ModelMessage{
			CardID: "card-" + itoa(i),
			Text:   "上下文消息正文，用来制造体积压力，模拟真实项目里一堆讨论卡。",
		})
	}
	for i := 0; i < 30; i++ {
		input.Routine = append(input.Routine, ModelRoutine{ItemID: "routine:" + itoa(i), CardID: "card-" + itoa(i), CardTitle: "例行记录标题"})
		input.Checkins = append(input.Checkins, ModelCheckin{ItemID: "checkin:" + itoa(i), CardID: "card-" + itoa(i), CardTitle: "巡检标题", Status: "healthy"})
	}
	input.PreviousSections = []LayoutSection{{Component: "attention", Title: "上一版标题", Hint: "上一版提示", Bullets: []string{"上一版要点"}}}
	input.PreviousAside = []LayoutSection{{Component: "aside", Title: "上一版旁栏"}}
	input.PreviousIntro = "上一版导语"
	input.PreviousSummary = "上一版摘要"

	before := inputSize(t, input)
	if before <= MaxModelInputBytes {
		t.Fatalf("test fixture must exceed the cap, got %d bytes", before)
	}
	itemsBefore, messagesBefore := len(input.Items), len(input.ContextMessages)

	capped, stats := CapModelInput(input, MaxModelInputBytes)
	after := inputSize(t, capped)
	if after > MaxModelInputBytes {
		t.Fatalf("capped input still over budget: %d > %d (%+v)", after, MaxModelInputBytes, stats)
	}
	if !stats.Applied || stats.BytesBefore != before || stats.BytesAfter != after {
		t.Fatalf("trim stats must report the real sizes: %+v (before=%d after=%d)", stats, before, after)
	}
	if len(capped.ContextMessages) < minContextMessages {
		t.Fatalf("context messages trimmed below the floor: %d", len(capped.ContextMessages))
	}
	if len(capped.Items) < minModelItems {
		t.Fatalf("items trimmed below the floor: %d", len(capped.Items))
	}
	// 上下文消息按「最近活跃优先」排列，裁剪只能从尾部（最久未活跃）丢：
	// 保留下来的必须是原序列的前缀，最近的那条消息不能被裁掉。
	for i := range capped.ContextMessages {
		if capped.ContextMessages[i].CardID != input.ContextMessages[i].CardID {
			t.Fatalf("kept messages must be a prefix of the recent-first order: index %d got %q want %q",
				i, capped.ContextMessages[i].CardID, input.ContextMessages[i].CardID)
		}
	}
	if len(capped.ContextMessages) == 0 || capped.ContextMessages[0].Text == "" {
		t.Fatal("kept messages must not be emptied")
	}
	// 组件目录/限制表/指标键是校验语义，不允许被裁。
	if len(capped.Components) != len(input.Components) {
		t.Fatalf("components must never be trimmed: %d -> %d", len(input.Components), len(capped.Components))
	}
	if len(capped.Limits) != len(input.Limits) || len(capped.Metrics) != len(input.Metrics) {
		t.Fatalf("limits/metrics must never be trimmed: limits=%d metrics=%d", len(capped.Limits), len(capped.Metrics))
	}
	// 版式参考是第一个被裁的目标：体积压力这么大时它应该已经没了。
	if len(capped.PreviousSections) != 0 || len(capped.PreviousAside) != 0 {
		t.Fatalf("previous layout hints must be trimmed first: %+v", stats)
	}
	if stats.DroppedItems != itemsBefore-len(capped.Items) || stats.DroppedMessages != messagesBefore-len(capped.ContextMessages) {
		t.Fatalf("trim counters must match the result: %+v", stats)
	}
}

// 输入本身没超上界时不得改动任何内容：裁剪只该在压力下发生。
func TestCapModelInputLeavesSmallInputUntouched(t *testing.T) {
	input := ModelInput{
		ProjectName:     "小项目",
		Now:             "2026-12-19T19:07:40Z",
		Components:      SelectableComponents(),
		Limits:          map[string]int{"max_items": maxStoredItems},
		PreviousIntro:   "上一版导语",
		ContextMessages: []ModelMessage{{CardID: "card-1", Text: "一条消息"}},
		Items:           []ModelItem{{ItemID: "fact:a", Kind: "fact", CardTitle: "标题"}},
	}
	before := inputSize(t, input)
	capped, stats := CapModelInput(input, MaxModelInputBytes)
	if stats.Applied {
		t.Fatalf("small input must not be trimmed: %+v", stats)
	}
	if after := inputSize(t, capped); after != before {
		t.Fatalf("small input must stay identical: %d -> %d", before, after)
	}
	if capped.PreviousIntro != input.PreviousIntro || len(capped.ContextMessages) != 1 {
		t.Fatalf("small input content changed: %+v", capped)
	}
}

// itoa 是本文件内的小工具，避免为了拼接 ID 引入额外依赖。
func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	out := make([]byte, 0, 4)
	for i > 0 {
		out = append([]byte{byte('0' + i%10)}, out...)
		i /= 10
	}
	return string(out)
}
