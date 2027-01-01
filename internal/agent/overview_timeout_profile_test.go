package agent

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/store"
)

// 生产 19:07:40Z 的直接原因：概要生成沿用「回复」策略（单路由 120s、同路由重试 2 次），
// 130s 预算会被第一条路由的第一次重试吃光，备用路由一次都轮不到。
// 本用例钉住修复后的不变量：单路由超时远小于预算、同一条路由只请求一次、备份路由能接上。
func TestOverviewRefreshFailsOverAfterSingleAttemptPerRoute(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Overview Failover WS")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Failover Project", "")
	if err != nil {
		t.Fatal(err)
	}
	discussion, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}
	insertOverviewComment(t, pool, workspace.ID, discussion.ID, human.ID, "第一轮进展")

	// 首选路由：挂住不返回，模拟上游长任务排队。
	hangingProbe := &overviewModelProbe{mode: "ok", delay: 1200 * time.Millisecond}
	hangingHTTP := newOverviewModelServer(t, hangingProbe)
	defer hangingHTTP.Close()
	// 备用路由：正常返回结构化结果。
	healthyProbe := &overviewModelProbe{}
	healthyHTTP := newOverviewModelServer(t, healthyProbe)
	defer healthyHTTP.Close()

	settings := store.AgentSettingsInput{Routes: []store.ModelRouteInput{
		{Enabled: true, ProviderType: "openai_compatible", ProviderBaseURL: hangingHTTP.URL, Model: "primary-hanging"},
		{Enabled: true, ProviderType: "openai_compatible", ProviderBaseURL: healthyHTTP.URL, Model: "backup-healthy"},
	}}
	if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, settings); err != nil {
		t.Fatalf("save agent settings: %v", err)
	}

	logs := &recordingLog{}
	dispatcher := NewDispatcher(dataStore, modelclient.New(), slog.New(slog.NewTextHandler(logs, nil)), DispatcherConfig{})
	// 预算 2s 推出单路由 1s：旧实现下第一条路由会独占整份预算直到外层到期。
	dispatcher.overviewTimeout = 2 * time.Second

	started := time.Now()
	dispatcher.refreshOverviews(ctx)
	elapsed := time.Since(started)
	if elapsed > 1800*time.Millisecond {
		t.Fatalf("failover took %v, want it bounded by the route timeout; budget was being burned by the first route", elapsed)
	}

	snapshot, err := dataStore.GetProjectOverviewSnapshot(ctx, workspace.ID, project.ID)
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if snapshot.ErrorCode != "" || snapshot.FailureCount != 0 {
		t.Fatalf("failover to the healthy route must succeed, got %+v", snapshot)
	}
	if calls := hangingProbe.callCount(); calls != 1 {
		t.Fatalf("hanging route must be tried exactly once (no same-route retry), got %d calls", calls)
	}
	if calls := healthyProbe.callCount(); calls != 1 {
		t.Fatalf("backup route must be tried exactly once, got %d calls", calls)
	}
	// 成功路径保持静默：没有失败日志。
	if log := logs.String(); strings.Contains(log, "Refresh project overview failed") {
		t.Fatalf("successful failover must not log a failure:\n%s", log)
	}
}

