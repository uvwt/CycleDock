-- +goose Up
-- 未送达通知记录表：微信 iLink 主动推送因本地额度用尽或平台拒绝而未能送达时，
-- 通知不再被静默跳过，而是保留「暂时等待 / 最终未送达」状态与原因，供通道界面如实展示。
-- (workspace_id, channel_id, notice_key) 唯一：同一批积压重复重试只更新同一条记录。
CREATE TABLE remote_channel_undelivered_notices (
    id TEXT NOT NULL,
    workspace_id TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    notice_key TEXT NOT NULL CHECK (trim(notice_key) <> ''),
    status TEXT NOT NULL CHECK (status IN ('waiting', 'undelivered')),
    reason TEXT NOT NULL CHECK (reason IN ('quota_exhausted', 'platform_throttled', 'delivery_failed')),
    label TEXT NOT NULL DEFAULT '',
    item_count INTEGER NOT NULL DEFAULT 1 CHECK (item_count >= 1),
    important INTEGER NOT NULL DEFAULT 0,
    attempts INTEGER NOT NULL DEFAULT 1 CHECK (attempts >= 1),
    next_retry_at TEXT,
    first_failed_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now')),
    last_failed_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now')),
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now')),
    CONSTRAINT remote_channel_undelivered_notices_pkey PRIMARY KEY (id),
    CONSTRAINT remote_channel_undelivered_notices_key UNIQUE (workspace_id, channel_id, notice_key),
    CONSTRAINT remote_channel_undelivered_notices_channel_fk FOREIGN KEY (workspace_id, channel_id)
        REFERENCES remote_channels(workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX remote_channel_undelivered_notices_channel_idx
    ON remote_channel_undelivered_notices (workspace_id, channel_id, status, last_failed_at DESC);

-- +goose Down
DROP TABLE IF EXISTS remote_channel_undelivered_notices;
