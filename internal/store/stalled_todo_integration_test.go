package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
)

const stalledSummaryReply = "排查完了，日志和配置都没问题，下一步继续修。"

func stalledSummaryMessage() ReplyMessage {
	return ReplyMessage{Type: "text", Content: stalledSummaryReply, EndTurn: true}
}

func ensureStalledMainChat(t *testing.T, s *Store, f testFixture) uuid.UUID {
	t.Helper()
	mainChat, _, err := s.EnsureMainDiscussion(context.Background(), f.WorkspaceID, f.ProjectID, f.HumanID)
	if err != nil {
		t.Fatal(err)
	}
	return mainChat.ID
}

// completeStalledAttempt 在卡片上模拟一轮「正常结束但没有提交待验收」的助手回合。
// 返回 Attempt ID 与这一轮的结束时间，调用方据此构造静置期的测试时钟。
func completeStalledAttempt(
	t *testing.T, s *Store, f testFixture, cardID uuid.UUID, reply ReplyMessage, idem string,
) (uuid.UUID, time.Time) {
	t.Helper()
	ctx := context.Background()
	base := time.Now().UTC()
	if _, err := s.CreateHumanTurn(
		ctx, f.WorkspaceID, cardID, f.HumanID, "先看一下现状", idem, domain.DispatchModeEnqueue,
	); err != nil {
		t.Fatalf("create human turn: %v", err)
	}
	claimed, err := s.ClaimNextTurnAttempt(ctx, f.WorkspaceID, f.AgentID, base, time.Minute)
	if err != nil {
		t.Fatalf("claim attempt: %v", err)
	}
	if _, _, err := s.PublishReply(ctx, PublishReplyParams{
		WorkspaceID: f.WorkspaceID, CardID: cardID,
		AttemptID: claimed.Attempt.ID, RunnerSourceID: f.AgentID,
		Message: reply, IdempotencyKey: idem + "-reply",
	}); err != nil {
		t.Fatalf("publish reply: %v", err)
	}
	finishedAt := base.Add(30 * time.Second)
	if err := s.CompleteAttempt(ctx, f.WorkspaceID, cardID, claimed.Attempt.ID, f.AgentID, finishedAt); err != nil {
		t.Fatalf("complete attempt: %v", err)
	}
	return claimed.Attempt.ID, finishedAt
}

