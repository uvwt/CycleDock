-- +goose Up
-- 工作区级联网搜索配置：与模型配置同范围、同权限（工作区所有者管理）。
-- 各服务商密钥只保存 AES-256-GCM 密文；运行时按可信工作区归属解密，
-- 未配置或关闭的工作区不启用 web_search，也不回落任何全站环境变量密钥。
CREATE TABLE workspace_web_search_settings (
    workspace_id uuid NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    provider_order text NOT NULL DEFAULT 'tavily,exa,firecrawl',
    tavily_key_ciphertext bytea,
    exa_key_ciphertext bytea,
    firecrawl_key_ciphertext bytea,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT workspace_web_search_settings_pkey PRIMARY KEY (workspace_id),
    CONSTRAINT workspace_web_search_settings_workspace_fk
        FOREIGN KEY (workspace_id) REFERENCES workspaces (id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE workspace_web_search_settings;
