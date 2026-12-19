package agent

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/overview"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
)

// manualOverviewEnv 是手动刷新测试的最小现场：一个带讨论消息的项目 + 可计数的假模型。
type manualOverviewEnv struct {
	store        *store.Store
	pool         *sqldb.DB
	dispatcher   *Dispatcher
	workspaceID  uuid.UUID
	projectID    uuid.UUID
	discussionID uuid.UUID
	humanID      uuid.UUID
}

func newManualOverviewEnv(t *testing.T, probe *overviewModelProbe, withModel bool) *manualOverviewEnv {
	t.Helper()
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Manual Overview WS")
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Manual Refresh Project", "")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	discussion, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatalf("create discussion: %v", err)
	}
	insertOverviewComment(t, pool, workspace.ID, discussion.ID, human.ID, "第一轮进展")

	dispatcher := NewDispatcher(dataStore, modelclient.New(), slog.New(slog.NewTextHandler(io.Discard, nil)), DispatcherConfig{})
	if withModel {
		modelHTTP := newOverviewModelServer(t, probe)
		t.Cleanup(modelHTTP.Close)
		if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelHTTP.URL, "overview-model")); err != nil {
			t.Fatalf("save agent settings: %v", err)
		}
	}
	return &manualOverviewEnv{
		store:        dataStore,
		pool:         pool,
		dispatcher:   dispatcher,
		workspaceID:  workspace.ID,
		projectID:    project.ID,
		discussionID: discussion.ID,
		humanID:      human.ID,
	}
}

