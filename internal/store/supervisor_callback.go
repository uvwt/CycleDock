package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/agentdata"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
)

const (
	supervisorProgressBudget     = 5
	supervisorCallbackKeyPrefix  = "supervisor-callback:"
	supervisorReviewCallbackMark = ":review:"
	supervisorAttemptMark        = ":attempt:"
)

// SupervisorReviewCallbackKey 返回指定确认轮次的 Review 监督回调 Turn 幂等键。
// 第 1 轮保持历史键格式兼容，重新开启进入 Working 后的第 2+ 轮附带轮次后缀以触发新一轮回调。
func SupervisorReviewCallbackKey(cardID uuid.UUID, confirmationRound int64) string {
	return supervisorCallbackKeyPrefix + cardID.String() + ":" + supervisorReviewCallbackSuffix(cardID, confirmationRound)
}

// SupervisorFailureCallbackKey 返回指定失败/超时 Attempt 的监督回调 Turn 幂等键。
func SupervisorFailureCallbackKey(cardID, attemptID uuid.UUID) string {
	return supervisorCallbackKeyPrefix + cardID.String() + supervisorAttemptMark + attemptID.String()
}

func supervisorReviewCallbackSuffix(cardID uuid.UUID, confirmationRound int64) string {
	if confirmationRound > 1 {
		return fmt.Sprintf("review:%s:round:%d", cardID.String(), confirmationRound)
	}
	return "review:" + cardID.String()
}

// IsNonCircuitSupervisorFailureCallback 判断触发讨论卡本轮执行的 Turn 是否为
// “非熔断的监督失败回调”（即由系统自动回调主控做方案调整/自愈重试，而非 Review 汇总或熔断汇报）。
func IsNonCircuitSupervisorFailureCallback(turnSource, idempotencyKey, turnContent string) bool {
	if turnSource != string(domain.TurnSourceSystem) {
		return false
	}
	if !strings.HasPrefix(idempotencyKey, supervisorCallbackKeyPrefix) {
		return false
	}
	if strings.Contains(idempotencyKey, supervisorReviewCallbackMark) {
		return false
	}
	isAttemptCallback := strings.Contains(idempotencyKey, supervisorAttemptMark)
	hasFailureOutcome := false
	hasCircuitLine := false
	circuitOpen := false
	legacyCircuitHint := false

	for _, rawLine := range strings.Split(turnContent, "\n") {
		line := strings.TrimSpace(rawLine)
		switch line {
		case "outcome=review":
			return false
		case "outcome=failed", "outcome=expired":
			hasFailureOutcome = true
		case "circuit_open=true":
			hasCircuitLine = true
			circuitOpen = true
		case "circuit_open=false":
			hasCircuitLine = true
			circuitOpen = false
		default:
			// 兼容历史已入库但尚未写入 circuit_open 字段的回调正文，忽略 error_summary 中的子任务原始报错文本。
			if !strings.HasPrefix(line, "error_summary=") &&
				(strings.Contains(line, "熔断") || strings.Contains(line, "需人工介入")) {
				legacyCircuitHint = true
			}
		}
	}
	if !isAttemptCallback && !hasFailureOutcome {
		return false
	}
	if hasCircuitLine {
		return !circuitOpen
	}
	return !legacyCircuitHint
}

type supervisorTarget struct {
	CardID    uuid.UUID
	ProjectID uuid.UUID
	Kind      domain.CardKind
	Title     string
}

type supervisorDecision struct {
	Callback      bool
	CircuitOpen   bool
	AttemptNumber int
	SameCount     int
}

func notifySupervisorReview(ctx context.Context, tx *sqldb.Tx, workspaceID, cardID, actorSourceID uuid.UUID, confirmationRound int64) error {
	target, err := loadSupervisorTarget(ctx, tx, workspaceID, cardID)
	if err != nil || target.Kind != domain.CardKindTodo {
		return err
	}
	content := fmt.Sprintf(
		"子任务终态回调：%s（%s）已进入 Review。\ncard_id=%s\nkind=todo\noutcome=review\n请向用户总结结果。这是完成回调，不要自动重开。\n"+
			"如果这次回执后还有后续安排（例如等待外部结果、安排合入或需要用户决定），请在最终回复的 reply_message 里带上可选 followup 字段交代状态、下一步和等待项；没有后续安排时可写 state=needs_user（等用户决定），带可核实证据的结案用 state=settled。",
		displayCardTitle(target.Title, target.CardID), target.CardID, target.CardID,
	)
	turnID, supervisorCardID, _, err := enqueueSupervisorCallback(
		ctx, tx, workspaceID, target, actorSourceID,
		supervisorReviewCallbackSuffix(cardID, confirmationRound), content,
	)
	if err != nil || turnID == uuid.Nil {
		return err
	}
	// 可信 Review 回调入队即自动登记一条持久跟进项，不依赖主聊天额外调用记录工具。
	return openReviewFollowupTx(ctx, tx, workspaceID, target, supervisorCardID, turnID, confirmationRound, time.Now().UTC())
}

