package overview

import (
	"errors"
	"time"

	"github.com/uvwt/CycleDock/internal/store"
)

// ErrModelUnavailable 表示当前工作区没有可调用的内置模型路由。
// 手动刷新在这类工作区必须明确拒绝，而不是启动一次注定失败的生成。
var ErrModelUnavailable = errors.New("overview: 当前工作区没有可用的模型路由")

// AttemptLease 是一次「本次生成已开始」租约的存活上限。
// 它必须大于单次生成预算（否则还在正常生成就会被当成过期，放行第二次调用），
// 又要短到能让进程崩溃留下的残值在一个窗口内自动回收。
//
// 2026-12-20：单次生成预算按实测首字节耗时（90.05s）重新标定为 240s（见
// internal/agent 的 overviewGenerationTimeout），租约随之从 3 分钟抬到 5 分钟，
// 保持「租约必须盖住整段预算」这条不变式，留 60s 余量。
const AttemptLease = 5 * time.Minute

// 最近一次生成尝试的结果枚举；成功会清空 error_code，失败则写入具体错误码。
const (
	AttemptStatusSuccess = "success"
	AttemptStatusFailed  = "failed"
)

// AttemptView 是最近一次生成尝试的可核实结果。
type AttemptView struct {
	Status     string    `json:"status"`
	ErrorCode  string    `json:"error_code,omitempty"`
	FinishedAt time.Time `json:"finished_at"`
}

// RefreshView 是工作台「刷新」按钮可以依赖的真实状态，与 View.Refreshing 严格区分：
// View.Refreshing 只表示「按规则应该生成一次」，不代表真的有生成在跑；
// InFlight 才来自快照表的生成租约，页面必须用它解释忙态，失败反馈则来自 LastAttempt。
type RefreshView struct {
	InFlight    bool         `json:"in_flight"`
	StartedAt   *time.Time   `json:"started_at,omitempty"`
	LastAttempt *AttemptView `json:"last_attempt,omitempty"`
}

// BuildRefreshView 只读快照算出手动刷新需要的两个事实：当前是否有生成在途、
// 最近一次生成尝试的结果。它不会触发生成；租约过期（进程崩溃）时按「不在途」处理。
func BuildRefreshView(snapshot store.ProjectOverviewSnapshot, now time.Time) RefreshView {
	view := RefreshView{}
	if !snapshot.AttemptStartedAt.IsZero() && now.Sub(snapshot.AttemptStartedAt) < AttemptLease {
		startedAt := snapshot.AttemptStartedAt
		view.InFlight = true
		view.StartedAt = &startedAt
	}
	switch {
	case snapshot.ErrorCode != "" && !snapshot.AttemptedAt.IsZero():
		view.LastAttempt = &AttemptView{
			Status:     AttemptStatusFailed,
			ErrorCode:  snapshot.ErrorCode,
			FinishedAt: snapshot.AttemptedAt,
		}
	case snapshot.ErrorCode == "" && !snapshot.GeneratedAt.IsZero():
		view.LastAttempt = &AttemptView{Status: AttemptStatusSuccess, FinishedAt: snapshot.GeneratedAt}
	}
	return view
}
