package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/agentsession"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/store"
)

// progressGateEnv 是一套真实的 ADK + Postgres 执行环境：模型由可编程的 mock 服务脚本驱动，
// 时钟由 fakeClock 精确控制，用来验证首次拦截、60 秒边界、逾期汇报与有界恢复。
type progressGateEnv struct {
	t            *testing.T
	ctx          context.Context
	dataStore    *store.Store
	workspaceID  uuid.UUID
	humanID      uuid.UUID
	agentSrcID   uuid.UUID
	cardID       uuid.UUID
	runner       *Runner
	clock        *fakeClock
	modelCalls   int
	requests     []modelRequest
	handle       func(env *progressGateEnv, body modelRequest) (string, []modelclient.ToolCall)
	systemByCall []string
	attemptID    uuid.UUID
}

// 注入要求用带书名号的固定开头做标记，避免和系统提示里本来就有的「汇报进度」等词混淆。
const (
	progressDirectionMarker = "【本轮临时要求：先说明方向，再动手】"
	progressReportMarker    = "【本轮临时要求：先汇报进度，再继续操作】"
)

func newProgressGateEnv(t *testing.T, clock *fakeClock) *progressGateEnv {
	t.Helper()
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()
	env := &progressGateEnv{t: t, ctx: ctx, dataStore: dataStore, clock: clock}

	modelHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var body modelRequest
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Errorf("decode model request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		env.modelCalls++
		env.requests = append(env.requests, body)
		env.systemByCall = append(env.systemByCall, systemMessageContent(body))
		if env.handle == nil {
			t.Errorf("unexpected model call %d", env.modelCalls)
			writeModelResponse(t, w, "unexpected", nil)
			return
		}
		content, calls := env.handle(env, body)
		w.Header().Set("Content-Type", "application/json")
		writeModelResponse(t, w, content, calls)
	}))
	t.Cleanup(modelHTTP.Close)

	workspace, err := dataStore.CreateWorkspace(ctx, "Progress gate")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindCycleAgent, "Cycle Agent"); err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Ops", "")
	if err != nil {
		t.Fatal(err)
	}
	card, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID,
		"Check server", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelHTTP.URL, "gate-model"))
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(dataStore, modelclient.New(), nil, RunnerConfig{
		SessionService:    agentsession.NewPostgresService(pool),
		HeartbeatInterval: 50 * time.Millisecond, LeaseDuration: time.Minute,
	})
	// 可控时钟：60 秒边界与「模型请求期间跨阈值」都靠它驱动。
	runner.clock = clock.now
	env.workspaceID, env.humanID, env.agentSrcID, env.cardID = workspace.ID, human.ID, settings.SourceID, card.ID
	env.runner = runner
	return env
}

// runHumanTurn 创建一条用户消息触发的 Turn 并执行最前面的 Attempt。
func (e *progressGateEnv) runHumanTurn(key string) error {
	e.t.Helper()
	if _, err := e.dataStore.CreateHumanTurn(e.ctx, e.workspaceID, e.cardID, e.humanID,
		"Check server", key, domain.DispatchModeEnqueue); err != nil {
		e.t.Fatal(err)
	}
	return e.runClaimedTurn()
}

func (e *progressGateEnv) runClaimedTurn() error {
	e.t.Helper()
	claim, err := e.dataStore.ClaimNextTurnAttempt(e.ctx, e.workspaceID, e.agentSrcID, time.Now().UTC(), time.Minute)
	if err != nil || claim == nil {
		e.t.Fatalf("claim err=%v", err)
	}
	e.attemptID = claim.Attempt.ID
	return e.runner.RunAttempt(e.ctx, *claim)
}

func (e *progressGateEnv) attemptStatus() domain.AttemptStatus {
	e.t.Helper()
	if e.attemptID == uuid.Nil {
		e.t.Fatal("no attempt recorded")
	}
	attempt, err := e.dataStore.GetAttempt(e.ctx, e.workspaceID, e.attemptID)
	if err != nil {
		e.t.Fatal(err)
	}
	return domain.AttemptStatus(attempt.Status)
}

func (e *progressGateEnv) armedWatchers() int {
	e.t.Helper()
	watchers, err := e.dataStore.ListCardWatchers(e.ctx, e.workspaceID, e.cardID, true, 20)
	if err != nil {
		e.t.Fatal(err)
	}
	return len(watchers)
}

