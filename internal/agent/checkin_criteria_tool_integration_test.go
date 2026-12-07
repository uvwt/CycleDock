package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
)

// TestBuiltInUpdateCardTool_WritesCheckinCriteria 验证 AI 真的能通过既有 update_card 边界
// 拟写并回显巡检判定条件；随后定时巡检轮读得到同一条件，但改不动。
func TestBuiltInUpdateCardTool_WritesCheckinCriteria(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Checkin Criteria Tool")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	agentSource, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindCycleAgent, "Cycle Agent")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Ops", "")
	if err != nil {
		t.Fatal(err)
	}
	card, err := dataStore.CreateOngoingCard(ctx, workspace.ID, project.ID, human.ID, "每天检查好价", "抓取目标商品价格", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}

	// 1) 用户轮：AI 首次拟写判定条件，工具结果必须回显已保存的值。
	if _, err := dataStore.CreateHumanTurn(ctx, workspace.ID, card.ID, human.ID, "配置这张巡检", "turn-criteria-config", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	claim, err := dataStore.ClaimNextTurnAttempt(ctx, workspace.ID, agentSource.ID, time.Now().UTC(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := dataStore.LoadAgentCardContext(ctx, workspace.ID, claim.Attempt.ID, agentSource.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.CardCheckinCriteria != "" {
		t.Fatalf("新卡不应自带判定条件，实际 %q", loaded.CardCheckinCriteria)
	}
	runtime := attemptToolRuntime{store: dataStore, context: loaded}
	toolCtx := dummyToolContext{ctx: ctx}

	criteria := "能取到价格就算健康，没发现好价不算异常。"
	result, err := runtime.updateCardTool(toolCtx, map[string]any{"checkin_criteria": criteria})
	if err != nil {
		t.Fatalf("AI 首次拟写应成功: %v", err)
	}
	if result["changed"] != true {
		t.Fatalf("首次拟写应产生变更: %v", result)
	}
	view, ok := result["card"].(map[string]any)
	if !ok {
		t.Fatalf("工具结果缺少卡片视图: %v", result)
	}
	if view["checkin_criteria"] != criteria {
		t.Fatalf("工具结果应回显已保存条件 %q，实际 %v", criteria, view["checkin_criteria"])
	}
	stored, err := dataStore.GetCard(ctx, workspace.ID, card.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !stored.CheckinCriteria.Valid || stored.CheckinCriteria.String != criteria {
		t.Fatalf("条件未真正落库: %+v", stored.CheckinCriteria)
	}

	// 2) 定时巡检轮：换一张已配置条件的卡，读取同一条件，但后端必须拒绝再次改写。
	second, err := dataStore.CreateOngoingCard(ctx, workspace.ID, project.ID, human.ID, "每天检查库存", "抓取库存数量", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}
	secondCriteria := "能取到库存数量就算健康，缺货不算异常。"
	if _, err := dataStore.UpdateCard(ctx, workspace.ID, second.ID, store.UpdateCardParams{CheckinCriteria: &secondCriteria}); err != nil {
		t.Fatalf("人工保存第二张卡的条件应成功: %v", err)
	}
	now := time.Now().UTC()
	rule := domain.ScheduleRule{Frequency: domain.ScheduleDaily, Hour: 9, Minute: 0, Timezone: "Asia/Shanghai"}
	schedule, err := dataStore.CreateSchedule(ctx, workspace.ID, second.ID, rule, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE card_schedules SET next_trigger_at = $2 WHERE id = $1`, schedule.ID, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, created, err := dataStore.ProcessDueScheduleTurn(ctx, workspace.ID, schedule.ID, now); err != nil || !created {
		t.Fatalf("应产生一次定时巡检轮: created=%v err=%v", created, err)
	}
	scheduleClaim, err := dataStore.ClaimCardTurnAttempt(ctx, workspace.ID, second.ID, agentSource.ID, now, time.Minute)
	if err != nil {
		t.Fatalf("claim scheduled turn: %v", err)
	}
	if scheduleClaim.Turn.Source != domain.TurnSourceSchedule {
		t.Fatalf("这次应是定时巡检轮，实际来源 %q", scheduleClaim.Turn.Source)
	}
	loadedSchedule, err := dataStore.LoadAgentCardContext(ctx, workspace.ID, scheduleClaim.Attempt.ID, agentSource.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loadedSchedule.CardCheckinCriteria != secondCriteria {
		t.Fatalf("定时轮应读到已保存条件，实际 %q", loadedSchedule.CardCheckinCriteria)
	}
	scheduleRuntime := attemptToolRuntime{store: dataStore, context: loadedSchedule}
	if _, err := scheduleRuntime.updateCardTool(toolCtx, map[string]any{"checkin_criteria": "改成另一套判定标准。"}); !errors.Is(err, domain.ErrCheckinCriteriaLocked) {
		t.Fatalf("定时巡检轮改写应被后端拒绝，实际 %v", err)
	}
	after, err := dataStore.GetCard(ctx, workspace.ID, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.CheckinCriteria.String != secondCriteria {
		t.Fatalf("被拒后条件不应变化，实际 %q", after.CheckinCriteria.String)
	}
}
