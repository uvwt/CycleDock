package agent

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
)

const (
	// replyMessageToolName 是唯一允许在「尚未发方向 / 逾期未汇报」时执行的业务边界工具：
	// 它本身就是面向用户的可见气泡通道（方向、实质进度、最终结论）。
	replyMessageToolName = "reply_message"

	// progressReportInterval 是静默强制汇报阈值：自上次成功发出的方向或实质进度起满 60 秒，
	// 若要继续调用业务工具，必须先补一条简短进度。
	progressReportInterval = 60 * time.Second

	// progressGateMaxBlockedRounds 是不配合模型的有界恢复上限：连续这么多个模型回合都在被拦截后
	// 依然不先发可见回复，就中止本轮并明确失败，避免「模型反复试工具、每次都拿到拒绝」的无界往返。
	progressGateMaxBlockedRounds = 3
)

// errProgressGateExhausted 表示模型连续多个回合拒绝按进度汇报要求先发可见回复。
// Runner 在 ADK 循环结束后据此返回失败，Attempt 落成 failed 并带公开错误摘要。
var errProgressGateExhausted = errors.New("progress gate exhausted: model kept calling tools without the required visible reply")

type progressObligation int

const (
	progressObligationNone progressObligation = iota
	progressObligationDirection
	progressObligationReport
)

const progressDirectionInstruction = `【本轮临时要求：先说明方向，再动手】
这是用户主动发来的消息。调用任何业务工具之前，必须先成功调用一次 reply_message（end_turn=false），用一两句面向用户的话说明你准备先做什么、要确认什么。
- 纯问答、已有结论或需要用户澄清：可以直接 reply_message（end_turn=true）回复结束，不用额外发方向。
- 方向气泡发出后即可正常调用工具；有关键发现、方向变化或需要用户介入时，随时可以再发一条简短进度。
- 不要复述这条要求，也不要因此输出内部推理。`

const progressReportInstructionTemplate = `【本轮临时要求：先汇报进度，再继续操作】
距离你上一次发给用户的可见回复已经过去 %d 秒。继续调用业务工具之前，必须先用 reply_message（end_turn=false）发一条简短进度：这段工作已经确认或排除了什么、还差什么、下一步做什么。
- 如果已经可以给出最终结论，直接用 reply_message（end_turn=true）收尾即可，不必先发进度。
- 关键发现、方向调整或需要用户介入不受时间限制，任何时刻都可以先发。
- 不要复述这条要求，也不要因此输出内部推理。`

// progressGateRefusal 是拦截业务工具时回给模型的函数响应：明确说明工具没有执行，不要当成已完成。
func progressGateRefusal(obligation progressObligation) map[string]any {
	requirement := ""
	switch obligation {
	case progressObligationDirection:
		requirement = "本轮还没有给用户发过方向说明，这次工具调用没有执行。请立刻调用 reply_message（end_turn=false），用一两句面向用户的话说明你准备先做什么、要确认什么，发完再重新调用这个工具；如果本来就是纯问答或需要用户澄清，可以直接 reply_message（end_turn=true）结束。"
	case progressObligationReport:
		requirement = "距离上一次给用户的可见回复已经超过 60 秒，这次工具调用没有执行。请立刻调用 reply_message（end_turn=false）汇报：这段工作已经确认或排除了什么、还差什么、下一步做什么，发完再重新调用这个工具；如果已经可以给出最终结论，可以直接 reply_message（end_turn=true）结束。"
	default:
		requirement = "请先用 reply_message 给用户发一条可见回复，再重新调用这个工具。"
	}
	return map[string]any{
		"error":                       "PROGRESS_REQUIRED: " + requirement,
		"requirement":                 requirement,
		"executed":                    false,
		"retry_same_tool_after_reply": true,
	}
}

// progressGate 是一次 Attempt 内的进度汇报守卫。
//
// 作用范围（按 Turn 真实来源判断）：只有「用户主动发消息触发」的轮次才启用；
// 定时巡检、系统回调、触发器唤醒与内置主动消息轮次完全不启用，也不注入任何要求。
// 状态只存在于本次 Attempt 的内存里，不写入 ADK Session，不产生假用户消息。
type progressGate struct {
	mu sync.Mutex
	// enabled 为 false 时所有方法都是空操作。
	enabled bool
	now     func() time.Time

	// baseline 是 60 秒静默计时起点：Turn 创建时间（首次 Attempt），重试/恢复 Attempt 用恢复时刻。
	baseline time.Time
	// directionSent 表示本次 Attempt 内已经成功发过面向用户的可见回复（方向或实质进度）。
	directionSent bool

	requests     int
	lastInjected progressObligation

	// roundBlocked 标记当前这次模型请求期间已经拦截过（一个回合只计一次，避免并行批次重复计数）。
	roundBlocked  bool
	blockedRounds int
	blockedCalls  int

	exhausted     bool
	exhaustedWith progressObligation
}

// newProgressGate 依据本轮的 Card 上下文建立守卫；now 为空时使用 time.Now（测试注入可控时钟）。
func newProgressGate(cardContext store.AgentCardContext, now func() time.Time) *progressGate {
	if now == nil {
		now = time.Now
	}
	g := &progressGate{now: now}
	g.enabled = !cardContext.IsBuiltInProactive && cardContext.TurnSource == domain.TurnSourceHuman
	attemptStarted := now()
	baseline := attemptStarted
	if !cardContext.TurnCreatedAt.IsZero() && !cardContext.TurnCreatedAt.After(attemptStarted) {
		baseline = cardContext.TurnCreatedAt
	}
	if cardContext.AttemptReason != "" && cardContext.AttemptReason != domain.AttemptReasonInitial {
		// 重试/恢复 Attempt：上一轮可能已经发过方向气泡，从恢复时刻重新计时；
		// 仍然要求继续动手前先说明从哪继续（首条可见回复由本 Attempt 自己发出）。
		baseline = attemptStarted
	}
	g.baseline = baseline
	return g
}

