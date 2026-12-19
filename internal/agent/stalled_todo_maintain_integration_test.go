package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/agentartifact"
	"github.com/uvwt/CycleDock/internal/agentsession"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/store"
)

// TestDispatcherMaintainNotifiesStalledTodoOnce 验证生产接线：维护循环会对静置期满的 working Todo
// 向主聊天补发一次提醒，且不改卡片状态、重复维护不重复通知。
func TestDispatcherMaintainNotifiesStalledTodoOnce(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Stalled Todo Workspace")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Stalled Project", "")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Alice")
	if err != nil {
		t.Fatal(err)
	}
	agentSource, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindCycleAgent, "Cycle Agent")
	if err != nil {
		t.Fatal(err)
	}
	mainChat, _, err := dataStore.EnsureMainDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}
	card, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID, "停住的排查", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := dataStore.MoveTodo(ctx, workspace.ID, card.ID, agentSource.ID, domain.TodoStateWorking); err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CreateHumanTurn(
		ctx, workspace.ID, card.ID, human.ID, "先排查一下", "stalled-maintain-turn", domain.DispatchModeEnqueue,
	); err != nil {
		t.Fatal(err)
	}
	startedAt := time.Now().UTC().Add(-20 * time.Minute)
	claimed, err := dataStore.ClaimCardTurnAttempt(ctx, workspace.ID, card.ID, agentSource.ID, startedAt, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
		WorkspaceID: workspace.ID, CardID: card.ID,
		AttemptID: claimed.Attempt.ID, RunnerSourceID: agentSource.ID,
		Message:        store.ReplyMessage{Type: "text", Content: "排查完了，下一步继续。", EndTurn: true},
		IdempotencyKey: "stalled-maintain-reply",
	}); err != nil {
		t.Fatal(err)
	}
	finishedAt := startedAt.Add(30 * time.Second)
	if err := dataStore.CompleteAttempt(ctx, workspace.ID, card.ID, claimed.Attempt.ID, agentSource.ID, finishedAt); err != nil {
		t.Fatal(err)
	}
	// 写入数据库时用的是真实墙钟；把这张卡片的所有时间戳回拨到轮次结束时刻，
	// 等价于「轮次结束已久且期间没有任何新活动」。
	for _, stmt := range []string{
		`UPDATE events SET created_at=$3 WHERE workspace_id=$1 AND card_id=$2`,
		`UPDATE card_turns SET created_at=$3 WHERE workspace_id=$1 AND card_id=$2`,
		`UPDATE cards SET updated_at=$3 WHERE workspace_id=$1 AND id=$2`,
	} {
		if _, err := pool.Exec(ctx, stmt, workspace.ID, card.ID, finishedAt); err != nil {
			t.Fatalf("backdate %q: %v", stmt, err)
		}
	}

	dispatcher := NewDispatcher(dataStore, modelclient.New(), nil, DispatcherConfig{
		PollInterval:     25 * time.Millisecond,
		MaintenanceEvery: 50 * time.Millisecond,
		SessionService:   agentsession.NewPostgresService(pool),
		ArtifactService:  agentartifact.NewPostgresService(pool),
	})
	if err := dispatcher.maintain(ctx); err != nil {
		t.Fatalf("maintain: %v", err)
	}
	if err := dispatcher.maintain(ctx); err != nil {
		t.Fatalf("second maintain: %v", err)
	}

	var count int
	var content string
	if err := pool.QueryRow(ctx, `
		SELECT count(*), COALESCE(MAX(content), '') FROM card_turns
		WHERE card_id=$1 AND idempotency_key LIKE 'supervisor-callback:%:stalled:%'
	`, mainChat.ID).Scan(&count, &content); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("main chat stalled callbacks = %d, want 1", count)
	}
	if !strings.Contains(content, card.ID.String()) || !strings.Contains(content, "outcome=stalled") {
		t.Fatalf("stalled callback content = %q", content)
	}
	var todoState string
	if err := pool.QueryRow(ctx, `SELECT todo_state FROM cards WHERE id=$1`, card.ID).Scan(&todoState); err != nil || todoState != "working" {
		t.Fatalf("todo_state=%q err=%v, want working", todoState, err)
	}
}
