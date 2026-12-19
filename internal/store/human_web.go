package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store/db"
)

const defaultProjectName = "默认项目"

func (s *Store) ListProjects(ctx context.Context, workspaceID uuid.UUID) ([]db.Project, error) {
	projects, err := s.queries.ListProjects(ctx, workspaceID)
	if err != nil || len(projects) > 0 {
		return projects, err
	}

	// 工作空间还没有项目时，通过工作空间行锁串行化创建默认项目，避免并发请求重复创建。
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var lockedWorkspaceID uuid.UUID
	err = tx.QueryRow(ctx, `
		SELECT id
		FROM workspaces
		WHERE id = $1
		FOR UPDATE
	`, workspaceID).Scan(&lockedWorkspaceID)
	if errors.Is(err, sqldb.ErrNoRows) {
		return []db.Project{}, nil
	}
	if err != nil {
		return nil, err
	}

	q := db.New(tx)
	projects, err = q.ListProjects(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if len(projects) == 0 {
		created, err := q.CreateProject(ctx, db.CreateProjectParams{
			ID:          uuid.New(),
			WorkspaceID: workspaceID,
			Name:        defaultProjectName,
			Description: "",
		})
		if err != nil {
			return nil, err
		}
		projects = []db.Project{created}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return projects, nil
}

func (s *Store) GetProject(ctx context.Context, workspaceID, projectID uuid.UUID) (db.Project, error) {
	project, err := s.queries.GetProject(ctx, db.GetProjectParams{WorkspaceID: workspaceID, ID: projectID})
	if errors.Is(err, sqldb.ErrNoRows) {
		return db.Project{}, domain.ErrNotFound
	}
	return project, err
}

func (s *Store) UpdateProject(
	ctx context.Context,
	workspaceID, projectID uuid.UUID,
	name, description string,
) (db.Project, error) {
	project, err := s.queries.UpdateProject(ctx, db.UpdateProjectParams{
		Name:        name,
		Description: description,
		WorkspaceID: workspaceID,
		ID:          projectID,
	})
	if errors.Is(err, sqldb.ErrNoRows) {
		return db.Project{}, domain.ErrNotFound
	}
	return project, err
}

func (s *Store) ListProjectCards(ctx context.Context, workspaceID, projectID uuid.UUID) ([]db.Card, error) {
	if _, err := s.GetProject(ctx, workspaceID, projectID); err != nil {
		return nil, err
	}
	return s.queries.ListProjectCards(ctx, db.ListProjectCardsParams{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
	})
}

func (s *Store) ListProjectCardSummaries(
	ctx context.Context,
	workspaceID, projectID, sourceID uuid.UUID,
) ([]db.ListProjectCardSummariesRow, error) {
	if _, err := s.GetProject(ctx, workspaceID, projectID); err != nil {
		return nil, err
	}
	return s.queries.ListProjectCardSummaries(ctx, db.ListProjectCardSummariesParams{
		SourceID:    sourceID,
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
	})
}

func (s *Store) ListProjectActiveCardSummaries(
	ctx context.Context,
	workspaceID, projectID, sourceID uuid.UUID,
) ([]db.ListProjectActiveCardSummariesRow, error) {
	if _, err := s.GetProject(ctx, workspaceID, projectID); err != nil {
		return nil, err
	}
	return s.queries.ListProjectActiveCardSummaries(ctx, db.ListProjectActiveCardSummariesParams{
		SourceID:    sourceID,
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
	})
}

func (s *Store) ListProjectDoneCardsPaged(
	ctx context.Context,
	workspaceID, projectID, sourceID uuid.UUID,
	limit, offset int32,
) ([]db.ListProjectDoneCardsPagedRow, error) {
	if _, err := s.GetProject(ctx, workspaceID, projectID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 30
	} else if limit > 100 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	return s.queries.ListProjectDoneCardsPaged(ctx, db.ListProjectDoneCardsPagedParams{
		SourceID:    sourceID,
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		PageLimit:   limit,
		PageOffset:  offset,
	})
}

func (s *Store) CountProjectDoneCards(
	ctx context.Context,
	workspaceID, projectID uuid.UUID,
) (int64, error) {
	if _, err := s.GetProject(ctx, workspaceID, projectID); err != nil {
		return 0, err
	}
	return s.queries.CountProjectDoneCards(ctx, db.CountProjectDoneCardsParams{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
	})
}

// ListProjectRecentChats 返回每个会话里当前用户本人最后一条可见消息，按该条消息时间倒序。
// 会话范围按 project 收敛，作者范围按 sourceID 收敛：多成员工作区里看不到别人的发言。
func (s *Store) ListProjectRecentChats(
	ctx context.Context,
	workspaceID, projectID, sourceID uuid.UUID,
	limit int32,
) ([]db.ListProjectRecentChatsRow, error) {
	if _, err := s.GetProject(ctx, workspaceID, projectID); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 60
	}
	return s.queries.ListProjectRecentChats(ctx, db.ListProjectRecentChatsParams{
		RowLimit:    limit,
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		SourceID:    sourceID,
	})
}

func (s *Store) ListProjectSchedules(
	ctx context.Context,
	workspaceID, projectID uuid.UUID,
) ([]db.ListProjectSchedulesRow, error) {
	if _, err := s.GetProject(ctx, workspaceID, projectID); err != nil {
		return nil, err
	}
	return s.queries.ListProjectSchedules(ctx, db.ListProjectSchedulesParams{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
	})
}

func (s *Store) ListProjectActivity(
	ctx context.Context,
	workspaceID, projectID uuid.UUID,
	limit int32,
	sourceID uuid.NullUUID,
) ([]db.ListProjectActivityRow, error) {
	if _, err := s.GetProject(ctx, workspaceID, projectID); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 60
	}
	return s.queries.ListProjectActivity(ctx, db.ListProjectActivityParams{
		WorkspaceID:   workspaceID,
		ProjectID:     projectID,
		ActivityLimit: limit,
		AgentSourceID: sourceID,
	})
}

