package agent

import (
	"encoding/json"
	"testing"

	"github.com/uvwt/CycleDock/internal/overview"
)

// 生产 2026-12-21 21:20/21:21 的两次失败都是 invalid_layout / item_unknown：输出不短
// （3.8–5.6KB、finish_reason=stop）、传输正常，但引用了一个「输入里真实存在、这一处却
// 不允许」的 id。原因是发给模型的结构化契约对 id 空间零约束：改写清单的 item_id 与
// 区块的 item_ids 都只是裸字符串，模型只能靠提示词猜「哪个 id 属于哪个字段」。
//
// 本用例断言真正发给模型的契约（overviewCompletionRequest 构造的那一份）：
// 1. 改写清单 item_id 的枚举 = 本轮 fact/message 条目；
// 2. 区块 item_ids 的枚举 = 本轮全部真实候选；
// 3. 运行态/巡检/例行的 id 不在改写清单枚举里（线上被判 item_unknown 的正是这类引用）。
func TestOverviewRequestContractNarrowsItemIDs(t *testing.T) {
	source := syntheticProductionScaleSource(t)
	input, payload, _ := syntheticProductionScaleInput(source)
	request := overviewCompletionRequest(payload, overview.OverviewOutputSchemaForInput(input), overview.OverviewSystemPrompt)
	if request.Config == nil || request.Config.ResponseJsonSchema == nil {
		t.Fatal("overview request must carry the structured output schema")
	}
	schema, ok := request.Config.ResponseJsonSchema.(map[string]any)
	if !ok {
		t.Fatalf("overview request schema 形状异常: %T", request.Config.ResponseJsonSchema)
	}

	rewriteEnum := agentNestedEnum(t, schema, "properties", "items", "items", "properties", "item_id")
	sectionEnum := agentNestedEnum(t, schema, "properties", "sections", "items", "properties", "item_ids", "items")

	wantRewrite := make([]string, 0, len(input.Items))
	wantSection := make([]string, 0, len(input.Items)+len(input.Checkins)+len(input.Routine))
	for _, item := range input.Items {
		wantSection = append(wantSection, item.ItemID)
		if item.Kind == "fact" || item.Kind == "message" {
			wantRewrite = append(wantRewrite, item.ItemID)
		}
	}
	for _, checkin := range input.Checkins {
		wantSection = append(wantSection, checkin.ItemID)
	}
	for _, routine := range input.Routine {
		wantSection = append(wantSection, routine.ItemID)
	}
	if !agentSameStrings(rewriteEnum, wantRewrite) {
		t.Fatalf("改写清单枚举 %d 项，期望本轮 fact/message 条目 %d 项", len(rewriteEnum), len(wantRewrite))
	}
	if !agentSameStrings(sectionEnum, wantSection) {
		t.Fatalf("区块 item_ids 枚举 %d 项，期望本轮真实候选 %d 项", len(sectionEnum), len(wantSection))
	}
	// 概要 schema 含可选字段，仍然不能被声明为严格模式；上游会以 invalid_json_schema 拒收整份请求。
	// 注入枚举不该改变这个判定，这里顺手钉住，避免以后有人靠「加枚举」把它推成严格模式。
	if strictSchemaCompatible(schema) {
		t.Fatal("带枚举的概要 schema 仍含可选字段，不能声明严格模式")
	}
	// 枚举必须能被 JSON 往返完整保留（请求体走 json.Marshal），否则模型收到的等于没有枚举。
	encoded, err := json.Marshal(schema)
	if err != nil {
		t.Fatalf("marshal overview schema: %v", err)
	}
	var roundTripped map[string]any
	if err := json.Unmarshal(encoded, &roundTripped); err != nil {
		t.Fatalf("unmarshal overview schema: %v", err)
	}
	if got := agentNestedEnum(t, roundTripped, "properties", "items", "items", "properties", "item_id"); !agentSameStrings(got, rewriteEnum) {
		t.Fatalf("JSON 往返后改写清单枚举变化: %d → %d 项", len(rewriteEnum), len(got))
	}

	// 线上失败的直接成因：把输入里真实存在、但不可改写的条目（这里是与生产同规模的
	// 运行中条目）写进改写清单，旧契约下这就是一份「合法 JSON、必被校验拒绝」的输出。
	runningID := ""
	for _, item := range input.Items {
		if item.Kind == "running" {
			runningID = item.ItemID
			break
		}
	}
	if runningID == "" {
		t.Fatal("同规模夹具应包含运行中条目，否则本用例覆盖不到线上失败形态")
	}
	if agentContainsID(rewriteEnum, runningID) {
		t.Fatalf("改写清单枚举不得包含运行中条目 %q", runningID)
	}
	if !agentContainsID(sectionEnum, runningID) {
		t.Fatalf("区块枚举应包含运行中条目 %q（running_list 要能引用它）", runningID)
	}
}

