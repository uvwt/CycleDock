-- +goose Up
ALTER TABLE cards
    ADD COLUMN todo_notification_mode TEXT NOT NULL DEFAULT 'default'
    CHECK (todo_notification_mode IN ('default', 'on', 'off'));

CREATE TABLE workspace_notification_settings (
    workspace_id TEXT NOT NULL,
    todo_completion_notifications_enabled BOOLEAN NOT NULL DEFAULT 0,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (workspace_id),
    CONSTRAINT workspace_notification_settings_workspace_fk
        FOREIGN KEY (workspace_id) REFERENCES workspaces (id) ON DELETE CASCADE
);

CREATE TABLE card_notification_deliveries (
    workspace_id TEXT NOT NULL,
    card_id TEXT NOT NULL,
    trigger_key TEXT NOT NULL,
    external_status TEXT NOT NULL DEFAULT 'pending'
        CHECK (external_status IN ('pending', 'claimed', 'delivered', 'failed', 'skipped')),
    external_channel_id TEXT,
    external_claimed_at TIMESTAMP,
    external_delivered_at TIMESTAMP,
    external_attempts INTEGER NOT NULL DEFAULT 0,
    webpush_status TEXT NOT NULL DEFAULT 'pending'
        CHECK (webpush_status IN ('pending', 'claimed', 'delivered')),
    webpush_claimed_at TIMESTAMP,
    webpush_delivered_at TIMESTAMP,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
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
