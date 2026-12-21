package overview

import (
	"testing"
)

// 生产 2026-12-21 21:20/21:21 两次失败：输出 3.8–5.6KB、传输正常、finish_reason=stop，
// 但被 store 前的严格校验判 invalid_layout / item_unknown。也就是说模型引用了「输入里
// 真实存在、但这一处不允许」的 id：改写清单只认 fact/message 条目，区块 item_ids 只认
// 本轮真实候选。此前 schema 对 id 空间毫无约束（两种 item_id 都只是裸字符串），
// 模型只能靠提示词猜，猜错就整份判废。
//
// 本用例钉住修复后的契约：按输入派生 schema 时，两条口径都投影成枚举，
// 且与解析侧的允许集合同源；不派生时（结构自检用）保持原来的裸字符串形状。
func TestOverviewOutputSchemaNarrowsItemIDsToThisRoundCandidates(t *testing.T) {
	input := ModelInput{
		Items: []ModelItem{
			{ItemID: "fact:alpha", Kind: "fact"},
			{ItemID: "message:card-1", Kind: "message"},
			{ItemID: "running:card-2", Kind: "running"},
		},
		Checkins: []ModelCheckin{{ItemID: "checkin:card-3"}},
		Routine:  []ModelRoutine{{ItemID: "routine:card-3"}},
	}
	schema := OverviewOutputSchemaForInput(input)

	rewriteEnum := nestedEnum(t, schema,
		"properties", "items", "items", "properties", "item_id")
	wantRewrite := []string{"fact:alpha", "message:card-1"}
	if !equalStrings(rewriteEnum, wantRewrite) {
		t.Fatalf("items rewrite enum = %v, want %v (只有 fact/message 可改写)", rewriteEnum, wantRewrite)
	}

	sectionEnum := nestedEnum(t, schema,
		"properties", "sections", "items", "properties", "item_ids", "items")
	wantSection := []string{"fact:alpha", "message:card-1", "running:card-2", "checkin:card-3", "routine:card-3"}
	if !equalStrings(sectionEnum, wantSection) {
		t.Fatalf("section item_ids enum = %v, want %v (本轮真实候选)", sectionEnum, wantSection)
	}

	// 改写清单比区块更窄这件事必须体现在枚举上，而不只是提示词里的一句话。
	for _, id := range []string{"running:card-2", "checkin:card-3", "routine:card-3"} {
		if containsID(rewriteEnum, id) {
			t.Fatalf("items rewrite enum 不该包含 %q：只有 fact/message 条目可改写标题", id)
		}
	}
	asideEnum := nestedEnum(t, schema,
		"properties", "aside", "items", "properties", "item_ids", "items")
	if !equalStrings(asideEnum, wantSection) {
		t.Fatalf("aside item_ids enum = %v, want %v", asideEnum, wantSection)
	}
}

// 不带输入的 OverviewOutputSchema 保持原形状（不做枚举收窄），避免结构自检与
// 其它调用方意外拿到一份带本轮 id 的 schema。
func TestOverviewOutputSchemaWithoutInputKeepsBareItemIDs(t *testing.T) {
	schema := OverviewOutputSchema()
	for _, path := range [][]string{
		{"properties", "items", "items", "properties", "item_id"},
		{"properties", "sections", "items", "properties", "item_ids", "items"},
	} {
		node := nestedObject(t, schema, path...)
		if _, ok := node["enum"]; ok {
			t.Fatalf("%v 不应带 enum", path)
		}
		if node["type"] != "string" {
			t.Fatalf("%v 应保持 string 子 schema，实际 %v", path, node["type"])
		}
	}
}

// nestedObject 沿 path 逐层取 map；任一层的形状不符就直接失败，避免用例自己吞掉结构变化。
func nestedObject(t *testing.T, root map[string]any, path ...string) map[string]any {
	t.Helper()
	current := root
	for _, key := range path {
		next, ok := current[key].(map[string]any)
		if !ok {
			t.Fatalf("schema path %v: %q 不是对象（%T）", path, key, current[key])
		}
		current = next
	}
	return current
}

// nestedEnum 取某个子 schema 的 enum；没有 enum 返回 nil。
func nestedEnum(t *testing.T, root map[string]any, path ...string) []string {
	t.Helper()
	node := nestedObject(t, root, path...)
	switch list := node["enum"].(type) {
	case nil:
		return nil
	case []string:
		return list
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			value, ok := item.(string)
			if !ok {
				t.Fatalf("schema path %v: enum 含非字符串元素 %T", path, item)
			}
			out = append(out, value)
		}
		return out
	default:
		t.Fatalf("schema path %v: enum 形状异常 %T", path, node["enum"])
		return nil
	}
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func containsID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}
