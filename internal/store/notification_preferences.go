package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store/db"
)

const (
	TodoNotificationModeDefault = "default"
	TodoNotificationModeOn      = "on"
	TodoNotificationModeOff     = "off"

	DeliveryExternalPending   = "pending"
	DeliveryExternalClaimed   = "claimed"
	DeliveryExternalDelivered = "delivered"
	DeliveryExternalFailed    = "failed"
	DeliveryExternalSkipped   = "skipped"

	DeliveryWebPushPending   = "pending"
	DeliveryWebPushClaimed   = "claimed"
	DeliveryWebPushDelivered = "delivered"
)

// NotificationPreferences 是 Workspace 级通知默认偏好；未保存过记录时使用零值（Todo 完成通知默认关闭）。
type NotificationPreferences struct {
	TodoCompletionNotificationsEnabled bool
}

// NormalizeTodoNotificationMode 校验并规整卡片级 Todo 完成通知覆盖值。
func NormalizeTodoNotificationMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	switch mode {
	case TodoNotificationModeDefault, TodoNotificationModeOn, TodoNotificationModeOff:
		return mode, nil
	default:
		return "", errors.New("unsupported todo notification mode")
	}
}

// EffectiveTodoCompletionNotificationsEnabled 统一计算卡片实际生效的待验收/完成通知开关。
// 卡片显式 on/off 永远覆盖 Workspace 默认；default 跟随 Workspace，缺省为关闭。
func EffectiveTodoCompletionNotificationsEnabled(mode string, workspaceDefault bool) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case TodoNotificationModeOn:
		return true
	case TodoNotificationModeOff:
		return false
	default:
		return workspaceDefault
	}
}

func (s *Store) GetNotificationPreferences(ctx context.Context, workspaceID uuid.UUID) (NotificationPreferences, error) {
	var enabled bool
	err := s.pool.QueryRow(ctx, `
		SELECT todo_completion_notifications_enabled
		FROM workspace_notification_settings
		WHERE workspace_id = $1
	`, workspaceID).Scan(&enabled)
	if errors.Is(err, sqldb.ErrNoRows) {
		return NotificationPreferences{}, nil
	}
	if err != nil {
		return NotificationPreferences{}, err
	}
	return NotificationPreferences{TodoCompletionNotificationsEnabled: enabled}, nil
}

