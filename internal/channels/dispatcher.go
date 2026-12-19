package channels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/realtime"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
)

const (
	notificationDeliveryLease        = 2 * time.Minute
	defaultDispatcherBackoffBase     = 10 * time.Second
	defaultDispatcherBackoffMax      = 5 * time.Minute
	defaultDispatcherMaxEventRetries = 5

	// 微信 iLink ret=-2 (prepare failed) 存在账号级限流惩罚升级：在惩罚期内频繁调用
	// sendmessage 会把原本约 1 小时的冷却窗口不断拉长至十余小时。
	// 因此命中 ErrWeixinSendThrottled 后直接进入长冷却（15m -> 30m -> 60m），停止每 5 分钟探测。
	defaultWeixinThrottleBackoffBase = 15 * time.Minute
	defaultWeixinThrottleBackoffMax  = 60 * time.Minute

	// 出站不再靠固定间隔全量扫描驱动。事件提交后 realtime.Hub 毫秒级唤醒；
	// 兜底间隔只覆盖丢信号、进程重启和失败退避，全量对账再慢一个数量级，
	// 用来发现没有任何事件痕迹的通道配置变更。
	outboundFallbackInterval   = 45 * time.Second
	outboundReconcileInterval  = 30 * time.Minute
	outboundWatermarkLookback  = 2 * time.Second
	outboundChangeQueryTimeout = 5 * time.Second
)

type channelBackoffState struct {
	failures      int
	nextRetryAt   time.Time
	lastInboundAt time.Time
}

// Dispatcher 挂在与 Web Push 一致的消息扫描分发链路：
// 1. main_chat（双向对话通道）：
//
//   - 通道专属普通讨论卡（ch.ConversationCardID）：完全独立于项目主推路由，放开多气泡推送，
//     将同一 Turn 内的全部非空用户可见回复气泡（含 end_turn=false 中间进度/分段气泡与 end_turn=true 终态气泡）
//     按序只回推给对应通道自身；
//   - 项目级主动推送与高价值提醒（仅推唯一主推通道）：按项目配置的 primary_push_mode（last_active / channel / none）
//     解析出最多 1 个生效主推通道；项目主聊天单向镜像（带「【主聊天】」标识）、【待验收】、【执行异常】以及
//     【安全审批挂起】提醒全部仅投递给该唯一主推通道，其余非主推 main_chat 通道一律跳过发送并静默推进游标，
//     彻底防止多通道轰炸以及切换主推后灌爆历史积压。
//   - 每成功发送或跳过一条事件即刻落盘出站游标，避免中途报错导致已发送消息重复刷屏。
//
// 2. scheduled_push（定时推送）：
//   - 不受项目主推路由影响，仅同步所选项目或指定 Ongoing 卡片的定时巡检/最终执行汇报（支持 all / warnings_only），
//     正常健康巡检与普通汇报精简不附冗余链接，WARNING/CRITICAL 与执行异常告警附带直达链接。
type Dispatcher struct {
	store     *store.Store
	manager   *Manager
	logger    *slog.Logger
	publicURL string

	mu              sync.Mutex
	backoffBase     time.Duration
	backoffMax      time.Duration
	maxEventRetries int
	nowFn           func() time.Time
	channelBackoff  map[uuid.UUID]*channelBackoffState
	eventFailures   map[string]int
	unboundLogged   map[uuid.UUID]bool

	// 微信通道专用状态：主动推送额度冷却到何时、积压连续失败次数、最近写入的未送达账本状态。
	weixinQuotaWait       map[uuid.UUID]time.Time
	weixinBacklogFailures map[uuid.UUID]int
	weixinLedger          map[uuid.UUID]weixinLedgerState

	// changeWatermark 记录每个工作区已确认消费到的变更时间。
	// 事件唤醒时只拉取水位之后真正发生变化的卡片；投递失败不推进水位，
	// 让下一轮（含慢速兜底）重新覆盖同一批变更。
	changeWatermark map[uuid.UUID]time.Time
}

func NewDispatcher(st *store.Store, mgr *Manager, logger *slog.Logger, publicURL string) *Dispatcher {
	if logger == nil {
		logger = slog.Default()
	}
	return &Dispatcher{
		store:                 st,
		manager:               mgr,
		logger:                logger,
		publicURL:             strings.TrimRight(strings.TrimSpace(publicURL), "/"),
		backoffBase:           defaultDispatcherBackoffBase,
		backoffMax:            defaultDispatcherBackoffMax,
		maxEventRetries:       defaultDispatcherMaxEventRetries,
		nowFn:                 time.Now,
		channelBackoff:        make(map[uuid.UUID]*channelBackoffState),
		eventFailures:         make(map[string]int),
		unboundLogged:         make(map[uuid.UUID]bool),
		weixinQuotaWait:       make(map[uuid.UUID]time.Time),
		weixinBacklogFailures: make(map[uuid.UUID]int),
		weixinLedger:          make(map[uuid.UUID]weixinLedgerState),
		changeWatermark:       make(map[uuid.UUID]time.Time),
	}
}

// SetBackoffBase 允许测试配置通道失败退避基线（0 表示禁用等待延迟）。
func (d *Dispatcher) SetBackoffBase(base time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.backoffBase = base
}

// SetMaxEventRetries 允许测试配置单条事件连续失败后的死信跳过阈值。
func (d *Dispatcher) SetMaxEventRetries(maxRetries int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if maxRetries > 0 {
		d.maxEventRetries = maxRetries
	}
}

// SetNowFunc 允许测试注入可控时钟以验证退避窗口行为。
func (d *Dispatcher) SetNowFunc(fn func() time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if fn != nil {
		d.nowFn = fn
	}
}

func (d *Dispatcher) now() time.Time {
	d.mu.Lock()
	fn := d.nowFn
	d.mu.Unlock()
	if fn != nil {
		return fn().UTC()
	}
	return time.Now().UTC()
}

// channelHasOutboundTarget 判断通道是否已经具备可发送的目标会话（或 Webhook URL）。
// 双向通道刚启用但用户尚未发来首条消息且未手填 target_chat_id 时返回 false，
// 以便 Dispatcher 优雅跳过并推进初始化游标，避免每 2 秒狂打 WARN 日志。
func channelHasOutboundTarget(ch store.RemoteChannel) bool {
	return ch.HasOutboundTarget()
}

func channelInboundTimestamp(ch store.RemoteChannel) time.Time {
	if ch.LastInboundAt != nil {
		return ch.LastInboundAt.UTC()
	}
	return time.Time{}
}

func (d *Dispatcher) shouldSkipByBackoff(ch store.RemoteChannel) bool {
	now := d.now()
	inboundAt := channelInboundTimestamp(ch)
	d.mu.Lock()
	defer d.mu.Unlock()
	st, ok := d.channelBackoff[ch.ID]
	if !ok {
		return false
	}
	// 一旦收到新的用户入站消息（例如微信用户重新发消息刷新了 context_token），立即解除退避恢复秒级回复。
	if !inboundAt.IsZero() && inboundAt.After(st.lastInboundAt) {
		delete(d.channelBackoff, ch.ID)
		return false
	}
	return now.Before(st.nextRetryAt)
}

func (d *Dispatcher) recordChannelSuccess(channelID uuid.UUID) {
	d.mu.Lock()
	delete(d.channelBackoff, channelID)
	delete(d.unboundLogged, channelID)
	d.mu.Unlock()
}

func (d *Dispatcher) recordChannelFailure(ch store.RemoteChannel, err error) time.Duration {
	now := d.now()
	inboundAt := channelInboundTimestamp(ch)
	d.mu.Lock()
	defer d.mu.Unlock()
	st, ok := d.channelBackoff[ch.ID]
	if !ok {
		st = &channelBackoffState{}
		d.channelBackoff[ch.ID] = st
	}
	st.failures++
	st.lastInboundAt = inboundAt
	if d.backoffBase <= 0 {
		st.nextRetryAt = now
		return 0
	}
	if errors.Is(err, ErrWeixinSendThrottled) {
		// 微信限流惩罚期专用长冷却：15m -> 30m -> 60m（封顶 60m），避免短间隔反复探测续期惩罚。
		wait := defaultWeixinThrottleBackoffBase
		for i := 1; i < st.failures; i++ {
			wait *= 2
			if wait >= defaultWeixinThrottleBackoffMax {
				wait = defaultWeixinThrottleBackoffMax
				break
			}
		}
		st.nextRetryAt = now.Add(wait)
		return wait
	}
	// 指数退避：10s -> 30s -> 60s -> 120s -> 300s（封顶 5 分钟），彻底避免异常通道每 2 秒死打外部 API。
	wait := d.backoffBase
	for i := 1; i < st.failures; i++ {
		if i == 1 {
			wait *= 3
		} else {
			wait *= 2
		}
		if wait >= d.backoffMax {
			wait = d.backoffMax
			break
		}
	}
	st.nextRetryAt = now.Add(wait)
	return wait
}

