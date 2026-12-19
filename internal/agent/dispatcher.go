package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/adk/v2/artifact"
	"google.golang.org/adk/v2/session"

	"github.com/uvwt/CycleDock/internal/attachments"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelauth"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/nexusdock"
	"github.com/uvwt/CycleDock/internal/realtime"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/websearch"
)

const (
	DefaultMaxConcurrent             = 32
	DefaultMaxConcurrentPerWorkspace = 10
	// shutdownInterruptTimeout 约束优雅停机时将单个运行中 Attempt 原子交接为
	// recovery queued 状态的数据库超时，避免停机收尾被单次写库无限阻塞。
	shutdownInterruptTimeout = 5 * time.Second
	// 认领由事务提交后的 Wake 驱动。poll 只兜底跨进程写入和丢失的唤醒信号，
	// 不再每秒空转扫描；维护循环负责到期计划、Watcher 与租约回收，
	// 实际休眠长度会按最近到期时间收敛，见 nextMaintenanceDelay。
	defaultPollInterval     = 30 * time.Second
	defaultMaintenanceEvery = 60 * time.Second
	minMaintenanceDelay     = time.Second
)

type DispatcherConfig struct {
	// DisableBuiltInAgent 为 true 时仅保留定时计划、Watcher 与租约过期回收等通用领域维护，
	// 不启动内置 Cycle Agent 的 Turn 认领、讨论标题自动生成、首页概要与内置主动对话。
	DisableBuiltInAgent       bool
	MaxConcurrentPerWorkspace int
	PollInterval              time.Duration
	MaintenanceEvery          time.Duration
	MaxConcurrent             int
	LeaseDuration             time.Duration
	// OverviewRefreshEvery 是首页概要后台扫描节奏；只在事实指纹变化时才真正调用模型。
	OverviewRefreshEvery      time.Duration
	PublicBaseURL             string
	SessionService            session.Service
	ArtifactService           artifact.Service
	Attachments               *attachments.Service
	ModelAuth                 *modelauth.Service
	NexusDock                 *nexusdock.Service
	Live                      *realtime.Hub
	WebSearch                 *websearch.Service
	// StalledTodo 控制「进行中但已停住」Todo 向主聊天补发回调的静置时长与兜底目标。
	StalledTodo store.StalledTodoNotifyConfig
}

type Dispatcher struct {
	store                     *store.Store
	runner                    *Runner
	live                      *realtime.Hub
	logger                    *slog.Logger
	disableBuiltInAgent       bool
	pollInterval              time.Duration
	maintenanceEvery          time.Duration
	maxConcurrentPerWorkspace int
	maxConcurrent             int
	leaseDuration             time.Duration
	overviewRefreshEvery      time.Duration
	// overviewTimeout 覆盖单次概要生成的预算，仅用于测试注入；为零时用 overviewGenerationTimeout。
	overviewTimeout time.Duration
	// wake 只有一个缓冲。pending 补上「信号还在缓冲里、新提交只能丢掉发送」的窗口：
	// 消费方查完库后若发现期间又有提交，会再查一次。
	wake    chan struct{}
	pending atomic.Bool
	// stalledTodo 原样下发给每轮维护扫描。
	stalledTodo store.StalledTodoNotifyConfig
}

func NewDispatcher(
	dataStore *store.Store,
	model *modelclient.Client,
	logger *slog.Logger,
	config DispatcherConfig,
) *Dispatcher {
	if logger == nil {
		logger = slog.Default()
	}
	if config.PollInterval <= 0 {
		config.PollInterval = defaultPollInterval
	}
	if config.MaintenanceEvery <= 0 {
		config.MaintenanceEvery = defaultMaintenanceEvery
	}
	if config.MaxConcurrent <= 0 {
		config.MaxConcurrent = DefaultMaxConcurrent
	}
	if config.MaxConcurrentPerWorkspace <= 0 {
		config.MaxConcurrentPerWorkspace = DefaultMaxConcurrentPerWorkspace
	}
	if config.LeaseDuration <= 0 {
		config.LeaseDuration = store.DefaultClaimLease
	}
	if config.OverviewRefreshEvery <= 0 {
		config.OverviewRefreshEvery = defaultOverviewRefreshEvery
	}
	runner := NewRunner(dataStore, model, logger, RunnerConfig{
		HeartbeatInterval: config.LeaseDuration / 4,
		LeaseDuration:     config.LeaseDuration,
		PublicBaseURL:     config.PublicBaseURL,
		SessionService:    config.SessionService,
		ArtifactService:   config.ArtifactService,
		Attachments:       config.Attachments,
		ModelAuth:         config.ModelAuth,
		NexusDock:         config.NexusDock,
		Live:              config.Live,
		WebSearch:         config.WebSearch,
	})
	return &Dispatcher{
		store: dataStore, runner: runner, live: config.Live, logger: logger,
		disableBuiltInAgent: config.DisableBuiltInAgent,
		pollInterval:        config.PollInterval, maintenanceEvery: config.MaintenanceEvery,
		maxConcurrent: config.MaxConcurrent, leaseDuration: config.LeaseDuration,
		overviewRefreshEvery:      config.OverviewRefreshEvery,
		maxConcurrentPerWorkspace: config.MaxConcurrentPerWorkspace,
		wake:                      make(chan struct{}, 1),
		stalledTodo:               config.StalledTodo,
	}
}