func (s *Store) ListProjectActivityAgents(
	ctx context.Context,
	workspaceID, projectID uuid.UUID,
) ([]db.ListActivityAgentsRow, error) {
	if _, err := s.GetProject(ctx, workspaceID, projectID); err != nil {
		return nil, err
	}
	return s.queries.ListActivityAgents(ctx, workspaceID)
}

// UpdateCardParams 描述卡片可编辑字段（文本、卡片级内置 Agent 开关与健康巡检开关）的原子更新参数。
type UpdateCardParams struct {
	Title               *string
	Description         *string
	BuiltInAgentEnabled *bool
	// CheckinCriteria 为 nil 表示不改动；指向空白表示清除配置，仅 Ongoing 卡片可写。
	CheckinCriteria *string
	// CheckinDisabled 为 nil 表示不改动；仅 Ongoing 卡片可写，关闭后该卡不再对外暴露健康状态。
	CheckinDisabled *bool
}

func (s *Store) UpdateCardText(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	title, description string,
) (db.Card, error) {
	return s.UpdateCard(ctx, workspaceID, cardID, UpdateCardParams{
		Title:       &title,
		Description: &description,
	})
}

// UpdateCard 在单个事务内更新卡片标题/描述与/或卡片级内置 Cycle Agent 开关。
// 仅修改 builtin_agent_enabled 时同样允许作用于主讨论与远程通道专属讨论卡。
func (s *Store) UpdateCard(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	p UpdateCardParams,
) (db.Card, error) {
	if p.Title == nil && p.Description == nil && p.BuiltInAgentEnabled == nil && p.CheckinCriteria == nil && p.CheckinDisabled == nil {
		return db.Card{}, fmt.Errorf("%w: at least one field is required", domain.ErrConflict)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return db.Card{}, err
	}
	defer tx.Rollback(ctx)

	if err := lockCard(ctx, tx, workspaceID, cardID); err != nil {
		return db.Card{}, err
	}
	q := s.queries.WithTx(tx)
	current, err := q.GetCard(ctx, db.GetCardParams{WorkspaceID: workspaceID, ID: cardID})
	if errors.Is(err, sqldb.ErrNoRows) {
		return db.Card{}, domain.ErrNotFound
	}
	if err != nil {
		return db.Card{}, err
	}

	if p.Title != nil || p.Description != nil {
		// 主讨论标题与描述固定，禁止修改信息。
		isMain, err := isMainDiscussion(ctx, tx, workspaceID, cardID)
		if err != nil {
			return db.Card{}, err
		}
		if isMain {
			return db.Card{}, fmt.Errorf("%w: main discussion text cannot be modified", domain.ErrConflict)
		}
		// 远程通道专属讨论卡的标题与描述由系统托管（随通道名与平台格式自动同步），禁止手工修改。
		isManaged, err := isRemoteChannelConversationCard(ctx, tx, workspaceID, cardID)
		if err != nil {
			return db.Card{}, err
		}
		if isManaged {
			return db.Card{}, fmt.Errorf("%w: remote channel conversation card title and description are managed by the channel", domain.ErrConflict)
		}
	}

	newTitle := current.Title
	if p.Title != nil {
		newTitle = *p.Title
	}
	newDesc := current.Description
	if p.Description != nil {
		newDesc = *p.Description
	}
	newBuiltIn := current.BuiltinAgentEnabled
	if p.BuiltInAgentEnabled != nil {
		newBuiltIn = *p.BuiltInAgentEnabled
	}

	card := current
	if p.Title != nil || p.Description != nil {
		card, err = q.UpdateCardText(ctx, db.UpdateCardTextParams{
			Title:       newTitle,
			Description: newDesc,
			WorkspaceID: workspaceID,
			ID:          cardID,
		})
		if err != nil {
			return db.Card{}, err
		}
	}
	if p.BuiltInAgentEnabled != nil {
		card, err = q.SetCardBuiltInAgentEnabled(ctx, db.SetCardBuiltInAgentEnabledParams{
			BuiltinAgentEnabled: newBuiltIn,
			WorkspaceID:         workspaceID,
			ID:                  cardID,
		})
		if err != nil {
			return db.Card{}, err
		}
	}

	// 巡检判定条件由人工或 AI 按已经明确的口径维护，空白表示清除；只有 Ongoing 卡片需要它。
	if p.CheckinCriteria != nil {
		if current.Kind != string(domain.CardKindOngoing) {
			return db.Card{}, fmt.Errorf("%w: check-in criteria require ongoing card", domain.ErrInvalidTransition)
		}
		criteria, err := domain.NormalizeCheckinCriteria(*p.CheckinCriteria)
		if errors.Is(err, domain.ErrCheckinCriteriaTooLong) {
			return db.Card{}, fmt.Errorf("%w: %s", domain.ErrConflict, err)
		}
		if err != nil {
			return db.Card{}, err
		}
		var value sqldb.Text
		if criteria != "" {
			value = sqldb.Text{String: criteria, Valid: true}
		}
		card, err = q.UpdateCardCheckinCriteria(ctx, db.UpdateCardCheckinCriteriaParams{
			CheckinCriteria: value,
			WorkspaceID:     workspaceID,
			ID:              cardID,
		})
		if err != nil {
			return db.Card{}, err
		}
	}

	// 关闭健康巡检只属于 Ongoing 卡：Discussion/Todo 没有健康语义，不允许设置该开关。
	if p.CheckinDisabled != nil {
		if current.Kind != string(domain.CardKindOngoing) {
			return db.Card{}, fmt.Errorf("%w: health check-in switch requires ongoing card", domain.ErrInvalidTransition)
		}
		card, err = q.SetCardCheckinDisabled(ctx, db.SetCardCheckinDisabledParams{
			CheckinDisabled: *p.CheckinDisabled,
			WorkspaceID:     workspaceID,
			ID:              cardID,
		})
		if err != nil {
			return db.Card{}, err
		}
	}

	shouldWake := false
	if !current.BuiltinAgentEnabled && newBuiltIn {
		shouldWake, err = shouldWakeBuiltInForCardTx(ctx, tx, workspaceID, cardID)
		if err != nil {
			return db.Card{}, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return db.Card{}, err
	}
	s.notifyWorkspaceChanged(workspaceID)
	if shouldWake {
		s.notifyWorkReady()
	}
	return card, nil
}

// SetCardBuiltInAgentEnabled 切换单张卡片（含主讨论、普通讨论、Todo 与 Ongoing）的内置 Cycle Agent 开关。
// 当开关从关闭切回开启且工作区内置开关与可用模型路由就绪、卡片存在待认领工作时，提交后立即唤醒调度器。
func (s *Store) SetCardBuiltInAgentEnabled(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	enabled bool,
) (db.Card, error) {
	return s.UpdateCard(ctx, workspaceID, cardID, UpdateCardParams{
		BuiltInAgentEnabled: &enabled,
	})
}

// shouldWakeBuiltInForCardTx 在已持有卡片行锁的事务中判断是否需要在提交后立刻唤醒内置调度器。
func shouldWakeBuiltInForCardTx(
	ctx context.Context,
	tx *sqldb.Tx,
	workspaceID, cardID uuid.UUID,
) (bool, error) {
	var shouldWake bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM workspace_agent_settings cfg
			JOIN cards c
			  ON c.workspace_id = cfg.workspace_id
			 AND c.id = $2
			WHERE cfg.workspace_id = $1
			  AND cfg.builtin_agent_enabled
			  AND c.builtin_agent_enabled
			  AND EXISTS (
				SELECT 1
				FROM workspace_model_routes r
				WHERE r.workspace_id = cfg.workspace_id
				  AND r.enabled
			  )
			  AND (
				(c.kind = 'discussion' AND c.discussion_state = 'active')
				OR (c.kind = 'todo' AND c.todo_state <> 'done')
				OR (c.kind = 'ongoing' AND c.ongoing_state = 'active')
			  )
			  AND NOT EXISTS (
				SELECT 1
				FROM card_tool_approvals pending_approval
				WHERE pending_approval.workspace_id = c.workspace_id
				  AND pending_approval.card_id = c.id
				  AND pending_approval.status = 'pending'
			  )
			  AND (
				EXISTS (
					SELECT 1
					FROM turn_attempts a
					WHERE a.workspace_id = c.workspace_id
					  AND a.card_id = c.id
					  AND a.runner_source_id = cfg.source_id
					  AND a.status = 'queued'
				) OR EXISTS (
					SELECT 1
					FROM card_turns t
					WHERE t.workspace_id = c.workspace_id
					  AND t.card_id = c.id
					  AND t.cancelled_at IS NULL
					  AND NOT EXISTS (
						SELECT 1
						FROM turn_attempts a
						WHERE a.workspace_id = t.workspace_id
						  AND a.turn_id = t.id
					  )
					  AND NOT EXISTS (
						SELECT 1
						FROM turn_attempts current_attempt
						WHERE current_attempt.workspace_id = c.workspace_id
						  AND current_attempt.card_id = c.id
						  AND current_attempt.status IN ('queued', 'running')
					  )
				)
			  )
		)
	`, workspaceID, cardID).Scan(&shouldWake)
	return shouldWake, err
}

func (s *Store) SetCardPinned(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	pinned bool,
) (db.Card, error) {
	// 主讨论始终置顶，禁止取消置顶。
	if !pinned {
		isMain, err := isMainDiscussion(ctx, s.pool, workspaceID, cardID)
		if err != nil {
			return db.Card{}, err
		}
		if isMain {
			return db.Card{}, fmt.Errorf("%w: main discussion is always pinned", domain.ErrConflict)
		}
	}
	var pinnedAt sqldb.Timestamptz
	if pinned {
		pinnedAt = sqldb.Timestamptz{Time: time.Now().UTC(), Valid: true}
	}
	card, err := s.queries.SetCardPinned(ctx, db.SetCardPinnedParams{
		PinnedAt:    pinnedAt,
		WorkspaceID: workspaceID,
		ID:          cardID,
	})
	if errors.Is(err, sqldb.ErrNoRows) {
		return db.Card{}, domain.ErrNotFound
	}
	if err == nil {
		s.notifyWorkspaceChanged(workspaceID)
	}
	return card, err
}

func (s *Store) SetCardNotificationsMuted(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	muted bool,
) (db.Card, error) {
	// 卡片级消息推送开关适用于主讨论、普通讨论、Todo 与 Ongoing 在内的所有卡片。
	card, err := s.queries.SetCardNotificationsMuted(ctx, db.SetCardNotificationsMutedParams{
		NotificationsMuted: muted,
		WorkspaceID:        workspaceID,
		ID:                 cardID,
	})
	if errors.Is(err, sqldb.ErrNoRows) {
		return db.Card{}, domain.ErrNotFound
	}
	if err == nil {
		s.notifyWorkspaceChanged(workspaceID)
	}
	return card, err
}

func (s *Store) ListSchedules(ctx context.Context, workspaceID, cardID uuid.UUID) ([]db.CardSchedule, error) {
	if _, err := s.GetCard(ctx, workspaceID, cardID); err != nil {
		return nil, err
	}
	return s.queries.ListCardSchedules(ctx, db.ListCardSchedulesParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
	})
}

func (s *Store) LatestCheckin(ctx context.Context, workspaceID, cardID uuid.UUID) (*db.Event, error) {
	event, err := s.queries.LatestCheckinForCard(ctx, db.LatestCheckinForCardParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
	})
	if errors.Is(err, sqldb.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &event, nil
}

func (s *Store) ListCardTimeline(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
) ([]db.ListCardTimelineRow, error) {
	if _, err := s.GetCard(ctx, workspaceID, cardID); err != nil {
		return nil, err
	}
	return s.queries.ListCardTimeline(ctx, db.ListCardTimelineParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
	})
}

func (s *Store) ListCardTimelineBefore(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	beforeSequence int64,
	limit int32,
) ([]db.ListCardTimelineBeforeRow, error) {
	if _, err := s.GetCard(ctx, workspaceID, cardID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	} else if limit > 100 {
		limit = 100
	}
	if beforeSequence <= 0 {
		beforeSequence = 1<<62 - 1
	}
	return s.queries.ListCardTimelineBefore(ctx, db.ListCardTimelineBeforeParams{
		WorkspaceID:    workspaceID,
		CardID:         cardID,
		BeforeSequence: sqldb.Int8{Int64: beforeSequence, Valid: true},
		PageLimit:      limit,
	})
}

type UpdateScheduleParams struct {
	WorkspaceID uuid.UUID
	CardID      uuid.UUID
	ScheduleID  uuid.UUID
	Rule        domain.ScheduleRule
	Enabled     bool
	After       time.Time
}

func (s *Store) UpdateSchedule(ctx context.Context, p UpdateScheduleParams) (CardSchedule, error) {
	if err := p.Rule.Validate(); err != nil {
		return CardSchedule{}, err
	}
	next, err := p.Rule.NextAfter(p.After)
	if err != nil {
		return CardSchedule{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CardSchedule{}, err
	}
	defer tx.Rollback(ctx)

	if err := lockCard(ctx, tx, p.WorkspaceID, p.CardID); err != nil {
		return CardSchedule{}, err
	}
	var kind string
	if err := tx.QueryRow(ctx,
		"SELECT kind FROM cards WHERE workspace_id = $1 AND id = $2",
		p.WorkspaceID, p.CardID,
	).Scan(&kind); err != nil {
		return CardSchedule{}, err
	}
	if kind != string(domain.CardKindOngoing) {
		return CardSchedule{}, fmt.Errorf("%w: schedule requires ongoing card", domain.ErrInvalidTransition)
	}

	q := db.New(tx)
	affected, err := q.UpdateCardSchedule(ctx, db.UpdateCardScheduleParams{
		Enabled:         p.Enabled,
		Frequency:       string(p.Rule.Frequency),
		DayOfWeek:       weekdayValue(p.Rule.DayOfWeek),
		DayOfMonth:      dayOfMonthValue(p.Rule.DayOfMonth),
		TimeOfDay:       scheduleTimeValue(p.Rule.Frequency, p.Rule.Hour, p.Rule.Minute),
		IntervalMinutes: intervalMinutesValue(p.Rule.IntervalMinutes),
		Timezone:        p.Rule.Timezone,
		NextTriggerAt:   sqldb.Timestamptz{Time: next, Valid: true},
		WorkspaceID:     p.WorkspaceID,
		CardID:          p.CardID,
		ID:              p.ScheduleID,
	})
	if err != nil {
		return CardSchedule{}, err
	}
	if affected != 1 {
		return CardSchedule{}, domain.ErrNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return CardSchedule{}, err
	}
	s.notifyWorkspaceChanged(p.WorkspaceID)
	s.notifyWorkReady()
	return CardSchedule{
		ID:            p.ScheduleID,
		WorkspaceID:   p.WorkspaceID,
		CardID:        p.CardID,
		Rule:          p.Rule,
		Enabled:       p.Enabled,
		NextTriggerAt: next,
	}, nil
}

func (s *Store) DeleteSchedule(ctx context.Context, workspaceID, cardID, scheduleID uuid.UUID) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	if err := lockCard(ctx, tx, workspaceID, cardID); err != nil {
		return err
	}
	q := db.New(tx)
	if _, err := q.GetCardSchedule(ctx, db.GetCardScheduleParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
		ID:          scheduleID,
	}); err != nil {
		if errors.Is(err, sqldb.ErrNoRows) {
			return domain.ErrNotFound
		}
		return err
	}
	hasHistory, err := q.ScheduleHasTurns(ctx, db.ScheduleHasTurnsParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
		ScheduleID:  scheduleID,
	})
	if err != nil {
		return err
	}
	var affected int64
	if hasHistory {
		// 已有 Turn 历史的 Schedule 不能物理删除，否则会破坏 Turn/Attempt 审计链；
		// 软归档同时停用并隐藏规则，使历史关联完整保留且后续不再触发。
		affected, err = q.ArchiveCardSchedule(ctx, db.ArchiveCardScheduleParams{
			WorkspaceID: workspaceID,
			CardID:      cardID,
			ID:          scheduleID,
		})
	} else {
		affected, err = q.DeleteCardSchedule(ctx, db.DeleteCardScheduleParams{
			WorkspaceID: workspaceID,
			CardID:      cardID,
			ID:          scheduleID,
		})
	}
	if err != nil {
		return err
	}
	if affected != 1 {
		return domain.ErrNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	s.notifyWorkspaceChanged(workspaceID)
	s.notifyWorkReady()
	return nil
}

func weekdayValue(day *time.Weekday) sqldb.Int2 {
	if day == nil {
		return sqldb.Int2{}
	}
	return sqldb.Int2{Int16: int16(*day), Valid: true}
}

func dayOfMonthValue(day *int) sqldb.Int2 {
	if day == nil {
		return sqldb.Int2{}
	}
	return sqldb.Int2{Int16: int16(*day), Valid: true}
}

func intervalMinutesValue(minutes *int) sqldb.Int4 {
	if minutes == nil {
		return sqldb.Int4{}
	}
	return sqldb.Int4{Int32: int32(*minutes), Valid: true}
}

func scheduleTimeValue(freq domain.ScheduleFrequency, hour, minute int) sqldb.Time {
	if freq == domain.ScheduleInterval {
		return sqldb.Time{}
	}
	micros := int64(hour)*int64(time.Hour/time.Microsecond) +
		int64(minute)*int64(time.Minute/time.Microsecond)
	return sqldb.Time{Microseconds: micros, Valid: true}
}
