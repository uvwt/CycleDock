-- name: ListProjects :many
SELECT *
FROM projects
WHERE workspace_id = sqlc.arg(workspace_id)
ORDER BY created_at, id;

-- name: GetProject :one
SELECT *
FROM projects
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = sqlc.arg(id);

-- name: UpdateProject :one
UPDATE projects
SET name = sqlc.arg(name),
    description = sqlc.arg(description),
    updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = sqlc.arg(id)
RETURNING *;

-- name: ListProjectCards :many
SELECT *
FROM cards
WHERE workspace_id = sqlc.arg(workspace_id)
  AND project_id = sqlc.arg(project_id)
ORDER BY created_at, id;

-- name: ListProjectCardSummaries :many
SELECT
    c.*,
    COALESCE((
        SELECT
            CASE
                WHEN e.checkin_status IN ('warning', 'critical') AND EXISTS (
                    SELECT 1 FROM events ack
                    WHERE ack.workspace_id = e.workspace_id
                      AND ack.card_id = e.card_id
                      AND ack.event_type = 'checkin_ack'
                      AND ack.sequence > e.sequence
                ) THEN 'acknowledged'
                ELSE e.checkin_status
            END
        FROM events e
        WHERE e.workspace_id = c.workspace_id
          AND e.card_id = c.id
          AND e.event_type = 'checkin'
          AND NOT c.checkin_disabled
        ORDER BY e.sequence DESC
        LIMIT 1
    ), 'unknown')::text AS health,
    current_attempt.status AS current_attempt_status,
    current_attempt.started_at AS current_attempt_started_at,
    current_attempt_runner.name AS current_attempt_runner_name,
    current_attempt_runner.kind AS current_attempt_runner_kind,
    COALESCE(current_turn.source, '')::text AS current_attempt_turn_source,
    COALESCE((
        SELECT e.id::text
        FROM events e
        JOIN turn_attempts human_attempt
          ON human_attempt.workspace_id = e.workspace_id
         AND human_attempt.card_id = e.card_id
         AND human_attempt.id = e.attempt_id
        JOIN card_turns human_turn
          ON human_turn.workspace_id = human_attempt.workspace_id
         AND human_turn.card_id = human_attempt.card_id
         AND human_turn.id = human_attempt.turn_id
        WHERE e.workspace_id = c.workspace_id
          AND e.card_id = c.id
          AND e.event_type = 'message'
          AND e.actor_source_id <> sqlc.arg(source_id)
          AND human_turn.source = 'human'
          AND e.sequence > COALESCE(read_cursor.last_read_message_sequence, 0)
        ORDER BY e.sequence DESC
        LIMIT 1
    ), '')::text AS unread_human_reply_event_id,
    COALESCE((
        SELECT e.sequence
        FROM events e
        JOIN turn_attempts human_attempt
          ON human_attempt.workspace_id = e.workspace_id
         AND human_attempt.card_id = e.card_id
         AND human_attempt.id = e.attempt_id
        JOIN card_turns human_turn
          ON human_turn.workspace_id = human_attempt.workspace_id
         AND human_turn.card_id = human_attempt.card_id
         AND human_turn.id = human_attempt.turn_id
        WHERE e.workspace_id = c.workspace_id
          AND e.card_id = c.id
          AND e.event_type = 'message'
          AND e.actor_source_id <> sqlc.arg(source_id)
          AND human_turn.source = 'human'
          AND e.sequence > COALESCE(read_cursor.last_read_message_sequence, 0)
        ORDER BY e.sequence DESC
        LIMIT 1
    ), 0)::bigint AS unread_human_reply_sequence,
    COALESCE((
        SELECT a.status
        FROM turn_attempts a
        WHERE a.workspace_id = c.workspace_id
          AND a.card_id = c.id
        ORDER BY a.created_at DESC, a.attempt_number DESC
        LIMIT 1
    ), '')::text AS latest_attempt_status,
    COALESCE((
        SELECT MAX(e.sequence)
        FROM events e
        WHERE e.workspace_id = c.workspace_id
          AND e.card_id = c.id
          AND e.event_type IN ('comment', 'message')
    ), 0)::bigint AS latest_message_sequence,
    COALESCE(read_cursor.last_read_message_sequence, 0)::bigint AS last_read_message_sequence,
    COALESCE(read_cursor.marked_unread, false)::boolean AS marked_unread,
    (CASE
        WHEN COALESCE(read_cursor.marked_unread, false)
          OR COALESCE((
              SELECT MAX(e.sequence)
              FROM events e
              WHERE e.workspace_id = c.workspace_id
                AND e.card_id = c.id
                AND e.event_type IN ('comment', 'message')
                AND e.actor_source_id <> sqlc.arg(source_id)
          ), 0) > COALESCE(read_cursor.last_read_message_sequence, 0)
        THEN true
        ELSE false
    END)::boolean AS unread,
    COALESCE((
        SELECT COUNT(*)
        FROM card_tool_approvals ta
        WHERE ta.workspace_id = c.workspace_id
          AND ta.card_id = c.id
          AND ta.status = 'pending'
    ), 0)::bigint AS pending_tool_approval_count,
    COALESCE((
        SELECT COUNT(*)
        FROM card_attachments ca
        WHERE ca.workspace_id = c.workspace_id
          AND ca.card_id = c.id
    ), 0)::bigint AS attachment_count
