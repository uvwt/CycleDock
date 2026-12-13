-- +goose Up
-- 模型路由新增思考强度档位：空字符串表示“跟随模型默认”，不强制任何等级。
-- 合法档位与请求侧的生成方式在应用层校验（internal/httpapi/model_reasoning.go、internal/modelclient/reasoning.go）。
ALTER TABLE workspace_model_routes
    ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE workspace_model_routes
    DROP COLUMN reasoning_effort;
