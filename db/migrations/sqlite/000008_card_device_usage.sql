-- +goose Up
CREATE TABLE card_device_usage (
    workspace_id TEXT NOT NULL,
    card_id TEXT NOT NULL,
    attempt_id TEXT NOT NULL,
    call_id TEXT NOT NULL,
    device_node_id TEXT NOT NULL,
    device_name TEXT NOT NULL,
    observed_at_us INTEGER NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('succeeded', 'failed')),
    PRIMARY KEY (workspace_id, card_id, attempt_id, call_id),
    FOREIGN KEY (workspace_id, card_id, attempt_id)
        REFERENCES turn_attempts(workspace_id, card_id, id) ON DELETE CASCADE
);
CREATE INDEX card_device_usage_timeline_idx
    ON card_device_usage (workspace_id, card_id, observed_at_us DESC, attempt_id DESC, call_id DESC);

-- +goose Down
DROP TABLE card_device_usage;
