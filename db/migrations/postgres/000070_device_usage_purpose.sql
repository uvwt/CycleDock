-- +goose Up
-- 记录模型在关键节点写下的「这一步为什么做」：设备执行记录与工具审批各加一列，旧记录为空串。
ALTER TABLE card_device_usage ADD COLUMN purpose text NOT NULL DEFAULT '';
ALTER TABLE card_tool_approvals ADD COLUMN purpose text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE card_tool_approvals DROP COLUMN purpose;
ALTER TABLE card_device_usage DROP COLUMN purpose;
