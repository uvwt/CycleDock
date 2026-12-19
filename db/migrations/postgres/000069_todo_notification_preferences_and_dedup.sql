-- +goose Up
-- Todo 完成/待验收通知默认关闭：workspace 级默认偏好；卡片可用 todo_notification_mode 显式覆盖。
-- 'default' 表示跟随 workspace 默认（未设置时为关闭），不改变已有卡片静音与优先级配置。
ALTER TABLE cards
    ADD COLUMN todo_notification_mode text NOT NULL DEFAULT 'default'
    CHECK (todo_notification_mode IN ('default', 'on', 'off'));

CREATE TABLE workspace_notification_settings (
    workspace_id uuid PRIMARY KEY,
    todo_completion_notifications_enabled boolean NOT NULL DEFAULT false,
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT workspace_notification_settings_workspace_fk
        FOREIGN KEY (workspace_id) REFERENCES workspaces (id) ON DELETE CASCADE
);

-- 同一次触发的跨通道投递账本：外部主推与 WebPush 最多成功送达一次；先由 WebPush 占位等待外部通道。
CREATE TABLE card_notification_deliveries (
    workspace_id uuid NOT NULL,
    card_id uuid NOT NULL,
    trigger_key text NOT NULL,
    external_status text NOT NULL DEFAULT 'pending'
        CHECK (external_status IN ('pending', 'claimed', 'delivered', 'failed', 'skipped')),
    external_channel_id uuid,
    external_claimed_at timestamp with time zone,
    external_delivered_at timestamp with time zone,
    external_attempts integer NOT NULL DEFAULT 0,
    webpush_status text NOT NULL DEFAULT 'pending'
        CHECK (webpush_status IN ('pending', 'claimed', 'delivered')),
    webpush_claimed_at timestamp with time zone,
    webpush_delivered_at timestamp with time zone,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, card_id, trigger_key),
    CONSTRAINT card_notification_deliveries_card_fk
        FOREIGN KEY (workspace_id, card_id) REFERENCES cards (workspace_id, id) ON DELETE CASCADE
);
CREATE INDEX card_notification_deliveries_created_idx
    ON card_notification_deliveries (created_at);

-- +goose Down
DROP INDEX IF EXISTS card_notification_deliveries_created_idx;
DROP TABLE IF EXISTS card_notification_deliveries;
DROP TABLE IF EXISTS workspace_notification_settings;
ALTER TABLE cards
    DROP COLUMN IF EXISTS todo_notification_mode;