FROM cards c
LEFT JOIN turn_attempts current_attempt
  ON current_attempt.workspace_id = c.workspace_id
 AND current_attempt.card_id = c.id
 AND current_attempt.status IN ('queued', 'running')
LEFT JOIN sources current_attempt_runner
  ON current_attempt_runner.workspace_id = current_attempt.workspace_id
 AND current_attempt_runner.id = current_attempt.runner_source_id
LEFT JOIN card_turns current_turn
  ON current_turn.workspace_id = current_attempt.workspace_id
 AND current_turn.card_id = current_attempt.card_id
 AND current_turn.id = current_attempt.turn_id
LEFT JOIN card_read_cursors read_cursor
  ON read_cursor.workspace_id = c.workspace_id
 AND read_cursor.card_id = c.id
 AND read_cursor.source_id = sqlc.arg(source_id)
WHERE c.workspace_id = sqlc.arg(workspace_id)
  AND c.project_id = sqlc.arg(project_id)
ORDER BY c.pinned_at DESC NULLS LAST, c.updated_at DESC, c.id;

-- name: ListProjectActiveCardSummaries :many
SELECT
    c.*,
    COALESCE((
        SELECT
            CASE
                WHEN e.checkin_status IN ('warning', 'critical') AND EXISTS (
                    SELECT 1 FROM events ack
                    WHERE ack.workspace_id = e.workspace_id
                      AND ack.card_id = e.card_id
                      AND ack.event_type = 'checkin_ack'
                      AND ack.sequence > e.sequence
                ) THEN 'acknowledged'
                ELSE e.checkin_status
            END
        FROM events e
        WHERE e.workspace_id = c.workspace_id
          AND e.card_id = c.id
          AND e.event_type = 'checkin'
          AND NOT c.checkin_disabled
        ORDER BY e.sequence DESC
        LIMIT 1
    ), 'unknown')::text AS health,
    current_attempt.status AS current_attempt_status,
    current_attempt.started_at AS current_attempt_started_at,
    current_attempt_runner.name AS current_attempt_runner_name,
    current_attempt_runner.kind AS current_attempt_runner_kind,
    COALESCE(current_turn.source, '')::text AS current_attempt_turn_source,
    COALESCE((
        SELECT e.id::text
        FROM events e
        JOIN turn_attempts human_attempt
          ON human_attempt.workspace_id = e.workspace_id
         AND human_attempt.card_id = e.card_id
         AND human_attempt.id = e.attempt_id
        JOIN card_turns human_turn
          ON human_turn.workspace_id = human_attempt.workspace_id
         AND human_turn.card_id = human_attempt.card_id
         AND human_turn.id = human_attempt.turn_id
        WHERE e.workspace_id = c.workspace_id
          AND e.card_id = c.id
          AND e.event_type = 'message'
          AND e.actor_source_id <> sqlc.arg(source_id)
          AND human_turn.source = 'human'
          AND e.sequence > COALESCE(read_cursor.last_read_message_sequence, 0)
        ORDER BY e.sequence DESC
        LIMIT 1
    ), '')::text AS unread_human_reply_event_id,
    COALESCE((
        SELECT e.sequence
        FROM events e
        JOIN turn_attempts human_attempt
          ON human_attempt.workspace_id = e.workspace_id
         AND human_attempt.card_id = e.card_id
         AND human_attempt.id = e.attempt_id
        JOIN card_turns human_turn
          ON human_turn.workspace_id = human_attempt.workspace_id
         AND human_turn.card_id = human_attempt.card_id
         AND human_turn.id = human_attempt.turn_id
        WHERE e.workspace_id = c.workspace_id
          AND e.card_id = c.id
          AND e.event_type = 'message'
          AND e.actor_source_id <> sqlc.arg(source_id)
          AND human_turn.source = 'human'
          AND e.sequence > COALESCE(read_cursor.last_read_message_sequence, 0)
        ORDER BY e.sequence DESC
        LIMIT 1
    ), 0)::bigint AS unread_human_reply_sequence,
    COALESCE((
        SELECT a.status
        FROM turn_attempts a
        WHERE a.workspace_id = c.workspace_id
          AND a.card_id = c.id
        ORDER BY a.created_at DESC, a.attempt_number DESC
        LIMIT 1
    ), '')::text AS latest_attempt_status,
    COALESCE((
        SELECT MAX(e.sequence)
        FROM events e
        WHERE e.workspace_id = c.workspace_id
          AND e.card_id = c.id
          AND e.event_type IN ('comment', 'message')
    ), 0)::bigint AS latest_message_sequence,
    COALESCE(read_cursor.last_read_message_sequence, 0)::bigint AS last_read_message_sequence,
    COALESCE(read_cursor.marked_unread, false)::boolean AS marked_unread,
    (CASE
        WHEN COALESCE(read_cursor.marked_unread, false)
          OR COALESCE((
              SELECT MAX(e.sequence)
              FROM events e
              WHERE e.workspace_id = c.workspace_id
                AND e.card_id = c.id
                AND e.event_type IN ('comment', 'message')
                AND e.actor_source_id <> sqlc.arg(source_id)
          ), 0) > COALESCE(read_cursor.last_read_message_sequence, 0)
        THEN true
        ELSE false
    END)::boolean AS unread,
    COALESCE((
        SELECT COUNT(*)
        FROM card_tool_approvals ta
        WHERE ta.workspace_id = c.workspace_id
          AND ta.card_id = c.id
          AND ta.status = 'pending'
    ), 0)::bigint AS pending_tool_approval_count,
    COALESCE((
        SELECT COUNT(*)
        FROM card_attachments ca
        WHERE ca.workspace_id = c.workspace_id
          AND ca.card_id = c.id
    ), 0)::bigint AS attachment_count