// Wake 让 Dispatcher 立刻尝试认领。提交评论、回复、重试或 MCP followup 后调用。
// 认领仍然由数据库决定；卡上已有 current Run 时，这次唤醒只会空查一次。
func (d *Dispatcher) Wake() {
	d.pending.Store(true)
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

func (d *Dispatcher) Run(ctx context.Context) error {
	poll := time.NewTicker(d.pollInterval)
	defer poll.Stop()
	var maintenanceTimer *time.Timer
	resetMaintenance := func() {
		delay := d.nextMaintenanceDelay(ctx)
		if maintenanceTimer == nil {
			maintenanceTimer = time.NewTimer(delay)
			return
		}
		if !maintenanceTimer.Stop() {
			select {
			case <-maintenanceTimer.C:
			default:
			}
		}
		maintenanceTimer.Reset(delay)
	}
	resetMaintenance()
	defer func() {
		if maintenanceTimer != nil {
			maintenanceTimer.Stop()
		}
	}()

	slots := make(chan struct{}, d.maxConcurrent)
	var workers sync.WaitGroup

	// 标题生成独立于主 Attempt；部署级关闭内置 Cycle Agent 时不启动该后台任务。
	metadataDone := make(chan struct{})
	if !d.disableBuiltInAgent {
		go func() {
			defer close(metadataDone)
			d.runDiscussionMetadata(ctx)
		}()
	} else {
		close(metadataDone)
	}
	defer func() { <-metadataDone }()

	// 首页概要刷新同样独立于主 Attempt，只写概要快照表；部署级关闭内置 Cycle Agent 时跳过。
	overviewDone := make(chan struct{})
	if !d.disableBuiltInAgent {
		go func() {
			defer close(overviewDone)
			d.runOverviewRefresh(ctx)
		}()
	} else {
		close(overviewDone)
	}
	defer func() { <-overviewDone }()

	if err := d.maintain(ctx); err != nil {
		d.logger.Error("Cycle Agent maintenance failed", "error", err)
	}
	if !d.disableBuiltInAgent {
		d.drainReady(ctx, slots, &workers)
	}

	for {
		select {
		case <-ctx.Done():
			workers.Wait()
			return nil
		case <-maintenanceTimer.C:
			if err := d.maintain(ctx); err != nil && !errors.Is(err, context.Canceled) {
				d.logger.Error("Cycle Agent maintenance failed", "error", err)
			}
			if !d.disableBuiltInAgent {
				d.drainReady(ctx, slots, &workers)
			}
			resetMaintenance()
		case <-poll.C:
			if !d.disableBuiltInAgent {
				d.drainReady(ctx, slots, &workers)
			}
		case <-d.wake:
			if !d.disableBuiltInAgent {
				d.drainReady(ctx, slots, &workers)
			}
			// 新建或调整计划、Watcher 时也通过 Wake 唤醒，这里重算下一次维护到期时间，
			// 防止刚创建的短间隔计划/Watcher 被 60s 兜底延迟。
			resetMaintenance()
		}
	}
}

// drainReady 先清掉 pending，再认领。查询期间若又有提交，pending 会重新变为 true，于是再查一次。
func (d *Dispatcher) drainReady(ctx context.Context, slots chan struct{}, workers *sync.WaitGroup) {
	if d.disableBuiltInAgent {
		d.pending.Store(false)
		return
	}
	for {
		d.pending.Store(false)
		d.dispatchAvailable(ctx, slots, workers)
		if !d.pending.Load() {
			return
		}
	}
}

func (d *Dispatcher) maintain(ctx context.Context) error {
	workspaceIDs, err := d.store.ListWorkspaceIDs(ctx)
	if err != nil {
		return fmt.Errorf("list workspaces: %w", err)
	}
	now := time.Now().UTC()
	for _, workspaceID := range workspaceIDs {
		if _, err := d.store.ProcessDueScheduleTurns(ctx, workspaceID, now, 100); err != nil {
			return fmt.Errorf("process schedule turns for workspace %s: %w", workspaceID, err)
		}
		if _, err := d.store.ProcessDueCardWatchers(ctx, workspaceID, now, 100); err != nil {
			return fmt.Errorf("process card watchers for workspace %s: %w", workspaceID, err)
		}
		if _, err := d.store.ProcessDueCardFollowups(ctx, workspaceID, now, 100); err != nil {
			return fmt.Errorf("process card followups for workspace %s: %w", workspaceID, err)
		}
		if !d.disableBuiltInAgent {
			if _, err := d.store.ProcessBuiltInProactiveTurns(ctx, workspaceID, now); err != nil {
				return fmt.Errorf("process built-in proactive turns for workspace %s: %w", workspaceID, err)
			}
			// 「进行中但已停住」的 Todo 只提醒主聊天，不重开卡片；静置时长与兜底目标由启动配置决定。
			if _, err := d.store.ProcessStalledWorkingTodos(ctx, workspaceID, now, d.stalledTodo); err != nil {
				return fmt.Errorf("notify stalled working todos for workspace %s: %w", workspaceID, err)
			}
		}
		if _, err := d.store.ExpireAndRecoverAttempts(ctx, workspaceID, now, 100, !d.disableBuiltInAgent); err != nil {
			return fmt.Errorf("recover expired attempts for workspace %s: %w", workspaceID, err)
		}
	}
	return nil
}

// nextMaintenanceDelay 让维护循环睡到最近一个计划或 Watcher 到期，
// 而不是固定间隔空转。查询失败或没有任何到期项时退回配置的兜底间隔。
func (d *Dispatcher) nextMaintenanceDelay(ctx context.Context) time.Duration {
	delay := d.maintenanceEvery
	if delay <= 0 {
		delay = defaultMaintenanceEvery
	}
	next, err := d.store.NextMaintenanceDueAt(ctx, time.Now().UTC())
	if err != nil || !next.Valid {
		return delay
	}
	wait := next.Time.Sub(time.Now().UTC())
	if wait < minMaintenanceDelay {
		wait = minMaintenanceDelay
	}
	if wait > delay {
		return delay
	}
	return wait
}

func (d *Dispatcher) dispatchAvailable(
	ctx context.Context,
	slots chan struct{},
	workers *sync.WaitGroup,
) {
	for len(slots) < cap(slots) && ctx.Err() == nil {
		claim, err := d.claimNextAttempt(ctx)
		if errors.Is(err, domain.ErrNotFound) {
			return
		}
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				d.logger.Error("Cycle Agent attempt claim failed", "error", err)
			}
			return
		}

		slots <- struct{}{}
		workers.Add(1)
		go func(claim store.AttemptClaim) {
			defer func() {
				<-slots
				workers.Done()
				d.Wake()
			}()
			d.runAttempt(ctx, claim)
		}(*claim)
	}
}