// decideSupervisorFailure 基于同一 Turn 下真实故障（failed / expired）的记录计算
// 动态自愈预算与连续相同错误次数。正常服务重启/优雅停机中断（superseded）或人工取消
// 不计入真实故障，避免发版重启误耗尽 5 次预算或误触发相同错误熔断。
func decideSupervisorFailure(ctx context.Context, tx *sqldb.Tx, workspaceID, cardID, turnID uuid.UUID, summary string) (supervisorDecision, error) {
	summary, _ = agentdata.NormalizeText(strings.TrimSpace(summary))
	var failureCount int
	var previous string
	err := tx.QueryRow(ctx, `
		SELECT
			count(*),
			COALESCE((
				SELECT prev.error_summary
				FROM turn_attempts prev
				WHERE prev.workspace_id=$1 AND prev.card_id=$2 AND prev.turn_id=$3
				  AND prev.status IN ('failed', 'expired')
				ORDER BY prev.attempt_number DESC
				LIMIT 1 OFFSET 1
			), '')
		FROM turn_attempts
		WHERE workspace_id=$1 AND card_id=$2 AND turn_id=$3
		  AND status IN ('failed', 'expired')
	`, workspaceID, cardID, turnID).Scan(&failureCount, &previous)
	if err != nil {
		return supervisorDecision{}, err
	}
	sameCount := 1
	if previous != "" && previous == summary {
		sameCount = 2
	}
	return supervisorDecision{
		Callback:      true,
		CircuitOpen:   sameCount >= 2 || failureCount >= supervisorProgressBudget,
		AttemptNumber: failureCount,
		SameCount:     sameCount,
	}, nil
}

func notifySupervisorFailure(
	ctx context.Context,
	tx *sqldb.Tx,
	workspaceID, cardID, turnID, attemptID, actorSourceID uuid.UUID,
	status domain.AttemptStatus,
	summary string,
	decision supervisorDecision,
) error {
	if !decision.Callback {
		return nil
	}
	target, err := loadSupervisorTarget(ctx, tx, workspaceID, cardID)
	if err != nil || (target.Kind != domain.CardKindTodo && target.Kind != domain.CardKindOngoing) {
		return err
	}
	action := "错误与上次不同，可调整方案后用 cycledock_send_card_message 让子任务继续；连续两次相同错误必须停止自动追聊。"
	if decision.CircuitOpen {
		if decision.SameCount >= 2 {
			action = "熔断：连续两次错误摘要相同，停止自动追聊，改为向用户总结。"
		} else {
			action = "熔断：已达到 5 次动态自愈预算，停止自动追聊，改为向用户总结。"
		}
	}
	content := fmt.Sprintf(
		"子任务终态回调：%s（%s）执行失败。\ncard_id=%s\nturn_id=%s\nattempt_id=%s\nkind=%s\noutcome=%s\nattempt=%d/%d\nidentical_error_count=%d\ncircuit_open=%t\nerror_summary=%s\n%s",
		displayCardTitle(target.Title, target.CardID), target.CardID,
		target.CardID, turnID, attemptID, target.Kind, status,
		decision.AttemptNumber, supervisorProgressBudget, decision.SameCount,
		decision.CircuitOpen, summary, action,
	)
	_, _, _, err = enqueueSupervisorCallback(
		ctx, tx, workspaceID, target, actorSourceID,
		"attempt:"+attemptID.String(), content,
	)
	return err
}

// enqueueSupervisorCallback 解析目标主聊天后入队回调 Turn，返回实际回调 Turn、所在主聊天卡片与是否新建；
// 重复回调（幂等命中）返回已有 Turn 且 created=false。
func enqueueSupervisorCallback(
	ctx context.Context,
	tx *sqldb.Tx,
	workspaceID uuid.UUID,
	target supervisorTarget,
	actorSourceID uuid.UUID,
	idempotencySuffix, content string,
) (uuid.UUID, uuid.UUID, bool, error) {
	discussionID, err := supervisorDiscussionID(ctx, tx, workspaceID, target)
	if err != nil || discussionID == uuid.Nil || discussionID == target.CardID {
		return uuid.Nil, uuid.Nil, false, err
	}
	turnID, created, err := enqueueSupervisorTurn(
		ctx, tx, workspaceID, target, discussionID, actorSourceID, idempotencySuffix, content,
	)
	if err != nil {
		return uuid.Nil, uuid.Nil, false, err
	}
	return turnID, discussionID, created, nil
}