func stalledTurnCount(t *testing.T, s *Store, cardID uuid.UUID) int {
	t.Helper()
	var count int
	if err := s.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM card_turns
		WHERE card_id=$1 AND idempotency_key LIKE 'supervisor-callback:%:stalled:%'
	`, cardID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func stalledTurnContent(t *testing.T, s *Store, cardID uuid.UUID) string {
	t.Helper()
	var content string
	if err := s.pool.QueryRow(context.Background(), `
		SELECT content FROM card_turns
		WHERE card_id=$1 AND idempotency_key LIKE 'supervisor-callback:%:stalled:%'
		ORDER BY sequence DESC LIMIT 1
	`, cardID).Scan(&content); err != nil {
		t.Fatal(err)
	}
	return content
}

func TestStalledTodoNotifiesMainChatOnceAfterQuietPeriod(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindTodo)
	ctx := context.Background()
	mainChatID := ensureStalledMainChat(t, s, f)
	if err := s.MoveTodo(ctx, f.WorkspaceID, f.CardID, f.AgentID, domain.TodoStateWorking); err != nil {
		t.Fatal(err)
	}
	attemptID, finishedAt := completeStalledAttempt(t, s, f, f.CardID, stalledSummaryMessage(), "stalled-normal")

	// 静置期未满：刚结束的一轮不能被误报成停住。
	created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, finishedAt.Add(5*time.Minute), StalledTodoNotifyConfig{})
	if err != nil || len(created) != 0 {
		t.Fatalf("scan before quiet period: created=%v err=%v", created, err)
	}
	if got := stalledTurnCount(t, s, mainChatID); got != 0 {
		t.Fatalf("stalled callbacks before quiet period = %d, want 0", got)
	}

	// 静置期满且期间无任何新活动：补发一条主聊天回调。
	created, err = s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, finishedAt.Add(16*time.Minute), StalledTodoNotifyConfig{})
	if err != nil || len(created) != 1 {
		t.Fatalf("scan after quiet period: created=%v err=%v", created, err)
	}
	if got := stalledTurnCount(t, s, mainChatID); got != 1 {
		t.Fatalf("stalled callbacks after quiet period = %d, want 1", got)
	}
	content := stalledTurnContent(t, s, mainChatID)
	for _, want := range []string{
		"子任务停住提示", f.CardID.String(), "Normal", "kind=todo", "outcome=stalled",
		"turn_number=1", "attempt_id=" + attemptID.String(), "last_message_at=",
		"last_message_excerpt=" + stalledSummaryReply,
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("callback content missing %q: %s", want, content)
		}
	}

	// 只通知、不改卡片：仍是 working，源卡片没有多出任何 Turn。
	var source, todoState string
	if err := s.pool.QueryRow(ctx, `
		SELECT source FROM card_turns
		WHERE card_id=$1 AND idempotency_key LIKE 'supervisor-callback:%:stalled:%'
	`, mainChatID).Scan(&source); err != nil || source != "system" {
		t.Fatalf("callback turn source=%q err=%v, want system", source, err)
	}
	if err := s.pool.QueryRow(ctx, `SELECT todo_state FROM cards WHERE id=$1`, f.CardID).Scan(&todoState); err != nil || todoState != "working" {
		t.Fatalf("todo_state=%q err=%v, want working", todoState, err)
	}
	var cardTurns int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM card_turns WHERE card_id=$1`, f.CardID).Scan(&cardTurns); err != nil || cardTurns != 1 {
		t.Fatalf("source card turns=%d err=%v, want 1 (only the original human turn)", cardTurns, err)
	}

	// 同一 Attempt 再次扫描不重复通知。
	created, err = s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, finishedAt.Add(40*time.Minute), StalledTodoNotifyConfig{})
	if err != nil || len(created) != 0 {
		t.Fatalf("rescan same attempt: created=%v err=%v", created, err)
	}
	if got := stalledTurnCount(t, s, mainChatID); got != 1 {
		t.Fatalf("stalled callbacks after rescan = %d, want 1", got)
	}
}

