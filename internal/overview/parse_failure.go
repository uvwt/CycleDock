package overview

import (
	"errors"
	"strings"

	"github.com/uvwt/CycleDock/internal/store"
)

// 模型输出被拒的具体失败点。这些取值会进内部诊断日志，用来区分
// 「输入序列化失败」「JSON 不可解析」「字段/布局不合规」等不同原因；
// 它们只是枚举，不含任何模型正文，可以安全落日志。
const (
	ParseFailureJSONInvalid      = "json_invalid"
	ParseFailureTrailingContent  = "trailing_content"
	ParseFailureTextInvalid      = "text_invalid"
	ParseFailureMarkdownInvalid  = "markdown_invalid"
	ParseFailureItemsLimit       = "items_limit"
	ParseFailureItemDuplicate    = "item_duplicate"
	ParseFailureItemUnknown      = "item_unknown"
	ParseFailureRoutineLimit     = "routine_limit"
	ParseFailureRoutineInvalid   = "routine_invalid_card"
	ParseFailureRoutineUnknown   = "routine_unknown"
	ParseFailureRoutineDuplicate = "routine_duplicate"
	ParseFailureLayoutEmpty      = "layout_empty"
	ParseFailureLayoutLimit      = "layout_limit"
	ParseFailureLayoutComponent  = "layout_component"
	ParseFailureLayoutEmphasis   = "layout_emphasis"
	ParseFailureLayoutField      = "layout_field"
	ParseFailureUnknown          = "unknown"
)

// parseFailurePrefixes 把校验函数固定的错误前缀映射成稳定枚举。
// 这里只按我们自己的错误文案前缀匹配，不解析上游错误文本，
// 因此不会把模型输出或请求正文带出来。
var parseFailurePrefixes = []struct {
	prefix string
	kind   string
}{
	{"invalid overview JSON", ParseFailureJSONInvalid},
	{"unexpected trailing overview content", ParseFailureTrailingContent},
	{"overview items exceed limit", ParseFailureItemsLimit},
	{"overview item ", ParseFailureItemUnknown},
	{"overview routine notes exceed limit", ParseFailureRoutineLimit},
	{"overview routine note has invalid card_id", ParseFailureRoutineInvalid},
	{"overview routine note ", ParseFailureRoutineUnknown},
	{"overview layout has no sections", ParseFailureLayoutEmpty},
	{"overview layout exceeds", ParseFailureLayoutLimit},
	{"overview layout references unknown component", ParseFailureLayoutComponent},
	{"overview layout uses disallowed emphasis", ParseFailureLayoutEmphasis},
	{"overview section ", ParseFailureLayoutField},
	{"overview ", ParseFailureTextInvalid},
}

// ClassifyParseFailure 把解析/校验错误归到上面的枚举；无法归类的返回 unknown。
func ClassifyParseFailure(err error) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	switch {
	case strings.Contains(message, "is duplicated") && strings.HasPrefix(message, "overview item "):
		return ParseFailureItemDuplicate
	case strings.Contains(message, "is duplicated") && strings.HasPrefix(message, "overview routine note "):
		return ParseFailureRoutineDuplicate
	}
	for _, entry := range parseFailurePrefixes {
		if strings.HasPrefix(message, entry.prefix) {
			// 「overview item ...」既可能是重复也可能是未知引用，上面已单独处理重复。
			return entry.kind
		}
	}
	return ParseFailureUnknown
}

// ParseModelOutputFlexible 在严格解析失败时做一次有限的兼容降级：
// 只处理「上游把合法 JSON 包在代码块或前后加了一段说明」这一种情况，
// 精确地取出成对的顶层 JSON 对象重新走同一套严格校验。
// 它不会放宽字段、ID 引用或布局校验，也不会猜测缺失内容。
//
// 第二个返回值是被救回那次的严格校验失败枚举：非空即表示走了兼容路径，
// 由调用方记一条安全日志；没有恢复时为 ""（成功但无需记录）。
func ParseModelOutputFlexible(raw string, source store.ProjectOverviewSource, facts []Fact) (Stored, string, error) {
	stored, err := ParseModelOutput(raw, source, facts)
	if err == nil {
		return stored, "", nil
	}
	originalKind := ClassifyParseFailure(err)
	if originalKind != ParseFailureJSONInvalid {
		return Stored{}, "", err
	}
	candidate, ok := extractTopLevelJSONObject(raw)
	if !ok {
		return Stored{}, "", err
	}
	stored, retryErr := ParseModelOutput(candidate, source, facts)
	if retryErr != nil {
		// 剥离包装后再校验仍然失败时，返回这次校验的错误：它指出的是具体失败点
		// （未知组件、未知条目引用等），比「开头有反引号」可归因得多。
		return Stored{}, "", retryErr
	}
	return stored, originalKind, nil
}

// extractTopLevelJSONObject 从文本里取出第一个成对的顶层 JSON 对象。
// 只做括号配对（识别字符串与转义），不解析语义；取到的文本仍会走完整校验。
func extractTopLevelJSONObject(raw string) (string, bool) {
	start := strings.Index(raw, "{")
	if start < 0 {
		return "", false
	}
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(raw); i++ {
		char := raw[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case char == '\\':
				escaped = true
			case char == '"':
				inString = false
			}
			continue
		}
		switch char {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				candidate := raw[start : i+1]
				// 只有确实是「被包裹的 JSON」才降级：原样就是这段文本时不算兼容场景。
				if candidate == strings.TrimSpace(raw) {
					return "", false
				}
				// 概要输出必然带摘要字段；否则多半是说明里举的例子，不去猜。
				if !strings.Contains(candidate, `"summary"`) {
					return "", false
				}
				return candidate, true
			}
		}
	}
	return "", false
}

// ParseFailureError 保留一个稳定可判等的包装，便于调用方用 errors.As 拿到枚举，
// 而不依赖错误文案。
type ParseFailureError struct {
	Kind string
	Err  error
}

func (e *ParseFailureError) Error() string {
	if e == nil || e.Err == nil {
		return "overview output rejected"
	}
	return e.Err.Error()
}

func (e *ParseFailureError) Unwrap() error { return e.Err }

// ParseFailureKindOf 优先从包装里取枚举，退化到文案前缀匹配。
func ParseFailureKindOf(err error) string {
	var failure *ParseFailureError
	if errors.As(err, &failure) && failure.Kind != "" {
		return failure.Kind
	}
	return ClassifyParseFailure(err)
}
