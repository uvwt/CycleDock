-- +goose Up
-- 巡检判定条件：人工与 Agent 共用的一句判定尺度，未配置保持 NULL。
ALTER TABLE cards
    ADD COLUMN checkin_criteria TEXT;

-- +goose Down
ALTER TABLE cards
    DROP COLUMN checkin_criteria;
