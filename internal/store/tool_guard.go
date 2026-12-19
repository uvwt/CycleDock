package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/agentdata"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store/db"
)

type CreateToolApprovalParams struct {
	WorkspaceID           uuid.UUID
	CardID                uuid.UUID
	TurnID                *uuid.UUID
	AttemptID             *uuid.UUID
	ToolCallID            string
	ToolName              string
	Arguments             map[string]any
	RiskLevel             string // "low", "medium", "high", "critical"
	Reversible            bool
	Reason                string
	ScopeType             string // "", "device", "mcp", "tool"
	ScopeTarget           string
	ScopeLabel            string
	AllowSessionWhitelist *bool
	Purpose               string
}

type ToolApproval struct {
	db.CardToolApproval
}

// CreateToolApproval 创建一条持久化的工具待确认记录
func (s *Store) CreateToolApproval(ctx context.Context, p CreateToolApprovalParams) (db.CardToolApproval, error) {
	if p.WorkspaceID == uuid.Nil || p.CardID == uuid.Nil {
		return db.CardToolApproval{}, fmt.Errorf("%w: workspace_id and card_id are required", domain.ErrConflict)
	}
	if strings.TrimSpace(p.ToolName) == "" {
		return db.CardToolApproval{}, fmt.Errorf("%w: tool_name is required", domain.ErrConflict)
	}
	riskLevel := strings.ToLower(strings.TrimSpace(p.RiskLevel))
	switch riskLevel {
	case "low", "medium", "high", "critical":
	default:
		riskLevel = "high"
	}
	scopeType := strings.ToLower(strings.TrimSpace(p.ScopeType))
	switch scopeType {
	case "", "device", "mcp", "tool":
	default:
		scopeType = ""
	}
	allowSessionWhitelist := true
	if p.AllowSessionWhitelist != nil {
		allowSessionWhitelist = *p.AllowSessionWhitelist
	}
	argsRaw, err := json.Marshal(p.Arguments)
	if err != nil {
		argsRaw = []byte("{}")
	}

	id := uuid.New()
	var turnID uuid.NullUUID
	if p.TurnID != nil && *p.TurnID != uuid.Nil {
		turnID = uuid.NullUUID{UUID: *p.TurnID, Valid: true}
	}
	var attemptID uuid.NullUUID
	if p.AttemptID != nil && *p.AttemptID != uuid.Nil {
		attemptID = uuid.NullUUID{UUID: *p.AttemptID, Valid: true}
	}

	approval, err := s.queries.CreateCardToolApproval(ctx, db.CreateCardToolApprovalParams{
		ID:                    id,
		WorkspaceID:           p.WorkspaceID,
		CardID:                p.CardID,
		TurnID:                turnID,
		AttemptID:             attemptID,
		ToolCallID:            strings.TrimSpace(p.ToolCallID),
		ToolName:              strings.TrimSpace(p.ToolName),
		Arguments:             argsRaw,
		RiskLevel:             riskLevel,
		Reversible:            p.Reversible,
		Reason:                strings.TrimSpace(p.Reason),
		ScopeType:             scopeType,
		ScopeTarget:           strings.TrimSpace(p.ScopeTarget),
		ScopeLabel:            strings.TrimSpace(p.ScopeLabel),
		AllowSessionWhitelist: allowSessionWhitelist,
		Purpose:               deviceUsagePurposeLine(p.Purpose),
	})
	if err == nil {
		s.notifyWorkspaceChanged(p.WorkspaceID)
	}
	return approval, err
}

// GetToolApproval 查询单个工具审批记录
func (s *Store) GetToolApproval(ctx context.Context, workspaceID, cardID, approvalID uuid.UUID) (db.CardToolApproval, error) {
	approval, err := s.queries.GetCardToolApproval(ctx, db.GetCardToolApprovalParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
		ID:          approvalID,
	})
	if errors.Is(err, sqldb.ErrNoRows) {
		return db.CardToolApproval{}, domain.ErrNotFound
	}
	return approval, err
}