// sendOutboundEvent 封装带「单条最大重试与死信跳过」保护的出站发送：
// - (advance=true, delivered=true)：真正发送成功，调用方必须立即落盘推进游标；
// - (advance=true, delivered=false)：连续失败达死信阈值或被本地安全配额跳过，推进游标但不标记送达，留给 Web Push 回退；
// - (advance=false, err)：本次失败尚未达死信阈值，保留该条游标待退避窗口后重试（已发的前置消息游标不受影响）。
func (d *Dispatcher) sendOutboundEvent(
	ctx context.Context,
	ch store.RemoteChannel,
	cardID uuid.UUID,
	eventKey string,
	msg OutboundMessage,
) (bool, bool, error) {
	err := d.manager.SendToChannel(ctx, ch, msg)
	if err == nil {
		d.mu.Lock()
		delete(d.eventFailures, eventKey)
		delete(d.channelBackoff, ch.ID)
		d.mu.Unlock()
		return true, true, nil
	}
	if errors.Is(err, ErrTargetNotBound) {
		return false, false, err
	}
	if errors.Is(err, ErrWeixinProactiveQuotaExceeded) {
		// 微信主动推送触发本地 24h 安全配额时，直接跳过该条非关键主动推送并推进游标，
		// 不污染通道退避状态，也不影响用户专属对话卡的实时回复。
		d.logger.Warn("remote channel proactive push skipped by local safety quota",
			"channel_id", ch.ID,
			"platform", ch.Platform,
			"card_id", cardID,
			"event_key", eventKey,
			"err", err,
		)
		return true, false, nil
	}
	if errors.Is(err, ErrWeixinSendThrottled) {
		// 微信 ret=-2 属于网关账号级限流冷却：
		// - 专属对话卡的用户实时回复不计入死信丢弃，待冷却解除或用户新入站消息后继续投递；
		// - 非专属卡片（主聊天镜像/历史通知）照常受 maxEventRetries 限制，避免旧积压长期卡住通道。
		if ch.ConversationCardID.Valid && cardID == ch.ConversationCardID.UUID {
			return false, false, err
		}
	}
	d.mu.Lock()
	d.eventFailures[eventKey]++
	attempts := d.eventFailures[eventKey]
	maxRetries := d.maxEventRetries
	if maxRetries <= 0 {
		maxRetries = defaultDispatcherMaxEventRetries
	}
	if attempts >= maxRetries {
		delete(d.eventFailures, eventKey)
		d.mu.Unlock()
		d.logger.Error("remote channel outbound event exceeded max retries; skipping to unblock channel",
			"channel_id", ch.ID,
			"platform", ch.Platform,
			"card_id", cardID,
			"event_key", eventKey,
			"attempts", attempts,
			"err", err,
		)
		return true, false, nil
	}
	d.mu.Unlock()
	return false, false, err
}

// Run 订阅工作区变更实时投递，只有无信号时才按兜底间隔扫描。
// interval 仅用于测试缩短兜底间隔；生产传 0 使用 outboundFallbackInterval。
// live 为空时退化为纯兜底轮询，保证不接入 Hub 的集成测试行为不变。
func (d *Dispatcher) Run(ctx context.Context, interval time.Duration, live *realtime.Hub) {
	if interval <= 0 {
		interval = outboundFallbackInterval
	}
	var wake <-chan uuid.UUID
	if live != nil {
		var unsubscribe func()
		wake, unsubscribe = live.SubscribeAllWorkspaces()
		defer unsubscribe()
	}

	// 启动先做一次全量对齐，处理重启期间的积压并建立各工作区增量水位。
	if err := d.deliverTick(ctx, nil, true); err != nil && ctx.Err() == nil {
		d.logger.Warn("initial remote channel dispatch failed", "err", err)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	nextReconcile := d.now().Add(outboundReconcileInterval)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			full := !d.now().Before(nextReconcile)
			if full {
				nextReconcile = d.now().Add(outboundReconcileInterval)
			}
			if err := d.deliverTick(ctx, nil, full); err != nil && ctx.Err() == nil {
				d.logger.Warn("remote channel dispatch tick failed", "err", err)
			}
		case workspaceID, ok := <-wake:
			if !ok {
				wake = nil
				continue
			}
			pending := map[uuid.UUID]struct{}{workspaceID: {}}
		drain:
			for {
				select {
				case nextID, nextOK := <-wake:
					if !nextOK {
						wake = nil
						break drain
					}
					pending[nextID] = struct{}{}
				default:
					break drain
				}
			}
			if err := d.deliverTick(ctx, pending, false); err != nil && ctx.Err() == nil {
				d.logger.Warn("remote channel dispatch tick failed", "err", err)
			}
		}
	}
}

// DeliverOnce 执行一轮完整的出站扫描与投递，供后台定时循环与集成测试直接调用。
func (d *Dispatcher) DeliverOnce(ctx context.Context) error {
	return d.deliverTick(ctx, nil, true)
}