func (e *progressGateEnv) messageBubbles() []string {
	e.t.Helper()
	timeline, err := e.dataStore.ListCardTimeline(e.ctx, e.workspaceID, e.cardID)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, event := range timeline {
		if event.EventType == "message" {
			out = append(out, event.Content)
		}
	}
	return out
}

func systemMessageContent(body modelRequest) string {
	for _, message := range body.Messages {
		if message.Role == "system" {
			return message.Content
		}
	}
	return ""
}

// toolResponseSeen 表示模型在这轮请求的历史里看到了包含 needle 的工具响应。
func toolResponseSeen(body modelRequest, needle string) bool {
	for _, message := range body.Messages {
		if message.Role == "tool" && strings.Contains(message.Content, needle) {
			return true
		}
	}
	return false
}

func progressRequiredResponses(body modelRequest) int {
	count := 0
	for _, message := range body.Messages {
		if message.Role == "tool" && strings.Contains(message.Content, "PROGRESS_REQUIRED") {
			count++
		}
	}
	return count
}

func wakeupCall(id, key string) modelclient.ToolCall {
	return modelclient.ToolCall{
		ID: id, Type: "function",
		Function: modelclient.ToolFunction{
			Name:      "cycledock_schedule_wakeup",
			Arguments: `{"after_minutes":5,"note":"稍后复查","idempotency_key":"` + key + `"}`,
		},
	}
}

func replyCall(id, key, content string, endTurn bool) modelclient.ToolCall {
	end := "false"
	if endTurn {
		end = "true"
	}
	return modelclient.ToolCall{
		ID: id, Type: "function",
		Function: modelclient.ToolFunction{
			Name: "reply_message",
			Arguments: `{"type":"text","content":"` + content + `","end_turn":` + end +
				`,"idempotency_key":"` + key + `"}`,
		},
	}
}

// TestProgressGateBlocksFirstBusinessToolIntegration：
// 第一次业务工具调用在真实执行边界被拦住（没有产生任何副作用），
// 方向气泡发出后同一工具才真正执行，最后结论可以直接收尾。
func TestProgressGateBlocksFirstBusinessToolIntegration(t *testing.T) {
	clock := newFakeClock(time.Now().UTC())
	env := newProgressGateEnv(t, clock)
	toolCalls := 0
	env.handle = func(env *progressGateEnv, body modelRequest) (string, []modelclient.ToolCall) {
		switch env.modelCalls {
		case 1:
			if !requestIncludesTool(body, "cycledock_schedule_wakeup") || !requestIncludesTool(body, "reply_message") {
				t.Errorf("工具面不完整: %+v", body.Tools)
			}
			if !strings.Contains(systemMessageContent(body), progressDirectionMarker) {
				t.Errorf("首个模型请求必须临时要求先说明方向，实际: %s", systemMessageContent(body))
			}
			toolCalls++
			return "", []modelclient.ToolCall{wakeupCall("wake-blocked", "wake-1")}
		case 2:
			if progressRequiredResponses(body) != 1 {
				t.Errorf("被拦截的工具必须把「未执行」拒绝理由返回给模型: %v", body.Messages)
			}
			if !toolResponseSeen(body, `"executed":false`) {
				t.Errorf("拒绝必须明确 executed=false")
			}
			return "", []modelclient.ToolCall{replyCall("dir-1", "dir-1", "我先检查卡片和执行环境，确认后再报结论", false)}
		case 3:
			if strings.Contains(systemMessageContent(body), progressDirectionMarker) ||
				strings.Contains(systemMessageContent(body), progressReportMarker) {
				t.Errorf("方向已发出且未过期，不应再注入临时要求: %s", systemMessageContent(body))
			}
			toolCalls++
			return "", []modelclient.ToolCall{wakeupCall("wake-2", "wake-2")}
		case 4:
			if !toolResponseSeen(body, `"ok":true`) {
				t.Errorf("方向气泡之后的工具应当真正执行成功: %v", body.Messages)
			}
			return "", []modelclient.ToolCall{replyCall("final-1", "final-1", "检查完成，一切正常", true)}
		default:
			t.Errorf("unexpected model call %d", env.modelCalls)
			return "unexpected", nil
		}
	}
	if err := env.runHumanTurn("gate-turn-1"); err != nil {
		t.Fatalf("RunAttempt: %v", err)
	}
	if env.modelCalls != 4 || toolCalls != 2 {
		t.Fatalf("model calls=%d tool calls=%d want 4/2", env.modelCalls, toolCalls)
	}
	if got := env.armedWatchers(); got != 1 {
		t.Fatalf("只有放行后的那一次 wakeup 真正执行，armed watchers=%d want 1", got)
	}
	if got := env.messageBubbles(); len(got) != 2 || got[0] != "我先检查卡片和执行环境，确认后再报结论" || got[1] != "检查完成，一切正常" {
		t.Fatalf("气泡顺序不符: %v", got)
	}
	if env.attemptStatus() != domain.AttemptStatusCompleted {
		t.Fatalf("attempt status=%s", env.attemptStatus())
	}
}

