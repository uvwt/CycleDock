package agent

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/adk/v2/session"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/store"
)

// TestDispatcherMaintenanceDelayUsesNearestScheduleAndWatcher 验证调度维护循环会按最近到期的
// Schedule / Watcher 计算休眠时长，并在无到期项时收敛到较长的兜底维护间隔，避免高频空转。
func TestDispatcherMaintenanceDelayUsesNearestScheduleAndWatcher(t *testing.T) {
	dataStore, _ := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "维护休眠测试")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Project", "")
	if err != nil {
		t.Fatal(err)
	}
	ongoing, err := dataStore.CreateOngoingCard(ctx, workspace.ID, project.ID, human.ID, "巡检卡", "", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}

	dispatcher := NewDispatcher(dataStore, modelclient.New(), nil, DispatcherConfig{
		MaintenanceEvery: 60 * time.Second,
		SessionService:   session.InMemoryService(),
	})

	// 1. 没有任何计划或 Watcher 时，直接退到兜底间隔（60s），不频繁空转。
	if got := dispatcher.nextMaintenanceDelay(ctx); got != 60*time.Second {
		t.Fatalf("idle nextMaintenanceDelay = %v, want 60s", got)
	}

	// 2. 写入一个 8 秒后到期的 Watcher，应将维护休眠收敛到约 8 秒（远小于 60s 兜底）。
	if _, err := dataStore.CreateCardWatcher(ctx, store.CreateCardWatcherParams{
		WorkspaceID:    workspace.ID,
		CardID:         ongoing.ID,
		Kind:           domain.WatcherKindWakeup,
		Note:           "短延时唤醒",
		DispatchMode:   domain.DispatchModeEnqueue,
		ExpiresAt:      time.Now().UTC().Add(8 * time.Second),
		IdempotencyKey: "delay-watcher-1",
	}); err != nil {
		t.Fatalf("create watcher: %v", err)
	}
	delay := dispatcher.nextMaintenanceDelay(ctx)
	if delay < 2*time.Second || delay > 12*time.Second {
		t.Fatalf("watcher nextMaintenanceDelay = %v, want within [2s, 12s]", delay)
	}

	// 3. 取消 Watcher 并写入一个 5 分钟后到期的启用计划（晚于 60s 兜底上限），
	// 休眠时长应被兜底间隔 60s 钳制。
	if _, err := dataStore.Pool().Exec(ctx, `
		UPDATE card_watchers SET status = 'cancelled' WHERE workspace_id = $1 AND card_id = $2
	`, workspace.ID, ongoing.ID); err != nil {
		t.Fatalf("cancel watcher: %v", err)
	}
	intervalMin := 5
	if _, err := dataStore.CreateSchedule(ctx, workspace.ID, ongoing.ID, domain.ScheduleRule{
		Frequency:       domain.ScheduleInterval,
		IntervalMinutes: &intervalMin,
		Timezone:        "Asia/Shanghai",
	}, time.Now().UTC()); err != nil {
		t.Fatalf("create schedule: %v", err)
	}
	if got := dispatcher.nextMaintenanceDelay(ctx); got != 60*time.Second {
		t.Fatalf("far schedule nextMaintenanceDelay = %v, want 60s cap", got)
	}
}
