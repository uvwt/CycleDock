package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/agentdata"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
)

// 回执后跟进（follow-up）只解决一件事：主聊天收到子任务 Review 回调后，
// 如果核对完没有安排后续（例如合入、等 CI、等用户决定），系统不能指望主聊天「记得」，
// 而是自动登记一条持久事项并在到期时把主聊天叫回来核查。
//
// 这里刻意不引入 Git 专用字段，也不复制卡片 Review/Done 状态机：
// 跟进项只记录「是否已交代后续、下一次何时核查、声明是否被核实」。
const (
	followupStatusOpen         = "open"
	followupStatusWaiting      = "waiting"
	followupStatusAwaitingUser = "awaiting_user"
	followupStatusSettled      = "settled"
	followupStatusSuperseded   = "superseded"

	followupDeclSettled    = "settled"
	followupDeclWaiting    = "waiting"
	followupDeclInProgress = "in_progress"
	followupDeclNeedsUser  = "needs_user"

	// followupDefaultCheckDelay 是回合正常结束但没交代后续后的首次核查宽限；
	// 每次自动跟催按次数线性放大，避免紧循环打扰。
	followupDefaultCheckDelay = 5 * time.Minute
	followupMaxChecks         = 3
	maxFollowupEvidenceItems  = 8
)

const followupColumns = `id, workspace_id, project_id, supervisor_card_id, source_card_id,
	confirmation_round, source_turn_id, status, declared_state, next_step, owner,
	waiting_for, note, watcher_id, next_check_at, check_count, last_check_at,
	resolved_attempt_id, resolved_at, created_at, updated_at`

// ReplyFollowup 是 reply_message 的可选结构化后续交代。
// 普通跟进回复不带这个字段不算完结；只有回合正常结算时才会被采纳。
type ReplyFollowup struct {
	State             string             `json:"state"`
	SourceCardID      string             `json:"source_card_id,omitempty"`
	NextStep          string             `json:"next_step,omitempty"`
	Owner             string             `json:"owner,omitempty"`
	WaitingFor        string             `json:"waiting_for,omitempty"`
	CheckAfterMinutes int                `json:"check_after_minutes,omitempty"`
	Evidence          []FollowupEvidence `json:"evidence,omitempty"`
}

// FollowupEvidence 描述结案依据。只有系统有真实核实能力的 kind（card_state / event）才能自动销账，
// 模型只填一句「已合入」这类无核实能力的证据一律算未核实。
type FollowupEvidence struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
	Note string `json:"note,omitempty"`
}

