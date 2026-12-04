package store

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
)

func TestCardBuiltInAgentToggle_DispatchRecoveryRetryMetadataProactiveAndWake(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindTodo)
	ctx := context.Background()

	var wakeCount atomic.Int32
	s.SetWorkReadyNotifier(func() {
		wakeCount.Add(1)
	})

	settings, err := s.SaveAgentSettings(ctx, f.WorkspaceID, testAgentSettings("https://example.com", "model", ""))
	if err != nil {
		t.Fatal(err)
	}
	externalSource, err := s.CreateSource(ctx, f.WorkspaceID, domain.SourceKindOAuthClient, "Antigravity")
	if err != nil {
		t.Fatal(err)
	}

	// 1. 卡片默认开启内置 Cycle Agent；关闭单卡 A 后，内置调度仅认领开启卡 B，单卡 A 留给外部 MCP 客户端。
	cardA, err := s.GetCard(ctx, f.WorkspaceID, f.CardID)
	if err != nil {
		t.Fatal(err)
	}
	if !cardA.BuiltinAgentEnabled {
		t.Fatalf("expected new card builtin_agent_enabled default true")
	}
	cardB, err := s.CreateTodoCard(ctx, f.WorkspaceID, f.ProjectID, f.HumanID, "Built-in Card B", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}

	updatedA, err := s.SetCardBuiltInAgentEnabled(ctx, f.WorkspaceID, cardA.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if updatedA.BuiltinAgentEnabled {
		t.Fatalf("expected card A builtin_agent_enabled=false")
	}

	turnA1, err := s.CreateHumanTurn(ctx, f.WorkspaceID, cardA.ID, f.HumanID, "交给外部 MCP 处理", "card-toggle-a1", domain.DispatchModeEnqueue)
	if err != nil {
		t.Fatal(err)
	}
	turnB1, err := s.CreateHumanTurn(ctx, f.WorkspaceID, cardB.ID, f.HumanID, "交给内置 Agent 处理", "card-toggle-b1", domain.DispatchModeEnqueue)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	claimB, err := s.ClaimNextBuiltInAttempt(ctx, 2, now, time.Minute)
	if err != nil {
		t.Fatalf("claim built-in card B: %v", err)
	}
	if claimB.Attempt.CardID != cardB.ID || claimB.Turn.ID != turnB1.Turn.ID {
		t.Fatalf("expected card B turn %s, got card=%s turn=%s", turnB1.Turn.ID, claimB.Attempt.CardID, claimB.Turn.ID)
	}
	if err := s.CompleteAttempt(ctx, f.WorkspaceID, cardB.ID, claimB.Attempt.ID, settings.SourceID, now); err != nil {
		t.Fatal(err)
	}

	// 此时仅剩关闭卡 A 有待处理 Turn，内置调度必须返回 ErrNotFound。
	if _, err := s.ClaimNextBuiltInAttempt(ctx, 2, now, time.Minute); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for disabled card A, got %v", err)
	}

	// 外部 OAuth 客户端可以正常认领并完成关闭卡 A 的 Turn。
	extClaim, err := s.ClaimCardTurnAttempt(ctx, f.WorkspaceID, cardA.ID, externalSource.ID, now, time.Minute)
	if err != nil {
		t.Fatalf("external client claim on disabled card A failed: %v", err)
	}
	if extClaim.Turn.ID != turnA1.Turn.ID {
		t.Fatalf("external client claimed turn %s, want %s", extClaim.Turn.ID, turnA1.Turn.ID)
	}
	if err := s.CompleteAttempt(ctx, f.WorkspaceID, cardA.ID, extClaim.Attempt.ID, externalSource.ID, now); err != nil {
		t.Fatal(err)
	}

	// 2. 单卡关闭期间新入队 Turn；先测试重新开启会立即触发 notifyWorkReady 并被内置认领。
	turnA2, err := s.CreateHumanTurn(ctx, f.WorkspaceID, cardA.ID, f.HumanID, "等待重新开启内置 Agent", "card-toggle-a2", domain.DispatchModeEnqueue)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimNextBuiltInAttempt(ctx, 2, now, time.Minute); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound before re-enabling card A, got %v", err)
	}

	wakeBefore := wakeCount.Load()
	reEnabledA, err := s.SetCardBuiltInAgentEnabled(ctx, f.WorkspaceID, cardA.ID, true)
	if err != nil || !reEnabledA.BuiltinAgentEnabled {
		t.Fatalf("re-enable card A: card=%+v err=%v", reEnabledA, err)
	}
	if wakeCount.Load() <= wakeBefore {
		t.Fatalf("expected SetCardBuiltInAgentEnabled(false->true) with pending turn to wake dispatcher")
	}

	claimA2, err := s.ClaimNextBuiltInAttempt(ctx, 2, now, time.Minute)
	if err != nil {
		t.Fatalf("claim card A after re-enable: %v", err)
	}
	if claimA2.Turn.ID != turnA2.Turn.ID {
		t.Fatalf("claimed turn %s, want %s", claimA2.Turn.ID, turnA2.Turn.ID)
	}

	// 3. 运行中关闭单卡开关：
	//    (a) 租约过期回收仅标 expired，不再为该卡创建内置 recovery Attempt；
	//    (b) 对失败/过期的内置 Attempt 发起内置 Retry 必须返回 ErrBuiltInAgentDisabled，防止制造阻塞外部认领的孤儿 queued Attempt。
	if _, err := s.SetCardBuiltInAgentEnabled(ctx, f.WorkspaceID, cardA.ID, false); err != nil {
		t.Fatal(err)
	}
	expRes, err := s.ExpireAndRecoverBuiltInAttempts(ctx, f.WorkspaceID, now.Add(2*time.Minute), 10)
	if err != nil {
		t.Fatal(err)
	}
	if expRes.Expired != 1 || expRes.RecoveryAttempts != 0 {
		t.Fatalf("expected expired=1 recovery=0 for disabled card A, got %+v", expRes)
	}
	if _, err := s.RetryAttempt(ctx, f.WorkspaceID, cardA.ID, claimA2.Attempt.ID, settings.SourceID, domain.AttemptReasonRetry); !errors.Is(err, domain.ErrBuiltInAgentDisabled) {
		t.Fatalf("expected ErrBuiltInAgentDisabled on built-in retry for disabled card, got %v", err)
	}

	// 验证没有任何孤儿 queued Attempt 残留，外部客户端可立即认领该卡后续新 Turn。
	turnA3, err := s.CreateHumanTurn(ctx, f.WorkspaceID, cardA.ID, f.HumanID, "外部接手后续轮次", "card-toggle-a3", domain.DispatchModeEnqueue)
	if err != nil {
		t.Fatal(err)
	}
	extClaim3, err := s.ClaimCardTurnAttempt(ctx, f.WorkspaceID, cardA.ID, externalSource.ID, now.Add(3*time.Minute), time.Minute)
	if err != nil {
		t.Fatalf("external claim after blocked built-in retry failed: %v", err)
	}
	if extClaim3.Turn.ID != turnA3.Turn.ID {
		t.Fatalf("external claimed turn %s, want %s", extClaim3.Turn.ID, turnA3.Turn.ID)
	}
	// 外部客户端租约超时仍照常被维护循环清理。
	extExpRes, err := s.ExpireAndRecoverBuiltInAttempts(ctx, f.WorkspaceID, now.Add(5*time.Minute), 10)
	if err != nil {
		t.Fatal(err)
	}
	if extExpRes.Expired != 1 || extExpRes.RecoveryAttempts != 0 {
		t.Fatalf("expected external expired=1 recovery=0, got %+v", extExpRes)
	}

	// 4. 优雅停机（InterruptAttemptForShutdown）：若卡片已关闭内置 Agent，仅标记 superseded、不排队 recovery Attempt。
	if _, err := s.SetCardBuiltInAgentEnabled(ctx, f.WorkspaceID, cardB.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateHumanTurn(ctx, f.WorkspaceID, cardB.ID, f.HumanID, "测试优雅停机", "card-toggle-b-shutdown", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	claimBShutdown, err := s.ClaimNextBuiltInAttempt(ctx, 2, now.Add(6*time.Minute), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetCardBuiltInAgentEnabled(ctx, f.WorkspaceID, cardB.ID, false); err != nil {
		t.Fatal(err)
	}
	shutRes, err := s.InterruptAttemptForShutdown(ctx, f.WorkspaceID, cardB.ID, claimBShutdown.Attempt.ID, now.Add(6*time.Minute+5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if !shutRes.Interrupted || shutRes.RecoveryAttempt != nil {
		t.Fatalf("expected interrupted=true recovery=nil when card disabled, got %+v", shutRes)
	}

	// 5. 工作区全局关闭时，单卡从关切回开不得唤醒调度器，且内置仍不得认领。
	if _, err := s.CreateHumanTurn(ctx, f.WorkspaceID, cardB.ID, f.HumanID, "工作区关闭期间排队", "card-toggle-b-ws-off", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetBuiltInAgentEnabled(ctx, f.WorkspaceID, false); err != nil {
		t.Fatal(err)
	}
	wakeBeforeWsOff := wakeCount.Load()
	if _, err := s.SetCardBuiltInAgentEnabled(ctx, f.WorkspaceID, cardB.ID, true); err != nil {
		t.Fatal(err)
	}
	if wakeCount.Load() != wakeBeforeWsOff {
		t.Fatalf("re-enabling card while workspace built-in agent is disabled should not wake dispatcher")
	}
	if _, err := s.ClaimNextBuiltInAttempt(ctx, 2, now.Add(7*time.Minute), time.Minute); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound when workspace disabled even if card enabled, got %v", err)
	}
	// 恢复工作区开关，确认工作区开启后 B 卡立即进入可认领态。
	if _, err := s.SetBuiltInAgentEnabled(ctx, f.WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	claimBAfterWsOn, err := s.ClaimNextBuiltInAttempt(ctx, 2, now.Add(7*time.Minute), time.Minute)
	if err != nil || claimBAfterWsOn.Attempt.CardID != cardB.ID {
		t.Fatalf("expected card B claim after workspace re-enable, got claim=%+v err=%v", claimBAfterWsOn, err)
	}
	if err := s.CompleteAttempt(ctx, f.WorkspaceID, cardB.ID, claimBAfterWsOn.Attempt.ID, settings.SourceID, now.Add(7*time.Minute)); err != nil {
		t.Fatal(err)
	}

	// 6. 单卡关闭期间：Ongoing Schedule 与 Card Watcher 仍照常入队，留给外部客户端认领，内置跳过。
	ongoingCard, err := s.CreateOngoingCard(ctx, f.WorkspaceID, f.ProjectID, f.HumanID, "外部巡检计划", "定期巡检", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetCardBuiltInAgentEnabled(ctx, f.WorkspaceID, ongoingCard.ID, false); err != nil {
		t.Fatal(err)
	}
	interval := 15
	sched, err := s.CreateSchedule(ctx, f.WorkspaceID, ongoingCard.ID, domain.ScheduleRule{
		Frequency:       domain.ScheduleInterval,
		IntervalMinutes: &interval,
		Timezone:        "Asia/Shanghai",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	schedTurns, err := s.ProcessDueScheduleTurns(ctx, f.WorkspaceID, sched.NextTriggerAt.Add(time.Second), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(schedTurns) != 1 {
		t.Fatalf("expected 1 schedule turn enqueued on disabled ongoing card, got %d", len(schedTurns))
	}
	watcherRes, err := s.CreateCardWatcher(ctx, CreateCardWatcherParams{
		WorkspaceID:       f.WorkspaceID,
		CardID:            cardA.ID,
		Kind:              domain.WatcherKindWakeup,
		Note:              "外部定时唤醒检查",
		DispatchMode:      domain.DispatchModeEnqueue,
		ExpiresAt:         now.Add(10 * time.Minute),
		CreatedBySourceID: uuid.NullUUID{UUID: externalSource.ID, Valid: true},
		IdempotencyKey:    "watcher-disabled-card-a",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = watcherRes
	watcherTurns, err := s.ProcessDueCardWatchers(ctx, f.WorkspaceID, now.Add(11*time.Minute), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(watcherTurns) != 1 {
		t.Fatalf("expected 1 watcher wakeup turn on disabled card A, got %d", len(watcherTurns))
	}
	// 此时 ongoingCard 与 cardA 各有待处理 Turn，但二者均关闭了内置开关，内置调度必须继续返回 ErrNotFound。
	if _, err := s.ClaimNextBuiltInAttempt(ctx, 2, now.Add(12*time.Minute), time.Minute); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("built-in dispatcher claimed schedule/watcher turn from disabled cards: %v", err)
	}

	// 7. 讨论标题后台自动生成：单卡关闭的空标题讨论不进入待生成列表，且直接保存亦被拒绝。
	disabledDisc, err := s.CreateDiscussionWithOptions(ctx, f.WorkspaceID, f.ProjectID, f.HumanID, uuid.NullUUID{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateHumanTurn(ctx, f.WorkspaceID, disabledDisc.ID, f.HumanID, "需要由外部代理跟进的架构讨论", "disc-meta-disabled", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	enabledDisc, err := s.CreateDiscussion(ctx, f.WorkspaceID, f.ProjectID, f.HumanID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateHumanTurn(ctx, f.WorkspaceID, enabledDisc.ID, f.HumanID, "需要自动生成标题的讨论", "disc-meta-enabled", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	metaInputs, err := s.ListDiscussionsNeedingMetadata(ctx, f.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(metaInputs) != 1 || metaInputs[0].CardID != enabledDisc.ID {
		t.Fatalf("ListDiscussionsNeedingMetadata=%+v, want only enabled discussion %s", metaInputs, enabledDisc.ID)
	}
	savedMeta, err := s.SaveGeneratedDiscussionMetadata(ctx, f.WorkspaceID, disabledDisc.ID, "不该写入的标题", "不该写入的描述")
	if err != nil {
		t.Fatal(err)
	}
	if savedMeta {
		t.Fatalf("SaveGeneratedDiscussionMetadata must not overwrite discussion with builtin_agent_enabled=false")
	}

	// 8. 主聊天主动消息（ProcessBuiltInProactiveTurns）：主讨论关闭内置开关时不创建主动 Turn；恢复开启后正常创建。
	mainCard, _, err := s.EnsureMainDiscussion(ctx, f.WorkspaceID, f.ProjectID, f.HumanID)
	if err != nil {
		t.Fatal(err)
	}
	// 将项目创建时间回拨，并定位到当天 morning_10 浮动触发点后 1 秒。
	slot := BuiltInProactiveSlots()[0]
	triggerAt, _, _, err := BuiltInProactiveTriggerWindow(f.ProjectID, now, slot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE projects SET created_at=$1 WHERE workspace_id=$2 AND id=$3`,
		triggerAt.Add(-24*time.Hour), f.WorkspaceID, f.ProjectID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetCardBuiltInAgentEnabled(ctx, f.WorkspaceID, mainCard.ID, false); err != nil {
		t.Fatal(err)
	}
	proactiveDisabled, err := s.ProcessBuiltInProactiveTurns(ctx, f.WorkspaceID, triggerAt.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(proactiveDisabled) != 0 {
		t.Fatalf("expected 0 proactive turns when main discussion builtin_agent_enabled=false, got %d", len(proactiveDisabled))
	}
	if _, err := s.SetCardBuiltInAgentEnabled(ctx, f.WorkspaceID, mainCard.ID, true); err != nil {
		t.Fatal(err)
	}
	proactiveEnabled, err := s.ProcessBuiltInProactiveTurns(ctx, f.WorkspaceID, triggerAt.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(proactiveEnabled) != 1 {
		t.Fatalf("expected 1 proactive turn after re-enabling main discussion, got %d", len(proactiveEnabled))
	}
}
