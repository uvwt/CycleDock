package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
)

const (
	// DefaultStalledTodoQuietPeriod 是轮次结束后默认静置多久才判定「停住」。
	// 用户随时可能回来继续聊，缓冲期内不判定，避免把正在进行的讨论误报成停住。
	DefaultStalledTodoQuietPeriod = 15 * time.Minute
	// DefaultStalledTodoNotifyMaxAge 限制只提醒近期结束的轮次，
	// 避免功能首次上线时把历史遗留的旧卡片一次性刷给主聊天。
	DefaultStalledTodoNotifyMaxAge = 24 * time.Hour
	stalledTodoExcerptRunes        = 200
)

// StalledTodoNotifyConfig 是「进行中但已停住」扫描的运行参数。
type StalledTodoNotifyConfig struct {
	// QuietPeriod 为轮次结束后的静置时长；<=0 时使用 DefaultStalledTodoQuietPeriod。
	QuietPeriod time.Duration
	// NotifyMaxAge 为可提醒轮次的最大年龄；<=0 时使用 DefaultStalledTodoNotifyMaxAge。
	NotifyMaxAge time.Duration
	// FallbackDiscussionID 是卡片既不属于活跃的派生讨论、所属项目也没有活跃主聊天时的兜底回调目标。
	// 必须是同一 Workspace 下处于 active 的 Discussion 卡片；为 uuid.Nil 时静默跳过通知。
	FallbackDiscussionID uuid.UUID
}

// stalledTodoCandidate 是一次「进行中但已停住」判定读到的全部事实。
type stalledTodoCandidate struct {
	CardID        uuid.UUID
	ProjectID     uuid.UUID
	Title         string
	TurnID        uuid.UUID
	TurnNumber    int64
	AttemptID     uuid.UUID
	AttemptNumber int
	FinishedAt    time.Time
	LastMessageID uuid.UUID
	LastMessageAt time.Time
	LastMessage   string
	LastPayload   []byte
}

// ProcessStalledWorkingTodos 扫描指定 Workspace 中停在 working 但已停住的 Todo 卡片，
// 并向其主聊天补发一条系统回调，返回本轮新建的回调 Turn ID。
//
// 判定条件（全部满足才算停住，宁缺勿滥，误报比漏报更糟）：
//  1. 仅 Todo 且 todo_state=working；Discussion / Ongoing 不在范围内。
//  2. 最后一个 Attempt 是正常 completed（失败/超时已有独立的故障回调，Review 等状态本就不在 working）。
//  3. 当前没有 queued/running 的 Attempt，也没有排队未认领的 Turn，没有 armed 的 Watcher/延时自唤醒，
//     没有等待用户点击的 pending 工具审批。
//  4. 轮次结束后至少静置 QuietPeriod，且期间卡片没有任何新活动（事件、Turn、Attempt、卡片元信息）。
//  5. 最后一条助手消息不是明显在等用户回答（结构化选择题，或正文最后一行以问号结尾）。
//  6. 卡片至少有一条助手消息可作为摘要（完全没有助手输出的轮次无法说明停在哪，跳过不报）。
//
// 只通知，不重开卡片、不自动续跑、不改 Review/Done 流程；每个 Attempt 至多通知一次。
func (s *Store) ProcessStalledWorkingTodos(
	ctx context.Context,
	workspaceID uuid.UUID,
	now time.Time,
	cfg StalledTodoNotifyConfig,
) ([]uuid.UUID, error) {
	cfg = normalizeStalledTodoConfig(cfg)
	now = now.UTC()

	candidates, err := stalledWorkingTodoCandidates(ctx, s.pool, workspaceID, now, cfg, uuid.Nil)
	if err != nil {
		return nil, err
	}
	var createdTurns []uuid.UUID
	for _, candidate := range candidates {
		turnID, created, err := s.notifyStalledTodo(ctx, workspaceID, candidate, now, cfg)
		if err != nil {
			return createdTurns, err
		}
		if created {
			createdTurns = append(createdTurns, turnID)
		}
	}
	if len(createdTurns) > 0 {
		s.notifyWorkReady()
	}
	return createdTurns, nil
}

