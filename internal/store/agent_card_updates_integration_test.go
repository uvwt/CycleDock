package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
)

func TestUpdateCardFromAgentAttempt_RespectsDomainAndScopeBoundaries(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindTodo)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	mainDiscussion, _, err := s.EnsureMainDiscussion(ctx, f.WorkspaceID, f.ProjectID, f.HumanID)
	if err != nil {
		t.Fatal(err)
	}
	subDiscussion, err := s.CreateDiscussion(ctx, f.WorkspaceID, f.ProjectID, f.HumanID)
	if err != nil {
		t.Fatal(err)
	}
	ongoingCard, err := s.CreateOngoingCard(ctx, f.WorkspaceID, f.ProjectID, f.HumanID, "长期监控", "巡检日志", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.CreateHumanTurn(ctx, f.WorkspaceID, f.CardID, f.HumanID, "更新卡片信息", "turn-update-card", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	claim, err := s.ClaimNextTurnAttempt(ctx, f.WorkspaceID, f.AgentID, now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 修改当前 Todo 卡片标题、描述、置顶、确认阈值及状态（todo -> working）
	newTitle := "整理后的待办标题"
	newDesc := "已补充明确验收口径"
	pinTrue := true
	reqConfirm := int32(2)
	workingState := domain.TodoStateWorking

	todoRes, err := s.UpdateCardFromAgentAttempt(ctx, UpdateCardFromAttemptParams{
		WorkspaceID:           f.WorkspaceID,
		AttemptCardID:         f.CardID,
		AttemptID:             claim.Attempt.ID,
		RunnerSourceID:        f.AgentID,
		TargetCardID:          f.CardID,
		Title:                 &newTitle,
		Description:           &newDesc,
		Pinned:                &pinTrue,
		RequiredConfirmations: &reqConfirm,
		TodoState:             &workingState,
		Now:                   now,
	})
	if err != nil {
		t.Fatalf("update current todo card: %v", err)
	}
	if !todoRes.Changed || !todoRes.StatusChanged {
		t.Fatalf("expected changed=true statusChanged=true, got %+v", todoRes)
	}
	if todoRes.Card.Title != newTitle ||
		todoRes.Card.Description != newDesc ||
		!todoRes.Card.PinnedAt.Valid ||
		todoRes.Card.RequiredConfirmations != 2 ||
		todoRes.Card.TodoState.String != string(domain.TodoStateWorking) {
		t.Fatalf("unexpected updated todo card: %+v", todoRes.Card)
	}

	// 2. 禁止 Agent 直接把 Todo 置为 review 或 done
	reviewState := domain.TodoStateReview
	if _, err := s.UpdateCardFromAgentAttempt(ctx, UpdateCardFromAttemptParams{
		WorkspaceID:    f.WorkspaceID,
		AttemptCardID:  f.CardID,
		AttemptID:      claim.Attempt.ID,
		RunnerSourceID: f.AgentID,
		TargetCardID:   f.CardID,
		TodoState:      &reviewState,
		Now:            now,
	}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition when moving todo directly to review, got %v", err)
	}

	doneState := domain.TodoStateDone
	if _, err := s.UpdateCardFromAgentAttempt(ctx, UpdateCardFromAttemptParams{
		WorkspaceID:    f.WorkspaceID,
		AttemptCardID:  f.CardID,
		AttemptID:      claim.Attempt.ID,
		RunnerSourceID: f.AgentID,
		TargetCardID:   f.CardID,
		TodoState:      &doneState,
		Now:            now,
	}); !errors.Is(err, domain.ErrHumanRequired) {
		t.Fatalf("expected ErrHumanRequired when moving todo to done, got %v", err)
	}

	// 3. 修改同工作区内的长期 Ongoing 卡片（标题、描述、暂停与重新激活）
	ongoingApproval, err := s.CreateToolApproval(ctx, CreateToolApprovalParams{
		WorkspaceID: f.WorkspaceID,
		CardID:      ongoingCard.ID,
		ToolCallID:  "call-ongoing-" + uuid.NewString(),
		ToolName:    "exec_command",
		Arguments:   map[string]any{"cmd": "systemctl restart demo"},
		RiskLevel:   "high",
		Reversible:  true,
		Reason:      "重启服务需确认",
	})
	if err != nil {
		t.Fatalf("create ongoing pending approval: %v", err)
	}
	ongoingTitle := "长期监控（已更新）"
	ongoingDesc := "每小时检查队列堆积"
	pausedState := domain.OngoingStatePaused
	ongoingRes, err := s.UpdateCardFromAgentAttempt(ctx, UpdateCardFromAttemptParams{
		WorkspaceID:    f.WorkspaceID,
		AttemptCardID:  f.CardID,
		AttemptID:      claim.Attempt.ID,
		RunnerSourceID: f.AgentID,
		TargetCardID:   ongoingCard.ID,
		Title:          &ongoingTitle,
		Description:    &ongoingDesc,
		OngoingState:   &pausedState,
		Now:            now,
	})
	if err != nil {
		t.Fatalf("update ongoing card: %v", err)
	}
	if !ongoingRes.Changed || !ongoingRes.StatusChanged ||
		ongoingRes.Card.Title != ongoingTitle ||
		ongoingRes.Card.OngoingState.String != string(domain.OngoingStatePaused) {
		t.Fatalf("unexpected ongoing card result: %+v", ongoingRes)
	}
	gotOngoingApproval, err := s.GetToolApproval(ctx, f.WorkspaceID, ongoingCard.ID, ongoingApproval.ID)
	if err != nil {
		t.Fatalf("get ongoing approval: %v", err)
	}
	if gotOngoingApproval.Status != string(domain.ToolApprovalStatusSuperseded) {
		t.Fatalf("ongoing approval status=%q want superseded", gotOngoingApproval.Status)
	}

	activeState := domain.OngoingStateActive
	reactivated, err := s.UpdateCardFromAgentAttempt(ctx, UpdateCardFromAttemptParams{
		WorkspaceID:    f.WorkspaceID,
		AttemptCardID:  f.CardID,
		AttemptID:      claim.Attempt.ID,
		RunnerSourceID: f.AgentID,
		TargetCardID:   ongoingCard.ID,
		OngoingState:   &activeState,
		Now:            now.Add(5 * time.Minute),
	})
	if err != nil || reactivated.Card.OngoingState.String != string(domain.OngoingStateActive) {
		t.Fatalf("reactivate ongoing card: res=%+v err=%v", reactivated, err)
	}

	// 4. 修改普通 Discussion（允许更新标题和归档），但严禁修改项目主讨论
	discApproval, err := s.CreateToolApproval(ctx, CreateToolApprovalParams{
		WorkspaceID: f.WorkspaceID,
		CardID:      subDiscussion.ID,
		ToolCallID:  "call-disc-" + uuid.NewString(),
		ToolName:    "exec_command",
		Arguments:   map[string]any{"cmd": "rm -rf /tmp/disc"},
		RiskLevel:   "high",
		Reversible:  false,
		Reason:      "清理目录需确认",
	})
	if err != nil {
		t.Fatalf("create discussion pending approval: %v", err)
	}
	discTitle := "归档前的专题讨论"
	archivedDisc := domain.DiscussionStateArchived
	discRes, err := s.UpdateCardFromAgentAttempt(ctx, UpdateCardFromAttemptParams{
		WorkspaceID:     f.WorkspaceID,
		AttemptCardID:   f.CardID,
		AttemptID:       claim.Attempt.ID,
		RunnerSourceID:  f.AgentID,
		TargetCardID:    subDiscussion.ID,
		Title:           &discTitle,
		DiscussionState: &archivedDisc,
		Now:             now,
	})
	if err != nil {
		t.Fatalf("update regular discussion card: %v", err)
	}
	if discRes.Card.Title != discTitle || discRes.Card.DiscussionState.String != string(domain.DiscussionStateArchived) {
		t.Fatalf("unexpected discussion card result: %+v", discRes.Card)
	}
	gotDiscApproval, err := s.GetToolApproval(ctx, f.WorkspaceID, subDiscussion.ID, discApproval.ID)
	if err != nil {
		t.Fatalf("get discussion approval: %v", err)
	}
	if gotDiscApproval.Status != string(domain.ToolApprovalStatusSuperseded) {
		t.Fatalf("discussion approval status=%q want superseded", gotDiscApproval.Status)
	}

	if _, err := s.UpdateCardFromAgentAttempt(ctx, UpdateCardFromAttemptParams{
		WorkspaceID:    f.WorkspaceID,
		AttemptCardID:  f.CardID,
		AttemptID:      claim.Attempt.ID,
		RunnerSourceID: f.AgentID,
		TargetCardID:   mainDiscussion.ID,
		Title:          &discTitle,
		Now:            now,
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict when mutating main discussion, got %v", err)
	}

	// 5. 跨 Workspace 卡片不可见/不可改
	otherWS, err := s.CreateWorkspace(ctx, "Other WS")
	if err != nil {
		t.Fatal(err)
	}
	otherHuman, err := s.CreateSource(ctx, otherWS.ID, domain.SourceKindHuman, "Other Human")
	if err != nil {
		t.Fatal(err)
	}
	otherProj, err := s.CreateProject(ctx, otherWS.ID, "Other Proj", "")
	if err != nil {
		t.Fatal(err)
	}
	otherTodo, err := s.CreateTodoCard(ctx, otherWS.ID, otherProj.ID, otherHuman.ID, "Foreign Todo", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateCardFromAgentAttempt(ctx, UpdateCardFromAttemptParams{
		WorkspaceID:    f.WorkspaceID,
		AttemptCardID:  f.CardID,
		AttemptID:      claim.Attempt.ID,
		RunnerSourceID: f.AgentID,
		TargetCardID:   otherTodo.ID,
		Title:          &newTitle,
		Now:            now,
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-workspace target card, got %v", err)
	}

	// 6. Attempt 结束后（completed/superseded）拒绝滞后写操作
	if err := s.CompleteAttempt(ctx, f.WorkspaceID, f.CardID, claim.Attempt.ID, f.AgentID, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	lateTitle := "滞后覆盖"
	if _, err := s.UpdateCardFromAgentAttempt(ctx, UpdateCardFromAttemptParams{
		WorkspaceID:    f.WorkspaceID,
		AttemptCardID:  f.CardID,
		AttemptID:      claim.Attempt.ID,
		RunnerSourceID: f.AgentID,
		TargetCardID:   f.CardID,
		Title:          &lateTitle,
		Now:            now.Add(2 * time.Minute),
	}); !errors.Is(err, domain.ErrAttemptNotCurrent) {
		t.Fatalf("expected ErrAttemptNotCurrent for finished attempt, got %v", err)
	}
}

// TestUpdateCardFromAgentAttempt_主聊天只允许当前会话更新描述 覆盖主聊天描述放行后的权限边界：
// 自己的会话只改描述成功、受保护字段与混合修改整单拒绝、跨卡写主聊天拒绝、其他卡不回归。
func TestUpdateCardFromAgentAttempt_主聊天只允许当前会话更新描述(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindTodo)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	mainDiscussion, _, err := s.EnsureMainDiscussion(ctx, f.WorkspaceID, f.ProjectID, f.HumanID)
	if err != nil {
		t.Fatal(err)
	}

	// 模拟 Agent 正在主聊天自己的会话里执行：主聊天里有一轮待认领的 Turn。
	if _, err := s.CreateHumanTurn(ctx, f.WorkspaceID, mainDiscussion.ID, f.HumanID, "把已确认结论写进描述", "turn-main-chat-description", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	mainClaim, err := s.ClaimNextTurnAttempt(ctx, f.WorkspaceID, f.AgentID, now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if mainClaim.Attempt.CardID != mainDiscussion.ID {
		t.Fatalf("expected claim on main discussion, got %s", mainClaim.Attempt.CardID)
	}
	// 省略 card_id 与显式传同一个 Card ID 在工具层是同一个目标，这里按显式同卡 ID 覆盖。
	mainUpdate := func(params UpdateCardFromAttemptParams) (UpdateCardFromAttemptResult, error) {
		params.WorkspaceID = f.WorkspaceID
		params.AttemptCardID = mainDiscussion.ID
		params.AttemptID = mainClaim.Attempt.ID
		params.RunnerSourceID = f.AgentID
		params.TargetCardID = mainDiscussion.ID
		params.Now = now
		return s.UpdateCardFromAgentAttempt(ctx, params)
	}

	// 1. 只提交描述：成功，且标题、置顶、生命周期都保持原样。
	handoffNote := "已确认：主聊天描述允许 Agent 更新\n进展：边界校验通过\n下一步：浏览器验收"
	res, err := mainUpdate(UpdateCardFromAttemptParams{Description: &handoffNote})
	if err != nil {
		t.Fatalf("update main discussion description: %v", err)
	}
	if !res.Changed || res.StatusChanged {
		t.Fatalf("expected changed=true statusChanged=false, got %+v", res)
	}
	if res.Card.Description != handoffNote {
		t.Fatalf("description=%q want %q", res.Card.Description, handoffNote)
	}
	if res.Card.Title != mainDiscussion.Title ||
		res.Card.PinnedAt.Valid != mainDiscussion.PinnedAt.Valid ||
		res.Card.DiscussionState != mainDiscussion.DiscussionState {
		t.Fatalf("更新描述不应顺带改动主聊天其它字段: %+v", res.Card)
	}
	if res.PreviousDescription == nil || *res.PreviousDescription != mainDiscussion.Description {
		t.Fatalf("应回传被替换掉的旧描述，got %+v", res.PreviousDescription)
	}

	// 2. 描述与受保护字段混在一次请求里：整单拒绝，不能部分落库。
	mixedDesc := "混合修改里的描述"
	mixedTitle := "Agent 想改主聊天标题"
	if _, err := mainUpdate(UpdateCardFromAttemptParams{Description: &mixedDesc, Title: &mixedTitle}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict for mixed main discussion update, got %v", err)
	}
	reloaded, err := s.GetCard(ctx, f.WorkspaceID, mainDiscussion.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Description != handoffNote || reloaded.Title != mainDiscussion.Title {
		t.Fatalf("混合修改必须整体拒绝，不能部分落库: %+v", reloaded)
	}

	// 2b. 描述与内置 Agent 开关混在一次请求里：整单拒绝；开关单独提交仍按既有语义放行。
	disabled := false
	if _, err := mainUpdate(UpdateCardFromAttemptParams{Description: &mixedDesc, BuiltInAgentEnabled: &disabled}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict when mixing description with builtin_agent_enabled, got %v", err)
	}
	if afterMix, err := s.GetCard(ctx, f.WorkspaceID, mainDiscussion.ID); err != nil {
		t.Fatal(err)
	} else if afterMix.Description != handoffNote || afterMix.BuiltinAgentEnabled != mainDiscussion.BuiltinAgentEnabled {
		t.Fatalf("描述与开关混合请求被拒后不应落库: %+v", afterMix)
	}
	toggleRes, err := mainUpdate(UpdateCardFromAttemptParams{BuiltInAgentEnabled: &disabled})
	if err != nil {
		t.Fatalf("单独切换主聊天内置 Agent 开关应保持放行: %v", err)
	}
	if toggleRes.Card.BuiltinAgentEnabled != disabled || toggleRes.Card.Description != handoffNote {
		t.Fatalf("单独切换开关不应改动描述: %+v", toggleRes.Card)
	}
	// 开关会影响后续 Turn 的派发，这里恢复原值，避免污染下面的会话推进断言。
	if mainDiscussion.BuiltinAgentEnabled != disabled {
		restore := mainDiscussion.BuiltinAgentEnabled
		restored, err := mainUpdate(UpdateCardFromAttemptParams{BuiltInAgentEnabled: &restore})
		if err != nil {
			t.Fatalf("恢复主聊天内置 Agent 开关: %v", err)
		}
		if restored.Card.BuiltinAgentEnabled != restore {
			t.Fatalf("恢复后开关状态不符: %+v", restored.Card)
		}
	}

	// 3. 其余受保护字段单独提交同样拒绝。
	archived := domain.DiscussionStateArchived
	pinTrue := true
	for _, test := range []struct {
		name   string
		params UpdateCardFromAttemptParams
	}{
		{name: "title", params: UpdateCardFromAttemptParams{Title: &mixedTitle}},
		{name: "pinned", params: UpdateCardFromAttemptParams{Pinned: &pinTrue}},
		{name: "discussion_state", params: UpdateCardFromAttemptParams{DiscussionState: &archived}},
	} {
		t.Run("protected_"+test.name, func(t *testing.T) {
			if _, err := mainUpdate(test.params); !errors.Is(err, domain.ErrConflict) {
				t.Fatalf("expected ErrConflict when updating %s on main discussion, got %v", test.name, err)
			}
		})
	}

	if err := s.CompleteAttempt(ctx, f.WorkspaceID, mainDiscussion.ID, mainClaim.Attempt.ID, f.AgentID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateHumanTurn(ctx, f.WorkspaceID, mainDiscussion.ID, f.HumanID, "继续", "turn-main-chat-followup", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	next, err := s.ClaimNextTurnAttempt(ctx, f.WorkspaceID, f.AgentID, now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := s.LoadAgentCardContext(ctx, f.WorkspaceID, next.Attempt.ID, f.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.IsMainDiscussion || loaded.CardTurnNumber != 2 || loaded.CardDescription != handoffNote {
		t.Fatalf("next turn loaded wrong description: main=%v turn=%d description=%q", loaded.IsMainDiscussion, loaded.CardTurnNumber, loaded.CardDescription)
	}

	// 4. 跨卡写主聊天：在 Todo 的会话里改主聊天描述必须拒绝。
	if _, err := s.CreateHumanTurn(ctx, f.WorkspaceID, f.CardID, f.HumanID, "顺手改主聊天", "turn-other-card", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	otherClaim, err := s.ClaimNextTurnAttempt(ctx, f.WorkspaceID, f.AgentID, now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if otherClaim.Attempt.CardID != f.CardID {
		t.Fatalf("expected claim on fixture card, got %s", otherClaim.Attempt.CardID)
	}
	crossDesc := "跨卡写入的描述"
	if _, err := s.UpdateCardFromAgentAttempt(ctx, UpdateCardFromAttemptParams{
		WorkspaceID:    f.WorkspaceID,
		AttemptCardID:  f.CardID,
		AttemptID:      otherClaim.Attempt.ID,
		RunnerSourceID: f.AgentID,
		TargetCardID:   mainDiscussion.ID,
		Description:    &crossDesc,
		Now:            now,
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict for cross-card main discussion write, got %v", err)
	}
	if afterCross, err := s.GetCard(ctx, f.WorkspaceID, mainDiscussion.ID); err != nil {
		t.Fatal(err)
	} else if afterCross.Description != handoffNote {
		t.Fatalf("跨卡写入被拒后主聊天描述不应变化: %q", afterCross.Description)
	}

	// 5. 其他卡行为不回归：Todo 仍可同时改标题与描述。
	ownDesc := "普通待办的描述"
	ownTitle := "普通待办的新标题"
	ownRes, err := s.UpdateCardFromAgentAttempt(ctx, UpdateCardFromAttemptParams{
		WorkspaceID:    f.WorkspaceID,
		AttemptCardID:  f.CardID,
		AttemptID:      otherClaim.Attempt.ID,
		RunnerSourceID: f.AgentID,
		TargetCardID:   f.CardID,
		Title:          &ownTitle,
		Description:    &ownDesc,
		Now:            now,
	})
	if err != nil {
		t.Fatalf("update regular discussion card: %v", err)
	}
	if ownRes.Card.Title != ownTitle || ownRes.Card.Description != ownDesc {
		t.Fatalf("unexpected regular discussion result: %+v", ownRes.Card)
	}
}