func (s *Store) SetTodoCompletionNotificationsEnabled(
	ctx context.Context,
	workspaceID uuid.UUID,
	enabled bool,
) (NotificationPreferences, error) {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO workspace_notification_settings (workspace_id, todo_completion_notifications_enabled)
		VALUES ($1, $2)
		ON CONFLICT (workspace_id) DO UPDATE
		SET todo_completion_notifications_enabled = EXCLUDED.todo_completion_notifications_enabled,
		    updated_at = CURRENT_TIMESTAMP
	`, workspaceID, enabled)
	if err != nil {
		return NotificationPreferences{}, err
	}
	s.notifyWorkspaceChanged(workspaceID)
	return NotificationPreferences{TodoCompletionNotificationsEnabled: enabled}, nil
}

// SetCardNotificationPreferences 在同一事务里更新卡片静音或 Todo 完成通知覆盖值，保留未传入字段的旧值。
func (s *Store) SetCardNotificationPreferences(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	muted *bool,
	todoMode *string,
) (db.Card, error) {
	sets := make([]string, 0, 3)
	args := make([]any, 0, 4)
	add := func(column string, value any) {
		args = append(args, value)
		sets = append(sets, column+" = $"+itoaArg(len(args)))
	}
	if muted != nil {
		add("notifications_muted", *muted)
	}
	if todoMode != nil {
		mode, err := NormalizeTodoNotificationMode(*todoMode)
		if err != nil {
			return db.Card{}, fmt.Errorf("%w: unsupported todo notification mode", domain.ErrInvalidTransition)
		}
		add("todo_notification_mode", mode)
	}
	if len(sets) == 0 {
		return s.GetCard(ctx, workspaceID, cardID)
	}
	sets = append(sets, "updated_at = CURRENT_TIMESTAMP")
	args = append(args, workspaceID, cardID)
	query := `UPDATE cards SET ` + strings.Join(sets, ", ") +
		` WHERE workspace_id = $` + itoaArg(len(args)-1) +
		` AND id = $` + itoaArg(len(args)) + ` RETURNING ` + cardColumns
	card, err := scanCard(s.pool.QueryRow(ctx, query, args...))
	if errors.Is(err, sqldb.ErrNoRows) {
		return db.Card{}, domain.ErrNotFound
	}
	if err != nil {
		return db.Card{}, err
	}
	s.notifyWorkspaceChanged(workspaceID)
	return card, nil
}

func itoaArg(n int) string {
	const digits = "0123456789"
	if n < 10 {
		return digits[n : n+1]
	}
	return digits[n/10:n/10+1] + digits[n%10:n%10+1]
}

const cardColumns = `id, workspace_id, project_id, kind, title, description, discussion_state, todo_state,
	ongoing_state, source_discussion_id, required_confirmations, created_by_source_id, created_at, updated_at,
	create_idempotency_key, create_request_hash, pinned_at, confirmation_round, preferred_model_route_id,
	notifications_muted, builtin_agent_enabled, checkin_criteria, checkin_disabled, preferred_reasoning_effort,
	todo_notification_mode`

func scanCard(row *sqldb.Row) (db.Card, error) {
	var c db.Card
	err := row.Scan(
		&c.ID, &c.WorkspaceID, &c.ProjectID, &c.Kind, &c.Title, &c.Description,
		&c.DiscussionState, &c.TodoState, &c.OngoingState, &c.SourceDiscussionID,
		&c.RequiredConfirmations, &c.CreatedBySourceID, &c.CreatedAt, &c.UpdatedAt,
		&c.CreateIdempotencyKey, &c.CreateRequestHash, &c.PinnedAt, &c.ConfirmationRound,
		&c.PreferredModelRouteID, &c.NotificationsMuted, &c.BuiltinAgentEnabled,
		&c.CheckinCriteria, &c.CheckinDisabled, &c.PreferredReasoningEffort,
		&c.TodoNotificationMode,
	)
	return c, err
}

// CardNotificationDelivery 是单次触发在外部主推与 WebPush 之间的共享投递账本。
type CardNotificationDelivery struct {
	WorkspaceID         uuid.UUID
	CardID              uuid.UUID
	TriggerKey          string
	ExternalStatus      string
	ExternalChannelID   uuid.NullUUID
	ExternalClaimedAt   sqldb.Timestamptz
	ExternalDeliveredAt sqldb.Timestamptz
	ExternalAttempts    int
	WebPushStatus       string
	WebPushClaimedAt    sqldb.Timestamptz
	WebPushDeliveredAt  sqldb.Timestamptz
	CreatedAt           sqldb.Timestamptz
	UpdatedAt           sqldb.Timestamptz
}

const notificationDeliveryColumns = `workspace_id, card_id, trigger_key, external_status,
	external_channel_id, external_claimed_at, external_delivered_at, external_attempts,
	webpush_status, webpush_claimed_at, webpush_delivered_at, created_at, updated_at`

func scanNotificationDelivery(row interface{ Scan(dest ...any) error }) (CardNotificationDelivery, error) {
	var d CardNotificationDelivery
	err := row.Scan(
		&d.WorkspaceID, &d.CardID, &d.TriggerKey, &d.ExternalStatus,
		&d.ExternalChannelID, &d.ExternalClaimedAt, &d.ExternalDeliveredAt, &d.ExternalAttempts,
		&d.WebPushStatus, &d.WebPushClaimedAt, &d.WebPushDeliveredAt, &d.CreatedAt, &d.UpdatedAt,
	)
	return d, err
}

// EnsureCardNotificationDelivery 幂等初始化一次触发的投递账本行，并返回当前状态。
func (s *Store) EnsureCardNotificationDelivery(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	triggerKey string,
) (CardNotificationDelivery, error) {
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO card_notification_deliveries (workspace_id, card_id, trigger_key)
		VALUES ($1, $2, $3)
		ON CONFLICT (workspace_id, card_id, trigger_key) DO NOTHING
	`, workspaceID, cardID, triggerKey); err != nil {
		return CardNotificationDelivery{}, err
	}
	return s.GetCardNotificationDelivery(ctx, workspaceID, cardID, triggerKey)
}

func (s *Store) GetCardNotificationDelivery(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	triggerKey string,
) (CardNotificationDelivery, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+notificationDeliveryColumns+`
		FROM card_notification_deliveries
		WHERE workspace_id = $1 AND card_id = $2 AND trigger_key = $3
	`, workspaceID, cardID, triggerKey)
	return scanNotificationDelivery(row)
}

