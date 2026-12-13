package modelclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

type responsesTool struct {
	Type        string         `json:"type"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters"`
	Strict      bool           `json:"strict"`
}

type responsesTextFormat struct {
	Type string `json:"type"`
	*OutputSchema
}

type responsesText struct {
	Format responsesTextFormat `json:"format"`
}

type responsesReasoning struct {
	Effort string `json:"effort"`
}

type responsesItem struct {
	Type             string          `json:"type,omitempty"`
	ID               string          `json:"id,omitempty"`
	Role             string          `json:"role,omitempty"`
	Content          any             `json:"content,omitempty"`
	Summary          json.RawMessage `json:"summary,omitempty"`
	EncryptedContent string          `json:"encrypted_content,omitempty"`
	CallID           string          `json:"call_id,omitempty"`
	Name             string          `json:"name,omitempty"`
	Arguments        string          `json:"arguments,omitempty"`
	Output           string          `json:"output,omitempty"`
}

type responsesContentPart struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
	Detail   string `json:"detail,omitempty"`
}

type responseOutputItem struct {
	Type             string          `json:"type"`
	ID               string          `json:"id"`
	CallID           string          `json:"call_id"`
	Name             string          `json:"name"`
	Arguments        string          `json:"arguments"`
	Summary          json.RawMessage `json:"summary"`
	Content          json.RawMessage `json:"content"`
	EncryptedContent string          `json:"encrypted_content"`
}

type responsesEvent struct {
	Type        string             `json:"type"`
	Model       string             `json:"model"`
	OutputIndex int                `json:"output_index"`
	ItemID      string             `json:"item_id"`
	Delta       string             `json:"delta"`
	Item        responseOutputItem `json:"item"`
	Usage       *wireTokenUsage    `json:"usage"`
	Response    struct {
		Model  string               `json:"model"`
		Output []responseOutputItem `json:"output"`
		Usage  *wireTokenUsage      `json:"usage"`
	} `json:"response"`
	Error struct {
		Code string `json:"code"`
	} `json:"error"`
}

