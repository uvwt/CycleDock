-- +goose Up
-- 记录设备命令本身报告的耗时（毫秒），0 表示未知；只存数值证据，不存命令内容或输出。
ALTER TABLE card_device_usage ADD COLUMN duration_ms INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE card_device_usage DROP COLUMN duration_ms;