func (d *Dispatcher) claimNextAttempt(ctx context.Context) (*store.AttemptClaim, error) {
	return d.store.ClaimNextBuiltInAttempt(ctx, d.maxConcurrentPerWorkspace, time.Now().UTC(), d.leaseDuration)
}

func (d *Dispatcher) runAttempt(ctx context.Context, claim store.AttemptClaim) {
	err := d.runner.RunAttempt(ctx, claim)
	if err == nil || errors.Is(err, domain.ErrAttemptNotCurrent) {
		return
	}
	// 服务收到 SIGTERM/SIGINT 优雅停机时，Dispatcher 的根 ctx 会被显式取消（context.Canceled）。
	// 仅在 context.Canceled 时交接为非故障重启续跑；若是 context.DeadlineExceeded（如单次模型超时），
	// 仍应按真实失败落盘并汇报错误摘要。
	if errors.Is(ctx.Err(), context.Canceled) {
		d.interruptAttemptForShutdown(ctx, claim)
		return
	}
	if errors.Is(err, context.Canceled) {
		return
	}
	summary := publicRunError(err)
	logADKAttemptFailure(d.logger, claim, err)
	if failErr := d.store.FinishAttempt(
		context.WithoutCancel(ctx),
		claim.Attempt.WorkspaceID,
		claim.Attempt.CardID,
		claim.Attempt.ID,
		domain.AttemptStatusFailed,
		summary,
		time.Now().UTC(),
	); failErr != nil && !errors.Is(failErr, domain.ErrAttemptNotCurrent) {
		d.logger.Error(
			"Cycle Agent failure could not be persisted",
			"workspace_id", claim.Attempt.WorkspaceID,
			"attempt_id", claim.Attempt.ID,
			"error", failErr,
		)
	}
}