// ClaimExternalCardNotificationDelivery 为外部主推抢占一次触发。
// 返回 claimed=false 时同时返回原因：webpush_delivered / already_delivered / claimed_by_other。
func (s *Store) ClaimExternalCardNotificationDelivery(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	triggerKey string,
	channelID uuid.UUID,
	now time.Time,
	lease time.Duration,
) (bool, string, CardNotificationDelivery, error) {
	delivery, err := s.EnsureCardNotificationDelivery(ctx, workspaceID, cardID, triggerKey)
	if err != nil {
		return false, "", CardNotificationDelivery{}, err
	}
	if delivery.WebPushStatus == DeliveryWebPushDelivered {
		return false, "webpush_delivered", delivery, nil
	}
	if delivery.ExternalStatus == DeliveryExternalDelivered {
		return false, "already_delivered", delivery, nil
	}
	if delivery.ExternalStatus == DeliveryExternalClaimed &&
		delivery.ExternalClaimedAt.Valid &&
		!delivery.ExternalClaimedAt.Time.Before(now.Add(-lease)) &&
		(!delivery.ExternalChannelID.Valid || delivery.ExternalChannelID.UUID != channelID) {
		return false, "claimed_by_other", delivery, nil
	}
	if delivery.WebPushStatus == DeliveryWebPushClaimed && delivery.WebPushClaimedAt.Valid && !delivery.WebPushClaimedAt.Time.Before(now.Add(-lease)) {
		return false, "webpush_claimed", delivery, nil
	}
	staleBefore := now.Add(-lease)
	row := s.pool.QueryRow(ctx, `
		UPDATE card_notification_deliveries
		SET external_status = 'claimed',
		    external_channel_id = $4,
		    external_claimed_at = $5,
		    external_attempts = external_attempts + 1,
		    updated_at = $5
		WHERE workspace_id = $1 AND card_id = $2 AND trigger_key = $3
		  AND webpush_status <> 'delivered'
		  AND NOT (webpush_status = 'claimed' AND webpush_claimed_at IS NOT NULL AND webpush_claimed_at >= $6)
		  AND external_status <> 'delivered'
		  AND (
		    external_status IN ('pending', 'failed', 'skipped')
		    OR (external_status = 'claimed' AND (external_claimed_at IS NULL OR external_claimed_at < $6 OR external_channel_id = $4))
		  )
		RETURNING `+notificationDeliveryColumns+`
	`, workspaceID, cardID, triggerKey, channelID, now, staleBefore)
	claimed, err := scanNotificationDelivery(row)
	if err == nil {
		return true, "", claimed, nil
	}
	if !errors.Is(err, sqldb.ErrNoRows) {
		return false, "", CardNotificationDelivery{}, err
	}
	current, getErr := s.GetCardNotificationDelivery(ctx, workspaceID, cardID, triggerKey)
	if getErr != nil {
		return false, "", CardNotificationDelivery{}, getErr
	}
	if current.WebPushStatus == DeliveryWebPushDelivered {
		return false, "webpush_delivered", current, nil
	}
	if current.ExternalStatus == DeliveryExternalDelivered {
		return false, "already_delivered", current, nil
	}
	return false, "claimed_by_other", current, nil
}

func (s *Store) MarkExternalCardNotificationDelivered(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	triggerKey string,
	channelID uuid.UUID,
	now time.Time,
) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE card_notification_deliveries
		SET external_status = 'delivered',
		    external_claimed_at = NULL,
		    external_delivered_at = $5,
		    updated_at = $5
		WHERE workspace_id = $1 AND card_id = $2 AND trigger_key = $3
		  AND external_channel_id = $4
		  AND external_status <> 'delivered'
		  AND webpush_status <> 'delivered'
	`, workspaceID, cardID, triggerKey, channelID, now)
	return err
}

func (s *Store) MarkExternalCardNotificationFinished(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	triggerKey string,
	channelID uuid.UUID,
	status string,
	now time.Time,
) error {
	if status != DeliveryExternalFailed && status != DeliveryExternalSkipped {
		return nil
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE card_notification_deliveries
		SET external_status = $6,
		    external_claimed_at = NULL,
		    updated_at = $5
		WHERE workspace_id = $1 AND card_id = $2 AND trigger_key = $3
		  AND external_channel_id = $4
		  AND external_status = 'claimed'
		  AND webpush_status <> 'delivered'
	`, workspaceID, cardID, triggerKey, channelID, now, status)
	return err
}