func TestStalledTodoResetsQuietWindowOnRecentActivity(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindTodo)
	ctx := context.Background()
	mainChatID := ensureStalledMainChat(t, s, f)
	if err := s.MoveTodo(ctx, f.WorkspaceID, f.CardID, f.AgentID, domain.TodoStateWorking); err != nil {
		t.Fatal(err)
	}
	_, finishedAt := completeStalledAttempt(t, s, f, f.CardID, stalledSummaryMessage(), "stalled-activity")

	// 模拟静置期内卡片又产生了一条新活动（例如用户在 5 分钟后补了一句评论）。
	activityAt := finishedAt.Add(5 * time.Minute)
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO events (id, workspace_id, card_id, event_type, content, actor_source_id, created_at)
		VALUES ($1,$2,$3,'comment','补充一下',$4,$5)
	`, uuid.New(), f.WorkspaceID, f.CardID, f.HumanID, activityAt); err != nil {
		t.Fatal(err)
	}
	if created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, finishedAt.Add(16*time.Minute), StalledTodoNotifyConfig{}); err != nil || len(created) != 0 {
		t.Fatalf("scan with activity inside quiet window: created=%v err=%v", created, err)
	}
	if got := stalledTurnCount(t, s, mainChatID); got != 0 {
		t.Fatalf("stalled callbacks with recent activity = %d, want 0", got)
	}

	// 以最后一条活动为起点重新静置满 15 分钟后才通知。
	created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, activityAt.Add(16*time.Minute), StalledTodoNotifyConfig{})
	if err != nil || len(created) != 1 {
		t.Fatalf("scan after re-quiet: created=%v err=%v", created, err)
	}
	if got := stalledTurnCount(t, s, mainChatID); got != 1 {
		t.Fatalf("stalled callbacks after re-quiet = %d, want 1", got)
	}
}

func TestStalledTodoSkipsRunningAndQueuedWork(t *testing.T) {
	t.Run("running attempt", func(t *testing.T) {
		s := requireIntegration(t)
		f := newFixture(t, s, domain.CardKindTodo)
		ctx := context.Background()
		mainChatID := ensureStalledMainChat(t, s, f)
		if err := s.MoveTodo(ctx, f.WorkspaceID, f.CardID, f.AgentID, domain.TodoStateWorking); err != nil {
			t.Fatal(err)
		}
		base := time.Now().UTC()
		if _, err := s.CreateHumanTurn(ctx, f.WorkspaceID, f.CardID, f.HumanID, "跑一轮", "stalled-running", domain.DispatchModeEnqueue); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ClaimNextTurnAttempt(ctx, f.WorkspaceID, f.AgentID, base, time.Hour); err != nil {
			t.Fatal(err)
		}
		if created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, base.Add(20*time.Minute), StalledTodoNotifyConfig{}); err != nil || len(created) != 0 {
			t.Fatalf("scan with running attempt: created=%v err=%v", created, err)
		}
		if got := stalledTurnCount(t, s, mainChatID); got != 0 {
			t.Fatalf("stalled callbacks with running attempt = %d, want 0", got)
		}
	})

	t.Run("queued turn without attempt", func(t *testing.T) {
		s := requireIntegration(t)
		f := newFixture(t, s, domain.CardKindTodo)
		ctx := context.Background()
		mainChatID := ensureStalledMainChat(t, s, f)
		if err := s.MoveTodo(ctx, f.WorkspaceID, f.CardID, f.AgentID, domain.TodoStateWorking); err != nil {
			t.Fatal(err)
		}
		_, finishedAt := completeStalledAttempt(t, s, f, f.CardID, stalledSummaryMessage(), "stalled-queued")
		// 又有一条排队中、尚未被认领的 Turn：说明卡片还有后续动作，不算停住。
		if _, err := s.CreateHumanTurn(ctx, f.WorkspaceID, f.CardID, f.HumanID, "再补一条", "stalled-queued-2", domain.DispatchModeEnqueue); err != nil {
			t.Fatal(err)
		}
		if created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, finishedAt.Add(16*time.Minute), StalledTodoNotifyConfig{}); err != nil || len(created) != 0 {
			t.Fatalf("scan with queued turn: created=%v err=%v", created, err)
		}
		if got := stalledTurnCount(t, s, mainChatID); got != 0 {
			t.Fatalf("stalled callbacks with queued turn = %d, want 0", got)
		}
	})
}

func TestStalledTodoSkipsArmedWatcherAwaitingToolApprovalAndFailure(t *testing.T) {
	t.Run("armed watchers block, cancelling releases", func(t *testing.T) {
		s := requireIntegration(t)
		f := newFixture(t, s, domain.CardKindTodo)
		ctx := context.Background()
		mainChatID := ensureStalledMainChat(t, s, f)
		if err := s.MoveTodo(ctx, f.WorkspaceID, f.CardID, f.AgentID, domain.TodoStateWorking); err != nil {
			t.Fatal(err)
		}
		_, finishedAt := completeStalledAttempt(t, s, f, f.CardID, stalledSummaryMessage(), "stalled-watch")
		scanAt := finishedAt.Add(16 * time.Minute)

		eventWatcher, err := s.CreateCardWatcher(ctx, CreateCardWatcherParams{
			WorkspaceID: f.WorkspaceID, CardID: f.CardID, Kind: domain.WatcherKindEvent,
			MatchKey: "github:uvwt/CycleDock:pr:1:ci_completed", DispatchMode: domain.DispatchModeEnqueue,
			ExpiresAt: finishedAt.Add(2 * time.Hour), CreatedBySourceID: uuid.NullUUID{UUID: f.AgentID, Valid: true},
			IdempotencyKey: "stalled-watch-event",
		})
		if err != nil {
			t.Fatalf("create event watcher: %v", err)
		}
		if created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, scanAt, StalledTodoNotifyConfig{}); err != nil || len(created) != 0 {
			t.Fatalf("scan with armed event watcher: created=%v err=%v", created, err)
		}
		if _, err := s.CancelCardWatcher(ctx, f.WorkspaceID, f.CardID, eventWatcher.Watcher.ID, "test cleanup"); err != nil {
			t.Fatalf("cancel event watcher: %v", err)
		}

		wakeupWatcher, err := s.CreateCardWatcher(ctx, CreateCardWatcherParams{
			WorkspaceID: f.WorkspaceID, CardID: f.CardID, Kind: domain.WatcherKindWakeup,
			Note: "20:05 后继续", DispatchMode: domain.DispatchModeEnqueue,
			ExpiresAt: finishedAt.Add(2 * time.Hour), CreatedBySourceID: uuid.NullUUID{UUID: f.AgentID, Valid: true},
			IdempotencyKey: "stalled-watch-wakeup",
		})
		if err != nil {
			t.Fatalf("create wakeup watcher: %v", err)
		}
		if created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, scanAt, StalledTodoNotifyConfig{}); err != nil || len(created) != 0 {
			t.Fatalf("scan with armed wakeup watcher: created=%v err=%v", created, err)
		}
		if _, err := s.CancelCardWatcher(ctx, f.WorkspaceID, f.CardID, wakeupWatcher.Watcher.ID, "test cleanup"); err != nil {
			t.Fatalf("cancel wakeup watcher: %v", err)
		}
		if got := stalledTurnCount(t, s, mainChatID); got != 0 {
			t.Fatalf("stalled callbacks while watchers armed = %d, want 0", got)
		}

		// 等待项全部解除后，同样的静置期满扫描才应通知。
		created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, scanAt, StalledTodoNotifyConfig{})
		if err != nil || len(created) != 1 {
			t.Fatalf("scan after watchers released: created=%v err=%v", created, err)
		}
		if got := stalledTurnCount(t, s, mainChatID); got != 1 {
			t.Fatalf("stalled callbacks after watchers released = %d, want 1", got)
		}
	})

	t.Run("pending tool approval blocks", func(t *testing.T) {
		s := requireIntegration(t)
		f := newFixture(t, s, domain.CardKindTodo)
		ctx := context.Background()
		mainChatID := ensureStalledMainChat(t, s, f)
		if err := s.MoveTodo(ctx, f.WorkspaceID, f.CardID, f.AgentID, domain.TodoStateWorking); err != nil {
			t.Fatal(err)
		}
		_, finishedAt := completeStalledAttempt(t, s, f, f.CardID, stalledSummaryMessage(), "stalled-approval")
		approvalID := uuid.New()
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO card_tool_approvals (id, workspace_id, card_id, tool_name, arguments, risk_level, status)
			VALUES ($1,$2,$3,'shell_exec','{}','high','pending')
		`, approvalID, f.WorkspaceID, f.CardID); err != nil {
			t.Fatal(err)
		}
		scanAt := finishedAt.Add(16 * time.Minute)
		if created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, scanAt, StalledTodoNotifyConfig{}); err != nil || len(created) != 0 {
			t.Fatalf("scan with pending tool approval: created=%v err=%v", created, err)
		}
		if _, err := s.pool.Exec(ctx, `DELETE FROM card_tool_approvals WHERE id=$1`, approvalID); err != nil {
			t.Fatal(err)
		}
		created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, scanAt, StalledTodoNotifyConfig{})
		if err != nil || len(created) != 1 {
			t.Fatalf("scan after approval resolved: created=%v err=%v", created, err)
		}
		if got := stalledTurnCount(t, s, mainChatID); got != 1 {
			t.Fatalf("stalled callbacks after approval resolved = %d, want 1", got)
		}
	})

	t.Run("failed attempt has its own callback and is not stalled", func(t *testing.T) {
		s := requireIntegration(t)
		f := newFixture(t, s, domain.CardKindTodo)
		ctx := context.Background()
		mainChatID := ensureStalledMainChat(t, s, f)
		if err := s.MoveTodo(ctx, f.WorkspaceID, f.CardID, f.AgentID, domain.TodoStateWorking); err != nil {
			t.Fatal(err)
		}
		base := time.Now().UTC()
		if _, err := s.CreateHumanTurn(ctx, f.WorkspaceID, f.CardID, f.HumanID, "跑一轮", "stalled-failed", domain.DispatchModeEnqueue); err != nil {
			t.Fatal(err)
		}
		claimed, err := s.ClaimNextTurnAttempt(ctx, f.WorkspaceID, f.AgentID, base, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.FinishAttempt(ctx, f.WorkspaceID, f.CardID, claimed.Attempt.ID, domain.AttemptStatusFailed, "boom", base.Add(30*time.Second)); err != nil {
			t.Fatal(err)
		}
		if created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, base.Add(20*time.Minute), StalledTodoNotifyConfig{}); err != nil || len(created) != 0 {
			t.Fatalf("scan with failed attempt: created=%v err=%v", created, err)
		}
		if got := stalledTurnCount(t, s, mainChatID); got != 0 {
			t.Fatalf("stalled callbacks for failed attempt = %d, want 0", got)
		}
	})
}