// ListCardToolApprovals 查询卡片下的所有工具审批记录
func (s *Store) ListCardToolApprovals(ctx context.Context, workspaceID, cardID uuid.UUID) ([]db.CardToolApproval, error) {
	return s.queries.ListCardToolApprovals(ctx, db.ListCardToolApprovalsParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
	})
}

// ListUnconsumedApprovedToolApprovals 查询当前卡片下指定工具尚未被消费的已批准记录（按批准先后顺序）。
func (s *Store) ListUnconsumedApprovedToolApprovals(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	toolName string,
) ([]db.CardToolApproval, error) {
	return s.queries.ListUnconsumedApprovedCardToolApprovals(ctx, db.ListUnconsumedApprovedCardToolApprovalsParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
		ToolName:    strings.TrimSpace(toolName),
	})
}

// ConsumeToolApproval 原子消费一条已批准且未消费的单次工具审批凭证。
// 返回 consumed=true 表示本次调用成功抢占并消费；并发或重复调用时返回 consumed=false。
func (s *Store) ConsumeToolApproval(
	ctx context.Context,
	workspaceID, cardID, approvalID uuid.UUID,
) (db.CardToolApproval, bool, error) {
	approval, err := s.queries.ConsumeCardToolApproval(ctx, db.ConsumeCardToolApprovalParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
		ID:          approvalID,
	})
	if errors.Is(err, sqldb.ErrNoRows) {
		return db.CardToolApproval{}, false, nil
	}
	if err != nil {
		return db.CardToolApproval{}, false, err
	}
	return approval, true, nil
}

// ResolveToolApprovalParams 解决审批参数
type ResolveToolApprovalParams struct {
	WorkspaceID           uuid.UUID
	CardID                uuid.UUID
	ApprovalID            uuid.UUID
	Status                string // "approved" | "rejected"
	Comment               string
	ResolvedBySourceID    uuid.UUID
	GrantSessionWhitelist bool
	WhitelistScopeType    string
	WhitelistScopeTarget  string
}

