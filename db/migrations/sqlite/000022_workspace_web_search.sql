-- +goose Up
-- 工作区级联网搜索配置：与模型配置同范围、同权限（工作区所有者管理）。
-- 各服务商密钥只保存 AES-256-GCM 密文；运行时按可信工作区归属解密。
CREATE TABLE workspace_web_search_settings (
    workspace_id TEXT NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    provider_order TEXT NOT NULL DEFAULT 'tavily,exa,firecrawl',
    tavily_key_ciphertext BLOB,
    exa_key_ciphertext BLOB,
    firecrawl_key_ciphertext BLOB,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now')),
    CONSTRAINT workspace_web_search_settings_pkey PRIMARY KEY (workspace_id),
    CONSTRAINT workspace_web_search_settings_workspace_fk
        FOREIGN KEY (workspace_id) REFERENCES workspaces (id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE workspace_web_search_settings;
