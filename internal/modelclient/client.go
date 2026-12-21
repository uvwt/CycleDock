package modelclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const maxResponseBytes int64 = 4 << 20

var (
	ErrEmptyResponse     = errors.New("model returned no choices")
	ErrMalformedResponse = errors.New("malformed model response")
	ErrResponseTooLarge  = errors.New("model response too large")
)

type Transport string

const (
	TransportChatCompletions Transport = "chat_completions"
	TransportResponses       Transport = "responses"
)

type Config struct {
	BaseURL     string
	Model       string
	APIKey      string
	Timeout     time.Duration
	Temperature float64
	// ReasoningEffort 可选的推理强度提示（例如 "low"），仅对支持该字段的 Responses API 序列化为 reasoning.effort。
	// 留空时不发送该字段；Chat Completions 默认不透传，避免不兼容该扩展字段的通用 openai_compatible 上游报错。
	ReasoningEffort string
	// ReasoningDelivery 指明档位怎么下发，由保存配置时解析并落库后传入。
	// 留空表示沿用旧行为：Chat Completions 不额外传参，Responses 仍按 reasoning.effort 发送。
	ReasoningDelivery string
	Transport         Transport
	Headers           map[string]string
	OutputSchema      *OutputSchema
	// OnTextDelta forwards text to the ephemeral browser stream; never store raw tool traces.
	OnTextDelta func(string)
	// OnToolCall 接收当前调用的累计参数快照；回调只用于临时预览，不提前执行工具。
	OnToolCall func(ToolCall)
	// OnTransportObserved 在每次实际 HTTP 请求尝试结束后回调一次；重试与降级重发各算一次。
	// 它上报这次尝试走到的传输形态与纯数字计数，不携带正文、凭证或思考内容，
	// 调用方也只许记录这些安全字段。
	OnTransportObserved func(TransportObservation)
}

// TransportOutcome 是一次请求实际走到的传输形态。
// 这几种形态必须能分开：把「完全静默」错当成「在慢慢算」，或者把「没拿到响应」
// 错当成「上游回了空流」，都会导出一个相反的超时策略结论。
type TransportOutcome string

const (
	// TransportNoResponse 表示没能拿到可用的 HTTP 响应：连接失败、超时、
	// 读取响应体中断或被取消都归在这里。
	TransportNoResponse TransportOutcome = "no_response"
	// TransportHTTPError 表示拿到了响应但状态码非 2xx。
	TransportHTTPError TransportOutcome = "http_error"
	// TransportJSON 表示 2xx 的普通 JSON 响应：上游不支持流式，或本次没要求流式。
	TransportJSON TransportOutcome = "json"
	// TransportStreamEmpty 表示 2xx 的 SSE 响应，但一个数据块都没收到。
	TransportStreamEmpty TransportOutcome = "stream_empty"
	// TransportStreamChunks 表示 2xx 的 SSE 响应，且确实收到了数据块。
	TransportStreamChunks TransportOutcome = "stream_chunks"
)

// TransportObservation 是一次实际请求尝试的脱敏观测。
// 它只含形态枚举与数字，不含正文、凭证、模型名以外的任何上游内容。
type TransportObservation struct {
	Outcome           TransportOutcome
	HTTPStatus        int
	Chunks            int
	Bytes             int64
	FirstChunkLatency time.Duration
	Duration          time.Duration
}

// Streamed 表示这次尝试按流式走通并收到了数据块——此时「静默超时」才有意义。
func (o TransportObservation) Streamed() bool {
	return o.Outcome == TransportStreamChunks
}

// OutputSchema 是模型输出的 JSON Schema 契约，与工具参数 Schema 独立。
type OutputSchema struct {
	Name   string         `json:"name"`
	Schema map[string]any `json:"schema"`
	Strict bool           `json:"strict"`
}

type chatResponseFormat struct {
	Type       string        `json:"type"`
	JSONSchema *OutputSchema `json:"json_schema"`
}

type chatStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// TokenUsage 记录单次模型调用的 Token 统计。
// 当上游服务商或中转未返回有效统计时，Completion.Usage 保持为 nil，由调用方区分实际值与估算值。
type TokenUsage struct {
	InputTokens           int
	OutputTokens          int
	CachedInputTokens     int
	ReasoningOutputTokens int
}