// ResolveToolApproval 解决工具审批（允许或拒绝）。
// 若同时需要授予本卡片作用域白名单，在同一事务内原子写入，避免唤醒 Dispatcher 后出现白名单尚未生效的竞态窗口。
func (s *Store) ResolveToolApproval(ctx context.Context, p ResolveToolApprovalParams) (db.CardToolApproval, error) {
	if p.Status != string(domain.ToolApprovalStatusApproved) && p.Status != string(domain.ToolApprovalStatusRejected) {
		return db.CardToolApproval{}, fmt.Errorf("%w: status must be approved or rejected", domain.ErrConflict)
	}
	if p.GrantSessionWhitelist && p.Status != string(domain.ToolApprovalStatusApproved) {
		return db.CardToolApproval{}, fmt.Errorf("%w: session whitelist can only be granted on approved status", domain.ErrConflict)
	}

	var sourceID uuid.NullUUID
	if p.ResolvedBySourceID != uuid.Nil {
		sourceID = uuid.NullUUID{UUID: p.ResolvedBySourceID, Valid: true}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return db.CardToolApproval{}, err
	}
	defer tx.Rollback(ctx)

	q := db.New(tx)
	approval, err := q.ResolveCardToolApproval(ctx, db.ResolveCardToolApprovalParams{
		WorkspaceID:        p.WorkspaceID,
		CardID:             p.CardID,
		ID:                 p.ApprovalID,
		Status:             p.Status,
		ResolutionComment:  strings.TrimSpace(p.Comment),
		ResolvedBySourceID: sourceID,
	})
	if errors.Is(err, sqldb.ErrNoRows) {
		// 区分“记录不存在”与“并发下已被处理或自动失效”，避免将状态冲突误报为 404
		current, getErr := q.GetCardToolApproval(ctx, db.GetCardToolApprovalParams{
			WorkspaceID: p.WorkspaceID,
			CardID:      p.CardID,
			ID:          p.ApprovalID,
		})
		if errors.Is(getErr, sqldb.ErrNoRows) {
			return db.CardToolApproval{}, domain.ErrNotFound
		}
		if getErr != nil {
			return db.CardToolApproval{}, getErr
		}
		if current.Status == string(domain.ToolApprovalStatusSuperseded) {
			return db.CardToolApproval{}, fmt.Errorf("%w: tool approval has been superseded by newer activity", domain.ErrConflict)
		}
		return db.CardToolApproval{}, fmt.Errorf("%w: tool approval has already been resolved", domain.ErrConflict)
	}
	if err != nil {
		return db.CardToolApproval{}, err
	}

	if p.GrantSessionWhitelist {
		if err := upsertCardScopeWhitelist(ctx, q, p.WorkspaceID, p.CardID, p.WhitelistScopeType, p.WhitelistScopeTarget, p.ResolvedBySourceID); err != nil {
			return db.CardToolApproval{}, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return db.CardToolApproval{}, err
	}
	// 审批解除阻塞后立即唤醒 Dispatcher 继续消费卡片队列，同时通知前端刷新审批状态。
	s.notifyWorkReady()
	s.notifyWorkspaceChanged(p.WorkspaceID)
	return approval, nil
}

// supersedePendingToolApprovalsTx 在同一业务事务内作废指定卡片下仍处于 pending 的工具审批，
// 确保后续对话推进、打断或状态结束时不会留下僵尸待确认记录。
func supersedePendingToolApprovalsTx(
	ctx context.Context,
	tx *sqldb.Tx,
	workspaceID, cardID uuid.UUID,
	reason string,
) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "已有后续对话或状态推进，审批已自动失效"
	}
	_, err := db.New(tx).SupersedeCardPendingToolApprovals(ctx, db.SupersedeCardPendingToolApprovalsParams{
		WorkspaceID:       workspaceID,
		CardID:            cardID,
		ResolutionComment: reason,
	})
	return err
}

func upsertCardScopeWhitelist(
	ctx context.Context,
	q *db.Queries,
	workspaceID, cardID uuid.UUID,
	scopeType, scopeTarget string,
	sourceID uuid.UUID,
) error {
	if workspaceID == uuid.Nil || cardID == uuid.Nil {
		return fmt.Errorf("%w: workspace_id and card_id are required", domain.ErrConflict)
	}
	scopeType = strings.ToLower(strings.TrimSpace(scopeType))
	scopeTarget = strings.TrimSpace(scopeTarget)
	switch scopeType {
	case "device", "mcp", "tool":
	default:
		return fmt.Errorf("%w: invalid whitelist scope_type %q", domain.ErrConflict, scopeType)
	}
	if scopeTarget == "" {
		return fmt.Errorf("%w: whitelist scope_target is required", domain.ErrConflict)
	}
	toolName := ""
	if scopeType == "tool" {
		toolName = scopeTarget
	}
	var src uuid.NullUUID
	if sourceID != uuid.Nil {
		src = uuid.NullUUID{UUID: sourceID, Valid: true}
	}
	return q.UpsertCardToolWhitelist(ctx, db.UpsertCardToolWhitelistParams{
		ID:                uuid.New(),
		WorkspaceID:       workspaceID,
		CardID:            cardID,
		ToolName:          toolName,
		ScopeType:         scopeType,
		ScopeTarget:       scopeTarget,
		CreatedBySourceID: src,
	})
}

// AddCardScopeWhitelist 为卡片添加按作用域（device / mcp / 兜底 tool）的临时放行白名单
func (s *Store) AddCardScopeWhitelist(ctx context.Context, workspaceID, cardID uuid.UUID, scopeType, scopeTarget string, sourceID uuid.UUID) error {
	return upsertCardScopeWhitelist(ctx, s.queries, workspaceID, cardID, scopeType, scopeTarget, sourceID)
}

