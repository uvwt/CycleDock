package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
)

const (
	overviewMessagePerCard = 2
	overviewMessageRunes   = 280
	overviewMaxCards       = 200
)

// OverviewMessage 是一条用户可见的消息（comment/message Event），供概要生成参考。
type OverviewMessage struct {
	EventID    uuid.UUID
	Sequence   int64
	AuthorKind string
	AuthorName string
	Content    string
	CreatedAt  time.Time
}

// OverviewCard 是生成首页概要所需的单卡事实与最新可见消息。
type OverviewCard struct {
	ID               uuid.UUID
	Kind             string
	Title            string
	State            string
	Health           string // ongoing 最新巡检状态；其他类型为空
	CheckinAcked     bool
	CheckinDisabled  bool
	LastCheckinAt    time.Time // 最新一次巡检发生时间；巡检关闭或无巡检时为零值
	PendingApprovals int64
	// CurrentAttemptStatus 只取当前排队/运行中的 Attempt（queued/running），其余为空。
	CurrentAttemptStatus    string
	CurrentAttemptStartedAt time.Time
	LatestMessageSeq        int64
	UpdatedAt               time.Time
	Messages                []OverviewMessage
}

// ProjectOverviewSource 是某个项目当前可用于概要计算的全部事实来源。
// 调用方必须传入来自认证上下文的 workspace_id，不可跨工作区。
type ProjectOverviewSource struct {
	WorkspaceID uuid.UUID
	ProjectID   uuid.UUID
	ProjectName string
	Cards       []OverviewCard
}

// ProjectOverviewSnapshot 是 project_overview_snapshots 的读取结果。
type ProjectOverviewSnapshot struct {
	Exists              bool
	ComputedFingerprint string
	AttemptFingerprint  string
	ErrorCode           string
	FailureCount        int
	Summary             string
	ItemsJSON           string
	RoutineJSON         string
	LayoutJSON          string
	GeneratedAt         time.Time
	AttemptedAt         time.Time
	// AttemptStartedAt 是当前这次生成租约的开始时间；为零表示没有在途生成。
	AttemptStartedAt time.Time
}

// OverviewProject 是后台刷新扫描用的项目摘要。
type OverviewProject struct {
	ID   uuid.UUID
	Name string
}

// overviewConn 抽象 *sqldb.DB 与 *sqldb.SessionLock 的公共查询接口，
// 使同一套读取/保存逻辑既能在普通连接上运行，也能在持锁连接上运行。
type overviewConn interface {
	Query(ctx context.Context, query string, args ...any) (*sqldb.Rows, error)
	QueryRow(ctx context.Context, query string, args ...any) *sqldb.Row
	Exec(ctx context.Context, query string, args ...any) (sqldb.Result, error)
}

// OverviewSession 是持有项目级概要用锁期间的读写入口。
type OverviewSession interface {
	LoadSource(ctx context.Context) (ProjectOverviewSource, error)
	GetSnapshot(ctx context.Context) (ProjectOverviewSnapshot, error)
	SaveResult(ctx context.Context, fingerprint, summary string, items, routineNotes, sections any) error
	SaveFailure(ctx context.Context, fingerprint, errorCode string) (int, error)
}

type overviewSession struct {
	q           overviewConn
	workspaceID uuid.UUID
	projectID   uuid.UUID
}

// LoadProjectOverviewSource 读取当前项目概要用的事实：卡片状态、巡检/审批/待验收事实与最新可见消息。
// 只读取产品可见数据（cards 与 comment/message Event），不读取 Session raw event、tool 输出或凭据。
func (s *Store) LoadProjectOverviewSource(
	ctx context.Context,
	workspaceID, projectID uuid.UUID,
) (ProjectOverviewSource, error) {
	return loadProjectOverviewSource(ctx, s.pool, workspaceID, projectID)
}

// GetProjectOverviewSnapshot 读取项目最近一次概要快照；从未生成过时返回 Exists=false。
func (s *Store) GetProjectOverviewSnapshot(
	ctx context.Context,
	workspaceID, projectID uuid.UUID,
) (ProjectOverviewSnapshot, error) {
	return getProjectOverviewSnapshot(ctx, s.pool, workspaceID, projectID)
}

