import assert from "node:assert/strict";
import test from "node:test";
import { applyCardStreamEvent } from "../src/shared/realtime/cardStreamState.ts";
import {
  computeRevealThrough,
  isLiveReplyPersisted,
  selectPendingReplies,
} from "../src/features/timeline/streamHandoff.ts";

function persistedEvent(id, sequence, overrides = {}) {
  return {
    id,
    sequence,
    attempt_id: overrides.attempt_id ?? "attempt-1",
    message: overrides.message,
  };
}

test("正式消息还没上屏时保留临时流式气泡，不提前撤掉", () => {
  const reply = { id: "gen:call-1", eventID: "event-final" };
  // 落库事件已进入全量时间线，但这一帧还没被逐条放出来。
  const visible = [persistedEvent("event-history", 1)];
  const timeline = [...visible, persistedEvent("event-final", 2)];

  assert.equal(isLiveReplyPersisted(reply, timeline), true);
  // 修复前按全量时间线过滤，临时气泡在这里就消失，正式消息还没上屏 → 空窗。
  assert.equal(selectPendingReplies([reply], timeline).length, 0);
  // 修复后按已上屏事件过滤，临时气泡继续顶着，直到正式消息真正出现。
  assert.deepEqual(selectPendingReplies([reply], visible), [reply]);
});

test("正式消息上屏后临时流式气泡在同一帧让位，只留一份", () => {
  const reply = { id: "gen:call-1", eventID: "event-final" };
  const visible = [
    persistedEvent("event-history", 1),
    persistedEvent("event-final", 2, {
      message: { preview_id: "gen:call-1" },
    }),
  ];
  assert.equal(selectPendingReplies([reply], visible).length, 0);
});

test("没有 preview_id 或已换轮时，落库 eventID 绑定也会立即把正式消息放出", () => {
  const reply = { id: "gen:call-1", eventID: "event-final" };
  const outputs = [{ attemptID: "attempt-next", replies: [reply] }];
  const ordered = [
    persistedEvent("event-history", 1, { attempt_id: "attempt-next" }),
    persistedEvent("event-final", 2, { attempt_id: "attempt-1" }),
  ];
  // 正式消息既没有 preview_id，attempt_id 也已经是上一轮，仍必须立刻放出（sequence = 2）。
  assert.equal(computeRevealThrough(ordered, new Map(), outputs), 2);
});

test("预览 id 命中的落库消息立即放出，其余新事件仍按节奏逐条放出", () => {
  const outputs = [
    { attemptID: "attempt-1", replies: [{ id: "gen:call-1" }] },
  ];
  const ordered = [
    persistedEvent("event-final", 3, {
      attempt_id: "attempt-1",
      message: { preview_id: "gen:call-1" },
    }),
    persistedEvent("event-trailing", 4, { attempt_id: "attempt-1" }),
  ];
  assert.equal(computeRevealThrough(ordered, new Map(), outputs), 3);
});

test("预览原位 key 映射命中的消息同样立即放出", () => {
  const ordered = [
    persistedEvent("event-final", 5, { attempt_id: "attempt-9" }),
  ];
  const previewKeys = new Map([["event-final", "gen:call-1"]]);
  assert.equal(computeRevealThrough(ordered, previewKeys, []), 5);
});

test("下一轮开始时，已提交但正式事件还没上屏的流式气泡继续保留，不出现空窗", () => {
  let live = applyCardStreamEvent(null, "attempt.started", {
    attempt_id: "attempt-1",
  });
  live = applyCardStreamEvent(live, "reply.preview", {
    attempt_id: "attempt-1",
    reply_id: "preview-live",
    order: 1,
    text: "日志已核对：最近 24 小时没有新的错误。",
  });
  live = applyCardStreamEvent(live, "reply.committed", {
    attempt_id: "attempt-1",
    reply_id: "preview-live",
    event_id: "event-live-final",
  });
  // 下一轮开始，但上一轮正式消息因为时间线刷新延迟还没进事件列表。
  live = applyCardStreamEvent(live, "attempt.started", {
    attempt_id: "attempt-next",
  });
  const carried = live.previous[0].replies[0];
  assert.equal(carried.id, "preview-live");
  assert.equal(carried.eventID, "event-live-final");
  // 已提交的正文不能标成失败（否则会显示「消息未发送」）。
  assert.equal(carried.failed, undefined);
  // 正式事件还没上屏时，原气泡继续顶着。
  assert.equal(selectPendingReplies(live.previous[0].replies, []).length, 1);
  // 正式事件一上屏就撤掉临时气泡，只留一份。
  assert.equal(
    selectPendingReplies(live.previous[0].replies, [
      persistedEvent("event-live-final", 4),
    ]).length,
    0,
  );
});

test("未提交就被下一轮接替的流式气泡仍按失败保留", () => {
  let live = applyCardStreamEvent(null, "attempt.started", {
    attempt_id: "attempt-1",
  });
  live = applyCardStreamEvent(live, "reply.preview", {
    attempt_id: "attempt-1",
    reply_id: "preview-draft",
    order: 1,
    text: "未提交的正文",
  });
  live = applyCardStreamEvent(live, "attempt.started", {
    attempt_id: "attempt-next",
  });
  assert.equal(live.previous[0].replies[0].failed, true);
});
