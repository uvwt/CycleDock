package modelclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// 400 的错误体来自上游，可能被塞进任意文本。这里钉住两件事：
// 归类只给出闭集枚举与白名单参数名；白名单之外的参数名与正文一律不出现。
func TestDescribeProviderFailureClassifiesWithoutRawText(t *testing.T) {
	for _, test := range []struct {
		name      string
		status    int
		body      string
		want      ProviderFailureCategory
		wantParam string
	}{
		{
			// 结构化输出被这条路由拒收：本轮排查最需要的可归因场景。
			name:      "structured output rejected",
			status:    http.StatusBadRequest,
			body:      `{"error":{"message":"ECHO-LEAK: response_format unsupported","type":"invalid_request_error","param":"response_format","code":"invalid_request"}}`,
			want:      ProviderFailureInvalidRequest,
			wantParam: "response_format",
		},
		{
			name:      "context too large",
			status:    http.StatusBadRequest,
			body:      `{"error":{"message":"ECHO-LEAK too long","code":"context_length_exceeded","param":"messages"}}`,
			want:      ProviderFailureContextLength,
			wantParam: "messages",
		},
		{
			name:   "model missing on relay",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"ECHO-LEAK no such model","type":"model_not_found"}}`,
			want:   ProviderFailureModelNotFound,
		},
		{
			name:   "quota wrapped in 400",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"ECHO-LEAK","code":"subscription_sharing_usage_limit_exceeded"}}`,
			want:   ProviderFailureQuota,
		},
		{
			name:   "relay upstream failure",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"ECHO-LEAK","code":"upstream_error"}}`,
			want:   ProviderFailureUpstream,
		},
		{
			name:   "plain text 400 has no evidence",
			status: http.StatusBadRequest,
			body:   "ECHO-LEAK bad request",
			want:   ProviderFailureRequestRejected,
		},
		{
			// 白名单外的参数名（这里塞进一段任意文本）必须被丢掉，不能原样落日志。
			name:   "param outside whitelist is dropped",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"ECHO-LEAK","type":"invalid_request_error","param":"ECHO-LEAK-secret-blob"}}`,
			want:   ProviderFailureInvalidRequest,
		},
		{
			name:   "unauthorized",
			status: http.StatusUnauthorized,
			body:   `{"error":{"message":"ECHO-LEAK"}}`,
			want:   ProviderFailureAuth,
		},
		{
			name:   "rate limited",
			status: http.StatusTooManyRequests,
			body:   `{"error":{"message":"ECHO-LEAK"}}`,
			want:   ProviderFailureRateLimit,
		},
		{
			name:   "server error",
			status: http.StatusBadGateway,
			body:   `{"error":{"message":"ECHO-LEAK"}}`,
			want:   ProviderFailureServer,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			failure := DescribeProviderFailure(&APIError{StatusCode: test.status, Body: test.body})
			if failure.Status != test.status {
				t.Fatalf("status=%d want %d", failure.Status, test.status)
			}
			if failure.Category != test.want {
				t.Fatalf("category=%q want %q", failure.Category, test.want)
			}
			if failure.Param != test.wantParam {
				t.Fatalf("param=%q want %q", failure.Param, test.wantParam)
			}
			// 反向断言：结果里不得出现错误体中的任何自由文本。
			rendered := fmt.Sprintf("%+v", failure)
			for _, leaked := range []string{"ECHO-LEAK", "unsupported", "too long", "bad request", "no such model"} {
				if strings.Contains(rendered, leaked) {
					t.Fatalf("安全分类不得携带错误正文，%q 出现在 %s", leaked, rendered)
				}
			}
		})
	}
}

// 非 API 错误（超时、断流、网络）不归类：状态码为 0、类别为空。
// 否则「没拿到响应」会被误记成上游拒收，排查方向就反了。
func TestDescribeProviderFailureIgnoresNonAPIError(t *testing.T) {
	for _, err := range []error{errors.New("plain"), context.DeadlineExceeded, fmt.Errorf("wrapped: %w", context.Canceled)} {
		if failure := DescribeProviderFailure(err); failure.Status != 0 || failure.Category != "" || failure.Param != "" {
			t.Fatalf("非 API 错误必须不归类，got %+v", failure)
		}
	}
}