func normalizeStalledTodoConfig(cfg StalledTodoNotifyConfig) StalledTodoNotifyConfig {
	if cfg.QuietPeriod <= 0 {
		cfg.QuietPeriod = DefaultStalledTodoQuietPeriod
	}
	if cfg.NotifyMaxAge <= 0 {
		cfg.NotifyMaxAge = DefaultStalledTodoNotifyMaxAge
	}
	return cfg
}

// stalledTodoQueryer 让同一份判定 SQL 既能在扫描阶段只读执行，也能在加锁后的单卡复核事务里执行。
type stalledTodoQueryer interface {
	Query(ctx context.Context, query string, args ...any) (*sqldb.Rows, error)
}

// stalledWorkingTodoCandidates 找出当前满足全部停住条件的 working Todo 卡片。
// 条件写在一处 SQL 里，避免扫描与通知使用两套互相偏离的判定。
func stalledWorkingTodoCandidates(
	ctx context.Context,
	q stalledTodoQueryer,
	workspaceID uuid.UUID,
	now time.Time,
	cfg StalledTodoNotifyConfig,
	cardID uuid.UUID,
) ([]stalledTodoCandidate, error) {
	// cutoff 是静置分界：最后一次活动必须早于它；oldest 限制只提醒近期结束的轮次。
	cutoff := now.Add(-cfg.QuietPeriod)
	oldest := now.Add(-cfg.NotifyMaxAge)
	args := []any{workspaceID, cutoff, oldest}
	cardFilter := ""
	if cardID != uuid.Nil {
		args = append(args, cardID)
		cardFilter = " AND c.id = $4"
	}

	rows, err := q.Query(ctx, `
		SELECT
			c.id, c.project_id, c.title,
			a.id, a.turn_id, a.attempt_number, a.finished_at,
			(
				SELECT count(*)
				FROM card_turns earlier
				WHERE earlier.workspace_id = c.workspace_id
				  AND earlier.card_id = c.id
				  AND earlier.cancelled_at IS NULL
				  AND earlier.sequence <= t.sequence
			),
			m.id, m.created_at, m.content, m.message
		FROM cards c
		JOIN turn_attempts a
		  ON a.workspace_id = c.workspace_id
		 AND a.card_id = c.id
		 AND a.id = (
			SELECT last.id
			FROM turn_attempts last
			WHERE last.workspace_id = c.workspace_id
			  AND last.card_id = c.id
			ORDER BY last.created_at DESC, last.attempt_number DESC, last.id DESC
			LIMIT 1
		 )
		JOIN card_turns t
		  ON t.workspace_id = a.workspace_id
		 AND t.card_id = a.card_id
		 AND t.id = a.turn_id
		JOIN events m
		  ON m.workspace_id = c.workspace_id
		 AND m.card_id = c.id
		 AND m.event_type = 'message'
		 AND m.sequence = (
			SELECT MAX(latest.sequence)
			FROM events latest
			WHERE latest.workspace_id = c.workspace_id
			  AND latest.card_id = c.id
			  AND latest.event_type = 'message'
		 )
		WHERE c.workspace_id = $1
		  AND c.kind = 'todo'
		  AND c.todo_state = 'working'
		  AND a.status = 'completed'
		  AND a.finished_at IS NOT NULL
		  AND a.finished_at <= $2
		  AND a.finished_at >= $3
		  AND c.updated_at <= $2
		  -- 当前没有运行中或排队中的 Attempt（同一卡片最多一个 current Attempt）。
		  AND NOT EXISTS (
			SELECT 1 FROM turn_attempts current_attempt
			WHERE current_attempt.workspace_id = c.workspace_id
			  AND current_attempt.card_id = c.id
			  AND current_attempt.status IN ('queued', 'running')
		  )
		  -- 没有排队中、尚未被任何 Attempt 认领的 Turn。
		  AND NOT EXISTS (
			SELECT 1 FROM card_turns pending
			WHERE pending.workspace_id = c.workspace_id
			  AND pending.card_id = c.id
			  AND pending.cancelled_at IS NULL
			  AND NOT EXISTS (
				SELECT 1 FROM turn_attempts claimed
				WHERE claimed.workspace_id = pending.workspace_id
				  AND claimed.turn_id = pending.id
			  )
		  )
		  -- 没有挂起的 Watch / 延时自唤醒。
		  AND NOT EXISTS (
			SELECT 1 FROM card_watchers w
			WHERE w.workspace_id = c.workspace_id
			  AND w.card_id = c.id
			  AND w.status = 'armed'
		  )
		  -- 没有等待用户点击的工具审批：审批也是系统已知的后续动作。
		  AND NOT EXISTS (
			SELECT 1 FROM card_tool_approvals approval
			WHERE approval.workspace_id = c.workspace_id
			  AND approval.card_id = c.id
			  AND approval.status = 'pending'
		  )
		  -- 静置期之后卡片不能有任何新活动。
		  AND NOT EXISTS (
			SELECT 1 FROM events activity
			WHERE activity.workspace_id = c.workspace_id
			  AND activity.card_id = c.id
			  AND activity.created_at > $2
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM card_turns recent_turn
			WHERE recent_turn.workspace_id = c.workspace_id
			  AND recent_turn.card_id = c.id
			  AND recent_turn.created_at > $2
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM turn_attempts recent_attempt
			WHERE recent_attempt.workspace_id = c.workspace_id
			  AND recent_attempt.card_id = c.id
			  AND recent_attempt.updated_at > $2
		  )`+cardFilter+`
		ORDER BY a.finished_at, c.id
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var candidates []stalledTodoCandidate
	for rows.Next() {
		var item stalledTodoCandidate
		if err := rows.Scan(
			&item.CardID, &item.ProjectID, &item.Title,
			&item.AttemptID, &item.TurnID, &item.AttemptNumber, &item.FinishedAt,
			&item.TurnNumber,
			&item.LastMessageID, &item.LastMessageAt, &item.LastMessage, &item.LastPayload,
		); err != nil {
			return nil, err
		}
		item.FinishedAt = item.FinishedAt.UTC()
		item.LastMessageAt = item.LastMessageAt.UTC()
		candidates = append(candidates, item)
	}
	return candidates, rows.Err()
}

// notifyStalledTodo 在锁住源卡片后复核判定，并把提醒入队到目标主聊天。
// 每个 Attempt 使用独立幂等后缀，因此同一轮次至多通知一次；复核失败时不发通知也不报错。
func (s *Store) notifyStalledTodo(
	ctx context.Context,
	workspaceID uuid.UUID,
	candidate stalledTodoCandidate,
	now time.Time,
	cfg StalledTodoNotifyConfig,
) (uuid.UUID, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return uuid.Nil, false, err
	}
	defer tx.Rollback(ctx)

	// 先锁住源卡片再复核：从扫描到真正入队之间用户可能刚好发来新消息或卡片已推进，不能拿过期结论发提醒。
	if err := lockCard(ctx, tx, workspaceID, candidate.CardID); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return uuid.Nil, false, nil
		}
		return uuid.Nil, false, err
	}
	fresh, err := stalledWorkingTodoCandidates(ctx, tx, workspaceID, now, cfg, candidate.CardID)
	if err != nil {
		return uuid.Nil, false, err
	}
	if len(fresh) == 0 || fresh[0].AttemptID != candidate.AttemptID {
		return uuid.Nil, false, nil
	}
	current := fresh[0]
	if stalledReplyAwaitsUserReply(current.LastPayload, current.LastMessage) {
		return uuid.Nil, false, nil
	}

	target := supervisorTarget{
		CardID:    current.CardID,
		ProjectID: current.ProjectID,
		Kind:      domain.CardKindTodo,
		Title:     current.Title,
	}
	discussionID, err := stalledNotificationDiscussionID(ctx, tx, workspaceID, target, cfg.FallbackDiscussionID)
	if err != nil {
		return uuid.Nil, false, err
	}
	if discussionID == uuid.Nil {
		return uuid.Nil, false, nil
	}
	turnID, created, err := enqueueSupervisorTurn(
		ctx, tx, workspaceID, target, discussionID, uuid.Nil,
		"stalled:"+current.AttemptID.String(), buildStalledTodoCallbackContent(current),
	)
	if err != nil {
		return uuid.Nil, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return uuid.Nil, false, err
	}
	return turnID, created, nil
}

// stalledNotificationDiscussionID 复用监督回调的目标解析（活跃派生讨论 → 项目主聊天），
// 两者都不可用时退化为配置好的兜底 Discussion（必须属于当前 Workspace 且处于 active）。
func stalledNotificationDiscussionID(
	ctx context.Context,
	tx *sqldb.Tx,
	workspaceID uuid.UUID,
	target supervisorTarget,
	fallbackID uuid.UUID,
) (uuid.UUID, error) {
	discussionID, err := supervisorDiscussionID(ctx, tx, workspaceID, target)
	if err != nil || discussionID != uuid.Nil {
		return discussionID, err
	}
	if fallbackID == uuid.Nil {
		return uuid.Nil, nil
	}
	active, err := discussionActive(ctx, tx, workspaceID, fallbackID)
	if err != nil || !active {
		return uuid.Nil, err
	}
	return fallbackID, nil
}

func buildStalledTodoCallbackContent(c stalledTodoCandidate) string {
	summary := compactSnippet(c.LastMessage, stalledTodoExcerptRunes)
	if summary == "" {
		summary = "（最后一条消息没有正文，可能只有图片或附件）"
	}
	return fmt.Sprintf(
		"子任务停住提示：%s（%s）停在「进行中」，这一轮已经结束，但既没有提交待验收，也没有挂任何等待或自唤醒。\n"+
			"card_id=%s\nkind=todo\noutcome=stalled\nturn_number=%d\nturn_id=%s\nattempt_id=%s\nattempt_number=%d\n"+
			"last_message_at=%s\nlast_message_excerpt=%s\n"+
			"请打开这张卡片核对这条进展并决定下一步（继续推进、调整方案或接手）；系统只做提醒，没有自动重开卡片，也没有自动续跑。",
		displayCardTitle(c.Title, c.CardID), c.CardID, c.CardID,
		c.TurnNumber, c.TurnID, c.AttemptID, c.AttemptNumber,
		c.LastMessageAt.UTC().Format(time.RFC3339), summary,
	)
}

// stalledReplyAwaitsUserReply 判断最后一条助手消息是否明显在等用户回答。
// 只认两类强信号：结构化选择题（type=choice / widget），以及正文最后一个非空行以问号结尾。
// 取舍：不做 NLU。没有问号的文字提问（例如「请确认是否继续」）仍可能被当成停住提醒；
// 反过来宁可少报，也不要把正常一问一答中的卡片误判为停住。
func stalledReplyAwaitsUserReply(raw []byte, content string) bool {
	var payload replyPayload
	if len(raw) > 0 && json.Unmarshal(raw, &payload) == nil {
		if payload.Type == "choice" || payload.Widget != nil {
			return true
		}
		if strings.TrimSpace(payload.Content) != "" {
			content = payload.Content
		}
	}
	return lastNonEmptyLineAsksQuestion(content)
}

func lastNonEmptyLineAsksQuestion(content string) bool {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		line = strings.TrimRight(line, " \t*_`\"'”’」』）)】]~")
		return strings.HasSuffix(line, "?") || strings.HasSuffix(line, "？")
	}
	return false
}
