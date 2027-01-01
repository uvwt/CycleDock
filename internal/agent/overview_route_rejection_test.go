package agent

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
)

// overviewRejectorLeak 只出现在假上游的错误体里。它必须永远不出现在日志：
// 上游错误正文可能回显请求内容或模型输出，落盘后无法回收。
const overviewRejectorLeak = "MODEL-ECHO-LEAK"

type overviewRouteEnv struct {
	store       *store.Store
	pool        *sqldb.DB
	dispatcher  *Dispatcher
	logs        *recordingLog
	workspaceID uuid.UUID
	projectID   uuid.UUID
}

func newOverviewRouteEnv(t *testing.T) *overviewRouteEnv {
	t.Helper()
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Overview Route Rejection WS")
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Route Rejection Project", "")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	discussion, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatalf("create discussion: %v", err)
	}
	insertOverviewComment(t, pool, workspace.ID, discussion.ID, human.ID, "第一轮进展")

	logs := &recordingLog{}
	dispatcher := NewDispatcher(dataStore, modelclient.New(), slog.New(slog.NewTextHandler(logs, nil)), DispatcherConfig{})
	return &overviewRouteEnv{store: dataStore, pool: pool, dispatcher: dispatcher, logs: logs, workspaceID: workspace.ID, projectID: project.ID}
}

func (e *overviewRouteEnv) saveRoutes(t *testing.T, routes ...store.ModelRouteInput) {
	t.Helper()
	if _, err := e.store.SaveAgentSettings(context.Background(), e.workspaceID, store.AgentSettingsInput{Routes: routes}); err != nil {
		t.Fatalf("save agent settings: %v", err)
	}
}

// newRejectingModelServer 造一个「以请求级错误拒收」的上游：返回 400，错误体带
// code/type/param，并故意回显一段不该进日志的文本。
func newRejectingModelServer(t *testing.T, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(w, `{"error":{"message":"%s: response_format is not supported by this provider","type":"invalid_request_error","param":"response_format","code":"invalid_request"}}`, overviewRejectorLeak)
	}))
	t.Cleanup(server.Close)
	return server
}

// 生产 2026-12-20 的失败签名：一条路由用满单路由上限后，另一条路由用 400 立刻拒收，
// 整轮在还没试完候选路由时就结束。本用例钉住修复后的语义：
// 请求级拒收只算这条路由失败，后台生成继续切下一条；能接上的路由必须把概要生成出来。
func TestOverviewRefreshFailsOverPastRouteRejection(t *testing.T) {
	env := newOverviewRouteEnv(t)
	ctx := context.Background()

	// 首选路由：挂住不返回，只用满单路由上限（预算 3s → 单路由 1.5s）。
	hangingProbe := &overviewModelProbe{mode: "ok", delay: 1600 * time.Millisecond}
	hangingHTTP := newOverviewModelServer(t, hangingProbe)
	t.Cleanup(hangingHTTP.Close)
	// 第二条路由：以请求级 400 拒收。
	var rejectCalls atomic.Int32
	rejectHTTP := newRejectingModelServer(t, &rejectCalls)
	// 第三条路由：正常返回结构化结果。
	healthyProbe := &overviewModelProbe{}
	healthyHTTP := newOverviewModelServer(t, healthyProbe)
	t.Cleanup(healthyHTTP.Close)

	env.saveRoutes(t,
		store.ModelRouteInput{Enabled: true, ProviderType: "openai_compatible", ProviderBaseURL: hangingHTTP.URL, Model: "primary-hanging"},
		store.ModelRouteInput{Enabled: true, ProviderType: "openai_compatible", ProviderBaseURL: rejectHTTP.URL, Model: "rejecting"},
		store.ModelRouteInput{Enabled: true, ProviderType: "openai_compatible", ProviderBaseURL: healthyHTTP.URL, Model: "backup-healthy"},
	)
	env.dispatcher.overviewTimeout = 3 * time.Second

	env.dispatcher.refreshOverviews(ctx)

	snapshot, err := env.store.GetProjectOverviewSnapshot(ctx, env.workspaceID, env.projectID)
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if snapshot.ErrorCode != "" || snapshot.FailureCount != 0 {
		t.Fatalf("两路失败之后仍有一条可用路由，概要必须生成成功，got %+v\n%s", snapshot, env.logs.String())
	}
	if calls := hangingProbe.callCount(); calls != 1 {
		t.Fatalf("挂起的路由只应请求一次（不在原路由重试），got %d", calls)
	}
	if calls := rejectCalls.Load(); calls != 1 {
		t.Fatalf("拒收的路由只应请求一次（不在原路由重试），got %d", calls)
	}
	if calls := healthyProbe.callCount(); calls != 1 {
		t.Fatalf("能用的路由应被请求一次，got %d", calls)
	}
	if env.logs.count("Refresh project overview failed") != 0 {
		t.Fatalf("成功的一轮不应留下失败日志：\n%s", env.logs.String())
	}
}

