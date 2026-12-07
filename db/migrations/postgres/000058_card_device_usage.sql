-- +goose Up
CREATE TABLE card_device_usage (
    workspace_id uuid NOT NULL,
    card_id uuid NOT NULL,
    attempt_id uuid NOT NULL,
    call_id text NOT NULL,
    device_node_id text NOT NULL,
    device_name text NOT NULL,
    observed_at_us bigint NOT NULL,
    status text NOT NULL CHECK (status IN ('succeeded', 'failed')),
    PRIMARY KEY (workspace_id, card_id, attempt_id, call_id),
    FOREIGN KEY (workspace_id, card_id, attempt_id)
        REFERENCES turn_attempts(workspace_id, card_id, id) ON DELETE CASCADE
);
CREATE INDEX card_device_usage_timeline_idx
    ON card_device_usage (workspace_id, card_id, observed_at_us DESC, attempt_id DESC, call_id DESC);

-- +goose Down
DROP TABLE card_device_usage;
