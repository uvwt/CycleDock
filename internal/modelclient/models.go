package modelclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/uvwt/CycleDock/internal/agentconfig"
)

const (
	maxModelCatalogBytes int64 = 2 << 20
	maxCatalogTimeout          = 10 * time.Second
	modelCatalogCacheTTL       = 10 * time.Minute
)

var ErrRedirectDisallowed = errors.New("model catalog redirects are not allowed")

type ModelInfo struct {
	ID     string       `json:"id"`
	Name   string       `json:"name"`
	Limits *ModelLimits `json:"limits,omitempty"`
	// ReasoningLevels 只在该模型确实有可选思考档位时出现；
	// 前端据此决定是否显示档位下拉，普通模型不带该字段即为“不支持”。
	ReasoningLevels       []string `json:"reasoning_levels,omitempty"`
	ReasoningLevelsSource string   `json:"reasoning_levels_source,omitempty"`
}

type catalogCacheEntry struct {
	expiresAt      time.Time
	models         []ModelInfo
	providerLimits map[string]ModelLimits
	// providerReasoningLevels 保存上游在 /models 里声明的档位，供保存配置时校验而不必重新探测。
	providerReasoningLevels map[string][]string
}

type rawModelLimitFields struct {
	ContextWindow       int `json:"context_window"`
	ContextLength       int `json:"context_length"`
	MaxContextLength    int `json:"max_context_length"`
	MaxModelLen         int `json:"max_model_len"`
	MaxInputTokens      int `json:"max_input_tokens"`
	InputTokenLimit     int `json:"input_token_limit"`
	MaxPromptTokens     int `json:"max_prompt_tokens"`
	MaxOutputTokens     int `json:"max_output_tokens"`
	MaxCompletionTokens int `json:"max_completion_tokens"`
	OutputTokenLimit    int `json:"output_token_limit"`
}

type rawCatalogModelItem struct {
	Slug           string               `json:"slug"`
	ID             string               `json:"id"`
	Model          string               `json:"model"`
	DisplayName    string               `json:"display_name"`
	Name           string               `json:"name"`
	Visibility     string               `json:"visibility"`
	SupportedInAPI *bool                `json:"supported_in_api"`
	Limits         *rawModelLimitFields `json:"limits"`
	TopProvider    *rawModelLimitFields `json:"top_provider"`
	// 部分 CPA / 代理部署会在模型条目里声明思考档位，两种常见写法都要能读到。
	SupportedReasoningLevels []string                 `json:"supported_reasoning_levels"`
	Thinking                 *rawReasoningDeclaration `json:"thinking"`
	Reasoning                *rawReasoningDeclaration `json:"reasoning"`
	rawModelLimitFields
}

// rawReasoningDeclaration 对应目录里的 {levels: [...]} 结构。
// modes 等其它键属于模式而不是思考档位，这里刻意不解析。
type rawReasoningDeclaration struct {
	Levels []string `json:"levels"`
}

// declaredReasoningLevels 读取上游模型条目声明的思考档位。
func declaredReasoningLevels(item rawCatalogModelItem) []string {
	if len(item.SupportedReasoningLevels) > 0 {
		return item.SupportedReasoningLevels
	}
	if item.Thinking != nil && len(item.Thinking.Levels) > 0 {
		return item.Thinking.Levels
	}
	if item.Reasoning != nil {
		return item.Reasoning.Levels
	}
	return nil
}

func extractProviderModelLimits(item rawCatalogModelItem, verifiedAt time.Time) *ModelLimits {
	pickFirstPositive := func(values ...int) int {
		for _, v := range values {
			if s := sanitizePositiveTokenLimit(v); s > 0 {
				return s
			}
		}
		return 0
	}

	var nestedLimits, topProvider rawModelLimitFields
	if item.Limits != nil {
		nestedLimits = *item.Limits
	}
	if item.TopProvider != nil {
		topProvider = *item.TopProvider
	}

	contextWindow := pickFirstPositive(
		item.ContextWindow,
		item.ContextLength,
		item.MaxContextLength,
		item.MaxModelLen,
		nestedLimits.ContextWindow,
		nestedLimits.ContextLength,
		nestedLimits.MaxContextLength,
		nestedLimits.MaxModelLen,
		topProvider.ContextWindow,
		topProvider.ContextLength,
		topProvider.MaxContextLength,
		topProvider.MaxModelLen,
	)
	maxInput := pickFirstPositive(
		item.MaxInputTokens,
		item.InputTokenLimit,
		item.MaxPromptTokens,
		nestedLimits.MaxInputTokens,
		nestedLimits.InputTokenLimit,
		nestedLimits.MaxPromptTokens,
		topProvider.MaxInputTokens,
		topProvider.InputTokenLimit,
		topProvider.MaxPromptTokens,
	)
	maxOutput := pickFirstPositive(
		item.MaxOutputTokens,
		item.MaxCompletionTokens,
		item.OutputTokenLimit,
		nestedLimits.MaxOutputTokens,
		nestedLimits.MaxCompletionTokens,
		nestedLimits.OutputTokenLimit,
		topProvider.MaxOutputTokens,
		topProvider.MaxCompletionTokens,
		topProvider.OutputTokenLimit,
	)

	if contextWindow == 0 && maxInput == 0 {
		return nil
	}
	ts := verifiedAt.UTC()
	out := clampInputOutputToContextWindow(ModelLimits{
		ContextWindowTokens: contextWindow,
		MaxInputTokens:      maxInput,
		MaxOutputTokens:     maxOutput,
		Source:              LimitsSourceProvider,
		VerifiedAt:          &ts,
	})
	return &out
}

