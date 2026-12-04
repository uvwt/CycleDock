-- +goose Up
ALTER TABLE cards
    ADD COLUMN builtin_agent_enabled boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE cards
    DROP COLUMN IF EXISTS builtin_agent_enabled;
