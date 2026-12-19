-- +goose Up
-- 未送达通知记录表：微信 iLink 主动推送因本地额度用尽或平台拒绝而未能送达时，
-- 通知不再被静默跳过，而是保留「暂时等待 / 最终未送达」状态与原因，供通道界面如实展示，
-- 避免把失败误报成功，也避免把同一批积压反复重发造成刷屏。
-- (workspace_id, channel_id, notice_key) 唯一：同一批积压重复重试只更新同一条记录。
CREATE TABLE remote_channel_undelivered_notices (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    channel_id uuid NOT NULL,
    notice_key text NOT NULL CHECK (btrim(notice_key) <> ''::text),
    status text NOT NULL CHECK (status = ANY (ARRAY['waiting'::text, 'undelivered'::text])),
    reason text NOT NULL CHECK (reason = ANY (ARRAY[
        'quota_exhausted'::text, 'platform_throttled'::text, 'delivery_failed'::text
    ])),
    label text NOT NULL DEFAULT ''::text,
    item_count integer NOT NULL DEFAULT 1 CHECK (item_count >= 1),
    important boolean NOT NULL DEFAULT false,
    attempts integer NOT NULL DEFAULT 1 CHECK (attempts >= 1),
    next_retry_at timestamp with time zone,
    first_failed_at timestamp with time zone NOT NULL DEFAULT now(),
    last_failed_at timestamp with time zone NOT NULL DEFAULT now(),
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT remote_channel_undelivered_notices_key UNIQUE (workspace_id, channel_id, notice_key),
    CONSTRAINT remote_channel_undelivered_notices_channel_fk FOREIGN KEY (workspace_id, channel_id)
        REFERENCES remote_channels(workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX remote_channel_undelivered_notices_channel_idx
    ON remote_channel_undelivered_notices (workspace_id, channel_id, status, last_failed_at DESC);

-- +goose Down
DROP TABLE IF EXISTS remote_channel_undelivered_notices;