FROM cards c
LEFT JOIN turn_attempts current_attempt
  ON current_attempt.workspace_id = c.workspace_id
 AND current_attempt.card_id = c.id
 AND current_attempt.status IN ('queued', 'running')
LEFT JOIN sources current_attempt_runner
  ON current_attempt_runner.workspace_id = current_attempt.workspace_id
 AND current_attempt_runner.id = current_attempt.runner_source_id
LEFT JOIN card_turns current_turn
  ON current_turn.workspace_id = current_attempt.workspace_id
 AND current_turn.card_id = current_attempt.card_id
 AND current_turn.id = current_attempt.turn_id
LEFT JOIN card_read_cursors read_cursor
  ON read_cursor.workspace_id = c.workspace_id
 AND read_cursor.card_id = c.id
 AND read_cursor.source_id = sqlc.arg(source_id)
WHERE c.workspace_id = sqlc.arg(workspace_id)
  AND c.project_id = sqlc.arg(project_id)
  AND (c.todo_state IS NULL OR c.todo_state <> 'done')
ORDER BY c.pinned_at DESC NULLS LAST, c.updated_at DESC, c.id;

-- name: ListProjectDoneCardsPaged :many
SELECT
    c.*,
    COALESCE((
        SELECT
            CASE
                WHEN e.checkin_status IN ('warning', 'critical') AND EXISTS (
                    SELECT 1 FROM events ack
                    WHERE ack.workspace_id = e.workspace_id
                      AND ack.card_id = e.card_id
                      AND ack.event_type = 'checkin_ack'
                      AND ack.sequence > e.sequence
                ) THEN 'acknowledged'
                ELSE e.checkin_status
            END
        FROM events e
        WHERE e.workspace_id = c.workspace_id
          AND e.card_id = c.id
          AND e.event_type = 'checkin'
          AND NOT c.checkin_disabled
        ORDER BY e.sequence DESC
        LIMIT 1
    ), 'unknown')::text AS health,
    current_attempt.status AS current_attempt_status,
    current_attempt.started_at AS current_attempt_started_at,
    current_attempt_runner.name AS current_attempt_runner_name,
    current_attempt_runner.kind AS current_attempt_runner_kind,
    COALESCE(current_turn.source, '')::text AS current_attempt_turn_source,
    COALESCE((
        SELECT e.id::text
        FROM events e
        JOIN turn_attempts human_attempt
          ON human_attempt.workspace_id = e.workspace_id
         AND human_attempt.card_id = e.card_id
         AND human_attempt.id = e.attempt_id
        JOIN card_turns human_turn
          ON human_turn.workspace_id = human_attempt.workspace_id
         AND human_turn.card_id = human_attempt.card_id
         AND human_turn.id = human_attempt.turn_id
        WHERE e.workspace_id = c.workspace_id
          AND e.card_id = c.id
          AND e.event_type = 'message'
          AND e.actor_source_id <> sqlc.arg(source_id)
          AND human_turn.source = 'human'
          AND e.sequence > COALESCE(read_cursor.last_read_message_sequence, 0)
        ORDER BY e.sequence DESC
        LIMIT 1
    ), '')::text AS unread_human_reply_event_id,
    COALESCE((
        SELECT e.sequence
        FROM events e
        JOIN turn_attempts human_attempt
          ON human_attempt.workspace_id = e.workspace_id
         AND human_attempt.card_id = e.card_id
         AND human_attempt.id = e.attempt_id
        JOIN card_turns human_turn
          ON human_turn.workspace_id = human_attempt.workspace_id
         AND human_turn.card_id = human_attempt.card_id
         AND human_turn.id = human_attempt.turn_id
        WHERE e.workspace_id = c.workspace_id
          AND e.card_id = c.id
          AND e.event_type = 'message'
          AND e.actor_source_id <> sqlc.arg(source_id)
          AND human_turn.source = 'human'
          AND e.sequence > COALESCE(read_cursor.last_read_message_sequence, 0)
        ORDER BY e.sequence DESC
        LIMIT 1
    ), 0)::bigint AS unread_human_reply_sequence,
    COALESCE((
        SELECT a.status
        FROM turn_attempts a
        WHERE a.workspace_id = c.workspace_id
          AND a.card_id = c.id
        ORDER BY a.created_at DESC, a.attempt_number DESC
        LIMIT 1
    ), '')::text AS latest_attempt_status,
    COALESCE((
        SELECT MAX(e.sequence)
        FROM events e
        WHERE e.workspace_id = c.workspace_id
          AND e.card_id = c.id
          AND e.event_type IN ('comment', 'message')
    ), 0)::bigint AS latest_message_sequence,
    COALESCE(read_cursor.last_read_message_sequence, 0)::bigint AS last_read_message_sequence,
    COALESCE(read_cursor.marked_unread, false)::boolean AS marked_unread,
    (CASE
        WHEN COALESCE(read_cursor.marked_unread, false)
          OR COALESCE((
              SELECT MAX(e.sequence)
              FROM events e
              WHERE e.workspace_id = c.workspace_id
                AND e.card_id = c.id
                AND e.event_type IN ('comment', 'message')
                AND e.actor_source_id <> sqlc.arg(source_id)
          ), 0) > COALESCE(read_cursor.last_read_message_sequence, 0)
        THEN true
        ELSE false
    END)::boolean AS unread,
    COALESCE((
        SELECT COUNT(*)
        FROM card_tool_approvals ta
        WHERE ta.workspace_id = c.workspace_id
          AND ta.card_id = c.id
          AND ta.status = 'pending'
    ), 0)::bigint AS pending_tool_approval_count,
    COALESCE((
        SELECT COUNT(*)
        FROM card_attachments ca
        WHERE ca.workspace_id = c.workspace_id
          AND ca.card_id = c.id
    ), 0)::bigint AS attachment_count
