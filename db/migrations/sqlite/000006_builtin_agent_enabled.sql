-- +goose Up
ALTER TABLE workspace_agent_settings
    ADD COLUMN builtin_agent_enabled INTEGER NOT NULL DEFAULT 1 CHECK (builtin_agent_enabled IN (0, 1));

-- +goose Down
ALTER TABLE workspace_agent_settings
    DROP COLUMN builtin_agent_enabled;
