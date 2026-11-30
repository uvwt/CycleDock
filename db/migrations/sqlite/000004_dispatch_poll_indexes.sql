-- +goose Up
-- 与 PostgreSQL 000054 对齐：覆盖远程通道增量变更查询以及调度器/审批热点部分索引。
CREATE INDEX events_workspace_created_idx
    ON events (workspace_id, created_at);

CREATE INDEX turn_attempts_workspace_updated_idx
    ON turn_attempts (workspace_id, updated_at);

CREATE INDEX card_tool_approvals_workspace_updated_idx
    ON card_tool_approvals (workspace_id, updated_at);

CREATE INDEX card_schedules_workspace_due_idx
    ON card_schedules (workspace_id, next_trigger_at)
    WHERE enabled AND archived_at IS NULL;

CREATE INDEX turn_attempts_running_lease_idx
    ON turn_attempts (lease_expires_at, workspace_id)
    WHERE status = 'running' AND lease_expires_at IS NOT NULL;

CREATE INDEX turn_attempts_runner_queued_idx
    ON turn_attempts (workspace_id, runner_source_id)
    WHERE status = 'queued';

CREATE INDEX card_tool_approvals_pending_idx
    ON card_tool_approvals (workspace_id, card_id, created_at DESC)
    WHERE status = 'pending';

-- +goose Down
DROP INDEX card_tool_approvals_pending_idx;
DROP INDEX turn_attempts_runner_queued_idx;
DROP INDEX turn_attempts_running_lease_idx;
DROP INDEX card_schedules_workspace_due_idx;
DROP INDEX card_tool_approvals_workspace_updated_idx;
DROP INDEX turn_attempts_workspace_updated_idx;
DROP INDEX events_workspace_created_idx;