FROM cards c
LEFT JOIN turn_attempts current_attempt
  ON current_attempt.workspace_id = c.workspace_id
 AND current_attempt.card_id = c.id
 AND current_attempt.status IN ('queued', 'running')
LEFT JOIN sources current_attempt_runner
  ON current_attempt_runner.workspace_id = current_attempt.workspace_id
 AND current_attempt_runner.id = current_attempt.runner_source_id
LEFT JOIN card_turns current_turn
  ON current_turn.workspace_id = current_attempt.workspace_id
 AND current_turn.card_id = current_attempt.card_id
 AND current_turn.id = current_attempt.turn_id
LEFT JOIN card_read_cursors read_cursor
  ON read_cursor.workspace_id = c.workspace_id
 AND read_cursor.card_id = c.id
 AND read_cursor.source_id = sqlc.arg(source_id)
WHERE c.workspace_id = sqlc.arg(workspace_id)
  AND c.project_id = sqlc.arg(project_id)
  AND c.todo_state = 'done'
ORDER BY c.pinned_at DESC NULLS LAST, c.updated_at DESC, c.id
LIMIT sqlc.arg(page_limit)::int
OFFSET sqlc.arg(page_offset)::int;

-- name: CountProjectDoneCards :one
SELECT COUNT(*)::bigint
FROM cards
WHERE workspace_id = sqlc.arg(workspace_id)
  AND project_id = sqlc.arg(project_id)
  AND todo_state = 'done';

-- name: ListProjectRecentChats :many
-- 「最近聊过」：每个会话只取当前登录用户本人发出的最后一条可见消息。
-- 本人发言在库里是 card_turns(source='human', created_by_source_id=本人) 与 events(comment) 一一对应的一条记录：
-- 定时巡检/系统 followup 的 Turn 是 schedule/system，Agent 气泡是 message 且 actor 不是本人，
-- Agent 跨卡写入带 source_card_id，都不会顶替排序或覆盖预览；已取消的排队输入从未真正发出，同样排除。
-- 用 NOT EXISTS 而不是 DISTINCT ON，保持 SQLite/PostgreSQL 同一份语句可执行。
WITH user_messages AS (
    SELECT
        t.card_id,
        t.sequence AS turn_sequence,
        t.created_at,
        t.content,
        e.id AS message_id,
        e.sequence AS message_sequence
    FROM card_turns t
    JOIN cards c
      ON c.workspace_id = t.workspace_id
     AND c.id = t.card_id
     -- 只有仍在时间线上可跳转的消息才算：消息被编辑/回退删除后 Turn 保留但 Events 已移除。
    JOIN events e
      ON e.workspace_id = t.workspace_id
     AND e.id = t.source_event_id
     AND e.event_type = 'comment'
     AND e.source_card_id IS NULL
    WHERE t.workspace_id = sqlc.arg(workspace_id)
      AND c.project_id = sqlc.arg(project_id)
      AND t.source = 'human'
      AND t.created_by_source_id = sqlc.arg(source_id)::uuid
      AND t.cancelled_at IS NULL
      AND NOT EXISTS (
        SELECT 1
        FROM card_turns newer
        WHERE newer.workspace_id = t.workspace_id
          AND newer.card_id = t.card_id
          AND newer.source = 'human'
          AND newer.created_by_source_id = sqlc.arg(source_id)::uuid
          AND newer.cancelled_at IS NULL
          AND newer.sequence > t.sequence
      )
)
SELECT *
FROM user_messages
ORDER BY created_at DESC, turn_sequence DESC
LIMIT sqlc.arg(row_limit)::int;

