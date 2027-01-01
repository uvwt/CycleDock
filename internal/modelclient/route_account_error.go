package modelclient

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// routeAccountUnavailableCodes 是「当前路由自己的账号、额度或计费不可用」这类上游错误码。
//
// 400 里绝大多数是请求参数错误，换路由也不会成功，所以这里只按精确码列举白名单，
// 不做前缀或子串猜测：context_length_exceeded、model_not_found、invalid_request_error
// 这类错误必须改参数或换历史长度，不能当成路由故障去切换。
var routeAccountUnavailableCodes = map[string]bool{
	"subscription_sharing_usage_limit_exceeded": true,
	"insufficient_quota":                        true,
	"quota_exceeded":                            true,
	"quota_exhausted":                           true,
	"usage_limit_exceeded":                      true,
	"usage_limit_reached":                       true,
	"rate_limit_exceeded":                       true,
	"resource_exhausted":                        true,
	"billing_hard_limit_reached":                true,
	"billing_not_active":                        true,
	"credit_balance_too_low":                    true,
	"insufficient_balance":                      true,
	"account_deactivated":                       true,
	"account_suspended":                         true,
}

// routeAccountUnavailableMessageMarkers 是没有结构化 code 时的文本兜底。
//
// 只有错误体几乎不带结构化字段，或网关换了自定义 code 时才走这条路径，
// 因此只保留明确指向账号额度、订阅和计费的说法。这里不能出现 "exceeded"、
// "invalid" 这类宽泛词，否则上下文超长和参数错误会被误判成可切换的路由故障。
var routeAccountUnavailableMessageMarkers = []string{
	"insufficient quota",
	"quota exceeded",
	"quota has been exceeded",
	"usage limit",
	"subscription sharing",
	"credit balance is too low",
	"insufficient balance",
	"billing",
	"account is deactivated",
	"account has been disabled",
	"account is suspended",
}

// IsRouteAccountUnavailableError 判断上游错误是否属于「该路由自身账号/额度不可用」。
//
// 只处理 HTTP 400：401/402/403/404/408/429/5xx 本身已按状态码算作路由故障，
// 而 400 默认归为请求参数错误，必须在错误体里看到明确的额度、订阅、计费或账号停用
// 证据才允许切换路由。多家 OpenAI 兼容网关把这些情况包在 400 里（例如
// code=subscription_sharing_usage_limit_exceeded），性质等同 402/429，
// 换一条路由可能就能成功，所以应当继续 failover 而不是直接结束本轮。
func IsRouteAccountUnavailableError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		return false
	}
	failure := parseProviderFailure(apiErr.Body)
	if routeAccountUnavailableCodes[failure.code] || routeAccountUnavailableCodes[failure.typeName] {
		return true
	}
	message := strings.ToLower(failure.message)
	for _, marker := range routeAccountUnavailableMessageMarkers {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

// providerFailure 是错误体里参与判定的字段，保留原文 message 以便文本兜底。
type providerFailure struct {
	code     string
	typeName string
	message  string
	// param 是错误体声明的出错参数名；调用方只能按白名单使用，不能原样落盘。
	param string
	// 顶层可能只是网关包装，不能让它遮住 error 对象中的明确请求错误。
	nestedCode string
	nestedType string
}

// parseProviderFailure 按 OpenAI 兼容错误体取 code / type / message。
//
// 网关写法并不统一：字段可能在 error 对象里，也可能在顶层；code 有时是数字；
// 非 JSON 的纯文本错误体则整体当 message 使用（例如 http.Error 写出的纯文本 400）。
func parseProviderFailure(body string) providerFailure {
	text := strings.TrimSpace(body)
	if text == "" {
		return providerFailure{}
	}
	var payload struct {
		Error *struct {
			Message string          `json:"message"`
			Type    string          `json:"type"`
			Code    json.RawMessage `json:"code"`
			Param   string          `json:"param"`
		} `json:"error"`
		Message string          `json:"message"`
		Type    string          `json:"type"`
		Code    json.RawMessage `json:"code"`
		Param   string          `json:"param"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		return providerFailure{message: text}
	}
	failure := providerFailure{
		code:     normalizeErrorToken(jsonScalar(payload.Code)),
		typeName: normalizeErrorToken(payload.Type),
		message:  payload.Message,
		param:    normalizeErrorToken(payload.Param),
	}
	if payload.Error != nil {
		// 保留原有额度判定的取值顺序：message 优先用内层，code/type 优先用顶层。
		failure.nestedType = normalizeErrorToken(payload.Error.Type)
		failure.nestedCode = normalizeErrorToken(jsonScalar(payload.Error.Code))
		if failure.param == "" {
			failure.param = normalizeErrorToken(payload.Error.Param)
		}
		if message := strings.TrimSpace(payload.Error.Message); message != "" {
			failure.message = message
		}
		if failure.typeName == "" {
			failure.typeName = failure.nestedType
		}
		if failure.code == "" {
			failure.code = failure.nestedCode
		}
	}
	if strings.TrimSpace(failure.message) == "" {
		// 结构化错误体没给 message 时，原文仍是最可靠的兜底文本。
		failure.message = text
	}
	return failure
}

func normalizeErrorToken(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

// jsonScalar 把可能是字符串或数字的 JSON 标量转成字符串，其余类型一律忽略。
func jsonScalar(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	}
	return ""
}