type wireTokenUsage struct {
	PromptTokens         int `json:"prompt_tokens"`
	CompletionTokens     int `json:"completion_tokens"`
	InputTokens          int `json:"input_tokens"`
	OutputTokens         int `json:"output_tokens"`
	CacheReadInputTokens int `json:"cache_read_input_tokens"`
	PromptTokensDetails  struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	InputTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	CompletionTokensDetails struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
	OutputTokensDetails struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

func (u *wireTokenUsage) toTokenUsage() *TokenUsage {
	if u == nil {
		return nil
	}
	input := max(u.PromptTokens, u.InputTokens, 0)
	output := max(u.CompletionTokens, u.OutputTokens, 0)
	cached := max(u.PromptTokensDetails.CachedTokens, u.InputTokensDetails.CachedTokens, u.CacheReadInputTokens, 0)
	reasoning := max(u.CompletionTokensDetails.ReasoningTokens, u.OutputTokensDetails.ReasoningTokens, 0)
	if input == 0 && output == 0 && cached == 0 && reasoning == 0 {
		return nil
	}
	return &TokenUsage{
		InputTokens:           input,
		OutputTokens:          output,
		CachedInputTokens:     cached,
		ReasoningOutputTokens: reasoning,
	}
}

type ContentPartType string

const (
	ContentPartText  ContentPartType = "text"
	ContentPartImage ContentPartType = "image"
)

// ContentPart 描述多模态消息中的单个有序内容片段（文本或图像）。
// 图像可提供现成的 DataURL，也可提供 MIMEType + Base64Data 或原始 Data 字节，
// 由传输层按 /chat/completions 或 /responses 协议序列化为标准 data URL。
type ContentPart struct {
	Type       ContentPartType
	Text       string
	MIMEType   string
	Base64Data string
	Data       []byte
	DataURL    string
}

func NewTextPart(text string) ContentPart {
	return ContentPart{
		Type: ContentPartText,
		Text: text,
	}
}

func NewImagePartFromBytes(mimeType string, data []byte) ContentPart {
	return ContentPart{
		Type:     ContentPartImage,
		MIMEType: normalizeImageMIMEType(mimeType),
		Data:     bytes.Clone(data),
	}
}

func NewImagePartFromBase64(mimeType, base64Data string) ContentPart {
	return ContentPart{
		Type:       ContentPartImage,
		MIMEType:   normalizeImageMIMEType(mimeType),
		Base64Data: cleanBase64String(base64Data),
	}
}

func NewImagePartFromDataURL(dataURL string) ContentPart {
	mimeType, b64, ok := parseDataURL(dataURL)
	if ok {
		return ContentPart{
			Type:       ContentPartImage,
			MIMEType:   mimeType,
			Base64Data: b64,
			DataURL:    strings.TrimSpace(dataURL),
		}
	}
	return ContentPart{
		Type:    ContentPartImage,
		DataURL: strings.TrimSpace(dataURL),
	}
}

// ImageDataURL 生成用于 OpenAI Chat Completions / Responses 传输的 data:<mime>;base64,<data> 字符串。
func (p ContentPart) ImageDataURL() (string, error) {
	if trimmed := strings.TrimSpace(p.DataURL); trimmed != "" {
		return trimmed, nil
	}
	mimeType := normalizeImageMIMEType(p.MIMEType)
	if len(p.Data) > 0 {
		return "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(p.Data), nil
	}
	if b64 := cleanBase64String(p.Base64Data); b64 != "" {
		return "data:" + mimeType + ";base64," + b64, nil
	}
	return "", errors.New("image content part has no image payload")
}

func normalizeImageMIMEType(mimeType string) string {
	trimmed := strings.TrimSpace(mimeType)
	if semi := strings.IndexByte(trimmed, ';'); semi >= 0 {
		trimmed = strings.TrimSpace(trimmed[:semi])
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "image/") && len(lower) > len("image/") {
		return lower
	}
	return "image/png"
}

func cleanBase64String(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if !strings.ContainsAny(trimmed, " \t\r\n") {
		return trimmed
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for i := 0; i < len(trimmed); i++ {
		switch trimmed[i] {
		case ' ', '\t', '\r', '\n':
			continue
		default:
			b.WriteByte(trimmed[i])
		}
	}
	return b.String()
}

func parseDataURL(raw string) (mimeType, base64Data string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(trimmed), "data:") {
		return "", "", false
	}
	headerAndPayload := trimmed[len("data:"):]
	header, payload, found := strings.Cut(headerAndPayload, ",")
	if !found {
		return "", "", false
	}
	lowerHeader := strings.ToLower(strings.TrimSpace(header))
	if !strings.HasSuffix(lowerHeader, ";base64") {
		return "", "", false
	}
	mediaType := strings.TrimSpace(header[:len(header)-len(";base64")])
	return normalizeImageMIMEType(mediaType), cleanBase64String(payload), true
}

// ReasoningField 标识 Chat Completions 上游返回并接受的思考文本字段名。
type ReasoningField string

const (
	ReasoningFieldContent ReasoningField = "reasoning_content"
	ReasoningFieldText    ReasoningField = "reasoning"
)

// ResponsesReasoningItem 表示 Responses API 返回的无状态 reasoning 条目，
// 仅在同轮多步工具调用的内存态中按原样回传，严禁写入持久化会话。
type ResponsesReasoningItem struct {
	ID               string          `json:"id,omitempty"`
	Summary          json.RawMessage `json:"summary,omitempty"`
	Content          json.RawMessage `json:"content,omitempty"`
	EncryptedContent string          `json:"encrypted_content,omitempty"`
}

// MessageReasoning 保存单次模型输出附带的推理上下文，仅用于同一 Turn 内存态多步工具调用透传。
// 严禁写入数据库或跨 Turn 持久化。
type MessageReasoning struct {
	Text           string
	Field          ReasoningField
	ResponsesItems []ResponsesReasoningItem
}

func (r *MessageReasoning) HasContent() bool {
	if r == nil {
		return false
	}
	if strings.TrimSpace(r.Text) != "" {
		return true
	}
	for _, item := range r.ResponsesItems {
		if strings.TrimSpace(item.EncryptedContent) != "" {
			return true
		}
	}
	return false
}

func (r *MessageReasoning) Clone() *MessageReasoning {
	if r == nil {
		return nil
	}
	out := &MessageReasoning{
		Text:  r.Text,
		Field: r.Field,
	}
	if len(r.ResponsesItems) > 0 {
		out.ResponsesItems = make([]ResponsesReasoningItem, len(r.ResponsesItems))
		for i, item := range r.ResponsesItems {
			out.ResponsesItems[i] = ResponsesReasoningItem{
				ID:               item.ID,
				Summary:          bytes.Clone(item.Summary),
				Content:          bytes.Clone(item.Content),
				EncryptedContent: item.EncryptedContent,
			}
		}
	}
	return out
}

func buildChatReasoning(reasoningContent, reasoningText string) *MessageReasoning {
	if strings.TrimSpace(reasoningContent) != "" {
		return &MessageReasoning{
			Text:  reasoningContent,
			Field: ReasoningFieldContent,
		}
	}
	if strings.TrimSpace(reasoningText) != "" {
		return &MessageReasoning{
			Text:  reasoningText,
			Field: ReasoningFieldText,
		}
	}
	return nil
}

type Message struct {
	Role       string            `json:"role"`
	Content    string            `json:"content,omitempty"`
	Parts      []ContentPart     `json:"-"`
	Reasoning  *MessageReasoning `json:"-"`
	ToolCalls  []ToolCall        `json:"tool_calls,omitempty"`
	ToolCallID string            `json:"tool_call_id,omitempty"`
	Name       string            `json:"name,omitempty"`
}

// HasImageParts 报告消息是否包含多模态图像块。
// 无图像块时，所有序列化路径均退化为原有纯字符串 content 以确保向后兼容。
func (m Message) HasImageParts() bool {
	for _, part := range m.Parts {
		if part.Type == ContentPartImage {
			return true
		}
	}
	return false
}

// PlainText 返回消息合并后的纯文本内容：优先拼接 Parts 中的文本片段，未设置 Parts 时返回 Content。
func (m Message) PlainText() string {
	if len(m.Parts) == 0 {
		return m.Content
	}
	var b strings.Builder
	for _, part := range m.Parts {
		if part.Type == ContentPartText && part.Text != "" {
			b.WriteString(part.Text)
		}
	}
	if b.Len() == 0 {
		return m.Content
	}
	return b.String()
}

func (m Message) normalizedParts() []ContentPart {
	if len(m.Parts) > 0 {
		return m.Parts
	}
	if m.Content != "" {
		return []ContentPart{{Type: ContentPartText, Text: m.Content}}
	}
	return nil
}

type chatWireContentPart struct {
	Type     string            `json:"type"`
	Text     string            `json:"text,omitempty"`
	ImageURL *chatWireImageURL `json:"image_url,omitempty"`
}

type chatWireImageURL struct {
	URL string `json:"url"`
}

func (m Message) chatReasoningWireFields() (reasoningContent, reasoning string) {
	if m.Role != "assistant" || m.Reasoning == nil || strings.TrimSpace(m.Reasoning.Text) == "" {
		return "", ""
	}
	if m.Reasoning.Field == ReasoningFieldText {
		return "", m.Reasoning.Text
	}
	return m.Reasoning.Text, ""
}

func (m Message) MarshalJSON() ([]byte, error) {
	reasoningContent, reasoning := m.chatReasoningWireFields()
	// 无图像片段时严格保持原有纯字符串序列化，完全兼容不支持数组 content 的纯文本端点。
	if !m.HasImageParts() {
		wire := struct {
			Role             string     `json:"role"`
			Content          string     `json:"content,omitempty"`
			ReasoningContent string     `json:"reasoning_content,omitempty"`
			Reasoning        string     `json:"reasoning,omitempty"`
			ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
			ToolCallID       string     `json:"tool_call_id,omitempty"`
			Name             string     `json:"name,omitempty"`
		}{
			Role:             m.Role,
			Content:          m.PlainText(),
			ReasoningContent: reasoningContent,
			Reasoning:        reasoning,
			ToolCalls:        m.ToolCalls,
			ToolCallID:       m.ToolCallID,
			Name:             m.Name,
		}
		return json.Marshal(wire)
	}

	parts := m.normalizedParts()
	wireParts := make([]chatWireContentPart, 0, len(parts))
	for _, part := range parts {
		switch part.Type {
		case ContentPartText:
			if part.Text == "" {
				continue
			}
			wireParts = append(wireParts, chatWireContentPart{
				Type: "text",
				Text: part.Text,
			})
		case ContentPartImage:
			dataURL, err := part.ImageDataURL()
			if err != nil {
				return nil, err
			}
			wireParts = append(wireParts, chatWireContentPart{
				Type:     "image_url",
				ImageURL: &chatWireImageURL{URL: dataURL},
			})
		default:
			return nil, fmt.Errorf("unsupported message content part type %q", part.Type)
		}
	}
	wire := struct {
		Role             string                `json:"role"`
		Content          []chatWireContentPart `json:"content,omitempty"`
		ReasoningContent string                `json:"reasoning_content,omitempty"`
		Reasoning        string                `json:"reasoning,omitempty"`
		ToolCalls        []ToolCall            `json:"tool_calls,omitempty"`
		ToolCallID       string                `json:"tool_call_id,omitempty"`
		Name             string                `json:"name,omitempty"`
	}{
		Role:             m.Role,
		Content:          wireParts,
		ReasoningContent: reasoningContent,
		Reasoning:        reasoning,
		ToolCalls:        m.ToolCalls,
		ToolCallID:       m.ToolCallID,
		Name:             m.Name,
	}
	return json.Marshal(wire)
}

func (m *Message) UnmarshalJSON(data []byte) error {
	var raw struct {
		Role             string          `json:"role"`
		Content          json.RawMessage `json:"content"`
		ReasoningContent string          `json:"reasoning_content"`
		Reasoning        string          `json:"reasoning"`
		ToolCalls        []ToolCall      `json:"tool_calls"`
		ToolCallID       string          `json:"tool_call_id"`
		Name             string          `json:"name"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	out := Message{
		Role:       raw.Role,
		Reasoning:  buildChatReasoning(raw.ReasoningContent, raw.Reasoning),
		ToolCalls:  raw.ToolCalls,
		ToolCallID: raw.ToolCallID,
		Name:       raw.Name,
	}
	trimmed := bytes.TrimSpace(raw.Content)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*m = out
		return nil
	}
	if trimmed[0] == '"' {
		if err := json.Unmarshal(trimmed, &out.Content); err != nil {
			return err
		}
		*m = out
		return nil
	}
	if trimmed[0] == '[' {
		var wireParts []struct {
			Type     string          `json:"type"`
			Text     string          `json:"text"`
			ImageURL json.RawMessage `json:"image_url"`
		}
		if err := json.Unmarshal(trimmed, &wireParts); err != nil {
			return err
		}
		var textBuilder strings.Builder
		for _, wp := range wireParts {
			switch wp.Type {
			case "text", "input_text", "output_text":
				out.Parts = append(out.Parts, NewTextPart(wp.Text))
				textBuilder.WriteString(wp.Text)
			case "image_url", "input_image":
				urlStr, err := decodeWireImageURL(wp.ImageURL)
				if err != nil {
					return err
				}
				out.Parts = append(out.Parts, NewImagePartFromDataURL(urlStr))
			default:
				return fmt.Errorf("unsupported wire content part type %q", wp.Type)
			}
		}
		out.Content = textBuilder.String()
		*m = out
		return nil
	}
	return fmt.Errorf("unsupported message content JSON: %s", string(trimmed))
}

func decodeWireImageURL(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", errors.New("empty image_url")
	}
	if trimmed[0] == '"' {
		var urlStr string
		if err := json.Unmarshal(trimmed, &urlStr); err != nil {
			return "", err
		}
		return urlStr, nil
	}
	var obj struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return "", err
	}
	return obj.URL, nil
}

type toolCallExtraContent struct {
	Google *toolCallGoogleExtra `json:"google,omitempty"`
}

type toolCallGoogleExtra struct {
	ThoughtSignature string `json:"thought_signature,omitempty"`
}

type ToolCall struct {
	Index    int          `json:"-"`
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
	// ThoughtSignature 保存 Gemini 等 OpenAI 兼容端点附在 tool_call 上的
	// extra_content.google.thought_signature，仅用于同轮内存态透传。
	ThoughtSignature string `json:"-"`
}

func (tc ToolCall) MarshalJSON() ([]byte, error) {
	wire := struct {
		ID           string                `json:"id"`
		Type         string                `json:"type"`
		Function     ToolFunction          `json:"function"`
		ExtraContent *toolCallExtraContent `json:"extra_content,omitempty"`
	}{
		ID:       tc.ID,
		Type:     tc.Type,
		Function: tc.Function,
	}
	if strings.TrimSpace(tc.ThoughtSignature) != "" {
		wire.ExtraContent = &toolCallExtraContent{
			Google: &toolCallGoogleExtra{ThoughtSignature: tc.ThoughtSignature},
		}
	}
	return json.Marshal(wire)
}

func (tc *ToolCall) UnmarshalJSON(data []byte) error {
	var wire struct {
		ID           string                `json:"id"`
		Type         string                `json:"type"`
		Function     ToolFunction          `json:"function"`
		ExtraContent *toolCallExtraContent `json:"extra_content,omitempty"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	tc.ID = wire.ID
	tc.Type = wire.Type
	tc.Function = wire.Function
	tc.ThoughtSignature = ""
	if wire.ExtraContent != nil && wire.ExtraContent.Google != nil {
		tc.ThoughtSignature = wire.ExtraContent.Google.ThoughtSignature
	}
	return nil
}

type ToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ToolDefinition struct {
	Type     string             `json:"type"`
	Function ToolDefinitionFunc `json:"function"`
}

type ToolDefinitionFunc struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters"`
}

type Completion struct {
	Content       string
	Reasoning     *MessageReasoning
	ToolCalls     []ToolCall
	Usage         *TokenUsage
	ResponseModel string
	// FinishReason 是上游给出的结束原因（例如 stop / length / content_filter）。
	// 它区分「模型正常写完」和「被输出上限截断」：两者都会返回部分正文，
	// 不记录这一项时，截断只能在下游以「内容不合规」的形式暴露，无法归因。
	FinishReason string
}

type APIError struct {
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("model API returned HTTP %d", e.StatusCode)
	}
	return fmt.Sprintf("model API returned HTTP %d: %s", e.StatusCode, e.Body)
}

