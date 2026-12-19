package overview

import (
	"fmt"
	"strings"
	"testing"

	"github.com/uvwt/CycleDock/internal/store"
)

// minimalValidOutput 返回一份恰好通过严格校验的最小输出：一条摘要、一个统计区。
func minimalValidOutput() string {
	return `{"summary":"一切正常，没有待处理事项。","items":[],"routine_notes":[],` +
		`"sections":[{"component":"stat_strip","emphasis":"compact","title":"计数","hint":"","item_ids":[],"actions":[]}]}`
}

func healthyFixture() (store.ProjectOverviewSource, []Fact) {
	healthy := newCard("ongoing", "active", "备份巡检")
	healthy.Health = "healthy"
	source := newSource(healthy)
	return source, BuildFacts(source)
}

// 上游偶尔会把合法 JSON 包进代码块：这种包装可以精确剥离后按原样重新校验。
func TestParseModelOutputFlexibleRecoversFencedJSON(t *testing.T) {
	valid := minimalValidOutput()
	source, facts := healthyFixture()

	wrapped := "```json\n" + valid + "\n```"
	stored, recoveryKind, err := ParseModelOutputFlexible(wrapped, source, facts)
	if err != nil {
		t.Fatalf("fenced JSON should be recovered, got %v", err)
	}
	// 恢复时必须带回「被救回的那次严格校验失败点」，否则日志里无法说明命中了哪种包装。
	if recoveryKind != ParseFailureJSONInvalid {
		t.Fatalf("recovery kind=%q, want %q", recoveryKind, ParseFailureJSONInvalid)
	}
	if stored.Summary != "一切正常，没有待处理事项。" {
		t.Fatalf("unexpected summary: %q", stored.Summary)
	}
	if len(stored.Sections) != 1 || stored.Sections[0].Component != ComponentStatStrip {
		t.Fatalf("unexpected sections: %+v", stored.Sections)
	}
}

// 前后夹了说明文字时同样只取那一个顶层 JSON 对象。
func TestParseModelOutputFlexibleRecoversProseAroundJSON(t *testing.T) {
	valid := minimalValidOutput()
	source, facts := healthyFixture()

	wrapped := "好的，下面是结果：\n" + valid + "\n以上仅供参考。"
	stored, recoveryKind, err := ParseModelOutputFlexible(wrapped, source, facts)
	if err != nil {
		t.Fatalf("prose-wrapped JSON should be recovered, got %v", err)
	}
	if recoveryKind != ParseFailureJSONInvalid {
		t.Fatalf("recovery kind=%q, want %q", recoveryKind, ParseFailureJSONInvalid)
	}
	// 恢复后的结果必须与严格解析完全一致，不能因为降级而丢掉任何字段。
	if stored.Summary != "一切正常，没有待处理事项。" || len(stored.Sections) != 1 {
		t.Fatalf("recovered output differs from strict parse: %+v", stored)
	}
}

// 严格输出不该走兼容路径，recovered 必须为 false。
func TestParseModelOutputFlexibleKeepsStrictOutputAsIs(t *testing.T) {
	valid := minimalValidOutput()
	source, facts := healthyFixture()

	if _, recoveryKind, err := ParseModelOutputFlexible(valid, source, facts); err != nil || recoveryKind != "" {
		t.Fatalf("strict output must parse once without recovery, kind=%q err=%v", recoveryKind, err)
	}
}

// 兼容路径绝不放宽校验：引用了未知条目、未知组件时仍然整体拒绝。
func TestParseModelOutputFlexibleStillRejectsInvalidContent(t *testing.T) {
	source, facts := healthyFixture()

	cases := []struct {
		name string
		raw  string
		kind string
	}{
		{
			name: "unknown component",
			raw: "```json\n" + `{"summary":"正常。","items":[],"routine_notes":[],` +
				`"sections":[{"component":"giant_banner","emphasis":"compact","title":"标题","hint":"","item_ids":[],"actions":[]}]}` + "\n```",
			kind: ParseFailureLayoutComponent,
		},
		{
			name: "unknown item reference",
			raw: "```json\n" + `{"summary":"正常。","items":[{"item_id":"fact:does-not-exist","title":"标题","next_step":"步骤"}],` +
				`"routine_notes":[],"sections":[{"component":"attention_list","emphasis":"primary","title":"标题","hint":"","item_ids":["fact:does-not-exist"],"actions":[]}]}` + "\n```",
			kind: ParseFailureItemUnknown,
		},
		{
			name: "empty summary",
			raw: "```json\n" + `{"summary":"  ","items":[],"routine_notes":[],` +
				`"sections":[{"component":"stat_strip","emphasis":"compact","title":"计数","hint":"","item_ids":[],"actions":[]}]}` + "\n```",
			kind: ParseFailureTextInvalid,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, recoveryKind, err := ParseModelOutputFlexible(test.raw, source, facts)
			if err == nil {
				t.Fatal("invalid content must stay rejected even when wrapped")
			}
			if recoveryKind != "" {
				t.Fatalf("invalid content must not be marked recovered, kind=%q", recoveryKind)
			}
			if got := ClassifyParseFailure(err); got != test.kind {
				t.Fatalf("kind=%q, want %q (err=%v)", got, test.kind, err)
			}
		})
	}
}

// 完全没有 JSON 对象的输出不能被猜内容，错误保持原样。
func TestParseModelOutputFlexibleKeepsOriginalErrorWithoutJSON(t *testing.T) {
	source, facts := healthyFixture()

	raw := "抱歉，我无法完成这个请求。"
	stored, recoveryKind, err := ParseModelOutputFlexible(raw, source, facts)
	if err == nil {
		t.Fatalf("plain prose must not be recovered, got %+v", stored)
	}
	if recoveryKind != "" {
		t.Fatalf("plain prose must not be marked recovered, kind=%q", recoveryKind)
	}
	if got := ClassifyParseFailure(err); got != ParseFailureJSONInvalid {
		t.Fatalf("kind=%q, want %q", got, ParseFailureJSONInvalid)
	}
}

// 枚举映射必须稳定：不同失败点不能被压成同一类。
func TestClassifyParseFailureDistinguishesStages(t *testing.T) {
	cases := []struct {
		raw  string
		kind string
	}{
		{`not json at all`, ParseFailureJSONInvalid},
		{`{"summary":"正常。"}{"summary":"正常。"}`, ParseFailureTrailingContent},
		{`{"summary":"正常。","items":[],"routine_notes":[],"sections":[]}`, ParseFailureLayoutEmpty},
		{`{"summary":"正常。","items":[],"routine_notes":[],"sections":[{"component":"stat_strip","emphasis":"compact","title":"计数","hint":"","item_ids":[],"actions":["delete_project"]}]}`, ParseFailureLayoutField},
	}
	source, facts := healthyFixture()
	seen := map[string]string{}
	for _, test := range cases {
		_, err := ParseModelOutput(test.raw, source, facts)
		if err == nil {
			t.Fatalf("case %q must fail", test.raw)
		}
		got := ClassifyParseFailure(err)
		if got != test.kind {
			t.Fatalf("raw %q: kind=%q, want %q (err=%v)", test.raw, got, test.kind, err)
		}
		if previous, ok := seen[got]; ok {
			t.Fatalf("kind %q reused for %q and %q", got, previous, test.raw)
		}
		seen[got] = test.raw
		if strings.Contains(got, " ") {
			t.Fatalf("kind %q must be a bare enumeration", got)
		}
	}
	if fmt.Sprintf("%v", seen) == "" {
		t.Fatal("no kinds classified")
	}
}
