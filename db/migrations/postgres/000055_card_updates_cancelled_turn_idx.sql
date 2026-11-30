-- +goose Up
-- 工作区卡片快照查询仅关心已取消 Turn 的最新时间；
-- 绝大多数 Turn 未被取消，补齐部分索引即可避免按工作区扫描全部历史 Turn。
CREATE INDEX card_turns_workspace_cancelled_idx
    ON card_turns (workspace_id, card_id, cancelled_at DESC)
    WHERE cancelled_at IS NOT NULL;

-- +goose Down
DROP INDEX card_turns_workspace_cancelled_idx;
