package modelclient

import (
	"errors"
	"fmt"
	"testing"
)

// subscriptionSharingUsageLimitBody 是生产 Trace a38e9edf 里原样返回的错误体：
// 账号额度包在 HTTP 400 里，code 说明是订阅共享用量上限。
const subscriptionSharingUsageLimitBody = `{"error":{"message":"The ChatGPT user has reached their Subscription Sharing usage limit. Ask the user to try again after their usage limit resets or use an API key instead.","type":"invalid_request_error","param":null,"code":"subscription_sharing_usage_limit_exceeded"},"sequence_number":3}`

func TestIsRouteAccountUnavailableError(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		want bool
	}{
		{
			name: "生产 Trace 原样错误体：订阅共享用量上限",
			body: subscriptionSharingUsageLimitBody,
			want: true,
		},
		{
			name: "OpenAI insufficient_quota：code 与 type 同名",
			body: `{"error":{"message":"You exceeded your current quota, please check your plan and billing details.","type":"insufficient_quota","code":"insufficient_quota"}}`,
			want: true,
		},
		{
			name: "只有 type 没有 code 也认",
			body: `{"error":{"message":"quota used up","type":"insufficient_quota","code":null}}`,
			want: true,
		},
		{
			name: "字段平铺在顶层的网关写法",
			body: `{"code":"quota_exceeded","message":"monthly quota exhausted"}`,
			want: true,
		},
		{
			name: "纯文本 400 额度错误",
			body: "insufficient quota: please add credits to this workspace",
			want: true,
		},
		{
			name: "错误体被摘要截断后仍靠文本兜底识别",
			body: `{"error":{"message":"The ChatGPT user has reached their Subscription Sharing usage limit. Ask the user to try again after their usage limit resets or `,
			want: true,
		},
		{
			name: "上下文超长不能当成路由故障",
			body: `{"error":{"message":"This model's maximum context length is 128000 tokens. However, your messages resulted in 130000 tokens.","type":"invalid_request_error","code":"context_length_exceeded"}}`,
			want: false,
		},
		{
			name: "请求参数错误不能切换路由",
			body: `{"error":{"message":"Missing required parameter: 'messages'","type":"invalid_request_error","param":"messages","code":null}}`,
			want: false,
		},
		{
			name: "模型不存在不能切换路由",
			body: `{"error":{"message":"The model 'gpt-6.3-astra' does not exist","type":"invalid_request_error","code":"model_not_found"}}`,
			want: false,
		},
		{
			name: "纯文本 400 参数错误",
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
			err := &APIError{StatusCode: 400, Body: test.body}
			if got := IsRouteAccountUnavailableError(err); got != test.want {
				t.Fatalf("IsRouteAccountUnavailableError=%v, want %v for body %q", got, test.want, test.body)
			}
		})
	}
}

// 状态码本身已经算路由故障的情况（402/429 等）不走这个判定，避免同一错误被两条路径重复解释。
func TestIsRouteAccountUnavailableErrorIgnoresNon400Status(t *testing.T) {
	for _, status := range []int{402, 403, 408, 429, 500} {
		err := &APIError{StatusCode: status, Body: subscriptionSharingUsageLimitBody}
		if IsRouteAccountUnavailableError(err) {
			t.Fatalf("status %d must be handled by status code, not by error body", status)
		}
	}
	if IsRouteAccountUnavailableError(nil) {
		t.Fatal("nil error must not be route account unavailable")
	}
	if IsRouteAccountUnavailableError(errors.New("model request: connection reset")) {
		t.Fatal("plain error must not be route account unavailable")
	}
}

// 上游错误被包一层后仍然要能识别，否则 failover 判定会随包装方式失效。
func TestIsRouteAccountUnavailableErrorUnwrapsWrappedError(t *testing.T) {
	err := fmt.Errorf("complete chat completion: %w", &APIError{StatusCode: 400, Body: subscriptionSharingUsageLimitBody})
	if !IsRouteAccountUnavailableError(err) {
		t.Fatalf("wrapped API error must still be recognised: %v", err)
	}
}