// IsCardScopeWhitelisted 检查当前作用域（device / mcp / 兜底 tool）是否在该卡片的临时白名单中
func (s *Store) IsCardScopeWhitelisted(ctx context.Context, workspaceID, cardID uuid.UUID, scopeType, scopeTarget string) (bool, error) {
	scopeType = strings.ToLower(strings.TrimSpace(scopeType))
	scopeTarget = strings.TrimSpace(scopeTarget)
	if scopeType == "" || scopeTarget == "" {
		return false, nil
	}
	return s.queries.CheckCardScopeWhitelisted(ctx, db.CheckCardScopeWhitelistedParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
		ScopeType:   scopeType,
		ScopeTarget: scopeTarget,
	})
}

// ListCardToolWhitelists 列出指定卡片当前生效的所有临时工具守卫白名单（按创建时间倒序）
func (s *Store) ListCardToolWhitelists(ctx context.Context, workspaceID, cardID uuid.UUID) ([]db.ListCardToolWhitelistsRow, error) {
	if workspaceID == uuid.Nil || cardID == uuid.Nil {
		return nil, fmt.Errorf("%w: workspace_id and card_id are required", domain.ErrConflict)
	}
	return s.queries.ListCardToolWhitelists(ctx, db.ListCardToolWhitelistsParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
	})
}

// DeleteCardToolWhitelist 撤销指定卡片下的单条临时工具守卫白名单
func (s *Store) DeleteCardToolWhitelist(ctx context.Context, workspaceID, cardID, whitelistID uuid.UUID) error {
	if workspaceID == uuid.Nil || cardID == uuid.Nil || whitelistID == uuid.Nil {
		return domain.ErrNotFound
	}
	affected, err := s.queries.DeleteCardToolWhitelist(ctx, db.DeleteCardToolWhitelistParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
		ID:          whitelistID,
	})
	if err != nil {
		return err
	}
	if affected == 0 {
		return domain.ErrNotFound
	}
	s.notifyWorkspaceChanged(workspaceID)
	return nil
}

// ClearCardToolWhitelists 清空指定卡片下的全部临时工具守卫白名单
func (s *Store) ClearCardToolWhitelists(ctx context.Context, workspaceID, cardID uuid.UUID) (int64, error) {
	if workspaceID == uuid.Nil || cardID == uuid.Nil {
		return 0, domain.ErrNotFound
	}
	affected, err := s.queries.DeleteAllCardToolWhitelists(ctx, db.DeleteAllCardToolWhitelistsParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
	})
	if err != nil {
		return 0, err
	}
	if affected > 0 {
		s.notifyWorkspaceChanged(workspaceID)
	}
	return affected, nil
}

type DeviceToolGuardInput struct {
	DeviceNodeID string
	DeviceName   string
	Enabled      bool
}

func toNullableUUID(u *uuid.UUID) uuid.NullUUID {
	if u == nil || *u == uuid.Nil {
		return uuid.NullUUID{}
	}
	return uuid.NullUUID{UUID: *u, Valid: true}
}

// GetDeviceToolGuard 获取指定设备的 Tool Guard 配置
func (s *Store) GetDeviceToolGuard(ctx context.Context, workspaceID uuid.UUID, nodeID string) (db.WorkspaceDeviceToolGuard, error) {
	guard, err := s.queries.GetWorkspaceDeviceToolGuard(ctx, db.GetWorkspaceDeviceToolGuardParams{
		WorkspaceID:  workspaceID,
		DeviceNodeID: strings.TrimSpace(nodeID),
	})
	if errors.Is(err, sqldb.ErrNoRows) {
		return db.WorkspaceDeviceToolGuard{}, domain.ErrNotFound
	}
	return guard, err
}

