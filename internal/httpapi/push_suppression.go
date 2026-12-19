package httpapi

import (
	"context"
	"strconv"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
)

// cardPushSuppressionReason 返回本次卡片更新被静默的原因；空字符串表示允许通知。
// 优先级：工具审批始终穿透；随后依次检查旧卡静音、Todo 完成通知默认偏好、监督回调静默收口。
func cardPushSuppressionReason(update cardUpdate) string {
	if update.NotificationKind == "tool_approval" {
		return ""
	}
	if update.NotificationsMuted {
		return "muted"
	}
	if update.TodoCompletionNotification && !update.TodoCompletionNotificationsEnabled {
		return "todo_completion_disabled"
	}
	if update.NotificationSuppressed {
		return "supervisor_callback"
	}
	return ""
}

// shouldSuppressCardNotification 判断本次卡片更新是否应静默推进推送快照而不发送 Web Push。
func shouldSuppressCardNotification(update cardUpdate) bool {
	return cardPushSuppressionReason(update) != ""
}

type discussionNotificationInfo struct {
	active bool
	muted  bool
}

type cardSuppressionRow struct {
	updateIdx                 int
	cardID                    uuid.UUID
	kind                      string
	todoState                 string
	confirmationRound         int64
	sourceDiscussionID        uuid.NullUUID
	mainDiscussionID          uuid.NullUUID
	eventType                 string
	messageType               string
	messageSeq                int64
	messageAttemptID          uuid.NullUUID
	pendingApprovalCount      int
	messageAttemptStatus      string
	messageTurnSource         string
	messageTurnIdempotencyKey string
	messageTurnContent        string
	fromRemoteChannel         bool
}

type cardNotificationFacts struct {
	CardID                    uuid.UUID
	Kind                      string
	TodoState                 string
	ConfirmationRound         int64
	EventType                 string
	MessageType               string
	MessageSeq                int64
	MessageAttemptID          uuid.NullUUID
	PendingApprovalCount      int
	MessageAttemptStatus      string
	MessageTurnSource         string
	MessageTurnIdempotencyKey string
	MessageTurnContent        string
	FromRemoteChannel         bool
	ReviewEventSeq            int64
	ReviewAttemptID           uuid.NullUUID
	SupervisorID              uuid.NullUUID
	SupervisorMuted           bool
	HasReviewCallback         bool
	HasFailureCallback        bool
}

