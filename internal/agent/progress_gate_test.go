package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
)

// fakeClock 让 20/60 秒边界可被精确验证，不依赖真实等待。
type fakeClock struct{ t time.Time }

func newFakeClock(t0 time.Time) *fakeClock { return &fakeClock{t: t0} }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func humanCardContext(turnCreated time.Time) store.AgentCardContext {
	return store.AgentCardContext{
		TurnSource:    domain.TurnSourceHuman,
		TurnCreatedAt: turnCreated,
		AttemptReason: domain.AttemptReasonInitial,
		CardKind:      domain.CardKindDiscussion,
		TurnContent:   "帮我查一下线上服务状态",
		TurnSequence:  1,
		AttemptNumber: 1,
	}
}

func TestProgressGateDisabledForBackgroundTurns(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		ctx  store.AgentCardContext
	}{
		{"schedule", store.AgentCardContext{TurnSource: domain.TurnSourceSchedule, TurnCreatedAt: t0}},
		{"system", store.AgentCardContext{TurnSource: domain.TurnSourceSystem, TurnCreatedAt: t0}},
		{"trigger", store.AgentCardContext{TurnSource: domain.TurnSourceTrigger, TurnCreatedAt: t0}},
		{"proactive", store.AgentCardContext{TurnSource: domain.TurnSourceHuman, IsBuiltInProactive: true, TurnCreatedAt: t0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clock := newFakeClock(t0.Add(30 * time.Minute))
			gate := newProgressGate(tc.ctx, clock.now)
			if gate.Enabled() {
				t.Fatalf("gate must stay disabled for %s turn", tc.name)
			}
			if instruction, err := gate.beforeModel(); err != nil || instruction != "" {
				t.Fatalf("background turn must not inject requirement: %q %v", instruction, err)
			}
			if response, exhausted := gate.beforeTool("exec_command"); response != nil || exhausted {
				t.Fatalf("background turn tool must not be gated: %v exhausted=%v", response, exhausted)
			}
			gate.noteVisibleReply(false)
			if gate.Exhausted() {
				t.Fatal("background gate must never exhaust")
			}
		})
	}
}

func TestProgressGateFirstBusinessToolRequiresDirectionReply(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	clock := newFakeClock(t0.Add(2 * time.Second))
	gate := newProgressGate(humanCardContext(t0), clock.now)

	instruction, err := gate.beforeModel()
	if err != nil {
		t.Fatalf("beforeModel: %v", err)
	}
	if !strings.Contains(instruction, "reply_message") || !strings.Contains(instruction, "end_turn=false") {
		t.Fatalf("first request must carry the direction requirement, got %q", instruction)
	}

	// 业务工具在执行边界被拦截，且明确告诉模型工具没有执行。
	response, exhausted := gate.beforeTool("cycledock_list_cards")
	if exhausted {
		t.Fatal("first block must not exhaust")
	}
	if response == nil {
		t.Fatal("business tool must be blocked before a visible direction reply")
	}
	if executed, _ := response["executed"].(bool); executed {
		t.Fatalf("refusal must state the tool did not run: %v", response)
	}
	if reason, _ := response["error"].(string); !strings.HasPrefix(reason, "PROGRESS_REQUIRED") {
		t.Fatalf("unexpected refusal text: %v", response["error"])
	}

	// reply_message 永远放行：方向、进度、最终结论都走它。
	if response, exhausted := gate.beforeTool(replyMessageToolName); response != nil || exhausted {
		t.Fatalf("reply_message must never be gated: %v exhausted=%v", response, exhausted)
	}

	// 方向气泡成功落库后，业务工具放行。
	clock.advance(3 * time.Second)
	gate.noteVisibleReply(false)
	if response, exhausted := gate.beforeTool("cycledock_list_cards"); response != nil || exhausted {
		t.Fatalf("tool must run after direction reply: %v exhausted=%v", response, exhausted)
	}
	st := gate.status()
	// 成功发出方向气泡后连续拦截回合清零（不累计到中止上限），拦截次数留痕。
	if st.BlockedRounds != 0 || st.BlockedCalls != 1 || !st.DirectionSent {
		t.Fatalf("unexpected gate state after recovery: %+v", st)
	}
}