// CardFollowup 是持久化的跟进事项，绑定「主聊天 + 子任务 + 确认轮次」。
type CardFollowup struct {
	ID                uuid.UUID
	WorkspaceID       uuid.UUID
	ProjectID         uuid.UUID
	SupervisorCardID  uuid.UUID
	SourceCardID      uuid.UUID
	ConfirmationRound int64
	SourceTurnID      uuid.UUID
	Status            string
	DeclaredState     string
	NextStep          string
	Owner             string
	WaitingFor        string
	Note              string
	WatcherID         uuid.NullUUID
	NextCheckAt       *time.Time
	CheckCount        int
	LastCheckAt       *time.Time
	ResolvedAttemptID uuid.NullUUID
	ResolvedAt        *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

func scanCardFollowup(row scannableRow) (CardFollowup, error) {
	var item CardFollowup
	var nextCheckAt, lastCheckAt, resolvedAt *time.Time
	err := row.Scan(
		&item.ID, &item.WorkspaceID, &item.ProjectID, &item.SupervisorCardID, &item.SourceCardID,
		&item.ConfirmationRound, &item.SourceTurnID, &item.Status, &item.DeclaredState,
		&item.NextStep, &item.Owner, &item.WaitingFor, &item.Note, &item.WatcherID,
		&nextCheckAt, &item.CheckCount, &lastCheckAt, &item.ResolvedAttemptID, &resolvedAt,
		&item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		return CardFollowup{}, err
	}
	item.NextCheckAt = utcTimePtr(nextCheckAt)
	item.LastCheckAt = utcTimePtr(lastCheckAt)
	item.ResolvedAt = utcTimePtr(resolvedAt)
	item.CreatedAt = item.CreatedAt.UTC()
	item.UpdatedAt = item.UpdatedAt.UTC()
	return item, nil
}

func utcTimePtr(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	utc := value.UTC()
	return &utc
}

// normalizeAndValidate 清理并校验 followup 字段。文案长度和枚举都在这里拦住，
// 这样模型拿到的是可修正的参数错误，而不是悄悄落一条坏记录。
func (f *ReplyFollowup) normalizeAndValidate() error {
	if f == nil {
		return nil
	}
	f.State, _ = agentdata.NormalizeText(strings.ToLower(strings.TrimSpace(f.State)))
	f.SourceCardID, _ = agentdata.NormalizeText(strings.TrimSpace(f.SourceCardID))
	f.NextStep, _ = agentdata.NormalizeText(strings.TrimSpace(f.NextStep))
	f.Owner, _ = agentdata.NormalizeText(strings.TrimSpace(f.Owner))
	f.WaitingFor, _ = agentdata.NormalizeText(strings.TrimSpace(f.WaitingFor))
	switch f.State {
	case followupDeclSettled, followupDeclWaiting, followupDeclInProgress, followupDeclNeedsUser:
	default:
		return fmt.Errorf("%w: followup.state must be one of settled, waiting, in_progress, needs_user", domain.ErrConflict)
	}
	if f.SourceCardID != "" {
		if _, err := uuid.Parse(f.SourceCardID); err != nil {
			return fmt.Errorf("%w: followup.source_card_id must be a card UUID", domain.ErrConflict)
		}
	}
	if len(f.NextStep) > 500 || len(f.Owner) > 100 || len(f.WaitingFor) > 300 {
		return fmt.Errorf("%w: followup text exceeds size limit", domain.ErrConflict)
	}
	if f.CheckAfterMinutes < 0 || f.CheckAfterMinutes > 30*24*60 {
		return fmt.Errorf("%w: followup.check_after_minutes must be between 1 and 43200", domain.ErrConflict)
	}
	switch f.State {
	case followupDeclWaiting:
		if f.WaitingFor == "" {
			return fmt.Errorf("%w: followup.waiting_for is required when state=waiting", domain.ErrConflict)
		}
	case followupDeclInProgress, followupDeclNeedsUser:
		if f.NextStep == "" {
			return fmt.Errorf("%w: followup.next_step is required when state=%s", domain.ErrConflict, f.State)
		}
	}
	if len(f.Evidence) > maxFollowupEvidenceItems {
		return fmt.Errorf("%w: followup.evidence allows at most %d items", domain.ErrConflict, maxFollowupEvidenceItems)
	}
	for i := range f.Evidence {
		f.Evidence[i].Kind, _ = agentdata.NormalizeText(strings.ToLower(strings.TrimSpace(f.Evidence[i].Kind)))
		f.Evidence[i].Ref, _ = agentdata.NormalizeText(strings.TrimSpace(f.Evidence[i].Ref))
		f.Evidence[i].Note, _ = agentdata.NormalizeText(strings.TrimSpace(f.Evidence[i].Note))
		if f.Evidence[i].Kind == "" || f.Evidence[i].Ref == "" {
			return fmt.Errorf("%w: followup.evidence items require kind and ref", domain.ErrConflict)
		}
		if len(f.Evidence[i].Kind) > 40 || len(f.Evidence[i].Ref) > 300 || len(f.Evidence[i].Note) > 300 {
			return fmt.Errorf("%w: followup.evidence item exceeds size limit", domain.ErrConflict)
		}
	}
	return nil
}

// openReviewFollowupTx 在 Review 回调 Turn 入队时登记跟进项。
// 同一子任务的新一轮确认（confirmation_round 更大）会取代仍未结束的旧跟进，
// 这样返工后旧回合的完成记录不会销掉新一轮。
func openReviewFollowupTx(
	ctx context.Context,
	tx *sqldb.Tx,
	workspaceID uuid.UUID,
	target supervisorTarget,
	supervisorCardID, turnID uuid.UUID,
	confirmationRound int64,
	now time.Time,
) error {
	now = now.UTC()
	if _, err := tx.Exec(ctx, `
		UPDATE card_followups
		SET status='superseded', next_check_at=NULL, resolved_at=$4, updated_at=$4,
		    note='已被新一轮 Review 回调取代'
		WHERE workspace_id=$1 AND source_card_id=$2
		  AND status IN ('open','waiting') AND confirmation_round < $3
	`, workspaceID, target.CardID, confirmationRound, now); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO card_followups (
			id, workspace_id, project_id, supervisor_card_id, source_card_id,
			confirmation_round, source_turn_id, status, next_check_at, created_at, updated_at
		)
		VALUES ($1,$2,$3,$4,$5,$6,$7,'open',$8,$9,$9)
		ON CONFLICT (workspace_id, supervisor_card_id, source_card_id, confirmation_round) DO NOTHING
	`, uuid.New(), workspaceID, target.ProjectID, supervisorCardID, target.CardID,
		confirmationRound, turnID, now.Add(followupDefaultCheckDelay), now)
	return err
}

// settleCardFollowupsOnAttemptCompletedTx 只在 Attempt 正常结束时评估本回合的后续交代。
// 失败、取消、接管中的 Attempt 都不经过这里，所以先发的一句、失败前的半句话、
// 以及上一轮的旧回复都不会被当成结案依据。
func settleCardFollowupsOnAttemptCompletedTx(
	ctx context.Context,
	tx *sqldb.Tx,
	workspaceID, cardID, attemptID uuid.UUID,
	now time.Time,
) error {
	now = now.UTC()
	var startedAt time.Time
	err := tx.QueryRow(ctx, `
		SELECT COALESCE(started_at, created_at)
		FROM turn_attempts
		WHERE workspace_id=$1 AND card_id=$2 AND id=$3
	`, workspaceID, cardID, attemptID).Scan(&startedAt)
	if errors.Is(err, sqldb.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	rows, err := tx.Query(ctx, `
		SELECT `+followupColumns+`
		FROM card_followups
		WHERE workspace_id=$1 AND supervisor_card_id=$2
		  AND status IN ('open','waiting') AND created_at <= $3
		ORDER BY created_at ASC, id ASC
		FOR UPDATE
	`, workspaceID, cardID, startedAt)
	if err != nil {
		return err
	}
	var followups []CardFollowup
	for rows.Next() {
		item, err := scanCardFollowup(rows)
		if err != nil {
			rows.Close()
			return err
		}
		followups = append(followups, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(followups) == 0 {
		return nil
	}

	declaration, eventID, found, err := latestAttemptFollowupDeclarationTx(ctx, tx, workspaceID, cardID, attemptID)
	if err != nil {
		return err
	}

	// 表态归属：带 source_card_id 时只认对应子任务；不带时只有当前唯一一项待跟随时才敢采纳，
	// 多条并存又没指明对象就视为没有有效交代，避免张冠李戴。
	targetIndex := -1
	if found {
		if declaration.SourceCardID != "" {
			for i, item := range followups {
				if item.SourceCardID.String() == declaration.SourceCardID {
					targetIndex = i
					break
				}
			}
		} else if len(followups) == 1 {
			targetIndex = 0
		}
	}

	for i, item := range followups {
		if found && i == targetIndex {
			if err := applyFollowupDeclarationTx(ctx, tx, item, *declaration, eventID, attemptID, startedAt, now); err != nil {
				return err
			}
			continue
		}
		if err := rescheduleFollowupAfterReplyTx(ctx, tx, item, now); err != nil {
			return err
		}
	}
	return nil
}

// latestAttemptFollowupDeclarationTx 取本回合最后一条带 followup 字段的用户可见气泡。
// 多气泡时以最后一条为准；气泡被拆开或中途失败时上面的调用方根本不会执行到这里。
func latestAttemptFollowupDeclarationTx(
	ctx context.Context,
	tx *sqldb.Tx,
	workspaceID, cardID, attemptID uuid.UUID,
) (*ReplyFollowup, uuid.UUID, bool, error) {
	rows, err := tx.Query(ctx, `
		SELECT id, COALESCE(message, '{}'::jsonb)
		FROM events
		WHERE workspace_id=$1 AND card_id=$2 AND attempt_id=$3 AND event_type='message'
		ORDER BY sequence DESC
	`, workspaceID, cardID, attemptID)
	if err != nil {
		return nil, uuid.Nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var eventID uuid.UUID
		var raw []byte
		if err := rows.Scan(&eventID, &raw); err != nil {
			return nil, uuid.Nil, false, err
		}
		if len(raw) == 0 {
			continue
		}
		var payload replyPayload
		if err := json.Unmarshal(raw, &payload); err != nil {
			continue
		}
		if payload.Followup != nil {
			return payload.Followup, eventID, true, nil
		}
	}
	return nil, uuid.Nil, false, rows.Err()
}

// rescheduleFollowupAfterReplyTx 处理「本回合完成了但没有可采纳的交代」：
// 待跟催项重新起算宽限；等待中项若绑定的 watcher 仍在等，就把核查点对齐到它的超时。
func rescheduleFollowupAfterReplyTx(ctx context.Context, tx *sqldb.Tx, item CardFollowup, now time.Time) error {
	switch item.Status {
	case followupStatusOpen:
		return updateFollowupScheduleTx(ctx, tx, item.WorkspaceID, item.ID, now.Add(followupDefaultCheckDelay), now)
	case followupStatusWaiting:
		watcherStillArmed, expiresAt, err := followupWatcherStateTx(ctx, tx, item)
		if err != nil {
			return err
		}
		nextCheck := now.Add(followupDefaultCheckDelay)
		if watcherStillArmed && expiresAt.After(now) {
			nextCheck = expiresAt
		}
		return updateFollowupScheduleTx(ctx, tx, item.WorkspaceID, item.ID, nextCheck, now)
	}
	return nil
}

func updateFollowupScheduleTx(ctx context.Context, tx *sqldb.Tx, workspaceID, followupID uuid.UUID, nextCheckAt, now time.Time) error {
	_, err := tx.Exec(ctx, `
		UPDATE card_followups
		SET next_check_at=$3, updated_at=$4
		WHERE workspace_id=$1 AND id=$2
	`, workspaceID, followupID, nextCheckAt.UTC(), now.UTC())
	return err
}

func followupWatcherStateTx(ctx context.Context, tx *sqldb.Tx, item CardFollowup) (bool, time.Time, error) {
	if !item.WatcherID.Valid {
		return false, time.Time{}, nil
	}
	var status string
	var expiresAt time.Time
	err := tx.QueryRow(ctx, `
		SELECT status, expires_at FROM card_watchers
		WHERE workspace_id=$1 AND card_id=$2 AND id=$3
	`, item.WorkspaceID, item.SupervisorCardID, item.WatcherID.UUID).Scan(&status, &expiresAt)
	if errors.Is(err, sqldb.ErrNoRows) {
		return false, time.Time{}, nil
	}
	if err != nil {
		return false, time.Time{}, err
	}
	return status == string(domain.WatcherStatusArmed), expiresAt.UTC(), nil
}

type followupUpdate struct {
	status            string
	declaredState     string
	nextStep          string
	owner             string
	waitingFor        string
	note              string
	watcherID         uuid.NullUUID
	nextCheckAt       *time.Time
	resolvedAttemptID uuid.NullUUID
	resolvedAt        *time.Time
}

func saveFollowupUpdateTx(ctx context.Context, tx *sqldb.Tx, item CardFollowup, update followupUpdate, now time.Time) error {
	var nextCheckAt, resolvedAt any
	if update.nextCheckAt != nil {
		nextCheckAt = update.nextCheckAt.UTC()
	}
	if update.resolvedAt != nil {
		resolvedAt = update.resolvedAt.UTC()
	}
	_, err := tx.Exec(ctx, `
		UPDATE card_followups
		SET status=$3, declared_state=$4, next_step=$5, owner=$6, waiting_for=$7,
		    note=$8, watcher_id=$9, next_check_at=$10, resolved_attempt_id=$11,
		    resolved_at=$12, updated_at=$13
		WHERE workspace_id=$1 AND id=$2
	`, item.WorkspaceID, item.ID, update.status, update.declaredState,
		update.nextStep, update.owner, update.waitingFor, update.note,
		nullUUIDValue(update.watcherID), nextCheckAt, nullUUIDValue(update.resolvedAttemptID),
		resolvedAt, now.UTC())
	return err
}

// applyFollowupDeclarationTx 按模型交代推进跟进项状态。
// 结案必须通过证据核实；核不实的结案不自动销账，而是转人工确认并叫主聊天用自然语言说明一次。
func applyFollowupDeclarationTx(
	ctx context.Context,
	tx *sqldb.Tx,
	item CardFollowup,
	declaration ReplyFollowup,
	eventID, attemptID uuid.UUID,
	attemptStartedAt, now time.Time,
) error {
	update := followupUpdate{
		declaredState: declaration.State,
		nextStep:      declaration.NextStep,
		owner:         declaration.Owner,
		waitingFor:    declaration.WaitingFor,
	}
	checkAfter := time.Duration(declaration.CheckAfterMinutes) * time.Minute
	switch declaration.State {
	case followupDeclSettled:
		verified, note, err := verifyFollowupEvidenceTx(ctx, tx, item, declaration.Evidence, eventID)
		if err != nil {
			return err
		}
		update.note = note
		if verified {
			update.status = followupStatusSettled
			update.resolvedAttemptID = uuid.NullUUID{UUID: attemptID, Valid: true}
			update.resolvedAt = &now
			if err := saveFollowupUpdateTx(ctx, tx, item, update, now); err != nil {
				return err
			}
			return nil
		}
		// 完成声明缺少可核实证据：不自动销账，转人工确认，并只提示用户一次。
		update.status = followupStatusAwaitingUser
		if err := saveFollowupUpdateTx(ctx, tx, item, update, now); err != nil {
			return err
		}
		return enqueueFollowupNoticeTx(ctx, tx, item, "结案声明未能核实："+note, now)

	case followupDeclWaiting:
		watcherID, expiresAt, err := latestArmedFollowupWatcherTx(ctx, tx, item, attemptID)
		if err != nil {
			return err
		}
		switch {
		case watcherID.Valid && checkAfter > 0:
			nextCheck := now.Add(checkAfter)
			if expiresAt.Before(nextCheck) {
				nextCheck = expiresAt
			}
			update.watcherID = watcherID
			update.nextCheckAt = &nextCheck
			update.status = followupStatusWaiting
		case watcherID.Valid:
			nextCheck := expiresAt
			update.watcherID = watcherID
			update.nextCheckAt = &nextCheck
			update.status = followupStatusWaiting
		case checkAfter > 0:
			// 没有事件监视，按模型给的复查时间做延迟自唤醒；到点由维护循环叫回主聊天核查。
			nextCheck := now.Add(checkAfter)
			update.nextCheckAt = &nextCheck
			update.status = followupStatusWaiting
		default:
			// 既没有 watch_event 也没有复查时间，等于没有真正安排等待，按未交代继续跟催。
			nextCheck := now.Add(followupDefaultCheckDelay)
			update.nextCheckAt = &nextCheck
			update.status = followupStatusOpen
			update.note = "等待声明缺少 watch_event 或复查时间，按待跟催处理"
		}
		return saveFollowupUpdateTx(ctx, tx, item, update, now)

	case followupDeclInProgress:
		delay := followupDefaultCheckDelay
		if checkAfter > 0 {
			delay = checkAfter
		}
		nextCheck := now.Add(delay)
		update.status = followupStatusOpen
		update.nextCheckAt = &nextCheck
		return saveFollowupUpdateTx(ctx, tx, item, update, now)

	case followupDeclNeedsUser:
		// 模型已经在用户可见回复里说明了要用户决定的事，系统只保留记录、不再自动打扰。
		update.status = followupStatusAwaitingUser
		if declaration.NextStep != "" {
			update.note = declaration.NextStep
		}
		return saveFollowupUpdateTx(ctx, tx, item, update, now)
	}
	return nil
}

// latestArmedFollowupWatcherTx 找到本回合登记、仍然 armed 的等待项。
// 按「登记它的 Attempt 属于本回合」归属，同回合重试复用的 watcher 也会算数；
// 旧回合留下的等待不会被新一轮误用。不用原始时间文本比较，
// 因为 SQLite 里数据库默认写入的毫秒时间与 Go 写入的纳秒时间字符串序不可靠。
func latestArmedFollowupWatcherTx(ctx context.Context, tx *sqldb.Tx, item CardFollowup, attemptID uuid.UUID) (uuid.NullUUID, time.Time, error) {
	var turnID uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT turn_id FROM turn_attempts
		WHERE workspace_id=$1 AND card_id=$2 AND id=$3
	`, item.WorkspaceID, item.SupervisorCardID, attemptID).Scan(&turnID)
	if errors.Is(err, sqldb.ErrNoRows) {
		return uuid.NullUUID{}, time.Time{}, nil
	}
	if err != nil {
		return uuid.NullUUID{}, time.Time{}, err
	}
	var watcherID uuid.UUID
	var expiresAt time.Time
	err = tx.QueryRow(ctx, `
		SELECT w.id, w.expires_at
		FROM card_watchers w
		JOIN turn_attempts a
		  ON a.workspace_id=w.workspace_id AND a.card_id=w.card_id AND a.id=w.created_by_attempt_id
		WHERE w.workspace_id=$1 AND w.card_id=$2 AND w.status='armed'
		  AND a.turn_id=$3
		ORDER BY w.created_at DESC
		LIMIT 1
	`, item.WorkspaceID, item.SupervisorCardID, turnID).Scan(&watcherID, &expiresAt)
	if errors.Is(err, sqldb.ErrNoRows) {
		return uuid.NullUUID{}, time.Time{}, nil
	}
	if err != nil {
		return uuid.NullUUID{}, time.Time{}, err
	}
	return uuid.NullUUID{UUID: watcherID, Valid: true}, expiresAt.UTC(), nil
}