-- name: GetCardReadState :one
SELECT
    COALESCE((
        SELECT MAX(e.sequence)
        FROM events e
        WHERE e.workspace_id = c.workspace_id
          AND e.card_id = c.id
          AND e.event_type IN ('comment', 'message')
    ), 0)::bigint AS latest_message_sequence,
    COALESCE(read_cursor.last_read_message_sequence, 0)::bigint AS last_read_message_sequence,
    COALESCE(read_cursor.marked_unread, false)::boolean AS marked_unread,
    (CASE
        WHEN COALESCE(read_cursor.marked_unread, false)
          OR COALESCE((
              SELECT MAX(e.sequence)
              FROM events e
              WHERE e.workspace_id = c.workspace_id
                AND e.card_id = c.id
                AND e.event_type IN ('comment', 'message')
                AND e.actor_source_id <> sqlc.arg(source_id)
          ), 0) > COALESCE(read_cursor.last_read_message_sequence, 0)
        THEN true
        ELSE false
    END)::boolean AS unread,
    COALESCE((
        SELECT e.id::text
        FROM events e
        JOIN turn_attempts human_attempt
          ON human_attempt.workspace_id = e.workspace_id
         AND human_attempt.card_id = e.card_id
         AND human_attempt.id = e.attempt_id
        JOIN card_turns human_turn
          ON human_turn.workspace_id = human_attempt.workspace_id
         AND human_turn.card_id = human_attempt.card_id
         AND human_turn.id = human_attempt.turn_id
        WHERE e.workspace_id = c.workspace_id
          AND e.card_id = c.id
          AND e.event_type = 'message'
          AND e.actor_source_id <> sqlc.arg(source_id)
          AND human_turn.source = 'human'
          AND e.sequence > COALESCE(read_cursor.last_read_message_sequence, 0)
        ORDER BY e.sequence DESC
        LIMIT 1
    ), '')::text AS unread_human_reply_event_id,
    COALESCE((
        SELECT e.sequence
        FROM events e
        JOIN turn_attempts human_attempt
          ON human_attempt.workspace_id = e.workspace_id
         AND human_attempt.card_id = e.card_id
         AND human_attempt.id = e.attempt_id
        JOIN card_turns human_turn
          ON human_turn.workspace_id = human_attempt.workspace_id
         AND human_turn.card_id = human_attempt.card_id
         AND human_turn.id = human_attempt.turn_id
        WHERE e.workspace_id = c.workspace_id
          AND e.card_id = c.id
          AND e.event_type = 'message'
          AND e.actor_source_id <> sqlc.arg(source_id)
          AND human_turn.source = 'human'
          AND e.sequence > COALESCE(read_cursor.last_read_message_sequence, 0)
        ORDER BY e.sequence DESC
        LIMIT 1
    ), 0)::bigint AS unread_human_reply_sequence
FROM cards c
LEFT JOIN card_read_cursors read_cursor
  ON read_cursor.workspace_id = c.workspace_id
 AND read_cursor.card_id = c.id
 AND read_cursor.source_id = sqlc.arg(source_id)
WHERE c.workspace_id = sqlc.arg(workspace_id)
  AND c.id = sqlc.arg(card_id);

-- name: MarkCardRead :one
INSERT INTO card_read_cursors (
    workspace_id, source_id, card_id, last_read_message_sequence, marked_unread, updated_at
)
SELECT
    c.workspace_id,
    s.id,
    c.id,
    COALESCE((
        SELECT MAX(e.sequence)
        FROM events e
        WHERE e.workspace_id = c.workspace_id
          AND e.card_id = c.id
          AND e.event_type IN ('comment', 'message')
    ), 0),
    false,
    now()
FROM cards c
JOIN sources s
  ON s.workspace_id = c.workspace_id
 AND s.id = sqlc.arg(source_id)
 AND s.kind = 'human'
WHERE c.workspace_id = sqlc.arg(workspace_id)
  AND c.id = sqlc.arg(card_id)
ON CONFLICT (workspace_id, source_id, card_id) DO UPDATE
SET last_read_message_sequence = GREATEST(
        card_read_cursors.last_read_message_sequence,
        EXCLUDED.last_read_message_sequence
    ),
    marked_unread = false,
    updated_at = now()
RETURNING last_read_message_sequence;

