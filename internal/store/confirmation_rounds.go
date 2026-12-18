package store

import (
	"context"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
)

// openAppendWorkConfirmationRound 在「追加工作要求」入队时开启新的确认轮次。
// 调用方必须已经通过 lockCard 持有这张卡的行锁，并且和 Turn 入队处于同一个事务：
// 轮次变化、必要时 Review -> Working 回退、以及 Turn 落库必须一起生效或一起回滚，
// 否则旧执行和新要求会看到不同的轮次。
//
// 按卡片状态区分，不按“有没有 Turn 在跑”判断：
//   - Working：只把确认轮次 +1，不动状态。确认计数按卡片当前轮次过滤，上一轮已经记录的确认
//     因此不再计入阈值；正在执行的旧 Attempt 可以正常收尾，不会被打断。
//   - Review：退回 Working 并开启新轮，新要求在后续 Turn 里执行完再重新提验。
//   - Todo / 其他卡类：不引入状态副作用。Todo 还没开工时，第一轮由 todo -> working 自然开启，
//     这里提前换轮只会把第一轮的确认自己废掉。
func openAppendWorkConfirmationRound(
	ctx context.Context,
	tx *sqldb.Tx,
	workspaceID, cardID, actorSourceID uuid.UUID,
) error {
	var kind string
	var todoState sqldb.Text
	if err := tx.QueryRow(ctx, `
		SELECT kind, todo_state
		FROM cards
		WHERE workspace_id = $1 AND id = $2
	`, workspaceID, cardID).Scan(&kind, &todoState); err != nil {
		return err
	}

	if domain.CardKind(kind) != domain.CardKindTodo {
		return nil
	}

	switch domain.TodoState(todoState.String) {
	case domain.TodoStateWorking:
		_, err := tx.Exec(ctx, `
			UPDATE cards
			SET confirmation_round = confirmation_round + 1,
			    updated_at = now()
			WHERE workspace_id = $1 AND id = $2
		`, workspaceID, cardID)
		return err
	case domain.TodoStateReview:
		// 退回 Working 走既有状态迁移：它会自增确认轮次并写入 status_change 事件，
		// 保证“退回”这件事和轮次变化在时间线上有据可查。
		return moveTodoTx(ctx, tx, workspaceID, cardID, actorSourceID, domain.TodoStateWorking)
	default:
		return nil
	}
}

// confirmationSupersededByAppendWork 判断这条确认所属的执行轮次是否已经被更晚的追加工作要求覆盖。
// 判定只看 Turn 的入队先后：这个 Attempt 的 Turn 之后只要还有未取消的 append_work Turn，
// 最新要求就还在排队或执行，旧轮次既不能记确认，也不能把卡片推进 Review。
//
// 之所以不用“卡片上有 Turn 在跑 / 有消息排队”这类现象来判断：那会把正常的有效提验也拦掉。
// 也之所以不在这里比“卡片当前轮次”：卡片当前轮次会被别人的追加改动，比它只会让
// 早入队、晚领取的 Turn 误拿最新轮次。
//
// Attempt 关联不到这张卡上的 Turn 时返回 domain.ErrAttemptNotCurrent：调用方传入了不可信的执行身份。
func confirmationSupersededByAppendWork(
	ctx context.Context,
	tx *sqldb.Tx,
	workspaceID, cardID, attemptID uuid.UUID,
) (bool, error) {
	var attemptSequence *int64
	var superseded bool
	err := tx.QueryRow(ctx, `
		WITH attempt_turn AS (
			SELECT t.sequence
			FROM turn_attempts a
			JOIN card_turns t
			  ON t.workspace_id = a.workspace_id
			 AND t.card_id = a.card_id
			 AND t.id = a.turn_id
			WHERE a.workspace_id = $1
			  AND a.card_id = $2
			  AND a.id = $3
		)
		SELECT
			(SELECT sequence FROM attempt_turn),
			EXISTS (
				SELECT 1
				FROM attempt_turn
				JOIN card_turns later
				  ON later.workspace_id = $1
				 AND later.card_id = $2
				 AND later.sequence > attempt_turn.sequence
				 AND later.cancelled_at IS NULL
				 AND later.message_intent = 'append_work'
			)
	`, workspaceID, cardID, attemptID).Scan(&attemptSequence, &superseded)
	if err != nil {
		return false, err
	}
	if attemptSequence == nil {
		return false, domain.ErrAttemptNotCurrent
	}
	return superseded, nil
}
