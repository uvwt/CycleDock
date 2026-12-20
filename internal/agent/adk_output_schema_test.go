package agent

import (
	"encoding/json"
	"testing"

	"google.golang.org/genai"

	"github.com/uvwt/CycleDock/internal/overview"
)

// 生产 2026-12-20 的真实失败：概要请求在 codex/Responses 路由上被上游以
// HTTP 400 拒收，错误体为 code=invalid_json_schema、type=invalid_request_error、
// param=text.format.schema。原因是概要 schema 里有可选字段（根对象的 aside，
// 区块对象的 actions/body/bullets/hint/item_ids/metric/progress），
// 而请求同时声明了 strict=true。
//
// 本用例钉住修复后的语义：schema 形状一个字不改，只按自身能力决定是否声明
// 严格模式，从而不再发出会被判非法的请求。
func TestOverviewOutputSchemaDoesNotClaimUnsupportedStrictMode(t *testing.T) {
	output, err := adkOutputSchema(&genai.GenerateContentConfig{
		ResponseMIMEType:   "application/json",
		ResponseJsonSchema: overview.OverviewOutputSchema(),
	})
	if err != nil {
		t.Fatalf("build overview output schema: %v", err)
	}
	if output == nil {
		t.Fatal("概要必须有结构化输出契约")
	}
	if output.Strict {
		t.Fatal("概要 schema 含可选字段，不能被声明为严格模式：上游会以 invalid_json_schema 拒收整份请求")
	}
	// schema 本身不得被改写：概要解析、枚举校验与布局渲染都依赖这份结构。
	before, _ := json.Marshal(overview.OverviewOutputSchema())
	after, _ := json.Marshal(output.Schema)
	if string(before) != string(after) {
		t.Fatalf("修复不应改动 schema 形状\nbefore=%s\nafter=%s", before, after)
	}
	if output.Name != "response" {
		t.Fatalf("schema 名称应保持不变，got %q", output.Name)
	}
}

// 反过来也要成立：完全必填、additionalProperties=false 的 schema 仍应保留严格模式，
// 否则等于用修复一个用例的代价削弱其它结构化输出的约束。
func TestStrictSchemaCompatibleKeepsFullyRequiredSchema(t *testing.T) {
	schema := map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"title", "description"},
		"properties": map[string]any{
			"title":       map[string]any{"type": "string"},
			"description": map[string]any{"type": "string"},
		},
	}
	if !strictSchemaCompatible(schema) {
		t.Fatal("全字段必填的 schema 必须仍声明严格模式")
	}
	output, err := adkOutputSchema(&genai.GenerateContentConfig{
		ResponseMIMEType:   "application/json",
		ResponseJsonSchema: schema,
	})
	if err != nil {
		t.Fatalf("build output schema: %v", err)
	}
	if !output.Strict {
		t.Fatal("讨论标题/描述 schema 全字段必填，应保持严格模式")
	}
}

// 具体违例要能被识别，避免把「哪里不合规」退化成不透明布尔值：
// 缺 required、additionalProperties 缺省或为 true、以及嵌套对象里的同类问题。
func TestStrictSchemaCompatibleRejectsNonStrictShapes(t *testing.T) {
	for name, schema := range map[string]map[string]any{
		"optional property": {
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"a"},
			"properties": map[string]any{
				"a": map[string]any{"type": "string"},
				"b": map[string]any{"type": "string"},
			},
		},
		"missing additionalProperties": {
			"type":     "object",
			"required": []string{"a"},
			"properties": map[string]any{
				"a": map[string]any{"type": "string"},
			},
		},
		"open additionalProperties": {
			"type":                 "object",
			"additionalProperties": true,
			"required":             []string{"a"},
			"properties": map[string]any{
				"a": map[string]any{"type": "string"},
			},
		},
		"nested optional property": {
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"list"},
			"properties": map[string]any{
				"list": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"required":             []string{"x"},
						"properties": map[string]any{
							"x": map[string]any{"type": "string"},
							"y": map[string]any{"type": "string"},
						},
					},
				},
			},
		},
	} {
		if strictSchemaCompatible(schema) {
			t.Fatalf("%s 应被判为不满足严格模式", name)
		}
	}
}
