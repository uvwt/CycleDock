package overview

import (
	"testing"
	"time"

	"github.com/uvwt/CycleDock/internal/store"
)

func TestFailureBackoffEscalatesAndCaps(t *testing.T) {
	cases := []struct {
		failures int
		want     time.Duration
	}{
		{0, RetryBackoff},
		{1, RetryBackoff},
		{2, 2 * RetryBackoff},
		{3, 4 * RetryBackoff},
		{4, MaxRetryBackoff},
		{10, MaxRetryBackoff},
	}
	for _, c := range cases {
		if got := FailureBackoff(c.failures); got != c.want {
			t.Fatalf("FailureBackoff(%d)=%v want %v", c.failures, got, c.want)
		}
	}
}

// 生产回归：活跃工作区里卡片进度、消息计数持续变化会改写事实指纹，
// 退避不能因为指纹变化而失效，否则每一轮扫描都会重新调用模型并重复失败。
func TestEvaluateKeepsFailureBackoffWhileFactsKeepChanging(t *testing.T) {
	now := time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC)
	alert := newCard("ongoing", "active", "磁盘巡检")
	alert.Health = "critical"
	source := newSource(alert)
	changed := alert
	changed.PendingApprovals = 1
	churned := withCards(source, changed)

	snapshot := store.ProjectOverviewSnapshot{
		Exists:             true,
		AttemptFingerprint: FingerprintSource(source),
		ErrorCode:          "timeout",
		AttemptedAt:        now.Add(-2 * time.Minute),
		FailureCount:       1,
	}
	result := Evaluate(snapshot, FingerprintSource(churned), true, now)
	if result.Refreshing || result.State != StateFailed || result.ErrorCode != "timeout" {
		t.Fatalf("facts churn must not defeat failure backoff: %+v", result)
	}

	// 连续失败后间隔翻倍：累计 3 次失败后要等 40 分钟。
	snapshot.FailureCount = 3
	snapshot.AttemptedAt = now.Add(-20 * time.Minute)
	if result = Evaluate(snapshot, FingerprintSource(churned), true, now); result.Refreshing {
		t.Fatalf("escalated backoff must still hold at 20m: %+v", result)
	}

	snapshot.AttemptedAt = now.Add(-41 * time.Minute)
	if result = Evaluate(snapshot, FingerprintSource(churned), true, now); !result.Refreshing {
		t.Fatalf("expired backoff must allow the next attempt: %+v", result)
	}
}
