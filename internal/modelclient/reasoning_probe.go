package modelclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// 后缀校验探测（suffix probe）的边界常量。
//
// 这条探测只用于「路由已确认兼容 CPA 括号后缀、但上游 /models 没有声明档位」的情况：
// 给模型名拼一个必然非法的后缀发一次最小请求，只有上游用 4xx 明确列出合法档位
// （例如 `level "x" not supported, valid levels: low, medium, high`）时才算识别成功。
// 探测请求不带任何会话内容、工具或额外请求头，也不影响路由健康与重试状态。
const (
	// suffixProbeInvalidLevelMarker 必然不是标准档位，用来触发上游的合法档位枚举。
	suffixProbeInvalidLevelMarker = "cycledock-probe"
	// suffixProbePrompt 是固定的最小请求文本，仅为满足 Chat Completions 的消息非空约束，不含任何用户数据。
	suffixProbePrompt = "ping"
	// suffixProbeMinTimeout 是单次探测的默认超时。
	suffixProbeMinTimeout = 5 * time.Second
	// suffixProbeMaxTimeout 是单次探测允许的最大超时，避免保存配置被上游拖住。
	suffixProbeMaxTimeout = 8 * time.Second
	// maxReasoningProbeBytes 限制读取的错误体大小，错误信息只需包含档位清单即可。
	maxReasoningProbeBytes int64 = 64 << 10
)

// ErrReasoningProbeSkipped 表示这次探测没有发出请求（模型名或服务地址不合法）。
var ErrReasoningProbeSkipped = errors.New("reasoning suffix probe skipped")

// ProbeReasoningLevelsBySuffix 用非法模型名后缀触发一次最小探测，从上游 4xx 错误体里解析合法档位。
//
// 返回值语义（调用方据此决定是否把它当能力证据）：
//   - 非空 levels：上游明确列出了合法档位，可作为 probe 档位快照；
//   - nil, nil：请求发出去了但没有识别成功（成功响应、未知错误、错误体里没有档位清单）；
//   - nil, err：网络错误、超时或地址/模型不合法，调用方按“能力未知”处理并继续正常保存。
//
// 请求只发往调用方传入的 BaseURL，复用目录读取的同一套受限 HTTP 客户端：
// 禁止重定向、禁止内网/环回目标（除非地址本身就是环回，便于本地测试）、不走代理。
func (c *Client) ProbeReasoningLevelsBySuffix(ctx context.Context, config Config, modelID string) ([]string, error) {
	baseModel := strings.TrimSpace(BaseModelID(modelID))
	if baseModel == "" {
		return nil, ErrReasoningProbeSkipped
	}
	baseURL, allowLoopback, err := normalizeCatalogBaseURL(config.BaseURL)
	if err != nil {
		return nil, err
	}
	timeout := config.Timeout
	if timeout <= 0 {
		timeout = suffixProbeMinTimeout
	}
	if timeout > suffixProbeMaxTimeout {
		timeout = suffixProbeMaxTimeout
	}
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	payload := struct {
		Model    string    `json:"model"`
		Messages []Message `json:"messages"`
		Stream   bool      `json:"stream"`
	}{
		Model:    baseModel + "(" + suffixProbeInvalidLevelMarker + ")",
		Messages: []Message{{Role: "user", Content: suffixProbePrompt}},
		Stream:   false,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(
		requestCtx,
		http.MethodPost,
		baseURL+"/chat/completions",
		bytes.NewReader(raw),
	)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	if config.APIKey != "" {
		request.Header.Set("Authorization", "Bearer "+config.APIKey)
	}
	response, err := c.catalogHTTPClient(allowLoopback).Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	// 成功响应说明上游允许了这个写法（或忽略了后缀），这不是对合法档位的枚举，不能当成能力证据。
	if response.StatusCode < 400 || response.StatusCode >= 500 {
		return nil, nil
	}
	body, err := readBounded(response.Body, response.ContentLength, maxReasoningProbeBytes)
	if err != nil {
		return nil, err
	}
	return ParseReasoningLevelsFromProbeError(string(body)), nil
}

// ParseReasoningLevelsFromProbeError 从上游 4xx 错误体里提取明确列举的合法档位。
//
// 只认 `valid levels:` 之后紧跟的档位清单：清单允许逗号、顿号或空白分隔，
// 遇到句号、引号、花括号、分号、括号或换行即结束，避免把错误体后面的其它文本读成档位。
// 清单里无法识别的取值会被忽略（例如上游额外列举的私有取值），只保留标准档位并按标准顺序去重。
// 没有这段清单、或清单里没有任何标准档位时返回 nil。
func ParseReasoningLevelsFromProbeError(body string) []string {
	const marker = "valid levels:"
	lowered := strings.ToLower(body)
	index := strings.Index(lowered, marker)
	if index < 0 {
		return nil
	}
	rest := body[index+len(marker):]
	// 错误体可能很长，档位清单一定在 marker 附近；多留一点余量但不整段扫描。
	const maxListScan = 128
	if len(rest) > maxListScan {
		rest = rest[:maxListScan]
	}
	var tokens []string
	var current strings.Builder
	flush := func() {
		if token := current.String(); token != "" {
			tokens = append(tokens, token)
			current.Reset()
		}
	}
	for _, r := range rest {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			current.WriteRune(r)
		case r == ',', r == '，', r == '、', r == ' ', r == '\t', r == '\r':
			flush()
		default:
			// 句号、分号、引号、花括号、括号、换行等都视为清单结束。
			flush()
			return NormalizeReasoningLevels(tokens)
		}
	}
	flush()
	return NormalizeReasoningLevels(tokens)
}
