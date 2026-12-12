-- +goose Up
-- 按卡片关闭健康巡检：关闭后该卡不再对外暴露健康状态，check_in 写入直接拒绝。
-- 默认 false 保持原有巡检行为，历史已产生的巡检记录不删除、不回填。
ALTER TABLE cards
    ADD COLUMN checkin_disabled boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE cards
    DROP COLUMN IF EXISTS checkin_disabled;
