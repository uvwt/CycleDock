-- +goose Up
-- 模型路由新增手填思考档位：空字符串表示跟随自动识别（上游 /models 声明或后缀校验探测）。
ALTER TABLE workspace_model_routes
    ADD COLUMN reasoning_levels_manual TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE workspace_model_routes
    DROP COLUMN reasoning_levels_manual;
