package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/agentdata"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store/db"
)

type AgentDiscussionCreateParams struct {
	WorkspaceID uuid.UUID
	ProjectID   uuid.UUID
	SourceID    uuid.UUID
	// BuiltInAgentEnabled 控制该讨论是否允许内置 Cycle Agent 认领；nil 默认为 true。
	BuiltInAgentEnabled *bool
	IdempotencyKey      string
}

type GenerateWorkParams struct {
	WorkspaceID           uuid.UUID
	DiscussionID          uuid.UUID
	SourceID              uuid.UUID
	Kind                  domain.CardKind
	Title                 string
	Description           string
	RequiredConfirmations int32
	// AutoStart 控制派生卡片后是否立即排入首轮系统执行；nil 默认为 true，传 false 时仅建卡留档不唤醒调度器。
	AutoStart *bool
	// BuiltInAgentEnabled 控制派生卡片是否允许内置 Cycle Agent 认领；nil 默认为 true。
	BuiltInAgentEnabled *bool
	IdempotencyKey      string
}

// buildInitialWorkTurnContent 生成待办/定时卡片首轮系统执行的统一输入文案。
func buildInitialWorkTurnContent(title, description string) string {
	title = strings.TrimSpace(title)
	description = strings.TrimSpace(description)
	if description == "" {
		return fmt.Sprintf("# %s", title)
	}
	return fmt.Sprintf("# %s\n\n%s", title, description)
}

type AgentCardCreateResult struct {
	Card   db.Card
	Reused bool
}

func (s *Store) ListWorkspaceCardSummaries(ctx context.Context, workspaceID uuid.UUID) ([]db.ListWorkspaceCardSummariesRow, error) {
	return s.queries.ListWorkspaceCardSummaries(ctx, workspaceID)
}

func (s *Store) ListRecentCardTimeline(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	limit int32,
) ([]db.ListRecentCardTimelineRow, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	if _, err := s.GetCard(ctx, workspaceID, cardID); err != nil {
		return nil, err
	}
	return s.queries.ListRecentCardTimeline(ctx, db.ListRecentCardTimelineParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
		EventLimit:  limit,
	})
}