// deliverTick 投递一轮出站。
// workspaces 非空时只处理被唤醒的工作区；workspaces 为空时覆盖全部启用通道所属工作区。
// full 为 false 时仅拉取水位之后有事件/Attempt/审批变动的卡片；尚未建立水位或 full 为 true 时执行项目级完整对账。
func (d *Dispatcher) deliverTick(ctx context.Context, workspaces map[uuid.UUID]struct{}, full bool) error {
	if d.store == nil || d.manager == nil {
		return nil
	}
	allChannels, err := d.store.ListAllEnabledRemoteChannels(ctx)
	if err != nil {
		return err
	}
	if len(allChannels) == 0 {
		return nil
	}

	targetChannels := allChannels
	if !full && workspaces != nil {
		targetChannels = make([]store.RemoteChannel, 0, len(allChannels))
		for _, ch := range allChannels {
			if _, ok := workspaces[ch.WorkspaceID]; ok {
				targetChannels = append(targetChannels, ch)
			}
		}
		if len(targetChannels) == 0 {
			return nil
		}
	}

	primaryByProject, err := d.resolvePrimaryPushChannels(ctx, allChannels)
	if err != nil {
		return err
	}

	startedAt := d.now()
	activeWorkspaces := map[uuid.UUID]struct{}{}
	changedByProject := map[projectKey]map[uuid.UUID]cardSummary{}
	if !full {
		scanned := map[uuid.UUID]struct{}{}
		for _, ch := range targetChannels {
			activeWorkspaces[ch.WorkspaceID] = struct{}{}
			if !channelHasOutboundTarget(ch) {
				continue
			}
			if _, seen := scanned[ch.WorkspaceID]; seen {
				continue
			}
			scanned[ch.WorkspaceID] = struct{}{}
			if !d.hasWatermark(ch.WorkspaceID) {
				continue
			}
			since := d.watermark(ch.WorkspaceID)
			cards, err := d.listChangedCards(ctx, ch.WorkspaceID, since)
			if err != nil {
				// 增量查询失败不能丢消息，清空水位退回该工作区的完整对账。
				d.logger.Warn("incremental channel change query failed, reconciling workspace",
					"workspace_id", ch.WorkspaceID, "err", err)
				d.clearWatermark(ch.WorkspaceID)
				continue
			}
			for _, card := range cards {
				key := projectKey{ch.WorkspaceID, card.ProjectID}
				bucket := changedByProject[key]
				if bucket == nil {
					bucket = map[uuid.UUID]cardSummary{}
					changedByProject[key] = bucket
				}
				bucket[card.ID] = card
			}
		}
	} else {
		for _, ch := range targetChannels {
			activeWorkspaces[ch.WorkspaceID] = struct{}{}
		}
	}

	projectCardsCache := map[projectKey][]cardSummary{}
	holdWatermark := map[uuid.UUID]struct{}{}
	for _, ch := range targetChannels {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !channelHasOutboundTarget(ch) {
			if full || !d.hasWatermark(ch.WorkspaceID) {
				d.handleUnboundChannel(ctx, ch)
			}
			continue
		}
		if d.shouldSkipByBackoff(ch) {
			// 通道处于失败退避期，暂不推进其工作区水位，防止解除退避后漏掉冷却期间的变更。
			holdWatermark[ch.WorkspaceID] = struct{}{}
			continue
		}

		var cards []cardSummary
		if full || !d.hasWatermark(ch.WorkspaceID) {
			pkey := projectKey{ch.WorkspaceID, ch.ProjectID}
			cached, ok := projectCardsCache[pkey]
			if !ok {
				cached, err = d.listProjectCards(ctx, ch.WorkspaceID, ch.ProjectID)
				if err != nil {
					holdWatermark[ch.WorkspaceID] = struct{}{}
					d.logger.Warn("list channel cards failed", "channel_id", ch.ID, "err", err)
					continue
				}
				projectCardsCache[pkey] = cached
			}
			cards = cached
		} else {
			cards = cardsForProject(changedByProject, ch)
		}
		if len(cards) == 0 {
			continue
		}

		var deliverErr error
		var deferred bool
		switch ch.Role {
		case domain.ChannelRoleMainChat:
			key := store.ProjectPrimaryPushKey{WorkspaceID: ch.WorkspaceID, ProjectID: ch.ProjectID}
			primaryID, hasPrimary := primaryByProject[key]
			deferred, deliverErr = d.deliverMainChatChannel(ctx, ch, cards, hasPrimary && primaryID == ch.ID)
		case domain.ChannelRoleScheduledPush:
			deferred, deliverErr = d.deliverScheduledPushChannel(ctx, ch, cards)
		default:
			continue
		}
		if deferred {
			// 微信通道有意暂缓：对话回复仍在进行或主动推送额度冷却中，本轮不发积压摘要。
			// 水位保持不推进，下一轮重新扫描同一批变更，保证积压不丢也不重复。
			holdWatermark[ch.WorkspaceID] = struct{}{}
			continue
		}
		if deliverErr == nil {
			d.recordChannelSuccess(ch.ID)
			continue
		}
		holdWatermark[ch.WorkspaceID] = struct{}{}
		if errors.Is(deliverErr, ErrTargetNotBound) {
			d.handleUnboundChannel(ctx, ch)
			continue
		}
		wait := d.recordChannelFailure(ch, deliverErr)
		d.logger.Warn("deliver remote channel failed, backing off",
			"channel_id", ch.ID,
			"platform", ch.Platform,
			"role", ch.Role,
			"next_retry_in", wait.String(),
			"err", deliverErr,
		)
	}

	for workspaceID := range activeWorkspaces {
		if _, held := holdWatermark[workspaceID]; held {
			continue
		}
		d.advanceWatermark(workspaceID, startedAt)
	}
	return nil
}

type projectKey struct {
	workspaceID uuid.UUID
	projectID   uuid.UUID
}

func cardsForProject(changed map[projectKey]map[uuid.UUID]cardSummary, ch store.RemoteChannel) []cardSummary {
	bucket := changed[projectKey{ch.WorkspaceID, ch.ProjectID}]
	if len(bucket) == 0 {
		return nil
	}
	out := make([]cardSummary, 0, len(bucket))
	for _, card := range bucket {
		out = append(out, card)
	}
	return out
}

func (d *Dispatcher) watermark(workspaceID uuid.UUID) time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.changeWatermark[workspaceID]
}

func (d *Dispatcher) hasWatermark(workspaceID uuid.UUID) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.changeWatermark[workspaceID]
	return ok
}

func (d *Dispatcher) clearWatermark(workspaceID uuid.UUID) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.changeWatermark, workspaceID)
}

// advanceWatermark 留出 lookback：事件的 created_at 在事务开始时取值，
// 通知在提交后才发出，提交时刻可能晚于事件时间。回看窗口保证这样的事件
// 不会落在两次水位之间被跳过；重复扫到的事件由出站游标去重。
func (d *Dispatcher) advanceWatermark(workspaceID uuid.UUID, at time.Time) {
	at = at.Add(-outboundWatermarkLookback)
	d.mu.Lock()
	defer d.mu.Unlock()
	if current, ok := d.changeWatermark[workspaceID]; !ok || at.After(current) {
		d.changeWatermark[workspaceID] = at
	}
}

// resolvePrimaryPushChannels 按项目主推策略为本轮扫描解析出每个项目唯一生效的远程主推通道 ID。
// 未命中（例如 mode=none、channel 目标停用/缺失、或 last_active 尚无入站记录）的项目不会出现在返回 map 中。
func (d *Dispatcher) resolvePrimaryPushChannels(
	ctx context.Context,
	enabledChannels []store.RemoteChannel,
) (map[store.ProjectPrimaryPushKey]uuid.UUID, error) {
	byProject := make(map[store.ProjectPrimaryPushKey][]store.RemoteChannel)
	for _, ch := range enabledChannels {
		if ch.Role != domain.ChannelRoleMainChat {
			continue
		}
		key := store.ProjectPrimaryPushKey{WorkspaceID: ch.WorkspaceID, ProjectID: ch.ProjectID}
		byProject[key] = append(byProject[key], ch)
	}
	resolved := make(map[store.ProjectPrimaryPushKey]uuid.UUID, len(byProject))
	if len(byProject) == 0 {
		return resolved, nil
	}
	routes, err := d.store.ListProjectPrimaryPushRoutesForEnabledMainChat(ctx)
	if err != nil {
		return nil, err
	}
	for key, candidates := range byProject {
		route, ok := routes[key]
		if !ok {
			route = store.ProjectPrimaryPushRoute{
				WorkspaceID: key.WorkspaceID,
				ProjectID:   key.ProjectID,
				Mode:        domain.PrimaryPushModeLastActive,
			}
		}
		if primary, matched := store.ResolveProjectPrimaryPushChannel(route, candidates); matched {
			resolved[key] = primary.ID
		}
	}
	return resolved, nil
}

// handleUnboundChannel 对尚未绑定目标会话的通道静默推进初始水位并跳过投递，
// 防止每 2 秒狂打 target empty WARN，也避免日后首次绑定时把此前积压的历史消息全部轰炸出去。
func (d *Dispatcher) handleUnboundChannel(ctx context.Context, ch store.RemoteChannel) {
	d.mu.Lock()
	alreadyLogged := d.unboundLogged[ch.ID]
	if !alreadyLogged {
		d.unboundLogged[ch.ID] = true
	}
	d.mu.Unlock()
	if !alreadyLogged {
		d.logger.Info("remote channel has no bound target chat yet; skipping outbound until first inbound or target_chat_id configured",
			"channel_id", ch.ID, "platform", ch.Platform, "role", ch.Role)
	}
	cards, err := d.listProjectCards(ctx, ch.WorkspaceID, ch.ProjectID)
	if err != nil {
		return
	}
	for _, card := range cards {
		if ch.Role == domain.ChannelRoleScheduledPush {
			if card.Kind != domain.CardKindOngoing {
				continue
			}
			if ch.TargetCardID.Valid && card.ID != ch.TargetCardID.UUID {
				continue
			}
		}
		cursor := d.latestCardCursorWatermark(ctx, ch, card.ID)
		_ = d.persistCursor(ctx, cursor)
	}
}

// latestCardCursorWatermark 将游标水位推进到该卡片当前最新已产生事件，供未绑定目标通道静默锚定。
func (d *Dispatcher) latestCardCursorWatermark(ctx context.Context, ch store.RemoteChannel, cardID uuid.UUID) store.RemoteChannelOutboundCursor {
	seqs := d.maxEventSequences(ctx, ch.WorkspaceID, cardID, time.Time{})
	cursor := store.RemoteChannelOutboundCursor{
		WorkspaceID:    ch.WorkspaceID,
		ChannelID:      ch.ID,
		CardID:         cardID,
		LastMessageSeq: seqs["message"],
		LastCommentSeq: seqs[string(domain.EventTypeComment)],
		LastCheckinSeq: seqs[string(domain.EventTypeCheckin)],
		LastStatusSeq:  seqs[string(domain.EventTypeStatusChange)],
	}
	if attemptID, status, _, ok := d.latestCardAttempt(ctx, ch.WorkspaceID, cardID); ok {
		cursor.LastAttemptID = uuid.NullUUID{UUID: attemptID, Valid: true}
		cursor.LastAttemptStatus = status
	}
	if approvalID, _, _, ok := d.latestPendingApproval(ctx, ch.WorkspaceID, cardID); ok {
		cursor.LastApprovalID = uuid.NullUUID{UUID: approvalID, Valid: true}
	}
	return cursor
}