func TestStalledTodoSkipsReviewAndNonTodoCards(t *testing.T) {
	t.Run("todo moved to review", func(t *testing.T) {
		s := requireIntegration(t)
		f := newFixture(t, s, domain.CardKindTodo)
		ctx := context.Background()
		mainChatID := ensureStalledMainChat(t, s, f)
		if err := s.MoveTodo(ctx, f.WorkspaceID, f.CardID, f.AgentID, domain.TodoStateWorking); err != nil {
			t.Fatal(err)
		}
		_, finishedAt := completeStalledAttempt(t, s, f, f.CardID, stalledSummaryMessage(), "stalled-review")
		if _, err := s.ConfirmCard(ctx, ConfirmCardParams{
			WorkspaceID: f.WorkspaceID, CardID: f.CardID, SourceID: f.AgentID,
			Content: "verified", IdempotencyKey: "stalled-review-confirm",
		}); err != nil {
			t.Fatal(err)
		}
		if created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, finishedAt.Add(16*time.Minute), StalledTodoNotifyConfig{}); err != nil || len(created) != 0 {
			t.Fatalf("scan for review card: created=%v err=%v", created, err)
		}
		if got := stalledTurnCount(t, s, mainChatID); got != 0 {
			t.Fatalf("stalled callbacks for review card = %d, want 0", got)
		}
	})

	t.Run("ongoing card", func(t *testing.T) {
		s := requireIntegration(t)
		f := newFixture(t, s, domain.CardKindOngoing)
		ctx := context.Background()
		mainChatID := ensureStalledMainChat(t, s, f)
		_, finishedAt := completeStalledAttempt(t, s, f, f.CardID, stalledSummaryMessage(), "stalled-ongoing")
		if created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, finishedAt.Add(16*time.Minute), StalledTodoNotifyConfig{}); err != nil || len(created) != 0 {
			t.Fatalf("scan for ongoing card: created=%v err=%v", created, err)
		}
		if got := stalledTurnCount(t, s, mainChatID); got != 0 {
			t.Fatalf("stalled callbacks for ongoing card = %d, want 0", got)
		}
	})

	t.Run("discussion card", func(t *testing.T) {
		s := requireIntegration(t)
		f := newFixture(t, s, domain.CardKindTodo)
		ctx := context.Background()
		mainChatID := ensureStalledMainChat(t, s, f)
		discussion, err := s.CreateAgentDiscussion(ctx, AgentDiscussionCreateParams{
			WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID, SourceID: f.AgentID,
			IdempotencyKey: "stalled-discussion",
		})
		if err != nil {
			t.Fatal(err)
		}
		_, finishedAt := completeStalledAttempt(t, s, f, discussion.Card.ID, stalledSummaryMessage(), "stalled-discussion-turn")
		if created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, finishedAt.Add(16*time.Minute), StalledTodoNotifyConfig{}); err != nil || len(created) != 0 {
			t.Fatalf("scan for discussion card: created=%v err=%v", created, err)
		}
		if got := stalledTurnCount(t, s, mainChatID); got != 0 {
			t.Fatalf("stalled callbacks for discussion card = %d, want 0", got)
		}
		if got := stalledTurnCount(t, s, discussion.Card.ID); got != 0 {
			t.Fatalf("stalled callbacks on discussion card = %d, want 0", got)
		}
	})
}

