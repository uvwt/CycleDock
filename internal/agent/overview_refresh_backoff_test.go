package agent

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uvwt/CycleDock/internal/agentconfig"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/overview"
)

// 概要生成预算必须覆盖内置模型单请求上限，否则与 Agent 共用路由的长生成
// 会在外层被提前掐断，表现为「每次刷新都必然超时」。
func TestOverviewGenerationBudgetExceedsModelRequestTimeout(t *testing.T) {
	dispatcher := &Dispatcher{}
	got := dispatcher.overviewGenerationBudget()
	if got != overviewGenerationTimeout {
		t.Fatalf("unexpected default budget: %v", got)
	}
	if got <= agentconfig.DefaultModelRequestTimeout {
		t.Fatalf("default overview budget %v must exceed model request timeout %v", got, agentconfig.DefaultModelRequestTimeout)
	}
	injected := &Dispatcher{overviewTimeout: 2 * time.Second}
	if budget := injected.overviewGenerationBudget(); budget != 2*time.Second {
		t.Fatalf("injected budget not honoured: %v", budget)
	}
}

// 生产回归：模型持续超时且事实指纹一直在变时，刷新必须留在退避里，
// 只在第一次失败告警，后续重复失败降级为 Info，避免无限刷 WARN。
func TestOverviewRefreshKeepsBackoffAndWarnsOnceOnTimeout(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Overview Backoff WS")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Backoff Project", "")
	if err != nil {
		t.Fatal(err)
	}
	discussion, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}
	insertOverviewComment(t, pool, workspace.ID, discussion.ID, human.ID, "第一轮进展")

	probe := &overviewModelProbe{mode: "ok", delay: 400 * time.Millisecond}
	modelHTTP := newOverviewModelServer(t, probe)
	defer modelHTTP.Close()
	if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelHTTP.URL, "overview-model")); err != nil {
		t.Fatalf("save agent settings: %v", err)
	}

	logs := &recordingLog{}
	dispatcher := NewDispatcher(dataStore, modelclient.New(), slog.New(slog.NewTextHandler(logs, nil)), DispatcherConfig{})
	// 注入比上游响应更短的预算，稳定复现「生成必然超时」。
	dispatcher.overviewTimeout = 150 * time.Millisecond

	// 第一次刷新：预算不够，必然超时，并只告警一次。
	dispatcher.refreshOverviews(ctx)
	if calls := probe.callCount(); calls != 1 {
		t.Fatalf("expected exactly one model call, got %d", calls)
	}
	snapshot, err := dataStore.GetProjectOverviewSnapshot(ctx, workspace.ID, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.ErrorCode != overviewErrorTimeout || snapshot.FailureCount != 1 {
		t.Fatalf("expected timeout failure counted once, got %+v", snapshot)
	}
	if view := renderOverviewForTest(t, dataStore, workspace.ID, project.ID); view.State != overview.StateFailed {
		t.Fatalf("failed snapshot must render as failed, got %s", view.State)
	}
	if warned := logs.count("Refresh project overview failed"); warned != 1 {
		t.Fatalf("first failure must warn exactly once, got %d:\n%s", warned, logs.String())
	}

	// 事实继续变化（新消息改写指纹）：退避窗口内不得再调用模型，也不得再告警。
	insertOverviewComment(t, pool, workspace.ID, discussion.ID, human.ID, "又有一条新消息")
	dispatcher.refreshOverviews(ctx)
	if calls := probe.callCount(); calls != 1 {
		t.Fatalf("facts churn must stay inside backoff, model calls=%d", calls)
	}
	if warned := logs.count("Refresh project overview failed"); warned != 1 {
		t.Fatalf("facts churn must not add warnings, got %d", warned)
	}

	// 退避到期后重试仍超时：只降级为 Info，不再新增 WARN。
	if _, err := pool.Exec(ctx, `UPDATE project_overview_snapshots SET attempted_at = $3 WHERE workspace_id = $1 AND project_id = $2`,
		workspace.ID, project.ID, time.Now().Add(-2*overview.RetryBackoff)); err != nil {
		t.Fatalf("rewind attempt time: %v", err)
	}
	dispatcher.refreshOverviews(ctx)
	if calls := probe.callCount(); calls != 2 {
		t.Fatalf("expired backoff must allow a retry, model calls=%d", calls)
	}
	snapshot, err = dataStore.GetProjectOverviewSnapshot(ctx, workspace.ID, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.ErrorCode != overviewErrorTimeout || snapshot.FailureCount != 2 {
		t.Fatalf("expected second timeout failure, got %+v", snapshot)
	}
	if warned := logs.count("Refresh project overview failed"); warned != 1 {
		t.Fatalf("repeated failure must not warn again, got %d:\n%s", warned, logs.String())
	}
	if degraded := logs.count("Refresh project overview still failing"); degraded < 1 {
		t.Fatalf("repeated failure must be logged at info level:\n%s", logs.String())
	}
}

type recordingLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *recordingLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *recordingLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *recordingLog) count(sub string) int {
	return strings.Count(l.String(), sub)
}