// applySupervisorNotificationSuppressionBatch 基于主快照已读取的卡片与事件事实，
// 先在内存中直接判定绝大多数卡片，仅对少量处于 review 或 failed/expired 终态且有未静音活跃监督讨论的子任务做批量查询，
// 消除原先每张卡 1~2 次的 N+1 数据库往返。
func (api *API) applySupervisorNotificationSuppressionBatch(
	ctx context.Context,
	workspaceID uuid.UUID,
	updates []cardUpdate,
	discussions map[uuid.UUID]discussionNotificationInfo,
	rows []cardSuppressionRow,
) error {
	if len(rows) == 0 {
		return nil
	}

	type supervisorCandidate struct {
		row          cardSuppressionRow
		supervisorID uuid.UUID
		needsReview  bool
		needsFailure bool
		reviewKey    string
		failureKey   string
	}

	var (
		candidates          []supervisorCandidate
		reviewCardIDs       []uuid.UUID
		classificationCards = make(map[uuid.UUID]struct{})
		supervisorIDSet     = make(map[uuid.UUID]struct{})
		callbackKeySet      = make(map[string]struct{})
	)

	for _, row := range rows {
		if row.kind == string(domain.CardKindTodo) &&
			row.eventType == "message" &&
			row.messageType != "choice" &&
			row.messageSeq > 0 &&
			(row.todoState == string(domain.TodoStateReview) || row.todoState == string(domain.TodoStateDone)) {
			classificationCards[row.cardID] = struct{}{}
		}
		if row.pendingApprovalCount > 0 || row.eventType == "tool_approval" {
			continue
		}
		if row.fromRemoteChannel {
			updates[row.updateIdx].NotificationSuppressed = true
			continue
		}
		if row.messageType == "choice" {
			continue
		}

		switch row.kind {
		case string(domain.CardKindDiscussion):
			updates[row.updateIdx].NotificationSuppressed = store.IsNonCircuitSupervisorFailureCallback(
				row.messageTurnSource,
				row.messageTurnIdempotencyKey,
				row.messageTurnContent,
			)

		case string(domain.CardKindTodo), string(domain.CardKindOngoing):
			supID, ok := resolveActiveSupervisorDiscussion(row.sourceDiscussionID, row.mainDiscussionID, discussions)
			if !ok || supID == row.cardID || discussions[supID].muted {
				continue
			}
			needsReview := row.kind == string(domain.CardKindTodo) && row.todoState == string(domain.TodoStateReview)
			needsFailure := row.messageAttemptStatus == string(domain.AttemptStatusFailed) ||
				row.messageAttemptStatus == string(domain.AttemptStatusExpired)
			if !needsReview && !needsFailure {
				continue
			}

			cand := supervisorCandidate{
				row:          row,
				supervisorID: supID,
				needsReview:  needsReview,
				needsFailure: needsFailure,
			}
			supervisorIDSet[supID] = struct{}{}
			if needsReview {
				cand.reviewKey = "supervisor-callback:" + row.cardID.String() + ":review:" + row.cardID.String()
				if row.confirmationRound > 1 {
					cand.reviewKey += ":round:" + strconv.FormatInt(row.confirmationRound, 10)
				}
				callbackKeySet[cand.reviewKey] = struct{}{}
				reviewCardIDs = append(reviewCardIDs, row.cardID)
			}
			if needsFailure && row.messageAttemptID.Valid {
				cand.failureKey = "supervisor-callback:" + row.cardID.String() + ":attempt:" + row.messageAttemptID.UUID.String()
				callbackKeySet[cand.failureKey] = struct{}{}
			}
			candidates = append(candidates, cand)
		}
	}

	if len(candidates) == 0 && len(classificationCards) == 0 {
		return nil
	}

	type reviewTransition struct {
		seq       int64
		attemptID uuid.NullUUID
	}
	for id := range classificationCards {
		found := false
		for _, existing := range reviewCardIDs {
			if existing == id {
				found = true
				break
			}
		}
		if !found {
			reviewCardIDs = append(reviewCardIDs, id)
		}
	}
	reviewByCard := make(map[uuid.UUID]reviewTransition, len(reviewCardIDs))
	if len(reviewCardIDs) > 0 {
		args := []any{workspaceID}
		inPlaceholders := sqldb.AppendInPlaceholders(&args, reviewCardIDs)
		revRows, err := api.pool.Query(ctx, `
SELECT card_id, sequence, attempt_id
FROM events
WHERE workspace_id = $1
  AND card_id IN (`+inPlaceholders+`)
  AND event_type = 'status_change'
  AND content = 'working -> review'
ORDER BY card_id, sequence DESC`, args...)
		if err != nil {
			return err
		}
		for revRows.Next() {
			var (
				cardID uuid.UUID
				rt     reviewTransition
			)
			if err := revRows.Scan(&cardID, &rt.seq, &rt.attemptID); err != nil {
				revRows.Close()
				return err
			}
			if _, seen := reviewByCard[cardID]; !seen {
				reviewByCard[cardID] = rt
			}
		}
		if err := revRows.Err(); err != nil {
			revRows.Close()
			return err
		}
		revRows.Close()
	}

	type callbackPair struct {
		supervisorID uuid.UUID
		key          string
	}
	existingCallbacks := make(map[callbackPair]struct{}, len(callbackKeySet))
	if len(callbackKeySet) > 0 && len(supervisorIDSet) > 0 {
		supervisorIDs := make([]uuid.UUID, 0, len(supervisorIDSet))
		for id := range supervisorIDSet {
			supervisorIDs = append(supervisorIDs, id)
		}
		callbackKeys := make([]string, 0, len(callbackKeySet))
		for key := range callbackKeySet {
			callbackKeys = append(callbackKeys, key)
		}

		args := []any{workspaceID}
		supPlaceholders := sqldb.AppendInPlaceholders(&args, supervisorIDs)
		keyPlaceholders := sqldb.AppendInPlaceholders(&args, callbackKeys)
		cbRows, err := api.pool.Query(ctx, `
SELECT card_id, idempotency_key
FROM card_turns
WHERE workspace_id = $1
  AND card_id IN (`+supPlaceholders+`)
  AND source = 'system'
  AND cancelled_at IS NULL
  AND idempotency_key IN (`+keyPlaceholders+`)`, args...)
		if err != nil {
			return err
		}
		for cbRows.Next() {
			var pair callbackPair
			if err := cbRows.Scan(&pair.supervisorID, &pair.key); err != nil {
				cbRows.Close()
				return err
			}
			existingCallbacks[pair] = struct{}{}
		}
		if err := cbRows.Err(); err != nil {
			cbRows.Close()
			return err
		}
		cbRows.Close()
	}

	for _, cand := range candidates {
		rt := reviewByCard[cand.row.cardID]
		_, hasReview := existingCallbacks[callbackPair{supervisorID: cand.supervisorID, key: cand.reviewKey}]
		_, hasFailure := existingCallbacks[callbackPair{supervisorID: cand.supervisorID, key: cand.failureKey}]

		facts := cardNotificationFacts{
			CardID:                    cand.row.cardID,
			Kind:                      cand.row.kind,
			TodoState:                 cand.row.todoState,
			ConfirmationRound:         cand.row.confirmationRound,
			EventType:                 cand.row.eventType,
			MessageType:               cand.row.messageType,
			MessageSeq:                cand.row.messageSeq,
			MessageAttemptID:          cand.row.messageAttemptID,
			PendingApprovalCount:      cand.row.pendingApprovalCount,
			MessageAttemptStatus:      cand.row.messageAttemptStatus,
			MessageTurnSource:         cand.row.messageTurnSource,
			MessageTurnIdempotencyKey: cand.row.messageTurnIdempotencyKey,
			MessageTurnContent:        cand.row.messageTurnContent,
			FromRemoteChannel:         cand.row.fromRemoteChannel,
			ReviewEventSeq:            rt.seq,
			ReviewAttemptID:           rt.attemptID,
			SupervisorID:              uuid.NullUUID{UUID: cand.supervisorID, Valid: true},
			SupervisorMuted:           false,
			HasReviewCallback:         cand.reviewKey != "" && hasReview,
			HasFailureCallback:        cand.failureKey != "" && hasFailure,
		}
		updates[cand.row.updateIdx].NotificationSuppressed = isSupervisorNotificationSuppressed(facts)
	}

	for _, row := range rows {
		update := &updates[row.updateIdx]
		// 统一判定本次触发的分类与去重键：审批与失败/超时是紧急通知，默认保留；
		// Todo 进入待验收/完成只在开关打开时通知，其余普通消息不受影响。
		switch {
		case update.NotificationKind == "tool_approval":
			update.NotificationUrgent = true
			approvalID := update.LatestApprovalID
			if approvalID == "" {
				approvalID = update.EventSequence
			}
			update.NotificationTriggerKey = "tool-approval:" + update.ID + ":" + approvalID
		case (update.AttemptStatus == string(domain.AttemptStatusFailed) || update.AttemptStatus == string(domain.AttemptStatusExpired)) && update.LatestAttemptID != "":
			update.NotificationUrgent = true
			update.NotificationTriggerKey = "attempt-failure:" + update.ID + ":" + update.LatestAttemptID
		default:
			rt := reviewByCard[row.cardID]
			facts := cardNotificationFacts{
				CardID:           row.cardID,
				Kind:             row.kind,
				TodoState:        row.todoState,
				EventType:        row.eventType,
				MessageType:      row.messageType,
				MessageSeq:       row.messageSeq,
				MessageAttemptID: row.messageAttemptID,
				ReviewEventSeq:   rt.seq,
				ReviewAttemptID:  rt.attemptID,
			}
			if row.kind == string(domain.CardKindTodo) &&
				row.eventType == "message" &&
				row.messageType != "choice" &&
				(row.todoState == string(domain.TodoStateReview) || row.todoState == string(domain.TodoStateDone)) &&
				isReviewTransitionMessage(facts) {
				update.TodoCompletionNotification = true
				update.NotificationTriggerKey = "todo-review:" + update.ID + ":" + strconv.FormatInt(rt.seq, 10)
			} else {
				update.NotificationTriggerKey = "message:" + update.ID + ":" + update.EventSequence
			}
		}
	}
	return nil
}