func (s *Store) CreateAgentDiscussion(
	ctx context.Context,
	p AgentDiscussionCreateParams,
) (AgentCardCreateResult, error) {
	p.IdempotencyKey = strings.TrimSpace(p.IdempotencyKey)
	if p.IdempotencyKey == "" {
		return AgentCardCreateResult{}, fmt.Errorf("%w: idempotency key is required", domain.ErrConflict)
	}
	builtInEnabled := true
	if p.BuiltInAgentEnabled != nil {
		builtInEnabled = *p.BuiltInAgentEnabled
	}
	requestHash := stableRequestHash(
		"create_discussion", p.WorkspaceID.String(), p.ProjectID.String(), p.SourceID.String(),
	)
	if !builtInEnabled {
		// 保持 builtin_agent_enabled=true / 未传与历史幂等哈希一致。
		requestHash = stableRequestHash(requestHash, "builtin_agent_enabled", "false")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return AgentCardCreateResult{}, err
	}
	defer tx.Rollback(ctx)
	if err := lockRequestKey(ctx, tx, p.WorkspaceID, p.SourceID, p.IdempotencyKey); err != nil {
		return AgentCardCreateResult{}, err
	}
	if err := ensureAgentSource(ctx, tx, p.WorkspaceID, p.SourceID); err != nil {
		return AgentCardCreateResult{}, err
	}

	q := db.New(tx)
	if existing, reused, err := findCreatedCardRetry(
		ctx, q, p.WorkspaceID, p.SourceID, p.IdempotencyKey, requestHash,
	); err != nil || reused {
		if err != nil {
			return AgentCardCreateResult{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return AgentCardCreateResult{}, err
		}
		return AgentCardCreateResult{Card: existing, Reused: true}, nil
	}

	var projectID uuid.UUID
	if err := tx.QueryRow(ctx,
		"SELECT id FROM projects WHERE workspace_id = $1 AND id = $2",
		p.WorkspaceID, p.ProjectID,
	).Scan(&projectID); err != nil {
		if errors.Is(err, sqldb.ErrNoRows) {
			return AgentCardCreateResult{}, domain.ErrNotFound
		}
		return AgentCardCreateResult{}, err
	}

	card, err := q.CreateAgentCard(ctx, db.CreateAgentCardParams{
		ID:                    uuid.New(),
		WorkspaceID:           p.WorkspaceID,
		ProjectID:             p.ProjectID,
		Kind:                  string(domain.CardKindDiscussion),
		DiscussionState:       sqldb.Text{String: string(domain.DiscussionStateActive), Valid: true},
		RequiredConfirmations: 1,
		CreatedBySourceID:     p.SourceID,
		CreateIdempotencyKey:  sqldb.Text{String: p.IdempotencyKey, Valid: true},
		CreateRequestHash:     sqldb.Text{String: requestHash, Valid: true},
		BuiltinAgentEnabled:   builtInEnabled,
	})
	if err != nil {
		return AgentCardCreateResult{}, mapConstraintError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return AgentCardCreateResult{}, err
	}
	return AgentCardCreateResult{Card: card}, nil
}

func (s *Store) GenerateWorkFromDiscussion(
	ctx context.Context,
	p GenerateWorkParams,
) (AgentCardCreateResult, error) {
	p.Title, _ = agentdata.NormalizeText(strings.TrimSpace(p.Title))
	p.Description, _ = agentdata.NormalizeText(strings.TrimSpace(p.Description))
	p.IdempotencyKey, _ = agentdata.NormalizeText(strings.TrimSpace(p.IdempotencyKey))
	if p.Title == "" || p.IdempotencyKey == "" {
		return AgentCardCreateResult{}, fmt.Errorf("%w: title and idempotency key are required", domain.ErrConflict)
	}
	if p.Kind != domain.CardKindTodo && p.Kind != domain.CardKindOngoing {
		return AgentCardCreateResult{}, fmt.Errorf("%w: generated work must be todo or ongoing", domain.ErrInvalidTransition)
	}
	if p.RequiredConfirmations <= 0 || p.Kind == domain.CardKindOngoing {
		p.RequiredConfirmations = 1
	}
	autoStart := true
	if p.AutoStart != nil {
		autoStart = *p.AutoStart
	}
	builtInEnabled := true
	if p.BuiltInAgentEnabled != nil {
		builtInEnabled = *p.BuiltInAgentEnabled
	}
	requestHash := stableRequestHash(
		"generate_work", p.WorkspaceID.String(), p.DiscussionID.String(), p.SourceID.String(),
		string(p.Kind), p.Title, p.Description, fmt.Sprint(p.RequiredConfirmations),
	)
	if !autoStart {
		// 保持 auto_start=true / 未传与历史哈希一致，仅在显式关闭自动启动时区分幂等哈希。
		requestHash = stableRequestHash(requestHash, "auto_start", "false")
	}
	if !builtInEnabled {
		// 保持 builtin_agent_enabled=true / 未传与历史哈希一致，仅在显式关闭内置 Agent 时区分幂等哈希。
		requestHash = stableRequestHash(requestHash, "builtin_agent_enabled", "false")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return AgentCardCreateResult{}, err
	}
	defer tx.Rollback(ctx)
	if err := lockRequestKey(ctx, tx, p.WorkspaceID, p.SourceID, p.IdempotencyKey); err != nil {
		return AgentCardCreateResult{}, err
	}
	if err := ensureAgentSource(ctx, tx, p.WorkspaceID, p.SourceID); err != nil {
		return AgentCardCreateResult{}, err
	}

	q := db.New(tx)
	if existing, reused, err := findCreatedCardRetry(
		ctx, q, p.WorkspaceID, p.SourceID, p.IdempotencyKey, requestHash,
	); err != nil || reused {
		if err != nil {
			return AgentCardCreateResult{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return AgentCardCreateResult{}, err
		}
		return AgentCardCreateResult{Card: existing, Reused: true}, nil
	}

	var projectID uuid.UUID
	var kind, discussionState string
	if err := tx.QueryRow(ctx, `
		SELECT project_id, kind, COALESCE(discussion_state, '')
		FROM cards
		WHERE workspace_id = $1 AND id = $2
		FOR UPDATE
	`, p.WorkspaceID, p.DiscussionID).Scan(&projectID, &kind, &discussionState); err != nil {
		if errors.Is(err, sqldb.ErrNoRows) {
			return AgentCardCreateResult{}, domain.ErrNotFound
		}
		return AgentCardCreateResult{}, err
	}
	if kind != string(domain.CardKindDiscussion) ||
		discussionState != string(domain.DiscussionStateActive) {
		return AgentCardCreateResult{}, fmt.Errorf(
			"%w: generated work requires an active discussion", domain.ErrInvalidTransition,
		)
	}

	var todoState, ongoingState sqldb.Text
	if p.Kind == domain.CardKindTodo {
		todoState = sqldb.Text{String: string(domain.TodoStateTodo), Valid: true}
	} else {
		ongoingState = sqldb.Text{String: string(domain.OngoingStateActive), Valid: true}
	}
	card, err := q.CreateAgentCard(ctx, db.CreateAgentCardParams{
		ID:                    uuid.New(),
		WorkspaceID:           p.WorkspaceID,
		ProjectID:             projectID,
		Kind:                  string(p.Kind),
		Title:                 p.Title,
		Description:           p.Description,
		TodoState:             todoState,
		OngoingState:          ongoingState,
		SourceDiscussionID:    uuid.NullUUID{UUID: p.DiscussionID, Valid: true},
		RequiredConfirmations: p.RequiredConfirmations,
		CreatedBySourceID:     p.SourceID,
		CreateIdempotencyKey:  sqldb.Text{String: p.IdempotencyKey, Valid: true},
		CreateRequestHash:     sqldb.Text{String: requestHash, Valid: true},
		BuiltinAgentEnabled:   builtInEnabled,
	})
	if err != nil {
		return AgentCardCreateResult{}, mapConstraintError(err)
	}

	var sourceKind string
	if err := tx.QueryRow(ctx, "SELECT kind FROM sources WHERE workspace_id=$1 AND id=$2", p.WorkspaceID, p.SourceID).Scan(&sourceKind); err != nil {
		return AgentCardCreateResult{}, err
	}
	shouldStart := autoStart && sourceKind == string(domain.SourceKindCycleAgent)
	if shouldStart {
		initialTurnContent := buildInitialWorkTurnContent(p.Title, p.Description)
		turnRequestHash := stableRequestHash(
			"agent_turn", p.WorkspaceID.String(), card.ID.String(), p.SourceID.String(),
			string(domain.DispatchModeEnqueue), initialTurnContent,
		)
		if _, err := insertTurn(ctx, tx, insertTurnParams{
			WorkspaceID:       p.WorkspaceID,
			CardID:            card.ID,
			Source:            domain.TurnSourceSystem,
			Content:           initialTurnContent,
			CreatedBySourceID: uuid.NullUUID{UUID: p.SourceID, Valid: true},
			DispatchMode:      domain.DispatchModeEnqueue,
			IdempotencyKey:    p.IdempotencyKey + ":initial_turn",
			RequestHash:       turnRequestHash,
		}); err != nil {
			return AgentCardCreateResult{}, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return AgentCardCreateResult{}, err
	}
	if shouldStart && builtInEnabled {
		s.notifyWorkReady()
	}
	return AgentCardCreateResult{Card: card}, nil
}

// StartCardExecutionParams 描述人工一键启动待办/定时卡片首轮执行的参数。
type StartCardExecutionParams struct {
	WorkspaceID           uuid.UUID
	CardID                uuid.UUID
	AuthorSourceID        uuid.UUID
	IdempotencyKey        string
	DeviceTarget          *DeviceTarget
	PreferredModelRouteID *uuid.UUID
}

// StartCardExecution 为尚未开始任何执行轮次的待办或定时卡片插入首轮系统 Turn 并唤醒内置 Agent。
// 若卡片已经存在未取消的 Turn 或历史 Attempt，或当前状态不允许启动，则拒绝重复启动。
func (s *Store) StartCardExecution(
	ctx context.Context,
	p StartCardExecutionParams,
) (CreateTurnResult, error) {
	p.IdempotencyKey, _ = agentdata.NormalizeText(strings.TrimSpace(p.IdempotencyKey))
	if p.IdempotencyKey == "" {
		return CreateTurnResult{}, fmt.Errorf("%w: idempotency key is required", domain.ErrConflict)
	}

	var deviceNodeID, deviceName string
	if p.DeviceTarget != nil {
		deviceNodeID, _ = agentdata.NormalizeText(strings.TrimSpace(p.DeviceTarget.NodeID))
		deviceName, _ = agentdata.NormalizeText(strings.TrimSpace(p.DeviceTarget.Name))
		if deviceNodeID == "" || len([]rune(deviceNodeID)) > 200 || len([]rune(deviceName)) > 200 {
			return CreateTurnResult{}, fmt.Errorf("%w: invalid device target", domain.ErrConflict)
		}
	}

	requestHash := stableRequestHash(
		"start_card_execution",
		p.WorkspaceID.String(),
		p.CardID.String(),
		p.AuthorSourceID.String(),
	)
	if deviceNodeID != "" {
		requestHash = stableRequestHash(requestHash, "device_target", deviceNodeID, deviceName)
	}
	if p.PreferredModelRouteID != nil && *p.PreferredModelRouteID != uuid.Nil {
		requestHash = stableRequestHash(requestHash, "preferred_model_route", p.PreferredModelRouteID.String())
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CreateTurnResult{}, err
	}
	defer tx.Rollback(ctx)

	if err := lockCard(ctx, tx, p.WorkspaceID, p.CardID); err != nil {
		return CreateTurnResult{}, err
	}
	if err := requireHumanSource(ctx, tx, p.WorkspaceID, p.AuthorSourceID); err != nil {
		return CreateTurnResult{}, err
	}
	if existing, found, err := findTurnByIdempotency(
		ctx, tx, p.WorkspaceID, p.AuthorSourceID, p.IdempotencyKey,
	); err != nil {
		return CreateTurnResult{}, err
	} else if found {
		if existing.requestHash != requestHash {
			return CreateTurnResult{}, domain.ErrIdempotencyMismatch
		}
		if err := tx.Commit(ctx); err != nil {
			return CreateTurnResult{}, err
		}
		return CreateTurnResult{Turn: existing.turn, Reused: true}, nil
	}

	var kind, title, description, todoState, ongoingState string
	err = tx.QueryRow(ctx, `
		SELECT kind, title, description, COALESCE(todo_state, ''), COALESCE(ongoing_state, '')
		FROM cards
		WHERE workspace_id = $1 AND id = $2
	`, p.WorkspaceID, p.CardID).Scan(&kind, &title, &description, &todoState, &ongoingState)
	if errors.Is(err, sqldb.ErrNoRows) {
		return CreateTurnResult{}, domain.ErrNotFound
	}
	if err != nil {
		return CreateTurnResult{}, err
	}

	switch domain.CardKind(kind) {
	case domain.CardKindTodo:
		if todoState != string(domain.TodoStateTodo) {
			return CreateTurnResult{}, fmt.Errorf("%w: only todo cards in todo state can be started", domain.ErrInvalidTransition)
		}
	case domain.CardKindOngoing:
		if ongoingState != string(domain.OngoingStateActive) {
			return CreateTurnResult{}, fmt.Errorf("%w: only active ongoing cards can be started", domain.ErrInvalidTransition)
		}
	default:
		return CreateTurnResult{}, fmt.Errorf("%w: only todo or ongoing cards support one-click start", domain.ErrInvalidTransition)
	}

	var existingTurnCount int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM card_turns
		WHERE workspace_id = $1 AND card_id = $2 AND cancelled_at IS NULL
	`, p.WorkspaceID, p.CardID).Scan(&existingTurnCount); err != nil {
		return CreateTurnResult{}, err
	}
	if existingTurnCount > 0 {
		return CreateTurnResult{}, fmt.Errorf("%w: card has already started or queued execution", domain.ErrConflict)
	}

	var preferredModelRouteID uuid.NullUUID
	if p.PreferredModelRouteID != nil && *p.PreferredModelRouteID != uuid.Nil {
		preferredModelRouteID = uuid.NullUUID{UUID: *p.PreferredModelRouteID, Valid: true}
	}

	turn, err := insertTurn(ctx, tx, insertTurnParams{
		WorkspaceID:           p.WorkspaceID,
		CardID:                p.CardID,
		Source:                domain.TurnSourceSystem,
		Content:               buildInitialWorkTurnContent(title, description),
		CreatedBySourceID:     uuid.NullUUID{UUID: p.AuthorSourceID, Valid: true},
		DispatchMode:          domain.DispatchModeEnqueue,
		DeviceNodeID:          deviceNodeID,
		DeviceName:            deviceName,
		PreferredModelRouteID: preferredModelRouteID,
		IdempotencyKey:        p.IdempotencyKey,
		RequestHash:           requestHash,
	})
	if err != nil {
		return CreateTurnResult{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return CreateTurnResult{}, err
	}
	s.notifyWorkReady()
	return CreateTurnResult{Turn: turn}, nil
}

func findCreatedCardRetry(
	ctx context.Context,
	q *db.Queries,
	workspaceID, sourceID uuid.UUID,
	idempotencyKey, requestHash string,
) (db.Card, bool, error) {
	existing, err := q.GetCreatedCardRequest(ctx, db.GetCreatedCardRequestParams{
		WorkspaceID:          workspaceID,
		CreatedBySourceID:    sourceID,
		CreateIdempotencyKey: sqldb.Text{String: idempotencyKey, Valid: true},
	})
	if errors.Is(err, sqldb.ErrNoRows) {
		return db.Card{}, false, nil
	}
	if err != nil {
		return db.Card{}, false, err
	}
	if !existing.CreateRequestHash.Valid || existing.CreateRequestHash.String != requestHash {
		return db.Card{}, false, domain.ErrIdempotencyMismatch
	}
	return existing, true, nil
}

func (s *Store) AddAgentComment(
	ctx context.Context,
	workspaceID, cardID, sourceID uuid.UUID,
	content, idempotencyKey string,
) (uuid.UUID, bool, error) {
	content, _ = agentdata.NormalizeText(strings.TrimSpace(content))
	idempotencyKey, _ = agentdata.NormalizeText(strings.TrimSpace(idempotencyKey))
	if content == "" || idempotencyKey == "" {
		return uuid.Nil, false, fmt.Errorf("%w: content and idempotency key are required", domain.ErrConflict)
	}
	requestHash := stableRequestHash("comment", workspaceID.String(), cardID.String(), sourceID.String(), content)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return uuid.Nil, false, err
	}
	defer tx.Rollback(ctx)
	if err := lockRequestKey(ctx, tx, workspaceID, sourceID, idempotencyKey); err != nil {
		return uuid.Nil, false, err
	}
	if err := lockCard(ctx, tx, workspaceID, cardID); err != nil {
		return uuid.Nil, false, err
	}
	if err := ensureAgentSource(ctx, tx, workspaceID, sourceID); err != nil {
		return uuid.Nil, false, err
	}

	q := db.New(tx)
	event, err := q.GetAgentEventRequest(ctx, db.GetAgentEventRequestParams{
		WorkspaceID: workspaceID, ActorSourceID: sourceID,
		EventType:      string(domain.EventTypeComment),
		IdempotencyKey: sqldb.Text{String: idempotencyKey, Valid: true},
	})
	if err == nil {
		if !event.RequestHash.Valid || event.RequestHash.String != requestHash || event.CardID != cardID {
			return uuid.Nil, false, domain.ErrIdempotencyMismatch
		}
		if err := tx.Commit(ctx); err != nil {
			return uuid.Nil, false, err
		}
		return event.ID, true, nil
	}
	if !errors.Is(err, sqldb.ErrNoRows) {
		return uuid.Nil, false, err
	}
	if err := ensureDiscussionAcceptsWork(ctx, tx, workspaceID, cardID); err != nil {
		return uuid.Nil, false, err
	}

	event, err = q.CreateAgentEvent(ctx, db.CreateAgentEventParams{
		ID: uuid.New(), WorkspaceID: workspaceID, CardID: cardID,
		EventType: string(domain.EventTypeComment), ActorSourceID: sourceID,
		Content:        content,
		IdempotencyKey: sqldb.Text{String: idempotencyKey, Valid: true},
		RequestHash:    sqldb.Text{String: requestHash, Valid: true},
	})
	if err != nil {
		return uuid.Nil, false, mapConstraintError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return uuid.Nil, false, err
	}
	return event.ID, false, nil
}

// AgentCheckInParams 描述外部 Agent 不绑定运行中 Attempt、直接按卡片上报的巡检请求。
// 典型场景：外部 AI 在卡片外完成故障复核或独立巡检后，直接把最新健康结论写回活跃的 Ongoing 卡片，
// 避免仅因刷新健康状态而被迫创建 Turn 或触发内置 Cycle Agent 重复执行。
type AgentCheckInParams struct {
	WorkspaceID    uuid.UUID
	CardID         uuid.UUID
	SourceID       uuid.UUID
	Status         domain.CheckinStatus
	Content        string
	IdempotencyKey string
}

// AddAgentCheckIn 在单事务内为活跃的 Ongoing 卡片写入一条独立的巡检事件（attempt_id 为空），
// 严格校验多租户隔离、Agent 来源与幂等键一致性，并在新写入提交后唤醒工作区实时刷新与远程渠道推送。
func (s *Store) AddAgentCheckIn(
	ctx context.Context,
	p AgentCheckInParams,
) (uuid.UUID, bool, error) {
	p.Content, _ = agentdata.NormalizeText(strings.TrimSpace(p.Content))
	p.IdempotencyKey, _ = agentdata.NormalizeText(strings.TrimSpace(p.IdempotencyKey))
	if p.Content == "" || p.IdempotencyKey == "" {
		return uuid.Nil, false, fmt.Errorf("%w: content and idempotency key are required", domain.ErrConflict)
	}
	if p.Status != domain.CheckinHealthy && p.Status != domain.CheckinWarning && p.Status != domain.CheckinCritical {
		return uuid.Nil, false, fmt.Errorf("%w: status must be healthy, warning, or critical", domain.ErrConflict)
	}
	requestHash := stableRequestHash(
		"card_checkin",
		p.WorkspaceID.String(),
		p.CardID.String(),
		p.SourceID.String(),
		string(p.Status),
		p.Content,
	)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return uuid.Nil, false, err
	}
	defer tx.Rollback(ctx)
	// 与 AddAgentComment / SubmitAgentTurn 保持一致的加锁顺序：先按请求幂等键排队，再锁目标卡片。
	if err := lockRequestKey(ctx, tx, p.WorkspaceID, p.SourceID, p.IdempotencyKey); err != nil {
		return uuid.Nil, false, err
	}
	if err := lockCard(ctx, tx, p.WorkspaceID, p.CardID); err != nil {
		return uuid.Nil, false, err
	}
	if err := ensureAgentSource(ctx, tx, p.WorkspaceID, p.SourceID); err != nil {
		return uuid.Nil, false, err
	}

	q := db.New(tx)
	existing, err := q.GetAgentEventRequest(ctx, db.GetAgentEventRequestParams{
		WorkspaceID:    p.WorkspaceID,
		ActorSourceID:  p.SourceID,
		EventType:      string(domain.EventTypeCheckin),
		IdempotencyKey: sqldb.Text{String: p.IdempotencyKey, Valid: true},
	})
	if err == nil {
		// 独立巡检与绑定 Attempt 的巡检共享 events_source_type_idempotency_uq，
		// 因此必须同时确认既有事件也无 attempt_id，防止跨语义误复用幂等键。
		if existing.CardID != p.CardID ||
			existing.AttemptID.Valid ||
			!existing.RequestHash.Valid ||
			existing.RequestHash.String != requestHash {
			return uuid.Nil, false, domain.ErrIdempotencyMismatch
		}
		if err := tx.Commit(ctx); err != nil {
			return uuid.Nil, false, err
		}
		return existing.ID, true, nil
	}
	if !errors.Is(err, sqldb.ErrNoRows) {
		return uuid.Nil, false, err
	}

	var kind, ongoingState string
	var checkinDisabled bool
	if err := tx.QueryRow(ctx, `
		SELECT kind, COALESCE(ongoing_state, ''), checkin_disabled
		FROM cards
		WHERE workspace_id = $1 AND id = $2
	`, p.WorkspaceID, p.CardID).Scan(&kind, &ongoingState, &checkinDisabled); err != nil {
		if errors.Is(err, sqldb.ErrNoRows) {
			return uuid.Nil, false, domain.ErrNotFound
		}
		return uuid.Nil, false, err
	}
	if kind != string(domain.CardKindOngoing) {
		return uuid.Nil, false, fmt.Errorf("%w: check-in requires ongoing card", domain.ErrInvalidTransition)
	}
	// 关闭健康巡检的卡片必须整单拒绝：既不静默写入，也不假装成功。
	if checkinDisabled {
		return uuid.Nil, false, fmt.Errorf("%w: this card has check-in disabled", domain.ErrCheckinDisabled)
	}
	if ongoingState != string(domain.OngoingStateActive) {
		return uuid.Nil, false, fmt.Errorf("%w: ongoing card must be active to check in", domain.ErrInvalidTransition)
	}

	event, err := q.CreateAgentEvent(ctx, db.CreateAgentEventParams{
		ID:             uuid.New(),
		WorkspaceID:    p.WorkspaceID,
		CardID:         p.CardID,
		EventType:      string(domain.EventTypeCheckin),
		ActorSourceID:  p.SourceID,
		Content:        p.Content,
		CheckinStatus:  sqldb.Text{String: string(p.Status), Valid: true},
		IdempotencyKey: sqldb.Text{String: p.IdempotencyKey, Valid: true},
		RequestHash:    sqldb.Text{String: requestHash, Valid: true},
	})
	if err != nil {
		return uuid.Nil, false, mapConstraintError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return uuid.Nil, false, err
	}
	// 仅唤醒工作区级实时快照与远程渠道推送，不创建 Turn，不唤醒内置调度器。
	s.notifyWorkspaceChanged(p.WorkspaceID)
	return event.ID, false, nil
}

type ConfirmResult struct {
	EventID           uuid.UUID
	ConfirmationCount int64
	MovedToReview     bool
	Reused            bool
	// Blocked 表示这次确认被拦下：卡片上已经有更晚的追加工作要求，本轮的成果不计入新一轮，
	// 卡片也不会因此进入 Review。它是正常的业务结果，不是错误，Agent 应当收尾并把新要求留给后续 Turn。
	Blocked       bool
	BlockedReason string
}

type ConfirmCardParams struct {
	WorkspaceID uuid.UUID
	CardID      uuid.UUID
	SourceID    uuid.UUID
	// AttemptID 是内置 Agent 当前执行 Attempt 的身份，用来判断这条确认属于哪一轮执行。
	// 外部 MCP 客户端可以不传；不传时保持历史行为，不做轮次判定。
	AttemptID      uuid.NullUUID
	Content        string
	IdempotencyKey string
}

func (s *Store) ConfirmCard(ctx context.Context, p ConfirmCardParams) (ConfirmResult, error) {
	workspaceID, cardID, sourceID := p.WorkspaceID, p.CardID, p.SourceID
	content, _ := agentdata.NormalizeText(strings.TrimSpace(p.Content))
	idempotencyKey, _ := agentdata.NormalizeText(strings.TrimSpace(p.IdempotencyKey))
	if content == "" || idempotencyKey == "" {
		return ConfirmResult{}, fmt.Errorf("%w: content and idempotency key are required", domain.ErrConflict)
	}
	requestHash := stableRequestHash("confirm", workspaceID.String(), cardID.String(), sourceID.String(), content)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ConfirmResult{}, err
	}
	defer tx.Rollback(ctx)
	if err := lockCard(ctx, tx, workspaceID, cardID); err != nil {
		return ConfirmResult{}, err
	}
	if err := ensureAgentSource(ctx, tx, workspaceID, sourceID); err != nil {
		return ConfirmResult{}, err
	}
	q := db.New(tx)

	existing, err := q.GetAgentEventRequest(ctx, db.GetAgentEventRequestParams{
		WorkspaceID: workspaceID, ActorSourceID: sourceID,
		EventType:      string(domain.EventTypeConfirm),
		IdempotencyKey: sqldb.Text{String: idempotencyKey, Valid: true},
	})
	if err == nil {
		if !existing.RequestHash.Valid || existing.RequestHash.String != requestHash || existing.CardID != cardID {
			return ConfirmResult{}, domain.ErrIdempotencyMismatch
		}
		count, err := q.CountCardConfirmations(ctx, db.CountCardConfirmationsParams{
			WorkspaceID: workspaceID, CardID: cardID,
		})
		if err != nil {
			return ConfirmResult{}, err
		}
		var column string
		if err := tx.QueryRow(ctx,
			"SELECT todo_state FROM cards WHERE workspace_id=$1 AND id=$2",
			workspaceID, cardID,
		).Scan(&column); err != nil {
			return ConfirmResult{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return ConfirmResult{}, err
		}
		return ConfirmResult{
			EventID: existing.ID, ConfirmationCount: count,
			MovedToReview: column == string(domain.TodoStateReview), Reused: true,
		}, nil
	}
	if !errors.Is(err, sqldb.ErrNoRows) {
		return ConfirmResult{}, err
	}

	var kind, column string
	var required int32
	var confirmationRound int64
	if err := tx.QueryRow(ctx,
		"SELECT kind, todo_state, required_confirmations, confirmation_round FROM cards WHERE workspace_id=$1 AND id=$2",
		workspaceID, cardID,
	).Scan(&kind, &column, &required, &confirmationRound); err != nil {
		return ConfirmResult{}, err
	}
	if kind != string(domain.CardKindTodo) || column != string(domain.TodoStateWorking) {
		return ConfirmResult{}, fmt.Errorf("%w: confirm requires a Working Todo card", domain.ErrInvalidTransition)
	}

	// 验收轮次保护：只有处理过最新追加要求的执行轮次才能重新核实并提验。
	// 判定依据是 Attempt 自己那条 Turn 之后有没有更晚的追加工作 Turn，而不是“有没有任务在跑”，
	// 所以正在收尾的旧执行不会被误拦，但也拿不到新轮次的确认。
	if p.AttemptID.Valid {
		superseded, err := confirmationSupersededByAppendWork(ctx, tx, workspaceID, cardID, p.AttemptID.UUID)
		if err != nil {
			return ConfirmResult{}, err
		}
		if superseded {
			count, err := q.CountCardConfirmations(ctx, db.CountCardConfirmationsParams{
				WorkspaceID: workspaceID, CardID: cardID,
			})
			if err != nil {
				return ConfirmResult{}, err
			}
			if err := tx.Commit(ctx); err != nil {
				return ConfirmResult{}, err
			}
			return ConfirmResult{
				ConfirmationCount: count,
				Blocked:           true,
				BlockedReason:     domain.ConfirmationBlockedAppendWork,
			}, nil
		}
	}

	event, err := q.CreateAgentEvent(ctx, db.CreateAgentEventParams{
		ID: uuid.New(), WorkspaceID: workspaceID, CardID: cardID,
		EventType: string(domain.EventTypeConfirm), ActorSourceID: sourceID,
		ConfirmationRound: confirmationRound,
		Content:           content,
		IdempotencyKey:    sqldb.Text{String: idempotencyKey, Valid: true},
		RequestHash:       sqldb.Text{String: requestHash, Valid: true},
	})
	if err != nil {
		return ConfirmResult{}, mapConstraintError(err)
	}
	count, err := q.CountCardConfirmations(ctx, db.CountCardConfirmationsParams{
		WorkspaceID: workspaceID, CardID: cardID,
	})
	if err != nil {
		return ConfirmResult{}, err
	}
	moved := count >= int64(required)
	if moved {
		command, err := tx.Exec(ctx,
			"UPDATE cards SET todo_state='review', updated_at=now() WHERE workspace_id=$1 AND id=$2 AND todo_state='working'",
			workspaceID, cardID,
		)
		if err != nil {
			return ConfirmResult{}, err
		}
		if command.RowsAffected() != 1 {
			return ConfirmResult{}, domain.ErrConflict
		}
		// 记录触发 Review 转换的运行中 Attempt（若存在），便于通知去重精确区分“本次进 Review 的总结”与“进 Review 后用户的后续追问回复”。
		var runningAttemptID uuid.NullUUID
		if err := tx.QueryRow(ctx, `
			SELECT id
			FROM turn_attempts
			WHERE workspace_id=$1 AND card_id=$2 AND status='running'
			ORDER BY created_at DESC, id DESC
			LIMIT 1
		`, workspaceID, cardID).Scan(&runningAttemptID.UUID); err == nil {
			runningAttemptID.Valid = true
		} else if !errors.Is(err, sqldb.ErrNoRows) {
			return ConfirmResult{}, err
		}
		if _, err := tx.Exec(ctx,
			"INSERT INTO events (id, workspace_id, card_id, event_type, actor_source_id, attempt_id, content) VALUES ($1,$2,$3,'status_change',$4,$5,'working -> review')",
			uuid.New(), workspaceID, cardID, sourceID, runningAttemptID,
		); err != nil {
			return ConfirmResult{}, err
		}
		if err := notifySupervisorReview(ctx, tx, workspaceID, cardID, sourceID, confirmationRound); err != nil {
			return ConfirmResult{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return ConfirmResult{}, err
	}
	if moved {
		s.notifyWorkspaceChanged(workspaceID)
	}
	return ConfirmResult{
		EventID: event.ID, ConfirmationCount: count, MovedToReview: moved,
	}, nil
}

func ensureAgentSource(ctx context.Context, tx *sqldb.Tx, workspaceID, sourceID uuid.UUID) error {
	var kind string
	err := tx.QueryRow(ctx, "SELECT kind FROM sources WHERE workspace_id=$1 AND id=$2", workspaceID, sourceID).Scan(&kind)
	if errors.Is(err, sqldb.ErrNoRows) {
		return domain.ErrNotFound
	}
	if err != nil {
		return err
	}
	if kind != string(domain.SourceKindOAuthClient) && kind != string(domain.SourceKindCycleAgent) {
		return domain.ErrHumanRequired
	}
	return nil
}

func lockRequestKey(ctx context.Context, tx *sqldb.Tx, workspaceID, sourceID uuid.UUID, key string) error {
	lockKey := "cycledock/request/" + workspaceID.String() + "/" + sourceID.String() + "/" + key
	return tx.AdvisoryLock(ctx, lockKey)
}

func stableRequestHash(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}
