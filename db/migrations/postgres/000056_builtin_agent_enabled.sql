-- +goose Up
ALTER TABLE workspace_agent_settings
    ADD COLUMN builtin_agent_enabled boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE workspace_agent_settings
    DROP COLUMN IF EXISTS builtin_agent_enabled;
