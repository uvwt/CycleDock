package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
)

// TestListProjectRecentChats_OnlyOwnLastHumanMessage 覆盖快速切换「最近聊过」的数据来源：
// 只认当前登录用户本人真正发过的消息，每个会话只留最后一条；
// 定时巡检多轮自动报告、Agent 输出、系统推进、别人的发言、别的项目的会话和已取消的排队输入，
// 都不能顶排序或盖预览。
func TestListProjectRecentChats_OnlyOwnLastHumanMessage(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindTodo)
	ctx := context.Background()

	otherHuman, err := s.CreateSource(ctx, f.WorkspaceID, domain.SourceKindHuman, "Other Human")
	if err != nil {
		t.Fatal(err)
	}
	ongoingCard, err := s.CreateOngoingCard(
		ctx, f.WorkspaceID, f.ProjectID, f.HumanID, "定时巡检卡", "", uuid.NullUUID{},
	)
	if err != nil {
		t.Fatal(err)
	}
	discussionCard, err := s.CreateDiscussion(ctx, f.WorkspaceID, f.ProjectID, f.HumanID)
	if err != nil {
		t.Fatal(err)
	}
	otherProject, err := s.CreateProject(ctx, f.WorkspaceID, "Other Project", "")
	if err != nil {
		t.Fatal(err)
	}
	otherProjectCard, err := s.CreateTodoCard(
		ctx, f.WorkspaceID, otherProject.ID, f.HumanID, "别的项目", "", uuid.NullUUID{}, 1,
	)
	if err != nil {
		t.Fatal(err)
	}

	base := time.Date(2026, 5, 8, 9, 0, 0, 0, time.UTC)

	// 三类会话各一条本人发言，时间刻意错开，用来验证按本人发言时间倒序。
	createHumanTurnAt(t, s, f.WorkspaceID, f.HumanID, f.CardID, "待办：先把这条改完", "recent-todo-1", base.Add(10*time.Minute))
	ongoingTurn := createHumanTurnAt(t, s, f.WorkspaceID, f.HumanID, ongoingCard.ID, "定时卡：今天只想看价格", "recent-ongoing-1", base.Add(20*time.Minute))
	createHumanTurnAt(t, s, f.WorkspaceID, f.HumanID, discussionCard.ID, "讨论：再聊聊计划", "recent-discussion-1", base.Add(30*time.Minute))
	createHumanTurnAt(t, s, f.WorkspaceID, f.HumanID, otherProjectCard.ID, "别的项目里的发言", "recent-other-project", base.Add(35*time.Minute))

	chats, err := s.ListProjectRecentChats(ctx, f.WorkspaceID, f.ProjectID, f.HumanID, 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(chats) != 3 {
		t.Fatalf("预期只有本项目 3 个会话，实际 %d：%+v", len(chats), chats)
	}
	if chats[0].CardID != discussionCard.ID || chats[1].CardID != ongoingCard.ID || chats[2].CardID != f.CardID {
		t.Fatalf("本人发言时间倒序不成立，实际 %v",
			[]uuid.UUID{chats[0].CardID, chats[1].CardID, chats[2].CardID})
	}
	if chats[1].Content != "定时卡：今天只想看价格" {
		t.Fatalf("预览应等于本人那条发言，实际 %q", chats[1].Content)
	}
	if !chats[1].CreatedAt.Time.Equal(base.Add(20 * time.Minute)) {
		t.Fatalf("预览时间应取本人发言时间，实际 %v", chats[1].CreatedAt.Time)
	}
	if chats[1].MessageID != ongoingTurn.EventID {
		t.Fatalf("定位点应指向本人那条发言的事件，实际 %s", chats[1].MessageID)
	}

	// 定时巡检跑了好几轮、Agent 也发了消息、系统还推进过：排序与预览都必须原地不动。
	schedule, err := s.CreateSchedule(
		ctx, f.WorkspaceID, ongoingCard.ID,
		domain.ScheduleRule{Frequency: domain.ScheduleDaily, Hour: 9, Minute: 0, Timezone: "Asia/Shanghai"},
		base,
	)
	if err != nil {
		t.Fatal(err)
	}
	for i, at := range []time.Time{base.Add(40 * time.Minute), base.Add(50 * time.Minute)} {
		if _, err := s.CreateScheduleTurn(ctx, f.WorkspaceID, schedule.ID, at, "自动化巡检报告"); err != nil {
			t.Fatalf("第 %d 轮定时轮入队失败: %v", i+1, err)
		}
	}
	if _, err := s.CreateSystemTurn(ctx, f.WorkspaceID, ongoingCard.ID, f.AgentID, "系统推进下一轮", "recent-system-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AddAgentComment(ctx, f.WorkspaceID, ongoingCard.ID, f.AgentID, "Agent 的巡检结论", "recent-agent-1"); err != nil {
		t.Fatal(err)
	}
	// 这些非本人来源的时间戳比本人发言都新，仍然不能顶排序。
	if _, err := s.pool.Exec(ctx, `
		UPDATE card_turns SET created_at = $2
		WHERE workspace_id = $1 AND card_id = $3 AND source <> 'human'
	`, f.WorkspaceID, base.Add(70*time.Minute), ongoingCard.ID); err != nil {
		t.Fatal(err)
	}

	chats, err = s.ListProjectRecentChats(ctx, f.WorkspaceID, f.ProjectID, f.HumanID, 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(chats) != 3 {
		t.Fatalf("自动巡检后会话数不应变化，实际 %d: %+v", len(chats), chats)
	}
	if chats[0].CardID != discussionCard.ID || chats[1].CardID != ongoingCard.ID || chats[2].CardID != f.CardID {
		t.Fatalf("自动巡检后排序被顶掉了，实际 %v",
			[]uuid.UUID{chats[0].CardID, chats[1].CardID, chats[2].CardID})
	}
	if chats[1].Content != "定时卡：今天只想看价格" || chats[1].MessageID != ongoingTurn.EventID {
		t.Fatalf("自动巡检覆盖了预览或定位点，实际 %q / %s", chats[1].Content, chats[1].MessageID)
	}

	// 别人在同项目里的发言：既不能进当前用户列表，也不能顶掉当前用户的预览。
	createHumanTurnAt(t, s, f.WorkspaceID, otherHuman.ID, f.CardID, "别人的补充说明", "recent-other-human", base.Add(80*time.Minute))
	chats, err = s.ListProjectRecentChats(ctx, f.WorkspaceID, f.ProjectID, f.HumanID, 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(chats) != 3 || chats[2].CardID != f.CardID || chats[2].Content != "待办：先把这条改完" {
		t.Fatalf("别人的发言污染了当前用户的列表：%+v", chats)
	}
	otherChats, err := s.ListProjectRecentChats(ctx, f.WorkspaceID, f.ProjectID, otherHuman.ID, 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(otherChats) != 1 || otherChats[0].CardID != f.CardID || otherChats[0].Content != "别人的补充说明" {
		t.Fatalf("另一个成员应只看到自己的发言：%+v", otherChats)
	}

	// 本人再发言：该会话升到第一位、预览同步更新，并且仍然只有一行。
	createHumanTurnAt(t, s, f.WorkspaceID, f.HumanID, f.CardID, "待办：再来一条新的", "recent-todo-2", base.Add(90*time.Minute))
	chats, err = s.ListProjectRecentChats(ctx, f.WorkspaceID, f.ProjectID, f.HumanID, 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(chats) != 3 || chats[0].CardID != f.CardID || chats[0].Content != "待办：再来一条新的" {
		t.Fatalf("本人再发言没有升到首位或出现重复行：%+v", chats)
	}

	// 被取消的排队输入从未真正发出：不新增行，也不改变预览。
	cancelled := createHumanTurnAt(t, s, f.WorkspaceID, f.HumanID, discussionCard.ID, "这条会被取消", "recent-cancel-1", base.Add(100*time.Minute))
	if err := s.CancelPendingTurn(ctx, f.WorkspaceID, discussionCard.ID, cancelled.TurnID, f.HumanID, "用户自己撤回"); err != nil {
		t.Fatal(err)
	}
	chats, err = s.ListProjectRecentChats(ctx, f.WorkspaceID, f.ProjectID, f.HumanID, 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(chats) != 3 {
		t.Fatalf("取消的排队输入不应进入列表：%+v", chats)
	}
	for _, chat := range chats {
		if chat.CardID == discussionCard.ID && chat.Content != "讨论：再聊聊计划" {
			t.Fatalf("取消的排队输入覆盖了预览：%q", chat.Content)
		}
	}

	// limit 生效：只要最近 2 条。
	limited, err := s.ListProjectRecentChats(ctx, f.WorkspaceID, f.ProjectID, f.HumanID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(limited) != 2 || limited[0].CardID != f.CardID {
		t.Fatalf("limit 未生效：%+v", limited)
	}
}

// createHumanTurnAt 建一条真人发言，并把 Turn 时间钉到指定时刻，
// 这样测试不必依赖真实时钟也能验证「按本人最后发言时间倒序」。
func createHumanTurnAt(
	t *testing.T,
	s *Store,
	workspaceID, humanID, cardID uuid.UUID,
	content, idempotencyKey string,
	at time.Time,
) SubmitSessionCommentResult {
	t.Helper()
	result, err := s.SubmitSessionComment(context.Background(), SubmitSessionCommentParams{
		WorkspaceID:    workspaceID,
		CardID:         cardID,
		AuthorSourceID: humanID,
		Content:        content,
		IdempotencyKey: idempotencyKey,
		DispatchMode:   domain.DispatchModeEnqueue,
	})
	if err != nil {
		t.Fatalf("写本人发言失败: %v", err)
	}
	if _, err := s.pool.Exec(context.Background(),
		`UPDATE card_turns SET created_at = $2 WHERE workspace_id = $1 AND id = $3`,
		workspaceID, at.UTC(), result.TurnID,
	); err != nil {
		t.Fatalf("调整 Turn 时间失败: %v", err)
	}
	return result
}
