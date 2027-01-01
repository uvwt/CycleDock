-- +goose Up
-- 手动刷新的生成租约：记录本次生成开始的时间。
-- 有了它，同一项目的手动连点、跨标签页刷新和后台自动扫描
-- 才能在数据库层收敛成一次模型调用，而不是排队或重复生成。
ALTER TABLE project_overview_snapshots
    ADD COLUMN attempt_started_at timestamptz NULL;

-- +goose Down
ALTER TABLE project_overview_snapshots
    DROP COLUMN attempt_started_at;