-- name: MarkCardReadUpTo :one
INSERT INTO card_read_cursors (
    workspace_id, source_id, card_id, last_read_message_sequence, marked_unread, updated_at
)
SELECT
    c.workspace_id,
    s.id,
    c.id,
    CASE
        WHEN sqlc.arg(up_to_sequence)::bigint > 0 THEN LEAST(
            COALESCE((
                SELECT MAX(e.sequence)
                FROM events e
                WHERE e.workspace_id = c.workspace_id
                  AND e.card_id = c.id
                  AND e.event_type IN ('comment', 'message')
            ), 0),
            sqlc.arg(up_to_sequence)::bigint
        )
        ELSE COALESCE((
            SELECT MAX(e.sequence)
            FROM events e
            WHERE e.workspace_id = c.workspace_id
              AND e.card_id = c.id
              AND e.event_type IN ('comment', 'message')
        ), 0)
    END,
    false,
    now()
FROM cards c
JOIN sources s
  ON s.workspace_id = c.workspace_id
 AND s.id = sqlc.arg(source_id)
 AND s.kind = 'human'
WHERE c.workspace_id = sqlc.arg(workspace_id)
  AND c.id = sqlc.arg(card_id)
ON CONFLICT (workspace_id, source_id, card_id) DO UPDATE
SET last_read_message_sequence = GREATEST(
        card_read_cursors.last_read_message_sequence,
        EXCLUDED.last_read_message_sequence
    ),
    marked_unread = false,
    updated_at = now()
RETURNING last_read_message_sequence;

-- name: MarkCardUnread :one
INSERT INTO card_read_cursors (
    workspace_id, source_id, card_id, last_read_message_sequence, marked_unread, updated_at
)
SELECT
    c.workspace_id,
    s.id,
    c.id,
    0,
    true,
    now()
FROM cards c
JOIN sources s
  ON s.workspace_id = c.workspace_id
 AND s.id = sqlc.arg(source_id)
 AND s.kind = 'human'
WHERE c.workspace_id = sqlc.arg(workspace_id)
  AND c.id = sqlc.arg(card_id)
ON CONFLICT (workspace_id, source_id, card_id) DO UPDATE
SET marked_unread = true,
    updated_at = now()
RETURNING last_read_message_sequence;

-- name: ListProjectSchedules :many
SELECT
    cs.id,
    cs.card_id,
    c.title AS card_title,
    c.ongoing_state,
    cs.enabled,
    cs.frequency,
    cs.day_of_week,
    cs.day_of_month,
    cs.time_of_day,
    cs.interval_minutes,
    cs.timezone,
    cs.next_trigger_at,
    cs.last_triggered_at,
    (
        SELECT a.status
        FROM card_turns t
        LEFT JOIN turn_attempts a
          ON a.workspace_id = t.workspace_id
         AND a.turn_id = t.id
        WHERE t.workspace_id = cs.workspace_id
          AND t.card_id = cs.card_id
          AND t.schedule_id = cs.id
        ORDER BY t.scheduled_for DESC, a.attempt_number DESC NULLS LAST, t.created_at DESC
        LIMIT 1
    ) AS last_attempt_status,
    (
        SELECT a.finished_at
        FROM card_turns t
        LEFT JOIN turn_attempts a
          ON a.workspace_id = t.workspace_id
         AND a.turn_id = t.id
        WHERE t.workspace_id = cs.workspace_id
          AND t.card_id = cs.card_id
          AND t.schedule_id = cs.id
        ORDER BY t.scheduled_for DESC, a.attempt_number DESC NULLS LAST, t.created_at DESC
        LIMIT 1
    ) AS last_attempt_finished_at
FROM card_schedules cs
JOIN cards c
  ON c.workspace_id = cs.workspace_id
 AND c.id = cs.card_id
WHERE cs.workspace_id = sqlc.arg(workspace_id)
  AND cs.archived_at IS NULL
  AND c.project_id = sqlc.arg(project_id)
  AND c.kind = 'ongoing'
ORDER BY cs.enabled DESC, cs.next_trigger_at, cs.id;

