package agent

import (
	"fmt"
	"strings"

	"github.com/uvwt/CycleDock/internal/modelclient"
)

// maxTransportObservationEntries 是摘要里最多列出的尝试条数。
// 路由与重试都很有限，超出就截断并标注条数，避免日志字段无界增长。
const maxTransportObservationEntries = 8

// transportObservationSummary 把每次实际尝试的观测压成一行安全摘要。
//
// 只输出路由序号、形态枚举与数字：不含正文、凭证、思考内容或上游原始错误。
// 四种形态必须能分开，否则会导出一个相反的超时策略结论：
//   - no_response：连响应都没拿到，路由可能压根没连上；
//   - http_error：拿到了响应但被上游拒收；
//   - json：上游不支持流式（或本次没要求流式），与「静默」无关；
//   - stream_empty / stream_chunks：SSE 到了，有没有数据块才是「上游在不在出字节」的证据。
func transportObservationSummary(observations []routeTransportObservation) string {
	if len(observations) == 0 {
		return ""
	}
	entries := make([]string, 0, len(observations))
	for i, item := range observations {
		if i >= maxTransportObservationEntries {
			entries = append(entries, fmt.Sprintf("truncated=%d", len(observations)-i))
			break
		}
		entries = append(entries, formatTransportObservation(item))
	}
	return strings.Join(entries, "|")
}

// formatTransportObservation 输出单次尝试：route#<序号>,outcome=<枚举>,可选块数/首块耗时/状态码。
func formatTransportObservation(item routeTransportObservation) string {
	observation := item.Observation
	parts := []string{
		fmt.Sprintf("route#%d", item.RouteIndex),
		"outcome=" + string(observation.Outcome),
	}
	if observation.HTTPStatus > 0 {
		parts = append(parts, fmt.Sprintf("status=%d", observation.HTTPStatus))
	}
	if observation.Chunks > 0 {
		parts = append(parts, fmt.Sprintf("chunks=%d", observation.Chunks))
	}
	if observation.FirstChunkLatency > 0 {
		parts = append(parts, fmt.Sprintf("first_ms=%d", observation.FirstChunkLatency.Milliseconds()))
	}
	parts = append(parts, fmt.Sprintf("duration_ms=%d", observation.Duration.Milliseconds()))
	return strings.Join(parts, " ")
}

// transportObservationKind 给出「本次调用最终落到哪种传输形态」的单值枚举，
// 供调用方在不展开整行摘要时按一个字段判断。优先级取最后一个实际尝试：
// 路由顺序与重试顺序就是尝试顺序，最后一次决定本次调用的结局。
func transportObservationKind(observations []routeTransportObservation) modelclient.TransportOutcome {
	if len(observations) == 0 {
		return ""
	}
	return observations[len(observations)-1].Observation.Outcome
}

// transportObservationStreamedAny 报告本次调用是否有任意一次尝试真的收到了数据块。
// 「切路由之前那一路其实收到过块」是换静默超时策略的关键前提，必须能单独问出来。
func transportObservationStreamedAny(observations []routeTransportObservation) bool {
	for _, item := range observations {
		if item.Observation.Streamed() {
			return true
		}
	}
	return false
}