// 所有候选路由都拒收时必须是一次真实失败，但失败必须可归因：
// 失败链要指出每条路由的模型/provider/原因类别与白名单参数名，
// 且失败不能冲掉上一份已验证的概要事实。
func TestManualOverviewRefreshLogsRouteRejectionsWithoutRawText(t *testing.T) {
	env := newOverviewRouteEnv(t)
	ctx := context.Background()

	// 先让项目有一份真成功的概要事实。
	healthyProbe := &overviewModelProbe{}
	healthyHTTP := newOverviewModelServer(t, healthyProbe)
	t.Cleanup(healthyHTTP.Close)
	env.saveRoutes(t, store.ModelRouteInput{Enabled: true, ProviderType: "openai_compatible", ProviderBaseURL: healthyHTTP.URL, Model: "healthy"})
	env.dispatcher.refreshOverviews(ctx)

	before, err := env.store.GetProjectOverviewSnapshot(ctx, env.workspaceID, env.projectID)
	if err != nil {
		t.Fatalf("load first snapshot: %v", err)
	}
	if before.ErrorCode != "" || before.Summary == "" {
		t.Fatalf("先要有一份成功的概要做事实基线，got %+v", before)
	}

	// 换成两条都会拒收的路由：整轮必然失败。
	var rejectACalls, rejectBCalls atomic.Int32
	env.saveRoutes(t,
		store.ModelRouteInput{Enabled: true, ProviderType: "openai_compatible", ProviderBaseURL: newRejectingModelServer(t, &rejectACalls).URL, Model: "rejecting-a"},
		store.ModelRouteInput{Enabled: true, ProviderType: "openai_compatible", ProviderBaseURL: newRejectingModelServer(t, &rejectBCalls).URL, Model: "rejecting-b"},
	)

	started, err := env.dispatcher.RequestManualOverviewRefresh(ctx, env.workspaceID, env.projectID)
	if err != nil {
		t.Fatalf("manual refresh: %v", err)
	}
	if !started {
		t.Fatal("手动刷新应当启动一次生成")
	}
	after := waitForOverviewFailure(t, env, 5*time.Second)

	if after.ErrorCode != overviewErrorModel {
		t.Fatalf("所有路由拒收时应落 model_error，got %+v", after)
	}
	if after.FailureCount < 1 {
		t.Fatalf("失败必须记一次尝试用于退避，got %+v", after)
	}
	// 失败不能冲掉已核实的事实：摘要与条目保持上一份。
	if after.Summary != before.Summary || after.ItemsJSON != before.ItemsJSON {
		t.Fatalf("失败尝试不得清空已核实概要：before=%q after=%q",
			before.Summary, after.Summary)
	}
	if calls := rejectACalls.Load(); calls != 1 {
		t.Fatalf("第一条拒收路由只应请求一次，got %d", calls)
	}
	if calls := rejectBCalls.Load(); calls != 1 {
		t.Fatalf("第二条拒收路由只应请求一次，got %d", calls)
	}

	line := waitForOverviewFailureLogLine(t, env.logs, 5*time.Second)
	for _, want := range []string{
		"error_code=model_error",
		"http_status=400",
		"provider_reason=invalid_request",
		"provider_param=response_format",
		"route#0 rejecting-a",
		"route#1 rejecting-b",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("失败日志缺少 %q：\n%s", want, line)
		}
	}
	// 反向断言：上游错误正文里的自由文本一律不得进日志。
	if strings.Contains(line, overviewRejectorLeak) || strings.Contains(line, "is not supported by this provider") {
		t.Fatalf("日志泄漏了上游错误正文：\n%s", line)
	}
}

// waitForOverviewFailure 等待这一轮失败在库里落定：快照有错误码且租约已清空。
//
// 注意它只覆盖数据库状态，不覆盖日志：失败落库（写 error_code 并把 attempt_started_at
// 置空）在项目锁内的一条 SQL 里完成后，这两件事就都成立了；而「Manual overview refresh
// failed」是后台 goroutine（runManualOverviewRefresh）退出锁、拿到错误之后才写的 Warn。
// 两者之间有一段空窗，所以断言日志必须再单独等它落盘，不能拿这里返回的结果当
// 「日志已存在」。PG 上这条空窗会被调度放大，就是 CI 里那次偶发失败的成因。
func waitForOverviewFailure(t *testing.T, env *overviewRouteEnv, timeout time.Duration) store.ProjectOverviewSnapshot {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		snapshot, err := env.store.GetProjectOverviewSnapshot(context.Background(), env.workspaceID, env.projectID)
		if err != nil {
			t.Fatalf("load snapshot: %v", err)
		}
		// 失败落库后租约会被清空：这两件事同时成立才算这一轮真正结束。
		if snapshot.ErrorCode != "" && snapshot.AttemptStartedAt.IsZero() {
			return snapshot
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("等待概要失败超时；日志：\n%s", env.logs.String())
	return store.ProjectOverviewSnapshot{}
}

// logSource 是「能读出当前全部日志」的最小接口。
// 生产路径用 recordingLog，时序用例用会延迟写入的实现在同一套等待逻辑上验证。
type logSource interface {
	String() string
}

// findLastLogLine 取最后一条包含该消息的日志行；没有匹配时返回空串。
// 分成「查」与「等」两步，是为了让等待逻辑可以反复查而不必在第一次查空时就判失败。
func findLastLogLine(logs logSource, message string) string {
	var last string
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if strings.Contains(line, message) {
			last = line
		}
	}
	return last
}

// waitForOverviewFailureLogLine 有界等待本轮失败日志落盘并返回该行。
//
// 日志由后台 goroutine 在失败落库、退出项目锁之后才写，与数据库状态不是同一个
// 同步点（见 waitForOverviewFailure 的说明）。这里按固定间隔重查到出现为止，超时才算失败：
// 既不给一段无意义的固定等待，也不会因为调度落后就误判成「日志没写」。
func waitForOverviewFailureLogLine(t *testing.T, logs logSource, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if line := findLastLogLine(logs, "Manual overview refresh failed"); line != "" {
			return line
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("%s 内未等到「Manual overview refresh failed」落盘；已落盘日志：\n%s", timeout, logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