// TestProgressGateOverdueReportIntegration：
// 模型请求期间跨过 60 秒：执行前拦截；下一次请求临时要求汇报；
// 逾期汇报成功后才继续；主动重发同一幂等回复不重置计时。
func TestProgressGateOverdueReportIntegration(t *testing.T) {
	start := time.Now().UTC()
	clock := newFakeClock(start)
	env := newProgressGateEnv(t, clock)
	env.handle = func(env *progressGateEnv, body modelRequest) (string, []modelclient.ToolCall) {
		switch env.modelCalls {
		case 1:
			if !strings.Contains(systemMessageContent(body), progressDirectionMarker) {
				t.Errorf("首个请求应要求方向")
			}
			return "", []modelclient.ToolCall{replyCall("dir-1", "dir-1", "我先看一下当前状态", false)}
		case 2:
			if strings.Contains(systemMessageContent(body), progressReportMarker) {
				t.Errorf("还没满 60 秒不应要求汇报: %s", systemMessageContent(body))
			}
			// 模型这一请求耗时 70 秒才返回工具调用：执行前越过阈值，同样要拦住。
			clock.advance(70 * time.Second)
			return "", []modelclient.ToolCall{wakeupCall("wake-late", "wake-late")}
		case 3:
			if !strings.Contains(systemMessageContent(body), progressReportMarker) {
				t.Errorf("逾期后的下一次模型请求必须临时要求先汇报进度: %s", systemMessageContent(body))
			}
			if progressRequiredResponses(body) != 1 {
				t.Errorf("逾期越界时工具必须被拦截并回报未执行: %v", body.Messages)
			}
			return "", []modelclient.ToolCall{replyCall("progress-1", "progress-1",
				"已确认服务在线，还差磁盘容量没看，下一步查磁盘", false)}
		case 4:
			if strings.Contains(systemMessageContent(body), progressReportMarker) {
				t.Errorf("逾期汇报成功后应重置 60 秒计时: %s", systemMessageContent(body))
			}
			return "", []modelclient.ToolCall{wakeupCall("wake-ok", "wake-ok")}
		case 5:
			return "", []modelclient.ToolCall{replyCall("final-1", "final-1", "结论：服务正常", true)}
		default:
			t.Errorf("unexpected model call %d", env.modelCalls)
			return "unexpected", nil
		}
	}
	if err := env.runHumanTurn("gate-turn-overdue"); err != nil {
		t.Fatalf("RunAttempt: %v", err)
	}
	if env.modelCalls != 5 {
		t.Fatalf("model calls=%d want 5", env.modelCalls)
	}
	// wake-late 被拦截、没有创建；wake-ok 在执行边界之后真正执行。
	if got := env.armedWatchers(); got != 1 {
		t.Fatalf("armed watchers=%d want 1（逾期的工具调用不得执行）", got)
	}
	bubbles := env.messageBubbles()
	if len(bubbles) != 3 || !strings.Contains(bubbles[1], "还差磁盘容量") {
		t.Fatalf("气泡序列不符: %v", bubbles)
	}
}

