package modelclient

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

type chatStreamDelta struct {
	Model   string `json:"model"`
	Choices []struct {
		// FinishReason 出现在收尾分片；聚合后用于区分正常结束与被输出上限截断。
		FinishReason string `json:"finish_reason"`
		Delta        struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			Reasoning        string `json:"reasoning"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
				ExtraContent *toolCallExtraContent `json:"extra_content"`
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *wireTokenUsage `json:"usage"`
}

// Chat Completions tool call arguments arrive in fragments, indexed by call.
// We assemble them only inside the current Run; raw fragments are never durable.
// streamStats 是读流过程中原地累加的计数。
// 它必须由调用方持有并在调用后读取：这样即便读流中途失败（例如没等到 [DONE] 就断），
// 「收到了几块」这个事实也不会丢——而这正是判断上游有没有在出字节的依据。
type streamStats struct {
	chunks       int
	bytes        int64
	firstChunkAt time.Time
}

func readChatStream(
	reader io.Reader,
	onDelta func(string),
	onToolCall func(ToolCall),
	stats *streamStats,
) (Completion, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64<<10), int(maxResponseBytes))
	var bytesRead int64
	var answer strings.Builder
	var reasoningContent strings.Builder
	var reasoningText strings.Builder
	completed := false
	calls := make(map[int]*ToolCall)
	var usage *TokenUsage
	var responseModel string
	var finishReason string
	for scanner.Scan() {
		line := scanner.Text()
		bytesRead += int64(len(line) + 1)
		if bytesRead > maxResponseBytes {
			return Completion{}, ErrResponseTooLarge
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			completed = true
			break
		}
		var packet chatStreamDelta
		if err := json.Unmarshal([]byte(data), &packet); err != nil {
			return Completion{}, fmt.Errorf("%w: chat stream data: %v", ErrMalformedResponse, err)
		}
		if stats != nil {
			// 只累加数字：数据块数与原始字节合计，不含任何正文。
			if stats.chunks == 0 {
				stats.firstChunkAt = time.Now()
			}
			stats.chunks++
			stats.bytes += int64(len(data))
		}
		if modelName := strings.TrimSpace(packet.Model); modelName != "" {
			responseModel = modelName
		}
		if parsed := packet.Usage.toTokenUsage(); parsed != nil {
			usage = parsed
		}
		for _, choice := range packet.Choices {
			if trimmed := strings.TrimSpace(choice.FinishReason); trimmed != "" {
				finishReason = trimmed
			}
			// 思考增量仅在当前 Turn 内存态收集用于后续工具轮次透传，绝不转发到前端正文流。
			if choice.Delta.ReasoningContent != "" {
				reasoningContent.WriteString(choice.Delta.ReasoningContent)
			}
			if choice.Delta.Reasoning != "" {
				reasoningText.WriteString(choice.Delta.Reasoning)
			}
			if choice.Delta.Content != "" {
				answer.WriteString(choice.Delta.Content)
				if onDelta != nil {
					onDelta(choice.Delta.Content)
				}
			}
			for _, part := range choice.Delta.ToolCalls {
				call := calls[part.Index]
				if call == nil {
					call = &ToolCall{Type: "function", Index: part.Index}
					calls[part.Index] = call
				}
				if part.ID != "" {
					call.ID = part.ID
				}
				if part.Type != "" {
					call.Type = part.Type
				}
				if part.ExtraContent != nil && part.ExtraContent.Google != nil &&
					part.ExtraContent.Google.ThoughtSignature != "" && call.ThoughtSignature == "" {
					call.ThoughtSignature = part.ExtraContent.Google.ThoughtSignature
				}
				call.Function.Name += part.Function.Name
				call.Function.Arguments += part.Function.Arguments
				if onToolCall != nil {
					onToolCall(*call)
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return Completion{}, fmt.Errorf("read chat stream: %w", err)
	}
	// The transport can end early without a network error. Never persist a partial answer as a completed Result.
	if !completed {
		return Completion{}, fmt.Errorf("%w: chat stream ended before [DONE]", ErrMalformedResponse)
	}
	indices := make([]int, 0, len(calls))
	for i := range calls {
		indices = append(indices, i)
	}
	sort.Ints(indices)
	result := Completion{
		Content:       strings.TrimSpace(answer.String()),
		Reasoning:     buildChatReasoning(reasoningContent.String(), reasoningText.String()),
		Usage:         usage,
		ResponseModel: responseModel,
		FinishReason:  finishReason,
	}
	for _, i := range indices {
		call := calls[i]
		if call.ID == "" || call.Function.Name == "" {
			return Completion{}, ErrMalformedResponse
		}
		result.ToolCalls = append(result.ToolCalls, *call)
	}
	if result.Content == "" && len(result.ToolCalls) == 0 {
		return Completion{}, ErrEmptyResponse
	}
	return result, nil
}