func (c *Client) completeResponses(
	ctx context.Context,
	config Config,
	messages []Message,
	tools []ToolDefinition,
	timeout time.Duration,
) (Completion, error) {
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// 思考档位与模型名只在这里解析一次：Responses 用正式字段表达档位，模型名不带后缀。
	baseModel, reasoningLevel := ResolveRouteReasoning(config.Model, config.ReasoningEffort)

	activeMessages := messages
	sentReasoning := messagesHaveResponsesReasoning(activeMessages)
	if sentReasoning && c.reasoningInputUnsupported(config.BaseURL, baseModel) {
		activeMessages = stripMessagesReasoning(activeMessages)
		sentReasoning = false
	}

	instructions, input, err := buildResponsesInput(activeMessages)
	if err != nil {
		return Completion{}, fmt.Errorf("encode Responses request: %w", err)
	}
	responseTools := make([]responsesTool, 0, len(tools))
	for _, tool := range tools {
		// 工具沿用 ADK/MCP 的可选参数语义；省略 strict 会让 Responses
		// 尝试把可选字段变成必填，迫使文本回复也生成 choice widget。
		responseTools = append(responseTools, responsesTool{
			Type: "function", Name: tool.Function.Name,
			Description: tool.Function.Description, Parameters: tool.Function.Parameters,
			Strict: false,
		})
	}
	reasoningEffort := reasoningLevel
	includeReasoning := reasoningEffort != "" && !c.reasoningUnsupported(config.BaseURL, baseModel)
	// store=false 下仅在存在工具定义（可能进入同轮多步工具循环）时请求 encrypted_content，
	// 以便同轮下一步无状态回传 reasoning；单轮纯文本调用不额外请求。
	includeEncryptedReasoning := len(tools) > 0 && !c.reasoningIncludeUnsupported(config.BaseURL, baseModel)
	endpoint := strings.TrimRight(strings.TrimSpace(config.BaseURL), "/") + "/responses"

	for {
		body := struct {
			Model        string              `json:"model"`
			Instructions string              `json:"instructions,omitempty"`
			Input        []responsesItem     `json:"input"`
			Tools        []responsesTool     `json:"tools,omitempty"`
			Include      []string            `json:"include,omitempty"`
			Store        bool                `json:"store"`
			Stream       bool                `json:"stream"`
			Reasoning    *responsesReasoning `json:"reasoning,omitempty"`
			Text         *responsesText      `json:"text,omitempty"`
		}{
			Model: baseModel, Instructions: instructions,
			Input: input, Tools: responseTools, Store: false, Stream: true,
		}
		if includeEncryptedReasoning {
			body.Include = []string{"reasoning.encrypted_content"}
		}
		if includeReasoning {
			body.Reasoning = &responsesReasoning{Effort: reasoningEffort}
		}
		if config.OutputSchema != nil {
			body.Text = &responsesText{Format: responsesTextFormat{Type: "json_schema", OutputSchema: config.OutputSchema}}
		}
		raw, err := json.Marshal(body)
		if err != nil {
			return Completion{}, fmt.Errorf("encode Responses request: %w", err)
		}

		request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if err != nil {
			return Completion{}, fmt.Errorf("create Responses request: %w", err)
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "text/event-stream")
		if config.APIKey != "" {
			request.Header.Set("Authorization", "Bearer "+config.APIKey)
		}
		for name, value := range config.Headers {
			if strings.TrimSpace(name) != "" && strings.TrimSpace(value) != "" {
				request.Header.Set(name, value)
			}
		}

		response, err := c.httpClient.Do(request)
		if err != nil {
			return Completion{}, fmt.Errorf("Responses request: %w", err)
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			responseBody, readErr := readBounded(response.Body, response.ContentLength, maxResponseBytes)
			response.Body.Close()
			if readErr != nil {
				return Completion{}, readErr
			}
			// 部分代理不支持 include=["reasoning.encrypted_content"]，遇到明确报错时降级并记住该模型。
			if includeEncryptedReasoning && isUnsupportedReasoningIncludeError(response.StatusCode, responseBody) {
				c.markReasoningIncludeUnsupported(config.BaseURL, baseModel)
				includeEncryptedReasoning = false
				continue
			}
			// 部分端点拒绝在 input 回传 reasoning 条目，降级剥离后重发并记住该模型。
			if sentReasoning && isUnsupportedReasoningInputError(response.StatusCode, responseBody) {
				c.markReasoningInputUnsupported(config.BaseURL, baseModel)
				activeMessages = stripMessagesReasoning(activeMessages)
				sentReasoning = false
				instructions, input, err = buildResponsesInput(activeMessages)
				if err != nil {
					return Completion{}, fmt.Errorf("encode Responses request: %w", err)
				}
				continue
			}
			// 部分非推理模型或代理端点不支持 reasoning.effort，遇到明确字段报错时降级重发并记住该模型。
			if includeReasoning && isUnsupportedReasoningError(response.StatusCode, responseBody) {
				c.markReasoningUnsupported(config.BaseURL, baseModel)
				includeReasoning = false
				continue
			}
			return Completion{}, &APIError{
				StatusCode: response.StatusCode,
				Body:       summarizeBody(responseBody),
			}
		}

		completion, err := readResponsesStream(response, config.OnTextDelta, config.OnToolCall)
		response.Body.Close()
		if err != nil {
			return Completion{}, err
		}
		if strings.TrimSpace(completion.Content) == "" && len(completion.ToolCalls) == 0 {
			return Completion{}, ErrEmptyResponse
		}
		return completion, nil
	}
}

