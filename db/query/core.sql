-- name: CreateWorkspace :one
INSERT INTO workspaces (id, name)
VALUES ($1, $2)
RETURNING *;

-- name: CreateSource :one
INSERT INTO sources (id, workspace_id, kind, name)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: CreateProject :one
INSERT INTO projects (id, workspace_id, name, description)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: CreateCard :one
INSERT INTO cards (
    id, workspace_id, project_id, kind, title, description,
    discussion_state, todo_state, ongoing_state, source_discussion_id,
    required_confirmations, created_by_source_id, preferred_model_route_id,
    builtin_agent_enabled
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
RETURNING *;

-- name: GetCard :one
SELECT *
FROM cards
WHERE workspace_id = $1 AND id = $2;

-- name: GetSource :one
SELECT *
FROM sources
WHERE workspace_id = $1 AND id = $2;

-- name: ListCardEvents :many
SELECT *
FROM events
WHERE workspace_id = $1 AND card_id = $2
ORDER BY sequence;

-- name: LatestCheckin :one
SELECT e.*
FROM events e
JOIN cards c
  ON c.workspace_id = e.workspace_id
  AND c.id = e.card_id
WHERE e.workspace_id = $1
  AND e.card_id = $2
  AND e.event_type = 'checkin'
  -- 关闭健康巡检的卡片不再对外返回任何巡检结论；历史事件本身仍然保留在库里。
  AND NOT c.checkin_disabled
ORDER BY e.sequence DESC
LIMIT 1;