// WithProjectOverviewLock 在项目级互斥锁内执行回调，避免多实例/并发请求同时为同一项目调用模型。
func (s *Store) WithProjectOverviewLock(
	ctx context.Context,
	workspaceID, projectID uuid.UUID,
	fn func(ctx context.Context, session OverviewSession) error,
) error {
	lockKey := fmt.Sprintf("project_overview:%s:%s", workspaceID.String(), projectID.String())
	return s.pool.WithSessionLock(ctx, lockKey, func(ctx context.Context, lock *sqldb.SessionLock) error {
		return fn(ctx, &overviewSession{q: lock, workspaceID: workspaceID, projectID: projectID})
	})
}

// ClaimProjectOverviewAttempt 用一次原子条件更新抢占「本次生成已开始」的租约。
// 只有当前没有在途生成、或上一个租约已经过期时才返回 true：
// 抢不到的一方直接让路，不排队——同一项目的手动连点、跨标签页刷新和后台自动扫描
// 因此收敛成一次模型调用；租约窗口用来回收进程崩溃留下的残值，不至于永久卡在「正在生成」。
func (s *Store) ClaimProjectOverviewAttempt(
	ctx context.Context,
	workspaceID, projectID uuid.UUID,
	lease time.Duration,
) (bool, error) {
	// 新的租约起点与过期边界都用同一个 Go 侧时钟给出，避免两套方言的区间语法差异。
	startedAt := time.Now().UTC()
	expiredBefore := startedAt.Add(-lease)
	result, err := s.pool.Exec(ctx, `
		INSERT INTO project_overview_snapshots (workspace_id, project_id, attempt_started_at, updated_at)
		VALUES ($1, $2, $3, $3)
		ON CONFLICT (workspace_id, project_id) DO UPDATE SET
			attempt_started_at = EXCLUDED.attempt_started_at,
			updated_at = EXCLUDED.updated_at
		WHERE project_overview_snapshots.attempt_started_at IS NULL
		   OR project_overview_snapshots.attempt_started_at < $4
	`, workspaceID, projectID, startedAt, expiredBefore)
	if err != nil {
		return false, err
	}
	return result.RowsAffected() > 0, nil
}

