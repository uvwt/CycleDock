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

// overviewFailureLogMessage 是要观察的那条日志消息。
const overviewFailureLogMessage = "Manual overview refresh failed"

// overviewLogGateTimeout 是闸口的硬上限：即使测试提前失败没来得及显式放行，
// 被扣住的写日志调用最多等这么久就自行继续，不会把后台 goroutine 永久挂住。
const overviewLogGateTimeout = 5 * time.Second

// failureLogGate 只闸住目标那一条日志：其余日志照常写入不做任何等待。
//
// 与「固定延迟」的做法相比，它不依赖调度快慢：目标日志走到这里会先通过
// received 报到、然后一直等到测试显式 Release 才真正落盘。于是
//
//	「失败已落库（error_code 写入 + 租约清空）」与「失败日志尚未落盘」
//
// 这两件事同时成立是确定性的，慢机器上也不会反转。
type failureLogGate struct {
	received chan struct{}
	release  chan struct{}
	arrived  sync.Once
	released sync.Once

	mu  sync.Mutex
	buf strings.Builder

	// waiting 记录此刻被闸口扣住的写日志调用数，用来在用例末尾确认后台没有
	// 卡在闸口上的 goroutine。
	waiting atomic.Int32
}

func newFailureLogGate() *failureLogGate {
	return &failureLogGate{
		received: make(chan struct{}),
		release:  make(chan struct{}),
	}
}

func (g *failureLogGate) Write(p []byte) (int, error) {
	if strings.Contains(string(p), overviewFailureLogMessage) {
		// 报到用 Once 关闭通道：没人接收也不会阻塞。
		g.arrived.Do(func() { close(g.received) })
		g.waiting.Add(1)
		select {
		case <-g.release:
		case <-time.After(overviewLogGateTimeout):
		}
		g.waiting.Add(-1)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.buf.Write(p)
}

// Release 显式放行被扣住的目标日志；重复调用安全。
func (g *failureLogGate) Release() {
	g.released.Do(func() { close(g.release) })
}

// waitIdle 有界等待所有被扣住的写入离开闸口；超时说明有 goroutine 卡在这里。
func (g *failureLogGate) waitIdle(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if g.waiting.Load() == 0 {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (g *failureLogGate) String() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.buf.String()
}

// 失败落库与「Manual overview refresh failed」这条日志不在同一个同步点：
// 落库在项目锁内的一条 SQL 里同时写 error_code 并把租约置空，日志是后台 goroutine
// 退出锁之后才写的。
// 本用例用闸口把这条日志扣住，确定性地制造出「快照条件已成立、日志尚未落盘」
// 的那一刻——正是 CI 50654202846 里那次失败（找不到失败日志）的成因。
// 断言的是修复后的行为：等完快照状态仍必须再等日志落盘，且那之后所有字段齐全；
// 同时原有的请求次数、上一份概要保留与脱敏断言一条不少。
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

	// 日志写入接上闸口：只扣住目标那条，其余照常。
	gate := newFailureLogGate()
	// 无论用例从哪条路径退出（包括提前 Fatal），都先放行闸口，保证被扣住的
	// 写日志调用能返回；闸口自身还有 5s 硬上限兜底。
	t.Cleanup(gate.Release)
	env.dispatcher.logger = slog.New(slog.NewTextHandler(gate, nil))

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

	// 等目标日志走到闸口（有界）。此刻它已被扣住，写不进缓冲。
	select {
	case <-gate.received:
	case <-time.After(5 * time.Second):
		t.Fatalf("5s 内没等到「%s」这条日志；已落盘：\n%s", overviewFailureLogMessage, gate.String())
	}

	// 关键观察（确定性）：快照条件已经成立（上面 waitForOverviewFailure 已返回），
	// 而目标日志被闸口扣着、尚未落盘——这正是原用例偶发失败的那一刻。
	if strings.Contains(gate.String(), overviewFailureLogMessage) {
		t.Fatalf("闸口应扣住目标日志，但它已经落盘：\n%s", gate.String())
	}

	// 显式放行，再用修复后的有界等待拿日志行并校验字段。
	gate.Release()
	line := waitForOverviewFailureLogLine(t, gate, 5*time.Second)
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
	if !gate.waitIdle(5 * time.Second) {
		t.Fatalf("放行后仍有写入卡在闸口上（剩余 %d）", gate.waiting.Load())
	}
}
