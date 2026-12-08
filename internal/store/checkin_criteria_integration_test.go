package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/uvwt/CycleDock/internal/domain"
)

// TestUpdateCardFromAgentAttempt_CheckinCriteriaTurnBoundaries 覆盖「巡检判定条件」的写入边界：
// 未配置的卡允许 AI 首次拟写一次；已配置的卡只有用户轮能改；定时巡检轮一律不能写。
func TestUpdateCardFromAgentAttempt_CheckinCriteriaTurnBoundaries(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindOngoing)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	if _, err := s.CreateHumanTurn(ctx, f.WorkspaceID, f.CardID, f.HumanID, "配置巡检判定条件", "turn-criteria-1", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	claim, err := s.ClaimNextTurnAttempt(ctx, f.WorkspaceID, f.AgentID, now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	base := UpdateCardFromAttemptParams{
		WorkspaceID:    f.WorkspaceID,
		AttemptCardID:  f.CardID,
		AttemptID:      claim.Attempt.ID,
		RunnerSourceID: f.AgentID,
		TargetCardID:   f.CardID,
		Now:            now,
	}

	// 1. 未配置 + 用户轮：AI 首次拟写成功，并真实落库。
	first := "能取到信息就算健康，没发现好价不算异常。"
	base.CheckinCriteria = &first
	base.TurnSource = domain.TurnSourceHuman
	res, err := s.UpdateCardFromAgentAttempt(ctx, base)
	if err != nil {
		t.Fatalf("首次拟写应被允许: %v", err)
	}
	if !res.Changed || !res.Card.CheckinCriteria.Valid || res.Card.CheckinCriteria.String != first {
		t.Fatalf("首次拟写未正确落库: changed=%v criteria=%+v", res.Changed, res.Card.CheckinCriteria)
	}
	loaded, err := s.LoadAgentCardContext(ctx, f.WorkspaceID, claim.Attempt.ID, f.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.CardCheckinCriteria != first {
		t.Fatalf("Agent 上下文应读到已保存条件，实际 %q", loaded.CardCheckinCriteria)
	}

	// 2. 已配置 + 定时巡检轮：改写必须被拒，且库里保持原值。
	challenger := "改成另一句判定标准。"
	base.CheckinCriteria = &challenger
	base.TurnSource = domain.TurnSourceSchedule
	if _, err := s.UpdateCardFromAgentAttempt(ctx, base); !errors.Is(err, domain.ErrCheckinCriteriaLocked) {
		t.Fatalf("定时巡检轮改写应被拒绝，实际 %v", err)
	}
	if card, err := s.GetCard(ctx, f.WorkspaceID, f.CardID); err != nil {
		t.Fatal(err)
	} else if card.CheckinCriteria.String != first {
		t.Fatalf("被拒后条件不应变化，实际 %q", card.CheckinCriteria.String)
	}

	// 3. 已配置 + 普通执行轮：同样不允许顺手改写判定标准。
	base.TurnSource = domain.TurnSourceSystem
	if _, err := s.UpdateCardFromAgentAttempt(ctx, base); !errors.Is(err, domain.ErrCheckinCriteriaLocked) {
		t.Fatalf("普通执行轮改写应被拒绝，实际 %v", err)
	}

	// 4. 已配置 + 用户轮：允许用户明确要求后的修改。
	base.TurnSource = domain.TurnSourceHuman
	res, err = s.UpdateCardFromAgentAttempt(ctx, base)
	if err != nil {
		t.Fatalf("用户轮修改应被允许: %v", err)
	}
	if res.Card.CheckinCriteria.String != challenger {
		t.Fatalf("修改后条件应为 %q，实际 %q", challenger, res.Card.CheckinCriteria.String)
	}

	// 5. 用户轮传空串等于清除，落成 NULL 保持「未配置」语义。
	empty := ""
	base.CheckinCriteria = &empty
	res, err = s.UpdateCardFromAgentAttempt(ctx, base)
	if err != nil {
		t.Fatalf("清除条件应被允许: %v", err)
	}
	if res.Card.CheckinCriteria.Valid {
		t.Fatalf("清除后应为 NULL，实际 %q", res.Card.CheckinCriteria.String)
	}
	loaded, err = s.LoadAgentCardContext(ctx, f.WorkspaceID, claim.Attempt.ID, f.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.CardCheckinCriteria != "" {
		t.Fatalf("清除后上下文应为空串，实际 %q", loaded.CardCheckinCriteria)
	}
}

// TestUpdateCardFromAgentAttempt_CheckinCriteriaRejectsNonOngoingAndTooLong 校验字段本身的约束。
func TestUpdateCardFromAgentAttempt_CheckinCriteriaRejectsNonOngoingAndTooLong(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindTodo)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	if _, err := s.CreateHumanTurn(ctx, f.WorkspaceID, f.CardID, f.HumanID, "普通任务", "turn-criteria-todo", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	claim, err := s.ClaimNextTurnAttempt(ctx, f.WorkspaceID, f.AgentID, now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	criteria := "Todo 卡不该有巡检判定条件。"
	if _, err := s.UpdateCardFromAgentAttempt(ctx, UpdateCardFromAttemptParams{
		WorkspaceID:     f.WorkspaceID,
		AttemptCardID:   f.CardID,
		AttemptID:       claim.Attempt.ID,
		RunnerSourceID:  f.AgentID,
		TargetCardID:    f.CardID,
		CheckinCriteria: &criteria,
		TurnSource:      domain.TurnSourceHuman,
		Now:             now,
	}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("Todo 卡写入判定条件应被拒绝，实际 %v", err)
	}

	long := strings.Repeat("好", domain.CheckinCriteriaMaxLength+1)
	if _, err := s.UpdateCardFromAgentAttempt(ctx, UpdateCardFromAttemptParams{
		WorkspaceID:     f.WorkspaceID,
		AttemptCardID:   f.CardID,
		AttemptID:       claim.Attempt.ID,
		RunnerSourceID:  f.AgentID,
		TargetCardID:    f.CardID,
		CheckinCriteria: &long,
		TurnSource:      domain.TurnSourceHuman,
		Now:             now,
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("超长判定条件应被拒绝，实际 %v", err)
	}
}

// TestUpdateCardCheckinCriteria_HumanPath 覆盖人工 PATCH 走的 UpdateCard 路径。
func TestUpdateCardCheckinCriteria_HumanPath(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindOngoing)
	ctx := context.Background()

	criteria := "  能取到数据就算健康，没发现好价不算异常。  "
	card, err := s.UpdateCard(ctx, f.WorkspaceID, f.CardID, UpdateCardParams{CheckinCriteria: &criteria})
	if err != nil {
		t.Fatalf("人工保存判定条件应成功: %v", err)
	}
	want := "能取到数据就算健康，没发现好价不算异常。"
	if !card.CheckinCriteria.Valid || card.CheckinCriteria.String != want {
		t.Fatalf("人工保存后应落库 %q，实际 %+v", want, card.CheckinCriteria)
	}
	if card2, err := s.GetCard(ctx, f.WorkspaceID, f.CardID); err != nil {
		t.Fatal(err)
	} else if card2.CheckinCriteria.String != want {
		t.Fatalf("重新读取应为 %q，实际 %q", want, card2.CheckinCriteria.String)
	}

	empty := ""
	card, err = s.UpdateCard(ctx, f.WorkspaceID, f.CardID, UpdateCardParams{CheckinCriteria: &empty})
	if err != nil {
		t.Fatalf("清空判定条件应成功: %v", err)
	}
	if card.CheckinCriteria.Valid {
		t.Fatalf("清空后应为 NULL，实际 %q", card.CheckinCriteria.String)
	}

	long := strings.Repeat("好", domain.CheckinCriteriaMaxLength+1)
	if _, err := s.UpdateCard(ctx, f.WorkspaceID, f.CardID, UpdateCardParams{CheckinCriteria: &long}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("人工超长保存应被拒绝，实际 %v", err)
	}

	// Ongoing 以外的卡不接受该字段。
	todo := newFixture(t, s, domain.CardKindTodo)
	if _, err := s.UpdateCard(ctx, todo.WorkspaceID, todo.CardID, UpdateCardParams{CheckinCriteria: &criteria}); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("Todo 卡人工写入应被拒绝，实际 %v", err)
	}
}