func buildResponsesInput(messages []Message) (string, []responsesItem, error) {
	var instructions []string
	input := make([]responsesItem, 0, len(messages))
	for _, message := range messages {
		switch message.Role {
		case "system":
			if content := strings.TrimSpace(message.PlainText()); content != "" {
				instructions = append(instructions, content)
			}
		case "tool":
			input = append(input, responsesItem{
				Type: "function_call_output", CallID: message.ToolCallID, Output: message.PlainText(),
			})
		default:
			if message.Role == "assistant" && message.Reasoning != nil {
				for _, item := range message.Reasoning.ResponsesItems {
					// store=false 时仅回传携带 encrypted_content 的无状态 reasoning 条目，避免引用不存在的服务端 item id。
					if strings.TrimSpace(item.EncryptedContent) == "" {
						continue
					}
					ri := responsesItem{
						Type:             "reasoning",
						ID:               item.ID,
						Summary:          cleanRawJSON(item.Summary),
						EncryptedContent: item.EncryptedContent,
					}
					if rawContent := cleanRawJSON(item.Content); len(rawContent) > 0 {
						ri.Content = rawContent
					}
					input = append(input, ri)
				}
			}
			if message.HasImageParts() {
				contentParts, err := buildResponsesContentParts(message)
				if err != nil {
					return "", nil, err
				}
				if len(contentParts) > 0 {
					input = append(input, responsesItem{
						Type: "message", Role: message.Role, Content: contentParts,
					})
				}
			} else if content := strings.TrimSpace(message.PlainText()); content != "" {
				input = append(input, responsesItem{
					Type: "message", Role: message.Role, Content: content,
				})
			}
			for _, call := range message.ToolCalls {
				input = append(input, responsesItem{
					Type: "function_call", CallID: call.ID,
					Name: call.Function.Name, Arguments: call.Function.Arguments,
				})
			}
		}
	}
	return strings.Join(instructions, "\n\n"), input, nil
}

func buildResponsesContentParts(message Message) ([]responsesContentPart, error) {
	textType := "input_text"
	if message.Role == "assistant" {
		textType = "output_text"
	}
	parts := message.normalizedParts()
	out := make([]responsesContentPart, 0, len(parts))
	for _, part := range parts {
		switch part.Type {
		case ContentPartText:
			if part.Text == "" {
				continue
			}
			out = append(out, responsesContentPart{
				Type: textType,
				Text: part.Text,
			})
		case ContentPartImage:
			dataURL, err := part.ImageDataURL()
			if err != nil {
				return nil, err
			}
			out = append(out, responsesContentPart{
				Type:     "input_image",
				ImageURL: dataURL,
				Detail:   "auto",
			})
		default:
			return nil, fmt.Errorf("unsupported message content part type %q", part.Type)
		}
	}
	return out, nil
}