// 超时口径必须能区分「单条路由到期」与「总预算耗尽」：
// 前者该改单请求上限，后者该改预算分配，混在一起就无法判断修复方向。
func TestOverviewTimeoutSurfaceSeparatesRouteFromBudget(t *testing.T) {
	contexts := []struct {
		name        string
		routes      int
		budget      time.Duration
		wantSurface string
		minDuration time.Duration
		maxDuration time.Duration
	}{
		{
			name:        "single route hits its own deadline while budget remains",
			routes:      1,
			budget:      3 * time.Second,
			wantSurface: overviewTimeoutSurfaceRoute,
			minDuration: 1200 * time.Millisecond,
			maxDuration: 2600 * time.Millisecond,
		},
		{
			name:        "budget runs out before the second route can answer",
			routes:      2,
			budget:      1200 * time.Millisecond,
			wantSurface: overviewTimeoutSurfaceBudget,
			minDuration: 900 * time.Millisecond,
			maxDuration: 3000 * time.Millisecond,
		},
	}
	for _, test := range contexts {
		test := test
		t.Run(test.name, func(t *testing.T) {
			dataStore, pool := newAgentIntegrationStore(t)
			ctx := context.Background()
			workspace, err := dataStore.CreateWorkspace(ctx, "Overview Surface WS "+test.name)
			if err != nil {
				t.Fatal(err)
			}
			human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
			if err != nil {
				t.Fatal(err)
			}
			project, err := dataStore.CreateProject(ctx, workspace.ID, "Surface Project", "")
			if err != nil {
				t.Fatal(err)
			}
			discussion, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
			if err != nil {
				t.Fatal(err)
			}
			insertOverviewComment(t, pool, workspace.ID, discussion.ID, human.ID, "第一轮进展")

			routes := make([]store.ModelRouteInput, 0, test.routes)
			servers := make([]func(), 0, test.routes)
			for i := 0; i < test.routes; i++ {
				probe := &overviewModelProbe{mode: "ok", delay: 3 * time.Second}
				server := newOverviewModelServer(t, probe)
				servers = append(servers, server.Close)
				routes = append(routes, store.ModelRouteInput{
					Enabled: true, ProviderType: "openai_compatible",
					ProviderBaseURL: server.URL, Model: "hanging-route",
				})
			}
			defer func() {
				for _, closeServer := range servers {
					closeServer()
				}
			}()
			if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, store.AgentSettingsInput{Routes: routes}); err != nil {
				t.Fatalf("save agent settings: %v", err)
			}

			logs := &recordingLog{}
			dispatcher := NewDispatcher(dataStore, modelclient.New(), slog.New(slog.NewTextHandler(logs, nil)), DispatcherConfig{})
			dispatcher.overviewTimeout = test.budget

			started := time.Now()
			dispatcher.refreshOverviews(ctx)
			elapsed := time.Since(started)
			if elapsed < test.minDuration || elapsed > test.maxDuration {
				t.Fatalf("elapsed %v outside [%v, %v]; timeout accounting is wrong", elapsed, test.minDuration, test.maxDuration)
			}

			snapshot, err := dataStore.GetProjectOverviewSnapshot(ctx, workspace.ID, project.ID)
			if err != nil {
				t.Fatalf("load snapshot: %v", err)
			}
			if snapshot.ErrorCode != overviewErrorTimeout {
				t.Fatalf("expected timeout error code, got %+v", snapshot)
			}
			log := logs.String()
			if !strings.Contains(log, "timeout_surface="+test.wantSurface) {
				t.Fatalf("timeout surface %q missing from log:\n%s", test.wantSurface, log)
			}
			if !strings.Contains(log, "budget_ms=") || !strings.Contains(log, "duration_ms=") {
				t.Fatalf("timeout log must carry budget and duration:\n%s", log)
			}
		})
	}
}

// 扫描被取消（容器重启/优雅停机）时，失败状态可能已经写库，
// 必须留下一条不带原始错误文本的日志，否则「失败计数 +1 却查不到记录」。
func TestOverviewRefreshLogsInterruptedAttempt(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Overview Interrupt WS")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Interrupt Project", "")
	if err != nil {
		t.Fatal(err)
	}
	discussion, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}
	insertOverviewComment(t, pool, workspace.ID, discussion.ID, human.ID, "第一轮进展")

	probe := &overviewModelProbe{mode: "ok", delay: 2 * time.Second}
	server := newOverviewModelServer(t, probe)
	defer server.Close()
	if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(server.URL, "hanging-route")); err != nil {
		t.Fatalf("save agent settings: %v", err)
	}

	logs := &recordingLog{}
	dispatcher := NewDispatcher(dataStore, modelclient.New(), slog.New(slog.NewTextHandler(logs, nil)), DispatcherConfig{})
	scanCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatcher.refreshOverviews(scanCtx)
	}()
	time.Sleep(400 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("refreshOverviews did not return after cancellation")
	}

	log := logs.String()
	if !strings.Contains(log, "Refresh project overview interrupted") {
		t.Fatalf("cancelled attempt must be logged:\n%s", log)
	}
	if !strings.Contains(log, "interrupted=true") {
		t.Fatalf("cancelled attempt log must be marked as interrupted:\n%s", log)
	}
	if !strings.Contains(log, "error_code=") {
		t.Fatalf("cancelled attempt log must carry the error code:\n%s", log)
	}
}
