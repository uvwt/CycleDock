package channels

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
)

const (
	// weixinBacklogSummaryMaxRunes 限制合并摘要长度：整条摘要在微信一条消息里发完，不再拆成多条长文刷屏。
	weixinBacklogSummaryMaxRunes = 400
	// weixinSummaryTitleMaxRunes 控制摘要中单张卡片标题的最大长度，避免个别长标题挤掉其它通知。
	weixinSummaryTitleMaxRunes = 24
	// weixinNoticeLabelMaxRunes 控制未送达账本里「哪些通知没送达」的简述长度。
	weixinNoticeLabelMaxRunes = 80
	// defaultWeixinQuotaRecheckInterval 是额度错误没带最早可用时间时的兜底重查间隔。
	defaultWeixinQuotaRecheckInterval = 15 * time.Minute
	// weixinReplyPendingGrace 限定「已排队未领取 Turn」被视为即将回复的时间窗：
	// 正常入站后回复几十秒内就会开始，异常卡死的排队 Turn 不应该永久压住积压通知。
	weixinReplyPendingGrace = 10 * time.Minute
)

// weixinNoticeKind 标记主动通知的业务来源，用于合并摘要时按重要性归类并给出可读标签。
type weixinNoticeKind string

const (
	weixinNoticeMainChat weixinNoticeKind = "main_chat"
	weixinNoticeCheckin  weixinNoticeKind = "checkin"
	weixinNoticeSchedule weixinNoticeKind = "schedule"
	weixinNoticeReview   weixinNoticeKind = "review"
	weixinNoticeFailure  weixinNoticeKind = "failure"
	weixinNoticeApproval weixinNoticeKind = "approval"
)

// weixinNoticeKindOrder 决定摘要里的分组顺序：需要人工立刻处理的通知排在最前。
var weixinNoticeKindOrder = []weixinNoticeKind{
	weixinNoticeApproval,
	weixinNoticeFailure,
	weixinNoticeReview,
	weixinNoticeSchedule,
	weixinNoticeCheckin,
	weixinNoticeMainChat,
}

// important 标记必须让用户看到的高价值通知：合并摘要时会附上卡片标题，方便判断是否立刻处理。
func (k weixinNoticeKind) important() bool {
	switch k {
	case weixinNoticeApproval, weixinNoticeFailure, weixinNoticeReview:
		return true
	}
	return false
}

func (k weixinNoticeKind) describe() string {
	switch k {
	case weixinNoticeApproval:
		return "安全审批挂起"
	case weixinNoticeFailure:
		return "执行异常"
	case weixinNoticeReview:
		return "待验收"
	case weixinNoticeSchedule:
		return "定时任务汇报"
	case weixinNoticeCheckin:
		return "定时巡检"
	case weixinNoticeMainChat:
		return "主聊天消息"
	}
	return string(k)
}

// weixinNotice 是一条等待合并发送的主动通知。
type weixinNotice struct {
	cardID     uuid.UUID
	cardTitle  string
	eventKey   string
	triggerKey string
	kind       weixinNoticeKind
	text       string
	cardURL    string
}

// weixinOutboundBatch 收集同一微信通道本轮产生的主动通知，并在最后合并成一条摘要发送。
//
// 游标分两种处理：卡片本轮没有待发通知时立刻落盘（用户对话回复不受影响）；
// 有待发通知的卡片则把游标扣在批次里，等摘要真正送达或判定最终未送达后才落盘，
// 这样额度用尽、平台拒绝期间积压既不会丢，也不会因为游标提前推进而误报成功。
type weixinOutboundBatch struct {
	dispatcher *Dispatcher
	channel    store.RemoteChannel
	notices    []weixinNotice
	cursors    map[uuid.UUID]store.RemoteChannelOutboundCursor
	held       map[uuid.UUID]bool
}

func newWeixinOutboundBatch(d *Dispatcher, ch store.RemoteChannel) *weixinOutboundBatch {
	if ch.Platform != domain.ChannelPlatformWeixin {
		return nil
	}
	return &weixinOutboundBatch{
		dispatcher: d,
		channel:    ch,
		cursors:    make(map[uuid.UUID]store.RemoteChannelOutboundCursor),
		held:       make(map[uuid.UUID]bool),
	}
}

// add 把主动通知挂进批次；真正的发送统一在 flushWeixinBacklog 里完成。
func (b *weixinOutboundBatch) add(notice weixinNotice) {
	notice.text = strings.TrimSpace(notice.text)
	if notice.text == "" {
		return
	}
	b.notices = append(b.notices, notice)
	b.held[notice.cardID] = true
}