-- name: ListProjectActivity :many
WITH activity AS (
    SELECT
        e.id,
        e.card_id,
        c.title AS card_title,
        c.kind AS card_kind,
        'event'::text AS activity_type,
        e.event_type AS status,
        e.content,
        s.name AS actor_name,
        s.id::text AS source_id,
        s.kind AS source_kind,
        e.created_at AS occurred_at
    FROM events e
    JOIN cards c
      ON c.workspace_id = e.workspace_id
     AND c.id = e.card_id
    JOIN sources s
      ON s.workspace_id = e.workspace_id
     AND s.id = e.actor_source_id
    WHERE e.workspace_id = sqlc.arg(workspace_id)
      AND c.project_id = sqlc.arg(project_id)
      AND e.event_type IN ('progress', 'finding', 'result', 'checkin', 'confirm', 'reject', 'status_change')

    UNION ALL

    SELECT
        a.id,
        a.card_id,
        c.title AS card_title,
        c.kind AS card_kind,
        'attempt'::text AS activity_type,
        a.status,
        a.error_summary AS content,
        s.name AS actor_name,
        s.id::text AS source_id,
        s.kind AS source_kind,
        COALESCE(a.finished_at, a.started_at, a.created_at) AS occurred_at
    FROM turn_attempts a
    JOIN cards c
      ON c.workspace_id = a.workspace_id
     AND c.id = a.card_id
    JOIN card_turns t
      ON t.workspace_id = a.workspace_id
     AND t.card_id = a.card_id
     AND t.id = a.turn_id
    JOIN sources s
      ON s.workspace_id = a.workspace_id
     AND s.id = a.runner_source_id
    WHERE a.workspace_id = sqlc.arg(workspace_id)
      AND c.project_id = sqlc.arg(project_id)

    UNION ALL

    SELECT
        t.id,
        t.card_id,
        c.title AS card_title,
        c.kind AS card_kind,
        'turn'::text AS activity_type,
        CASE WHEN t.cancelled_at IS NULL THEN 'queued' ELSE 'cancelled' END AS status,
        COALESCE(NULLIF(t.cancel_reason, ''), t.content) AS content,
        COALESCE(s.name, '') AS actor_name,
        COALESCE(s.id::text, '') AS source_id,
        COALESCE(s.kind, '') AS source_kind,
        COALESCE(t.cancelled_at, t.created_at) AS occurred_at
    FROM card_turns t
    JOIN cards c
      ON c.workspace_id = t.workspace_id
     AND c.id = t.card_id
    LEFT JOIN sources s
      ON s.workspace_id = t.workspace_id
     AND s.id = t.created_by_source_id
    LEFT JOIN turn_attempts a
      ON a.workspace_id = t.workspace_id
     AND a.turn_id = t.id
    WHERE t.workspace_id = sqlc.arg(workspace_id)
      AND c.project_id = sqlc.arg(project_id)
      AND (a.id IS NULL OR t.cancelled_at IS NOT NULL)
)
SELECT *
FROM activity
-- 先按来源筛选再截取最近记录，避免低频客户端被其他 Agent 的新活动挤出。
WHERE (sqlc.narg(agent_source_id)::uuid IS NULL
    OR source_id = sqlc.narg(agent_source_id)::uuid::text)
ORDER BY occurred_at DESC, id DESC
LIMIT sqlc.arg(activity_limit)::int;

-- name: ListActivityAgents :many
SELECT id, name, kind
FROM sources
WHERE workspace_id = sqlc.arg(workspace_id)
  AND kind IN ('cycle_agent', 'oauth_client')
ORDER BY CASE WHEN kind = 'cycle_agent' THEN 0 ELSE 1 END, name, id;

-- name: UpdateCardText :one
UPDATE cards
SET title = sqlc.arg(title),
    description = sqlc.arg(description),
    updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = sqlc.arg(id)
RETURNING *;

-- name: UpdateCardCheckinCriteria :one
UPDATE cards
SET checkin_criteria = sqlc.narg(checkin_criteria),
    updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = sqlc.arg(id)
RETURNING *;

-- name: SetCardCheckinDisabled :one
UPDATE cards
SET checkin_disabled = sqlc.arg(checkin_disabled),
    updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = sqlc.arg(id)
RETURNING *;

-- name: ListCardSchedules :many
SELECT *
FROM card_schedules
WHERE workspace_id = sqlc.arg(workspace_id)
  AND card_id = sqlc.arg(card_id)
  AND archived_at IS NULL
ORDER BY created_at, id;

-- name: GetCardSchedule :one
SELECT *
FROM card_schedules
WHERE workspace_id = sqlc.arg(workspace_id)
  AND card_id = sqlc.arg(card_id)
  AND id = sqlc.arg(id)
  AND archived_at IS NULL;

-- name: LatestCheckinForCard :one
SELECT e.*
FROM events e
JOIN cards c
  ON c.workspace_id = e.workspace_id
  AND c.id = e.card_id
WHERE e.workspace_id = sqlc.arg(workspace_id)
  AND e.card_id = sqlc.arg(card_id)
  AND e.event_type = 'checkin'
  -- 关闭健康巡检的卡片不再对外返回任何巡检结论；历史事件本身仍然保留在库里。
  AND NOT c.checkin_disabled
ORDER BY e.sequence DESC
LIMIT 1;