type cardSummary struct {
	ID                     uuid.UUID
	ProjectID              uuid.UUID
	Kind                   domain.CardKind
	Title                  string
	IsMainChat             bool
	MainDiscussionID       uuid.NullUUID
	MainDiscussionActive   bool
	SourceDiscussionID     uuid.NullUUID
	SourceDiscussionActive bool
}

// shouldDeliverChannelMessageBubble 决定一条用户可见回复气泡是否允许发往外部 IM：
//   - 通道专属普通讨论卡（isOwnConversation=true）：允许连续推送同一 Turn 内的全部非空气泡（含 end_turn=false），
//     保留实时进度与自然分段对话体验；
//   - 项目主聊天单向镜像（isOwnConversation=false）：严格过滤 end_turn=false 中间气泡，仅推终态回复或 choice 提问，
//     避免后台执行刷屏。
func shouldDeliverChannelMessageBubble(isOwnConversation bool, endTurn bool, msgType string) bool {
	if isOwnConversation {
		return true
	}
	return endTurn || msgType == "choice"
}

// shouldDeliverMainChatMessage 判断项目主聊天的一条终态回复气泡是否应单向推送到指定远程通道。
// 规则：
//  1. 源自当前远程通道入站的 Turn（兼容升级前历史遗留数据）始终推送；
//  2. 无 attempt_id 或非 human 来源（system/schedule/trigger 等系统回调、定时与主动消息）始终推送；
//  3. 非本通道发起的 human Turn（如 Web 主聊天人工问答）仅在开启 mirror_web_messages 时单向推送。
func shouldDeliverMainChatMessage(
	channelID uuid.UUID,
	mirrorWebMessages bool,
	hasAttemptID bool,
	turnOrigin store.AttemptTurnOrigin,
	foundOrigin bool,
) bool {
	if !hasAttemptID {
		return true
	}
	if !foundOrigin {
		return mirrorWebMessages
	}
	if turnOrigin.HasOrigin && turnOrigin.OriginChannelID == channelID {
		return true
	}
	if turnOrigin.Source != "" && turnOrigin.Source != domain.TurnSourceHuman {
		return true
	}
	return mirrorWebMessages
}

// supervisorCallbackTargetDiscussion 返回子任务卡片的 supervisor_callback 实际会回调到的讨论卡 ID。
// 语义与 internal/store/supervisor_callback.go 中的 supervisorDiscussionID 保持一致：
//   - 若卡片存在活跃的 source_discussion_id，则回调到该讨论卡；
//   - 否则回落到项目活跃的 main_discussion_id。
func supervisorCallbackTargetDiscussion(card cardSummary) (uuid.UUID, bool) {
	if card.Kind != domain.CardKindTodo && card.Kind != domain.CardKindOngoing {
		return uuid.Nil, false
	}
	if card.SourceDiscussionID.Valid && card.SourceDiscussionActive {
		return card.SourceDiscussionID.UUID, true
	}
	if card.MainDiscussionID.Valid && card.MainDiscussionActive {
		return card.MainDiscussionID.UUID, true
	}
	return uuid.Nil, false
}

// supervisorCallbackTargetsMainChat 判断子任务卡片的 supervisor_callback 回调目标是否落到项目主聊天。
func supervisorCallbackTargetsMainChat(card cardSummary) bool {
	targetID, ok := supervisorCallbackTargetDiscussion(card)
	return ok && card.MainDiscussionID.Valid && targetID == card.MainDiscussionID.UUID
}

// supervisorCallbackHandledByChannel 判断子任务卡片的监督回调是否会被当前通道自动收到 AI 终态汇报
// （包括回调到本通道专属讨论卡，或回调到项目主聊天——因为主聊天系统终态回调默认单向推送到本通道）。
func supervisorCallbackHandledByChannel(ch store.RemoteChannel, card cardSummary) (uuid.UUID, bool) {
	targetID, ok := supervisorCallbackTargetDiscussion(card)
	if !ok {
		return uuid.Nil, false
	}
	if ch.ConversationCardID.Valid && targetID == ch.ConversationCardID.UUID {
		return targetID, true
	}
	if card.MainDiscussionID.Valid && targetID == card.MainDiscussionID.UUID {
		return targetID, true
	}
	return uuid.Nil, false
}

// formatMainChatMirrorText 为来自项目主聊天的单向推送补充简短来源标识，避免与本通道专属讨论卡对话混淆。
func formatMainChatMirrorText(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	if strings.HasPrefix(body, "【主聊天】") {
		return body
	}
	return "【主聊天】\n" + body
}

// shouldAttachCardURLForCheckin 决定定时巡检 checkin 是否附带直达卡片链接：仅异常/告警附带，正常巡检保持精简。
func shouldAttachCardURLForCheckin(status string) bool {
	return status == string(domain.CheckinWarning) || status == string(domain.CheckinCritical)
}

type eventRow struct {
	ID            uuid.UUID
	Seq           int64
	EventType     string
	AttemptID     uuid.NullUUID
	Content       string
	CheckinStatus string
	Message       json.RawMessage
}

