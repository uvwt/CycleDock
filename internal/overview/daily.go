package overview

import (
	"time"

	"github.com/uvwt/CycleDock/internal/store"
)

// overviewDayStart 返回 t 所在 UTC 自然日的起点：跨日换样以 UTC 自然日为界，
// 与 layoutPreferenceForDay 的日期轮换口径一致。
func overviewDayStart(t time.Time) time.Time {
	utc := t.UTC()
	return time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC)
}

// dailyRefreshDue 判断事实指纹没变时是否该为了“每天换样”再生成一次：
//   - 快照必须生成于今天之前（今天已经生成过的直接复用，不再调模型）；
//   - 今天必须还没有尝试过（attempted_at 记录成功或失败）；失败一次当天就不再重试，
//     于是每个项目每天最多触发一次，跨日的失败退避仍由 Evaluate 里的 RetryBackoff 负责。
func dailyRefreshDue(snapshot store.ProjectOverviewSnapshot, now time.Time) bool {
	if snapshot.GeneratedAt.IsZero() {
		return false
	}
	today := overviewDayStart(now)
	if !snapshot.GeneratedAt.Before(today) {
		return false
	}
	if !snapshot.AttemptedAt.IsZero() && !snapshot.AttemptedAt.Before(today) {
		return false
	}
	return true
}
