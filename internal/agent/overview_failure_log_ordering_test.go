package agent

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/uvwt/CycleDock/internal/store"
)

// delayedLogWriter 把每次日志写入人为推迟一段，用来稳定复现「失败已落库、
// 日志还没写出来」这段真实存在的空窗。CI 上它由调度自然出现，这里让它必然出现。
type delayedLogWriter struct {
	delay time.Duration
	mu    sync.Mutex
	buf   strings.Builder
}

func (w *delayedLogWriter) Write(p []byte) (int, error) {
	time.Sleep(w.delay)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *delayedLogWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// 失败落库与「Manual overview refresh failed」这条日志不在同一个同步点：
// 落库在项目锁内的一条 SQL 里同时写 error_code 并把租约置空，日志是后台 goroutine
// 退出锁之后才写的。
// 本用例把日志写入推迟 300ms，于是快照条件必然先成立、日志必然还没出现——
// 正是 CI 50654202846 里那次失败（找不到失败日志）的成因。
// 断言的是修复后的行为：等待快照状态之后，仍必须再等日志落盘，且那之后所有字段齐全。
func TestManualOverviewRefreshFailureLogLandsAfterSnapshotState(t *testing.T) {
	env := newOverviewRouteEnv(t)
	ctx := context.Background()

	// 先给项目一份真成功的概要，后面的失败才谈得上「不得冲掉」。
	healthyProbe := &overviewModelProbe{}
	healthyHTTP := newOverviewModelServer(t, healthyProbe)
	t.Cleanup(healthyHTTP.Close)
	env.saveRoutes(t, store.ModelRouteInput{Enabled: true, ProviderType: "openai_compatible", ProviderBaseURL: healthyHTTP.URL, Model: "healthy"})
	env.dispatcher.refreshOverviews(ctx)
	before, err := env.store.GetProjectOverviewSnapshot(ctx, env.workspaceID, env.projectID)
	if err != nil {
		t.Fatalf("load baseline snapshot: %v", err)
	}
	if before.ErrorCode != "" || before.Summary == "" {
		t.Fatalf("baseline must be a successful overview, got %+v", before)
	}

	// 日志写入改成延迟 300ms：把真实空窗放大到必然可观测。
	delayed := &delayedLogWriter{delay: 300 * time.Millisecond}
	env.dispatcher.logger = slog.New(slog.NewTextHandler(delayed, nil))

	var rejectACalls, rejectBCalls atomic.Int32
	env.saveRoutes(t,
		store.ModelRouteInput{Enabled: true, ProviderType: "openai_compatible", ProviderBaseURL: newRejectingModelServer(t, &rejectACalls).URL, Model: "rejecting-a"},
		store.ModelRouteInput{Enabled: true, ProviderType: "openai_compatible", ProviderBaseURL: newRejectingModelServer(t, &rejectBCalls).URL, Model: "rejecting-b"},
	)
	if _, err := env.dispatcher.RequestManualOverviewRefresh(ctx, env.workspaceID, env.projectID); err != nil {
		t.Fatalf("manual refresh: %v", err)
	}

	snapshot := waitForOverviewFailure(t, env, 5*time.Second)
	if snapshot.ErrorCode != overviewErrorModel {
		t.Fatalf("all rules rejected must land model_error, got %+v", snapshot)
	}

	// 关键观察：快照条件成立时日志还没写出来（这解释了原用例为什么偶发失败）。
	recorded := delayed.String()
	if strings.Contains(recorded, "Manual overview refresh failed") {
		t.Fatalf("本用例依赖的时序没有出现（日志在快照条件成立前已落盘），需加大推迟量")
	}

	// 修复后的等待方式：有界等待日志落盘，再校验字段。
	line := waitForOverviewFailureLogLine(t, delayed, 5*time.Second)
	for _, want := range []string{
		"error_code=model_error",
		"http_status=400",
		"provider_reason=invalid_request",
		"provider_param=response_format",
		"route#0 rejecting-a",
		"route#1 rejecting-b",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("failure log missing %q:\n%s", want, line)
		}
	}
	if strings.Contains(line, overviewRejectorLeak) || strings.Contains(line, "is not supported by this provider") {
		t.Fatalf("failure log leaked upstream text:\n%s", line)
	}
	if rejectACalls.Load() != 1 || rejectBCalls.Load() != 1 {
		t.Fatalf("each rejecting route must be requested once: a=%d b=%d", rejectACalls.Load(), rejectBCalls.Load())
	}
	if snapshot.Summary != before.Summary || snapshot.ItemsJSON != before.ItemsJSON {
		t.Fatalf("failure must not wipe the verified overview")
	}
}
