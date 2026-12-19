package modelclient

import (
	"fmt"
	"net/http"
	"testing"
)

// upstreamErrorBody 是生产 Trace 里 cpa.200399.xyz 中转原样返回的错误体形状：
// 上游偶发失败被包装成 HTTP 400，code 明确写着 upstream_error。
const upstreamErrorBody = `{"error":{"message":"upstream request failed: no available channel","type":"new_api_error","param":null,"code":"upstream_error"}}`

func TestUpstreamRejectsClientTypes(t *testing.T) {
	for _, typ := range []string{
		"invalid_request_error", "invalid_request", "invalid_request_body",
		"invalid_parameter", "context_length_exceeded", "model_not_found",
	} {
		t.Run(typ, func(t *testing.T) {
			body := fmt.Sprintf(`{"error":{"type":%q,"message":"upstream error"}}`, typ)
			if IsRouteUpstreamTransientError(&APIError{StatusCode: 400, Body: body}) {
				t.Errorf("client type %q must override message", typ)
			}
		})
	}
}

func TestIsRouteUpstreamTransientError(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		want bool
	}{
		{
			name: "生产错误体：400 upstream_error",
			body: upstreamErrorBody,
			want: true,
		},
		{
			name: "只有 type 标记上游故障",
			body: `{"error":{"message":"upstream connect error or disconnect/reset before headers","type":"upstream_error","code":null}}`,
			want: true,
		},
		{
			name: "上游过载类型",
			body: `{"error":{"message":"service is overloaded, please retry later","type":"overloaded_error"}}`,
			want: true,
		},
		{
			name: "provider 侧错误码",
			body: `{"code":"provider_error","message":"provider returned HTTP 503"}`,
			want: true,
		},
		{
			name: "无可用渠道的错误码",
			body: `{"error":{"message":"当前分组上游负载已饱和","type":"new_api_error","code":"no_available_channel"}}`,
			want: true,
		},
		{
			name: "错误体被摘要截断后靠文本兜底识别",
			body: `{"error":{"message":"upstream error: request to https://api.example.com/v1/chat/completions failed`,
			want: true,
		},
		{
			name: "纯文本上游失败",
			body: "upstream timeout while contacting provider",
			want: true,
		},
		{
			name: "上下文超长不能当成上游故障",
			body: `{"error":{"message":"This model's maximum context length is 128000 tokens. However, your messages resulted in 130000 tokens.","type":"invalid_request_error","code":"context_length_exceeded"}}`,
			want: false,
		},
		{
			name: "请求参数错误不能当成上游故障",
			body: `{"error":{"message":"Missing required parameter: 'messages'","type":"invalid_request_error","param":"messages","code":null}}`,
			want: false,
		},
		{
			name: "client type overrides transient code",
			body: `{"error":{"type":"invalid_request_error","code":"upstream_error"}}`,
		},
		{
			name: "client code overrides generic type",
			body: `{"error":{"type":"api_error","code":"invalid_parameter","message":"upstream timeout"}}`,
		},
		{
			name: "generic wrapper cannot hide client type",
			body: `{"type":"api_error","error":{"type":"invalid_request_error","message":"upstream timeout"}}`,
		},
		{
			name: "outer client type overrides nested transient type",
			body: `{"type":"invalid_request","error":{"type":"server_error","message":"upstream timeout"}}`,
		},
		{
			name: "wrapper code cannot hide nested client code",
			body: `{"code":"upstream_error","error":{"code":"model_not_found"}}`,
		},
		{
			name: "generic type alone is inconclusive",
			body: `{"error":{"type":"api_error","message":"missing parameter"}}`,
		},
		{
			name: "客户端错误码优先级高于文本兜底",
			body: `{"error":{"message":"invalid_request_error: upstream error field rejected","type":"invalid_request_error","code":"invalid_request_error"}}`,
			want: false,
		},
		{
			name: "模型不存在不能当成上游故障",
			body: `{"error":{"message":"The model 'gpt-6.3-astra' does not exist","type":"invalid_request_error","code":"model_not_found"}}`,
			want: false,
		},
		{
			name: "纯文本参数错误",
			body: "invalid request body",
			want: false,
		},
		{
			name: "空错误体",
			body: "",
			want: false,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := &APIError{StatusCode: http.StatusBadRequest, Body: test.body}
			if got := IsRouteUpstreamTransientError(err); got != test.want {
				t.Fatalf("IsRouteUpstreamTransientError=%v, want %v for body %q", got, test.want, test.body)
			}
		})
	}
}

// 状态码本身已经算路由故障的情况（408/429/5xx 等）不走这个判定，
// 避免同一个错误被两条路径重复解释，也保证既有行为不变。
func TestIsRouteUpstreamTransientErrorIgnoresNon400Status(t *testing.T) {
	for _, status := range []int{402, 403, 408, 429, 500, 502, 503} {
		err := &APIError{StatusCode: status, Body: upstreamErrorBody}
		if IsRouteUpstreamTransientError(err) {
			t.Fatalf("status %d must be classified by status code, not by upstream body", status)
		}
	}
}