// enqueueSupervisorTurn 把一条系统回调 Turn 入队到已经解析好的目标 Discussion 卡片。
// 幂等键由 card_id + suffix 决定：同一轮次重复调用只命中已有 Turn，不重复入队。
func enqueueSupervisorTurn(
	ctx context.Context,
	tx *sqldb.Tx,
	workspaceID uuid.UUID,
	target supervisorTarget,
	discussionID uuid.UUID,
	actorSourceID uuid.UUID,
	idempotencySuffix, content string,
) (uuid.UUID, bool, error) {
	if discussionID == uuid.Nil || discussionID == target.CardID {
		return uuid.Nil, false, nil
	}
	if err := lockCard(ctx, tx, workspaceID, discussionID); err != nil {
		return uuid.Nil, false, err
	}
	sourceID := actorSourceID
	var err error
	if sourceID == uuid.Nil {
		sourceID, err = ensureCycleAgentSource(ctx, tx, workspaceID)
		if err != nil {
			return uuid.Nil, false, err
		}
	} else if err := ensureAgentSource(ctx, tx, workspaceID, sourceID); err != nil {
		if !errors.Is(err, domain.ErrHumanRequired) {
			return uuid.Nil, false, err
		}
		sourceID, err = ensureCycleAgentSource(ctx, tx, workspaceID)
		if err != nil {
			return uuid.Nil, false, err
		}
	}
	if err := ensureDiscussionAcceptsWork(ctx, tx, workspaceID, discussionID); err != nil {
		return uuid.Nil, false, nil
	}
	content, _ = agentdata.NormalizeText(strings.TrimSpace(content))
	key := "supervisor-callback:" + target.CardID.String() + ":" + idempotencySuffix
	requestHash := stableRequestHash(
		"supervisor_callback", workspaceID.String(), discussionID.String(),
		sourceID.String(), target.CardID.String(), content,
	)
	if existing, found, err := findTurnByIdempotency(ctx, tx, workspaceID, sourceID, key); err != nil {
		return uuid.Nil, false, err
	} else if found {
		return existing.turn.ID, false, nil
	}
	turn, err := insertTurn(ctx, tx, insertTurnParams{
		WorkspaceID:       workspaceID,
		CardID:            discussionID,
		Source:            domain.TurnSourceSystem,
		Content:           content,
		CreatedBySourceID: uuid.NullUUID{UUID: sourceID, Valid: true},
		DispatchMode:      domain.DispatchModeEnqueue,
		IdempotencyKey:    key,
		RequestHash:       requestHash,
	})
	if err != nil {
		return uuid.Nil, false, err
	}
	if err := supersedePendingToolApprovalsTx(
		ctx, tx, workspaceID, discussionID, "已有后续状态推进，旧审批已自动失效",
	); err != nil {
		return uuid.Nil, false, err
	}
	return turn.ID, true, nil
}

func supervisorDiscussionID(ctx context.Context, tx *sqldb.Tx, workspaceID uuid.UUID, target supervisorTarget) (uuid.UUID, error) {
	var sourceDiscussionID uuid.NullUUID
	err := tx.QueryRow(ctx, `
		SELECT source_discussion_id
		FROM cards
		WHERE workspace_id=$1 AND id=$2
	`, workspaceID, target.CardID).Scan(&sourceDiscussionID)
	if err != nil {
		return uuid.Nil, err
	}
	if sourceDiscussionID.Valid {
		active, err := discussionActive(ctx, tx, workspaceID, sourceDiscussionID.UUID)
		if err != nil || active {
			return sourceDiscussionID.UUID, err
		}
	}
	var mainID uuid.NullUUID
	err = tx.QueryRow(ctx, `
		SELECT main_discussion_id
		FROM projects
		WHERE workspace_id=$1 AND id=$2
	`, workspaceID, target.ProjectID).Scan(&mainID)
	if errors.Is(err, sqldb.ErrNoRows) || !mainID.Valid {
		return uuid.Nil, nil
	}
	if err != nil {
		return uuid.Nil, err
	}
	active, err := discussionActive(ctx, tx, workspaceID, mainID.UUID)
	if err != nil || !active {
		return uuid.Nil, err
	}
	return mainID.UUID, nil
}

func loadSupervisorTarget(ctx context.Context, tx *sqldb.Tx, workspaceID, cardID uuid.UUID) (supervisorTarget, error) {
	var target supervisorTarget
	err := tx.QueryRow(ctx, `
		SELECT id, project_id, kind, title
		FROM cards
		WHERE workspace_id=$1 AND id=$2
	`, workspaceID, cardID).Scan(&target.CardID, &target.ProjectID, &target.Kind, &target.Title)
	if errors.Is(err, sqldb.ErrNoRows) {
		return supervisorTarget{}, domain.ErrNotFound
	}
	return target, err
}

func discussionActive(ctx context.Context, tx *sqldb.Tx, workspaceID, cardID uuid.UUID) (bool, error) {
	var kind, state string
	err := tx.QueryRow(ctx, `
		SELECT kind, COALESCE(discussion_state, '')
		FROM cards
		WHERE workspace_id=$1 AND id=$2
	`, workspaceID, cardID).Scan(&kind, &state)
	if errors.Is(err, sqldb.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return kind == string(domain.CardKindDiscussion) && state == string(domain.DiscussionStateActive), nil
}

func displayCardTitle(title string, cardID uuid.UUID) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return "未命名卡片 " + cardID.String()
	}
	return title
}