// ListDeviceToolGuards 列出工作区所有设备的 Tool Guard 配置
func (s *Store) ListDeviceToolGuards(ctx context.Context, workspaceID uuid.UUID) ([]db.WorkspaceDeviceToolGuard, error) {
	return s.queries.ListWorkspaceDeviceToolGuards(ctx, workspaceID)
}

// SaveDeviceToolGuard 保存或更新指定设备的 Tool Guard 布尔开关状态
func (s *Store) SaveDeviceToolGuard(ctx context.Context, workspaceID uuid.UUID, input DeviceToolGuardInput) (db.WorkspaceDeviceToolGuard, error) {
	nodeID := strings.TrimSpace(input.DeviceNodeID)
	if nodeID == "" {
		return db.WorkspaceDeviceToolGuard{}, fmt.Errorf("%w: device_node_id is required", domain.ErrConflict)
	}

	guard, err := s.queries.UpsertWorkspaceDeviceToolGuard(ctx, db.UpsertWorkspaceDeviceToolGuardParams{
		ID:           uuid.New(),
		WorkspaceID:  workspaceID,
		DeviceNodeID: nodeID,
		DeviceName:   strings.TrimSpace(input.DeviceName),
		Enabled:      input.Enabled,
	})
	if err != nil {
		return db.WorkspaceDeviceToolGuard{}, mapConstraintError(err)
	}
	return guard, nil
}

// DeleteDeviceToolGuard 删除指定设备的 Tool Guard 配置
func (s *Store) DeleteDeviceToolGuard(ctx context.Context, workspaceID uuid.UUID, nodeID string) error {
	_, err := s.queries.DeleteWorkspaceDeviceToolGuard(ctx, db.DeleteWorkspaceDeviceToolGuardParams{
		WorkspaceID:  workspaceID,
		DeviceNodeID: strings.TrimSpace(nodeID),
	})
	return err
}

type PublishToolApprovalEventParams struct {
	WorkspaceID    uuid.UUID
	CardID         uuid.UUID
	AttemptID      uuid.UUID
	RunnerSourceID uuid.UUID
	ApprovalID     uuid.UUID
	Content        string
}

