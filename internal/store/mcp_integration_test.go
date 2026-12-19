package store

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
)

func TestAgentGenerateWorkConfirmThresholdAndHumanDone(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindTodo)
	ctx := context.Background()

	discussion, err := s.CreateAgentDiscussion(ctx, AgentDiscussionCreateParams{
		WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID, SourceID: f.AgentID,
		IdempotencyKey: "create-discussion-1",
	})
	if err != nil || discussion.Reused {
		t.Fatalf("create discussion: %+v err=%v", discussion, err)
	}
	created, err := s.GenerateWorkFromDiscussion(ctx, GenerateWorkParams{
		WorkspaceID: f.WorkspaceID, DiscussionID: discussion.Card.ID, SourceID: f.AgentID,
		Kind: domain.CardKindTodo, Title: "Agent created", Description: "needs two confirmations",
		RequiredConfirmations: 2, IdempotencyKey: "generate-agent-card-1",
	})
	if err != nil || created.Reused {
		t.Fatalf("generate agent card: %+v err=%v", created, err)
	}
	if !created.Card.SourceDiscussionID.Valid || created.Card.SourceDiscussionID.UUID != discussion.Card.ID {
		t.Fatalf("generated work source=%v, want discussion %s", created.Card.SourceDiscussionID, discussion.Card.ID)
	}

	var turnCount int
	var turnContent string
	if err := s.pool.QueryRow(ctx, `SELECT count(*), coalesce(max(content), '') FROM card_turns WHERE card_id=$1`, created.Card.ID).Scan(&turnCount, &turnContent); err != nil {
		t.Fatalf("query card turns: %v", err)
	}
	if turnCount != 1 || !strings.Contains(turnContent, "needs two confirmations") {
		t.Fatalf("expected initial turn created, count=%d, content=%q", turnCount, turnContent)
	}

	replayed, err := s.GenerateWorkFromDiscussion(ctx, GenerateWorkParams{
		WorkspaceID: f.WorkspaceID, DiscussionID: discussion.Card.ID, SourceID: f.AgentID,
		Kind: domain.CardKindTodo, Title: "Agent created", Description: "needs two confirmations",
		RequiredConfirmations: 2, IdempotencyKey: "generate-agent-card-1",
	})
	if err != nil || !replayed.Reused || replayed.Card.ID != created.Card.ID {
		t.Fatalf("generate card replay: %+v err=%v", replayed, err)
	}
	if err := s.MoveTodo(ctx, f.WorkspaceID, created.Card.ID, f.AgentID, domain.TodoStateWorking); err != nil {
		t.Fatalf("agent move to working: %v", err)
	}

	first, err := s.ConfirmCard(ctx, ConfirmCardParams{WorkspaceID: f.WorkspaceID, CardID: created.Card.ID, SourceID: f.AgentID, Content: "agent A verified", IdempotencyKey: "confirm-a"})
	if err != nil || first.MovedToReview || first.ConfirmationCount != 1 {
		t.Fatalf("first confirm: %+v err=%v", first, err)
	}
	firstReplay, err := s.ConfirmCard(ctx, ConfirmCardParams{WorkspaceID: f.WorkspaceID, CardID: created.Card.ID, SourceID: f.AgentID, Content: "agent A verified", IdempotencyKey: "confirm-a"})
	if err != nil || !firstReplay.Reused || firstReplay.ConfirmationCount != 1 {
		t.Fatalf("first confirm replay: %+v err=%v", firstReplay, err)
	}
	second, err := s.ConfirmCard(ctx, ConfirmCardParams{WorkspaceID: f.WorkspaceID, CardID: created.Card.ID, SourceID: f.Agent2ID, Content: "agent B verified", IdempotencyKey: "confirm-b"})
	if err != nil || !second.MovedToReview || second.ConfirmationCount != 2 {
		t.Fatalf("second confirm: %+v err=%v", second, err)
	}

	// Review 退回 Working 后，历史确认不能计入新一轮，也不能阻止原 Agent 再次确认。
	if err := s.MoveTodo(ctx, f.WorkspaceID, created.Card.ID, f.HumanID, domain.TodoStateWorking); err != nil {
		t.Fatal(err)
	}
	oldReplay, err := s.ConfirmCard(ctx, ConfirmCardParams{WorkspaceID: f.WorkspaceID, CardID: created.Card.ID, SourceID: f.AgentID, Content: "agent A verified", IdempotencyKey: "confirm-a"})
	if err != nil || !oldReplay.Reused || oldReplay.MovedToReview || oldReplay.ConfirmationCount != 0 {
		t.Fatalf("old request must not confirm the new round: %+v err=%v", oldReplay, err)
	}
	newFirst, err := s.ConfirmCard(ctx, ConfirmCardParams{WorkspaceID: f.WorkspaceID, CardID: created.Card.ID, SourceID: f.AgentID, Content: "agent A reverified", IdempotencyKey: "confirm-a-round-2"})
	if err != nil || newFirst.Reused || newFirst.MovedToReview || newFirst.ConfirmationCount != 1 {
		t.Fatalf("first confirmation in reopened round: %+v err=%v", newFirst, err)
	}
	if _, err := s.ConfirmCard(ctx, ConfirmCardParams{WorkspaceID: f.WorkspaceID, CardID: created.Card.ID, SourceID: f.AgentID, Content: "duplicate vote", IdempotencyKey: "confirm-a-duplicate"}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("same agent voted twice in one round: %v", err)
	}
	// Working -> Working 是幂等状态请求，不能重置本轮已经收到的确认。
	if err := s.MoveTodo(ctx, f.WorkspaceID, created.Card.ID, f.HumanID, domain.TodoStateWorking); err != nil {
		t.Fatal(err)
	}
	newSecond, err := s.ConfirmCard(ctx, ConfirmCardParams{WorkspaceID: f.WorkspaceID, CardID: created.Card.ID, SourceID: f.Agent2ID, Content: "agent B reverified", IdempotencyKey: "confirm-b-round-2"})
	if err != nil || !newSecond.MovedToReview || newSecond.ConfirmationCount != 2 {
		t.Fatalf("second confirmation in reopened round: %+v err=%v", newSecond, err)
	}
	var historicalCount int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM events WHERE workspace_id=$1 AND card_id=$2 AND event_type='confirm'`, f.WorkspaceID, created.Card.ID).Scan(&historicalCount); err != nil || historicalCount != 4 {
		t.Fatalf("confirmation history was lost: count=%d err=%v", historicalCount, err)
	}

	if err := s.MoveTodo(ctx, f.WorkspaceID, created.Card.ID, f.AgentID, domain.TodoStateDone); !errors.Is(err, domain.ErrHumanRequired) {
		t.Fatalf("agent moved review to done: %v", err)
	}
	if err := s.MoveTodo(ctx, f.WorkspaceID, created.Card.ID, f.HumanID, domain.TodoStateDone); err != nil {
		t.Fatalf("human could not complete review: %v", err)
	}
}

func TestConcurrentConfirmationsFromSameAgentCountOnce(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindTodo)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, "UPDATE cards SET required_confirmations=2 WHERE workspace_id=$1 AND id=$2", f.WorkspaceID, f.CardID); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveTodo(ctx, f.WorkspaceID, f.CardID, f.AgentID, domain.TodoStateWorking); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, key := range []string{"concurrent-a", "concurrent-b"} {
		go func() {
			<-start
			_, err := s.ConfirmCard(ctx, ConfirmCardParams{WorkspaceID: f.WorkspaceID, CardID: f.CardID, SourceID: f.AgentID, Content: "verified", IdempotencyKey: key})
			results <- err
		}()
	}
	close(start)
	var accepted, rejected int
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			accepted++
		case errors.Is(err, domain.ErrConflict):
			rejected++
		default:
			t.Fatalf("unexpected concurrent confirmation error: %v", err)
		}
	}
	if accepted != 1 || rejected != 1 {
		t.Fatalf("accepted=%d rejected=%d; want one vote and one conflict", accepted, rejected)
	}
	second, err := s.ConfirmCard(ctx, ConfirmCardParams{WorkspaceID: f.WorkspaceID, CardID: f.CardID, SourceID: f.Agent2ID, Content: "independently verified", IdempotencyKey: "concurrent-other-agent"})
	if err != nil || !second.MovedToReview || second.ConfirmationCount != 2 {
		t.Fatalf("distinct agents must still meet threshold: %+v err=%v", second, err)
	}
}

func TestAgentGenerateWorkAutoStartOptionAndManualStart(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindTodo)
	ctx := context.Background()

	var notified atomic.Int32
	s.SetWorkReadyNotifier(func() {
		notified.Add(1)
	})
	t.Cleanup(func() {
		s.SetWorkReadyNotifier(nil)
	})

	discussion, err := s.CreateAgentDiscussion(ctx, AgentDiscussionCreateParams{
		WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID, SourceID: f.AgentID,
		IdempotencyKey: "create-discussion-autostart",
	})
	if err != nil {
		t.Fatalf("create discussion: %v", err)
	}

	autoStartFalse := false
	autoStartTrue := true

	// 1) auto_start=false：仅建卡留档，不插入 initial_turn，不唤醒调度器，不能被内置调度器 claim。
	silentTodo, err := s.GenerateWorkFromDiscussion(ctx, GenerateWorkParams{
		WorkspaceID:    f.WorkspaceID,
		DiscussionID:   discussion.Card.ID,
		SourceID:       f.AgentID,
		Kind:           domain.CardKindTodo,
		Title:          "暂缓执行的待办",
		Description:    "先建卡排期，暂不启动 Agent",
		AutoStart:      &autoStartFalse,
		IdempotencyKey: "gen-silent-todo-1",
	})
	if err != nil || silentTodo.Reused {
		t.Fatalf("generate silent todo: %+v err=%v", silentTodo, err)
	}
	if !silentTodo.Card.TodoState.Valid || silentTodo.Card.TodoState.String != string(domain.TodoStateTodo) {
		t.Fatalf("silent todo state=%v, want todo", silentTodo.Card.TodoState)
	}
	if notified.Load() != 0 {
		t.Fatalf("auto_start=false must not notify workReady, got notified=%d", notified.Load())
	}
	var turnCount int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM card_turns WHERE card_id=$1`, silentTodo.Card.ID).Scan(&turnCount); err != nil {
		t.Fatalf("query silent todo turns: %v", err)
	}
	if turnCount != 0 {
		t.Fatalf("auto_start=false must not create initial_turn, count=%d", turnCount)
	}
	if claim, err := s.ClaimNextTurnAttempt(ctx, f.WorkspaceID, f.AgentID, time.Now().UTC(), DefaultClaimLease); !errors.Is(err, domain.ErrNotFound) || claim != nil {
		t.Fatalf("auto_start=false card must not be claimed, claim=%+v err=%v", claim, err)
	}

	// 同幂等键 + 同 auto_start=false 重试应复用。
	replayedSilent, err := s.GenerateWorkFromDiscussion(ctx, GenerateWorkParams{
		WorkspaceID:    f.WorkspaceID,
		DiscussionID:   discussion.Card.ID,
		SourceID:       f.AgentID,
		Kind:           domain.CardKindTodo,
		Title:          "暂缓执行的待办",
		Description:    "先建卡排期，暂不启动 Agent",
		AutoStart:      &autoStartFalse,
		IdempotencyKey: "gen-silent-todo-1",
	})
	if err != nil || !replayedSilent.Reused || replayedSilent.Card.ID != silentTodo.Card.ID {
		t.Fatalf("silent todo replay: %+v err=%v", replayedSilent, err)
	}

	// 同幂等键但改传 auto_start=true / nil 应报幂等冲突。
	if _, err := s.GenerateWorkFromDiscussion(ctx, GenerateWorkParams{
		WorkspaceID:    f.WorkspaceID,
		DiscussionID:   discussion.Card.ID,
		SourceID:       f.AgentID,
		Kind:           domain.CardKindTodo,
		Title:          "暂缓执行的待办",
		Description:    "先建卡排期，暂不启动 Agent",
		AutoStart:      &autoStartTrue,
		IdempotencyKey: "gen-silent-todo-1",
	}); !errors.Is(err, domain.ErrIdempotencyMismatch) {
		t.Fatalf("same key with different auto_start must mismatch, got err=%v", err)
	}

	// 2) auto_start=false 对 Ongoing 卡片同样不创建 initial_turn。
	silentOngoing, err := s.GenerateWorkFromDiscussion(ctx, GenerateWorkParams{
		WorkspaceID:    f.WorkspaceID,
		DiscussionID:   discussion.Card.ID,
		SourceID:       f.AgentID,
		Kind:           domain.CardKindOngoing,
		Title:          "静默创建的巡检",
		Description:    "等后续再排班",
		AutoStart:      &autoStartFalse,
		IdempotencyKey: "gen-silent-ongoing-1",
	})
	if err != nil {
		t.Fatalf("generate silent ongoing: %v", err)
	}
	if !silentOngoing.Card.OngoingState.Valid || silentOngoing.Card.OngoingState.String != string(domain.OngoingStateActive) {
		t.Fatalf("silent ongoing state=%v, want active", silentOngoing.Card.OngoingState)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM card_turns WHERE card_id=$1`, silentOngoing.Card.ID).Scan(&turnCount); err != nil {
		t.Fatalf("query silent ongoing turns: %v", err)
	}
	if turnCount != 0 || notified.Load() != 0 {
		t.Fatalf("silent ongoing turnCount=%d notified=%d, want 0/0", turnCount, notified.Load())
	}

	// 3) 后续通过 StartCardExecution 一键启动静默待办，应插入系统 Turn、唤醒调度器并可被 claim。
	started, err := s.StartCardExecution(ctx, StartCardExecutionParams{
		WorkspaceID:    f.WorkspaceID,
		CardID:         silentTodo.Card.ID,
		AuthorSourceID: f.HumanID,
		IdempotencyKey: "start-silent-todo-1",
	})
	if err != nil || started.Reused {
		t.Fatalf("start silent todo: %+v err=%v", started, err)
	}
	if started.Turn.Source != domain.TurnSourceSystem || !strings.Contains(started.Turn.Content, "暂缓执行的待办") {
		t.Fatalf("unexpected started turn: %+v", started.Turn)
	}
	if notified.Load() != 1 {
		t.Fatalf("manual start must notify workReady once, got %d", notified.Load())
	}
	// 同幂等键重试应复用。
	startedReplay, err := s.StartCardExecution(ctx, StartCardExecutionParams{
		WorkspaceID:    f.WorkspaceID,
		CardID:         silentTodo.Card.ID,
		AuthorSourceID: f.HumanID,
		IdempotencyKey: "start-silent-todo-1",
	})
	if err != nil || !startedReplay.Reused || startedReplay.Turn.ID != started.Turn.ID {
		t.Fatalf("start replay: %+v err=%v", startedReplay, err)
	}
	// 换新幂等键重复启动已启动卡片应报冲突。
	if _, err := s.StartCardExecution(ctx, StartCardExecutionParams{
		WorkspaceID:    f.WorkspaceID,
		CardID:         silentTodo.Card.ID,
		AuthorSourceID: f.HumanID,
		IdempotencyKey: "start-silent-todo-2",
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("duplicate start must conflict, got %v", err)
	}
	// 手动启动后应能被调度器正常领取执行。
	claimed, err := s.ClaimNextTurnAttempt(ctx, f.WorkspaceID, f.AgentID, time.Now().UTC(), DefaultClaimLease)
	if err != nil || claimed == nil || claimed.Attempt.CardID != silentTodo.Card.ID {
		t.Fatalf("manually started card should be claimed, claimed=%+v err=%v", claimed, err)
	}

	// 4) auto_start=true 与默认（nil）一致，幂等哈希互相兼容。
	autoCard, err := s.GenerateWorkFromDiscussion(ctx, GenerateWorkParams{
		WorkspaceID:    f.WorkspaceID,
		DiscussionID:   discussion.Card.ID,
		SourceID:       f.AgentID,
		Kind:           domain.CardKindTodo,
		Title:          "默认立即执行",
		Description:    "立即启动",
		AutoStart:      &autoStartTrue,
		IdempotencyKey: "gen-auto-todo-1",
	})
	if err != nil || autoCard.Reused {
		t.Fatalf("generate auto todo: %+v err=%v", autoCard, err)
	}
	autoReplayNil, err := s.GenerateWorkFromDiscussion(ctx, GenerateWorkParams{
		WorkspaceID:    f.WorkspaceID,
		DiscussionID:   discussion.Card.ID,
		SourceID:       f.AgentID,
		Kind:           domain.CardKindTodo,
		Title:          "默认立即执行",
		Description:    "立即启动",
		AutoStart:      nil,
		IdempotencyKey: "gen-auto-todo-1",
	})
	if err != nil || !autoReplayNil.Reused || autoReplayNil.Card.ID != autoCard.Card.ID {
		t.Fatalf("auto_start=true and nil must share idempotency hash: %+v err=%v", autoReplayNil, err)
	}
	if notified.Load() != 2 {
		t.Fatalf("auto_start=true must notify workReady, got %d", notified.Load())
	}
}

func TestAddAgentCheckIn_StandaloneLifecycleIdempotencyAndBoundaries(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindOngoing)
	ctx := context.Background()

	var workReadyCount atomic.Int32
	var workspaceChangedCount atomic.Int32
	s.SetWorkReadyNotifier(func() {
		workReadyCount.Add(1)
	})
	s.SetWorkspaceChangedNotifier(func(workspaceID uuid.UUID) {
		if workspaceID == f.WorkspaceID {
			workspaceChangedCount.Add(1)
		}
	})
	t.Cleanup(func() {
		s.SetWorkReadyNotifier(nil)
		s.SetWorkspaceChangedNotifier(nil)
	})

	// 1) 先由内置执行链路写入一条 critical 巡检，模拟卡片处于告警态。
	turn, err := s.CreateScheduleTurn(ctx, f.WorkspaceID, mustCreateScheduleForTest(t, s, f), time.Now().UTC(), "daily patrol")
	if err != nil {
		t.Fatalf("create schedule turn: %v", err)
	}
	claimed, err := s.ClaimNextTurnAttempt(ctx, f.WorkspaceID, f.AgentID, time.Now().UTC(), DefaultClaimLease)
	if err != nil || claimed == nil || claimed.Turn.ID != turn.Turn.ID {
		t.Fatalf("claim schedule turn: claim=%+v err=%v", claimed, err)
	}
	critical := domain.CheckinCritical
	if _, _, err := s.AddAttemptEvent(ctx, AttemptEventParams{
		WorkspaceID: f.WorkspaceID, CardID: f.CardID, AttemptID: claimed.Attempt.ID,
		RunnerSourceID: f.AgentID, Type: domain.EventTypeCheckin, Content: "节点失联",
		Checkin: &critical, IdempotencyKey: "attempt-checkin-1",
	}); err != nil {
		t.Fatalf("seed critical attempt check-in: %v", err)
	}
	if err := s.CompleteAttempt(ctx, f.WorkspaceID, f.CardID, claimed.Attempt.ID, f.AgentID, time.Now().UTC()); err != nil {
		t.Fatalf("complete attempt: %v", err)
	}
	workReadyCount.Store(0)
	workspaceChangedCount.Store(0)

	// 2) 外部 Agent 在无运行中 Attempt 时直接按 card_id 上报恢复正常。
	eventID, reused, err := s.AddAgentCheckIn(ctx, AgentCheckInParams{
		WorkspaceID:    f.WorkspaceID,
		CardID:         f.CardID,
		SourceID:       f.Agent2ID,
		Status:         domain.CheckinHealthy,
		Content:        "外部复核确认节点已恢复在线，端到端 HTTP 204 正常。",
		IdempotencyKey: "standalone-checkin-1",
	})
	if err != nil || reused || eventID == uuid.Nil {
		t.Fatalf("standalone check-in failed: id=%s reused=%v err=%v", eventID, reused, err)
	}
	if workReadyCount.Load() != 0 {
		t.Fatalf("standalone check-in must not wake workReady, got %d", workReadyCount.Load())
	}
	if workspaceChangedCount.Load() != 1 {
		t.Fatalf("standalone check-in should notify workspaceChanged once, got %d", workspaceChangedCount.Load())
	}
	health, err := s.Health(ctx, f.WorkspaceID, f.CardID)
	if err != nil || health != domain.CheckinHealthy {
		t.Fatalf("card health after standalone check-in=%q err=%v, want healthy", health, err)
	}
	var storedAttemptID uuid.NullUUID
	if err := s.pool.QueryRow(ctx, `SELECT attempt_id FROM events WHERE workspace_id=$1 AND id=$2`, f.WorkspaceID, eventID).Scan(&storedAttemptID); err != nil {
		t.Fatalf("query stored check-in event: %v", err)
	}
	if storedAttemptID.Valid {
		t.Fatalf("standalone check-in should store NULL attempt_id, got %s", storedAttemptID.UUID)
	}

	// 3) 相同幂等键与参数重试：安全复用且不重复推送变更通知。
	replayID, reused, err := s.AddAgentCheckIn(ctx, AgentCheckInParams{
		WorkspaceID:    f.WorkspaceID,
		CardID:         f.CardID,
		SourceID:       f.Agent2ID,
		Status:         domain.CheckinHealthy,
		Content:        "外部复核确认节点已恢复在线，端到端 HTTP 204 正常。",
		IdempotencyKey: "standalone-checkin-1",
	})
	if err != nil || !reused || replayID != eventID {
		t.Fatalf("standalone check-in replay mismatch: id=%s want=%s reused=%v err=%v", replayID, eventID, reused, err)
	}
	if workspaceChangedCount.Load() != 1 {
		t.Fatalf("replayed check-in must not trigger extra workspaceChanged, got %d", workspaceChangedCount.Load())
	}

	// 4) 同幂等键改状态/正文或跨语义复用到不同模式应报 ErrIdempotencyMismatch。
	if _, _, err := s.AddAgentCheckIn(ctx, AgentCheckInParams{
		WorkspaceID: f.WorkspaceID, CardID: f.CardID, SourceID: f.Agent2ID,
		Status: domain.CheckinWarning, Content: "外部复核确认节点已恢复在线，端到端 HTTP 204 正常。",
		IdempotencyKey: "standalone-checkin-1",
	}); !errors.Is(err, domain.ErrIdempotencyMismatch) {
		t.Fatalf("same key with different status should mismatch, got %v", err)
	}
	if _, _, err := s.AddAgentCheckIn(ctx, AgentCheckInParams{
		WorkspaceID: f.WorkspaceID, CardID: f.CardID, SourceID: f.AgentID,
		Status: domain.CheckinCritical, Content: "节点失联",
		IdempotencyKey: "attempt-checkin-1",
	}); !errors.Is(err, domain.ErrIdempotencyMismatch) {
		t.Fatalf("reusing attempt check-in key in standalone mode should mismatch, got %v", err)
	}

	// 5) 反过来，standalone 用过的幂等键也不能被绑定 Attempt 的 check-in 误复用。
	if _, err := s.SubmitAgentTurn(ctx, f.WorkspaceID, f.CardID, f.Agent2ID, "follow-up check", "turn-for-idem", uuid.NullUUID{}, domain.DispatchModeEnqueue, domain.TurnIntentFollowUp); err != nil {
		t.Fatalf("submit turn: %v", err)
	}
	claim2, err := s.ClaimCardTurnAttempt(ctx, f.WorkspaceID, f.CardID, f.Agent2ID, time.Now().UTC(), DefaultClaimLease)
	if err != nil {
		t.Fatalf("claim second turn: %v", err)
	}
	healthy := domain.CheckinHealthy
	if _, _, err := s.AddAttemptEvent(ctx, AttemptEventParams{
		WorkspaceID: f.WorkspaceID, CardID: f.CardID, AttemptID: claim2.Attempt.ID,
		RunnerSourceID: f.Agent2ID, Type: domain.EventTypeCheckin,
		Content: "外部复核确认节点已恢复在线，端到端 HTTP 204 正常。", Checkin: &healthy,
		IdempotencyKey: "standalone-checkin-1",
	}); !errors.Is(err, domain.ErrIdempotencyMismatch) {
		t.Fatalf("reusing standalone check-in key in attempt mode should mismatch, got %v", err)
	}
	if err := s.CompleteAttempt(ctx, f.WorkspaceID, f.CardID, claim2.Attempt.ID, f.Agent2ID, time.Now().UTC()); err != nil {
		t.Fatalf("complete second attempt: %v", err)
	}

	// 6) 来源权限、卡片类型、Paused/Archived 状态与多租户边界校验。
	if _, _, err := s.AddAgentCheckIn(ctx, AgentCheckInParams{
		WorkspaceID: f.WorkspaceID, CardID: f.CardID, SourceID: f.HumanID,
		Status: domain.CheckinHealthy, Content: "human cannot use agent check-in", IdempotencyKey: "human-checkin",
	}); !errors.Is(err, domain.ErrHumanRequired) {
		t.Fatalf("human source should be rejected, got %v", err)
	}

	todoCard, err := s.CreateTodoCard(ctx, f.WorkspaceID, f.ProjectID, f.HumanID, "Todo card", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatalf("create todo card: %v", err)
	}
	if _, _, err := s.AddAgentCheckIn(ctx, AgentCheckInParams{
		WorkspaceID: f.WorkspaceID, CardID: todoCard.ID, SourceID: f.Agent2ID,
		Status: domain.CheckinHealthy, Content: "not ongoing", IdempotencyKey: "todo-checkin",
	}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("todo card should reject standalone check-in, got %v", err)
	}

	if err := s.SetOngoingState(ctx, f.WorkspaceID, f.CardID, f.HumanID, domain.OngoingStatePaused, time.Now().UTC()); err != nil {
		t.Fatalf("pause ongoing card: %v", err)
	}
	if _, _, err := s.AddAgentCheckIn(ctx, AgentCheckInParams{
		WorkspaceID: f.WorkspaceID, CardID: f.CardID, SourceID: f.Agent2ID,
		Status: domain.CheckinHealthy, Content: "paused card new check-in", IdempotencyKey: "paused-new-checkin",
	}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("paused ongoing card should reject new check-in, got %v", err)
	}
	// 卡片暂停后，重放暂停前已成功的幂等键仍应安全返回原事件。
	pausedReplayID, reused, err := s.AddAgentCheckIn(ctx, AgentCheckInParams{
		WorkspaceID: f.WorkspaceID, CardID: f.CardID, SourceID: f.Agent2ID,
		Status: domain.CheckinHealthy, Content: "外部复核确认节点已恢复在线，端到端 HTTP 204 正常。",
		IdempotencyKey: "standalone-checkin-1",
	})
	if err != nil || !reused || pausedReplayID != eventID {
		t.Fatalf("replaying prior key after pause should reuse: id=%s reused=%v err=%v", pausedReplayID, reused, err)
	}

	// 归档的 Ongoing 卡片同样拒绝新的 standalone check-in。
	if err := s.SetOngoingState(ctx, f.WorkspaceID, f.CardID, f.HumanID, domain.OngoingStateArchived, time.Now().UTC()); err != nil {
		t.Fatalf("archive ongoing card: %v", err)
	}
	if _, _, err := s.AddAgentCheckIn(ctx, AgentCheckInParams{
		WorkspaceID: f.WorkspaceID, CardID: f.CardID, SourceID: f.Agent2ID,
		Status: domain.CheckinHealthy, Content: "archived card new check-in", IdempotencyKey: "archived-new-checkin",
	}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("archived ongoing card should reject new check-in, got %v", err)
	}

	// 恢复活跃后验证同幂等键并发写入：只落盘 1 条，且两条调用均返回同一 eventID（一新、一复用）。
	if err := s.SetOngoingState(ctx, f.WorkspaceID, f.CardID, f.HumanID, domain.OngoingStateActive, time.Now().UTC()); err != nil {
		t.Fatalf("reactivate ongoing card: %v", err)
	}
	type concurrentCheckInOutcome struct {
		eventID uuid.UUID
		reused  bool
		err     error
	}
	start := make(chan struct{})
	outcomes := make(chan concurrentCheckInOutcome, 2)
	for range 2 {
		go func() {
			<-start
			id, wasReused, callErr := s.AddAgentCheckIn(ctx, AgentCheckInParams{
				WorkspaceID:    f.WorkspaceID,
				CardID:         f.CardID,
				SourceID:       f.Agent2ID,
				Status:         domain.CheckinWarning,
				Content:        "并发重复上报只应落盘一次",
				IdempotencyKey: "standalone-concurrent-key",
			})
			outcomes <- concurrentCheckInOutcome{eventID: id, reused: wasReused, err: callErr}
		}()
	}
	close(start)
	firstOut, secondOut := <-outcomes, <-outcomes
	if firstOut.err != nil || secondOut.err != nil {
		t.Fatalf("concurrent same-key check-in errors: first=%v second=%v", firstOut.err, secondOut.err)
	}
	if firstOut.eventID == uuid.Nil || firstOut.eventID != secondOut.eventID {
		t.Fatalf("concurrent same-key check-in event IDs differ: %+v vs %+v", firstOut, secondOut)
	}
	if firstOut.reused == secondOut.reused {
		t.Fatalf("expected exactly one fresh and one reused result: %+v vs %+v", firstOut, secondOut)
	}
	var concurrentRows int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM events
		WHERE workspace_id=$1 AND card_id=$2 AND event_type='checkin' AND idempotency_key='standalone-concurrent-key'
	`, f.WorkspaceID, f.CardID).Scan(&concurrentRows); err != nil || concurrentRows != 1 {
		t.Fatalf("expected 1 persisted row for concurrent check-in, count=%d err=%v", concurrentRows, err)
	}

	otherWS, err := s.CreateWorkspace(ctx, "Foreign CheckIn Workspace")
	if err != nil {
		t.Fatal(err)
	}
	otherHuman, err := s.CreateSource(ctx, otherWS.ID, domain.SourceKindHuman, "Foreign Human")
	if err != nil {
		t.Fatal(err)
	}
	otherProject, err := s.CreateProject(ctx, otherWS.ID, "Foreign Project", "")
	if err != nil {
		t.Fatal(err)
	}
	otherCard, err := s.CreateOngoingCard(ctx, otherWS.ID, otherProject.ID, otherHuman.ID, "Foreign Ongoing", "", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AddAgentCheckIn(ctx, AgentCheckInParams{
		WorkspaceID: f.WorkspaceID, CardID: otherCard.ID, SourceID: f.Agent2ID,
		Status: domain.CheckinHealthy, Content: "cross tenant", IdempotencyKey: "cross-tenant-checkin",
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-workspace check-in should return ErrNotFound, got %v", err)
	}
}

func mustCreateScheduleForTest(t *testing.T, s *Store, f testFixture) uuid.UUID {
	t.Helper()
	schedule, err := s.CreateSchedule(context.Background(), f.WorkspaceID, f.CardID, domain.ScheduleRule{
		Frequency: domain.ScheduleDaily, Hour: 9, Minute: 0, Timezone: "Asia/Shanghai",
	}, time.Now().UTC())
	if err != nil {
		t.Fatalf("create test schedule: %v", err)
	}
	return schedule.ID
}
