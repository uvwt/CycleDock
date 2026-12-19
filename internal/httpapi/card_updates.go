package httpapi

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"

	"github.com/uvwt/CycleDock/internal/sqldb"
)

const (
	// 工作区业务快照短 TTL：单实例由 realtime.Hub 版本号在写入提交瞬间失效，
	// 2 秒 TTL 仅兜底跨实例写入，确保多端 SSE 与 Web Push 并发刷新时零脏读且不重复打库。
	defaultCardUpdatesCacheTTL = 2 * time.Second
	cardUpdatesQueryTimeout    = 15 * time.Second
	// streamCardUpdates 收到工作区变更信号后的短合并窗口：
	// 首次变更立即送达，200ms 内的连续写入合并为一次尾沿刷新，避免单 Turn 高频落库放大查询。
	cardUpdatesWakeCooldown = 200 * time.Millisecond
)

type cardUpdate struct {
	ID                     string `json:"id"`
	ProjectID              string `json:"project_id"`
	Kind                   string `json:"kind"`
	Title                  string `json:"title"`
	NotificationsMuted     bool   `json:"notifications_muted"`
	BuiltInAgentEnabled    bool   `json:"builtin_agent_enabled"`
	NotificationSuppressed bool   `json:"notification_suppressed"`
	Revision               string `json:"revision"`
	ReadRevision           string `json:"read_revision,omitempty"`
	EventSequence          string `json:"event_sequence"`
	MessagePreview         string `json:"message_preview"`
	// PendingApprovalCount 是该卡片当前待人工审批的数量；
	// NotificationKind 区分普通模型消息（"message"）与待人工确认工具审批（"tool_approval"），
	// 用于实现“卡片静音屏蔽普通消息，但工具审批穿透静音”的产品语义。
	PendingApprovalCount int    `json:"pending_approval_count"`
	NotificationKind     string `json:"notification_kind"`
	AttemptStatus        string `json:"attempt_status"`
	// Todo 完成/待验收通知偏好与判定结果：前端在页内通知链路复用同一判定，避免与后端 WebPush 分叉。
	TodoNotificationMode               string `json:"todo_notification_mode"`
	TodoCompletionNotificationsEnabled bool   `json:"todo_completion_notifications_enabled"`
	TodoCompletionNotification         bool   `json:"todo_completion_notification"`
	NotificationTriggerKey             string `json:"-"`
	NotificationUrgent                 bool   `json:"-"`
	ConfirmationRound                  int64  `json:"-"`
	LatestAttemptID                    string `json:"-"`
	NotificationAttemptID              string `json:"-"`
	NotificationAttemptStatus          string `json:"-"`
	LatestApprovalID                   string `json:"-"`
	IsMainChat                         bool   `json:"-"`
	HasChannelConversation             bool   `json:"-"`
}

type cardUpdatesCacheEntry struct {
	version   uint64
	updates   []cardUpdate
	expiresAt time.Time
}

// cardUpdatesCache 缓存工作区级共享的卡片业务事实（不含按 sourceID 区分的已读游标），
// 并通过按 (workspaceID, version) 隔离的 singleflight 合并同瞬间多标签页与 Web Push 并发查询。
type cardUpdatesCache struct {
	mu      sync.RWMutex
	entries map[uuid.UUID]cardUpdatesCacheEntry
	sf      singleflight.Group
	ttl     time.Duration
}

func newCardUpdatesCache() *cardUpdatesCache {
	return &cardUpdatesCache{
		entries: make(map[uuid.UUID]cardUpdatesCacheEntry),
		ttl:     defaultCardUpdatesCacheTTL,
	}
}

func (c *cardUpdatesCache) get(workspaceID uuid.UUID, version uint64, now time.Time) ([]cardUpdate, bool) {
	c.mu.RLock()
	entry, ok := c.entries[workspaceID]
	c.mu.RUnlock()
	if !ok || entry.version != version || !now.Before(entry.expiresAt) {
		return nil, false
	}
	return entry.updates, true
}

func (c *cardUpdatesCache) set(workspaceID uuid.UUID, version uint64, updates []cardUpdate, now time.Time) {
	c.mu.Lock()
	c.entries[workspaceID] = cardUpdatesCacheEntry{
		version:   version,
		updates:   updates,
		expiresAt: now.Add(c.ttl),
	}
	c.mu.Unlock()
}