func normalizeCatalogBaseURL(raw string) (string, bool, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", false, errors.New("model base URL is required")
	}
	if err := agentconfig.ValidateEndpoint(trimmed); err != nil {
		return "", false, err
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", false, err
	}
	host := strings.ToLower(parsed.Hostname())
	allowLoopback := host == "localhost" || strings.HasSuffix(host, ".localhost")
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		allowLoopback = true
	}
	return trimmed, allowLoopback, nil
}

func (c *Client) catalogHTTPClient(allowLoopback bool) *http.Client {
	base := c.httpClient
	if base == nil {
		base = &http.Client{}
	}
	cloned := *base
	cloned.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return ErrRedirectDisallowed
	}
	if cloned.Transport == nil {
		dialer := &net.Dialer{Timeout: 5 * time.Second}
		cloned.Transport = &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
				if err != nil {
					return nil, err
				}
				for _, ipAddr := range ips {
					if agentconfig.IsDisallowedTargetIP(ipAddr.IP, allowLoopback) {
						return nil, fmt.Errorf("disallowed model endpoint IP %s", ipAddr.IP.String())
					}
				}
				if len(ips) == 0 {
					return nil, fmt.Errorf("no IP addresses resolved for %s", host)
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
			},
		}
	}
	return &cloned
}

func (c *Client) ListModels(ctx context.Context, config Config) ([]ModelInfo, error) {
	models, _, err := c.fetchCatalog(ctx, config)
	return models, err
}

// CachedProviderModelLimits 从短时缓存中读取服务商已返回的模型容量信息。
func (c *Client) CachedProviderModelLimits(baseURL, modelID string) (*ModelLimits, bool) {
	normalizedURL := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	normalizedModel := strings.TrimSpace(modelID)
	if normalizedURL == "" || normalizedModel == "" {
		return nil, false
	}
	now := time.Now()
	c.catalogMu.Lock()
	defer c.catalogMu.Unlock()
	entry, ok := c.catalogCache[normalizedURL]
	if !ok || now.After(entry.expiresAt) {
		return nil, false
	}
	limits, ok := entry.providerLimits[normalizedModel]
	if !ok {
		limits, ok = entry.providerLimits[strings.ToLower(normalizedModel)]
		if !ok {
			return nil, false
		}
	}
	copied := limits
	return &copied, true
}

// CachedProviderReasoningLevels 从短时缓存中读取服务商在 /models 里声明的思考档位。
// 保存配置时用它做校验，不为了一次校验额外联网探测上游。
func (c *Client) CachedProviderReasoningLevels(baseURL, modelID string) ([]string, bool) {
	normalizedURL := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	normalizedModel := strings.TrimSpace(modelID)
	if normalizedURL == "" || normalizedModel == "" {
		return nil, false
	}
	now := time.Now()
	c.catalogMu.Lock()
	defer c.catalogMu.Unlock()
	entry, ok := c.catalogCache[normalizedURL]
	if !ok || now.After(entry.expiresAt) {
		return nil, false
	}
	if levels, ok := entry.providerReasoningLevels[normalizedModel]; ok {
		return levels, true
	}
	levels, ok := entry.providerReasoningLevels[strings.ToLower(normalizedModel)]
	return levels, ok
}

// ProbeProviderReasoningLevels 探测服务商在 /models 里声明的思考档位：
// 命中短时缓存直接返回，未命中时联网拉一次目录。返回 nil 表示上游没有声明，
// 调用方不应据此猜档位，只应退回已确认的能力快照或隐藏控件。
func (c *Client) ProbeProviderReasoningLevels(ctx context.Context, config Config, modelID string) ([]string, error) {
	if levels, ok := c.CachedProviderReasoningLevels(config.BaseURL, modelID); ok {
		return levels, nil
	}
	if _, _, err := c.fetchCatalog(ctx, config); err != nil {
		return nil, err
	}
	levels, ok := c.CachedProviderReasoningLevels(config.BaseURL, modelID)
	if !ok {
		return nil, nil
	}
	return levels, nil
}

