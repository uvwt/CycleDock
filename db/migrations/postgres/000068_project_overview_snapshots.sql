-- +goose Up
-- 首页「概要」AI 快照：按 Workspace + Project 缓存最近一次结构化摘要与生成状态。
-- 该表只保存 AI 方案与生成时间；来源事实、可见性和权限在读取时由程序按当前数据重新校验。
CREATE TABLE project_overview_snapshots (
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    computed_fingerprint text NOT NULL DEFAULT '',
    attempt_fingerprint text NOT NULL DEFAULT '',
    error_code text NOT NULL DEFAULT '',
    summary text NOT NULL DEFAULT '',
    items_json text NOT NULL DEFAULT '[]',
    routine_json text NOT NULL DEFAULT '[]',
    generated_at timestamp with time zone,
    attempted_at timestamp with time zone,
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, project_id),
    CONSTRAINT project_overview_snapshots_project_fk
        FOREIGN KEY (workspace_id, project_id)
        REFERENCES projects (workspace_id, id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE IF EXISTS project_overview_snapshots;