func (d *Dispatcher) listProjectCards(ctx context.Context, workspaceID, projectID uuid.UUID) ([]cardSummary, error) {
	rows, err := d.store.Pool().Query(ctx, cardSummaryQuery+`
		WHERE c.workspace_id = $1 AND c.project_id = $2
		ORDER BY c.created_at, c.id
	`, workspaceID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanCardSummaries(rows)
}

// listChangedCards 只返回水位之后出现过新事件、Attempt 状态变化或审批变化的卡片。
// 子查询直接命中三张表的 (workspace_id, created_at/updated_at) 范围索引，稳态无变更时
// 返回空集且不扫描 cards 全表。
func (d *Dispatcher) listChangedCards(ctx context.Context, workspaceID uuid.UUID, since time.Time) ([]cardSummary, error) {
	if since.IsZero() {
		return nil, nil
	}
	queryCtx, cancel := context.WithTimeout(ctx, outboundChangeQueryTimeout)
	defer cancel()
	rows, err := d.store.Pool().Query(queryCtx, cardSummaryQuery+`
		WHERE c.workspace_id = $1
		  AND c.id IN (
		    SELECT e.card_id FROM events e
		    WHERE e.workspace_id = $1 AND e.created_at >= $2
		    UNION
		    SELECT a.card_id FROM turn_attempts a
		    WHERE a.workspace_id = $1 AND a.updated_at >= $2
		    UNION
		    SELECT ap.card_id FROM card_tool_approvals ap
		    WHERE ap.workspace_id = $1 AND ap.updated_at >= $2
		  )
		ORDER BY c.created_at, c.id
	`, workspaceID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanCardSummaries(rows)
}

const cardSummaryQuery = `
		SELECT c.id, c.project_id, c.kind, c.title,
		       (p.main_discussion_id IS NOT NULL AND p.main_discussion_id = c.id) AS is_main_chat,
		       p.main_discussion_id,
		       (mc.id IS NOT NULL AND mc.kind = 'discussion' AND COALESCE(mc.discussion_state, '') = 'active') AS main_discussion_active,
		       c.source_discussion_id,
		       (sc.id IS NOT NULL AND sc.kind = 'discussion' AND COALESCE(sc.discussion_state, '') = 'active') AS source_discussion_active
		FROM cards c
		JOIN projects p ON p.workspace_id = c.workspace_id AND p.id = c.project_id
		LEFT JOIN cards mc ON mc.workspace_id = p.workspace_id AND mc.id = p.main_discussion_id
		LEFT JOIN cards sc ON sc.workspace_id = c.workspace_id AND sc.id = c.source_discussion_id
`

type cardSummaryRows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}

func scanCardSummaries(rows cardSummaryRows) ([]cardSummary, error) {
	out := make([]cardSummary, 0)
	for rows.Next() {
		var c cardSummary
		var kind string
		if err := rows.Scan(
			&c.ID, &c.ProjectID, &kind, &c.Title, &c.IsMainChat,
			&c.MainDiscussionID, &c.MainDiscussionActive,
			&c.SourceDiscussionID, &c.SourceDiscussionActive,
		); err != nil {
			return nil, err
		}
		c.Kind = domain.CardKind(kind)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (d *Dispatcher) listCardEventsAfter(ctx context.Context, workspaceID, cardID uuid.UUID, eventType string, afterSeq int64) ([]eventRow, error) {
	rows, err := d.store.Pool().Query(ctx, `
		SELECT id, sequence, event_type, attempt_id, COALESCE(content, ''),
		       COALESCE(checkin_status, ''), COALESCE(message, '{}'::jsonb)
		FROM events
		WHERE workspace_id = $1 AND card_id = $2 AND event_type = $3 AND sequence > $4
		ORDER BY sequence ASC
		LIMIT 50
	`, workspaceID, cardID, eventType, afterSeq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]eventRow, 0)
	for rows.Next() {
		var ev eventRow
		if err := rows.Scan(&ev.ID, &ev.Seq, &ev.EventType, &ev.AttemptID, &ev.Content, &ev.CheckinStatus, &ev.Message); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (d *Dispatcher) isAttemptRunning(ctx context.Context, workspaceID uuid.UUID, attemptID uuid.NullUUID) (bool, error) {
	if !attemptID.Valid {
		return false, nil
	}
	var status string
	err := d.store.Pool().QueryRow(ctx, `
		SELECT status
		FROM turn_attempts
		WHERE workspace_id = $1 AND id = $2
	`, workspaceID, attemptID.UUID).Scan(&status)
	if errors.Is(err, sqldb.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return status == string(domain.AttemptStatusRunning), nil
}

func (d *Dispatcher) latestCardAttempt(ctx context.Context, workspaceID, cardID uuid.UUID) (uuid.UUID, string, string, bool) {
	var attemptID uuid.UUID
	var status, errSummary string
	err := d.store.Pool().QueryRow(ctx, `
		SELECT a.id, a.status, COALESCE(a.error_summary, '')
		FROM turn_attempts a
		WHERE a.workspace_id = $1 AND a.card_id = $2
		ORDER BY a.created_at DESC, a.attempt_number DESC
		LIMIT 1
	`, workspaceID, cardID).Scan(&attemptID, &status, &errSummary)
	if err != nil {
		return uuid.Nil, "", "", false
	}
	return attemptID, status, errSummary, true
}

func (d *Dispatcher) latestPendingApproval(ctx context.Context, workspaceID, cardID uuid.UUID) (uuid.UUID, string, string, bool) {
	var approvalID uuid.UUID
	var toolName, reason string
	err := d.store.Pool().QueryRow(ctx, `
		SELECT id, tool_name, reason
		FROM card_tool_approvals
		WHERE workspace_id = $1 AND card_id = $2 AND status = 'pending'
		ORDER BY created_at DESC
		LIMIT 1
	`, workspaceID, cardID).Scan(&approvalID, &toolName, &reason)
	if err != nil {
		return uuid.Nil, "", "", false
	}
	return approvalID, toolName, reason, true
}

// hasSupervisorFailureCallbackOnDiscussion 检查某子任务失败 Attempt 是否已成功向目标讨论卡入队监督回调 Turn，
// 若已入队则由该讨论卡的系统回调统一汇报，避免再发一条重复的模板失败告警。
func (d *Dispatcher) hasSupervisorFailureCallbackOnDiscussion(
	ctx context.Context,
	workspaceID, discussionID, cardID, attemptID uuid.UUID,
) bool {
	if discussionID == uuid.Nil || d.store == nil {
		return false
	}
	key := store.SupervisorFailureCallbackKey(cardID, attemptID)
	var exists bool
	err := d.store.Pool().QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM card_turns
			WHERE workspace_id = $1
			  AND card_id = $2
			  AND source = 'system'
			  AND idempotency_key = $3
		)
	`, workspaceID, discussionID, key).Scan(&exists)
	if err != nil {
		return false
	}
	return exists
}

// persistCursor 立即将单条推进后的游标落盘。
// 这是根治远程通道「发送中途报错 -> 下一轮重复刷屏前面已发送消息」的关键保证。
func (d *Dispatcher) persistCursor(ctx context.Context, cursor store.RemoteChannelOutboundCursor) error {
	return d.store.UpsertChannelOutboundCursor(ctx, cursor)
}

// prioritizeMainChatCards 将当前通道的专属讨论卡排在项目主聊天及其他子任务卡片之前。
// 这样用户在外部 IM（尤其是存在主动推送配额的微信）发消息后，实时对话回复永远优先于旧主聊天/通知积压，
// 不会被历史推送抢占额度或提前触发限流熔断。
func prioritizeMainChatCards(ch store.RemoteChannel, cards []cardSummary) []cardSummary {
	if !ch.ConversationCardID.Valid || len(cards) <= 1 {
		return cards
	}
	ownID := ch.ConversationCardID.UUID
	ownIdx := -1
	for i, c := range cards {
		if c.ID == ownID {
			ownIdx = i
			break
		}
	}
	if ownIdx <= 0 {
		return cards
	}
	reordered := make([]cardSummary, 0, len(cards))
	reordered = append(reordered, cards[ownIdx])
	reordered = append(reordered, cards[:ownIdx]...)
	reordered = append(reordered, cards[ownIdx+1:]...)
	return reordered
}

// cardOutbound 统一维护「一张卡片 + 一条通道」的出站发送与游标推进：
// 普通通道逐条即时发送并立刻落盘游标；微信通道把主动通知缓冲进本轮批次，
// 由批次合并成一条摘要发送后再统一落盘，避免积压旧通知被逐条回灌刷屏。
type cardOutbound struct {
	d      *Dispatcher
	ctx    context.Context
	ch     store.RemoteChannel
	card   cardSummary
	cursor *store.RemoteChannelOutboundCursor
	batch  *weixinOutboundBatch
}

// persist 落盘当前游标：微信批次里若该卡片还有待发通知，则把游标扣在批次里，等摘要送达后再统一落盘。
func (o *cardOutbound) persist() error {
	if o.batch == nil {
		return o.d.persistCursor(o.ctx, *o.cursor)
	}
	return o.batch.finishCard(o.ctx, o.card.ID, *o.cursor)
}

// deliver 发送一条出站消息；返回 nil 表示已发送、已跳过或已进入待合并批次，调用方据此推进游标。
func (o *cardOutbound) deliver(eventKey string, kind weixinNoticeKind, msg OutboundMessage) error {
	triggerKey := ""
	if o.ch.Role == domain.ChannelRoleMainChat {
		triggerKey = notificationTriggerKeyForEvent(o.card.ID, eventKey)
	}
	if o.batch != nil && msg.Proactive {
		o.batch.add(weixinNotice{
			cardID:     o.card.ID,
			cardTitle:  o.card.Title,
			eventKey:   eventKey,
			triggerKey: triggerKey,
			kind:       kind,
			text:       msg.Text,
			cardURL:    msg.CardURL,
		})
		return nil
	}
	return o.deliverMainChatEventWithDedup(eventKey, triggerKey, msg)
}

// notificationTriggerKeyForEvent 将外部通道事件映射为与 Web Push 共享的触发键：
// 同一张卡的同一次待验收、执行失败、工具审批或主聊天消息，在外部主推与 Web Push 共用同一账本行。
func notificationTriggerKeyForEvent(cardID uuid.UUID, eventKey string) string {
	parts := strings.Split(eventKey, ":")
	if len(parts) < 2 {
		return ""
	}
	switch parts[0] {
	case "msg":
		if len(parts) >= 4 {
			return "message:" + cardID.String() + ":" + parts[len(parts)-1]
		}
	case "status":
		if len(parts) >= 4 {
			return "todo-review:" + cardID.String() + ":" + parts[len(parts)-1]
		}
	case "attempt":
		if len(parts) >= 5 {
			return "attempt-failure:" + cardID.String() + ":" + parts[3]
		}
	case "approval":
		if len(parts) >= 4 {
			return "tool-approval:" + cardID.String() + ":" + parts[3]
		}
	}
	return ""
}

// deliverMainChatEventWithDedup 在发送前抢占共享通知账本：Web Push 已送达或正在投递时跳过本次外部推送；
// 外部发送成功标记 delivered；达到死信阈值/本地额度跳过时标记 skipped 让 Web Push 回退；
// 可重试失败保留 claimed 到租约过期，期间本通道重试可续租，过期后 Web Push 才兜底，避免已送达后重复推。
func (o *cardOutbound) deliverMainChatEventWithDedup(eventKey, triggerKey string, msg OutboundMessage) error {
	d := o.d
	claimed := false
	if triggerKey != "" && d.store != nil {
		ok, reason, _, err := d.store.ClaimExternalCardNotificationDelivery(
			o.ctx, o.ch.WorkspaceID, o.card.ID, triggerKey, o.ch.ID, d.now(), notificationDeliveryLease,
		)
		if err != nil {
			return err
		}
		if !ok {
			d.logger.Info("remote channel notification skipped by dedup",
				"workspace_id", o.ch.WorkspaceID,
				"card_id", o.card.ID,
				"channel_id", o.ch.ID,
				"trigger_key", triggerKey,
				"reason", reason,
			)
			return nil
		}
		claimed = true
	}
	advance, delivered, err := d.sendOutboundEvent(o.ctx, o.ch, o.card.ID, eventKey, msg)
	if err != nil {
		return err
	}
	if !claimed {
		return nil
	}
	status := ""
	if delivered {
		if markErr := d.store.MarkExternalCardNotificationDelivered(o.ctx, o.ch.WorkspaceID, o.card.ID, triggerKey, o.ch.ID, d.now()); markErr != nil {
			d.logger.Warn("mark external notification delivered failed",
				"workspace_id", o.ch.WorkspaceID, "card_id", o.card.ID, "trigger_key", triggerKey, "err", markErr)
		}
	} else if advance {
		status = store.DeliveryExternalSkipped
		if markErr := d.store.MarkExternalCardNotificationFinished(o.ctx, o.ch.WorkspaceID, o.card.ID, triggerKey, o.ch.ID, status, d.now()); markErr != nil {
			d.logger.Warn("mark external notification skipped failed",
				"workspace_id", o.ch.WorkspaceID, "card_id", o.card.ID, "trigger_key", triggerKey, "err", markErr)
		}
	}
	return nil
}

// deliverMainChatChannel 投递 main_chat 通道本轮的全部卡片事件。
//
// 返回 deferred=true 表示「有意暂缓」：微信通道的积压主动通知需要先让位给用户来信的对话回复，
// 或正处在主动推送额度冷却期。此时游标不推进、变更水位保持，下一轮重新扫描同一批变更。
func (d *Dispatcher) deliverMainChatChannel(
	ctx context.Context,
	ch store.RemoteChannel,
	cards []cardSummary,
	isPrimaryPush bool,
) (bool, error) {
	cards = prioritizeMainChatCards(ch, cards)
	batch := newWeixinOutboundBatch(d, ch)
	var firstCardErr error
	for _, card := range cards {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		// 微信通道里除通道自己的用户来信讨论卡外，其余卡片产出的都是主动通知。
		// 对话回复还没发完就先压住积压摘要，避免「摘要先到、真正回复后到」。
		if batch != nil && firstCardErr == nil && !isChannelConversationCard(ch, card) && d.weixinBacklogBlocked(ctx, ch) {
			return true, nil
		}
		sink := &cardOutbound{d: d, ctx: ctx, ch: ch, card: card, batch: batch}
		if err := d.deliverMainChatCard(sink, isPrimaryPush); err != nil {
			d.logger.Warn("deliver main_chat card failed",
				"channel_id", ch.ID, "card_id", card.ID, "err", err)
			if firstCardErr == nil {
				firstCardErr = err
			}
			// 微信 ret=-2 限流惩罚一旦触发，立即中止本轮该通道其余卡片发送，
			// 避免同一轮内连打多张卡片把网关惩罚窗口继续拉长。
			if errors.Is(err, ErrWeixinSendThrottled) {
				return false, err
			}
			// 单张卡片失败不中断其它卡片已就绪事件的投递；已发送的游标也已经逐条落盘。
			continue
		}
	}
	if firstCardErr != nil {
		// 有卡片失败时本轮不合并发送积压：已扣住的游标留给下一轮重扫，避免与重试中的消息重复。
		return false, firstCardErr
	}
	return d.flushWeixinBacklog(ctx, batch)
}

// isChannelConversationCard 判断卡片是否是这条通道专属的用户来信讨论卡。
func isChannelConversationCard(ch store.RemoteChannel, card cardSummary) bool {
	return ch.ConversationCardID.Valid && card.ID == ch.ConversationCardID.UUID
}

func (d *Dispatcher) deliverMainChatCard(sink *cardOutbound, isPrimaryPush bool) error {
	ch, card, ctx := sink.ch, sink.card, sink.ctx

	cursor, exists, err := d.store.GetChannelOutboundCursor(ctx, ch.WorkspaceID, ch.ID, card.ID)
	if err != nil {
		return err
	}
	if !exists {
		// 首次遇到该卡片：将历史水位锚定在通道创建时刻之前，仅同步通道创建之后产生的新事件，避免刷屏重放旧历史。
		cursor = d.seedInitialCursor(ctx, ch, card.ID)
		if err := d.persistCursor(ctx, cursor); err != nil {
			return err
		}
	}
	sink.cursor = &cursor

	cardURL := ChannelCardURL(d.publicURL, card.ProjectID, card.ID)
	isOwnConversation := isChannelConversationCard(ch, card)

	// 1. 本通道专属讨论卡或项目主聊天的回复气泡：
	// - 专属讨论卡（isOwnConversation）：放开多气泡推送（含 end_turn=false 正常用户可见气泡），按序全量回推且不附带冗余卡片链接；
	// - 项目主聊天（card.IsMainChat）：仅单向推送终态回复（严格过滤 end_turn=false），带「【主聊天】」标识，绝不写回专属讨论卡上下文；
	//   系统/定时/子任务回调终态回复默认推送，Web 主聊天的人工问答回复受 mirror_web_messages 控制；
	// - 空文本气泡始终跳过，每发完或跳过一条即刻落盘游标，杜绝重复刷屏。
	if isOwnConversation || card.IsMainChat {
		if msgs, err := d.listCardEventsAfter(ctx, ch.WorkspaceID, card.ID, "message", cursor.LastMessageSeq); err == nil {
			for _, ev := range msgs {
				var payload struct {
					Type    string   `json:"type"`
					Content string   `json:"content"`
					Alt     string   `json:"alt"`
					Images  []string `json:"images"`
					EndTurn bool     `json:"end_turn"`
					Preview bool     `json:"preview"`
					Widget  *struct {
						Question string `json:"question"`
					} `json:"widget"`
				}
				if err := json.Unmarshal(ev.Message, &payload); err != nil {
					cursor.LastMessageSeq = ev.Seq
					if saveErr := sink.persist(); saveErr != nil {
						return saveErr
					}
					continue
				}
				// 流式预览气泡（preview=true）在正式发布时会原地覆盖同一条事件且保持 sequence 不变：
				// - 若所属 Attempt 仍在运行，停止本轮推进并等待原地转正或清理，既不提前推半截草稿，也不跳过转正后的正式消息；
				// - 若所属 Attempt 已结束（如取消/失败留下的截断草稿），跳过并推进游标，避免阻塞后续正式消息。
				if payload.Preview {
					running, err := d.isAttemptRunning(ctx, ch.WorkspaceID, ev.AttemptID)
					if err != nil {
						return err
					}
					if running {
						break
					}
					cursor.LastMessageSeq = ev.Seq
					if saveErr := sink.persist(); saveErr != nil {
						return saveErr
					}
					continue
				}
				// 非主推通道绝不发送项目主聊天消息，但必须同步静默推进游标水位，
				// 防止后续切为主推通道时将此前积压的主聊天消息一次性灌爆。
				if !isOwnConversation && !isPrimaryPush {
					cursor.LastMessageSeq = ev.Seq
					if saveErr := sink.persist(); saveErr != nil {
						return saveErr
					}
					continue
				}
				if !shouldDeliverChannelMessageBubble(isOwnConversation, payload.EndTurn, payload.Type) {
					cursor.LastMessageSeq = ev.Seq
					if saveErr := sink.persist(); saveErr != nil {
						return saveErr
					}
					continue
				}
				if !isOwnConversation {
					var turnOrigin store.AttemptTurnOrigin
					var foundOrigin bool
					if ev.AttemptID.Valid {
						turnOrigin, foundOrigin, _ = d.store.AttemptTurnOrigin(ctx, ch.WorkspaceID, ev.AttemptID.UUID)
					}
					if !shouldDeliverMainChatMessage(ch.ID, ch.MirrorWebMessages, ev.AttemptID.Valid, turnOrigin, foundOrigin) {
						cursor.LastMessageSeq = ev.Seq
						if saveErr := sink.persist(); saveErr != nil {
							return saveErr
						}
						continue
					}
				}
				body := strings.TrimSpace(payload.Content)
				if body == "" {
					body = strings.TrimSpace(ev.Content)
				}
				if body == "" && payload.Widget != nil {
					body = strings.TrimSpace(payload.Widget.Question)
				}
				body = SanitizeExternalCardLinks(body)
				body = appendOutboundImageLinks(body, payload.Alt, payload.Images)
				if body == "" {
					cursor.LastMessageSeq = ev.Seq
					if saveErr := sink.persist(); saveErr != nil {
						return saveErr
					}
					continue
				}
				outText := body
				isProactive := !isOwnConversation
				if !isOwnConversation && card.IsMainChat {
					outText = formatMainChatMirrorText(body)
				}
				// 日常对话回复与主聊天单向镜像均保持干净纯文本，不再末尾拼接冗余「查看卡片：https://...」。
				eventKey := fmt.Sprintf("msg:%s:%s:%d", ch.ID, card.ID, ev.Seq)
				if err := sink.deliver(eventKey, weixinNoticeMainChat, OutboundMessage{
					Text:      outText,
					Proactive: isProactive,
				}); err != nil {
					return err
				}
				cursor.LastMessageSeq = ev.Seq
				if saveErr := sink.persist(); saveErr != nil {
					return saveErr
				}
			}
		}

		// 推进 comment 游标但不回传人类评论原文（即便开启 mirror_web_messages 也只推 AI 最终回复）。
		if comments, err := d.listCardEventsAfter(ctx, ch.WorkspaceID, card.ID, string(domain.EventTypeComment), cursor.LastCommentSeq); err == nil && len(comments) > 0 {
			cursor.LastCommentSeq = comments[len(comments)-1].Seq
			if saveErr := sink.persist(); saveErr != nil {
				return saveErr
			}
		}
	}

	// 2. 项目内关键高价值提醒：Todo 进入 Review 待验收（保留卡片直达链接，方便去 Web 验收）。
	// 当 Todo 的监督回调目标落到本通道专属讨论卡或项目主聊天时，对应讨论卡会收到系统终态回调并回复总结，
	// 因此跳过重复的纯模板提醒；仅当回调落到其它普通讨论卡（或无活跃目标讨论）时发送模板提醒。
	// 非主推通道跳过发送并静默推进状态游标，防止多通道重复提醒与切换主推后灌爆。
	if statuses, err := d.listCardEventsAfter(ctx, ch.WorkspaceID, card.ID, string(domain.EventTypeStatusChange), cursor.LastStatusSeq); err == nil {
		for _, ev := range statuses {
			if isPrimaryPush {
				lower := strings.ToLower(strings.TrimSpace(ev.Content))
				if strings.HasSuffix(lower, "-> review") || strings.Contains(lower, "-> review") {
					_, handledByChannel := supervisorCallbackHandledByChannel(ch, card)
					if !(card.Kind == domain.CardKindTodo && handledByChannel) {
						text := fmt.Sprintf("【待验收】%s 已进入 Review，请及时核查确认。", card.Title)
						eventKey := fmt.Sprintf("status:%s:%s:%d", ch.ID, card.ID, ev.Seq)
						if err := sink.deliver(eventKey, weixinNoticeReview, OutboundMessage{
							Text:      text,
							CardURL:   cardURL,
							Proactive: true,
						}); err != nil {
							return err
						}
					}
				}
			}
			cursor.LastStatusSeq = ev.Seq
			if saveErr := sink.persist(); saveErr != nil {
				return saveErr
			}
		}
	}

	// 3. 项目内关键高价值提醒：任务失败/超时熔断（保留卡片直达链接）。
	// 若该失败 Attempt 已成功入队回调到本通道专属讨论卡或项目主聊天，则跳过重复模板提醒。
	// 非主推通道跳过发送并静默推进 Attempt 游标。
	if attemptID, status, errSummary, ok := d.latestCardAttempt(ctx, ch.WorkspaceID, card.ID); ok {
		if !cursor.LastAttemptID.Valid || attemptID != cursor.LastAttemptID.UUID || status != cursor.LastAttemptStatus {
			if isPrimaryPush && (status == string(domain.AttemptStatusFailed) || status == string(domain.AttemptStatusExpired)) {
				targetDiscID, handledByChannel := supervisorCallbackHandledByChannel(ch, card)
				if !(handledByChannel && d.hasSupervisorFailureCallbackOnDiscussion(ctx, ch.WorkspaceID, targetDiscID, card.ID, attemptID)) {
					reason := strings.TrimSpace(errSummary)
					if reason == "" {
						reason = status
					}
					text := fmt.Sprintf("【执行异常】%s 执行失败/超时：%s", card.Title, reason)
					eventKey := fmt.Sprintf("attempt:%s:%s:%s:%s", ch.ID, card.ID, attemptID, status)
					if err := sink.deliver(eventKey, weixinNoticeFailure, OutboundMessage{
						Text:      text,
						CardURL:   cardURL,
						Proactive: true,
					}); err != nil {
						return err
					}
				}
			}
			cursor.LastAttemptID = uuid.NullUUID{UUID: attemptID, Valid: true}
			cursor.LastAttemptStatus = status
			if saveErr := sink.persist(); saveErr != nil {
				return saveErr
			}
		}
	}

	// 4. 项目内关键高价值提醒：Tool Guard 审批挂起（仅推项目唯一主推通道，保留卡片直达链接；
	// Web 端与 Web Push 照常触发，非主推通道跳过发送并静默推进审批游标）。
	if approvalID, toolName, reason, ok := d.latestPendingApproval(ctx, ch.WorkspaceID, card.ID); ok {
		if !cursor.LastApprovalID.Valid || cursor.LastApprovalID.UUID != approvalID {
			if isPrimaryPush {
				text := fmt.Sprintf("【安全审批挂起】%s 请求执行受保护工具 `%s`：%s", card.Title, toolName, strings.TrimSpace(reason))
				eventKey := fmt.Sprintf("approval:%s:%s:%s", ch.ID, card.ID, approvalID)
				if err := sink.deliver(eventKey, weixinNoticeApproval, OutboundMessage{
					Text:      text,
					CardURL:   cardURL,
					Proactive: !isOwnConversation,
				}); err != nil {
					return err
				}
			}
			cursor.LastApprovalID = uuid.NullUUID{UUID: approvalID, Valid: true}
			if saveErr := sink.persist(); saveErr != nil {
				return saveErr
			}
		}
	}

	return nil
}

func (d *Dispatcher) deliverScheduledPushChannel(ctx context.Context, ch store.RemoteChannel, cards []cardSummary) (bool, error) {
	batch := newWeixinOutboundBatch(d, ch)
	var firstCardErr error
	for _, card := range cards {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if card.Kind != domain.CardKindOngoing {
			continue
		}
		if ch.TargetCardID.Valid && card.ID != ch.TargetCardID.UUID {
			continue
		}
		// 微信通道：额度冷却期不投递积压，把主动推送额度让给额度恢复后的合并补发。
		if batch != nil && firstCardErr == nil && d.weixinBacklogBlocked(ctx, ch) {
			return true, nil
		}
		sink := &cardOutbound{d: d, ctx: ctx, ch: ch, card: card, batch: batch}
		if err := d.deliverScheduledPushCard(sink); err != nil {
			d.logger.Warn("deliver scheduled_push card failed",
				"channel_id", ch.ID, "card_id", card.ID, "err", err)
			if firstCardErr == nil {
				firstCardErr = err
			}
			if errors.Is(err, ErrWeixinSendThrottled) {
				return false, err
			}
			continue
		}
	}
	if firstCardErr != nil {
		return false, firstCardErr
	}
	return d.flushWeixinBacklog(ctx, batch)
}

func (d *Dispatcher) deliverScheduledPushCard(sink *cardOutbound) error {
	ch, card, ctx := sink.ch, sink.card, sink.ctx

	cursor, exists, err := d.store.GetChannelOutboundCursor(ctx, ch.WorkspaceID, ch.ID, card.ID)
	if err != nil {
		return err
	}
	if !exists {
		cursor = d.seedInitialCursor(ctx, ch, card.ID)
		if err := d.persistCursor(ctx, cursor); err != nil {
			return err
		}
	}
	sink.cursor = &cursor

	cardURL := ChannelCardURL(d.publicURL, card.ProjectID, card.ID)

	// 1. Ongoing 巡检汇报（checkin）：仅 WARNING/CRITICAL 附带卡片直达链接，正常健康巡检精简不附链接。
	if checkins, err := d.listCardEventsAfter(ctx, ch.WorkspaceID, card.ID, string(domain.EventTypeCheckin), cursor.LastCheckinSeq); err == nil {
		for _, ev := range checkins {
			status := strings.TrimSpace(ev.CheckinStatus)
			if !(ch.PushFilter == domain.ChannelPushFilterWarningsOnly &&
				status != string(domain.CheckinWarning) &&
				status != string(domain.CheckinCritical)) {
				text := fmt.Sprintf("【定时巡检·%s】%s\n%s", strings.ToUpper(status), card.Title, SanitizeExternalCardLinks(strings.TrimSpace(ev.Content)))
				outURL := ""
				if shouldAttachCardURLForCheckin(status) {
					outURL = cardURL
				}
				eventKey := fmt.Sprintf("checkin:%s:%s:%d", ch.ID, card.ID, ev.Seq)
				if err := sink.deliver(eventKey, weixinNoticeCheckin, OutboundMessage{
					Text:      text,
					CardURL:   outURL,
					Proactive: true,
				}); err != nil {
					return err
				}
			}
			cursor.LastCheckinSeq = ev.Seq
			if saveErr := sink.persist(); saveErr != nil {
				return saveErr
			}
		}
	}

	// 2. Ongoing 定时执行的终态回复气泡（仅 push_filter=all 时同步普通终态汇总，精简不附冗余链接）
	if msgs, err := d.listCardEventsAfter(ctx, ch.WorkspaceID, card.ID, "message", cursor.LastMessageSeq); err == nil {
		for _, ev := range msgs {
			var payload struct {
				Content string   `json:"content"`
				Alt     string   `json:"alt"`
				Images  []string `json:"images"`
				EndTurn bool     `json:"end_turn"`
				Preview bool     `json:"preview"`
			}
			if err := json.Unmarshal(ev.Message, &payload); err == nil {
				if payload.Preview {
					running, err := d.isAttemptRunning(ctx, ch.WorkspaceID, ev.AttemptID)
					if err != nil {
						return err
					}
					if running {
						break
					}
					cursor.LastMessageSeq = ev.Seq
					if saveErr := sink.persist(); saveErr != nil {
						return saveErr
					}
					continue
				}
				if ch.PushFilter != domain.ChannelPushFilterWarningsOnly && payload.EndTurn {
					body := strings.TrimSpace(payload.Content)
					if body == "" {
						body = strings.TrimSpace(ev.Content)
					}
					body = SanitizeExternalCardLinks(body)
					body = appendOutboundImageLinks(body, payload.Alt, payload.Images)
					if body != "" {
						text := fmt.Sprintf("【定时任务汇报】%s\n%s", card.Title, body)
						eventKey := fmt.Sprintf("sched_msg:%s:%s:%d", ch.ID, card.ID, ev.Seq)
						if err := sink.deliver(eventKey, weixinNoticeSchedule, OutboundMessage{
							Text:      text,
							Proactive: true,
						}); err != nil {
							return err
						}
					}
				}
			}
			cursor.LastMessageSeq = ev.Seq
			if saveErr := sink.persist(); saveErr != nil {
				return saveErr
			}
		}
	}

	// 3. Ongoing 定时执行失败/超时熔断告警（无论 all 还是 warnings_only 都必须推送并附带直达链接）
	if attemptID, status, errSummary, ok := d.latestCardAttempt(ctx, ch.WorkspaceID, card.ID); ok {
		if !cursor.LastAttemptID.Valid || attemptID != cursor.LastAttemptID.UUID || status != cursor.LastAttemptStatus {
			if status == string(domain.AttemptStatusFailed) || status == string(domain.AttemptStatusExpired) {
				reason := strings.TrimSpace(errSummary)
				if reason == "" {
					reason = status
				}
				text := fmt.Sprintf("【定时任务异常】%s 执行失败/超时：%s", card.Title, reason)
				eventKey := fmt.Sprintf("sched_attempt:%s:%s:%s:%s", ch.ID, card.ID, attemptID, status)
				if err := sink.deliver(eventKey, weixinNoticeFailure, OutboundMessage{
					Text:      text,
					CardURL:   cardURL,
					Proactive: true,
				}); err != nil {
					return err
				}
			}
			cursor.LastAttemptID = uuid.NullUUID{UUID: attemptID, Valid: true}
			cursor.LastAttemptStatus = status
			if saveErr := sink.persist(); saveErr != nil {
				return saveErr
			}
		}
	}

	return nil
}

func appendOutboundImageLinks(body, alt string, images []string) string {
	var clean []string
	for _, raw := range images {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			clean = append(clean, trimmed)
		}
	}
	if len(clean) == 0 {
		return body
	}
	var lines []string
	if body != "" {
		lines = append(lines, body)
	} else if trimmedAlt := strings.TrimSpace(alt); trimmedAlt != "" {
		lines = append(lines, trimmedAlt)
	}
	for _, imgURL := range clean {
		lines = append(lines, imgURL)
	}
	return strings.Join(lines, "\n")
}

// seedInitialCursor 在首次初始化某卡片游标时，仅跳过早于通道创建时间之前的旧历史事件，
// 通道创建之后才产生的事件仍会被正常投递。
func (d *Dispatcher) seedInitialCursor(ctx context.Context, ch store.RemoteChannel, cardID uuid.UUID) store.RemoteChannelOutboundCursor {
	seqs := d.maxEventSequences(ctx, ch.WorkspaceID, cardID, ch.CreatedAt)
	return store.RemoteChannelOutboundCursor{
		WorkspaceID:    ch.WorkspaceID,
		ChannelID:      ch.ID,
		CardID:         cardID,
		LastMessageSeq: seqs["message"],
		LastCommentSeq: seqs[string(domain.EventTypeComment)],
		LastCheckinSeq: seqs[string(domain.EventTypeCheckin)],
		LastStatusSeq:  seqs[string(domain.EventTypeStatusChange)],
	}
}

// maxEventSequences 一次取回出站关心的四类事件水位。
// before 为零时取当前最大序号；否则只统计该时刻之前的事件，供首次绑定静默锚定。
func (d *Dispatcher) maxEventSequences(ctx context.Context, workspaceID, cardID uuid.UUID, before time.Time) map[string]int64 {
	seqs := map[string]int64{}
	var (
		rows *sqldb.Rows
		err  error
	)
	if before.IsZero() {
		rows, err = d.store.Pool().Query(ctx, `
			SELECT event_type, COALESCE(MAX(sequence), 0)
			FROM events
			WHERE workspace_id = $1 AND card_id = $2
			  AND event_type IN ('message', 'comment', 'checkin', 'status_change')
			GROUP BY event_type
		`, workspaceID, cardID)
	} else {
		rows, err = d.store.Pool().Query(ctx, `
			SELECT event_type, COALESCE(MAX(sequence), 0)
			FROM events
			WHERE workspace_id = $1 AND card_id = $2 AND created_at < $3
			  AND event_type IN ('message', 'comment', 'checkin', 'status_change')
			GROUP BY event_type
		`, workspaceID, cardID, before)
	}
	if err != nil {
		return seqs
	}
	defer rows.Close()
	for rows.Next() {
		var eventType string
		var seq int64
		if scanErr := rows.Scan(&eventType, &seq); scanErr != nil {
			break
		}
		seqs[eventType] = seq
	}
	return seqs
}