func (d *Dispatcher) interruptAttemptForShutdown(ctx context.Context, claim store.AttemptClaim) {
	handoffCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownInterruptTimeout)
	defer cancel()
	result, err := d.store.InterruptAttemptForShutdown(
		handoffCtx,
		claim.Attempt.WorkspaceID,
		claim.Attempt.CardID,
		claim.Attempt.ID,
		time.Now().UTC(),
	)
	if err != nil {
		d.logger.Error(
			"Cycle Agent shutdown handoff failed; lease recovery will take over",
			"workspace_id", claim.Attempt.WorkspaceID,
			"card_id", claim.Attempt.CardID,
			"attempt_id", claim.Attempt.ID,
			"error", err,
		)
		return
	}
	if result.Interrupted {
		d.logger.Info(
			"Cycle Agent attempt handed off for graceful restart",
			"workspace_id", claim.Attempt.WorkspaceID,
			"card_id", claim.Attempt.CardID,
			"attempt_id", claim.Attempt.ID,
			"recovery_queued", result.RecoveryAttempt != nil,
		)
		if d.live != nil {
			d.live.Publish(claim.Attempt.CardID, realtime.Event{Type: "card.updated"})
		}
	}
}

func publicRunError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrCompactionBudgetExhausted) || errors.Is(err, ErrCompactionUnavailable) {
		return classifySingleRunError(err)
	}
	var multiRouteErr *MultiRouteError
	if errors.As(err, &multiRouteErr) && len(multiRouteErr.Entries) > 0 {
		if summary := classifyPublicMultiRouteError(multiRouteErr); summary != "" {
			return summary
		}
	}
	return classifySingleRunError(err)
}

