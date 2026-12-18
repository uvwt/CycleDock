package store

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/uvwt/CycleDock/internal/sqldb"
)

func (s *Store) ListWorkspaceIDs(ctx context.Context) ([]uuid.UUID, error) {
	rows, err := s.pool.Query(ctx, "SELECT id FROM workspaces ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// NextMaintenanceDueAt 返回全库最近一个到期时刻：启用中的计划或仍 armed 的 Watcher。
// 调度维护循环用它决定休眠长度，避免无事可做时按固定间隔反复扫描。
func (s *Store) NextMaintenanceDueAt(ctx context.Context, now time.Time) (sqldb.Timestamptz, error) {
	var next sqldb.Timestamptz
	err := s.pool.QueryRow(ctx, `
		SELECT MIN(due_at) FROM (
			SELECT MIN(next_trigger_at) AS due_at
			FROM card_schedules
			WHERE enabled AND archived_at IS NULL AND next_trigger_at > $1
			UNION ALL
			SELECT MIN(expires_at) AS due_at
			FROM card_watchers
			WHERE status = 'armed' AND expires_at > $1
			UNION ALL
			SELECT MIN(next_check_at) AS due_at
			FROM card_followups
			WHERE status IN ('open','waiting') AND next_check_at IS NOT NULL AND next_check_at > $1
		) due
	`, now).Scan(&next)
	return next, err
}
