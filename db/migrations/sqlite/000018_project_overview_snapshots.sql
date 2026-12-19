-- +goose Up
-- 首页「概要」AI 快照：按 Workspace + Project 缓存最近一次结构化摘要与生成状态。
-- 该表只保存 AI 方案与生成时间；来源事实、可见性和权限在读取时由程序按当前数据重新校验。
CREATE TABLE project_overview_snapshots (
    workspace_id TEXT NOT NULL,
    project_id TEXT NOT NULL,
    computed_fingerprint TEXT NOT NULL DEFAULT '',
    attempt_fingerprint TEXT NOT NULL DEFAULT '',
    error_code TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    items_json TEXT NOT NULL DEFAULT '[]',
    routine_json TEXT NOT NULL DEFAULT '[]',
    generated_at TIMESTAMP,
    attempted_at TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (workspace_id, project_id),
    CONSTRAINT project_overview_snapshots_project_fk
        FOREIGN KEY (workspace_id, project_id)
        REFERENCES projects (workspace_id, id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE IF EXISTS project_overview_snapshots;