type Client struct {
	httpClient         *http.Client
	mu                 sync.Mutex
	noStreamUsage      map[string]bool
	noReasoning        map[string]bool
	noReasoningInclude map[string]bool
	noReasoningInput   map[string]bool
	catalogMu          sync.Mutex
	catalogCache       map[string]catalogCacheEntry
}

func New() *Client {
	return &Client{
		httpClient:         &http.Client{},
		noStreamUsage:      make(map[string]bool),
		noReasoning:        make(map[string]bool),
		noReasoningInclude: make(map[string]bool),
		noReasoningInput:   make(map[string]bool),
	}
}

func NewWithHTTPClient(client *http.Client) *Client {
	if client == nil {
		client = &http.Client{}
	}
	return &Client{
		httpClient:         client,
		noStreamUsage:      make(map[string]bool),
		noReasoning:        make(map[string]bool),
		noReasoningInclude: make(map[string]bool),
		noReasoningInput:   make(map[string]bool),
	}
}

func reasoningCacheKey(baseURL, model string) string {
	return strings.TrimRight(strings.TrimSpace(baseURL), "/") + "\x00" + strings.ToLower(strings.TrimSpace(model))
}

func (c *Client) reasoningUnsupported(baseURL, model string) bool {
	if c == nil {
		return false
	}
	key := reasoningCacheKey(baseURL, model)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.noReasoning[key]
}

