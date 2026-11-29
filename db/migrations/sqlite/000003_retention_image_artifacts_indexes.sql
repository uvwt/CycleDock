-- +goose Up
-- 移除 agent_artifacts_retention_idx 原有的 WHERE mime_type NOT LIKE 'image/%' 局部条件，
-- 使已完结/归档卡片和活跃卡片的过期 image/* 工具产物清理都能命中会话维度的保留索引。
DROP INDEX IF EXISTS agent_artifacts_retention_idx;

CREATE INDEX agent_artifacts_retention_idx
    ON agent_artifacts (app_name, user_id, session_id, created_at);

-- 加速按 app_name + created_at 扫描所有过期工具产物（含未触发 compaction 的活跃卡片旧 image/* 产物兜底清理）。
CREATE INDEX agent_artifacts_created_at_idx
    ON agent_artifacts (app_name, created_at);

-- +goose Down
DROP INDEX IF EXISTS agent_artifacts_created_at_idx;
DROP INDEX IF EXISTS agent_artifacts_retention_idx;

CREATE INDEX agent_artifacts_retention_idx
    ON agent_artifacts (app_name, user_id, session_id, created_at)
    WHERE (mime_type NOT LIKE 'image/%');
