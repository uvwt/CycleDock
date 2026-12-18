-- +goose Up
-- 回执后跟进：主聊天收到子任务 Review 回调后，由系统自动登记一条持久跟进项。
-- 这张表只记录「是否已交代后续、下一次什么时候核查、证据是否核实」，
-- 不复制卡片 Review/Done 状态机，也不引入 Git 专用字段或用户待办清单。
CREATE TABLE card_followups (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id uuid NOT NULL,
    supervisor_card_id uuid NOT NULL,
    source_card_id uuid NOT NULL,
    confirmation_round bigint NOT NULL DEFAULT 0,
    source_turn_id uuid NOT NULL,
    status text NOT NULL,
    declared_state text NOT NULL DEFAULT ''::text,
    next_step text NOT NULL DEFAULT ''::text,
    owner text NOT NULL DEFAULT ''::text,
    waiting_for text NOT NULL DEFAULT ''::text,
    note text NOT NULL DEFAULT ''::text,
    watcher_id uuid,
    next_check_at timestamp with time zone,
    check_count integer NOT NULL DEFAULT 0,
    last_check_at timestamp with time zone,
    notice_pending boolean NOT NULL DEFAULT false,
    resolved_attempt_id uuid,
    resolved_at timestamp with time zone,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT card_followups_status_check CHECK (
        status = ANY (ARRAY['open'::text, 'waiting'::text, 'awaiting_user'::text, 'settled'::text, 'superseded'::text])
    ),
    -- 与 cards.confirmation_round 同口径：新建卡片从 0 起算，重新进入执行才加一。
    CONSTRAINT card_followups_round_check CHECK (confirmation_round >= 0),
    CONSTRAINT card_followups_check_count_check CHECK (check_count >= 0),
    -- 同一个子任务在同一主聊天的同一确认轮次只能有一条跟进项；新一轮 Review 走新的轮次。
    CONSTRAINT card_followups_round_uq UNIQUE (workspace_id, supervisor_card_id, source_card_id, confirmation_round)
);

-- 维护循环按 (workspace, status, next_check_at) 找到期项。
CREATE INDEX card_followups_due_idx
    ON card_followups (workspace_id, status, next_check_at);

-- +goose Down
DROP INDEX card_followups_due_idx;
DROP TABLE card_followups;