func (c *Client) markReasoningUnsupported(baseURL, model string) {
	if c == nil {
		return
	}
	key := reasoningCacheKey(baseURL, model)
	c.mu.Lock()
	if c.noReasoning == nil {
		c.noReasoning = make(map[string]bool)
	}
	c.noReasoning[key] = true
	c.mu.Unlock()
}

func (c *Client) reasoningIncludeUnsupported(baseURL, model string) bool {
	if c == nil {
		return false
	}
	key := reasoningCacheKey(baseURL, model)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.noReasoningInclude[key]
}

func (c *Client) markReasoningIncludeUnsupported(baseURL, model string) {
	if c == nil {
		return
	}
	key := reasoningCacheKey(baseURL, model)
	c.mu.Lock()
	if c.noReasoningInclude == nil {
		c.noReasoningInclude = make(map[string]bool)
	}
	c.noReasoningInclude[key] = true
	c.mu.Unlock()
}

func (c *Client) reasoningInputUnsupported(baseURL, model string) bool {
	if c == nil {
		return false
	}
	key := reasoningCacheKey(baseURL, model)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.noReasoningInput[key]
}

func (c *Client) markReasoningInputUnsupported(baseURL, model string) {
	if c == nil {
		return
	}
	key := reasoningCacheKey(baseURL, model)
	c.mu.Lock()
	if c.noReasoningInput == nil {
		c.noReasoningInput = make(map[string]bool)
	}
	c.noReasoningInput[key] = true
	c.mu.Unlock()
}