// TestProgressGateFinalAnswerDirectIntegration：纯问答直接收尾，不额外要求方向气泡。
func TestProgressGateFinalAnswerDirectIntegration(t *testing.T) {
	clock := newFakeClock(time.Now().UTC())
	env := newProgressGateEnv(t, clock)
	env.handle = func(env *progressGateEnv, body modelRequest) (string, []modelclient.ToolCall) {
		if env.modelCalls != 1 {
			t.Errorf("unexpected model call %d", env.modelCalls)
		}
		return "", []modelclient.ToolCall{replyCall("final-1", "final-1", "已有结论：无需操作", true)}
	}
	if err := env.runHumanTurn("gate-turn-direct"); err != nil {
		t.Fatalf("RunAttempt: %v", err)
	}
	if env.modelCalls != 1 {
		t.Fatalf("model calls=%d want 1", env.modelCalls)
	}
	if bubbles := env.messageBubbles(); len(bubbles) != 1 || bubbles[0] != "已有结论：无需操作" {
		t.Fatalf("直接结论不应被追加套话: %v", bubbles)
	}
}

// TestProgressGateStopsNonCompliantModelIntegration：
// 模型始终只调业务工具、从不发可见回复：有界恢复后中止本轮并明确失败，不会无限往返。
func TestProgressGateStopsNonCompliantModelIntegration(t *testing.T) {
	clock := newFakeClock(time.Now().UTC())
	env := newProgressGateEnv(t, clock)
	env.handle = func(env *progressGateEnv, body modelRequest) (string, []modelclient.ToolCall) {
		return "", []modelclient.ToolCall{wakeupCall("wake-"+string(rune('a'+env.modelCalls)), "wake-x")}
	}
	err := env.runHumanTurn("gate-turn-noncompliant")
	if !errors.Is(err, errProgressGateExhausted) {
		t.Fatalf("err=%v want errProgressGateExhausted", err)
	}
	if env.modelCalls != progressGateMaxBlockedRounds {
		t.Fatalf("model calls=%d want %d（有界，不再发第 %d 次请求）",
			env.modelCalls, progressGateMaxBlockedRounds, env.modelCalls+1)
	}
	if last := progressRequiredResponses(env.requests[len(env.requests)-1]); last == 0 {
		t.Fatalf("每次拦截都必须把拒绝理由返回给模型")
	}
	if got := env.armedWatchers(); got != 0 {
		t.Fatalf("不配合的模型不得产生任何工具副作用，watchers=%d", got)
	}
	if bubbles := env.messageBubbles(); len(bubbles) != 0 {
		t.Fatalf("不应伪造可见气泡: %v", bubbles)
	}
	if summary := publicRunError(err); !strings.Contains(summary, "progress update") {
		t.Fatalf("失败摘要要能让用户看懂: %q", summary)
	}
}

// TestProgressGateExemptsSystemTurnIntegration：系统回调/后台唤醒轮次完全不注入要求、不拦截工具。
func TestProgressGateExemptsSystemTurnIntegration(t *testing.T) {
	t0 := time.Now().UTC().Add(-30 * time.Minute)
	clock := newFakeClock(t0.Add(30 * time.Minute))
	env := newProgressGateEnv(t, clock)
	if _, err := env.dataStore.CreateSystemTurn(env.ctx, env.workspaceID, env.cardID, env.agentSrcID,
		"后台跟催：检查挂起的子任务", "gate-turn-system"); err != nil {
		t.Fatal(err)
	}
	env.handle = func(env *progressGateEnv, body modelRequest) (string, []modelclient.ToolCall) {
		if strings.Contains(systemMessageContent(body), progressDirectionMarker) ||
			strings.Contains(systemMessageContent(body), progressReportMarker) {
			t.Errorf("后台轮次不得注入进度要求: %s", systemMessageContent(body))
		}
		switch env.modelCalls {
		case 1:
			return "", []modelclient.ToolCall{wakeupCall("wake-bg", "wake-bg")}
		case 2:
			return "", []modelclient.ToolCall{replyCall("final-bg", "final-bg", "后台复查完成", true)}
		default:
			t.Errorf("unexpected model call %d", env.modelCalls)
			return "unexpected", nil
		}
	}
	if err := env.runClaimedTurn(); err != nil {
		t.Fatalf("RunAttempt: %v", err)
	}
	if env.modelCalls != 2 || env.armedWatchers() != 1 {
		t.Fatalf("后台轮次应一次放行：calls=%d watchers=%d", env.modelCalls, env.armedWatchers())
	}
}

