-- +goose Up
-- 首页概要的连续失败计数：退避按失败次数指数升级，
-- 失败后即使事实指纹继续变化也不会退化成每轮都重试。
ALTER TABLE project_overview_snapshots
    ADD COLUMN failure_count integer NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE project_overview_snapshots
    DROP COLUMN failure_count;
