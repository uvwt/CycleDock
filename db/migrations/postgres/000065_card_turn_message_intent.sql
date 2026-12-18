-- +goose Up
-- 追加工作要求与普通追问必须在入队时显式区分（由工具契约传入，不靠服务端猜文本）：
-- append_work 会开启新的确认轮次，让旧轮次已记录的确认失效；follow_up 不产生任何状态副作用。
-- 放在 card_turns 上而不是只放事件上，是因为验收保护要按“Turn 入队先后”判断，
-- 卡片当前是否有 Turn 在跑、消息有没有排队都不能作为判定依据。
ALTER TABLE card_turns
    ADD COLUMN message_intent text NOT NULL DEFAULT 'follow_up'
        CHECK (message_intent IN ('follow_up', 'append_work'));

-- +goose Down
ALTER TABLE card_turns
    DROP COLUMN message_intent;
