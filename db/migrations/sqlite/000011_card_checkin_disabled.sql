-- +goose Up
-- 按卡片关闭健康巡检：关闭后该卡不再对外暴露健康状态，check_in 写入直接拒绝。
-- 默认 0 保持原有巡检行为，历史已产生的巡检记录不删除、不回填。
ALTER TABLE cards
    ADD COLUMN checkin_disabled INTEGER NOT NULL DEFAULT 0 CHECK (checkin_disabled IN (0, 1));

-- +goose Down
ALTER TABLE cards
    DROP COLUMN checkin_disabled;