-- name: ListCardTimelineBefore :many
WITH scoped_events AS (
    SELECT
        e.*,
        s.name AS actor_name,
        s.kind AS actor_kind,
        COALESCE(
            CASE
                WHEN sc.id IS NOT NULL THEN COALESCE(NULLIF(sc.title, ''), '讨论')
                ELSE ''
            END,
            ''
        )::text AS source_card_title
    FROM events e
    JOIN sources s
      ON s.workspace_id = e.workspace_id
     AND s.id = e.actor_source_id
    LEFT JOIN cards sc
      ON sc.workspace_id = e.workspace_id
     AND sc.id = e.source_card_id
    WHERE e.workspace_id = sqlc.arg(workspace_id)
      AND e.card_id = sqlc.arg(card_id)
      AND (e.event_type NOT IN ('checkin', 'checkin_ack') OR NOT EXISTS (
        SELECT 1 FROM cards c WHERE c.workspace_id = e.workspace_id
          AND c.id = e.card_id AND c.checkin_disabled
      ))
      AND (sqlc.narg(before_sequence)::bigint IS NULL OR e.sequence < sqlc.narg(before_sequence)::bigint)
      -- 取消的排队输入保留在事件账本中，不再作为已发送气泡展示。
      AND NOT EXISTS (
        SELECT 1 FROM card_turns t
        WHERE t.workspace_id = e.workspace_id
          AND t.card_id = e.card_id
          AND t.source_event_id = e.id
          AND t.cancelled_at IS NOT NULL
      )
    ORDER BY e.sequence DESC
    LIMIT sqlc.arg(page_limit)::int
)
SELECT *
FROM scoped_events
ORDER BY sequence ASC;

-- name: ListCardTimeline :many
SELECT
    e.*,
    s.name AS actor_name,
    s.kind AS actor_kind,
    COALESCE(
        CASE
            WHEN sc.id IS NOT NULL THEN COALESCE(NULLIF(sc.title, ''), '讨论')
            ELSE ''
        END,
        ''
    )::text AS source_card_title
FROM events e
JOIN sources s
  ON s.workspace_id = e.workspace_id
 AND s.id = e.actor_source_id
LEFT JOIN cards sc
  ON sc.workspace_id = e.workspace_id
 AND sc.id = e.source_card_id
WHERE e.workspace_id = sqlc.arg(workspace_id)
  AND e.card_id = sqlc.arg(card_id)
  AND (e.event_type NOT IN ('checkin', 'checkin_ack') OR NOT EXISTS (
    SELECT 1 FROM cards c WHERE c.workspace_id = e.workspace_id
      AND c.id = e.card_id AND c.checkin_disabled
  ))
  -- 取消的排队输入保留在事件账本中，不再作为已发送气泡展示。
  AND NOT EXISTS (
    SELECT 1 FROM card_turns t
    WHERE t.workspace_id = e.workspace_id
      AND t.card_id = e.card_id
      AND t.source_event_id = e.id
      AND t.cancelled_at IS NOT NULL
  )
ORDER BY e.sequence;

-- name: UpdateCardSchedule :execrows
UPDATE card_schedules
SET enabled = sqlc.arg(enabled),
    frequency = sqlc.arg(frequency),
    day_of_week = sqlc.narg(day_of_week),
    day_of_month = sqlc.narg(day_of_month),
    time_of_day = sqlc.narg(time_of_day),
    interval_minutes = sqlc.narg(interval_minutes),
    timezone = sqlc.arg(timezone),
    next_trigger_at = sqlc.arg(next_trigger_at),
    updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id)
  AND card_id = sqlc.arg(card_id)
  AND id = sqlc.arg(id)
  AND archived_at IS NULL;

-- name: ArchiveCardSchedule :execrows
UPDATE card_schedules
SET enabled = false,
    archived_at = COALESCE(archived_at, now()),
    updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id)
  AND card_id = sqlc.arg(card_id)
  AND id = sqlc.arg(id)
  AND archived_at IS NULL;

-- name: DeleteCardSchedule :execrows
DELETE FROM card_schedules
WHERE workspace_id = sqlc.arg(workspace_id)
  AND card_id = sqlc.arg(card_id)
  AND id = sqlc.arg(id)
  AND archived_at IS NULL;

-- name: ScheduleHasTurns :one
SELECT EXISTS (
    SELECT 1
    FROM card_turns
    WHERE workspace_id = sqlc.arg(workspace_id)
      AND card_id = sqlc.arg(card_id)
      AND schedule_id = sqlc.arg(schedule_id)::uuid
);

-- name: SetCardPinned :one
UPDATE cards
SET pinned_at = sqlc.arg(pinned_at),
    updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = sqlc.arg(id)
RETURNING *;

-- name: SetCardPreferredModelRoute :one
UPDATE cards
SET preferred_model_route_id = sqlc.arg(preferred_model_route_id),
    updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = sqlc.arg(id)
RETURNING *;

-- name: SetCardPreferredReasoningEffort :one
UPDATE cards
SET preferred_reasoning_effort = sqlc.arg(preferred_reasoning_effort),
    updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = sqlc.arg(id)
RETURNING *;

-- name: SetCardNotificationsMuted :one
UPDATE cards
SET notifications_muted = sqlc.arg(notifications_muted),
    updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = sqlc.arg(id)
RETURNING *;

-- name: SetCardBuiltInAgentEnabled :one
UPDATE cards
SET builtin_agent_enabled = sqlc.arg(builtin_agent_enabled),
    updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = sqlc.arg(id)
RETURNING *;