// PublishToolApprovalEvent 发布一条 tool_approval 类型的卡片事件
func (s *Store) PublishToolApprovalEvent(ctx context.Context, p PublishToolApprovalEventParams) (uuid.UUID, error) {
	if p.WorkspaceID == uuid.Nil || p.CardID == uuid.Nil || p.ApprovalID == uuid.Nil {
		return uuid.Nil, fmt.Errorf("%w: workspace_id, card_id and approval_id are required", domain.ErrConflict)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	defer tx.Rollback(ctx)

	if err := lockCard(ctx, tx, p.WorkspaceID, p.CardID); err != nil {
		return uuid.Nil, err
	}

	eventID := uuid.New()
	_, err = tx.Exec(ctx, `
		INSERT INTO events (
			id, workspace_id, card_id, event_type, actor_source_id,
			attempt_id, content, tool_approval_id
		)
		VALUES ($1, $2, $3, 'tool_approval', $4, $5, $6, $7)
	`, eventID, p.WorkspaceID, p.CardID, p.RunnerSourceID, p.AttemptID, p.Content, p.ApprovalID)
	if err != nil {
		return uuid.Nil, mapConstraintError(err)
	}

	if err := tx.Commit(ctx); err != nil {
		return uuid.Nil, err
	}
	s.notifyWorkReady()
	s.notifyWorkspaceChanged(p.WorkspaceID)
	return eventID, nil
}

type EnqueueToolApprovalTurnParams struct {
	WorkspaceID    uuid.UUID
	CardID         uuid.UUID
	OriginTurnID   uuid.NullUUID
	Content        string
	IdempotencyKey string
}

// EnqueueToolApprovalTurn 在工具人工审批完成后入队后台 System Turn 唤醒主模型继续推进。
// 该轮次继承原挂起轮次的设备目标与优先模型路由，但不生成人类 comment 事件，避免污染聊天时间线。
func (s *Store) EnqueueToolApprovalTurn(
	ctx context.Context,
	p EnqueueToolApprovalTurnParams,
) (CreateTurnResult, error) {
	p.Content, _ = agentdata.NormalizeText(strings.TrimSpace(p.Content))
	p.IdempotencyKey, _ = agentdata.NormalizeText(strings.TrimSpace(p.IdempotencyKey))
	if p.WorkspaceID == uuid.Nil || p.CardID == uuid.Nil {
		return CreateTurnResult{}, fmt.Errorf("%w: workspace_id and card_id are required", domain.ErrConflict)
	}
	if p.Content == "" {
		return CreateTurnResult{}, fmt.Errorf("%w: turn content is required", domain.ErrConflict)
	}
	if p.IdempotencyKey == "" {
		return CreateTurnResult{}, fmt.Errorf("%w: idempotency_key is required", domain.ErrConflict)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CreateTurnResult{}, err
	}
	defer tx.Rollback(ctx)

	if err := lockCard(ctx, tx, p.WorkspaceID, p.CardID); err != nil {
		return CreateTurnResult{}, err
	}
	if err := ensureDiscussionAcceptsWork(ctx, tx, p.WorkspaceID, p.CardID); err != nil {
		return CreateTurnResult{}, err
	}

	cycleAgentID, err := ensureCycleAgentSource(ctx, tx, p.WorkspaceID)
	if err != nil {
		return CreateTurnResult{}, err
	}

	requestHash := stableRequestHash(
		"tool_approval_turn",
		p.WorkspaceID.String(),
		p.CardID.String(),
		cycleAgentID.String(),
		p.IdempotencyKey,
		p.Content,
	)
	if existing, found, err := findTurnByIdempotency(ctx, tx, p.WorkspaceID, cycleAgentID, p.IdempotencyKey); err != nil {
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

	var deviceNodeID, deviceName string
	var preferredRouteID uuid.NullUUID
	if p.OriginTurnID.Valid {
		err := tx.QueryRow(ctx, `
			SELECT device_node_id, device_name, preferred_model_route_id
			FROM card_turns
			WHERE workspace_id = $1 AND card_id = $2 AND id = $3
		`, p.WorkspaceID, p.CardID, p.OriginTurnID.UUID).Scan(&deviceNodeID, &deviceName, &preferredRouteID)
		if err != nil && !errors.Is(err, sqldb.ErrNoRows) {
			return CreateTurnResult{}, err
		}
	}

	turn, err := insertTurn(ctx, tx, insertTurnParams{
		DeviceNodeID:          deviceNodeID,
		DeviceName:            deviceName,
		PreferredModelRouteID: preferredRouteID,
		WorkspaceID:           p.WorkspaceID,
		CardID:                p.CardID,
		Source:                domain.TurnSourceSystem,
		Content:               p.Content,
		CreatedBySourceID:     uuid.NullUUID{UUID: cycleAgentID, Valid: true},
		DispatchMode:          domain.DispatchModeEnqueue,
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

// ListRecentCardHumanMessages 按时间正序（从早到晚）返回当前卡片最近的真实人工发言原文。
// 仅保留 source='human'、作者来源为 human 且未取消的轮次，自动排除系统回调、延时唤醒、
// 外部 Webhook 触发、工具审批自动续跑等非人工输入；maxSequence > 0 时仅读取不晚于当前轮次的发言。
func (s *Store) ListRecentCardHumanMessages(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	maxSequence int64,
	limit int,
) ([]string, error) {
	if s == nil || workspaceID == uuid.Nil || cardID == uuid.Nil || limit <= 0 {
		return nil, nil
	}
	if limit > 20 {
		limit = 20
	}
	rows, err := s.queries.ListRecentCardHumanTurns(ctx, db.ListRecentCardHumanTurnsParams{
		WorkspaceID: workspaceID,
		CardID:      cardID,
		MaxSequence: maxSequence,
		RowLimit:    int32(limit),
	})
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows, nil
}