// ReleaseProjectOverviewAttempt 释放生成租约。成功与失败落库时已经顺手清空，
// 这里兜住读取事实失败之类提前退出的路径，避免把项目一直卡在「正在生成」。
func (s *Store) ReleaseProjectOverviewAttempt(ctx context.Context, workspaceID, projectID uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE project_overview_snapshots
		SET attempt_started_at = NULL
		WHERE workspace_id = $1 AND project_id = $2 AND attempt_started_at IS NOT NULL
	`, workspaceID, projectID)
	return err
}

// ListOverviewProjects 只读列出工作区的项目，用于后台概要刷新；不会像 ListProjects 那样补建默认项目。
func (s *Store) ListOverviewProjects(ctx context.Context, workspaceID uuid.UUID) ([]OverviewProject, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name
		FROM projects
		WHERE workspace_id = $1
		ORDER BY created_at ASC, id ASC
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	projects := make([]OverviewProject, 0)
	for rows.Next() {
		var project OverviewProject
		if err := rows.Scan(&project.ID, &project.Name); err != nil {
			return nil, err
		}
		projects = append(projects, project)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return projects, nil
}

func loadProjectOverviewSource(
	ctx context.Context,
	q overviewConn,
	workspaceID, projectID uuid.UUID,
) (ProjectOverviewSource, error) {
	source := ProjectOverviewSource{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		Cards:       make([]OverviewCard, 0),
	}
	err := q.QueryRow(ctx, `
		SELECT name FROM projects WHERE workspace_id = $1 AND id = $2
	`, workspaceID, projectID).Scan(&source.ProjectName)
	if err != nil {
		if sqldb.IsNoRows(err) {
			return ProjectOverviewSource{}, domain.ErrNotFound
		}
		return ProjectOverviewSource{}, err
	}

	rows, err := q.Query(ctx, `
		SELECT
			c.id,
			c.kind,
			c.title,
			COALESCE(c.discussion_state, c.todo_state, c.ongoing_state, '') AS state,
			CASE
				WHEN c.kind <> 'ongoing' OR c.checkin_disabled THEN ''
				ELSE COALESCE((
					SELECT e.checkin_status
					FROM events e
					WHERE e.workspace_id = c.workspace_id
					  AND e.card_id = c.id
					  AND e.event_type = 'checkin'
					ORDER BY e.sequence DESC
					LIMIT 1
				), '')
			END AS health,
			CASE
				WHEN EXISTS (
					SELECT 1 FROM events ack
					WHERE ack.workspace_id = c.workspace_id
					  AND ack.card_id = c.id
					  AND ack.event_type = 'checkin_ack'
					  AND ack.sequence > COALESCE((
						SELECT MAX(e.sequence) FROM events e
						WHERE e.workspace_id = c.workspace_id
						  AND e.card_id = c.id
						  AND e.event_type = 'checkin'
					  ), 0)
				) THEN 1 ELSE 0
			END AS checkin_acked,
			CASE WHEN c.checkin_disabled THEN 1 ELSE 0 END AS checkin_disabled,
			CASE
				WHEN c.kind = 'ongoing' AND NOT c.checkin_disabled THEN (
					SELECT e.created_at FROM events e
					WHERE e.workspace_id = c.workspace_id
					  AND e.card_id = c.id
					  AND e.event_type = 'checkin'
					ORDER BY e.sequence DESC
					LIMIT 1
				)
			END AS last_checkin_at,
			COALESCE((
				SELECT a.status FROM turn_attempts a
				WHERE a.workspace_id = c.workspace_id
				  AND a.card_id = c.id
				  AND a.status IN ('queued', 'running')
				ORDER BY a.created_at DESC
				LIMIT 1
			), '') AS current_attempt_status,
			(
				SELECT a.started_at FROM turn_attempts a
				WHERE a.workspace_id = c.workspace_id
				  AND a.card_id = c.id
				  AND a.status IN ('queued', 'running')
				ORDER BY a.created_at DESC
				LIMIT 1
			) AS current_attempt_started_at,
			(
				SELECT COUNT(*) FROM card_tool_approvals ta
				WHERE ta.workspace_id = c.workspace_id
				  AND ta.card_id = c.id
				  AND ta.status = 'pending'
			) AS pending_approvals,
			(
				SELECT COALESCE(MAX(e.sequence), 0) FROM events e
				WHERE e.workspace_id = c.workspace_id
				  AND e.card_id = c.id
				  AND e.event_type IN ('comment', 'message')
			) AS latest_message_seq,
			c.updated_at
		FROM cards c
		WHERE c.workspace_id = $1 AND c.project_id = $2
		ORDER BY c.updated_at DESC, c.id ASC
		LIMIT $3
	`, workspaceID, projectID, overviewMaxCards)
	if err != nil {
		return ProjectOverviewSource{}, err
	}
	defer rows.Close()

	index := make(map[uuid.UUID]int)
	for rows.Next() {
		var card OverviewCard
		var acked, disabled int64
		var updated sqldb.Timestamptz
		var lastCheckin, attemptStarted sqldb.Timestamptz
		if err := rows.Scan(
			&card.ID, &card.Kind, &card.Title, &card.State, &card.Health,
			&acked, &disabled, &lastCheckin,
			&card.CurrentAttemptStatus, &attemptStarted,
			&card.PendingApprovals, &card.LatestMessageSeq, &updated,
		); err != nil {
			return ProjectOverviewSource{}, err
		}
		card.CheckinAcked = acked != 0
		card.CheckinDisabled = disabled != 0
		if lastCheckin.Valid {
			card.LastCheckinAt = lastCheckin.Time.UTC()
		}
		if attemptStarted.Valid {
			card.CurrentAttemptStartedAt = attemptStarted.Time.UTC()
		}
		if updated.Valid {
			card.UpdatedAt = updated.Time.UTC()
		}
		index[card.ID] = len(source.Cards)
		source.Cards = append(source.Cards, card)
	}
	if err := rows.Err(); err != nil {
		return ProjectOverviewSource{}, err
	}
	if len(source.Cards) == 0 {
		return source, nil
	}

	// 每张卡只取最近两条可见消息，避免把整段会话上下文送进模型。
	messageRows, err := q.Query(ctx, `
		SELECT e.card_id, e.id, e.sequence, s.kind, s.name, e.content, e.created_at
		FROM events e
		JOIN cards c
		  ON c.workspace_id = e.workspace_id AND c.id = e.card_id
		JOIN sources s
		  ON s.workspace_id = e.workspace_id AND s.id = e.actor_source_id
		WHERE e.workspace_id = $1
		  AND c.project_id = $2
		  AND e.event_type IN ('comment', 'message')
		  AND e.sequence > COALESCE((
			SELECT e2.sequence FROM events e2
			WHERE e2.workspace_id = e.workspace_id
			  AND e2.card_id = e.card_id
			  AND e2.event_type IN ('comment', 'message')
			ORDER BY e2.sequence DESC
			LIMIT 1 OFFSET 2
		  ), 0)
		ORDER BY e.card_id ASC, e.sequence DESC
	`, workspaceID, projectID)
	if err != nil {
		return ProjectOverviewSource{}, err
	}
	defer messageRows.Close()
	for messageRows.Next() {
		var cardID uuid.UUID
		var message OverviewMessage
		var createdAt sqldb.Timestamptz
		if err := messageRows.Scan(
			&cardID, &message.EventID, &message.Sequence,
			&message.AuthorKind, &message.AuthorName, &message.Content, &createdAt,
		); err != nil {
			return ProjectOverviewSource{}, err
		}
		pos, ok := index[cardID]
		if !ok || len(source.Cards[pos].Messages) >= overviewMessagePerCard {
			continue
		}
		message.Content = compactSnippet(message.Content, overviewMessageRunes)
		if createdAt.Valid {
			message.CreatedAt = createdAt.Time.UTC()
		}
		source.Cards[pos].Messages = append(source.Cards[pos].Messages, message)
	}
	if err := messageRows.Err(); err != nil {
		return ProjectOverviewSource{}, err
	}
	return source, nil
}

func getProjectOverviewSnapshot(
	ctx context.Context,
	q overviewConn,
	workspaceID, projectID uuid.UUID,
) (ProjectOverviewSnapshot, error) {
	var snapshot ProjectOverviewSnapshot
	var generatedAt, attemptedAt, attemptStartedAt sqldb.Timestamptz
	err := q.QueryRow(ctx, `
		SELECT computed_fingerprint, attempt_fingerprint, error_code, failure_count,
		       summary, items_json, routine_json, layout_json, generated_at, attempted_at,
		       attempt_started_at
		FROM project_overview_snapshots
		WHERE workspace_id = $1 AND project_id = $2
	`, workspaceID, projectID).Scan(
		&snapshot.ComputedFingerprint, &snapshot.AttemptFingerprint, &snapshot.ErrorCode, &snapshot.FailureCount,
		&snapshot.Summary, &snapshot.ItemsJSON, &snapshot.RoutineJSON, &snapshot.LayoutJSON,
		&generatedAt, &attemptedAt, &attemptStartedAt,
	)
	if err != nil {
		if sqldb.IsNoRows(err) {
			return snapshot, nil
		}
		return snapshot, err
	}
	snapshot.Exists = true
	if generatedAt.Valid {
		snapshot.GeneratedAt = generatedAt.Time.UTC()
	}
	if attemptedAt.Valid {
		snapshot.AttemptedAt = attemptedAt.Time.UTC()
	}
	if attemptStartedAt.Valid {
		snapshot.AttemptStartedAt = attemptStartedAt.Time.UTC()
	}
	return snapshot, nil
}

func saveProjectOverviewResult(
	ctx context.Context,
	q overviewConn,
	workspaceID, projectID uuid.UUID,
	fingerprint, summary string,
	items, routineNotes, sections any,
) error {
	itemsJSON, err := json.Marshal(items)
	if err != nil {
		return fmt.Errorf("marshal overview items: %w", err)
	}
	routineJSON, err := json.Marshal(routineNotes)
	if err != nil {
		return fmt.Errorf("marshal overview routine: %w", err)
	}
	layoutJSON, err := json.Marshal(sections)
	if err != nil {
		return fmt.Errorf("marshal overview layout: %w", err)
	}
	_, err = q.Exec(ctx, `
		INSERT INTO project_overview_snapshots (
			workspace_id, project_id, computed_fingerprint, attempt_fingerprint, error_code, failure_count,
			summary, items_json, routine_json, layout_json, generated_at, attempted_at, updated_at
		) VALUES ($1, $2, $3, $3, '', 0, $4, $5, $6, $7, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
		ON CONFLICT (workspace_id, project_id) DO UPDATE SET
			computed_fingerprint = EXCLUDED.computed_fingerprint,
			attempt_fingerprint = EXCLUDED.attempt_fingerprint,
			error_code = '',
			failure_count = 0,
			attempt_started_at = NULL,
			summary = EXCLUDED.summary,
			items_json = EXCLUDED.items_json,
			routine_json = EXCLUDED.routine_json,
			layout_json = EXCLUDED.layout_json,
			generated_at = EXCLUDED.generated_at,
			attempted_at = EXCLUDED.attempted_at,
			updated_at = EXCLUDED.updated_at
	`, workspaceID, projectID, fingerprint, summary, string(itemsJSON), string(routineJSON), string(layoutJSON))
	return err
}

// saveProjectOverviewFailure 记录一次失败尝试用于退避，不覆盖上次成功摘要，
// 并返回该指纹之后连续失败的次数，供上层做指数退避与日志降噪。
func saveProjectOverviewFailure(
	ctx context.Context,
	q overviewConn,
	workspaceID, projectID uuid.UUID,
	fingerprint, errorCode string,
) (int, error) {
	var failures int
	err := q.QueryRow(ctx, `
		INSERT INTO project_overview_snapshots (
			workspace_id, project_id, attempt_fingerprint, error_code, failure_count, attempted_at, updated_at
		) VALUES ($1, $2, $3, $4, 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
		ON CONFLICT (workspace_id, project_id) DO UPDATE SET
			attempt_fingerprint = EXCLUDED.attempt_fingerprint,
			error_code = EXCLUDED.error_code,
			attempt_started_at = NULL,
			failure_count = project_overview_snapshots.failure_count + 1,
			attempted_at = EXCLUDED.attempted_at,
			updated_at = EXCLUDED.updated_at
		RETURNING failure_count
	`, workspaceID, projectID, fingerprint, errorCode).Scan(&failures)
	if err != nil {
		return 0, err
	}
	return failures, nil
}

func (s *overviewSession) LoadSource(ctx context.Context) (ProjectOverviewSource, error) {
	return loadProjectOverviewSource(ctx, s.q, s.workspaceID, s.projectID)
}

func (s *overviewSession) GetSnapshot(ctx context.Context) (ProjectOverviewSnapshot, error) {
	return getProjectOverviewSnapshot(ctx, s.q, s.workspaceID, s.projectID)
}

func (s *overviewSession) SaveResult(ctx context.Context, fingerprint, summary string, items, routineNotes, sections any) error {
	return saveProjectOverviewResult(ctx, s.q, s.workspaceID, s.projectID, fingerprint, summary, items, routineNotes, sections)
}

func (s *overviewSession) SaveFailure(ctx context.Context, fingerprint, errorCode string) (int, error) {
	return saveProjectOverviewFailure(ctx, s.q, s.workspaceID, s.projectID, fingerprint, errorCode)
}