func readResponsesStream(response *http.Response, onDelta func(string), onToolCall func(ToolCall)) (Completion, error) {
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 64*1024), int(maxResponseBytes))
	var total int64
	var text strings.Builder
	toolCalls := make([]ToolCall, 0)
	seenCalls := make(map[string]struct{})
	streamingCalls := make(map[string]ToolCall)
	reasoningItems := make([]indexedReasoningItem, 0)
	reasoningIndexByID := make(map[string]int)
	var completedOutput []responseOutputItem
	var usage *TokenUsage
	var responseModel string
	completed := false

	for scanner.Scan() {
		line := scanner.Text()
		total += int64(len(line)) + 1
		if total > maxResponseBytes {
			return Completion{}, ErrResponseTooLarge
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var event responsesEvent
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			return Completion{}, fmt.Errorf("%w: invalid Responses SSE event", ErrMalformedResponse)
		}
		if modelName := strings.TrimSpace(event.Model); modelName != "" {
			responseModel = modelName
		}
		if modelName := strings.TrimSpace(event.Response.Model); modelName != "" {
			responseModel = modelName
		}
		if parsed := event.Usage.toTokenUsage(); parsed != nil {
			usage = parsed
		}
		if parsed := event.Response.Usage.toTokenUsage(); parsed != nil {
			usage = parsed
		}
		switch event.Type {
		case "response.output_text.delta":
			text.WriteString(event.Delta)
			if onDelta != nil && event.Delta != "" {
				onDelta(event.Delta)
			}
		case "response.output_item.added":
			if event.Item.Type == "function_call" {
				streamingCalls[event.Item.ID] = ToolCall{ID: event.Item.CallID, Type: "function", Index: event.OutputIndex,
					Function: ToolFunction{Name: event.Item.Name, Arguments: event.Item.Arguments}}
			}
		case "response.function_call_arguments.delta":
			if call, ok := streamingCalls[event.ItemID]; ok {
				call.Function.Arguments += event.Delta
				streamingCalls[event.ItemID] = call
				if onToolCall != nil {
					onToolCall(call)
				}
			}
		case "response.output_item.done":
			if event.Item.Type == "function_call" && onToolCall != nil {
				callID := event.Item.CallID
				if callID == "" {
					callID = event.Item.ID
				}
				onToolCall(ToolCall{ID: callID, Type: "function", Index: event.OutputIndex, Function: ToolFunction{
					Name: event.Item.Name, Arguments: event.Item.Arguments}})
			}
			appendResponseToolCall(&toolCalls, seenCalls, event.Item, event.OutputIndex)
			recordResponseReasoningItem(&reasoningItems, reasoningIndexByID, event.Item, event.OutputIndex)
		case "response.completed":
			completedOutput = event.Response.Output
			completed = true
		case "response.failed":
			code := strings.TrimSpace(event.Error.Code)
			if code == "" {
				code = "response_failed"
			}
			return Completion{}, fmt.Errorf("Responses stream failed: %s", code)
		}
	}
	if err := scanner.Err(); err != nil {
		return Completion{}, fmt.Errorf("read Responses stream: %w", err)
	}
	if !completed {
		return Completion{}, fmt.Errorf("%w: Responses stream ended before response.completed", ErrMalformedResponse)
	}

	for index, item := range completedOutput {
		appendResponseToolCall(&toolCalls, seenCalls, item, index)
		recordResponseReasoningItem(&reasoningItems, reasoningIndexByID, item, index)
	}
	sort.SliceStable(toolCalls, func(i, j int) bool { return toolCalls[i].Index < toolCalls[j].Index })
	if text.Len() == 0 {
		for _, item := range completedOutput {
			if item.Type != "message" {
				continue
			}
			text.WriteString(extractResponseMessageText(item.Content))
		}
	}
	var reasoning *MessageReasoning
	if len(reasoningItems) > 0 {
		sort.SliceStable(reasoningItems, func(i, j int) bool { return reasoningItems[i].index < reasoningItems[j].index })
		outItems := make([]ResponsesReasoningItem, len(reasoningItems))
		for i, entry := range reasoningItems {
			outItems[i] = entry.item
		}
		reasoning = &MessageReasoning{ResponsesItems: outItems}
	}
	return Completion{
		Content:       strings.TrimSpace(text.String()),
		Reasoning:     reasoning,
		ToolCalls:     toolCalls,
		Usage:         usage,
		ResponseModel: responseModel,
	}, nil
}

type indexedReasoningItem struct {
	index int
	item  ResponsesReasoningItem
}

func recordResponseReasoningItem(
	items *[]indexedReasoningItem,
	indexByID map[string]int,
	raw responseOutputItem,
	outputIndex int,
) {
	if raw.Type != "reasoning" || strings.TrimSpace(raw.EncryptedContent) == "" {
		return
	}
	item := ResponsesReasoningItem{
		ID:               strings.TrimSpace(raw.ID),
		Summary:          cleanRawJSON(raw.Summary),
		Content:          cleanRawJSON(raw.Content),
		EncryptedContent: raw.EncryptedContent,
	}
	if item.ID != "" {
		if pos, exists := indexByID[item.ID]; exists {
			(*items)[pos].item = item
			return
		}
		indexByID[item.ID] = len(*items)
	}
	*items = append(*items, indexedReasoningItem{index: outputIndex, item: item})
}

func extractResponseMessageText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(trimmed, &parts); err != nil {
		return ""
	}
	var out strings.Builder
	for _, part := range parts {
		if part.Type == "output_text" {
			out.WriteString(part.Text)
		}
	}
	return out.String()
}

func cleanRawJSON(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return bytes.Clone(trimmed)
}

func appendResponseToolCall(calls *[]ToolCall, seen map[string]struct{}, item responseOutputItem, index int) {
	if item.Type != "function_call" || strings.TrimSpace(item.Name) == "" {
		return
	}
	callID := strings.TrimSpace(item.CallID)
	if callID == "" {
		callID = strings.TrimSpace(item.ID)
	}
	if callID == "" {
		return
	}
	if _, exists := seen[callID]; exists {
		return
	}
	seen[callID] = struct{}{}
	*calls = append(*calls, ToolCall{
		ID: callID, Type: "function", Index: index,
		Function: ToolFunction{Name: item.Name, Arguments: item.Arguments},
	})
}