// 同规模、且只使用契约枚举里的 id 构造回答，必须通过生产同一套严格校验。
// 这不是真模型实测，而是把「契约允许的取值集合 ⊂ 校验接受的取值集合」钉在用例里：
// 收窄本身不放宽任何校验规则，改完以后模型照着契约作答就能落地。
func TestOverviewAnswerBuiltFromContractEnumPassesStrictValidation(t *testing.T) {
	source := syntheticProductionScaleSource(t)
	input, payload, _ := syntheticProductionScaleInput(source)
	request := overviewCompletionRequest(payload, overview.OverviewOutputSchemaForInput(input), overview.OverviewSystemPrompt)
	rawSchema, ok := request.Config.ResponseJsonSchema.(map[string]any)
	if !ok {
		t.Fatalf("overview request schema 形状异常: %T", request.Config.ResponseJsonSchema)
	}
	rewriteEnum := agentNestedEnum(t, rawSchema, "properties", "items", "items", "properties", "item_id")

	answer := syntheticProductionScaleAnswer(input)
	var decoded struct {
		Items []struct {
			ItemID   string `json:"item_id"`
			Title    string `json:"title"`
			NextStem string `json:"next_step"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(answer), &decoded); err != nil {
		t.Fatalf("decode synthetic answer: %v", err)
	}
	if len(decoded.Items) == 0 || len(decoded.Items) > len(rewriteEnum) {
		t.Fatalf("synthetic answer items=%d, rewrite enum=%d", len(decoded.Items), len(rewriteEnum))
	}
	for _, item := range decoded.Items {
		if !agentContainsID(rewriteEnum, item.ItemID) {
			t.Fatalf("合成回答改写了契约枚举之外的 id %q", item.ItemID)
		}
	}

	stored, recovery, err := overview.ParseModelOutputFlexible(answer, source, overview.BuildFacts(source))
	if err != nil {
		t.Fatalf("同规模且只引用契约枚举的回答必须通过严格校验: %v (kind=%s)", err, overview.ParseFailureKindOf(err))
	}
	if recovery.Recovered() {
		t.Fatalf("合规回答不该触发降级恢复: %+v", recovery)
	}
	if len(stored.Items) == 0 || len(stored.Sections) == 0 || stored.Summary == "" {
		t.Fatalf("unexpected stored shape: items=%d sections=%d summary_len=%d", len(stored.Items), len(stored.Sections), len(stored.Summary))
	}
}

func agentNestedEnum(t *testing.T, root map[string]any, path ...string) []string {
	t.Helper()
	current := root
	for _, key := range path {
		next, ok := current[key].(map[string]any)
		if !ok {
			t.Fatalf("schema path %v: %q 不是对象（%T）", path, key, current[key])
		}
		current = next
	}
	switch list := current["enum"].(type) {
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
		t.Fatalf("schema path %v: enum 形状异常 %T", path, current["enum"])
		return nil
	}
}

func agentContainsID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

func agentSameStrings(got, want []string) bool {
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
