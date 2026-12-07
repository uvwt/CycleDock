-- +goose Up
-- 巡检判定条件保存人与 Agent 共用的一句判定尺度（主要由 AI 拟写）；未配置保持 NULL，不猜测历史卡片的判定口径。
ALTER TABLE cards
    ADD COLUMN checkin_criteria text;

-- +goose Down
ALTER TABLE cards
    DROP COLUMN checkin_criteria;
