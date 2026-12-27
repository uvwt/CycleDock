package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store/db"
)

// CardReadState summarizes one human source's read cursor and unread flag for a single Card.
type CardReadState struct {
	LatestMessageSequence    int64
	LastReadMessageSequence  int64
	MarkedUnread             bool
	Unread                   bool
	UnreadHumanReplyEventID  string
	UnreadHumanReplySequence int64
}

// GetCardReadState loads one human source's current read cursor and unread state for a Card.
func (s *Store) GetCardReadState(
	ctx context.Context,
	workspaceID, cardID, sourceID uuid.UUID,
) (CardReadState, error) {
	row, err := s.queries.GetCardReadState(ctx, db.GetCardReadStateParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
		SourceID:    sourceID,
	})
	if errors.Is(err, sqldb.ErrNoRows) {
		return CardReadState{}, domain.ErrNotFound
	}
	if err != nil {
		return CardReadState{}, err
	}
	return CardReadState{
		LatestMessageSequence:    row.LatestMessageSequence,
		LastReadMessageSequence:  row.LastReadMessageSequence,
		MarkedUnread:             row.MarkedUnread,
		Unread:                   row.Unread,
		UnreadHumanReplyEventID:  row.UnreadHumanReplyEventID,
		UnreadHumanReplySequence: row.UnreadHumanReplySequence,
	}, nil
}

// MarkCardRead advances one human source's durable read cursor to the newest
// user-visible message currently committed on the Card. GREATEST in SQL keeps
// concurrent/retried reads monotonic.
func (s *Store) MarkCardRead(
	ctx context.Context,
	workspaceID, cardID, sourceID uuid.UUID,
) (int64, error) {
	sequence, err := s.queries.MarkCardRead(ctx, db.MarkCardReadParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
		SourceID:    sourceID,
	})
	if errors.Is(err, sqldb.ErrNoRows) {
		return 0, domain.ErrNotFound
	}
	return sequence, err
}

// MarkCardReadUpTo advances one human source's durable read cursor at most to
// upToSequence, clamped to the newest committed user-visible message. 用于从焦点
// 定位到较早的人工轮次回复时只读掉该条回复，不把之后新到的自动回复一并清掉。
func (s *Store) MarkCardReadUpTo(
	ctx context.Context,
	workspaceID, cardID, sourceID uuid.UUID,
	upToSequence int64,
) (int64, error) {
	sequence, err := s.queries.MarkCardReadUpTo(ctx, db.MarkCardReadUpToParams{
		UpToSequence: upToSequence,
		WorkspaceID:  workspaceID,
		CardID:       cardID,
		SourceID:     sourceID,
	})
	if errors.Is(err, sqldb.ErrNoRows) {
		return 0, domain.ErrNotFound
	}
	return sequence, err
}

// MarkCardUnread explicitly marks one Card as unread for one human source,
// preserving its existing read cursor sequence so the card remains visibly
// unread even when it has no new messages or no messages at all.
func (s *Store) MarkCardUnread(
	ctx context.Context,
	workspaceID, cardID, sourceID uuid.UUID,
) (int64, error) {
	sequence, err := s.queries.MarkCardUnread(ctx, db.MarkCardUnreadParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
		SourceID:    sourceID,
	})
	if errors.Is(err, sqldb.ErrNoRows) {
		return 0, domain.ErrNotFound
	}
	return sequence, err
}

// MarkCardsRead 用一条语句把同一项目内的多张卡片标为已读，返回真正发生变化的卡片 ID。
//
// 语义与单卡 MarkCardRead 完全一致：读游标推进到该卡最新 comment/message 序号、
// 归零 marked_unread，并且游标只增不减。区别只在于逐卡调用被合并为一次 upsert，
// 因此整批要么全部生效、要么报错时一张都不动，不存在「前几张成功、后几张失败」的部分成功。
//
// 语句本身按 workspace + project + human source 三重范围过滤：不属于该项目、属于其他
// Workspace、已删除或根本不存在（含非法 UUID）的卡片都不会被写入，所以失效 ID 只会被忽略，
// 不会把读状态串到别人的卡片上。ON CONFLICT 的 WHERE 只让读状态真的发生变化（游标推进或
// 清除 marked_unread）的行返回，重复点击时天然幂等，返回值就是实际更新数。
func (s *Store) MarkCardsRead(
	ctx context.Context,
	workspaceID, projectID, sourceID uuid.UUID,
	cardIDs []uuid.UUID,
) ([]uuid.UUID, error) {
	if len(cardIDs) == 0 {
		return nil, nil
	}
	// 卡片 ID 是变长集合，双库统一用 IN ($n, ...) 而不是 PostgreSQL 专属的 = ANY($n::uuid[])。
	args := []any{workspaceID, projectID, sourceID}
	inClause := sqldb.AppendInPlaceholders(&args, cardIDs)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
WITH targets AS (
    SELECT
        c.workspace_id,
        c.id,
        COALESCE((
            SELECT MAX(e.sequence)
            FROM events e
            WHERE e.workspace_id = c.workspace_id
              AND e.card_id = c.id
              AND e.event_type IN ('comment', 'message')
        ), 0) AS latest_sequence
    FROM cards c
    WHERE c.workspace_id = $1
      AND c.project_id = $2
      AND c.id IN (%s)
)
INSERT INTO card_read_cursors (
    workspace_id, source_id, card_id, last_read_message_sequence, marked_unread, updated_at
)
SELECT
    t.workspace_id,
    s.id,
    t.id,
    t.latest_sequence,
    false,
    now()
FROM targets t
JOIN sources s
  ON s.workspace_id = t.workspace_id
 AND s.id = $3
 AND s.kind = 'human'
LEFT JOIN card_read_cursors existing
  ON existing.workspace_id = t.workspace_id
 AND existing.card_id = t.id
 AND existing.source_id = $3
-- 只提交读状态真的会变化的卡：没有未读消息、也没被手动标未读的卡保持原样，不产生假更新。
WHERE t.latest_sequence > COALESCE(existing.last_read_message_sequence, 0)
   OR COALESCE(existing.marked_unread, false)
ON CONFLICT (workspace_id, source_id, card_id) DO UPDATE
SET last_read_message_sequence = GREATEST(
        card_read_cursors.last_read_message_sequence,
        EXCLUDED.last_read_message_sequence
    ),
    marked_unread = false,
    updated_at = now()
-- 并发点击时只有真正写入的那一次返回，后来者看到已推进的游标不再计数。
WHERE card_read_cursors.last_read_message_sequence < EXCLUDED.last_read_message_sequence
   OR card_read_cursors.marked_unread
RETURNING card_id
`, inClause), args...)
	if err != nil {
		return nil, fmt.Errorf("mark cards read: %w", err)
	}
	defer rows.Close()

	updated := make([]uuid.UUID, 0, len(cardIDs))
	for rows.Next() {
		var cardID uuid.UUID
		if err := rows.Scan(&cardID); err != nil {
			return nil, fmt.Errorf("scan marked card id: %w", err)
		}
		updated = append(updated, cardID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("mark cards read: %w", err)
	}
	return updated, nil
}