func isUnsupportedReasoningError(statusCode int, body []byte) bool {
	if statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity {
		return false
	}
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "reasoning")
}

func isUnsupportedReasoningIncludeError(statusCode int, body []byte) bool {
	if statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity {
		return false
	}
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "include") || strings.Contains(lower, "encrypted_content")
}

func isUnsupportedReasoningInputError(statusCode int, body []byte) bool {
	if statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity {
		return false
	}
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "reasoning_content") ||
		strings.Contains(lower, "reasoning") ||
		strings.Contains(lower, "thought_signature") ||
		strings.Contains(lower, "extra_content") ||
		strings.Contains(lower, "encrypted_content")
}

func messagesHaveChatReasoning(messages []Message) bool {
	for _, msg := range messages {
		if msg.Role != "assistant" {
			continue
		}
		if msg.Reasoning != nil && strings.TrimSpace(msg.Reasoning.Text) != "" {
			return true
		}
		for _, tc := range msg.ToolCalls {
			if strings.TrimSpace(tc.ThoughtSignature) != "" {
				return true
			}
		}
	}
	return false
}

func messagesHaveResponsesReasoning(messages []Message) bool {
	for _, msg := range messages {
		if msg.Role != "assistant" || msg.Reasoning == nil {
			continue
		}
		for _, item := range msg.Reasoning.ResponsesItems {
			if strings.TrimSpace(item.EncryptedContent) != "" {
				return true
			}
		}
	}
	return false
}

