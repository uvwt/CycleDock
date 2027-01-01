package modelclient

import (
	"errors"
	"net/http"
)

// ProviderFailureCategory 是上游请求失败的闭集归类，只用于日志与诊断。
//
// 为什么需要这一层：生产排查时唯一能拿到的就是「HTTP 400」，而同一个 400 可能是
// 请求参数不被某个 provider 接受、上下文超长、模型名不存在、额度不可用，也可能是
// 中转把上游故障包进了 400。这些情况的处理方式完全不同，必须有分类才能判断
// 「换路由会不会好」。分类结果只含枚举，绝不携带错误体原文——原文可能回显请求
// 内容、模型输出甚至凭据，一旦落盘无法回收。
type ProviderFailureCategory string

const (
	// ProviderFailureInvalidRequest：错误体给出了请求/参数类证据（白名单内的 code/type）。
	ProviderFailureInvalidRequest ProviderFailureCategory = "invalid_request"
	// ProviderFailureRequestRejected：HTTP 400 但错误体没有可识别的证据，只能说明这条路由拒收。
	ProviderFailureRequestRejected ProviderFailureCategory = "request_rejected"
	// ProviderFailureContextLength：上下文超出该模型的窗口上限。
	ProviderFailureContextLength ProviderFailureCategory = "context_length"
	// ProviderFailureModelNotFound：该路由的模型名在中转侧不存在。
	ProviderFailureModelNotFound ProviderFailureCategory = "model_not_found"
	// ProviderFailureQuota：账号额度、订阅限额、计费或账号停用。
	ProviderFailureQuota ProviderFailureCategory = "quota"
	// ProviderFailureUpstream：中转或上游自身偶发故障（换路由常常能成功）。
	ProviderFailureUpstream ProviderFailureCategory = "upstream_transient"
	// ProviderFailureAuth：认证/凭据问题。
	ProviderFailureAuth ProviderFailureCategory = "auth"
	// ProviderFailureRateLimit：限流。
	ProviderFailureRateLimit ProviderFailureCategory = "rate_limit"
	// ProviderFailureServer：上游 5xx。
	ProviderFailureServer ProviderFailureCategory = "server_error"
	// ProviderFailureTimeout：上游或链路超时。
	ProviderFailureTimeout ProviderFailureCategory = "timeout"
	// ProviderFailureUnknown：状态码不在上述范围。
	ProviderFailureUnknown ProviderFailureCategory = "unknown"
)

// providerParamWhitelist 是允许进日志的请求体参数名。
//
// 参数名同样来自上游错误体，可能是任意文本；只按精确名匹配已知字段，
// 命中不了就不记。这样可以回答「是哪个参数被拒」，又不会把回显内容带进日志。
var providerParamWhitelist = map[string]string{
	"messages":         "messages",
	"model":            "model",
	"response_format":  "response_format",
	"reasoning_effort": "reasoning_effort",
	"tools":            "tools",
	"temperature":      "temperature",
	"stream":           "stream",
	"stream_options":   "stream_options",
	"max_tokens":       "max_tokens",
	"input":            "input",
}

// ProviderFailure 是一次模型请求失败的安全描述。
type ProviderFailure struct {
	// Status 是 HTTP 状态码；0 表示这条错误不是 API 错误（超时、断流、网络等）。
	Status int
	// Category 是闭集归类；空字符串表示不是 API 错误。
	Category ProviderFailureCategory
	// Param 只有在命中白名单时才填，例如 response_format。
	Param string
}

// DescribeProviderFailure 把一次模型请求错误归类成安全描述。
//
// 它只读取错误体里的 code / type / param 三个字段并映射到枚举，不返回任何原文。
func DescribeProviderFailure(err error) ProviderFailure {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode == 0 {
		return ProviderFailure{}
	}
	failure := ProviderFailure{Status: apiErr.StatusCode}
	if apiErr.StatusCode == http.StatusBadRequest {
		parsed := parseProviderFailure(apiErr.Body)
		failure.Param = providerParamWhitelist[parsed.param]
		failure.Category = describeBadRequestCategory(parsed)
		return failure
	}
	failure.Category = describeStatusCategory(apiErr.StatusCode)
	return failure
}

// describeBadRequestCategory 判断 400 属于哪类原因。
//
// 顺序有讲究：上下文超长与模型名不存在必须优先于通用的请求错误，
// 因为前两者决定了「换一条别的路由可能成功」，而通用请求错误只说明这条路由拒收。
func describeBadRequestCategory(failure providerFailure) ProviderFailureCategory {
	codes := []string{failure.code, failure.typeName, failure.nestedCode, failure.nestedType}
	for _, code := range codes {
		switch {
		case code == "context_length_exceeded":
			return ProviderFailureContextLength
		case code == "model_not_found":
			return ProviderFailureModelNotFound
		}
	}
	for _, code := range codes {
		if routeAccountUnavailableCodes[code] {
			return ProviderFailureQuota
		}
	}
	for _, code := range codes {
		if routeUpstreamTransientCodes[code] || routeUpstreamTransientTypes[code] {
			return ProviderFailureUpstream
		}
	}
	for _, code := range codes {
		if routeUpstreamClientErrorCodes[code] {
			return ProviderFailureInvalidRequest
		}
	}
	return ProviderFailureRequestRejected
}

// describeStatusCategory 把非 400 的状态码映射到闭集归类。
func describeStatusCategory(status int) ProviderFailureCategory {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ProviderFailureAuth
	case status == http.StatusPaymentRequired:
		return ProviderFailureQuota
	case status == http.StatusNotFound:
		return ProviderFailureModelNotFound
	case status == http.StatusRequestTimeout:
		return ProviderFailureTimeout
	case status == http.StatusTooManyRequests:
		return ProviderFailureRateLimit
	case status >= 500:
		return ProviderFailureServer
	}
	return ProviderFailureUnknown
}
