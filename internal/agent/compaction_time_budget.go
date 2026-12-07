package agent

import (
	"context"
	"errors"
	"sync"
	"time"
)

var (
	ErrCompactionBudgetExhausted = errors.New("context compaction budget exhausted")
	ErrCompactionUnavailable     = errors.New("context compaction produced no usable summary")
)

const (
	// 150 秒短于旧策略仅在首条路由上等待的两次 120 秒；首调用用满
	// 90 秒时，最多仍有约 60 秒可留给备用路由。后续分片只用剩余预算。
	defaultCompactionTotalBudget  = 150 * time.Second
	defaultCompactionRouteTimeout = 90 * time.Second
)

// 从 Attempt 首次压缩起固定截止时间。同轮后续工具调用不会重置预算，
// 未触发压缩的短对话也不必在开始时启动计时器。
type compactionBudget struct {
	mu       sync.Mutex
	total    time.Duration
	deadline time.Time
	failure  error
}

func newCompactionBudget(total time.Duration) *compactionBudget {
	return &compactionBudget{total: total}
}

func (b *compactionBudget) context(ctx context.Context) (context.Context, context.CancelFunc, error) {
	if b == nil {
		return ctx, func() {}, nil
	}
	b.mu.Lock()
	if b.deadline.IsZero() {
		b.deadline = time.Now().Add(b.total)
	}
	deadline := b.deadline
	b.mu.Unlock()
	if !time.Now().Before(deadline) {
		return nil, nil, ErrCompactionBudgetExhausted
	}
	deadlineCtx, cancel := context.WithDeadline(ctx, deadline)
	return deadlineCtx, cancel, nil
}

func (b *compactionBudget) setFailure(err error) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failure = err
}

func (b *compactionBudget) lastFailure() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.failure
}