func resolveActiveSupervisorDiscussion(
	sourceDiscussionID, mainDiscussionID uuid.NullUUID,
	discussions map[uuid.UUID]discussionNotificationInfo,
) (uuid.UUID, bool) {
	if sourceDiscussionID.Valid {
		if info, ok := discussions[sourceDiscussionID.UUID]; ok && info.active {
			return sourceDiscussionID.UUID, true
		}
	}
	if mainDiscussionID.Valid {
		if info, ok := discussions[mainDiscussionID.UUID]; ok && info.active {
			return mainDiscussionID.UUID, true
		}
	}
	return uuid.Nil, false
}

// isSupervisorNotificationSuppressed 执行 Web Push / 桌面通知的静默收口规则：
//  1. 存在待工具审批（tool_approval）时，任何卡片都不抑制推送，确保人工审批不会漏看；
//  2. 源自已启用远程通道入站 Turn 的回复（无论普通文本还是选择题）均已由对应 IM 通道回推，
//     不再重复弹出 Web Push（但上述 tool_approval 仍穿透）；
//  3. 非远程通道消息存在选择题（choice）时不抑制推送；
//  4. 子任务（Todo / Ongoing）进入 Review 或触发失败/超时终态回调，且活跃监督讨论未静音并已成功创建对应回调 Turn 时，
//     子任务本次终态更新静默收口（防漏兜底：无活跃监督讨论或监督讨论已静音时照常推送；进 Review 后用户再追问产生的后续回复照常推送）；
//  5. 讨论卡处理“非熔断自动自愈重试”失败回调且未发出 choice / tool_approval 时静默收口；
//     Review 完成汇总、熔断终态汇报或普通对话/定时消息照常推送。
func isSupervisorNotificationSuppressed(f cardNotificationFacts) bool {
	if f.PendingApprovalCount > 0 || f.EventType == "tool_approval" {
		return false
	}
	if f.FromRemoteChannel {
		return true
	}
	if f.MessageType == "choice" {
		return false
	}

	switch f.Kind {
	case string(domain.CardKindTodo), string(domain.CardKindOngoing):
		if !f.SupervisorID.Valid || f.SupervisorID.UUID == f.CardID || f.SupervisorMuted {
			return false
		}
		if f.Kind == string(domain.CardKindTodo) &&
			f.TodoState == string(domain.TodoStateReview) &&
			f.HasReviewCallback &&
			isReviewTransitionMessage(f) {
			return true
		}
		if (f.MessageAttemptStatus == string(domain.AttemptStatusFailed) ||
			f.MessageAttemptStatus == string(domain.AttemptStatusExpired)) &&
			f.HasFailureCallback {
			return true
		}
		return false

	case string(domain.CardKindDiscussion):
		return store.IsNonCircuitSupervisorFailureCallback(
			f.MessageTurnSource,
			f.MessageTurnIdempotencyKey,
			f.MessageTurnContent,
		)

	default:
		return false
	}
}

func isReviewTransitionMessage(f cardNotificationFacts) bool {
	if f.ReviewEventSeq <= 0 {
		return false
	}
	// 先发最终答复再确认进 Review：消息序号不晚于 working -> review 状态事件。
	if f.MessageSeq <= f.ReviewEventSeq {
		return true
	}
	// 先确认进 Review 再在同一运行 Attempt 内发总结气泡：按 attempt_id 精确绑定，不受时间戳精度影响。
	if f.ReviewAttemptID.Valid && f.MessageAttemptID.Valid && f.ReviewAttemptID.UUID == f.MessageAttemptID.UUID {
		return true
	}
	return false
}