func TestStalledTodoSkipsRepliesThatWaitForUser(t *testing.T) {
	t.Run("text ending with a question", func(t *testing.T) {
		s := requireIntegration(t)
		f := newFixture(t, s, domain.CardKindTodo)
		ctx := context.Background()
		mainChatID := ensureStalledMainChat(t, s, f)
		if err := s.MoveTodo(ctx, f.WorkspaceID, f.CardID, f.AgentID, domain.TodoStateWorking); err != nil {
			t.Fatal(err)
		}
		question := ReplyMessage{Type: "text", Content: "日志看完了，要我直接重启线上服务吗？", EndTurn: true}
		_, finishedAt := completeStalledAttempt(t, s, f, f.CardID, question, "stalled-question")
		if created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, finishedAt.Add(16*time.Minute), StalledTodoNotifyConfig{}); err != nil || len(created) != 0 {
			t.Fatalf("scan for question reply: created=%v err=%v", created, err)
		}
		if got := stalledTurnCount(t, s, mainChatID); got != 0 {
			t.Fatalf("stalled callbacks for question reply = %d, want 0", got)
		}
	})

	t.Run("choice widget reply", func(t *testing.T) {
		s := requireIntegration(t)
		f := newFixture(t, s, domain.CardKindTodo)
		ctx := context.Background()
		mainChatID := ensureStalledMainChat(t, s, f)
		if err := s.MoveTodo(ctx, f.WorkspaceID, f.CardID, f.AgentID, domain.TodoStateWorking); err != nil {
			t.Fatal(err)
		}
		choice := ReplyMessage{
			Type: "choice", EndTurn: true,
			Widget: &ChoiceWidget{
				Question: "现在重启还是稍后？",
				Options: []ChoiceOption{
					{Value: "now", Label: "现在重启"},
					{Value: "later", Label: "稍后再说"},
				},
			},
		}
		_, finishedAt := completeStalledAttempt(t, s, f, f.CardID, choice, "stalled-choice")
		if created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, finishedAt.Add(16*time.Minute), StalledTodoNotifyConfig{}); err != nil || len(created) != 0 {
			t.Fatalf("scan for choice reply: created=%v err=%v", created, err)
		}
		if got := stalledTurnCount(t, s, mainChatID); got != 0 {
			t.Fatalf("stalled callbacks for choice reply = %d, want 0", got)
		}
	})

	t.Run("inline question followed by a conclusion still notifies", func(t *testing.T) {
		s := requireIntegration(t)
		f := newFixture(t, s, domain.CardKindTodo)
		ctx := context.Background()
		mainChatID := ensureStalledMainChat(t, s, f)
		if err := s.MoveTodo(ctx, f.WorkspaceID, f.CardID, f.AgentID, domain.TodoStateWorking); err != nil {
			t.Fatal(err)
		}
		reply := ReplyMessage{Type: "text", Content: "为什么会超时？原因已经写在上面了。\n下一步恢复原配置即可。", EndTurn: true}
		_, finishedAt := completeStalledAttempt(t, s, f, f.CardID, reply, "stalled-inline-question")
		created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, finishedAt.Add(16*time.Minute), StalledTodoNotifyConfig{})
		if err != nil || len(created) != 1 {
			t.Fatalf("scan for conclusion reply: created=%v err=%v", created, err)
		}
		if got := stalledTurnCount(t, s, mainChatID); got != 1 {
			t.Fatalf("stalled callbacks for conclusion reply = %d, want 1", got)
		}
	})
}

