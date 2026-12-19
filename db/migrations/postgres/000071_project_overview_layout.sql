-- +goose Up
-- 首页「概要」AI 编排布局：保存模型从受控组件目录里选出的模块顺序与重点。
-- 这里只存 AI 引用（组件/强调级别/短标题/条目 ID/动作 ID）；真实状态、数量、来源与权限在读取时按当前数据重新解析。
ALTER TABLE project_overview_snapshots
    ADD COLUMN layout_json text NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE project_overview_snapshots
    DROP COLUMN IF EXISTS layout_json;