func TestProgressGateSixtySecondBoundary(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	clock := newFakeClock(t0)
	gate := newProgressGate(humanCardContext(t0), clock.now)

	if _, err := gate.beforeModel(); err != nil {
		t.Fatal(err)
	}
	gate.noteVisibleReply(false) // 方向气泡在 t0 发出，作为 60 秒计时起点

	// 59 秒：不要求汇报，工具放行。
	clock.advance(59*time.Second + 999*time.Millisecond)
	if instruction, _ := gate.beforeModel(); instruction != "" {
		t.Fatalf("no requirement before 60s boundary: %q", instruction)
	}
	if response, exhausted := gate.beforeTool("exec_command"); response != nil || exhausted {
		t.Fatalf("tool must pass at 59.999s: %v", response)
	}

	// 正满 60 秒：下一次模型请求临时要求汇报，业务工具被拦截。
	clock.advance(time.Millisecond)
	instruction, err := gate.beforeModel()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(instruction, "60 秒") || !strings.Contains(instruction, "end_turn=false") {
		t.Fatalf("overdue request must carry the progress requirement, got %q", instruction)
	}
	response, exhausted := gate.beforeTool("exec_command")
	if response == nil || exhausted {
		t.Fatalf("overdue tool must be blocked once: %v exhausted=%v", response, exhausted)
	}
	if reason, _ := response["error"].(string); !strings.Contains(reason, "超过 60 秒") {
		t.Fatalf("unexpected overdue refusal: %v", response["error"])
	}

	// 逾期汇报成功后重置计时，可以继续操作。
	clock.advance(5 * time.Second)
	gate.noteVisibleReply(false)
	if instruction, _ := gate.beforeModel(); instruction != "" {
		t.Fatalf("requirement must clear after the progress reply: %q", instruction)
	}
	if response, exhausted := gate.beforeTool("exec_command"); response != nil || exhausted {
		t.Fatalf("tool must continue after the overdue report: %v", response)
	}

	// 重新计时：再过 59 秒不要求，满 60 秒再要求一次（不是每分钟刷屏，只在阈值请求）。
	clock.advance(59 * time.Second)
	if instruction, _ := gate.beforeModel(); instruction != "" {
		t.Fatalf("requirement must not repeat before the next 60s boundary: %q", instruction)
	}
	clock.advance(time.Second)
	if instruction, _ := gate.beforeModel(); !strings.Contains(instruction, "汇报进度") {
		t.Fatalf("second 60s boundary must require a report again: %q", instruction)
	}
}

func TestProgressGateBlocksToolWhenThresholdCrossedDuringModelRequest(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	clock := newFakeClock(t0)
	gate := newProgressGate(humanCardContext(t0), clock.now)
	if _, err := gate.beforeModel(); err != nil {
		t.Fatal(err)
	}
	gate.noteVisibleReply(false)

	// 模型请求发起时还没到 60 秒，因此这次请求没被注入要求。
	clock.advance(40 * time.Second)
	if instruction, _ := gate.beforeModel(); instruction != "" {
		t.Fatalf("request at 40s must not require a report: %q", instruction)
	}
	// 模型耗时 30 秒后才返回工具调用：执行前越过阈值，同样要拦截。
	clock.advance(30 * time.Second)
	response, _ := gate.beforeTool("device_exec")
	if response == nil {
		t.Fatal("tool crossing the 60s threshold during the model request must be blocked before execution")
	}
	if st := gate.status(); st.LastInjected != progressObligationNone {
		t.Fatalf("the 40s request carried no requirement, got %+v", st)
	}
}

func TestProgressGateFinalReplyAlwaysAllowed(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	clock := newFakeClock(t0)
	gate := newProgressGate(humanCardContext(t0), clock.now)
	if _, err := gate.beforeModel(); err != nil {
		t.Fatal(err)
	}
	// 第一个动作就是最终回复：不拦截、不要求先发方向。
	if response, exhausted := gate.beforeTool(replyMessageToolName); response != nil || exhausted {
		t.Fatalf("final reply must go straight through: %v", response)
	}
	// 逾期状态下最终回复同样放行。
	gate.noteVisibleReply(false)
	clock.advance(5 * time.Minute)
	if _, err := gate.beforeModel(); err != nil {
		t.Fatal(err)
	}
	if response, exhausted := gate.beforeTool(replyMessageToolName); response != nil || exhausted {
		t.Fatalf("final reply must not be delayed by the overdue requirement: %v", response)
	}
}

func TestProgressGateEarlyProgressResetsTimer(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	clock := newFakeClock(t0)
	gate := newProgressGate(humanCardContext(t0), clock.now)
	if _, err := gate.beforeModel(); err != nil {
		t.Fatal(err)
	}
	// 主动提前汇报（不在阈值上）也重置计时。
	clock.advance(10 * time.Second)
	gate.noteVisibleReply(false)
	clock.advance(55 * time.Second)
	if instruction, _ := gate.beforeModel(); instruction != "" {
		t.Fatalf("voluntary early progress at 10s must push the next boundary: %q", instruction)
	}
	if response, _ := gate.beforeTool("exec_command"); response != nil {
		t.Fatalf("tool must pass 55s after the voluntary progress: %v", response)
	}
	clock.advance(5 * time.Second)
	if instruction, _ := gate.beforeModel(); !strings.Contains(instruction, "汇报进度") {
		t.Fatalf("60s after the voluntary progress must require a report: %q", instruction)
	}
	// 幂等重放（reused）不算新的可见回复，不能用来重置计时。
	gate.noteVisibleReply(true)
	if instruction, _ := gate.beforeModel(); !strings.Contains(instruction, "汇报进度") {
		t.Fatalf("reused reply must not reset the timer: %q", instruction)
	}
}