func classifySingleRunError(err error) string {
	var apiErr *modelclient.APIError
	switch {
	// 压缩没有产出可安全使用的摘要时，整轮不能带着超限历史继续调主模型。
	// 这里给用户一个能看懂、能自行恢复的结论：历史与已确认摘要都还在，
	// 重发本轮或下一轮会重新尝试压缩，不要求用户理解预算细节。
	case errors.Is(err, errProgressGateExhausted):
		// 模型反复拒先发可见进度：有界恢复后明确失败，用户能看到原因并重试。
		return "The model kept calling tools without sending the required progress update to the user, so this run was stopped."
	case errors.Is(err, ErrCompactionBudgetExhausted):
		return "Context compaction did not finish in time. The conversation history and earlier summaries are kept; send the message again to retry with a fresh compaction budget."
	case errors.Is(err, ErrCompactionUnavailable):
		return "Context compaction could not produce a usable summary. Your history and earlier summaries are kept; send the message again to retry."
	case errors.Is(err, ErrRouteContextCapacityExceeded),
		errors.Is(err, ErrRouteContextCapacityUnknown),
		modelclient.IsContextTooLargeError(err):
		return "Model context window is insufficient for the current session size."
	case errors.As(err, &apiErr):
		return fmt.Sprintf("Model provider request failed with HTTP %d.", apiErr.StatusCode)
	case isTimeoutRunError(err):
		return "Built-in Agent operation timed out."
	case errors.Is(err, modelclient.ErrMalformedResponse),
		errors.Is(err, modelclient.ErrEmptyResponse):
		return "Model provider returned an invalid response."
	case errors.Is(err, modelclient.ErrResponseTooLarge):
		return "Model provider response exceeded the safety limit."
	// 响应在传输中被上游提前掐断：错误链里只剩 EOF / unexpected EOF。
	// 这类错误过去会落进默认分支，对外只会显示「run failed before completion」这种没有信息量的句子，
	// 既看不出是网络问题还是模型问题，也看不出该不该重试。
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return "Model provider closed the connection before the response finished."
	case isNetworkRunError(err):
		return "Model provider connection failed."
	case errors.Is(err, ErrBuiltInAgentDisabled):
		return "Built-in Cycle Agent is disabled for this workspace."
	case errors.Is(err, ErrCardBuiltInAgentDisabled):
		return "Built-in Cycle Agent is disabled for this card."
	case errors.Is(err, errRunawayToolLoop):
		return "Built-in Agent stopped after 8 consecutive identical tool rounds with unchanged results."
	case strings.Contains(err.Error(), "environment variable"):
		return "Built-in Agent secret environment variable is not configured."
	case errors.Is(err, modelauth.ErrNotConnected), errors.Is(err, modelauth.ErrReauthRequired):
		return "Built-in Agent model account must be connected again."
	case errors.Is(err, modelauth.ErrCredentialRefresh):
		return "Built-in Agent model account refresh failed."
	case errors.Is(err, modelauth.ErrUnavailable):
		return "Built-in Agent model account authentication is not configured."
	case strings.Contains(err.Error(), "NexusDock"):
		return "Built-in Agent NexusDock connection or tool call failed."
	case strings.Contains(err.Error(), "MCP"):
		return "Built-in Agent MCP connection or tool call failed."
	default:
		return "Built-in Agent run failed before completion."
	}
}

// isTimeoutRunError 判断一次模型调用是否属于超时。只看 context.DeadlineExceeded 会漏掉
// net/http 自己抛出的超时：请求级 context 到期后，http 传输层把 ctx.Err() 包成 *url.Error，
// 由 Client.Timeout 触发时更是只留下 net.Error(Timeout()==true)。漏判会让这类超时
// 落到「未分类」分支，对外显示成一句和超时无关的话。
func isTimeoutRunError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// isNetworkRunError 判断是否为非超时的网络层失败（DNS 解析、连接被拒、连接重置等）。
func isNetworkRunError(err error) bool {
	if err == nil || isTimeoutRunError(err) {
		return false
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

func isCapacityRunError(err error) bool {
	return errors.Is(err, ErrRouteContextCapacityExceeded) ||
		errors.Is(err, ErrRouteContextCapacityUnknown) ||
		modelclient.IsContextTooLargeError(err)
}

// classifyPublicMultiRouteError 对多路由失败链生成不误导用户的公开提示：
//   - 若全部路由都因上下文窗口不足失败，或仅剩多条小/未知容量备用路由均因窗口不足跳过，报上下文窗口不足；
//   - 若主路由本身容量充足但因上游超时/HTTP 报错失败，而后续备用路由仅因自身窗口较小被预检跳过，
//     在展示真实主路由失败原因的同时补充说明备用路由因上下文窗口无法接管，避免把上游故障伪装成会话超限。
func classifyPublicMultiRouteError(multiErr *MultiRouteError) string {
	if multiErr == nil || len(multiErr.Entries) == 0 {
		return ""
	}
	var primaryNonCapacityErr error
	capacitySkipCount := 0
	for _, entry := range multiErr.Entries {
		if entry.Err == nil {
			continue
		}
		if isCapacityRunError(entry.Err) {
			capacitySkipCount++
			continue
		}
		if primaryNonCapacityErr == nil {
			primaryNonCapacityErr = entry.Err
		}
	}
	if primaryNonCapacityErr == nil && capacitySkipCount > 0 {
		return "Model context window is insufficient for the current session size."
	}
	if primaryNonCapacityErr != nil && capacitySkipCount == 0 {
		return classifySingleRunError(primaryNonCapacityErr)
	}
	if primaryNonCapacityErr != nil && capacitySkipCount > 0 {
		if capacitySkipCount >= 2 {
			return "Model context window is insufficient for the current session size."
		}
		return fmt.Sprintf(
			"%s (backup route context window could not accommodate failover).",
			strings.TrimSuffix(classifySingleRunError(primaryNonCapacityErr), "."),
		)
	}
	return ""
}