// Enabled 表示本次 Attempt 是否启用进度汇报约束。
func (g *progressGate) Enabled() bool {
	return g != nil && g.enabled
}

func (g *progressGate) obligationLocked(now time.Time) progressObligation {
	if !g.directionSent {
		return progressObligationDirection
	}
	if now.Sub(g.baseline) >= progressReportInterval {
		return progressObligationReport
	}
	return progressObligationNone
}

// beforeModel 在每次模型请求前调用：返回本次请求需要临时注入的系统指令（不需要时为空），
// 超过有界恢复上限时返回 errProgressGateExhausted 中止本轮。
func (g *progressGate) beforeModel() (string, error) {
	if g == nil || !g.enabled {
		return "", nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.exhausted {
		return "", errProgressGateExhausted
	}
	now := g.now()
	g.requests++
	g.roundBlocked = false
	obligation := g.obligationLocked(now)
	g.lastInjected = obligation
	switch obligation {
	case progressObligationDirection:
		return progressDirectionInstruction, nil
	case progressObligationReport:
		elapsed := int(now.Sub(g.baseline) / time.Second)
		return fmt.Sprintf(progressReportInstructionTemplate, elapsed), nil
	}
	return "", nil
}

// beforeTool 在业务工具真正执行前调用。返回非 nil 响应表示拦截（工具不会执行），
// exhausted 为 true 时表示已到恢复上限：调用方应结束 ADK 循环，并由 Runner 把本轮结算为明确失败。
func (g *progressGate) beforeTool(toolName string) (map[string]any, bool) {
	if g == nil || !g.enabled {
		return nil, false
	}
	if toolName == replyMessageToolName {
		return nil, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.exhausted {
		return progressGateRefusal(g.exhaustedWith), true
	}
	obligation := g.obligationLocked(g.now())
	if obligation == progressObligationNone {
		return nil, false
	}
	return g.blockLocked(obligation)
}

func (g *progressGate) blockLocked(obligation progressObligation) (map[string]any, bool) {
	if !g.roundBlocked {
		g.roundBlocked = true
		g.blockedRounds++
	}
	g.blockedCalls++
	if g.blockedRounds >= progressGateMaxBlockedRounds {
		g.exhausted = true
		g.exhaustedWith = obligation
		return progressGateRefusal(obligation), true
	}
	return progressGateRefusal(obligation), false
}

// 无正文、已知占位语和重放都不能解锁工具。只检查可判定的形式，不猜测自然语言的真实性。
func (g *progressGate) rejectPlaceholder(text string) (map[string]any, bool) {
	if !g.Enabled() {
		return nil, false
	}
	text = strings.ToLower(strings.Trim(strings.TrimSpace(text), "。.!！…～~，, "))
	switch text {
	case "", "稍等", "稍等一下", "请稍等", "请稍候", "处理中", "正在处理", "正在执行", "我在处理", "收到", "好的", "ok", "working", "please wait", "working on it":
	default:
		return nil, false
	}
	return g.failedReply()
}

// 模型只重试发送（而不调用业务工具）也必须有界。
func (g *progressGate) failedReply() (map[string]any, bool) {
	if !g.Enabled() {
		return nil, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	obligation := g.obligationLocked(g.now())
	if obligation == progressObligationNone {
		obligation = progressObligationReport
	}
	_, stop := g.blockLocked(obligation)
	return map[string]any{"error": "请用简短正文说明具体检查方向或已确认的进度；不能用空消息或占位语代替。", "executed": false}, stop
}

// noteVisibleReply 记录一次成功的可见回复（方向或实质进度）：
// 满足方向要求、重置 60 秒静默计时、清零连续拦截回合计数。
// reused 表示幂等重放（气泡早已存在），不算新的可见回复。
func (g *progressGate) noteVisibleReply(reused bool) {
	if g == nil || !g.enabled || reused {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.directionSent = true
	g.baseline = g.now()
	g.blockedRounds = 0
	g.roundBlocked = false
}

// Exhausted 表示模型连续多个回合不配合，本轮必须中止。
func (g *progressGate) Exhausted() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.exhausted
}

// progressGateStatus 是给测试与日志用的只读快照。
type progressGateStatus struct {
	Enabled       bool
	Requests      int
	LastInjected  progressObligation
	BlockedRounds int
	BlockedCalls  int
	Exhausted     bool
	DirectionSent bool
}

func (g *progressGate) status() progressGateStatus {
	if g == nil {
		return progressGateStatus{}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return progressGateStatus{
		Enabled: g.enabled, Requests: g.requests, LastInjected: g.lastInjected,
		BlockedRounds: g.blockedRounds, BlockedCalls: g.blockedCalls,
		Exhausted: g.exhausted, DirectionSent: g.directionSent,
	}
}

// appendSystemInstruction 只在本次模型请求的临时 req 上追加要求，不写回 ADK Session：
// ADK 每次模型请求都会重建 req，所以不会累积，也不会污染持久会话历史。
func appendSystemInstruction(req *model.LLMRequest, instruction string) {
	if req == nil || instruction == "" {
		return
	}
	if req.Config == nil {
		req.Config = &genai.GenerateContentConfig{}
	}
	if req.Config.SystemInstruction == nil {
		req.Config.SystemInstruction = genai.NewContentFromText(instruction, genai.RoleUser)
		return
	}
	req.Config.SystemInstruction.Parts = append(req.Config.SystemInstruction.Parts,
		genai.NewPartFromText("\n\n"+instruction))
}