// verifyFollowupEvidenceTx 逐条核实结案证据。
// 只有真实具备核实能力的 kind 才放行；模型自填「已合入」之类文本属于未核实。
func verifyFollowupEvidenceTx(
	ctx context.Context,
	tx *sqldb.Tx,
	item CardFollowup,
	evidence []FollowupEvidence,
	_ uuid.UUID,
) (bool, string, error) {
	if len(evidence) == 0 {
		return false, "结案声明没有提供可核实证据，无法自动销账，已转人工确认。", nil
	}
	notes := make([]string, 0, len(evidence))
	for _, entry := range evidence {
		ok, note, err := verifyFollowupEvidenceItemTx(ctx, tx, item, entry)
		if err != nil {
			return false, "", err
		}
		if !ok {
			return false, note, nil
		}
		notes = append(notes, note)
	}
	return true, "已核实：" + strings.Join(notes, "；"), nil
}

func verifyFollowupEvidenceItemTx(
	ctx context.Context,
	tx *sqldb.Tx,
	item CardFollowup,
	entry FollowupEvidence,
) (bool, string, error) {
	switch entry.Kind {
	case "card_state":
		// ref 形如 "<card_id>:<todo_state>"，只能核实同一工作区内卡片的当前状态。
		cardIDText, wantState, found := strings.Cut(entry.Ref, ":")
		cardID, err := uuid.Parse(strings.TrimSpace(cardIDText))
		if !found || err != nil || strings.TrimSpace(wantState) == "" {
			return false, fmt.Sprintf("证据 card_state 格式无效（应为 <card_id>:<todo_state>）：%s", entry.Ref), nil
		}
		wantState = strings.TrimSpace(wantState)
		var todoState string
		err = tx.QueryRow(ctx, `
			SELECT COALESCE(todo_state, '') FROM cards WHERE workspace_id=$1 AND id=$2
		`, item.WorkspaceID, cardID).Scan(&todoState)
		if errors.Is(err, sqldb.ErrNoRows) {
			return false, fmt.Sprintf("证据指向的卡片不在当前工作区：%s", cardID.String()), nil
		}
		if err != nil {
			return false, "", err
		}
		if todoState != wantState {
			return false, fmt.Sprintf("证据与现场不符：卡片 %s 当前状态是 %q，不是 %q", cardID.String(), todoState, wantState), nil
		}
		return true, fmt.Sprintf("卡片 %s 状态为 %s", cardID.String(), todoState), nil

	case "event":
		eventID, err := uuid.Parse(entry.Ref)
		if err != nil {
			return false, fmt.Sprintf("证据 event 引用不是合法事件 ID：%s", entry.Ref), nil
		}
		var cardID uuid.UUID
		var eventType string
		var createdAt time.Time
		err = tx.QueryRow(ctx, `
			SELECT card_id, event_type, created_at FROM events
			WHERE workspace_id=$1 AND id=$2
		`, item.WorkspaceID, eventID).Scan(&cardID, &eventType, &createdAt)
		if errors.Is(err, sqldb.ErrNoRows) {
			return false, fmt.Sprintf("证据引用的事件不在当前工作区：%s", eventID.String()), nil
		}
		if err != nil {
			return false, "", err
		}
		if cardID != item.SourceCardID && cardID != item.SupervisorCardID {
			return false, fmt.Sprintf("证据引用的事件不属于本次跟进的对象卡片：%s", eventID.String()), nil
		}
		if createdAt.Before(item.CreatedAt) {
			return false, fmt.Sprintf("证据引用的事件早于本次跟进登记时间，不能用来结案：%s", eventID.String()), nil
		}
		return true, fmt.Sprintf("事件 %s（%s）存在于对象卡片", eventID.String(), eventType), nil

	default:
		// 没有对应核实能力的依据（例如模型直接写「已合入」）不算证据。
		return false, fmt.Sprintf("证据类型 %q 没有对应的核实能力，不能自动销账，已转人工确认。", entry.Kind), nil
	}
}