func stripMessagesReasoning(messages []Message) []Message {
	out := make([]Message, len(messages))
	for i, msg := range messages {
		msg.Reasoning = nil
		if len(msg.ToolCalls) > 0 {
			calls := make([]ToolCall, len(msg.ToolCalls))
			copy(calls, msg.ToolCalls)
			for j := range calls {
				calls[j].ThoughtSignature = ""
			}
			msg.ToolCalls = calls
		}
		out[i] = msg
	}
	return out
}

func (c *Client) streamUsageUnsupported(baseURL string) bool {
	if c == nil {
		return false
	}
	key := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.noStreamUsage[key]
}

func (c *Client) markStreamUsageUnsupported(baseURL string) {
	if c == nil {
		return
	}
	key := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	c.mu.Lock()
	if c.noStreamUsage == nil {
		c.noStreamUsage = make(map[string]bool)
	}
	c.noStreamUsage[key] = true
	c.mu.Unlock()
}

func isUnsupportedStreamOptionsError(statusCode int, body []byte) bool {
	if statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity {
		return false
	}
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "stream_options") || strings.Contains(lower, "include_usage")
}

func (c *Client) Complete(
	ctx context.Context,
	config Config,
	messages []Message,
	tools []ToolDefinition,
) (Completion, error) {
	if strings.TrimSpace(config.BaseURL) == "" || strings.TrimSpace(config.Model) == "" {
		return Completion{}, errors.New("model base URL and model are required")
	}
	timeout := config.Timeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	if config.Transport == TransportResponses {
		return c.completeResponses(ctx, config, messages, tools, timeout)
	}
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	stream := config.OnTextDelta != nil || config.OnToolCall != nil
	includeStreamUsage := stream && !c.streamUsageUnsupported(config.BaseURL)
	// Chat Completions 的档位下发方式由 config.ReasoningDelivery 决定：
	// CPA 这类实测过的模型走模型名后缀，声明了档位的普通服务走标准 reasoning_effort 字段，
	// 其余情况请求体与模型名都保持原样，避免不兼容的上游直接报错。
	baseModel, reasoningLevel := ResolveRouteReasoning(config.Model, config.ReasoningEffort)
	// 配置里没有落库下发方式时（旧数据、测试直接构造 Config）按同一规则推导一次：
	// 只认模型名里还留着的手写后缀，不再凭模型 ID 查内置受控表——
	// 那会把同名的普通服务也拼成 gpt-6.3-astra(high)。缓存失效也不会吞掉已保存的档位，
	// 因为保存过的路由一定带着落库的 delivery。
	delivery := config.ReasoningDelivery
	if delivery == "" {
		_, _, legacySuffix := SplitLegacyReasoningSuffix(config.Model)
		delivery = ResolveReasoningDelivery(TransportChatCompletions, legacySuffix, nil)
	}
	requestModel := chatRequestModel(delivery, baseModel, reasoningLevel)
	// 只有明确要求按字段下发时才带 reasoning_effort；后缀方式不带，避免重复传参。
	var chatReasoningEffort string
	if delivery == ReasoningDeliveryChatField {
		chatReasoningEffort = reasoningLevel
	}
	activeMessages := messages
	sentReasoning := messagesHaveChatReasoning(activeMessages)
	if sentReasoning && c.reasoningInputUnsupported(config.BaseURL, baseModel) {
		activeMessages = stripMessagesReasoning(activeMessages)
		sentReasoning = false
	}

	notify := func(observation TransportObservation) {
		if config.OnTransportObserved == nil {
			return
		}
		config.OnTransportObserved(observation)
	}

	for {
		body := struct {
			Model           string              `json:"model"`
			Messages        []Message           `json:"messages"`
			Tools           []ToolDefinition    `json:"tools,omitempty"`
			Temperature     float64             `json:"temperature,omitempty"`
			Stream          bool                `json:"stream"`
			StreamOptions   *chatStreamOptions  `json:"stream_options,omitempty"`
			ResponseFormat  *chatResponseFormat `json:"response_format,omitempty"`
			ReasoningEffort string              `json:"reasoning_effort,omitempty"`
		}{
			Model: requestModel, Messages: activeMessages,
			Tools: tools, Temperature: config.Temperature, Stream: stream,
			ReasoningEffort: chatReasoningEffort,
		}
		if includeStreamUsage {
			body.StreamOptions = &chatStreamOptions{IncludeUsage: true}
		}
		if config.OutputSchema != nil {
			body.ResponseFormat = &chatResponseFormat{Type: "json_schema", JSONSchema: config.OutputSchema}
		}
		raw, err := json.Marshal(body)
		if err != nil {
			return Completion{}, fmt.Errorf("encode model request: %w", err)
		}

		endpoint := strings.TrimRight(strings.TrimSpace(config.BaseURL), "/") + "/chat/completions"
		request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if err != nil {
			return Completion{}, fmt.Errorf("create model request: %w", err)
		}
		request.Header.Set("Content-Type", "application/json")
		if stream {
			request.Header.Set("Accept", "text/event-stream")
		} else {
			request.Header.Set("Accept", "application/json")
		}
		if config.APIKey != "" {
			request.Header.Set("Authorization", "Bearer "+config.APIKey)
		}

		requestStartedAt := time.Now()
		response, err := c.httpClient.Do(request)
		if err != nil {
			notify(TransportObservation{Outcome: TransportNoResponse, Duration: time.Since(requestStartedAt)})
			return Completion{}, fmt.Errorf("model request: %w", err)
		}

		if stream &&
			response.StatusCode >= 200 && response.StatusCode < 300 &&
			strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
			// stats 由调用方持有、读流过程中原地累加：即使读流中途失败（没等到 [DONE] 就断），
			// 已经收到几块这个事实也不会丢。
			stats := &streamStats{}
			completion, streamErr := readChatStream(response.Body, config.OnTextDelta, config.OnToolCall, stats)
			response.Body.Close()
			observation := TransportObservation{
				Outcome:    TransportStreamEmpty,
				HTTPStatus: response.StatusCode,
				Chunks:     stats.chunks,
				Bytes:      stats.bytes,
				Duration:   time.Since(requestStartedAt),
			}
			if stats.chunks > 0 {
				observation.Outcome = TransportStreamChunks
				// 首块耗时按「从发出请求算起」：等响应头的时间也是真实等待的一部分。
				observation.FirstChunkLatency = stats.firstChunkAt.Sub(requestStartedAt)
			}
			notify(observation)
			return completion, streamErr
		}
		responseBody, err := readBounded(response.Body, response.ContentLength, maxResponseBytes)
		response.Body.Close()
		if err != nil {
			notify(TransportObservation{
				Outcome:    TransportNoResponse,
				HTTPStatus: response.StatusCode,
				Duration:   time.Since(requestStartedAt),
			})
			return Completion{}, err
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			notify(TransportObservation{
				Outcome:    TransportHTTPError,
				HTTPStatus: response.StatusCode,
				Duration:   time.Since(requestStartedAt),
			})
			// 部分 OpenAI 兼容中转不支持 stream_options.include_usage，遇到明确字段报错时降级重发并记住该端点。
			if includeStreamUsage && isUnsupportedStreamOptionsError(response.StatusCode, responseBody) {
				c.markStreamUsageUnsupported(config.BaseURL)
				includeStreamUsage = false
				continue
			}
			// 部分上游虽然返回思考文本或签名，但拒绝在入参回传这些扩展字段；遇到明确字段报错时剥离后降级重发并记住该模型。
			if sentReasoning && isUnsupportedReasoningInputError(response.StatusCode, responseBody) {
				c.markReasoningInputUnsupported(config.BaseURL, baseModel)
				activeMessages = stripMessagesReasoning(activeMessages)
				sentReasoning = false
				continue
			}
			return Completion{}, &APIError{
				StatusCode: response.StatusCode,
				Body:       summarizeBody(responseBody),
			}
		}

		var decoded struct {
			Model   string `json:"model"`
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Message      struct {
					Content          string     `json:"content"`
					ReasoningContent string     `json:"reasoning_content"`
					Reasoning        string     `json:"reasoning"`
					ToolCalls        []ToolCall `json:"tool_calls"`
				} `json:"message"`
			} `json:"choices"`
			Usage *wireTokenUsage `json:"usage"`
		}
		if err := json.Unmarshal(responseBody, &decoded); err != nil {
			return Completion{}, fmt.Errorf("%w: %v", ErrMalformedResponse, err)
		}
		// 走到这里说明是 2xx 的普通 JSON：要么上游不支持流式，要么本次没要求流式。
		// 这个形态必须与「SSE 零块」分开记，否则会把「不支持流式」误判成「静默」。
		notify(TransportObservation{
			Outcome:    TransportJSON,
			HTTPStatus: response.StatusCode,
			Duration:   time.Since(requestStartedAt),
		})
		if len(decoded.Choices) == 0 {
			return Completion{}, ErrEmptyResponse
		}
		return Completion{
			Content:       strings.TrimSpace(decoded.Choices[0].Message.Content),
			Reasoning:     buildChatReasoning(decoded.Choices[0].Message.ReasoningContent, decoded.Choices[0].Message.Reasoning),
			ToolCalls:     decoded.Choices[0].Message.ToolCalls,
			Usage:         decoded.Usage.toTokenUsage(),
			ResponseModel: strings.TrimSpace(decoded.Model),
			FinishReason:  strings.TrimSpace(decoded.Choices[0].FinishReason),
		}, nil
	}
}

func readBounded(reader io.Reader, contentLength, limit int64) ([]byte, error) {
	if contentLength > limit {
		return nil, ErrResponseTooLarge
	}
	limited := io.LimitReader(reader, limit+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("read model response: %w", err)
	}
	if int64(len(body)) > limit {
		return nil, ErrResponseTooLarge
	}
	return body, nil
}

func summarizeBody(body []byte) string {
	text := strings.TrimSpace(string(body))
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) > 500 {
		text = string(runes[:500]) + "..."
	}
	return text
}
