package store

import (
	"context"
	"encoding/base64"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/trigger"
)

// 下面这些用例描述「回执后跟进」的业务行为：
// Review 回调会自动登记一条持久跟进项，主聊天只在 reply_message 里用可选 followup 字段交代后续，
// 系统负责催办、等待超时、核实证据、转人工确认和防串线。

type followupHarness struct {
	s          *Store
	f          testFixture
	ctx        context.Context
	mainChatID uuid.UUID
}

func newFollowupHarness(t *testing.T) followupHarness {
	t.Helper()
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindTodo)
	ctx := context.Background()
	mainChat, _, err := s.EnsureMainDiscussion(ctx, f.WorkspaceID, f.ProjectID, f.HumanID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MoveTodo(ctx, f.WorkspaceID, f.CardID, f.AgentID, domain.TodoStateWorking); err != nil {
		t.Fatal(err)
	}
	return followupHarness{s: s, f: f, ctx: ctx, mainChatID: mainChat.ID}
}

// confirmReview 让子任务进入 Review，触发主聊天 Review 回调。
func (h followupHarness) confirmReview(t *testing.T, idempotencyKey string) {
	t.Helper()
	moved, err := h.s.ConfirmCard(h.ctx, ConfirmCardParams{
		WorkspaceID: h.f.WorkspaceID, CardID: h.f.CardID, SourceID: h.f.AgentID,
		Content: "verified", IdempotencyKey: idempotencyKey,
	})
	if err != nil || !moved.MovedToReview {
		t.Fatalf("confirm review=%+v err=%v", moved, err)
	}
}

// startMainChatAttempt 认领主聊天队列里的下一条 Turn（Review 回调或系统跟催）。
func (h followupHarness) startMainChatAttempt(t *testing.T, now time.Time) AttemptClaim {
	t.Helper()
	claim, err := h.s.ClaimNextTurnAttempt(h.ctx, h.f.WorkspaceID, h.f.AgentID, now, time.Minute)
	if err != nil {
		t.Fatalf("claim attempt: %v", err)
	}
	return *claim
}

func (h followupHarness) publishReply(t *testing.T, claim AttemptClaim, idempotencyKey string, message ReplyMessage) {
	t.Helper()
	if _, _, err := h.s.PublishReply(h.ctx, PublishReplyParams{
		WorkspaceID: h.f.WorkspaceID, CardID: h.mainChatID,
		AttemptID: claim.Attempt.ID, RunnerSourceID: claim.Attempt.RunnerSourceID,
		Message: message, IdempotencyKey: idempotencyKey,
	}); err != nil {
		t.Fatalf("publish reply: %v", err)
	}
}

func (h followupHarness) completeAttempt(t *testing.T, claim AttemptClaim, now time.Time) {
	t.Helper()
	if err := h.s.CompleteAttempt(h.ctx, h.f.WorkspaceID, h.mainChatID, claim.Attempt.ID, claim.Attempt.RunnerSourceID, now); err != nil {
		t.Fatalf("complete attempt: %v", err)
	}
}

func (h followupHarness) listFollowups(t *testing.T) []CardFollowup {
	t.Helper()
	items, err := h.s.ListCardFollowups(h.ctx, h.f.WorkspaceID, h.f.CardID)
	if err != nil {
		t.Fatalf("list followups: %v", err)
	}
	return items
}