func (c *cardUpdatesCache) getOrLoad(
	ctx context.Context,
	workspaceID uuid.UUID,
	version uint64,
	currentVersion func() uint64,
	load func(context.Context) ([]cardUpdate, error),
) ([]cardUpdate, error) {
	if cached, ok := c.get(workspaceID, version, time.Now()); ok {
		return cached, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 按 workspaceID + version 分组 singleflight，避免写入提交后的新版本误复用旧版本的在途查询。
	sfKey := workspaceID.String() + ":" + strconv.FormatUint(version, 10)
	ch := c.sf.DoChan(sfKey, func() (any, error) {
		if cached, ok := c.get(workspaceID, version, time.Now()); ok {
			return cached, nil
		}
		queryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cardUpdatesQueryTimeout)
		defer cancel()
		updates, err := load(queryCtx)
		if err != nil {
			return nil, err
		}
		// 仅当查询期间未发生新的业务写入时才回填缓存，彻底避免旧快照覆盖新状态。
		if currentVersion() == version {
			c.set(workspaceID, version, updates, time.Now())
		}
		return updates, nil
	})

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.([]cardUpdate), nil
	}
}

// 只比较持久业务变化，排除 token、阶段文案和 heartbeat，避免流式输出造成通知轰炸。
func (api *API) cardUpdates(ctx context.Context, workspaceID uuid.UUID) ([]cardUpdate, error) {
	return api.cardUpdatesForSource(ctx, workspaceID, uuid.Nil)
}