// ProcessDueCardFollowups 处理到期的跟进项：到期核查并自动跟催、等待超时兜底，
// 以及需要用户确认时的一次性自然语言提示。返回处理条数。
func (s *Store) ProcessDueCardFollowups(ctx context.Context, workspaceID uuid.UUID, now time.Time, limit int) (int, error) {
	now = now.UTC()
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	processed := 0
	for processed < limit {
		handled, err := s.processOneDueCardFollowup(ctx, workspaceID, now)
		if err != nil {
			return processed, err
		}
		if !handled {
			return processed, nil
		}
		processed++
	}
	return processed, nil
}

func (s *Store) processOneDueCardFollowup(ctx context.Context, workspaceID uuid.UUID, now time.Time) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)

	row := tx.QueryRow(ctx, `
		SELECT `+followupColumns+`
		FROM card_followups
		WHERE workspace_id=$1 AND status IN ('open','waiting')
		  AND next_check_at IS NOT NULL AND next_check_at <= $2
		ORDER BY next_check_at ASC, id ASC
		LIMIT 1
		FOR UPDATE SKIP LOCKED
	`, workspaceID, now)
	item, err := scanCardFollowup(row)
	if errors.Is(err, sqldb.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := lockCard(ctx, tx, workspaceID, item.SupervisorCardID); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			if err := markFollowupClosedTx(ctx, tx, item, followupStatusSuperseded, "主聊天卡片已不存在", now); err != nil {
				return false, err
			}
			return true, tx.Commit(ctx)
		}
		return false, err
	}
	active, err := discussionActive(ctx, tx, workspaceID, item.SupervisorCardID)
	if err != nil {
		return false, err
	}
	if !active {
		if err := markFollowupClosedTx(ctx, tx, item, followupStatusAwaitingUser, "主聊天已不活跃，停止自动跟催", now); err != nil {
			return false, err
		}
		return true, tx.Commit(ctx)
	}

	// 等待中的 watcher 还没到期就不提前打扰，只把核查点对齐到它的超时。
	if item.Status == followupStatusWaiting {
		armed, expiresAt, err := followupWatcherStateTx(ctx, tx, item)
		if err != nil {
			return false, err
		}
		if armed && expiresAt.After(now) {
			if err := updateFollowupScheduleTx(ctx, tx, workspaceID, item.ID, expiresAt, now); err != nil {
				return false, err
			}
			return true, tx.Commit(ctx)
		}
	}

	count := item.CheckCount + 1
	if count > followupMaxChecks {
		// 多次跟催仍未交代后续：停止自动打扰，转人工确认并提示用户一次。
		update := followupUpdate{
			status:        followupStatusAwaitingUser,
			declaredState: item.DeclaredState,
			nextStep:      item.NextStep,
			owner:         item.Owner,
			waitingFor:    item.WaitingFor,
			note:          "多次跟催仍未交代后续，转人工确认",
		}
		if err := saveFollowupUpdateTx(ctx, tx, item, update, now); err != nil {
			return false, err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE card_followups SET check_count=$3, last_check_at=$4
			WHERE workspace_id=$1 AND id=$2
		`, workspaceID, item.ID, count, now); err != nil {
			return false, err
		}
		if err := enqueueFollowupNoticeTx(ctx, tx, item, "连续跟催后仍未得到可核实的后续交代", now); err != nil {
			return false, err
		}
		return true, tx.Commit(ctx)
	}

	sourceID, err := ensureCycleAgentSource(ctx, tx, workspaceID)
	if err != nil {
		return false, err
	}
	content := fmt.Sprintf(`[后续跟进核查] 你之前收到子任务回执（card_id=%s），系统登记了一项需要跟进的后续，至今仍没有可核实的交代。
followup_id=%s
round=%d
已自动跟催 %d/%d 次；已交代内容：waiting_for=%s；next_step=%s；note=%s
请先核实实际进展，再用自然的中文在主聊天向用户说明现状，并在最终 reply_message 里带上可选 followup 字段交代：state=settled（已完结，必须提供可核实证据 evidence）、state=waiting（等待外部结果，waiting_for 必填，同时用 cycledock_watch_event 登记事件与超时，或用 check_after_minutes 指定复查时间）、state=in_progress（稍后继续处理，next_step 必填）或 state=needs_user（需要用户决定，next_step 必填）。`,
		item.SourceCardID, item.ID, item.ConfirmationRound, count, followupMaxChecks,
		item.WaitingFor, item.NextStep, item.Note)
	key := fmt.Sprintf("card-followup:%s:check:%d", item.ID, count)
	if err := enqueueFollowupTurnTx(ctx, tx, item, sourceID, key, content, now); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE card_followups
		SET check_count=$3, last_check_at=$4, next_check_at=$5, updated_at=$4
		WHERE workspace_id=$1 AND id=$2
	`, workspaceID, item.ID, count, now, now.Add(followupDefaultCheckDelay*time.Duration(count+1))); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func markFollowupClosedTx(ctx context.Context, tx *sqldb.Tx, item CardFollowup, status, note string, now time.Time) error {
	update := followupUpdate{
		status:        status,
		declaredState: item.DeclaredState,
		nextStep:      item.NextStep,
		owner:         item.Owner,
		waitingFor:    item.WaitingFor,
		note:          note,
		resolvedAt:    &now,
	}
	return saveFollowupUpdateTx(ctx, tx, item, update, now)
}

// enqueueFollowupNoticeTx 在系统判定「需要用户确认」时，叫主聊天用自然的一句话提示用户一次。
// 用户可见文案由主聊天产出，这里只写内部任务说明，不把结构化字段直接抛给用户。
func enqueueFollowupNoticeTx(ctx context.Context, tx *sqldb.Tx, item CardFollowup, reason string, now time.Time) error {
	sourceID, err := ensureCycleAgentSource(ctx, tx, item.WorkspaceID)
	if err != nil {
		return err
	}
	content := fmt.Sprintf(`[后续跟进待人工确认] 子任务回执（card_id=%s）的跟进项需要用户确认，系统不会自动销账。
followup_id=%s
round=%d
原因：%s
已交代内容：waiting_for=%s；next_step=%s；note=%s
请用自然的一句中文向用户说明现在卡在哪一步、需要用户确认什么，然后结束本轮。不要展示内部字段，也不要重复提醒用户。`,
		item.SourceCardID, item.ID, item.ConfirmationRound, reason,
		item.WaitingFor, item.NextStep, item.Note)
	key := fmt.Sprintf("card-followup:%s:notice", item.ID)
	return enqueueFollowupTurnTx(ctx, tx, item, sourceID, key, content, now)
}

func enqueueFollowupTurnTx(
	ctx context.Context,
	tx *sqldb.Tx,
	item CardFollowup,
	sourceID uuid.UUID,
	idempotencyKey, content string,
	now time.Time,
) error {
	content, _ = agentdata.NormalizeText(strings.TrimSpace(content))
	requestHash := stableRequestHash(
		"card_followup", item.WorkspaceID.String(), item.SupervisorCardID.String(),
		sourceID.String(), idempotencyKey, content,
	)
	if _, found, err := findTurnByIdempotency(ctx, tx, item.WorkspaceID, sourceID, idempotencyKey); err != nil || found {
		return err
	}
	if _, err := insertTurn(ctx, tx, insertTurnParams{
		WorkspaceID:       item.WorkspaceID,
		CardID:            item.SupervisorCardID,
		Source:            domain.TurnSourceSystem,
		Content:           content,
		CreatedBySourceID: uuid.NullUUID{UUID: sourceID, Valid: true},
		DispatchMode:      domain.DispatchModeEnqueue,
		IdempotencyKey:    idempotencyKey,
		RequestHash:       requestHash,
	}); err != nil {
		return err
	}
	return supersedePendingToolApprovalsTx(ctx, tx, item.WorkspaceID, item.SupervisorCardID,
		"已有后续跟进推进，旧审批已自动失效")
}

// ListCardFollowups 返回某个子任务在当前工作区内的全部跟进项（按确认轮次升序），
// 供验收与界面查看使用；跨工作区查询永远查不到。
func (s *Store) ListCardFollowups(ctx context.Context, workspaceID, sourceCardID uuid.UUID) ([]CardFollowup, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+followupColumns+`
		FROM card_followups
		WHERE workspace_id=$1 AND source_card_id=$2
		ORDER BY confirmation_round ASC, created_at ASC
	`, workspaceID, sourceCardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CardFollowup, 0)
	for rows.Next() {
		item, err := scanCardFollowup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
