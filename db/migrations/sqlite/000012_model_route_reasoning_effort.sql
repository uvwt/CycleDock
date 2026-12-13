-- +goose Up
-- 模型路由新增思考强度档位：空字符串表示“跟随模型默认”，不强制任何等级。
-- 同时把「哪些档位可用」和「档位怎么下发」在保存时解析好落库：
-- 发请求只读这里的结论，不再依赖会过期或冷启动后为空的 /models 缓存。
-- 合法档位与请求侧的生成方式在应用层校验（internal/httpapi/model_reasoning.go、internal/modelclient/reasoning.go）。
ALTER TABLE workspace_model_routes
    ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT '';
ALTER TABLE workspace_model_routes
    ADD COLUMN reasoning_levels TEXT NOT NULL DEFAULT '';
ALTER TABLE workspace_model_routes
    ADD COLUMN reasoning_levels_source TEXT NOT NULL DEFAULT '';
ALTER TABLE workspace_model_routes
    ADD COLUMN reasoning_delivery TEXT NOT NULL DEFAULT '';

-- 卡片（即持久 Agent Session）的会话级思考强度覆盖：空字符串表示跟随路由默认。
ALTER TABLE cards
    ADD COLUMN preferred_reasoning_effort TEXT NOT NULL DEFAULT '';

-- 每条 Turn 入队时把当时的档位定格下来：排队、重试都只认入队时的值。
ALTER TABLE card_turns
    ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE card_turns
    DROP COLUMN reasoning_effort;
ALTER TABLE cards
    DROP COLUMN preferred_reasoning_effort;
ALTER TABLE workspace_model_routes
    DROP COLUMN reasoning_delivery;
ALTER TABLE workspace_model_routes
    DROP COLUMN reasoning_levels_source;
ALTER TABLE workspace_model_routes
    DROP COLUMN reasoning_levels;
ALTER TABLE workspace_model_routes
    DROP COLUMN reasoning_effort;