// TestProgressGateIdempotentReplyDoesNotResetIntegration：
// 同一个幂等键重放的回复不会再发一条气泡，也不能用来把 60 秒计时一直往后推。
func TestProgressGateIdempotentReplyDoesNotResetIntegration(t *testing.T) {
	start := time.Now().UTC()
	clock := newFakeClock(start)
	env := newProgressGateEnv(t, clock)
	env.handle = func(env *progressGateEnv, body modelRequest) (string, []modelclient.ToolCall) {
		switch env.modelCalls {
		case 1:
			return "", []modelclient.ToolCall{replyCall("dir-1", "dir-1", "我先看状态", false)}
		case 2:
			// 同一幂等键重放：气泡不重复，也不算新的可见回复。
			// 这一请求耗时 61 秒才返回，重放在 60 秒之后才执行。
			clock.advance(61 * time.Second)
			return "", []modelclient.ToolCall{replyCall("dir-1-again", "dir-1", "我先看状态", false)}
		case 3:
			if !strings.Contains(systemMessageContent(body), progressReportMarker) {
				t.Errorf("重放的幂等回复不得重置 60 秒计时: %s", systemMessageContent(body))
			}
			return "", []modelclient.ToolCall{wakeupCall("wake-late", "wake-late")}
		case 4:
			if progressRequiredResponses(body) == 0 {
				t.Errorf("逾期的 wakeup 必须被拦截并回报未执行: %v", body.Messages)
			}
			return "", []modelclient.ToolCall{replyCall("final-1", "final-1", "结论：正常", true)}
		default:
			t.Errorf("unexpected model call %d", env.modelCalls)
			return "unexpected", nil
		}
	}
	if err := env.runHumanTurn("gate-turn-idem"); err != nil {
		t.Fatalf("RunAttempt: %v", err)
	}
	if bubbles := env.messageBubbles(); len(bubbles) != 2 {
		t.Fatalf("幂等重放不应产生重复气泡: %v", bubbles)
	}
	if got := env.armedWatchers(); got != 0 {
		t.Fatalf("逾期的 wakeup 必须被拦截: watchers=%d", got)
	}
}

