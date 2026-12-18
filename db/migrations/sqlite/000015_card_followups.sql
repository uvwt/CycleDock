-- +goose Up
-- 回执后跟进：主聊天收到子任务 Review 回调后，由系统自动登记一条持久跟进项。
CREATE TABLE card_followups (
    id TEXT NOT NULL,
    workspace_id TEXT NOT NULL,
    project_id TEXT NOT NULL,
    supervisor_card_id TEXT NOT NULL,
    source_card_id TEXT NOT NULL,
    confirmation_round INTEGER NOT NULL DEFAULT 0,
    source_turn_id TEXT NOT NULL,
    status TEXT NOT NULL,
    declared_state TEXT NOT NULL DEFAULT '',
    next_step TEXT NOT NULL DEFAULT '',
    owner TEXT NOT NULL DEFAULT '',
    waiting_for TEXT NOT NULL DEFAULT '',
    note TEXT NOT NULL DEFAULT '',
    watcher_id TEXT,
    next_check_at TEXT,
    check_count INTEGER NOT NULL DEFAULT 0,
    last_check_at TEXT,
    notice_pending INTEGER NOT NULL DEFAULT 0 CHECK (notice_pending IN (0, 1)),
    resolved_attempt_id TEXT,
    resolved_at TEXT,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now')),
    CONSTRAINT card_followups_pkey PRIMARY KEY (id),
    CONSTRAINT card_followups_status_check CHECK (status IN ('open', 'waiting', 'awaiting_user', 'settled', 'superseded')),
    -- 与 cards.confirmation_round 同口径：新建卡片从 0 起算，重新进入执行才加一。
    CONSTRAINT card_followups_round_check CHECK (confirmation_round >= 0),
    CONSTRAINT card_followups_check_count_check CHECK (check_count >= 0),
    CONSTRAINT card_followups_round_uq UNIQUE (workspace_id, supervisor_card_id, source_card_id, confirmation_round),
    CONSTRAINT card_followups_workspace_id_fkey FOREIGN KEY (workspace_id) REFERENCES workspaces(id) ON DELETE CASCADE
);

CREATE INDEX card_followups_due_idx
    ON card_followups (workspace_id, status, next_check_at);

-- +goose Down
DROP INDEX card_followups_due_idx;
DROP TABLE card_followups;
