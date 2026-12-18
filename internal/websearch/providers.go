package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// 首批接入的服务商与凭据环境变量名。端点固定为各家官方地址，凭据只来自部署侧注入。
const (
	tavilyEndpoint    = "https://api.tavily.com/search"
	exaEndpoint       = "https://api.exa.ai/search"
	firecrawlEndpoint = "https://api.firecrawl.dev/v2/search"

	tavilyKeyEnv    = "TAVILY_API_KEY"
	exaKeyEnv       = "EXA_API_KEY"
	firecrawlKeyEnv = "FIRECRAWL_API_KEY"
)

// 默认优先级；管理员可用 CYCLEDOCK_WEB_SEARCH_PROVIDERS 覆盖并收窄为单个服务商。
var defaultProviderOrder = []string{"tavily", "exa", "firecrawl"}

type providerDefinition struct {
	envVar   string
	endpoint string
	search   searchFunc
}

var providerDefinitions = map[string]providerDefinition{
	"tavily":    {envVar: tavilyKeyEnv, endpoint: tavilyEndpoint, search: searchTavily},
	"exa":       {envVar: exaKeyEnv, endpoint: exaEndpoint, search: searchExa},
	"firecrawl": {envVar: firecrawlKeyEnv, endpoint: firecrawlEndpoint, search: searchFirecrawl},
}

// postJSON 只发送本次搜索必需的 JSON 负载与认证头；
// 响应体只用于解析结果或识别错误类别，绝不拼进错误文本、日志或返回值。
func postJSON(ctx context.Context, client *http.Client, endpoint string, headers map[string]string, payload, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return &providerFailure{kind: failureRejected, reason: "请求参数编码失败"}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return &providerFailure{kind: failureTemporary, reason: "请求创建失败"}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			return &providerFailure{kind: failureTemporary, reason: "请求超时"}
		}
		if errors.Is(err, context.Canceled) {
			return err
		}
		return &providerFailure{kind: failureTemporary, reason: "网络请求失败"}
	}
	defer resp.Body.Close()

	// 有界读取响应体：既避免超大页面耗尽内存，也保留足够内容识别错误类别。
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxProviderRespBytes+1))
	if readErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &providerFailure{kind: failureTemporary, reason: "读取响应失败"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return statusFailure(resp.StatusCode, resp.Header.Get("Retry-After"), raw)
	}
	if len(raw) > maxProviderRespBytes {
		return &providerFailure{kind: failureTemporary, reason: "响应内容过大"}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &providerFailure{kind: failureTemporary, reason: "响应结构异常"}
	}
	return nil
}

func statusFailure(status int, retryAfter string, body []byte) *providerFailure {
	// 响应正文只用于区分「额度/计费」与普通限流，不向外透传任何正文内容。
	lowered := strings.ToLower(string(body))
	quotaHint := strings.Contains(lowered, "quota") ||
		strings.Contains(lowered, "credit") ||
		strings.Contains(lowered, "insufficient") ||
		strings.Contains(lowered, "billing") ||
		strings.Contains(lowered, "plan limit") ||
		strings.Contains(lowered, "usage limit")
	switch {
	case status == http.StatusTooManyRequests:
		if quotaHint {
			return &providerFailure{kind: failureQuota, statusCode: status, retryAfter: retryAfter}
		}
		return &providerFailure{kind: failureRateLimited, statusCode: status, retryAfter: retryAfter}
	case status == http.StatusPaymentRequired:
		return &providerFailure{kind: failureQuota, statusCode: status}
	case status == http.StatusUnauthorized:
		return &providerFailure{kind: failureAuth, statusCode: status}
	case status == http.StatusForbidden:
		if quotaHint {
			return &providerFailure{kind: failureQuota, statusCode: status}
		}
		return &providerFailure{kind: failureAuth, statusCode: status}
	case status >= 500:
		return &providerFailure{kind: failureTemporary, statusCode: status}
	default:
		return &providerFailure{kind: failureRejected, statusCode: status}
	}
}