// ProbeModelLimits 查询指定服务商返回的模型容量信息（优先命中短时缓存，未命中时探测 /models）。
func (c *Client) ProbeModelLimits(ctx context.Context, config Config, modelID string) (*ModelLimits, error) {
	if cached, ok := c.CachedProviderModelLimits(config.BaseURL, modelID); ok {
		return cached, nil
	}
	_, providerMap, err := c.fetchCatalog(ctx, config)
	if err != nil {
		return nil, err
	}
	normalizedModel := strings.TrimSpace(modelID)
	if limits, ok := providerMap[normalizedModel]; ok {
		copied := limits
		return &copied, nil
	}
	if limits, ok := providerMap[strings.ToLower(normalizedModel)]; ok {
		copied := limits
		return &copied, nil
	}
	return nil, nil
}

func (c *Client) fetchCatalog(ctx context.Context, config Config) ([]ModelInfo, map[string]ModelLimits, error) {
	baseURL, allowLoopback, err := normalizeCatalogBaseURL(config.BaseURL)
	if err != nil {
		return nil, nil, err
	}
	timeout := config.Timeout
	if timeout <= 0 || timeout > maxCatalogTimeout {
		timeout = maxCatalogTimeout
	}
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	request, err := http.NewRequestWithContext(
		requestCtx,
		http.MethodGet,
		baseURL+"/models",
		nil,
	)
	if err != nil {
		return nil, nil, err
	}
	request.Header.Set("Accept", "application/json")
	if config.APIKey != "" {
		request.Header.Set("Authorization", "Bearer "+config.APIKey)
	}
	for name, value := range config.Headers {
		if strings.TrimSpace(name) != "" && strings.TrimSpace(value) != "" {
			request.Header.Set(name, value)
		}
	}
	response, err := c.catalogHTTPClient(allowLoopback).Do(request)
	if err != nil {
		return nil, nil, fmt.Errorf("list models request: %w", err)
	}
	defer response.Body.Close()

	body, err := readBounded(response.Body, response.ContentLength, maxModelCatalogBytes)
	if err != nil {
		return nil, nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, nil, &APIError{StatusCode: response.StatusCode, Body: summarizeBody(body)}
	}

	var decoded struct {
		Models []rawCatalogModelItem `json:"models"`
		Data   []rawCatalogModelItem `json:"data"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil, nil, fmt.Errorf("%w: invalid models response", ErrMalformedResponse)
	}

	now := time.Now().UTC()
	c.EnsureOnlineRegistry(ctx)
	providerLimits := make(map[string]ModelLimits)
	providerReasoningLevels := make(map[string][]string)
	models := make([]ModelInfo, 0, len(decoded.Models)+len(decoded.Data))

	appendItem := func(item rawCatalogModelItem, checkVisibility bool) {
		if checkVisibility {
			if item.Visibility != "" && item.Visibility != "list" {
				return
			}
			if item.SupportedInAPI != nil && !*item.SupportedInAPI {
				return
			}
		}
		id := strings.TrimSpace(item.Slug)
		if id == "" {
			id = strings.TrimSpace(item.ID)
		}
		if id == "" {
			id = strings.TrimSpace(item.Model)
		}
		if id == "" {
			return
		}
		name := strings.TrimSpace(item.DisplayName)
		if name == "" {
			name = strings.TrimSpace(item.Name)
		}
		if name == "" {
			name = id
		}
		extracted := extractProviderModelLimits(item, now)
		if extracted != nil {
			providerLimits[id] = *extracted
			providerLimits[strings.ToLower(id)] = *extracted
		}
		resolved := ResolveModelLimits(ModelLimits{}, extracted, id, "", now)
		var itemLimits *ModelLimits
		if resolved.HasKnownCapacity() {
			itemLimits = &resolved
		}
		// 目录只回显上游自己声明的档位：同一个模型 ID 在不同服务商上能力可能完全不同，
		// 这里不按模型名兜底，没有声明就是没有档位证据。
		levels := NormalizeReasoningLevels(declaredReasoningLevels(item))
		levelsSource := ""
		if len(levels) > 0 {
			levelsSource = ReasoningSourceProvider
			providerReasoningLevels[id] = levels
			providerReasoningLevels[strings.ToLower(id)] = levels
		}
		models = append(models, ModelInfo{
			ID:                    id,
			Name:                  name,
			Limits:                itemLimits,
			ReasoningLevels:       levels,
			ReasoningLevelsSource: levelsSource,
		})
	}

	for _, item := range decoded.Models {
		appendItem(item, true)
	}
	for _, item := range decoded.Data {
		appendItem(item, false)
	}
	if len(models) == 0 {
		return nil, nil, ErrEmptyResponse
	}

	c.catalogMu.Lock()
	if c.catalogCache == nil {
		c.catalogCache = make(map[string]catalogCacheEntry)
	}
	c.catalogCache[baseURL] = catalogCacheEntry{
		expiresAt:               now.Add(modelCatalogCacheTTL),
		models:                  models,
		providerLimits:          providerLimits,
		providerReasoningLevels: providerReasoningLevels,
	}
	c.catalogMu.Unlock()

	return models, providerLimits, nil
}