// ClaimWebPushCardNotificationDelivery 在外部通道尚未成功时抢占 WebPush 回退发送权。
// 当已有推送成功但仍有设备快照落后时（webpush_status=delivered），允许按设备快照继续补齐，
// 外部主推端仍会因 webpush_status=delivered 而跳过，避免跨通道重复。
func (s *Store) ClaimWebPushCardNotificationDelivery(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	triggerKey string,
	now time.Time,
	lease time.Duration,
) (bool, string, CardNotificationDelivery, error) {
	delivery, err := s.EnsureCardNotificationDelivery(ctx, workspaceID, cardID, triggerKey)
	if err != nil {
		return false, "", CardNotificationDelivery{}, err
	}
	if delivery.ExternalStatus == DeliveryExternalDelivered {
		return false, "external_delivered", delivery, nil
	}
	if delivery.ExternalStatus == DeliveryExternalClaimed && delivery.ExternalClaimedAt.Valid && !delivery.ExternalClaimedAt.Time.Before(now.Add(-lease)) {
		return false, "external_claimed", delivery, nil
	}
	if delivery.WebPushStatus == DeliveryWebPushClaimed && delivery.WebPushClaimedAt.Valid && !delivery.WebPushClaimedAt.Time.Before(now.Add(-lease)) {
		return false, "webpush_claimed", delivery, nil
	}
	row := s.pool.QueryRow(ctx, `
		UPDATE card_notification_deliveries
		SET webpush_status = 'claimed',
		    webpush_claimed_at = $4,
		    updated_at = $4
		WHERE workspace_id = $1 AND card_id = $2 AND trigger_key = $3
		  AND external_status <> 'delivered'
		  AND (
		    webpush_status IN ('pending', 'delivered')
		    OR (webpush_status = 'claimed' AND (webpush_claimed_at IS NULL OR webpush_claimed_at < $5))
		  )
		RETURNING `+notificationDeliveryColumns+`
	`, workspaceID, cardID, triggerKey, now, now.Add(-lease))
	claimed, err := scanNotificationDelivery(row)
	if err == nil {
		return true, "", claimed, nil
	}
	if !errors.Is(err, sqldb.ErrNoRows) {
		return false, "", CardNotificationDelivery{}, err
	}
	current, getErr := s.GetCardNotificationDelivery(ctx, workspaceID, cardID, triggerKey)
	if getErr != nil {
		return false, "", CardNotificationDelivery{}, getErr
	}
	if current.ExternalStatus == DeliveryExternalDelivered {
		return false, "external_delivered", current, nil
	}
	return false, "webpush_claimed", current, nil
}

// MarkWebPushCardNotificationDelivered 记录至少一个订阅已成功送达；已有设备成功时保持 delivered。
func (s *Store) MarkWebPushCardNotificationDelivered(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	triggerKey string,
	now time.Time,
) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE card_notification_deliveries
		SET webpush_status = 'delivered',
		    webpush_claimed_at = NULL,
		    webpush_delivered_at = COALESCE(webpush_delivered_at, $4),
		    updated_at = $4
		WHERE workspace_id = $1 AND card_id = $2 AND trigger_key = $3
		  AND webpush_status <> 'delivered'
	`, workspaceID, cardID, triggerKey, now)
	return err
}

// ReleaseWebPushCardNotificationClaim 在全部订阅发送失败时释放抢占，让下一轮继续重试或回退。
func (s *Store) ReleaseWebPushCardNotificationClaim(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	triggerKey string,
	now time.Time,
) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE card_notification_deliveries
		SET webpush_status = CASE WHEN webpush_delivered_at IS NULL THEN 'pending' ELSE 'delivered' END,
		    webpush_claimed_at = NULL,
		    updated_at = $4
		WHERE workspace_id = $1 AND card_id = $2 AND trigger_key = $3
		  AND webpush_status = 'claimed'
	`, workspaceID, cardID, triggerKey, now)
	return err
}

// PruneCardNotificationDeliveries 清理超过保留期的投递账本，避免长期运行无限增长。
func (s *Store) PruneCardNotificationDeliveries(ctx context.Context, before time.Time) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM card_notification_deliveries
		WHERE created_at < $1
	`, before)
	return err
}

// PruneWorkspaceCardNotificationDeliveries 仅清理指定工作区的过期通知账本，保持多租户隔离。
func (s *Store) PruneWorkspaceCardNotificationDeliveries(ctx context.Context, workspaceID uuid.UUID, before time.Time) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM card_notification_deliveries
		WHERE workspace_id = $1 AND created_at < $2
	`, workspaceID, before)
	return err
}
