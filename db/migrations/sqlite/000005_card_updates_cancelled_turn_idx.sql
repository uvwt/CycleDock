-- +goose Up
-- 与 PostgreSQL 000055 对齐：加速工作区卡片快照查询已取消 Turn 的最新时间。
CREATE INDEX card_turns_workspace_cancelled_idx
    ON card_turns (workspace_id, card_id, cancelled_at DESC)
    WHERE cancelled_at IS NOT NULL;

-- +goose Down
DROP INDEX card_turns_workspace_cancelled_idx;