func followupTurns(t *testing.T, s *Store, mainChatID uuid.UUID) []string {
	t.Helper()
	rows, err := s.pool.Query(context.Background(), `
		SELECT idempotency_key FROM card_turns
		WHERE card_id=$1 AND idempotency_key LIKE 'card-followup:%'
		ORDER BY sequence ASC
	`, mainChatID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return keys
}

func TestFollowupReviewCallbackRegistersOpenItem(t *testing.T) {
	h := newFollowupHarness(t)
	h.confirmReview(t, "followup-open-review")

	items := h.listFollowups(t)
	if len(items) != 1 {
		t.Fatalf("followups=%d, want 1", len(items))
	}
	item := items[0]
	if item.Status != followupStatusOpen || item.ConfirmationRound != 1 {
		t.Fatalf("item=%+v", item)
	}
	if item.SupervisorCardID != h.mainChatID {
		t.Fatalf("supervisor=%s, want main chat %s", item.SupervisorCardID, h.mainChatID)
	}
	if item.NextCheckAt == nil || !item.NextCheckAt.After(time.Now().UTC()) {
		t.Fatalf("next_check_at=%v, want future", item.NextCheckAt)
	}
	// 幂等重放不能登记第二条。
	if _, err := h.s.ConfirmCard(h.ctx, ConfirmCardParams{
		WorkspaceID: h.f.WorkspaceID, CardID: h.f.CardID, SourceID: h.f.AgentID,
		Content: "verified", IdempotencyKey: "followup-open-review",
	}); err != nil {
		t.Fatal(err)
	}
	if again := h.listFollowups(t); len(again) != 1 {
		t.Fatalf("followups after replay=%d, want 1", len(again))
	}
}

// 回调后模型只回一句普通气泡就结束回合：不能当成已交代，到期必须被催办。
func TestFollowupPlainReplyStillNudged(t *testing.T) {
	h := newFollowupHarness(t)
	h.confirmReview(t, "followup-plain-reply")
	now := time.Now().UTC().Add(time.Second)
	claim := h.startMainChatAttempt(t, now)
	h.publishReply(t, claim, "plain-reply", ReplyMessage{
		Type: "text", Content: "子任务已进入待验收，麻烦看一下。", EndTurn: true,
	})
	h.completeAttempt(t, claim, now.Add(time.Second))

	items := h.listFollowups(t)
	if items[0].Status != followupStatusOpen || items[0].DeclaredState != "" {
		t.Fatalf("plain reply must not settle followup: %+v", items[0])
	}
	if items[0].NextCheckAt == nil || items[0].NextCheckAt.Before(now) {
		t.Fatalf("next_check_at=%v, want rescheduled after reply", items[0].NextCheckAt)
	}

	processed, err := h.s.ProcessDueCardFollowups(h.ctx, h.f.WorkspaceID, now.Add(time.Hour), 10)
	if err != nil || processed != 1 {
		t.Fatalf("processed=%d err=%v, want 1", processed, err)
	}
	keys := followupTurns(t, h.s, h.mainChatID)
	if len(keys) != 1 || keys[0] != "card-followup:"+items[0].ID.String()+":check:1" {
		t.Fatalf("nudge turns=%v", keys)
	}
	items = h.listFollowups(t)
	if items[0].Status != followupStatusOpen || items[0].CheckCount != 1 {
		t.Fatalf("after nudge=%+v", items[0])
	}
	// 同一时间点重复处理不会再造催办 Turn，避免紧循环。
	if processed, err := h.s.ProcessDueCardFollowups(h.ctx, h.f.WorkspaceID, now.Add(time.Hour), 10); err != nil || processed != 0 {
		t.Fatalf("second process=%d err=%v, want 0", processed, err)
	}
}

// 等待 CI：先登记 watch_event 并交代 waiting，CI 完成后由真实 Webhook 唤醒结案。
func TestFollowupWaitingLinksWatcherAndSettlesAfterVerifiedWakeup(t *testing.T) {
	h := newFollowupHarness(t)
	h.confirmReview(t, "followup-waiting-ci")
	now := time.Now().UTC()
	claim := h.startMainChatAttempt(t, now.Add(time.Second))

	matchKey := "github:uvwt/cycledock:pr:99:ci_completed"
	watcher, err := h.s.CreateCardWatcher(h.ctx, CreateCardWatcherParams{
		WorkspaceID: h.f.WorkspaceID, CardID: h.mainChatID,
		Kind: domain.WatcherKindEvent, MatchKey: matchKey,
		Note: "等 PR #99 CI 完成后继续合入", DispatchMode: domain.DispatchModeEnqueue,
		ExpiresAt:          now.Add(45 * time.Minute),
		CreatedBySourceID:  uuid.NullUUID{UUID: h.f.AgentID, Valid: true},
		CreatedByAttemptID: uuid.NullUUID{UUID: claim.Attempt.ID, Valid: true},
		IdempotencyKey:     "followup-watch-pr-99",
	})
	if err != nil {
		t.Fatal(err)
	}
	h.publishReply(t, claim, "waiting-reply", ReplyMessage{
		Type: "text", Content: "已登记等待 CI，完成后再继续合入。", EndTurn: true,
		Followup: &ReplyFollowup{
			State: followupDeclWaiting, WaitingFor: "PR #99 的 CI",
			NextStep: "CI 通过后把子任务分支合入 main",
		},
	})
	h.completeAttempt(t, claim, now.Add(2*time.Second))

	items := h.listFollowups(t)
	if items[0].Status != followupStatusWaiting {
		t.Fatalf("status=%s, want waiting", items[0].Status)
	}
	if !items[0].WatcherID.Valid || items[0].WatcherID.UUID != watcher.Watcher.ID {
		t.Fatalf("watcher_id=%s, want %s", items[0].WatcherID.UUID, watcher.Watcher.ID)
	}
	if items[0].NextCheckAt == nil || !items[0].NextCheckAt.Equal(watcher.Watcher.ExpiresAt.UTC()) {
		t.Fatalf("next_check_at=%v, want watcher expiry %v", items[0].NextCheckAt, watcher.Watcher.ExpiresAt.UTC())
	}
	// watcher 还没到期时不提前打扰。
	if processed, err := h.s.ProcessDueCardFollowups(h.ctx, h.f.WorkspaceID, now.Add(10*time.Minute), 10); err != nil || processed != 0 {
		t.Fatalf("premature process=%d err=%v, want 0", processed, err)
	}

	if err := h.s.ConfigureTriggerEncryption(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.s.ConfigureTriggerEncryption("") })
	trig, _, err := h.s.CreateTrigger(h.ctx, h.f.WorkspaceID, h.f.HumanID, CreateTriggerInput{
		Name: "GitHub CI", Provider: domain.TriggerProviderGitHub,
		RoutingMode: domain.TriggerRoutingMatchWatchers,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.s.ProcessVerifiedWebhookDelivery(h.ctx, trig, triggerParsedEvent(matchKey), now.Add(20*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.WokenCardIDs) != 1 || res.WokenCardIDs[0] != h.mainChatID {
		t.Fatalf("woken cards=%v, want main chat", res.WokenCardIDs)
	}

	// 唤醒轮次：主聊天核实后给出带可核实证据的结案。
	wakeNow := now.Add(21 * time.Minute)
	wakeClaim := h.startMainChatAttempt(t, wakeNow)
	h.publishReply(t, wakeClaim, "settled-reply", ReplyMessage{
		Type: "text", Content: "CI 通过，子任务仍在待验收。", EndTurn: true,
		Followup: &ReplyFollowup{
			State: followupDeclSettled, SourceCardID: h.f.CardID.String(),
			Evidence: []FollowupEvidence{{
				Kind: "card_state", Ref: h.f.CardID.String() + ":review",
			}},
		},
	})
	h.completeAttempt(t, wakeClaim, wakeNow.Add(time.Second))

	items = h.listFollowups(t)
	if items[0].Status != followupStatusSettled {
		t.Fatalf("status=%s note=%q, want settled", items[0].Status, items[0].Note)
	}
	if items[0].ResolvedAt == nil || !items[0].ResolvedAttemptID.Valid {
		t.Fatalf("settled item missing resolution: %+v", items[0])
	}
	if processed, err := h.s.ProcessDueCardFollowups(h.ctx, h.f.WorkspaceID, now.Add(24*time.Hour), 10); err != nil || processed != 0 {
		t.Fatalf("settled followup must not nudge: processed=%d err=%v", processed, err)
	}
}

// 等待外部结果但一直没有回调：watcher 超时后，跟进项由到期核查继续催办。
func TestFollowupWaitingTimeoutFallsBackToNudge(t *testing.T) {
	h := newFollowupHarness(t)
	h.confirmReview(t, "followup-waiting-timeout")
	now := time.Now().UTC()
	claim := h.startMainChatAttempt(t, now.Add(time.Second))
	if _, err := h.s.CreateCardWatcher(h.ctx, CreateCardWatcherParams{
		WorkspaceID: h.f.WorkspaceID, CardID: h.mainChatID,
		Kind: domain.WatcherKindEvent, MatchKey: "github:uvwt/cycledock:pr:100:ci_completed",
		Note: "等 PR #100 CI", DispatchMode: domain.DispatchModeEnqueue,
		ExpiresAt:          now.Add(15 * time.Minute),
		CreatedBySourceID:  uuid.NullUUID{UUID: h.f.AgentID, Valid: true},
		CreatedByAttemptID: uuid.NullUUID{UUID: claim.Attempt.ID, Valid: true},
		IdempotencyKey:     "followup-watch-pr-100",
	}); err != nil {
		t.Fatal(err)
	}
	h.publishReply(t, claim, "waiting-timeout-reply", ReplyMessage{
		Type: "text", Content: "已挂起等待 CI。", EndTurn: true,
		Followup: &ReplyFollowup{State: followupDeclWaiting, WaitingFor: "PR #100 的 CI"},
	})
	h.completeAttempt(t, claim, now.Add(2*time.Second))

	expiredAt := now.Add(16 * time.Minute)
	if triggered, err := h.s.ProcessDueCardWatchers(h.ctx, h.f.WorkspaceID, expiredAt, 10); err != nil || len(triggered) != 1 {
		t.Fatalf("expire watcher=%v err=%v, want 1", triggered, err)
	}
	// watcher 超时会先入队一次兜底唤醒轮次；即使这一轮也没交代，到期核查仍会继续催办。
	if processed, err := h.s.ProcessDueCardFollowups(h.ctx, h.f.WorkspaceID, expiredAt, 10); err != nil || processed != 1 {
		t.Fatalf("followup fallback=%d err=%v, want 1", processed, err)
	}
	items := h.listFollowups(t)
	if items[0].CheckCount != 1 {
		t.Fatalf("check_count=%d, want 1", items[0].CheckCount)
	}
}

// 普通用户问答不产生任何跟进项，也不会凭空多出系统 Turn。
func TestFollowupOrdinaryUserQuestionCreatesNone(t *testing.T) {
	h := newFollowupHarness(t)
	now := time.Now().UTC()
	if _, err := h.s.CreateHumanTurn(h.ctx, h.f.WorkspaceID, h.mainChatID, h.f.HumanID, "帮我看看这个卡片的进度", "ordinary-question", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	claim := h.startMainChatAttempt(t, now)
	h.publishReply(t, claim, "ordinary-reply", ReplyMessage{Type: "text", Content: "这个卡片还在 Working。", EndTurn: true})
	h.completeAttempt(t, claim, now.Add(time.Second))

	if items := h.listFollowups(t); len(items) != 0 {
		t.Fatalf("ordinary Q&A must not create followups: %+v", items)
	}
	if processed, err := h.s.ProcessDueCardFollowups(h.ctx, h.f.WorkspaceID, now.Add(24*time.Hour), 10); err != nil || processed != 0 {
		t.Fatalf("processed=%d err=%v, want 0", processed, err)
	}
}

// 多气泡：先发出的结案声明不能销账，以最后一条交代为准；失败 Attempt 的回复也不算数。
func TestFollowupMultiBubbleAndFailedAttemptCannotSettle(t *testing.T) {
	h := newFollowupHarness(t)
	h.confirmReview(t, "followup-multibubble")
	now := time.Now().UTC()

	// 第一次尝试：先发一条声称已完结的气泡，随后失败。不得销账。
	first := h.startMainChatAttempt(t, now.Add(time.Second))
	h.publishReply(t, first, "settled-first-bubble", ReplyMessage{
		Type: "text", Content: "已经合入 main。", EndTurn: false,
		Followup: &ReplyFollowup{
			State:    followupDeclSettled,
			Evidence: []FollowupEvidence{{Kind: "card_state", Ref: h.f.CardID.String() + ":review"}},
		},
	})
	if err := h.s.FinishAttempt(h.ctx, h.f.WorkspaceID, h.mainChatID, first.Attempt.ID, domain.AttemptStatusFailed, "model stream error", now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	items := h.listFollowups(t)
	if items[0].Status != followupStatusOpen {
		t.Fatalf("failed attempt reply must not settle: %+v", items[0])
	}

	// 重试同一 Turn：先发结案气泡，再发等待气泡并结束。以最后一条为准。
	if _, err := h.s.RetryAttempt(h.ctx, h.f.WorkspaceID, h.mainChatID, first.Attempt.ID, h.f.AgentID, domain.AttemptReasonRetry); err != nil {
		t.Fatal(err)
	}
	secondClaim, err := h.s.ClaimNextTurnAttempt(h.ctx, h.f.WorkspaceID, h.f.AgentID, now.Add(4*time.Second), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	h.publishReply(t, *secondClaim, "settled-then-waiting-1", ReplyMessage{
		Type: "text", Content: "已经合入 main。", EndTurn: false,
		Followup: &ReplyFollowup{
			State:    followupDeclSettled,
			Evidence: []FollowupEvidence{{Kind: "card_state", Ref: h.f.CardID.String() + ":review"}},
		},
	})
	h.publishReply(t, *secondClaim, "settled-then-waiting-2", ReplyMessage{
		Type: "text", Content: "其实还要等一次 CI。", EndTurn: true,
		Followup: &ReplyFollowup{
			State: followupDeclWaiting, WaitingFor: "下一次 CI",
			CheckAfterMinutes: 20,
		},
	})
	h.completeAttempt(t, *secondClaim, now.Add(5*time.Second))

	items = h.listFollowups(t)
	if items[0].Status != followupStatusWaiting || items[0].DeclaredState != followupDeclWaiting {
		t.Fatalf("last bubble must win: %+v", items[0])
	}
	if items[0].WaitingFor != "下一次 CI" {
		t.Fatalf("waiting_for=%q", items[0].WaitingFor)
	}
}

// 回合中途失败时，跟进不能被半截回复销账，而且被推迟的核查时间要立刻拉回，不能沉默到很久以后。
func TestFollowupFailedAttemptPullsCheckForward(t *testing.T) {
	h := newFollowupHarness(t)
	h.confirmReview(t, "followup-failed-pull-forward")
	now := time.Now().UTC()

	claim := h.startMainChatAttempt(t, now.Add(time.Second))
	h.publishReply(t, claim, "defer-then-fail", ReplyMessage{
		Type: "text", Content: "我先记着，回头再看。", EndTurn: false,
		Followup: &ReplyFollowup{State: followupDeclInProgress, NextStep: "回头再看", CheckAfterMinutes: 600},
	})
	if err := h.s.FinishAttempt(h.ctx, h.f.WorkspaceID, h.mainChatID, claim.Attempt.ID, domain.AttemptStatusFailed, "stream interrupted", now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}

	items := h.listFollowups(t)
	if items[0].Status != followupStatusOpen {
		t.Fatalf("failed attempt must not settle: %+v", items[0])
	}
	if items[0].NextCheckAt == nil || items[0].NextCheckAt.After(now.Add(3*time.Second)) {
		t.Fatalf("next_check_at=%v, want pulled back to the failure time", items[0].NextCheckAt)
	}
	processed, err := h.s.ProcessDueCardFollowups(h.ctx, h.f.WorkspaceID, now.Add(time.Minute), 10)
	if err != nil || processed != 1 {
		t.Fatalf("processed=%d err=%v, want 1", processed, err)
	}
}

// 等用户决定：模型在可见回复里说明了要用户决定的事项，系统保留记录但不再自动催办。
func TestFollowupNeedsUserStopsAutomaticNudge(t *testing.T) {
	h := newFollowupHarness(t)
	h.confirmReview(t, "followup-needs-user")
	now := time.Now().UTC()
	claim := h.startMainChatAttempt(t, now.Add(time.Second))
	h.publishReply(t, claim, "needs-user-reply", ReplyMessage{
		Type: "choice", Content: "需要你决定是否合入 main。", EndTurn: true,
		Widget: &ChoiceWidget{Question: "要合入吗？", Options: []ChoiceOption{
			{Value: "yes", Label: "合入"}, {Value: "no", Label: "先不动"},
		}},
		Followup: &ReplyFollowup{State: followupDeclNeedsUser, NextStep: "等用户决定是否合入 main"},
	})
	h.completeAttempt(t, claim, now.Add(2*time.Second))

	items := h.listFollowups(t)
	if items[0].Status != followupStatusAwaitingUser || items[0].NextCheckAt != nil {
		t.Fatalf("needs_user item=%+v", items[0])
	}
	if processed, err := h.s.ProcessDueCardFollowups(h.ctx, h.f.WorkspaceID, now.Add(48*time.Hour), 10); err != nil || processed != 0 {
		t.Fatalf("needs_user must not be nudged: processed=%d err=%v", processed, err)
	}
	if keys := followupTurns(t, h.s, h.mainChatID); len(keys) != 0 {
		t.Fatalf("unexpected system turns=%v", keys)
	}
}

// 结案证据核不实（模型自填「已合入」、证据与现场不符或干脆没证据）都不能自动销账，转人工确认并提示一次。
func TestFollowupUnverifiedSettlementEscalatesToUserOnce(t *testing.T) {
	h := newFollowupHarness(t)
	now := time.Now().UTC()

	h.confirmReview(t, "followup-unverified")
	claim := h.startMainChatAttempt(t, now.Add(time.Second))
	h.publishReply(t, claim, "unverified-reply", ReplyMessage{
		Type: "text", Content: "已合入 main。", EndTurn: true,
		Followup: &ReplyFollowup{
			State:    followupDeclSettled,
			Evidence: []FollowupEvidence{{Kind: "note", Ref: "已合入 main"}},
		},
	})
	h.completeAttempt(t, claim, now.Add(2*time.Second))

	items := h.listFollowups(t)
	if items[0].Status != followupStatusAwaitingUser {
		t.Fatalf("status=%s, want awaiting_user", items[0].Status)
	}
	if !strings.Contains(items[0].Note, "没有对应的核实能力") {
		t.Fatalf("note=%q", items[0].Note)
	}
	if items[0].ResolvedAt != nil {
		t.Fatalf("unverified settlement must not resolve: %+v", items[0])
	}
	keys := followupTurns(t, h.s, h.mainChatID)
	if len(keys) != 1 || keys[0] != "card-followup:"+items[0].ID.String()+":notice" {
		t.Fatalf("notice turns=%v, want one notice turn", keys)
	}
	// 转人工确认后不再自动打扰。
	if processed, err := h.s.ProcessDueCardFollowups(h.ctx, h.f.WorkspaceID, now.Add(24*time.Hour), 10); err != nil || processed != 0 {
		t.Fatalf("processed=%d err=%v, want 0", processed, err)
	}
}

// 证据与现场不符（例如写着卡片已 done 其实还在 review）同样不能销账。
func TestFollowupEvidenceMismatchIsNotSettled(t *testing.T) {
	h := newFollowupHarness(t)
	h.confirmReview(t, "followup-mismatch")
	now := time.Now().UTC()
	claim := h.startMainChatAttempt(t, now.Add(time.Second))
	h.publishReply(t, claim, "mismatch-reply", ReplyMessage{
		Type: "text", Content: "子任务已 Done。", EndTurn: true,
		Followup: &ReplyFollowup{
			State:    followupDeclSettled,
			Evidence: []FollowupEvidence{{Kind: "card_state", Ref: h.f.CardID.String() + ":done"}},
		},
	})
	h.completeAttempt(t, claim, now.Add(2*time.Second))

	items := h.listFollowups(t)
	if items[0].Status != followupStatusAwaitingUser || !strings.Contains(items[0].Note, "证据与现场不符") {
		t.Fatalf("item=%+v", items[0])
	}
}

// 新一轮 Review 取代旧跟进，且上一轮或已在运行的旧回复不能替新一轮销账。
func TestFollowupNewRoundSupersedesOldAndOldReplyCannotSettle(t *testing.T) {
	h := newFollowupHarness(t)
	now := time.Now().UTC()

	// 在主聊天上先跑起一个与本轮无关的旧 Attempt（开始时间早于新一轮跟进登记）。
	if _, err := h.s.CreateHumanTurn(h.ctx, h.f.WorkspaceID, h.mainChatID, h.f.HumanID, "先聊点别的", "old-main-turn", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	oldAttempt := h.startMainChatAttempt(t, now)

	h.confirmReview(t, "followup-round-1")
	first := h.listFollowups(t)
	if len(first) != 1 || first[0].ConfirmationRound != 1 {
		t.Fatalf("round1 followups=%+v", first)
	}

	// 旧 Attempt 迟到完成，还带了「已完结」表态。它开始于跟进登记之前，不能替新一轮销账。
	h.publishReply(t, oldAttempt, "late-old-reply", ReplyMessage{
		Type: "text", Content: "已经处理完了。", EndTurn: true,
		Followup: &ReplyFollowup{
			State:    followupDeclSettled,
			Evidence: []FollowupEvidence{{Kind: "card_state", Ref: h.f.CardID.String() + ":review"}},
		},
	})
	h.completeAttempt(t, oldAttempt, now.Add(2*time.Second))
	if items := h.listFollowups(t); items[0].Status != followupStatusOpen {
		t.Fatalf("old attempt must not settle new-round followup: %+v", items[0])
	}

	// 用户把子任务退回 Working，随后再次确认进入 Review：开启第 2 轮，旧跟进被取代。
	if err := h.s.MoveTodo(h.ctx, h.f.WorkspaceID, h.f.CardID, h.f.HumanID, domain.TodoStateWorking); err != nil {
		t.Fatal(err)
	}
	if err := h.s.MoveTodo(h.ctx, h.f.WorkspaceID, h.f.CardID, h.f.AgentID, domain.TodoStateWorking); err != nil {
		t.Fatal(err)
	}
	h.confirmReview(t, "followup-round-2")
	items := h.listFollowups(t)
	if len(items) != 2 {
		t.Fatalf("followups=%d, want 2 rounds", len(items))
	}
	if items[0].ConfirmationRound != 1 || items[0].Status != followupStatusSuperseded {
		t.Fatalf("round1=%+v, want superseded", items[0])
	}
	if items[1].ConfirmationRound != 2 || items[1].Status != followupStatusOpen {
		t.Fatalf("round2=%+v, want open", items[1])
	}
}

// 权限与工作区隔离：别的 workspace 查不到、也处理不到本工作区的跟进项。
func TestFollowupWorkspaceIsolation(t *testing.T) {
	h := newFollowupHarness(t)
	h.confirmReview(t, "followup-isolation")

	other := newFixture(t, h.s, domain.CardKindTodo)
	if items, err := h.s.ListCardFollowups(h.ctx, other.WorkspaceID, h.f.CardID); err != nil || len(items) != 0 {
		t.Fatalf("cross-workspace list=%+v err=%v, want empty", items, err)
	}
	if processed, err := h.s.ProcessDueCardFollowups(h.ctx, other.WorkspaceID, time.Now().UTC().Add(24*time.Hour), 10); err != nil || processed != 0 {
		t.Fatalf("cross-workspace process=%d err=%v, want 0", processed, err)
	}
	if keys := followupTurns(t, h.s, h.mainChatID); len(keys) != 0 {
		// 别的 workspace 处理本工作区的跟进项时，不能在这里造出任何跟催 Turn。
		t.Fatalf("unexpected followup turns=%v", keys)
	}
}

// 并发到期的跟进项只允许真正催办一次，不重复开轮次。
func TestFollowupConcurrentDueProcessingCreatesSingleNudge(t *testing.T) {
	h := newFollowupHarness(t)
	h.confirmReview(t, "followup-concurrent")
	items := h.listFollowups(t)
	now := time.Now().UTC().Add(time.Hour)

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := h.s.ProcessDueCardFollowups(h.ctx, h.f.WorkspaceID, now, 10)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	keys := followupTurns(t, h.s, h.mainChatID)
	if len(keys) != 1 || keys[0] != "card-followup:"+items[0].ID.String()+":check:1" {
		t.Fatalf("concurrent nudge turns=%v, want exactly one", keys)
	}
	again := h.listFollowups(t)
	if again[0].CheckCount != 1 {
		t.Fatalf("check_count=%d, want 1", again[0].CheckCount)
	}
}

func triggerParsedEvent(matchKey string) trigger.ParsedEvent {
	return trigger.ParsedEvent{
		Provider:   domain.TriggerProviderGitHub,
		DeliveryID: "delivery-" + uuid.NewString(),
		EventType:  "workflow_run",
		Action:     "completed",
		Conclusion: "success",
		Repository: "uvwt/CycleDock",
		Summary:    "CI passed",
		MatchKeys:  []string{matchKey},
	}
}

// 等待声明既没有登记 watch_event、也没有给复查时间，等于没有真正安排等待，按待跟催处理。
func TestFollowupWaitingWithoutMechanismIsNudged(t *testing.T) {
	h := newFollowupHarness(t)
	h.confirmReview(t, "followup-waiting-no-mechanism")
	now := time.Now().UTC()
	claim := h.startMainChatAttempt(t, now.Add(time.Second))
	h.publishReply(t, claim, "waiting-no-mechanism-reply", ReplyMessage{
		Type: "text", Content: "等那边回一下。", EndTurn: true,
		Followup: &ReplyFollowup{State: followupDeclWaiting, WaitingFor: "对方回复"},
	})
	h.completeAttempt(t, claim, now.Add(2*time.Second))

	items := h.listFollowups(t)
	if items[0].Status != followupStatusOpen || !strings.Contains(items[0].Note, "缺少 watch_event 或复查时间") {
		t.Fatalf("item=%+v, want open with note", items[0])
	}
	if processed, err := h.s.ProcessDueCardFollowups(h.ctx, h.f.WorkspaceID, now.Add(time.Hour), 10); err != nil || processed != 1 {
		t.Fatalf("processed=%d err=%v, want 1", processed, err)
	}
}

// 旧回合留下的等待项不能被新回合的等待声明冒领：只有本回合登记的 watcher 才算数。
func TestFollowupOldTurnWatcherIsNotAdopted(t *testing.T) {
	h := newFollowupHarness(t)
	h.confirmReview(t, "followup-old-watcher")
	now := time.Now().UTC()

	// 第一个回合（Review 回调）里遗留一个 armed watcher，但不登记任何后续交代。
	callback := h.startMainChatAttempt(t, now.Add(time.Second))
	if _, err := h.s.CreateCardWatcher(h.ctx, CreateCardWatcherParams{
		WorkspaceID: h.f.WorkspaceID, CardID: h.mainChatID,
		Kind: domain.WatcherKindEvent, MatchKey: "github:uvwt/cycledock:pr:98:ci_completed",
		Note: "旧回合遗留等待", DispatchMode: domain.DispatchModeEnqueue,
		ExpiresAt:          now.Add(45 * time.Minute),
		CreatedBySourceID:  uuid.NullUUID{UUID: h.f.AgentID, Valid: true},
		CreatedByAttemptID: uuid.NullUUID{UUID: callback.Attempt.ID, Valid: true},
		IdempotencyKey:     "followup-old-watcher-98",
	}); err != nil {
		t.Fatal(err)
	}
	h.publishReply(t, callback, "callback-plain-reply", ReplyMessage{
		Type: "text", Content: "子任务已进入待验收。", EndTurn: true,
	})
	h.completeAttempt(t, callback, now.Add(2*time.Second))

	if processed, err := h.s.ProcessDueCardFollowups(h.ctx, h.f.WorkspaceID, now.Add(10*time.Minute), 10); err != nil || processed != 1 {
		t.Fatalf("processed=%d err=%v, want 1", processed, err)
	}

	// 跟催回合：声明在等待，但没有为本回合登记任何新的 watcher。
	nudge := h.startMainChatAttempt(t, now.Add(11*time.Minute))
	h.publishReply(t, nudge, "waiting-reply-no-new-watcher", ReplyMessage{
		Type: "text", Content: "还在等 CI。", EndTurn: true,
		Followup: &ReplyFollowup{State: followupDeclWaiting, WaitingFor: "PR #98 的 CI"},
	})
	h.completeAttempt(t, nudge, now.Add(11*time.Minute+time.Second))

	items := h.listFollowups(t)
	if items[0].Status != followupStatusOpen || items[0].WatcherID.Valid {
		t.Fatalf("old turn watcher must not be adopted: %+v", items[0])
	}
	if !strings.Contains(items[0].Note, "缺少 watch_event 或复查时间") {
		t.Fatalf("note=%q", items[0].Note)
	}
}

// 没有事件监视时按模型给的复查时间做延迟自唤醒，到点由维护循环叫回主聊天核查。
func TestFollowupWaitingUsesCheckAfterMinutesAsDelayedWakeup(t *testing.T) {
	h := newFollowupHarness(t)
	h.confirmReview(t, "followup-check-after")
	now := time.Now().UTC()
	claim := h.startMainChatAttempt(t, now.Add(time.Second))
	h.publishReply(t, claim, "check-after-reply", ReplyMessage{
		Type: "text", Content: "20 分钟后我再复查一次。", EndTurn: true,
		Followup: &ReplyFollowup{
			State: followupDeclInProgress, NextStep: "复查部署状态",
			CheckAfterMinutes: 20,
		},
	})
	h.completeAttempt(t, claim, now.Add(2*time.Second))

	items := h.listFollowups(t)
	if items[0].Status != followupStatusOpen || items[0].NextCheckAt == nil {
		t.Fatalf("item=%+v", items[0])
	}
	if processed, err := h.s.ProcessDueCardFollowups(h.ctx, h.f.WorkspaceID, now.Add(10*time.Minute), 10); err != nil || processed != 0 {
		t.Fatalf("premature process=%d err=%v, want 0", processed, err)
	}
	if processed, err := h.s.ProcessDueCardFollowups(h.ctx, h.f.WorkspaceID, now.Add(25*time.Minute), 10); err != nil || processed != 1 {
		t.Fatalf("due process=%d err=%v, want 1", processed, err)
	}
}

// 证据引用了不存在或不属于本次跟进对象的事件，同样算未核实、不能自动销账。
func TestFollowupEvidenceEventMustExistAndMatchObject(t *testing.T) {
	h := newFollowupHarness(t)
	otherCard, err := h.s.CreateTodoCard(h.ctx, h.f.WorkspaceID, h.f.ProjectID, h.f.HumanID, "无关子任务", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	h.confirmReview(t, "followup-evidence-event")
	now := time.Now().UTC()

	// 1) 引用一个根本不存在的事件 ID。
	claim := h.startMainChatAttempt(t, now.Add(time.Second))
	h.publishReply(t, claim, "missing-event-reply", ReplyMessage{
		Type: "text", Content: "已经处理好了。", EndTurn: true,
		Followup: &ReplyFollowup{
			State:    followupDeclSettled,
			Evidence: []FollowupEvidence{{Kind: "event", Ref: uuid.NewString()}},
		},
	})
	h.completeAttempt(t, claim, now.Add(2*time.Second))
	items := h.listFollowups(t)
	if items[0].Status != followupStatusAwaitingUser || !strings.Contains(items[0].Note, "不在当前工作区") {
		t.Fatalf("missing event evidence item=%+v", items[0])
	}

	// 2) 引用一个真实存在、但属于别的卡片的事件：不能替本跟进的对象销账。
	var foreignEventID uuid.UUID
	if err := h.s.pool.QueryRow(h.ctx, `
		INSERT INTO events (id, workspace_id, card_id, event_type, actor_source_id, content)
		VALUES ($1,$2,$3,'comment',$4,'无关卡片的记录') RETURNING id
	`, uuid.New(), h.f.WorkspaceID, otherCard.ID, h.f.HumanID).Scan(&foreignEventID); err != nil {
		t.Fatal(err)
	}
	second := newFollowupHarness(t)
	secondCard, err := second.s.CreateTodoCard(second.ctx, second.f.WorkspaceID, second.f.ProjectID, second.f.HumanID, "无关子任务", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	second.confirmReview(t, "followup-evidence-event-2")
	var foreignID uuid.UUID
	if err := second.s.pool.QueryRow(second.ctx, `
		INSERT INTO events (id, workspace_id, card_id, event_type, actor_source_id, content)
		VALUES ($1,$2,$3,'comment',$4,'无关卡片的记录') RETURNING id
	`, uuid.New(), second.f.WorkspaceID, secondCard.ID, second.f.HumanID).Scan(&foreignID); err != nil {
		t.Fatal(err)
	}
	claim2 := second.startMainChatAttempt(t, time.Now().UTC().Add(time.Second))
	second.publishReply(t, claim2, "foreign-event-reply", ReplyMessage{
		Type: "text", Content: "已经处理好了。", EndTurn: true,
		Followup: &ReplyFollowup{
			State:    followupDeclSettled,
			Evidence: []FollowupEvidence{{Kind: "event", Ref: foreignID.String()}},
		},
	})
	second.completeAttempt(t, claim2, time.Now().UTC().Add(2*time.Second))
	secondItems := second.listFollowups(t)
	if secondItems[0].Status != followupStatusAwaitingUser || !strings.Contains(secondItems[0].Note, "不属于本次跟进的对象卡片") {
		t.Fatalf("foreign event evidence item=%+v", secondItems[0])
	}
}

// 轮次从 0 起算的待办（直接以执行中状态落库、没经过 todo→working 的轮次自增）
// 确认进入待验收时也必须能正常登记跟进，不能因为轮次是 0 就被约束卡住。
func TestFollowupRegisteredOnZerothConfirmationRound(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindTodo)
	ctx := context.Background()
	mainChat, _, err := s.EnsureMainDiscussion(ctx, f.WorkspaceID, f.ProjectID, f.HumanID)
	if err != nil {
		t.Fatal(err)
	}
	autoStart := false
	created, err := s.GenerateWorkFromDiscussion(ctx, GenerateWorkParams{
		WorkspaceID: f.WorkspaceID, DiscussionID: mainChat.ID, SourceID: f.AgentID,
		Kind: domain.CardKindTodo, Title: "零轮次待办", Description: "确认后应登记跟进",
		RequiredConfirmations: 1, AutoStart: &autoStart,
		IdempotencyKey: "followup-zero-round-generate",
	})
	if err != nil {
		t.Fatalf("generate work: %v", err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE cards SET todo_state='working' WHERE workspace_id=$1 AND id=$2`, f.WorkspaceID, created.Card.ID); err != nil {
		t.Fatal(err)
	}
	var round int64
	if err := s.pool.QueryRow(ctx, `SELECT confirmation_round FROM cards WHERE id=$1`, created.Card.ID).Scan(&round); err != nil {
		t.Fatal(err)
	}
	if round != 0 {
		t.Fatalf("confirmation_round=%d, want 0 for this path", round)
	}

	confirm, err := s.ConfirmCard(ctx, ConfirmCardParams{
		WorkspaceID: f.WorkspaceID, CardID: created.Card.ID, SourceID: f.AgentID,
		Content: "verified", IdempotencyKey: "followup-zero-round-confirm",
	})
	if err != nil || !confirm.MovedToReview {
		t.Fatalf("confirm=%+v err=%v", confirm, err)
	}
	items, err := s.ListCardFollowups(ctx, f.WorkspaceID, created.Card.ID)
	if err != nil || len(items) != 1 {
		t.Fatalf("followups=%+v err=%v, want 1", items, err)
	}
	if items[0].Status != followupStatusOpen || items[0].ConfirmationRound != 0 {
		t.Fatalf("followup=%+v, want open at round 0", items[0])
	}
}