func TestProgressGateParallelBatchCountsOneBlockedRound(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	clock := newFakeClock(t0)
	gate := newProgressGate(humanCardContext(t0), clock.now)
	if _, err := gate.beforeModel(); err != nil {
		t.Fatal(err)
	}
	// 同一次模型响应里的三个并行工具调用都被拦截，但只算一个回合，不会立刻烧尽恢复次数。
	for i := 0; i < 3; i++ {
		if response, exhausted := gate.beforeTool("device_exec"); response == nil || exhausted {
			t.Fatalf("parallel call %d: blocked without exhausting: %v exhausted=%v", i, response, exhausted)
		}
	}
	st := gate.status()
	if st.BlockedRounds != 1 || st.BlockedCalls != 3 {
		t.Fatalf("parallel batch must count as one blocked round: %+v", st)
	}
}

func TestProgressGateBoundsNonCompliantModel(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	clock := newFakeClock(t0)
	gate := newProgressGate(humanCardContext(t0), clock.now)

	for round := 1; round <= progressGateMaxBlockedRounds; round++ {
		if _, err := gate.beforeModel(); err != nil {
			t.Fatalf("round %d beforeModel: %v", round, err)
		}
		response, exhausted := gate.beforeTool("exec_command")
		if response == nil {
			t.Fatalf("round %d must be blocked", round)
		}
		wantExhausted := round == progressGateMaxBlockedRounds
		if exhausted != wantExhausted {
			t.Fatalf("round %d exhausted=%v want %v", round, exhausted, wantExhausted)
		}
	}
	if !gate.Exhausted() {
		t.Fatal("gate must be exhausted after the bounded recovery rounds")
	}
	// 终止后的模型请求直接返回中止错误，不会再发新请求，也不会放过工具。
	if _, err := gate.beforeModel(); err != errProgressGateExhausted {
		t.Fatalf("exhausted gate must stop the next model request, got %v", err)
	}
	if response, exhausted := gate.beforeTool("exec_command"); response == nil || !exhausted {
		t.Fatalf("exhausted gate must keep refusing tools: %v exhausted=%v", response, exhausted)
	}
	// 成功发出可见回复会清零连续拦截回合，不让偶发拦截累计到中止。
	gate2Clock := newFakeClock(t0)
	gate2 := newProgressGate(humanCardContext(t0), gate2Clock.now)
	for i := 0; i < progressGateMaxBlockedRounds-1; i++ {
		if _, err := gate2.beforeModel(); err != nil {
			t.Fatal(err)
		}
		if _, exhausted := gate2.beforeTool("exec_command"); exhausted {
			t.Fatalf("iteration %d must not exhaust yet", i)
		}
	}
	gate2.noteVisibleReply(false)
	for i := 0; i < progressGateMaxBlockedRounds-1; i++ {
		gate2Clock.advance(61 * time.Second)
		if _, err := gate2.beforeModel(); err != nil {
			t.Fatal(err)
		}
		if _, exhausted := gate2.beforeTool("exec_command"); exhausted {
			t.Fatalf("compliant reply must reset the counter, iteration %d exhausted", i)
		}
	}
}

func TestProgressGateRetryAttemptRestartsBaseline(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	clock := newFakeClock(t0.Add(30 * time.Minute))
	ctx := humanCardContext(t0)
	ctx.AttemptReason = domain.AttemptReasonRetry
	ctx.AttemptNumber = 2
	gate := newProgressGate(ctx, clock.now)
	if instruction, _ := gate.beforeModel(); !strings.Contains(instruction, "先说明方向") {
		t.Fatalf("retry attempt still asks for a direction/progress reply: %q", instruction)
	}
	gate.noteVisibleReply(false)
	// 恢复时刻重新计时：不会因为 Turn 很久以前创建就立刻要求汇报。
	clock.advance(30 * time.Second)
	if instruction, _ := gate.beforeModel(); instruction != "" {
		t.Fatalf("retry baseline must restart at recovery time: %q", instruction)
	}
	if response, _ := gate.beforeTool("exec_command"); response != nil {
		t.Fatalf("tool must pass within 60s of the retry baseline: %v", response)
	}
}
