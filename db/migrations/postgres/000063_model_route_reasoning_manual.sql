-- +goose Up
-- 模型路由新增手填思考档位：空字符串表示跟随自动识别（上游 /models 声明或后缀校验探测）。
-- 手填优先于自动识别；reasoning_levels / reasoning_levels_source 只保存自动识别的快照，
-- 这样手填清空后还能回到自动结果。
ALTER TABLE workspace_model_routes
    ADD COLUMN reasoning_levels_manual text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE workspace_model_routes
    DROP COLUMN reasoning_levels_manual;