// TestProgressGateCancelDuringWaitIntegration：等待模型途中被用户取消时不报假成功、
// 不留下还在推进的状态，也不产生额外气泡。
func TestProgressGateCancelDuringWaitIntegration(t *testing.T) {
	clock := newFakeClock(time.Now().UTC())
	env := newProgressGateEnv(t, clock)
	entered := make(chan struct{})
	release := make(chan struct{})
	if _, err := env.dataStore.CreateHumanTurn(env.ctx, env.workspaceID, env.cardID, env.humanID,
		"Check server", "gate-turn-cancel", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	claim, err := env.dataStore.ClaimNextTurnAttempt(env.ctx, env.workspaceID, env.agentSrcID, time.Now().UTC(), time.Minute)
	if err != nil || claim == nil {
		t.Fatalf("claim err=%v", err)
	}
	env.handle = func(env *progressGateEnv, body modelRequest) (string, []modelclient.ToolCall) {
		switch env.modelCalls {
		case 1:
			return "", []modelclient.ToolCall{replyCall("dir-1", "dir-1", "我先看状态", false)}
		case 2:
			close(entered)
			<-release
			return "已被取消", nil
		default:
			return "unexpected", nil
		}
	}
	env.attemptID = claim.Attempt.ID
	done := make(chan error, 1)
	go func() { done <- env.runner.RunAttempt(env.ctx, *claim) }()
	<-entered
	if err := env.dataStore.CancelAttempt(env.ctx, env.workspaceID, env.cardID, claim.Attempt.ID, env.humanID, "用户取消", time.Now().UTC()); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	close(release)
	// 取消发生在模型请求在途时：ADK 会话写入会因 Attempt 不再是当前 Attempt 被拒，
	// 关键结论是取消状态生效、没有新气泡、也没有工具被执行。
	if err := <-done; err != nil &&
		!errors.Is(err, domain.ErrAttemptNotCurrent) &&
		!strings.Contains(err.Error(), "attempt is no longer current") {
		t.Fatalf("取消后 RunAttempt 应干净收尾: %v", err)
	}
	if got := env.attemptStatus(); got != domain.AttemptStatusCancelled {
		t.Fatalf("attempt status=%s want cancelled", got)
	}
	if bubbles := env.messageBubbles(); len(bubbles) != 1 {
		t.Fatalf("取消后不得再补发气泡: %v", bubbles)
	}
}

func TestProgressGateMixedBatch(t *testing.T) {
	env := newProgressGateEnv(t, newFakeClock(time.Now().UTC()))
	env.handle = func(e *progressGateEnv, body modelRequest) (string, []modelclient.ToolCall) {
		if e.modelCalls == 1 {
			return "", []modelclient.ToolCall{wakeupCall("before", "before"), replyCall("empty", "empty", "请稍等…", false), wakeupCall("early", "early"), replyCall("dir", "dir", "先登记复查并核对结果。", false), wakeupCall("ok", "ok")}
		}
		if progressRequiredResponses(body) != 2 || e.armedWatchers() != 1 {
			t.Errorf("refused=%d registered=%d", progressRequiredResponses(body), e.armedWatchers())
		}
		return "", []modelclient.ToolCall{replyCall("end", "end", "已登记", true), wakeupCall("late", "late")}
	}
	if err := env.runHumanTurn("mixed"); err != nil {
		t.Fatal(err)
	}
	t.Logf("requests=%d watchers=%d bubbles=%v", env.modelCalls, env.armedWatchers(), env.messageBubbles())
	if env.modelCalls != 2 || env.armedWatchers() != 1 || len(env.messageBubbles()) != 2 {
		t.Fatal("mixed batch violated gate")
	}
}

// TestProgressGateApprovalResumeSystemTurnExemptIntegration：
// 工具审批通过后由后台 System Turn 续跑（TurnSource=system），属于后台豁免：
// 不注入方向/汇报要求、不要求先发方向，也不写入用户可见的等待阶段；
// 审批前那次用户轮次的实时阶段不残留到恢复轮。
func TestProgressGateApprovalResumeSystemTurnExemptIntegration(t *testing.T) {
	clock := newFakeClock(time.Now().UTC())
	env := newProgressGateEnv(t, clock)
	env.handle = func(env *progressGateEnv, body modelRequest) (string, []modelclient.ToolCall) {
		switch env.modelCalls {
		case 1:
			if strings.Contains(systemMessageContent(body), progressDirectionMarker) ||
				strings.Contains(systemMessageContent(body), progressReportMarker) {
				t.Errorf("审批续跑的后台轮次不应注入进度要求: %s", systemMessageContent(body))
			}
			if !requestIncludesTool(body, "cycledock_schedule_wakeup") {
				t.Errorf("工具面缺少业务工具")
			}
			return "", []modelclient.ToolCall{wakeupCall("wake-1", "wake-1")}
		case 2:
			if !toolResponseSeen(body, `"ok":true`) {
				t.Errorf("审批续跑后业务工具应直接执行成功（无需先发方向）: %v", body.Messages)
			}
			return "", []modelclient.ToolCall{replyCall("final-1", "final-1", "已按审批继续执行。", true)}
		default:
			t.Errorf("unexpected model call %d", env.modelCalls)
			return "unexpected", nil
		}
	}
	if _, err := env.dataStore.EnqueueToolApprovalTurn(env.ctx, store.EnqueueToolApprovalTurnParams{
		WorkspaceID:    env.workspaceID,
		CardID:         env.cardID,
		Content:        "【工具审批通过（允许本次执行）】请使用原参数调用原工具。",
		IdempotencyKey: "tool-approval-resume-exempt-1",
	}); err != nil {
		t.Fatalf("enqueue approval turn: %v", err)
	}
	if err := env.runClaimedTurn(); err != nil {
		t.Fatalf("RunAttempt: %v", err)
	}
	if env.modelCalls != 2 {
		t.Fatalf("model calls=%d want 2", env.modelCalls)
	}
	if got := env.armedWatchers(); got != 1 {
		t.Fatalf("armed watchers=%d want 1", got)
	}
	got := env.messageBubbles()
	if len(got) != 1 || got[0] != "已按审批继续执行。" {
		t.Fatalf("后台续跑不应额外插入方向气泡: %v", got)
	}
	if env.attemptStatus() != domain.AttemptStatusCompleted {
		t.Fatalf("attempt status=%s", env.attemptStatus())
	}
}