// waitSettled 等到生成租约释放，避免读到「还在生成」的中间态当作最终结果。
func (env *manualOverviewEnv) waitSettled(t *testing.T) store.ProjectOverviewSnapshot {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		snapshot, err := env.store.GetProjectOverviewSnapshot(context.Background(), env.workspaceID, env.projectID)
		if err != nil {
			t.Fatalf("read snapshot: %v", err)
		}
		if snapshot.AttemptStartedAt.IsZero() {
			return snapshot
		}
		if time.Now().After(deadline) {
			t.Fatalf("manual overview refresh never settled: %+v", snapshot)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// 事实指纹没变、项目已经有一份 AI 概要：自动刷新会安静让路，但用户主动点刷新必须重新生成一次。
func TestManualOverviewRefreshRegeneratesEvenWithoutFactChange(t *testing.T) {
	probe := &overviewModelProbe{mode: "ok"}
	env := newManualOverviewEnv(t, probe, true)
	ctx := context.Background()

	eventsBefore := countAllEvents(t, env.pool)

	// 先走一次自动刷新，让项目已经有一份 AI 概要。
	env.dispatcher.refreshOverviews(ctx)
	if calls := probe.callCount(); calls != 1 {
		t.Fatalf("automatic pass should generate once, got %d", calls)
	}
	first := env.waitSettled(t)
	if first.ErrorCode != "" || first.GeneratedAt.IsZero() {
		t.Fatalf("expected a successful snapshot before manual refresh, got %+v", first)
	}

	// 事实没有变化，自动刷新这时不会调用模型。
	env.dispatcher.refreshOverviews(ctx)
	if calls := probe.callCount(); calls != 1 {
		t.Fatalf("unchanged facts must not trigger the automatic pass, got %d", calls)
	}

	// 用户主动点刷新：必须真的重新生成一次。
	started, err := env.dispatcher.RequestManualOverviewRefresh(ctx, env.workspaceID, env.projectID)
	if err != nil {
		t.Fatalf("manual refresh: %v", err)
	}
	if !started {
		t.Fatal("manual refresh must start a generation even when nothing changed")
	}
	second := env.waitSettled(t)
	if calls := probe.callCount(); calls != 2 {
		t.Fatalf("manual refresh must call the model exactly once more, got %d", calls)
	}
	if !second.GeneratedAt.Before(first.GeneratedAt) {
		// 时间戳只到秒级，同秒内无法比较先后；真正的证据是模型被多调用了一次且快照仍在。
		if second.Summary == "" {
			t.Fatalf("manual refresh must leave a summary behind: %+v", second)
		}
	} else {
		t.Fatalf("manual refresh must not write an older snapshot: before=%v after=%v", first.GeneratedAt, second.GeneratedAt)
	}
	if second.ComputedFingerprint != first.ComputedFingerprint {
		t.Fatalf("facts were expected to stay unchanged: before=%q after=%q", first.ComputedFingerprint, second.ComputedFingerprint)
	}
	// 概要刷新不得改动卡片、事件或未读状态。
	if after := countAllEvents(t, env.pool); after != eventsBefore {
		t.Fatalf("manual overview refresh must not create events: before=%d after=%d", eventsBefore, after)
	}
}

// 自动刷新的失败退避策略保留：退避期内事实继续变化也不调模型；
// 但用户主动点刷新必须能立刻重试，成功后清空失败状态。
func TestManualOverviewRefreshRetriesInsideAutomaticFailureBackoff(t *testing.T) {
	probe := &overviewModelProbe{mode: "error"}
	env := newManualOverviewEnv(t, probe, true)
	ctx := context.Background()

	env.dispatcher.refreshOverviews(ctx)
	callsAfterAuto := probe.callCount()
	if callsAfterAuto == 0 {
		t.Fatalf("expected the automatic pass to attempt generation")
	}
	failed := env.waitSettled(t)
	if failed.ErrorCode == "" || failed.FailureCount != 1 {
		t.Fatalf("expected a recorded failure before manual retry, got %+v", failed)
	}

	// 退避窗口内即使事实变化，自动刷新也不能再调模型。
	insertOverviewComment(t, env.pool, env.workspaceID, env.discussionID, env.humanID, "又有一条新消息")
	beforeBackoffScan := probe.callCount()
	env.dispatcher.refreshOverviews(ctx)
	if calls := probe.callCount(); calls != beforeBackoffScan {
		t.Fatalf("automatic refresh must stay inside failure backoff, calls=%d -> %d", beforeBackoffScan, calls)
	}

	// 用户主动点刷新：即使在退避期也要真的重新生成一次。
	probe.setMode("ok")
	beforeManual := probe.callCount()
	started, err := env.dispatcher.RequestManualOverviewRefresh(ctx, env.workspaceID, env.projectID)
	if err != nil {
		t.Fatalf("manual refresh inside backoff: %v", err)
	}
	if !started {
		t.Fatal("manual refresh must start inside the automatic failure backoff")
	}
	recovered := env.waitSettled(t)
	if gained := probe.callCount() - beforeManual; gained != 1 {
		t.Fatalf("manual retry must generate exactly once, gained=%d", gained)
	}
	if recovered.ErrorCode != "" || recovered.FailureCount != 0 {
		t.Fatalf("successful manual retry must clear failure state, got %+v", recovered)
	}
	if recovered.GeneratedAt.IsZero() {
		t.Fatalf("successful manual retry must write a snapshot, got %+v", recovered)
	}
}

// 连点、并发请求与自动扫描撞车：同一项目只能真的生成一次，其余一方只看到「在途」。
func TestManualOverviewRefreshConvergesConcurrentTriggersToOneGeneration(t *testing.T) {
	probe := &overviewModelProbe{mode: "ok", delay: 800 * time.Millisecond}
	env := newManualOverviewEnv(t, probe, true)
	ctx := context.Background()

	// 让自动扫描也「想生成」：事实刚变化，且没有失败退避。
	insertOverviewComment(t, env.pool, env.workspaceID, env.discussionID, env.humanID, "并发场景的新消息")

	const triggers = 8
	var wg sync.WaitGroup
	started := make([]bool, triggers)
	errs := make([]error, triggers)
	for i := 0; i < triggers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			started[i], errs[i] = env.dispatcher.RequestManualOverviewRefresh(ctx, env.workspaceID, env.projectID)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("trigger %d failed: %v", i, err)
		}
	}
	wins := 0
	for _, ok := range started {
		if ok {
			wins++
		}
	}
	if wins != 1 {
		t.Fatalf("concurrent triggers must collapse into one generation, wins=%d started=%v", wins, started)
	}

	// 生成在途的事实必须能被读到：页面据此显示「正在刷新」，而不是靠 refreshing。
	inFlight, err := env.store.GetProjectOverviewSnapshot(ctx, env.workspaceID, env.projectID)
	if err != nil {
		t.Fatalf("read in-flight snapshot: %v", err)
	}
	if view := overview.BuildRefreshView(inFlight, time.Now()); !view.InFlight || view.StartedAt == nil {
		t.Fatalf("expected an in-flight lease while generating, got %+v", view)
	}

	// 自动扫描此刻撞上来必须让路：不排队，也不追加模型调用。
	env.dispatcher.refreshOverviews(ctx)

	settled := env.waitSettled(t)
	if calls := probe.callCount(); calls != 1 {
		t.Fatalf("manual + automatic refresh must call the model exactly once, got %d", calls)
	}
	if settled.ErrorCode != "" {
		t.Fatalf("converged generation should succeed, got %+v", settled)
	}
	view := overview.BuildRefreshView(settled, time.Now())
	if view.InFlight {
		t.Fatalf("lease must be released after the generation finished: %+v", view)
	}
	if view.LastAttempt == nil || view.LastAttempt.Status != overview.AttemptStatusSuccess {
		t.Fatalf("expected a recorded successful attempt, got %+v", view.LastAttempt)
	}
}

// 没有可用模型时手动刷新必须明确拒绝，且不留租约——否则页面会一直卡在「正在刷新」。
func TestManualOverviewRefreshRejectsWorkspaceWithoutModel(t *testing.T) {
	probe := &overviewModelProbe{mode: "ok"}
	env := newManualOverviewEnv(t, probe, false)
	ctx := context.Background()

	started, err := env.dispatcher.RequestManualOverviewRefresh(ctx, env.workspaceID, env.projectID)
	if !errors.Is(err, overview.ErrModelUnavailable) {
		t.Fatalf("expected model-unavailable, got started=%v err=%v", started, err)
	}
	if started {
		t.Fatal("no model must never start a generation")
	}
	if calls := probe.callCount(); calls != 0 {
		t.Fatalf("no model must not call the model, calls=%d", calls)
	}
	settled := env.waitSettled(t)
	if !settled.AttemptStartedAt.IsZero() {
		t.Fatalf("no-model refresh must not take a lease: %+v", settled)
	}
}