// cardUpdatesForSource 在工作空间级业务 Revision 之外，按 Human Source 附带只读态版本 ReadRevision，
// 使同账号多端通过 SSE 实时同步已读/标未读状态，同时保持工作空间级业务快照可被多标签页与 Web Push 共享。
func (api *API) cardUpdatesForSource(ctx context.Context, workspaceID, sourceID uuid.UUID) ([]cardUpdate, error) {
	base, err := api.workspaceCardUpdates(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	// 复制一份切片避免调用方或已读游标拼装污染共享缓存。
	updates := append([]cardUpdate(nil), base...)
	if sourceID == uuid.Nil || len(updates) == 0 {
		return updates, nil
	}
	if err := api.applyReadCursorsForSource(ctx, workspaceID, sourceID, updates); err != nil {
		return nil, err
	}
	return updates, nil
}

func (api *API) workspaceCardUpdates(ctx context.Context, workspaceID uuid.UUID) ([]cardUpdate, error) {
	// 无 Hub 时（如直接构造 &API{pool: pool} 的单测）直接查库，避免缺少失效信号产生陈旧读取。
	if api.live == nil || api.updatesCache == nil {
		return api.loadWorkspaceCardUpdates(ctx, workspaceID)
	}
	version := api.live.WorkspaceVersion(workspaceID)
	return api.updatesCache.getOrLoad(
		ctx,
		workspaceID,
		version,
		func() uint64 { return api.live.WorkspaceVersion(workspaceID) },
		func(queryCtx context.Context) ([]cardUpdate, error) {
			return api.loadWorkspaceCardUpdates(queryCtx, workspaceID)
		},
	)
}

func (api *API) applyReadCursorsForSource(
	ctx context.Context,
	workspaceID, sourceID uuid.UUID,
	updates []cardUpdate,
) error {
	// 走 card_read_cursors 主键前缀 (workspace_id, source_id, card_id) 范围扫描，仅读取当前 Human Source 私有游标。
	rows, err := api.pool.Query(ctx, `
SELECT card_id::text, last_read_message_sequence, marked_unread
FROM card_read_cursors
WHERE workspace_id = $1 AND source_id = $2`, workspaceID, sourceID)
	if err != nil {
		return err
	}
	defer rows.Close()

	type readCursor struct {
		lastReadSeq  int64
		markedUnread bool
	}
	cursors := make(map[string]readCursor, len(updates))
	for rows.Next() {
		var (
			cardIDStr string
			cursor    readCursor
		)
		if err := rows.Scan(&cardIDStr, &cursor.lastReadSeq, &cursor.markedUnread); err != nil {
			return err
		}
		cursors[cardIDStr] = cursor
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for i := range updates {
		cursor := cursors[updates[i].ID]
		updates[i].ReadRevision = strconv.FormatInt(cursor.lastReadSeq, 10) + ":" + strconv.FormatBool(cursor.markedUnread)
	}
	return nil
}

func (api *API) loadWorkspaceCardUpdates(ctx context.Context, workspaceID uuid.UUID) ([]cardUpdate, error) {
	query := workspaceCardUpdatesSQLiteQuery
	if api.pool.Dialect() == sqldb.DialectPostgres {
		query = workspaceCardUpdatesPostgresQuery
	}

	rows, err := api.pool.Query(ctx, query, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	updates := make([]cardUpdate, 0)
	discussions := make(map[uuid.UUID]discussionNotificationInfo)
	suppressionRows := make([]cardSuppressionRow, 0)

	for rows.Next() {
		var (
			update                  cardUpdate
			cardUpdatedAt           sqldb.Timestamptz
			todoState               string
			discussionState         string
			confirmationRound       int64
			sourceDiscussionID      uuid.NullUUID
			mainDiscussionID        uuid.NullUUID
			latestEventSeq          sqldb.Int8
			latestAttemptID         sqldb.Text
			latestAttemptStatus     sqldb.Text
			maxTurnSeq              sqldb.Int8
			maxTurnCancelledAt      sqldb.Timestamptz
			maxScheduleUpdatedAt    sqldb.Timestamptz
			activeScheduleCount     int64
			pendingApprovalCount    int
			latestApprovalID        sqldb.Text
			notifSeq                sqldb.Int8
			notifEventType          sqldb.Text
			notifContent            sqldb.Text
			notifMsgRaw             []byte
			notifAttemptID          uuid.NullUUID
			notifAttemptStatus      string
			notifTurnSource         string
			notifTurnIdempotencyKey string
			notifTurnContent        string
			fromRemoteChannel       bool
			todoNotificationMode    string
			todoCompletionEnabled   bool
			isMainChat              bool
			hasChannelConversation  bool
		)
		if err := rows.Scan(
			&update.ID,
			&update.ProjectID,
			&update.Kind,
			&update.Title,
			&update.NotificationsMuted,
			&update.BuiltInAgentEnabled,
			&todoNotificationMode,
			&todoCompletionEnabled,
			&isMainChat,
			&hasChannelConversation,
			&cardUpdatedAt,
			&todoState,
			&discussionState,
			&confirmationRound,
			&sourceDiscussionID,
			&mainDiscussionID,
			&latestEventSeq,
			&latestAttemptID,
			&latestAttemptStatus,
			&maxTurnSeq,
			&maxTurnCancelledAt,
			&maxScheduleUpdatedAt,
			&activeScheduleCount,
			&pendingApprovalCount,
			&latestApprovalID,
			&notifSeq,
			&notifEventType,
			&notifContent,
			&notifMsgRaw,
			&notifAttemptID,
			&notifAttemptStatus,
			&notifTurnSource,
			&notifTurnIdempotencyKey,
			&notifTurnContent,
			&fromRemoteChannel,
		); err != nil {
			return nil, err
		}

		update.PendingApprovalCount = pendingApprovalCount
		if latestAttemptStatus.Valid {
			update.AttemptStatus = latestAttemptStatus.String
		}
		if todoNotificationMode == "" {
			todoNotificationMode = "default"
		}
		update.TodoNotificationMode = todoNotificationMode
		update.TodoCompletionNotificationsEnabled = todoCompletionEnabled
		update.ConfirmationRound = confirmationRound
		update.IsMainChat = isMainChat
		update.HasChannelConversation = hasChannelConversation
		if latestAttemptID.Valid {
			update.LatestAttemptID = latestAttemptID.String
		}
		if latestApprovalID.Valid {
			update.LatestApprovalID = latestApprovalID.String
		}
		if notifAttemptID.Valid {
			update.NotificationAttemptID = notifAttemptID.UUID.String()
		}
		update.NotificationAttemptStatus = notifAttemptStatus

		// 在 Go 侧计算确定性的 MD5 Revision，保持 PostgreSQL 与 SQLite 口径完全一致。
		revParts := make([]string, 0, 12)
		if cardUpdatedAt.Valid {
			revParts = append(revParts, cardUpdatedAt.Time.UTC().Format(sqldb.SQLiteTimeLayout))
		}
		revParts = append(revParts, strconv.FormatBool(update.NotificationsMuted))
		revParts = append(revParts, strconv.FormatBool(update.BuiltInAgentEnabled))
		revParts = append(revParts, update.TodoNotificationMode)
		revParts = append(revParts, strconv.FormatBool(update.TodoCompletionNotificationsEnabled))
		if latestEventSeq.Valid {
			revParts = append(revParts, strconv.FormatInt(latestEventSeq.Int64, 10))
		}
		if latestAttemptID.Valid {
			revParts = append(revParts, latestAttemptID.String)
		}
		if latestAttemptStatus.Valid {
			revParts = append(revParts, latestAttemptStatus.String)
		}
		if maxTurnSeq.Valid {
			revParts = append(revParts, strconv.FormatInt(maxTurnSeq.Int64, 10))
		}
		if maxTurnCancelledAt.Valid {
			revParts = append(revParts, maxTurnCancelledAt.Time.UTC().Format(sqldb.SQLiteTimeLayout))
		}
		if maxScheduleUpdatedAt.Valid {
			revParts = append(revParts, maxScheduleUpdatedAt.Time.UTC().Format(sqldb.SQLiteTimeLayout))
		}
		revParts = append(revParts, strconv.FormatInt(activeScheduleCount, 10))
		revParts = append(revParts, strconv.Itoa(pendingApprovalCount))
		if latestApprovalID.Valid {
			revParts = append(revParts, latestApprovalID.String)
		}
		sum := md5.Sum([]byte(strings.Join(revParts, "|")))
		update.Revision = hex.EncodeToString(sum[:])

		update.EventSequence = "0"
		var msgType string
		if notifSeq.Valid && notifEventType.Valid {
			update.EventSequence = strconv.FormatInt(notifSeq.Int64, 10)
			update.NotificationKind = notifEventType.String
			update.MessagePreview, msgType = extractNotificationPreview(notifEventType.String, notifContent.String, notifMsgRaw)
		}

		cardIdx := len(updates)
		updates = append(updates, update)

		cardUUID, parseErr := uuid.Parse(update.ID)
		if parseErr != nil {
			continue
		}
		if update.Kind == "discussion" {
			discussions[cardUUID] = discussionNotificationInfo{
				active: discussionState == "active",
				muted:  update.NotificationsMuted,
			}
		}
		if update.MessagePreview != "" && notifSeq.Valid && notifSeq.Int64 > 0 {
			suppressionRows = append(suppressionRows, cardSuppressionRow{
				updateIdx:                 cardIdx,
				cardID:                    cardUUID,
				kind:                      update.Kind,
				todoState:                 todoState,
				confirmationRound:         confirmationRound,
				sourceDiscussionID:        sourceDiscussionID,
				mainDiscussionID:          mainDiscussionID,
				eventType:                 notifEventType.String,
				messageType:               msgType,
				messageSeq:                notifSeq.Int64,
				messageAttemptID:          notifAttemptID,
				pendingApprovalCount:      pendingApprovalCount,
				messageAttemptStatus:      notifAttemptStatus,
				messageTurnSource:         notifTurnSource,
				messageTurnIdempotencyKey: notifTurnIdempotencyKey,
				messageTurnContent:        notifTurnContent,
				fromRemoteChannel:         fromRemoteChannel,
			})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(updates) == 0 {
		return updates, nil
	}

	if err := api.applySupervisorNotificationSuppressionBatch(ctx, workspaceID, updates, discussions, suppressionRows); err != nil {
		return nil, err
	}
	return updates, nil
}

// extractNotificationPreview 从单条已筛选的最新可通知事件中提取展示摘要与消息类型。
// 通知只取产品时间线中的消息摘要，不读取模型内部思考或原始工具上下文。
func extractNotificationPreview(eventType, content string, msgRaw []byte) (string, string) {
	var rawPreview, msgType string
	if eventType == "tool_approval" {
		rawPreview = strings.TrimSpace(content)
		if rawPreview == "" {
			rawPreview = "需要你审批敏感工具调用"
		}
	} else {
		var meta struct {
			Type   string          `json:"type"`
			Alt    string          `json:"alt"`
			URL    string          `json:"url"`
			Images json.RawMessage `json:"images"`
			Widget *struct {
				Question string `json:"question"`
			} `json:"widget"`
		}
		if len(msgRaw) > 0 {
			_ = json.Unmarshal(msgRaw, &meta)
		}
		msgType = meta.Type
		rawPreview = strings.TrimSpace(content)
		if rawPreview == "" && meta.Widget != nil {
			rawPreview = strings.TrimSpace(meta.Widget.Question)
		}
		if rawPreview == "" {
			rawPreview = strings.TrimSpace(meta.Alt)
		}
		if rawPreview == "" && len(meta.Images) > 0 {
			var imgs []json.RawMessage
			if err := json.Unmarshal(meta.Images, &imgs); err == nil && len(imgs) > 0 {
				if len(imgs) == 1 {
					rawPreview = "[图片]"
				} else {
					rawPreview = fmt.Sprintf("[%d 张图片]", len(imgs))
				}
			}
		}
		if rawPreview == "" {
			rawPreview = strings.TrimSpace(meta.URL)
		}
	}
	preview := []rune(strings.Join(strings.Fields(rawPreview), " "))
	if len(preview) > 180 {
		return string(preview[:180]) + "…", msgType
	}
	return string(preview), msgType
}

// PostgreSQL 路径：
//   - 通过单次 GROUP BY 合并 card_turns(cancelled) / card_schedules / card_tool_approvals(pending)，消除同表重复子查询；
//   - 通过 LATERAL + ORDER BY ... LIMIT 1 命中 turn_attempts_card_latest_idx 与 events_card_notifiable_sequence_idx，
//     每张卡最多读到第一条命中的可通知事件即停止，彻底消除全历史 events 扫表与数 MB 内存排序；
//   - 将 rc_turns 与 base 物化后按需 LATERAL 点查 turn_attempts / card_turns，避免优化器对全工作区 turn_attempts
//     错选 Merge Join、对 remote_channel_inbound_dedup 逐卡循环全表扫，以及对非 discussion 卡片重复读取 card_turns。
const workspaceCardUpdatesPostgresQuery = `
WITH rc_turns AS MATERIALIZED (
  SELECT DISTINCT rcd.turn_id
  FROM remote_channel_inbound_dedup rcd
  JOIN remote_channels rc
    ON rc.id = rcd.channel_id AND rc.workspace_id = rcd.workspace_id
  WHERE rcd.workspace_id = $1
    AND rc.enabled = true
),
base AS MATERIALIZED (
  SELECT
    c.workspace_id,
    c.id,
    c.project_id,
    c.kind,
    c.title,
    c.notifications_muted,
    c.builtin_agent_enabled,
    c.updated_at,
    COALESCE(c.todo_state, '') AS todo_state,
    COALESCE(c.discussion_state, '') AS discussion_state,
    c.confirmation_round,
    c.source_discussion_id,
    p.main_discussion_id,
    c.todo_notification_mode,
    CASE
      WHEN c.todo_notification_mode = 'on' THEN true
      WHEN c.todo_notification_mode = 'off' THEN false
      ELSE COALESCE(wns.todo_completion_notifications_enabled, false)
    END AS todo_completion_notifications_enabled,
    (p.main_discussion_id IS NOT NULL AND p.main_discussion_id = c.id) AS is_main_chat,
    EXISTS (
      SELECT 1 FROM remote_channels rc_conv
      WHERE rc_conv.workspace_id = c.workspace_id
        AND rc_conv.conversation_card_id = c.id
        AND rc_conv.enabled = true
    ) AS has_channel_conversation,
    (SELECT e.sequence FROM events e WHERE e.workspace_id = c.workspace_id AND e.card_id = c.id ORDER BY e.sequence DESC LIMIT 1) AS latest_event_seq,
    la.latest_attempt_id,
    la.latest_attempt_status,
    la.latest_attempt_turn_id,
    (SELECT t.sequence FROM card_turns t WHERE t.workspace_id = c.workspace_id AND t.card_id = c.id ORDER BY t.sequence DESC LIMIT 1) AS max_turn_seq,
    ctc.max_turn_cancelled_at,
    sched.max_schedule_updated_at,
    COALESCE(sched.active_schedule_count, 0) AS active_schedule_count,
    COALESCE(ap.pending_approval_count, 0) AS pending_approval_count,
    ap.latest_approval_id,
    ne.sequence AS notif_seq,
    ne.event_type AS notif_event_type,
    ne.content AS notif_content,
    ne.message AS notif_message,
    ne.attempt_id AS notif_attempt_id
  FROM cards c
  LEFT JOIN projects p
    ON p.workspace_id = c.workspace_id AND p.id = c.project_id
  LEFT JOIN workspace_notification_settings wns
    ON wns.workspace_id = c.workspace_id
  LEFT JOIN LATERAL (
    SELECT a.id::text AS latest_attempt_id, a.status AS latest_attempt_status, a.turn_id AS latest_attempt_turn_id
    FROM turn_attempts a
    WHERE a.workspace_id = c.workspace_id AND a.card_id = c.id
    ORDER BY a.created_at DESC, a.attempt_number DESC, a.id DESC
    LIMIT 1
  ) la ON true
  LEFT JOIN (
    SELECT card_id, MAX(cancelled_at) AS max_turn_cancelled_at
    FROM card_turns
    WHERE workspace_id = $1 AND cancelled_at IS NOT NULL
    GROUP BY card_id
  ) ctc ON ctc.card_id = c.id
  LEFT JOIN (
    SELECT
      card_id,
      MAX(updated_at) AS max_schedule_updated_at,
      SUM(CASE WHEN archived_at IS NULL THEN 1 ELSE 0 END) AS active_schedule_count
    FROM card_schedules
    WHERE workspace_id = $1
    GROUP BY card_id
  ) sched ON sched.card_id = c.id
  LEFT JOIN (
    SELECT
      card_id,
      COUNT(*) AS pending_approval_count,
      MAX(id::text) AS latest_approval_id
    FROM card_tool_approvals
    WHERE workspace_id = $1 AND status = 'pending'
    GROUP BY card_id
  ) ap ON ap.card_id = c.id
  LEFT JOIN LATERAL (
    SELECT e.sequence, e.event_type, e.content, e.message, e.attempt_id
    FROM events e
    WHERE e.workspace_id = c.workspace_id
      AND e.card_id = c.id
      AND e.event_type IN ('message', 'tool_approval')
      AND (
        (
          e.event_type = 'message'
          AND COALESCE(e.message->>'preview', '') <> 'true'
          AND (
            COALESCE(e.message->>'end_turn', '') = 'true'
            OR COALESCE(e.message->>'type', '') = 'choice'
            -- 消息是否“已定稿”只看它自己所属的 Attempt：运行中的 Attempt 只放行显式收尾的气泡，
            -- Attempt 结束后最后一条气泡才成为卡片摘要。不能借用卡片最新 Attempt 的状态做代理：
            -- 同一张卡的两个 Attempt 可能落在同一个毫秒（SQLite 精度只到毫秒），此时“最新 Attempt”
            -- 会退化成 UUID 随机序，把运行中的中间气泡误判成已定稿。
            OR EXISTS (
              SELECT 1
              FROM turn_attempts na
              WHERE na.workspace_id = e.workspace_id
                AND na.card_id = e.card_id
                AND na.id = e.attempt_id
                AND na.status IN ('completed', 'failed')
            )
          )
        )
        OR (
          e.event_type = 'tool_approval'
          AND COALESCE(ap.pending_approval_count, 0) > 0
          AND EXISTS (
            SELECT 1 FROM card_tool_approvals cta
            WHERE cta.workspace_id = e.workspace_id
              AND cta.card_id = e.card_id
              AND cta.id = e.tool_approval_id
              AND cta.status = 'pending'
          )
        )
      )
    ORDER BY e.sequence DESC
    LIMIT 1
  ) ne ON true
  WHERE c.workspace_id = $1
),
resolved AS (
  SELECT
    b.*,
    CASE
      WHEN b.notif_attempt_id IS NULL THEN ''
      WHEN b.notif_attempt_id::text = b.latest_attempt_id THEN COALESCE(b.latest_attempt_status, '')
      ELSE COALESCE(ma.status, '')
    END AS resolved_attempt_status,
    CASE
      WHEN b.notif_attempt_id IS NULL THEN NULL
      WHEN b.notif_attempt_id::text = b.latest_attempt_id THEN b.latest_attempt_turn_id
      ELSE ma.turn_id
    END AS resolved_turn_id
  FROM base b
  LEFT JOIN LATERAL (
    SELECT a.status, a.turn_id
    FROM turn_attempts a
    WHERE b.notif_attempt_id IS NOT NULL
      AND b.notif_attempt_id::text <> COALESCE(b.latest_attempt_id, '')
      AND a.id = b.notif_attempt_id
      AND a.workspace_id = b.workspace_id
      AND a.card_id = b.id
    LIMIT 1
  ) ma ON true
)
SELECT
  r.id::text,
  r.project_id::text,
  r.kind,
  r.title,
  r.notifications_muted,
  r.builtin_agent_enabled,
  r.todo_notification_mode,
  r.todo_completion_notifications_enabled,
  r.is_main_chat,
  r.has_channel_conversation,
  r.updated_at,
  r.todo_state,
  r.discussion_state,
  r.confirmation_round,
  r.source_discussion_id,
  r.main_discussion_id,
  r.latest_event_seq,
  r.latest_attempt_id,
  r.latest_attempt_status,
  r.max_turn_seq,
  r.max_turn_cancelled_at,
  r.max_schedule_updated_at,
  r.active_schedule_count,
  r.pending_approval_count,
  r.latest_approval_id,
  r.notif_seq,
  r.notif_event_type,
  r.notif_content,
  r.notif_message,
  r.notif_attempt_id,
  r.resolved_attempt_status,
  COALESCE(mt.source, ''),
  COALESCE(mt.idempotency_key, ''),
  COALESCE(mt.content, ''),
  (rct.turn_id IS NOT NULL)
FROM resolved r
LEFT JOIN LATERAL (
  SELECT t.source, t.idempotency_key, t.content
  FROM card_turns t
  WHERE r.kind = 'discussion'
    AND r.resolved_turn_id IS NOT NULL
    AND t.id = r.resolved_turn_id
    AND t.workspace_id = r.workspace_id
    AND t.card_id = r.id
  LIMIT 1
) mt ON true
LEFT JOIN rc_turns rct
  ON rct.turn_id = r.resolved_turn_id
ORDER BY r.id`

// SQLite 路径：与 PostgreSQL 语义和返回列完全对齐。
// 通过 CTE 仅返回每张卡第一条命中的 events.sequence，再按主键 sequence 回表，避免全历史 events 扫表与大内存排序。
const workspaceCardUpdatesSQLiteQuery = `
WITH card_base AS (
  SELECT
    c.id AS card_id,
    c.project_id,
    c.kind,
    c.title,
    c.notifications_muted,
    c.builtin_agent_enabled,
    c.updated_at,
    COALESCE(c.todo_state, '') AS todo_state,
    COALESCE(c.discussion_state, '') AS discussion_state,
    c.confirmation_round,
    c.source_discussion_id,
    p.main_discussion_id,
    c.todo_notification_mode,
    CASE
      WHEN c.todo_notification_mode = 'on' THEN 1
      WHEN c.todo_notification_mode = 'off' THEN 0
      ELSE COALESCE(wns.todo_completion_notifications_enabled, 0)
    END AS todo_completion_notifications_enabled,
    (p.main_discussion_id IS NOT NULL AND p.main_discussion_id = c.id) AS is_main_chat,
    EXISTS (
      SELECT 1 FROM remote_channels rc_conv
      WHERE rc_conv.workspace_id = c.workspace_id
        AND rc_conv.conversation_card_id = c.id
        AND rc_conv.enabled = true
    ) AS has_channel_conversation,
    (SELECT e.sequence FROM events e WHERE e.workspace_id = c.workspace_id AND e.card_id = c.id ORDER BY e.sequence DESC LIMIT 1) AS latest_event_seq,
    la.latest_attempt_id,
    la.latest_attempt_status,
    (SELECT t.sequence FROM card_turns t WHERE t.workspace_id = c.workspace_id AND t.card_id = c.id ORDER BY t.sequence DESC LIMIT 1) AS max_turn_seq,
    ctc.max_turn_cancelled_at,
    sched.max_schedule_updated_at,
    COALESCE(sched.active_schedule_count, 0) AS active_schedule_count,
    COALESCE(ap.pending_approval_count, 0) AS pending_approval_count,
    ap.latest_approval_id,
    (
      SELECT e.sequence
      FROM events e
      WHERE e.workspace_id = c.workspace_id
        AND e.card_id = c.id
        AND e.event_type IN ('message', 'tool_approval')
        AND (
          (
            e.event_type = 'message'
            AND COALESCE(json_extract(e.message, '$.preview'), 0) NOT IN (1, 'true')
            AND (
              COALESCE(json_extract(e.message, '$.end_turn'), 0) IN (1, 'true')
              OR COALESCE(json_extract(e.message, '$.type'), '') = 'choice'
              -- 与 PostgreSQL 路径一致：气泡是否“已定稿”只看它自己所属的 Attempt，
              -- 不借用卡片最新 Attempt 的状态，避免同毫秒创建的两个 Attempt 随机决定预览。
              OR EXISTS (
                SELECT 1
                FROM turn_attempts na
                WHERE na.workspace_id = e.workspace_id
                  AND na.card_id = e.card_id
                  AND na.id = e.attempt_id
                  AND na.status IN ('completed', 'failed')
              )
            )
          )
          OR (
            e.event_type = 'tool_approval'
            AND COALESCE(ap.pending_approval_count, 0) > 0
            AND EXISTS (
              SELECT 1 FROM card_tool_approvals cta
              WHERE cta.workspace_id = e.workspace_id
                AND cta.card_id = e.card_id
                AND cta.id = e.tool_approval_id
                AND cta.status = 'pending'
            )
          )
        )
      ORDER BY e.sequence DESC
      LIMIT 1
    ) AS notif_event_seq
  FROM cards c
  LEFT JOIN projects p
    ON p.workspace_id = c.workspace_id AND p.id = c.project_id
  LEFT JOIN workspace_notification_settings wns
    ON wns.workspace_id = c.workspace_id
  LEFT JOIN (
    SELECT card_id, id AS latest_attempt_id, status AS latest_attempt_status
    FROM (
      SELECT
        card_id,
        id,
        status,
        ROW_NUMBER() OVER (PARTITION BY card_id ORDER BY created_at DESC, attempt_number DESC, id DESC) AS rn
      FROM turn_attempts
      WHERE workspace_id = $1
    )
    WHERE rn = 1
  ) la ON la.card_id = c.id
  LEFT JOIN (
    SELECT card_id, MAX(cancelled_at) AS max_turn_cancelled_at
    FROM card_turns
    WHERE workspace_id = $1 AND cancelled_at IS NOT NULL
    GROUP BY card_id
  ) ctc ON ctc.card_id = c.id
  LEFT JOIN (
    SELECT
      card_id,
      MAX(updated_at) AS max_schedule_updated_at,
      SUM(CASE WHEN archived_at IS NULL THEN 1 ELSE 0 END) AS active_schedule_count
    FROM card_schedules
    WHERE workspace_id = $1
    GROUP BY card_id
  ) sched ON sched.card_id = c.id
  LEFT JOIN (
    SELECT
      card_id,
      COUNT(*) AS pending_approval_count,
      MAX(id) AS latest_approval_id
    FROM card_tool_approvals
    WHERE workspace_id = $1 AND status = 'pending'
    GROUP BY card_id
  ) ap ON ap.card_id = c.id
  WHERE c.workspace_id = $1
)
SELECT
  cb.card_id,
  cb.project_id,
  cb.kind,
  cb.title,
  cb.notifications_muted,
  cb.builtin_agent_enabled,
  cb.todo_notification_mode,
  cb.todo_completion_notifications_enabled,
  cb.is_main_chat,
  cb.has_channel_conversation,
  cb.updated_at,
  cb.todo_state,
  cb.discussion_state,
  cb.confirmation_round,
  cb.source_discussion_id,
  cb.main_discussion_id,
  cb.latest_event_seq,
  cb.latest_attempt_id,
  cb.latest_attempt_status,
  cb.max_turn_seq,
  cb.max_turn_cancelled_at,
  cb.max_schedule_updated_at,
  cb.active_schedule_count,
  cb.pending_approval_count,
  cb.latest_approval_id,
  ne.sequence,
  ne.event_type,
  ne.content,
  ne.message,
  ne.attempt_id,
  COALESCE(ma.status, ''),
  COALESCE(mt.source, ''),
  COALESCE(mt.idempotency_key, ''),
  COALESCE(mt.content, ''),
  EXISTS (
    SELECT 1
    FROM remote_channel_inbound_dedup rcd
    JOIN remote_channels rc
      ON rc.id = rcd.channel_id AND rc.workspace_id = $1
    WHERE ma.turn_id IS NOT NULL
      AND rcd.workspace_id = $1
      AND rcd.turn_id = ma.turn_id
      AND rc.enabled = true
  )
FROM card_base cb
LEFT JOIN events ne
  ON ne.sequence = cb.notif_event_seq
LEFT JOIN turn_attempts ma
  ON ma.workspace_id = $1 AND ma.card_id = cb.card_id AND ma.id = ne.attempt_id
LEFT JOIN card_turns mt
  ON mt.workspace_id = $1 AND mt.card_id = cb.card_id AND mt.id = ma.turn_id
ORDER BY cb.card_id`

// 工作空间级连接不随 Card 路由卸载；重连时发送快照，由客户端保留的版本基线补齐断线期间的更新。
// 优先通过内存 Hub 工作区信号唤醒，并做首沿即时 + 尾沿短防抖合并，避免高频写库时反复重建快照。
func (api *API) streamCardUpdates(w http.ResponseWriter, r *http.Request) {
	identity := identityFromRequest(r)
	workspaceID := identity.WorkspaceID
	sourceID := identity.SourceID
	updates, err := api.cardUpdatesForSource(r.Context(), workspaceID, sourceID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "stream_unsupported", "stream unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	send := func(updates []cardUpdate) bool {
		data, err := json.Marshal(updates)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: cards.snapshot\ndata: %s\n\n", data); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	if !send(updates) {
		return
	}
	previous, _ := json.Marshal(updates)

	var wake <-chan struct{}
	if api.live != nil {
		sub := api.live.SubscribeWorkspace(workspaceID)
		defer sub.Close()
		wake = sub.Events
	}
	// 有实时事件唤醒时，兜底轮询退到 45s；无 Hub（如单测场景）时维持 3s。
	fallbackInterval := 3 * time.Second
	if wake != nil {
		fallbackInterval = 45 * time.Second
	}
	tick := time.NewTicker(fallbackInterval)
	defer tick.Stop()
	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	expire := time.NewTimer(15 * time.Minute)
	defer expire.Stop()

	var (
		lastRefresh   time.Time
		debounceTimer *time.Timer
		debounceCh    <-chan time.Time
	)
	stopDebounce := func() {
		if debounceTimer != nil {
			debounceTimer.Stop()
			debounceTimer = nil
			debounceCh = nil
		}
	}
	defer stopDebounce()

	refresh := func() bool {
		stopDebounce()
		updates, err := api.cardUpdatesForSource(r.Context(), workspaceID, sourceID)
		if err != nil {
			return false
		}
		lastRefresh = time.Now()
		data, _ := json.Marshal(updates)
		if string(data) != string(previous) {
			if !send(updates) {
				return false
			}
			previous = data
		}
		return true
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case <-expire.C:
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case _, ok := <-wake:
			if !ok {
				return
			}
			elapsed := time.Since(lastRefresh)
			if lastRefresh.IsZero() || elapsed >= cardUpdatesWakeCooldown {
				if !refresh() {
					return
				}
				continue
			}
			// 冷却窗口内合并连续信号，保证尾沿补发最终快照且不丢更新。
			if debounceTimer == nil {
				debounceTimer = time.NewTimer(cardUpdatesWakeCooldown - elapsed)
				debounceCh = debounceTimer.C
			}
		case <-debounceCh:
			if !refresh() {
				return
			}
		case <-tick.C:
			if !refresh() {
				return
			}
		}
	}
}
