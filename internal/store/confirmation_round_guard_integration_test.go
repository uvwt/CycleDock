package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
)

// 验收轮次保护回归用例：追加工作要求和提交验收在任意到达顺序下都必须一致，
// 只有处理过最新追加要求的执行轮次才能重新核实并提验。

func guardSetup(t *testing.T, s *Store, requiredConfirmations int32) (testFixture, uuid.UUID, uuid.UUID) {
	t.Helper()
	f := newFixture(t, s, domain.CardKindTodo)
	ctx := context.Background()
	discussion, err := s.CreateAgentDiscussion(ctx, AgentDiscussionCreateParams{
		WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID, SourceID: f.AgentID,
		IdempotencyKey: "guard-discussion-" + uuid.NewString(),
	})
	if err != nil {
		t.Fatalf("create discussion: %v", err)
	}
	card, err := s.CreateTodoCard(
		ctx, f.WorkspaceID, f.ProjectID, f.HumanID,
		"验收轮次保护", "", uuid.NullUUID{UUID: discussion.Card.ID, Valid: true},
		requiredConfirmations,
	)
	if err != nil {
		t.Fatalf("create todo: %v", err)
	}
	if err := s.MoveTodo(ctx, f.WorkspaceID, card.ID, f.AgentID, domain.TodoStateWorking); err != nil {
		t.Fatalf("move working: %v", err)
	}
	if _, err := s.SaveAgentSettings(ctx, f.WorkspaceID, testAgentSettings("http://127.0.0.1:1/v1", "test-model", "")); err != nil {
		t.Fatalf("save agent settings: %v", err)
	}
	f.CardID = card.ID
	return f, card.ID, discussion.Card.ID
}

func guardHumanTurn(t *testing.T, s *Store, f testFixture, cardID uuid.UUID, content, key string) {
	t.Helper()
	if _, err := s.CreateHumanTurn(
		context.Background(), f.WorkspaceID, cardID, f.HumanID, content, key, domain.DispatchModeEnqueue,
	); err != nil {
		t.Fatalf("create human turn %q: %v", key, err)
	}
}

func guardAppend(t *testing.T, s *Store, f testFixture, cardID, discussionID uuid.UUID, content, key string) SubmitAgentTurnResult {
	t.Helper()
	result, err := s.SubmitAgentTurn(
		context.Background(), f.WorkspaceID, cardID, f.AgentID, content, key,
		uuid.NullUUID{UUID: discussionID, Valid: true}, domain.DispatchModeEnqueue, domain.TurnIntentAppendWork,
	)
	if err != nil {
		t.Fatalf("append work %q: %v", key, err)
	}
	return result
}

func guardFollowUp(t *testing.T, s *Store, f testFixture, cardID, discussionID uuid.UUID, content, key string) SubmitAgentTurnResult {
	t.Helper()
	result, err := s.SubmitAgentTurn(
		context.Background(), f.WorkspaceID, cardID, f.AgentID, content, key,
		uuid.NullUUID{UUID: discussionID, Valid: true}, domain.DispatchModeEnqueue, domain.TurnIntentFollowUp,
	)
	if err != nil {
		t.Fatalf("follow up %q: %v", key, err)
	}
	return result
}

// guardClaimForCard 领取指定卡片上的下一个执行；其它卡片（例如讨论卡上的监督回调）顺带收尾掉，
// 让后续领取稳定落在这张待办卡上。
func guardClaimForCard(t *testing.T, s *Store, f testFixture, cardID uuid.UUID, now time.Time) *AttemptClaim {
	t.Helper()
	ctx := context.Background()
	for i := range 6 {
		claim, err := s.ClaimNextBuiltInAttempt(ctx, 4, now.Add(time.Duration(i)*time.Minute), time.Minute)
		if err != nil {
			t.Fatalf("claim attempt: %v", err)
		}
		if claim.Attempt.CardID == cardID {
			return claim
		}
		if err := s.CompleteAttempt(ctx, claim.Attempt.WorkspaceID, claim.Attempt.CardID,
			claim.Attempt.ID, claim.Attempt.RunnerSourceID, now); err != nil {
			t.Fatalf("complete unrelated attempt: %v", err)
		}
	}
	t.Fatalf("no attempt claimed for card %s", cardID)
	return nil
}

func guardFinish(t *testing.T, s *Store, claim *AttemptClaim, now time.Time) {
	t.Helper()
	if err := s.CompleteAttempt(context.Background(), claim.Attempt.WorkspaceID, claim.Attempt.CardID,
		claim.Attempt.ID, claim.Attempt.RunnerSourceID, now); err != nil {
		t.Fatalf("complete attempt: %v", err)
	}
}

