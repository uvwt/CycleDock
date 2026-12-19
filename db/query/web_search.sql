-- name: GetWorkspaceWebSearchSettings :one
SELECT *
FROM workspace_web_search_settings
WHERE workspace_id = sqlc.arg(workspace_id);

-- name: EnsureWorkspaceWebSearchSettings :exec
INSERT INTO workspace_web_search_settings (workspace_id, enabled, provider_order)
VALUES (sqlc.arg(workspace_id), sqlc.arg(enabled), sqlc.arg(provider_order))
ON CONFLICT (workspace_id) DO UPDATE
SET enabled = EXCLUDED.enabled,
    provider_order = EXCLUDED.provider_order,
    updated_at = now();

-- name: SetWorkspaceWebSearchKey :exec
UPDATE workspace_web_search_settings
SET tavily_key_ciphertext = CASE WHEN sqlc.arg(provider) = 'tavily' THEN sqlc.narg(ciphertext) ELSE tavily_key_ciphertext END,
    exa_key_ciphertext = CASE WHEN sqlc.arg(provider) = 'exa' THEN sqlc.narg(ciphertext) ELSE exa_key_ciphertext END,
    firecrawl_key_ciphertext = CASE WHEN sqlc.arg(provider) = 'firecrawl' THEN sqlc.narg(ciphertext) ELSE firecrawl_key_ciphertext END,
    updated_at = now()
WHERE workspace_id = sqlc.arg(workspace_id);