// finishCard 结束一张卡片的扫描：该卡片有待发通知时先扣住游标，否则立刻落盘。
func (b *weixinOutboundBatch) finishCard(ctx context.Context, cardID uuid.UUID, cursor store.RemoteChannelOutboundCursor) error {
	if b.held[cardID] {
		b.cursors[cardID] = cursor
		return nil
	}
	return b.dispatcher.persistCursor(ctx, cursor)
}

// resolve 落盘所有被扣住的游标：这批通知已经送达或已判定最终未送达，不需要再重扫。
func (b *weixinOutboundBatch) resolve(ctx context.Context) error {
	for cardID, cursor := range b.cursors {
		if err := b.dispatcher.persistCursor(ctx, cursor); err != nil {
			return fmt.Errorf("persist outbound cursor for card %s: %w", cardID, err)
		}
	}
	b.cursors = make(map[uuid.UUID]store.RemoteChannelOutboundCursor)
	b.held = make(map[uuid.UUID]bool)
	return nil
}

// render 渲染实际要发出的文本：只有一条通知时保留原文（不额外包一层，避免重要告警被摘要弱化），
// 多条时合并成一条简短摘要。摘要仍是主动推送，但不伪装成用户交互回复。
func (b *weixinOutboundBatch) render() string {
	if len(b.notices) == 1 {
		return b.notices[0].text
	}
	titlesByKind := make(map[weixinNoticeKind][]string, len(weixinNoticeKindOrder))
	for _, notice := range b.notices {
		titlesByKind[notice.kind] = append(titlesByKind[notice.kind], strings.TrimSpace(notice.cardTitle))
	}

	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("【CycleDock 通知汇总】%d 条通知已合并发送，打开 CycleDock 查看详情。", len(b.notices)))
	for _, kind := range weixinNoticeKindOrder {
		titles := titlesByKind[kind]
		if len(titles) == 0 {
			continue
		}
		builder.WriteString(fmt.Sprintf("\n· %s %d 条", kind.describe(), len(titles)))
		if !kind.important() {
			continue
		}
		// 高价值通知列出卡片标题，用户不进应用也能判断要不要立刻处理。
		var named []string
		for _, title := range titles {
			if title == "" || len(named) == 2 {
				continue
			}
			named = append(named, truncateRunes(title, weixinSummaryTitleMaxRunes))
		}
		if len(named) > 0 {
			builder.WriteString("：" + strings.Join(named, "、"))
			if len(titles) > len(named) {
				builder.WriteString(" 等")
			}
		}
	}
	return truncateRunes(builder.String(), weixinBacklogSummaryMaxRunes)
}

// noticeKey 是本批积压的稳定标识：同一批通知重复重试只会更新同一条未送达记录，不会生成重复账本行。
func (b *weixinOutboundBatch) noticeKey() string {
	if len(b.notices) == 1 {
		return b.notices[0].eventKey
	}
	// 扫描顺序可能变化，先排序再取摘要，保证同一批通知始终得到同一个 key。
	keys := make([]string, 0, len(b.notices))
	for _, notice := range b.notices {
		keys = append(keys, notice.eventKey)
	}
	sort.Strings(keys)
	sum := sha256.Sum256([]byte(strings.Join(keys, "|")))
	return "batch:" + hex.EncodeToString(sum[:8])
}

// label 是通道界面里辨认「哪些通知没送达」的简述：单条取正文首行，多条按类型计数。
func (b *weixinOutboundBatch) label() string {
	if len(b.notices) == 1 {
		return truncateRunes(firstLine(b.notices[0].text), weixinNoticeLabelMaxRunes)
	}
	parts := make([]string, 0, len(weixinNoticeKindOrder))
	for _, kind := range weixinNoticeKindOrder {
		count := 0
		for _, notice := range b.notices {
			if notice.kind == kind {
				count++
			}
		}
		if count > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", kind.describe(), count))
		}
	}
	return truncateRunes(fmt.Sprintf("%d 条通知合并（%s）", len(b.notices), strings.Join(parts, "、")), weixinNoticeLabelMaxRunes)
}

// important 表示本批通知里是否包含必须让用户知晓的高价值通知。
func (b *weixinOutboundBatch) important() bool {
	for _, notice := range b.notices {
		if notice.kind.important() {
			return true
		}
	}
	return false
}