func parseRetryAfter(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(raw); err == nil {
		if seconds <= 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(raw); err == nil {
		if wait := when.Sub(now); wait > 0 {
			return wait
		}
	}
	return 0
}

type tavilyRequest struct {
	Query             string `json:"query"`
	MaxResults        int    `json:"max_results"`
	SearchDepth       string `json:"search_depth"`
	IncludeAnswer     bool   `json:"include_answer"`
	IncludeRawContent bool   `json:"include_raw_content"`
}

type tavilyResponse struct {
	Results []struct {
		Title   string `json:"title"`
		URL     string `json:"url"`
		Content string `json:"content"`
	} `json:"results"`
}

func searchTavily(ctx context.Context, client *http.Client, endpoint, apiKey string, query Query) ([]Result, error) {
	payload := tavilyRequest{
		Query:             query.Text,
		MaxResults:        query.MaxResults,
		SearchDepth:       "basic",
		IncludeAnswer:     false,
		IncludeRawContent: false,
	}
	var parsed tavilyResponse
	if err := postJSON(ctx, client, endpoint, map[string]string{"Authorization": "Bearer " + apiKey}, payload, &parsed); err != nil {
		return nil, err
	}
	results := make([]Result, 0, len(parsed.Results))
	for _, item := range parsed.Results {
		results = append(results, Result{Title: item.Title, URL: item.URL, Snippet: item.Content})
	}
	return results, nil
}

type exaRequest struct {
	Query      string      `json:"query"`
	NumResults int         `json:"numResults"`
	Type       string      `json:"type"`
	Contents   exaContents `json:"contents"`
}

type exaContents struct {
	Text exaTextContents `json:"text"`
}

type exaTextContents struct {
	MaxCharacters int `json:"maxCharacters"`
}

type exaResponse struct {
	Results []struct {
		Title   string `json:"title"`
		URL     string `json:"url"`
		Text    string `json:"text"`
		Summary string `json:"summary"`
	} `json:"results"`
}

func searchExa(ctx context.Context, client *http.Client, endpoint, apiKey string, query Query) ([]Result, error) {
	payload := exaRequest{
		Query:      query.Text,
		NumResults: query.MaxResults,
		Type:       "auto",
		Contents: exaContents{
			Text: exaTextContents{MaxCharacters: maxSnippetRunes},
		},
	}
	var parsed exaResponse
	if err := postJSON(ctx, client, endpoint, map[string]string{"x-api-key": apiKey}, payload, &parsed); err != nil {
		return nil, err
	}
	results := make([]Result, 0, len(parsed.Results))
	for _, item := range parsed.Results {
		snippet := item.Text
		if strings.TrimSpace(snippet) == "" {
			snippet = item.Summary
		}
		results = append(results, Result{Title: item.Title, URL: item.URL, Snippet: snippet})
	}
	return results, nil
}

type firecrawlRequest struct {
	Query string `json:"query"`
	Limit int    `json:"limit"`
}

type firecrawlItem struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description"`
}

type firecrawlResponse struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
}

func searchFirecrawl(ctx context.Context, client *http.Client, endpoint, apiKey string, query Query) ([]Result, error) {
	payload := firecrawlRequest{Query: query.Text, Limit: query.MaxResults}
	var parsed firecrawlResponse
	if err := postJSON(ctx, client, endpoint, map[string]string{"Authorization": "Bearer " + apiKey}, payload, &parsed); err != nil {
		return nil, err
	}
	if !parsed.Success {
		return nil, &providerFailure{kind: failureTemporary, reason: "上游返回失败"}
	}
	items, err := parseFirecrawlItems(parsed.Data)
	if err != nil {
		return nil, &providerFailure{kind: failureTemporary, reason: "响应结构异常"}
	}
	results := make([]Result, 0, len(items))
	for _, item := range items {
		results = append(results, Result{Title: item.Title, URL: item.URL, Snippet: item.Description})
	}
	return results, nil
}

// parseFirecrawlItems 兼容 v1 的 data 数组与 v2 的 data.web 结构，只取标题、URL 与摘要。
func parseFirecrawlItems(raw json.RawMessage) ([]firecrawlItem, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	switch trimmed[0] {
	case '[':
		var items []firecrawlItem
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, err
		}
		return items, nil
	case '{':
		var wrapper struct {
			Web []firecrawlItem `json:"web"`
		}
		if err := json.Unmarshal(trimmed, &wrapper); err != nil {
			return nil, err
		}
		return wrapper.Web, nil
	default:
		return nil, errors.New("unexpected data shape")
	}
}