func TestStalledTodoRoutesToSourceDiscussionOrFallback(t *testing.T) {
	t.Run("source discussion wins over main chat", func(t *testing.T) {
		s := requireIntegration(t)
		f := newFixture(t, s, domain.CardKindTodo)
		ctx := context.Background()
		mainChatID := ensureStalledMainChat(t, s, f)
		discussion, err := s.CreateAgentDiscussion(ctx, AgentDiscussionCreateParams{
			WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID, SourceID: f.AgentID,
			IdempotencyKey: "stalled-source-discussion",
		})
		if err != nil {
			t.Fatal(err)
		}
		card, err := s.CreateTodoCard(
			ctx, f.WorkspaceID, f.ProjectID, f.HumanID,
			"派生任务", "", uuid.NullUUID{UUID: discussion.Card.ID, Valid: true}, 1,
		)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.MoveTodo(ctx, f.WorkspaceID, card.ID, f.AgentID, domain.TodoStateWorking); err != nil {
			t.Fatal(err)
		}
		_, finishedAt := completeStalledAttempt(t, s, f, card.ID, stalledSummaryMessage(), "stalled-source")
		created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, finishedAt.Add(16*time.Minute), StalledTodoNotifyConfig{})
		if err != nil || len(created) != 1 {
			t.Fatalf("scan with source discussion: created=%v err=%v", created, err)
		}
		if got := stalledTurnCount(t, s, discussion.Card.ID); got != 1 {
			t.Fatalf("stalled callbacks on source discussion = %d, want 1", got)
		}
		if got := stalledTurnCount(t, s, mainChatID); got != 0 {
			t.Fatalf("stalled callbacks on main chat = %d, want 0", got)
		}
		if content := stalledTurnContent(t, s, discussion.Card.ID); !strings.Contains(content, card.ID.String()) {
			t.Fatalf("source discussion callback missing card id: %s", content)
		}
	})

	t.Run("fallback discussion is used when project has no main chat", func(t *testing.T) {
		s := requireIntegration(t)
		f := newFixture(t, s, domain.CardKindTodo)
		ctx := context.Background()
		fallback, err := s.CreateAgentDiscussion(ctx, AgentDiscussionCreateParams{
			WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID, SourceID: f.AgentID,
			IdempotencyKey: "stalled-fallback-discussion",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.MoveTodo(ctx, f.WorkspaceID, f.CardID, f.AgentID, domain.TodoStateWorking); err != nil {
			t.Fatal(err)
		}
		_, finishedAt := completeStalledAttempt(t, s, f, f.CardID, stalledSummaryMessage(), "stalled-fallback")
		scanAt := finishedAt.Add(16 * time.Minute)

		// 没有主聊天也没有兜底目标：静默跳过，不报错。
		created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, scanAt, StalledTodoNotifyConfig{})
		if err != nil || len(created) != 0 {
			t.Fatalf("scan without any discussion target: created=%v err=%v", created, err)
		}
		if got := stalledTurnCount(t, s, fallback.Card.ID); got != 0 {
			t.Fatalf("stalled callbacks on fallback before config = %d, want 0", got)
		}

		created, err = s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, scanAt, StalledTodoNotifyConfig{
			FallbackDiscussionID: fallback.Card.ID,
		})
		if err != nil || len(created) != 1 {
			t.Fatalf("scan with fallback discussion: created=%v err=%v", created, err)
		}
		if got := stalledTurnCount(t, s, fallback.Card.ID); got != 1 {
			t.Fatalf("stalled callbacks on fallback = %d, want 1", got)
		}
		if content := stalledTurnContent(t, s, fallback.Card.ID); !strings.Contains(content, f.CardID.String()) {
			t.Fatalf("fallback callback missing card id: %s", content)
		}
	})
}

func TestStalledTodoIgnoresRoundsOlderThanNotifyMaxAge(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindTodo)
	ctx := context.Background()
	mainChatID := ensureStalledMainChat(t, s, f)
	if err := s.MoveTodo(ctx, f.WorkspaceID, f.CardID, f.AgentID, domain.TodoStateWorking); err != nil {
		t.Fatal(err)
	}
	_, finishedAt := completeStalledAttempt(t, s, f, f.CardID, stalledSummaryMessage(), "stalled-old")
	created, err := s.ProcessStalledWorkingTodos(ctx, f.WorkspaceID, finishedAt.Add(25*time.Hour), StalledTodoNotifyConfig{})
	if err != nil || len(created) != 0 {
		t.Fatalf("scan of an old round: created=%v err=%v", created, err)
	}
	if got := stalledTurnCount(t, s, mainChatID); got != 0 {
		t.Fatalf("stalled callbacks for an old round = %d, want 0", got)
	}
}