// weixinLedgerState 缓存最近一次写入的未送达状态，避免额度冷却期间每轮重复写库。
type weixinLedgerState struct {
	noticeKey string
	status    domain.ChannelNoticeStatus
	reason    domain.ChannelNoticeReason
	itemCount int
	important bool
	attempts  int
}

// weixinBacklogBlocked 判断本轮是否需要暂缓发送积压主动通知：
//  1. 本地主动推送额度仍在冷却，重试只会白白消耗额度探测；
//  2. 通道专属讨论卡还在产出用户来信的回复——对话回复必须优先，积压摘要等它发完再合并补发。
func (d *Dispatcher) weixinBacklogBlocked(ctx context.Context, ch store.RemoteChannel) bool {
	if retryAt, waiting := d.weixinQuotaWaitAt(ch.ID); waiting && d.now().Before(retryAt) {
		return true
	}
	pending, err := d.channelConversationReplyPending(ctx, ch)
	if err != nil {
		// 查不到对话状态时保持原行为：宁可照旧发送，也不无限期压住积压通知。
		d.logger.Warn("check weixin conversation reply pending failed", "channel_id", ch.ID, "err", err)
		return false
	}
	return pending
}

// channelConversationReplyPending 判断通道专属讨论卡是否仍在产出用户来信的回复：
// 有运行中的 Attempt（正在生成回复），或有刚入队还没被领取的 Turn（回复马上就会开始）。
func (d *Dispatcher) channelConversationReplyPending(ctx context.Context, ch store.RemoteChannel) (bool, error) {
	if !ch.ConversationCardID.Valid || d.store == nil {
		return false, nil
	}
	var pending bool
	err := d.store.Pool().QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM turn_attempts a
			WHERE a.workspace_id = $1 AND a.card_id = $2 AND a.status = $3
		) OR EXISTS (
			SELECT 1 FROM card_turns t
			WHERE t.workspace_id = $1 AND t.card_id = $2
			  AND t.cancelled_at IS NULL
			  AND t.created_at >= $4
			  AND COALESCE(t.idempotency_key, '') NOT LIKE 'builtin-proactive:%'
			  AND COALESCE(t.idempotency_key, '') NOT LIKE 'tool-approval-resolve-%'
			  AND NOT EXISTS (
				SELECT 1 FROM turn_attempts a
				WHERE a.workspace_id = t.workspace_id AND a.turn_id = t.id
			  )
		)
	`, ch.WorkspaceID, ch.ConversationCardID.UUID, string(domain.AttemptStatusRunning), d.now().Add(-weixinReplyPendingGrace)).Scan(&pending)
	if err != nil {
		return false, err
	}
	return pending, nil
}

// weixinQuotaWaitAt 返回该通道主动推送额度的下次可尝试时间。
func (d *Dispatcher) weixinQuotaWaitAt(channelID uuid.UUID) (time.Time, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	retryAt, ok := d.weixinQuotaWait[channelID]
	return retryAt, ok
}

func (d *Dispatcher) setWeixinQuotaWait(channelID uuid.UUID, retryAt time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.weixinQuotaWait[channelID] = retryAt.UTC()
}

func (d *Dispatcher) clearWeixinQuotaWait(channelID uuid.UUID) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.weixinQuotaWait, channelID)
}

// noteWeixinBacklogFailure 记录一次真实的平台发送失败，返回连续失败次数与是否达到死信阈值。
func (d *Dispatcher) noteWeixinBacklogFailure(channelID uuid.UUID) (int, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.weixinBacklogFailures[channelID]++
	attempts := d.weixinBacklogFailures[channelID]
	maxRetries := d.maxEventRetries
	if maxRetries <= 0 {
		maxRetries = defaultDispatcherMaxEventRetries
	}
	return attempts, attempts >= maxRetries
}

func (d *Dispatcher) resetWeixinBacklogFailures(channelID uuid.UUID) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.weixinBacklogFailures, channelID)
}

// flushWeixinBacklog 把本轮积累的主动通知合并发送：
// 单条发原文，多条发一条摘要；只有成功送达或判定最终未送达后才推进被扣住的游标。
// 返回 deferred=true 表示有意暂缓（额度冷却中或对话回复仍在进行），本轮既不发摘要也不推进水位。
func (d *Dispatcher) flushWeixinBacklog(ctx context.Context, b *weixinOutboundBatch) (bool, error) {
	if b == nil || len(b.notices) == 0 {
		return false, nil
	}
	// 合并摘要前先在共享通知账本逐条抢占：Web Push 已送达/正在投递的通知直接剔除，
	// 避免微信摘要与浏览器 Web Push 同时重复提醒；全部被剔除时仅推进被扣住的游标。
	if d.store != nil && b.channel.Role == domain.ChannelRoleMainChat {
		now := d.now()
		kept := make([]weixinNotice, 0, len(b.notices))
		for _, notice := range b.notices {
			if notice.triggerKey == "" {
				kept = append(kept, notice)
				continue
			}
			ok, reason, _, claimErr := d.store.ClaimExternalCardNotificationDelivery(ctx, b.channel.WorkspaceID, notice.cardID, notice.triggerKey, b.channel.ID, now, notificationDeliveryLease)
			if claimErr != nil {
				return false, claimErr
			}
			if !ok {
				d.logger.Info("remote channel notification skipped by dedup",
					"workspace_id", b.channel.WorkspaceID,
					"card_id", notice.cardID,
					"channel_id", b.channel.ID,
					"trigger_key", notice.triggerKey,
					"reason", reason,
				)
				continue
			}
			kept = append(kept, notice)
		}
		b.notices = kept
		if len(b.notices) == 0 {
			if err := b.resolve(ctx); err != nil {
				return false, err
			}
			return false, nil
		}
	}
	text := b.render()
	// 单条通知保留原文与卡片直达链接；多条合并成摘要时不再逐条挂链接，摘要本身就是入口。
	cardURL := ""
	if len(b.notices) == 1 {
		cardURL = b.notices[0].cardURL
	}
	err := d.manager.SendToChannel(ctx, b.channel, OutboundMessage{Text: text, CardURL: cardURL, Proactive: true})
	if err == nil {
		d.clearWeixinQuotaWait(b.channel.ID)
		d.resetWeixinBacklogFailures(b.channel.ID)
		d.markWeixinNoticesDelivered(ctx, b.channel, b.notices)
		if persistErr := b.resolve(ctx); persistErr != nil {
			return false, persistErr
		}
		if resolveErr := d.store.ResolveRemoteChannelWaitingNotices(ctx, b.channel.WorkspaceID, b.channel.ID); resolveErr != nil {
			d.logger.Warn("resolve weixin undelivered notices failed", "channel_id", b.channel.ID, "err", resolveErr)
		}
		d.forgetWeixinLedgerState(b.channel.ID)
		d.logger.Info("weixin backlog delivered as one message",
			"channel_id", b.channel.ID,
			"notices", len(b.notices),
			"runes", utf8.RuneCountInString(text),
		)
		return false, nil
	}
	if errors.Is(err, ErrTargetNotBound) {
		return false, err
	}
	// 本地额度用尽：既不伪装成功，也不丢积压；如实记录「等待重试」，额度释放后再合并补发。
	// 既识别带最早可用时间的具体额度错误，也兼容被中间层包装后只剩哨兵错误的形态。
	if errors.Is(err, ErrWeixinProactiveQuotaExceeded) {
		retryAt := d.now().Add(defaultWeixinQuotaRecheckInterval)
		var quotaErr *weixinProactiveQuotaError
		if errors.As(err, &quotaErr) && !quotaErr.retryAt.IsZero() {
			retryAt = quotaErr.retryAt
		}
		d.setWeixinQuotaWait(b.channel.ID, retryAt)
		d.recordWeixinUndelivered(ctx, b, domain.ChannelNoticeStatusWaiting, domain.ChannelNoticeReasonQuotaExhausted, 1, &retryAt)
		return true, nil
	}
	reason := domain.ChannelNoticeReasonDeliveryFailed
	if errors.Is(err, ErrWeixinSendThrottled) {
		reason = domain.ChannelNoticeReasonPlatformThrottled
	}
	attempts, exhausted := d.noteWeixinBacklogFailure(b.channel.ID)
	if exhausted {
		// 连续失败达到死信阈值：停止重试并标记「最终未送达」，同时推进游标避免永久卡住整条通道。
		d.resetWeixinBacklogFailures(b.channel.ID)
		d.recordWeixinUndelivered(ctx, b, domain.ChannelNoticeStatusUndelivered, reason, attempts, nil)
		d.markWeixinNoticesFinished(ctx, b.channel, b.notices, store.DeliveryExternalSkipped)
		if persistErr := b.resolve(ctx); persistErr != nil {
			return false, persistErr
		}
		d.logger.Error("weixin backlog summary gave up after max retries",
			"channel_id", b.channel.ID,
			"notices", len(b.notices),
			"attempts", attempts,
			"reason", string(reason),
			"err", err,
		)
		return false, nil
	}
	d.recordWeixinUndelivered(ctx, b, domain.ChannelNoticeStatusWaiting, reason, attempts, nil)
	return false, err
}

// markWeixinNoticesDelivered 在微信摘要真正送达后回写共享账本，阻止 Web Push 再补推同一触发。
func (d *Dispatcher) markWeixinNoticesDelivered(ctx context.Context, ch store.RemoteChannel, notices []weixinNotice) {
	if d.store == nil || ch.Role != domain.ChannelRoleMainChat {
		return
	}
	now := d.now()
	for _, notice := range notices {
		if notice.triggerKey == "" {
			continue
		}
		if err := d.store.MarkExternalCardNotificationDelivered(ctx, ch.WorkspaceID, notice.cardID, notice.triggerKey, ch.ID, now); err != nil {
			d.logger.Warn("mark external notification delivered failed",
				"workspace_id", ch.WorkspaceID, "card_id", notice.cardID, "trigger_key", notice.triggerKey, "err", err)
		}
	}
}

// markWeixinNoticesFinished 在微信主动通知最终跳过/达死信阈值后释放账本，让 Web Push 可兜底。
func (d *Dispatcher) markWeixinNoticesFinished(ctx context.Context, ch store.RemoteChannel, notices []weixinNotice, status string) {
	if d.store == nil || ch.Role != domain.ChannelRoleMainChat {
		return
	}
	now := d.now()
	for _, notice := range notices {
		if notice.triggerKey == "" {
			continue
		}
		if err := d.store.MarkExternalCardNotificationFinished(ctx, ch.WorkspaceID, notice.cardID, notice.triggerKey, ch.ID, status, now); err != nil {
			d.logger.Warn("mark external notification finished failed",
				"workspace_id", ch.WorkspaceID, "card_id", notice.cardID, "trigger_key", notice.triggerKey, "err", err)
		}
	}
}

// recordWeixinUndelivered 把未送达的积压如实写进通道界面可见的账本：
// waiting 表示仍在等待重试，undelivered 表示已停止重试的最终未送达。
func (d *Dispatcher) recordWeixinUndelivered(
	ctx context.Context,
	b *weixinOutboundBatch,
	status domain.ChannelNoticeStatus,
	reason domain.ChannelNoticeReason,
	attempts int,
	nextRetryAt *time.Time,
) {
	if d.store == nil {
		return
	}
	if attempts <= 0 {
		attempts = 1
	}
	state := weixinLedgerState{
		noticeKey: b.noticeKey(),
		status:    status,
		reason:    reason,
		itemCount: len(b.notices),
		important: b.important(),
		attempts:  attempts,
	}
	d.mu.Lock()
	previous, cached := d.weixinLedger[b.channel.ID]
	d.mu.Unlock()
	if cached && previous == state {
		return
	}
	notice := store.RemoteChannelUndeliveredNotice{
		WorkspaceID: b.channel.WorkspaceID,
		ChannelID:   b.channel.ID,
		NoticeKey:   state.noticeKey,
		Status:      status,
		Reason:      reason,
		Label:       b.label(),
		ItemCount:   state.itemCount,
		Important:   state.important,
		Attempts:    attempts,
		NextRetryAt: nextRetryAt,
	}
	if err := d.store.SaveRemoteChannelUndeliveredNotice(ctx, notice); err != nil {
		d.logger.Warn("persist weixin undelivered notice failed",
			"channel_id", b.channel.ID, "status", string(status), "err", err)
		return
	}
	d.mu.Lock()
	d.weixinLedger[b.channel.ID] = state
	d.mu.Unlock()
	d.logger.Warn("weixin notices not delivered yet",
		"channel_id", b.channel.ID,
		"status", string(status),
		"reason", string(reason),
		"notices", state.itemCount,
		"attempts", attempts,
	)
}

func (d *Dispatcher) forgetWeixinLedgerState(channelID uuid.UUID) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.weixinLedger, channelID)
}

func firstLine(text string) string {
	text = strings.TrimSpace(text)
	if idx := strings.IndexByte(text, '\n'); idx >= 0 {
		text = strings.TrimSpace(text[:idx])
	}
	return text
}

// truncateRunes 按字符数截断，保证中文标题不会被截半个字，并且结果始终带上省略号说明被裁过。
func truncateRunes(text string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(text) <= maxRunes {
		return text
	}
	runes := []rune(text)
	if maxRunes <= 1 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-1]) + "…"
}