func guardConfirm(t *testing.T, s *Store, f testFixture, cardID uuid.UUID, attemptID uuid.NullUUID, key string) ConfirmResult {
	t.Helper()
	result, err := s.ConfirmCard(context.Background(), ConfirmCardParams{
		WorkspaceID: f.WorkspaceID, CardID: cardID, SourceID: f.AgentID,
		AttemptID: attemptID, Content: "verified", IdempotencyKey: key,
	})
	if err != nil {
		t.Fatalf("confirm %q: %v", key, err)
	}
	return result
}

func guardCardState(t *testing.T, s *Store, f testFixture, cardID uuid.UUID) (int64, domain.TodoState) {
	t.Helper()
	card, err := s.GetCard(context.Background(), f.WorkspaceID, cardID)
	if err != nil {
		t.Fatalf("get card: %v", err)
	}
	return card.ConfirmationRound, domain.TodoState(card.TodoState.String)
}

func guardConfirmEvents(t *testing.T, s *Store, f testFixture, cardID uuid.UUID, round int64) int {
	t.Helper()
	var count int
	if err := s.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM events
		WHERE workspace_id=$1 AND card_id=$2 AND event_type='confirm' AND confirmation_round=$3
	`, f.WorkspaceID, cardID, round).Scan(&count); err != nil {
		t.Fatalf("count confirm events: %v", err)
	}
	return count
}

func guardStatusEvents(t *testing.T, s *Store, f testFixture, cardID uuid.UUID, content string) int {
	t.Helper()
	var count int
	if err := s.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM events
		WHERE workspace_id=$1 AND card_id=$2 AND event_type='status_change' AND content=$3
	`, f.WorkspaceID, cardID, content).Scan(&count); err != nil {
		t.Fatalf("count status events: %v", err)
	}
	return count
}

