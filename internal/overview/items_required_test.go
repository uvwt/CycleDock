package overview

import (
	"strings"
	"testing"
)

// 生产 2026-12-21 首页概要失败的形态：模型返回的 JSON 完整可解析，但某个条目类区块
// 省略了 item_ids，被严格校验判 layout_field / items_missing，整份输出作废。
//
// 根因是输出契约与校验不一致：区块 schema 只把 component/emphasis/width/height/title
// 声明为必填，item_ids 仅仅是可选属性；而解析侧对条目类区块一律要求非空 item_ids。
// 于是「schema 允许、校验拒绝」的输出可以稳定复现。本用例钉住修复后的契约：
// item_ids 必须出现在区块 schema 的 required 里，校验规则一条不放宽。
func TestOverviewSectionSchemaRequiresItemIDs(t *testing.T) {
	schema := OverviewOutputSchema()
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("overview schema has no properties object")
	}
	for _, key := range []string{"sections", "aside"} {
		container, ok := properties[key].(map[string]any)
		if !ok {
			t.Fatalf("%s schema is not an object", key)
		}
		items, ok := container["items"].(map[string]any)
		if !ok {
			t.Fatalf("%s has no item schema", key)
		}
		if !requiredContains(t, items, "item_ids") {
			t.Fatalf("%s item schema must require item_ids; required=%v", key, items["required"])
		}
		if !requiredContains(t, items, "component") {
			t.Fatalf("%s item schema must stay strict on component", key)
		}
	}
}

// requiredContains 接受 []string（Go 字面量）与 []any（JSON 往返）两种形状，
// 避免把「字段名清单形状不同」误判成「没进 required」。
func requiredContains(t *testing.T, node map[string]any, name string) bool {
	t.Helper()
	switch list := node["required"].(type) {
	case []string:
		for _, item := range list {
			if item == name {
				return true
			}
		}
	case []any:
		for _, item := range list {
			if value, ok := item.(string); ok && value == name {
				return true
			}
		}
	}
	return false
}

// 缺 item_ids 是「漏写必填字段」这一类可确定性纠正的拒绝，允许一次有界重试；
// 其它拒绝（失效引用等）不重试。校验本身不变：缺 item_ids 仍然被判非法。
func TestItemsMissingIsRetryableLayoutRejection(t *testing.T) {
	source, facts, ids := syntheticMessageSource(3)

	missing := itemsOutputJSON(t, ids, func(output map[string]any) {
		sections := output["sections"].([]any)
		delete(sections[0].(map[string]any), "item_ids")
	})
	if _, _, err := ParseModelOutputFlexible(missing, source, facts); err == nil {
		t.Fatal("缺少 item_ids 的条目区块必须被严格校验拒绝，不能因为新增重试而放宽")
	} else if detail := ParseFailureDetail(err); detail != ParseDetailItemsMissing {
		t.Fatalf("failure detail = %q, want %q", detail, ParseDetailItemsMissing)
	} else if !ShouldRetryAfterLayoutRejection(err) {
		t.Fatalf("items_missing 应当允许一次有界重试；错误=%v", err)
	}

	staleReference := itemsOutputJSON(t, ids, func(output map[string]any) {
		sections := output["sections"].([]any)
		sections[0].(map[string]any)["item_ids"] = []string{"fact:does-not-exist"}
	})
	if _, _, err := ParseModelOutputFlexible(staleReference, source, facts); err == nil {
		t.Fatal("失效引用必须被拒绝")
	} else if ShouldRetryAfterLayoutRejection(err) {
		t.Fatalf("失效引用不属于可确定性纠正的拒绝，不应重试；错误=%v", err)
	}

	// 文本类组件显式带空 item_ids 必须仍然被接受：schema 必填不等于要求非空。
	withTextBlock := itemsOutputJSON(t, ids, func(output map[string]any) {
		sections := output["sections"].([]any)
		sections = append(sections, map[string]any{
			"component": ComponentTextBlock,
			"emphasis":  EmphasisSecondary,
			"width":     WidthFull,
			"height":    HeightNormal,
			"title":     "合成说明",
			"hint":      "",
			"body":      "合成说明正文。",
			"item_ids":  []string{},
			"actions":   []string{},
		})
		output["sections"] = sections
	})
	if _, _, err := ParseModelOutputFlexible(withTextBlock, source, facts); err != nil {
		t.Fatalf("文本区块带空 item_ids 必须仍然合法：%v", err)
	}
}

// 提示词与重试说明必须把同一条规则说清楚：schema 是约束，提示词是同一条规则的
// 自然语言副本；两处不一致时模型没有稳定依据。
func TestOverviewPromptStatesItemIDsRequirement(t *testing.T) {
	for _, want := range []string{
		"item_ids is required on every section",
		"requires_items is true",
		"empty item_ids array",
	} {
		if !strings.Contains(OverviewSystemPrompt, want) {
			t.Fatalf("系统提示缺少 %q", want)
		}
	}
	if !strings.Contains(OverviewRetryInstruction, "item_ids") {
		t.Fatalf("重试纠正说明必须点名 item_ids：%q", OverviewRetryInstruction)
	}
}
