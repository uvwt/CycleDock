package modelclient

import (
	"errors"
	"net/http"
	"strings"
)

// routeUpstreamTransientCodes 是「上游/中转侧偶发失败」这类 provider 侧错误码。
//
// 这类错误与请求内容无关：上游那一刻挂了、超时或过载，换一条路由或者等几百
// 毫秒重发就可能成功。但部分 OpenAI 兼容中转会把它们包装成 HTTP 400（生产
// 表现为 {"error":{"code":"upstream_error",...}}），如果沿用「400 = 请求参数
// 错误」的处理方式，整轮会直接失败。这里只按精确码列举白名单，不做前缀或
// 子串猜测：invalid_request_error、context_length_exceeded、model_not_found
// 这类必须改请求或换历史长度的错误不能被当成路由故障。
var routeUpstreamTransientCodes = map[string]bool{
	"upstream_error":            true,
	"upstream_timeout":          true,
	"upstream_timed_out":        true,
	"upstream_failed":           true,
	"upstream_failure":          true,
	"upstream_unavailable":      true,
	"upstream_overloaded":       true,
	"provider_error":            true,
	"provider_timeout":          true,
	"provider_unavailable":      true,
	"provider_overloaded":       true,
	"overloaded_error":          true,
	"service_unavailable":       true,
	"internal_server_error":     true,
	"no_available_channel":      true,
	"no_channel_available":      true,
	"channel_unavailable":       true,
	"no_provider_available":     true,
	"all_providers_unavailable": true,
}

// routeUpstreamTransientTypes 用于错误体只给 type 不给 code 的网关写法。
//
// 只收录明确指向上游内部故障的类型名；api_error、new_api_error 这类
// 通用包裹类型故意不收，否则网关用同一 type 返回参数错误时会被误判。
var routeUpstreamTransientTypes = map[string]bool{
	"upstream_error":   true,
	"provider_error":   true,
	"overloaded_error": true,
	"server_error":     true,
}

// 请求错误可能只给 type。code 和 type 共用同一份排除表，优先于上游标记和文本兜底。
var routeUpstreamClientErrorCodes = map[string]bool{
	"invalid_request_error":   true,
	"invalid_request":         true,
	"invalid_request_body":    true,
	"invalid_parameter":       true,
	"context_length_exceeded": true,
	"model_not_found":         true,
}

// routeUpstreamTransientMessageMarkers 是没有可识别 code/type 时的文本兜底。
//
// 只保留明确描述上游/中转自身故障的说法，不能出现 "error"、"failed" 这类
// 宽泛词，否则普通参数错误也会被当成可切换的路由故障。
var routeUpstreamTransientMessageMarkers = []string{
	"upstream error",
	"upstream request failed",
	"upstream failed",
	"upstream timeout",
	"upstream timed out",
	"no available channel",
	"no available channels",
	"no provider available",
}

// IsRouteUpstreamTransientError 判断上游错误是否属于「provider 侧偶发失败」。
//
// 只处理 HTTP 400：401/402/403/404/408/429/5xx 本身已按状态码算作路由故障。
// 400 默认是请求参数错误，必须在错误体里看到明确的上游侧证据才允许按路由
// 级可重试处理：命中 error.code / error.type 白名单，或命中很窄的文本兜底。
func IsRouteUpstreamTransientError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		return false
	}
	failure := parseProviderFailure(apiErr.Body)
	if routeUpstreamClientErrorCodes[failure.code] || routeUpstreamClientErrorCodes[failure.typeName] ||
		routeUpstreamClientErrorCodes[failure.nestedCode] || routeUpstreamClientErrorCodes[failure.nestedType] {
		return false
	}
	if routeUpstreamTransientCodes[failure.code] || routeUpstreamTransientTypes[failure.typeName] {
		return true
	}
	message := strings.ToLower(failure.message)
	for _, marker := range routeUpstreamTransientMessageMarkers {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}