func guardSupervisorKeys(t *testing.T, s *Store, cardID uuid.UUID) []string {
	t.Helper()
	rows, err := s.pool.Query(context.Background(), `
		SELECT idempotency_key FROM card_turns
		WHERE card_id=$1 AND idempotency_key LIKE 'supervisor-callback:%'
		ORDER BY sequence
	`, cardID)
	if err != nil {
		t.Fatalf("list supervisor callback turns: %v", err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatalf("scan supervisor key: %v", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate supervisor keys: %v", err)
	}
	return keys
}

func TestAppendWorkBeforeReviewBlocksStaleAttemptConfirmation(t *testing.T) {
	s := requireIntegration(t)
	f, cardID, discussionID := guardSetup(t, s, 1)
	now := time.Date(2026, 11, 2, 3, 0, 0, 0, time.UTC)

	guardHumanTurn(t, s, f, cardID, "先只做灰色巡检标签", "guard-turn-a")
	stale := guardClaimForCard(t, s, f, cardID, now)
	if _, state := guardCardState(t, s, f, cardID); state != domain.TodoStateWorking {
		t.Fatalf("state before append=%s", state)
	}

	guardAppend(t, s, f, cardID, discussionID, "追加：绿色运行标识优先级", "guard-append-1")
	round, state := guardCardState(t, s, f, cardID)
	if round != 2 || state != domain.TodoStateWorking {
		t.Fatalf("after append round=%d state=%s, want 2/working", round, state)
	}

	blocked := guardConfirm(t, s, f, cardID, uuid.NullUUID{UUID: stale.Attempt.ID, Valid: true}, "guard-confirm-stale")
	if !blocked.Blocked || blocked.BlockedReason != domain.ConfirmationBlockedAppendWork || blocked.MovedToReview {
		t.Fatalf("stale confirm=%+v, want blocked", blocked)
	}
	if count := guardConfirmEvents(t, s, f, cardID, round); count != 0 {
		t.Fatalf("blocked confirm wrote %d confirm events", count)
	}
	if round, state := guardCardState(t, s, f, cardID); round != 2 || state != domain.TodoStateWorking {
		t.Fatalf("after blocked confirm round=%d state=%s", round, state)
	}

	guardFinish(t, s, stale, now.Add(30*time.Second))
	fresh := guardClaimForCard(t, s, f, cardID, now.Add(time.Minute))
	if fresh.Turn.ID == stale.Turn.ID {
		t.Fatalf("fresh claim still on stale turn %s", fresh.Turn.ID)
	}
	moved := guardConfirm(t, s, f, cardID, uuid.NullUUID{UUID: fresh.Attempt.ID, Valid: true}, "guard-confirm-round-2")
	if !moved.MovedToReview || moved.Blocked || moved.ConfirmationCount != 1 {
		t.Fatalf("fresh confirm=%+v, want review with one confirmation", moved)
	}
	if round, state := guardCardState(t, s, f, cardID); round != 2 || state != domain.TodoStateReview {
		t.Fatalf("after fresh confirm round=%d state=%s", round, state)
	}
	keys := guardSupervisorKeys(t, s, discussionID)
	if len(keys) != 1 || keys[0] != SupervisorReviewCallbackKey(cardID, 2) {
		t.Fatalf("supervisor callbacks=%v, want single round 2 callback", keys)
	}
	content := supervisorTurnContent(t, s, discussionID)
	if !strings.Contains(content, "outcome=review") || !strings.Contains(content, cardID.String()) {
		t.Fatalf("supervisor callback content=%q", content)
	}
}

func TestAppendWorkInReviewReopensRoundAndNotifiesLatestOnly(t *testing.T) {
	s := requireIntegration(t)
	f, cardID, discussionID := guardSetup(t, s, 1)
	now := time.Date(2026, 11, 2, 3, 30, 0, 0, time.UTC)

	guardHumanTurn(t, s, f, cardID, "先完成灰色巡检标签", "guard-turn-a")
	first := guardClaimForCard(t, s, f, cardID, now)
	confirmed := guardConfirm(t, s, f, cardID, uuid.NullUUID{UUID: first.Attempt.ID, Valid: true}, "guard-confirm-r1")
	if !confirmed.MovedToReview {
		t.Fatalf("first confirm=%+v, want review", confirmed)
	}
	if keys := guardSupervisorKeys(t, s, discussionID); len(keys) != 1 || keys[0] != SupervisorReviewCallbackKey(cardID, 1) {
		t.Fatalf("first supervisor callbacks=%v", keys)
	}

	guardAppend(t, s, f, cardID, discussionID, "追加：绿色运行标识优先级", "guard-append-in-review")
	round, state := guardCardState(t, s, f, cardID)
	if round != 2 || state != domain.TodoStateWorking {
		t.Fatalf("review reopen round=%d state=%s, want 2/working", round, state)
	}
	if count := guardStatusEvents(t, s, f, cardID, "review -> working"); count != 1 {
		t.Fatalf("review->working status events=%d, want 1", count)
	}

	replay, err := s.ConfirmCard(context.Background(), ConfirmCardParams{
		WorkspaceID: f.WorkspaceID, CardID: cardID, SourceID: f.AgentID,
		AttemptID: uuid.NullUUID{UUID: first.Attempt.ID, Valid: true},
		Content:   "verified", IdempotencyKey: "guard-confirm-r1",
	})
	if err != nil || !replay.Reused || replay.MovedToReview {
		t.Fatalf("old confirm replay=%+v err=%v, want reused without review", replay, err)
	}
	if replay.ConfirmationCount != 0 {
		t.Fatalf("replay reported %d confirmations in new round", replay.ConfirmationCount)
	}

	stale := guardConfirm(t, s, f, cardID, uuid.NullUUID{UUID: first.Attempt.ID, Valid: true}, "guard-confirm-r2-stale")
	if !stale.Blocked || stale.MovedToReview {
		t.Fatalf("stale round 1 execution confirm=%+v", stale)
	}

	guardFinish(t, s, first, now.Add(time.Minute))
	second := guardClaimForCard(t, s, f, cardID, now.Add(2*time.Minute))
	finalConfirm := guardConfirm(t, s, f, cardID, uuid.NullUUID{UUID: second.Attempt.ID, Valid: true}, "guard-confirm-r2")
	if !finalConfirm.MovedToReview || finalConfirm.ConfirmationCount != 1 {
		t.Fatalf("round 2 confirm=%+v", finalConfirm)
	}
	keys := guardSupervisorKeys(t, s, discussionID)
	if len(keys) != 2 || keys[1] != SupervisorReviewCallbackKey(cardID, 2) || keys[0] == keys[1] {
		t.Fatalf("supervisor callbacks=%v, want round 1 then round 2", keys)
	}

	again, err := s.ConfirmCard(context.Background(), ConfirmCardParams{
		WorkspaceID: f.WorkspaceID, CardID: cardID, SourceID: f.AgentID,
		AttemptID: uuid.NullUUID{UUID: second.Attempt.ID, Valid: true},
		Content:   "verified", IdempotencyKey: "guard-confirm-r2",
	})
	if err != nil || !again.Reused {
		t.Fatalf("round 2 replay=%+v err=%v", again, err)
	}
	if count := supervisorTurnCount(t, s, discussionID); count != 2 {
		t.Fatalf("replay produced extra supervisor callback, count=%d", count)
	}
}

func TestMultipleQueuedAppendWorkOnlyLatestRoundConfirms(t *testing.T) {
	s := requireIntegration(t)
	f, cardID, discussionID := guardSetup(t, s, 1)
	now := time.Date(2026, 11, 2, 4, 0, 0, 0, time.UTC)

	guardHumanTurn(t, s, f, cardID, "先完成灰色巡检标签", "guard-turn-a")
	first := guardClaimForCard(t, s, f, cardID, now)
	guardAppend(t, s, f, cardID, discussionID, "追加：绿色运行标识优先级", "guard-append-1")
	guardAppend(t, s, f, cardID, discussionID, "追加：同时补窄屏校验", "guard-append-2")
	round, state := guardCardState(t, s, f, cardID)
	if round != 3 || state != domain.TodoStateWorking {
		t.Fatalf("two appends round=%d state=%s, want 3/working", round, state)
	}

	if blocked := guardConfirm(t, s, f, cardID, uuid.NullUUID{UUID: first.Attempt.ID, Valid: true}, "guard-confirm-early"); !blocked.Blocked {
		t.Fatalf("earliest execution confirmed its stale round: %+v", blocked)
	}
	guardFinish(t, s, first, now.Add(30*time.Second))

	middle := guardClaimForCard(t, s, f, cardID, now.Add(time.Minute))
	if blocked := guardConfirm(t, s, f, cardID, uuid.NullUUID{UUID: middle.Attempt.ID, Valid: true}, "guard-confirm-middle"); !blocked.Blocked {
		t.Fatalf("middle execution confirmed while a newer append was queued: %+v", blocked)
	}
	guardFinish(t, s, middle, now.Add(90*time.Second))

	latest := guardClaimForCard(t, s, f, cardID, now.Add(2*time.Minute))
	finalConfirm := guardConfirm(t, s, f, cardID, uuid.NullUUID{UUID: latest.Attempt.ID, Valid: true}, "guard-confirm-latest")
	if !finalConfirm.MovedToReview {
		t.Fatalf("latest execution confirm=%+v, want review", finalConfirm)
	}
	if round, state := guardCardState(t, s, f, cardID); round != 3 || state != domain.TodoStateReview {
		t.Fatalf("final round=%d state=%s", round, state)
	}
	keys := guardSupervisorKeys(t, s, discussionID)
	if len(keys) != 1 || keys[0] != SupervisorReviewCallbackKey(cardID, 3) {
		t.Fatalf("supervisor callbacks=%v, want a single round 3 callback", keys)
	}
}

func TestFollowUpMessageKeepsRoundAndAllowsConfirmation(t *testing.T) {
	s := requireIntegration(t)
	f, cardID, discussionID := guardSetup(t, s, 1)
	now := time.Date(2026, 11, 2, 5, 0, 0, 0, time.UTC)

	guardHumanTurn(t, s, f, cardID, "完成巡检标签", "guard-turn-a")
	first := guardClaimForCard(t, s, f, cardID, now)
	guardFollowUp(t, s, f, cardID, discussionID, "进度怎么样了？", "guard-follow-up")
	if round, state := guardCardState(t, s, f, cardID); round != 1 || state != domain.TodoStateWorking {
		t.Fatalf("follow up changed round/state: round=%d state=%s", round, state)
	}
	if count := guardStatusEvents(t, s, f, cardID, "review -> working"); count != 0 {
		t.Fatalf("follow up wrote %d status events", count)
	}
	confirmed := guardConfirm(t, s, f, cardID, uuid.NullUUID{UUID: first.Attempt.ID, Valid: true}, "guard-confirm-after-follow-up")
	if !confirmed.MovedToReview || confirmed.Blocked {
		t.Fatalf("confirm after follow up=%+v", confirmed)
	}
}

func TestAppendWorkStartsFreshThreshold(t *testing.T) {
	s := requireIntegration(t)
	f, cardID, discussionID := guardSetup(t, s, 2)
	now := time.Date(2026, 11, 2, 5, 30, 0, 0, time.UTC)

	guardHumanTurn(t, s, f, cardID, "第一轮工作", "guard-turn-a")
	first := guardClaimForCard(t, s, f, cardID, now)
	firstConfirm := guardConfirm(t, s, f, cardID, uuid.NullUUID{UUID: first.Attempt.ID, Valid: true}, "guard-confirm-r1")
	if firstConfirm.MovedToReview || firstConfirm.ConfirmationCount != 1 {
		t.Fatalf("threshold 2 moved too early: %+v", firstConfirm)
	}

	guardAppend(t, s, f, cardID, discussionID, "追加：绿色运行标识优先级", "guard-append-threshold")
	round, _ := guardCardState(t, s, f, cardID)
	if round != 2 {
		t.Fatalf("append round=%d, want 2", round)
	}
	if count := guardConfirmEvents(t, s, f, cardID, round); count != 0 {
		t.Fatalf("new round inherited %d confirmations", count)
	}

	guardFinish(t, s, first, now.Add(time.Minute))
	second := guardClaimForCard(t, s, f, cardID, now.Add(2*time.Minute))
	secondConfirm := guardConfirm(t, s, f, cardID, uuid.NullUUID{UUID: second.Attempt.ID, Valid: true}, "guard-confirm-r2")
	if secondConfirm.MovedToReview || secondConfirm.ConfirmationCount != 1 {
		t.Fatalf("new round counted stale confirmations: %+v", secondConfirm)
	}
}

func TestAppendWorkDuplicateMessageKeepsSingleRound(t *testing.T) {
	s := requireIntegration(t)
	f, cardID, discussionID := guardSetup(t, s, 1)

	guardAppend(t, s, f, cardID, discussionID, "追加：绿色运行标识优先级", "guard-append-dup")
	if round, _ := guardCardState(t, s, f, cardID); round != 2 {
		t.Fatalf("round after first append=%d, want 2", round)
	}
	replay := guardAppend(t, s, f, cardID, discussionID, "追加：绿色运行标识优先级", "guard-append-dup")
	if !replay.Reused {
		t.Fatalf("duplicate append not reused: %+v", replay)
	}
	if round, _ := guardCardState(t, s, f, cardID); round != 2 {
		t.Fatalf("duplicate append advanced round to %d", round)
	}
	var turnCount int
	if err := s.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM card_turns WHERE card_id=$1 AND message_intent='append_work'
	`, cardID).Scan(&turnCount); err != nil {
		t.Fatalf("count append turns: %v", err)
	}
	if turnCount != 1 {
		t.Fatalf("append turns=%d, want 1", turnCount)
	}

	_, err := s.SubmitAgentTurn(
		context.Background(), f.WorkspaceID, cardID, f.AgentID, "追加：换一条内容", "guard-append-dup",
		uuid.NullUUID{UUID: discussionID, Valid: true}, domain.DispatchModeEnqueue, domain.TurnIntentAppendWork,
	)
	if !errors.Is(err, domain.ErrIdempotencyMismatch) {
		t.Fatalf("mutated duplicate append err=%v, want idempotency mismatch", err)
	}
	if round, _ := guardCardState(t, s, f, cardID); round != 2 {
		t.Fatalf("mismatched duplicate advanced round to %d", round)
	}
}

func TestAppendWorkFailureRollsBackRoundAndState(t *testing.T) {
	s := requireIntegration(t)
	f, cardID, discussionID := guardSetup(t, s, 1)
	now := time.Date(2026, 11, 2, 6, 0, 0, 0, time.UTC)

	guardHumanTurn(t, s, f, cardID, "第一轮工作", "guard-turn-a")
	first := guardClaimForCard(t, s, f, cardID, now)
	confirmed := guardConfirm(t, s, f, cardID, uuid.NullUUID{UUID: first.Attempt.ID, Valid: true}, "guard-confirm-r1")
	if !confirmed.MovedToReview {
		t.Fatalf("first confirm=%+v", confirmed)
	}
	roundBefore, stateBefore := guardCardState(t, s, f, cardID)

	// 复用讨论卡上监督回调 Turn 的幂等键，让入队事务在“已经退回 Working、轮次已加一”之后
	// 在写 Turn 时撞上唯一约束，用来验证整笔事务回滚、不留半状态。
	collideKey := SupervisorReviewCallbackKey(cardID, roundBefore)
	_, err := s.SubmitAgentTurn(
		context.Background(), f.WorkspaceID, cardID, f.AgentID, "追加：绿色运行标识优先级", collideKey,
		uuid.NullUUID{UUID: discussionID, Valid: true}, domain.DispatchModeEnqueue, domain.TurnIntentAppendWork,
	)
	if err == nil {
		t.Fatalf("append with colliding idempotency key unexpectedly succeeded")
	}
	roundAfter, stateAfter := guardCardState(t, s, f, cardID)
	if roundAfter != roundBefore || stateAfter != stateBefore {
		t.Fatalf("failed append left half state: round %d->%d state %s->%s",
			roundBefore, roundAfter, stateBefore, stateAfter)
	}
	if count := guardStatusEvents(t, s, f, cardID, "review -> working"); count != 0 {
		t.Fatalf("failed append left %d review->working events", count)
	}
	var commentEvents int
	if err := s.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM events
		WHERE workspace_id=$1 AND card_id=$2 AND event_type='comment' AND idempotency_key=$3
	`, f.WorkspaceID, cardID, collideKey).Scan(&commentEvents); err != nil {
		t.Fatalf("count comment events: %v", err)
	}
	if commentEvents != 0 {
		t.Fatalf("failed append left %d comment events", commentEvents)
	}
}

func TestAppendWorkAndConfirmationAreSerialized(t *testing.T) {
	s := requireIntegration(t)
	f, cardID, discussionID := guardSetup(t, s, 1)
	now := time.Date(2026, 11, 2, 6, 30, 0, 0, time.UTC)

	guardHumanTurn(t, s, f, cardID, "第一轮工作", "guard-turn-a")
	first := guardClaimForCard(t, s, f, cardID, now)

	start := make(chan struct{})
	type confirmOutcome struct {
		result ConfirmResult
		err    error
	}
	confirmCh := make(chan confirmOutcome, 1)
	appendCh := make(chan error, 1)
	go func() {
		<-start
		result, err := s.ConfirmCard(context.Background(), ConfirmCardParams{
			WorkspaceID: f.WorkspaceID, CardID: cardID, SourceID: f.AgentID,
			AttemptID: uuid.NullUUID{UUID: first.Attempt.ID, Valid: true},
			Content:   "verified", IdempotencyKey: "guard-race-confirm",
		})
		confirmCh <- confirmOutcome{result: result, err: err}
	}()
	go func() {
		<-start
		_, err := s.SubmitAgentTurn(
			context.Background(), f.WorkspaceID, cardID, f.AgentID, "追加：绿色运行标识优先级", "guard-race-append",
			uuid.NullUUID{UUID: discussionID, Valid: true}, domain.DispatchModeEnqueue, domain.TurnIntentAppendWork,
		)
		appendCh <- err
	}()
	close(start)
	confirmOutcomeValue := <-confirmCh
	appendErr := <-appendCh
	if appendErr != nil {
		t.Fatalf("concurrent append failed: %v", appendErr)
	}
	if confirmOutcomeValue.err != nil {
		t.Fatalf("concurrent confirm failed: %v", confirmOutcomeValue.err)
	}

	round, state := guardCardState(t, s, f, cardID)
	if round != 2 || state != domain.TodoStateWorking {
		t.Fatalf("after race round=%d state=%s, want 2/working", round, state)
	}
	if count := guardConfirmEvents(t, s, f, cardID, 2); count != 0 {
		t.Fatalf("race counted %d confirmations into the new round", count)
	}
	if !confirmOutcomeValue.result.Blocked && !confirmOutcomeValue.result.MovedToReview {
		t.Fatalf("concurrent confirm result=%+v, want blocked or review", confirmOutcomeValue.result)
	}
	if confirmOutcomeValue.result.MovedToReview && confirmOutcomeValue.result.ConfirmationCount != 1 {
		t.Fatalf("review confirm counted %d confirmations", confirmOutcomeValue.result.ConfirmationCount)
	}
}

func TestSupervisorReviewCallbackKeyDistinguishesRounds(t *testing.T) {
	cardID := uuid.New()
	first := SupervisorReviewCallbackKey(cardID, 1)
	second := SupervisorReviewCallbackKey(cardID, 2)
	if first == second {
		t.Fatalf("round keys collide: %q", first)
	}
	if !strings.HasPrefix(first, "supervisor-callback:") || !strings.HasPrefix(second, "supervisor-callback:") {
		t.Fatalf("unexpected callback keys: %q %q", first, second)
	}
	if !strings.Contains(second, "round:2") {
		t.Fatalf("round 2 key lacks marker: %q", second)
	}
}
