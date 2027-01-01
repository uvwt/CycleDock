import assert from "node:assert/strict";
import test from "node:test";
import {
  buildFocusSummary,
  buildMutedHumanReplyFocus,
  getCardFocusReason,
  getCardVisualStatus,
  getFocusCardVisualStatus,
  getKindVisualStatus,
  resolveQuickSwitcherFocusMessage,
} from "../src/shared/lib/card-focus.ts";
import {
  resolveInitialReadTargetSequence,
  shouldDeferStayAutoRead,
} from "../src/features/timeline/unreadDivider.ts";

let nextID = 1;
function makeCard(overrides = {}) {
  const id = overrides.id ?? `card-${nextID++}`;
  return {
    id,
    project_id: "project-1",
    kind: "todo",
    title: id,
    description: "",
    todo_state: "working",
    notifications_muted: true,
    builtin_agent_enabled: true,
    checkin_disabled: false,
    created_at: "2026-12-20T08:00:00Z",
    updated_at: "2026-12-20T08:00:00Z",
    ...overrides,
  };
}

test("免打扰卡只认人工 Turn 的真实 running，排队与自动来源都不进入焦点", () => {
  const humanRunning = makeCard({
    current_attempt_status: "running",
    current_attempt_turn_source: "human",
  });
  assert.equal(getCardFocusReason(humanRunning), "answering");
  assert.equal(getFocusCardVisualStatus(humanRunning), "answering");

  const humanQueued = makeCard({
    current_attempt_status: "queued",
    current_attempt_turn_source: "human",
  });
  assert.equal(getCardFocusReason(humanQueued), null);
  assert.equal(getFocusCardVisualStatus(humanQueued), "idle");

  for (const source of ["schedule", "system", "trigger"]) {
    const autoRunning = makeCard({
      current_attempt_status: "running",
      current_attempt_turn_source: source,
    });
    assert.equal(getCardFocusReason(autoRunning), null, `${source} running`);
    assert.equal(getFocusCardVisualStatus(autoRunning), "idle", `${source} visual`);
  }

  // 仅处于 Working / Active 但没有真实 running 的卡不算运行焦点。
  const workingOnly = makeCard({ kind: "todo", todo_state: "working" });
  assert.equal(getCardFocusReason(workingOnly), null);
  const activeOngoing = makeCard({ kind: "ongoing", ongoing_state: "active" });
  assert.equal(getCardFocusReason(activeOngoing), null);

  const summary = buildFocusSummary([humanRunning, humanQueued]);
  assert.equal(summary.answeringCount, 1);
  assert.deepEqual(summary.cards.map((card) => card.id), [humanRunning.id]);
  assert.equal(summary.highestVisualStatus, "answering");
});

test("免打扰卡人工轮次未读回复保留 unread 焦点并给出精确定位", () => {
  const card = makeCard({
    unread: true,
    unread_human_reply_event_id: "evt-human-reply",
    unread_human_reply_sequence: 5,
    latest_message_sequence: 8,
  });
  assert.equal(getCardFocusReason(card), "unread");
  assert.equal(getFocusCardVisualStatus(card), "unread");
  assert.deepEqual(buildMutedHumanReplyFocus(card), {
    eventID: "evt-human-reply",
    sequence: 5,
    readThroughSequence: 5,
  });

  // 人工回复读完后，仅有自动未读（整卡 unread 仍 true）不再占焦点。
  const afterReadOnlyAutoUnread = makeCard({
    unread: true,
    marked_unread: false,
    latest_message_sequence: 8,
    last_read_message_sequence: 5,
  });
  assert.equal(getCardFocusReason(afterReadOnlyAutoUnread), null);
  assert.equal(buildMutedHumanReplyFocus(afterReadOnlyAutoUnread), null);

  // 自动/系统回复没有人工回复字段，即使整卡未读也不占焦点。
  const autoUnread = makeCard({
    unread: true,
    latest_message_sequence: 9,
    last_read_message_sequence: 0,
  });
  assert.equal(getCardFocusReason(autoUnread), null);
  assert.equal(getFocusCardVisualStatus(autoUnread), "idle");
});

test("人工回复未读后又有自动运行或新报告时仍优先展示并定位人工回复", () => {
  const card = makeCard({
    current_attempt_status: "running",
    current_attempt_turn_source: "system",
    unread: true,
    unread_human_reply_event_id: "evt-human-reply",
    unread_human_reply_sequence: 5,
    latest_message_sequence: 8,
  });
  assert.equal(getCardFocusReason(card), "unread");
  assert.deepEqual(buildMutedHumanReplyFocus(card), {
    eventID: "evt-human-reply",
    sequence: 5,
    readThroughSequence: 5,
  });

  const humanRunningWithUnread = makeCard({
    current_attempt_status: "running",
    current_attempt_turn_source: "human",
    unread_human_reply_event_id: "evt-human-reply",
    unread_human_reply_sequence: 5,
  });
  assert.equal(getCardFocusReason(humanRunningWithUnread), "answering");
});

test("免打扰卡保留审批、巡检异常/需留意、置顶的豁免和优先级且不重复列卡", () => {
  const approval = makeCard({
    pending_tool_approval_count: 1,
    current_attempt_status: "running",
    current_attempt_turn_source: "human",
    unread_human_reply_event_id: "evt-human-reply",
    unread_human_reply_sequence: 5,
    pinned_at: "2026-12-19T08:00:00Z",
  });
  assert.equal(getCardFocusReason(approval), "approval");
  assert.equal(getFocusCardVisualStatus(approval), "approval");

  const critical = makeCard({
    kind: "ongoing",
    ongoing_state: "active",
    health: "critical",
    current_attempt_status: "running",
    current_attempt_turn_source: "human",
    unread_human_reply_event_id: "evt-human-reply",
    unread_human_reply_sequence: 5,
  });
  assert.equal(getCardFocusReason(critical), "critical");
  assert.equal(getFocusCardVisualStatus(critical), "critical");

  const warning = makeCard({
    kind: "ongoing",
    ongoing_state: "active",
    health: "warning",
    pinned_at: "2026-12-19T08:00:00Z",
  });
  assert.equal(getCardFocusReason(warning), "warning");
  assert.equal(getFocusCardVisualStatus(warning), "warning");

  const pinned = makeCard({
    pinned_at: "2026-12-19T08:00:00Z",
    unread: true,
    current_attempt_status: "running",
    current_attempt_turn_source: "schedule",
  });
  assert.equal(getCardFocusReason(pinned), "pinned");
  assert.equal(getFocusCardVisualStatus(pinned), "idle");

  const pinnedArchived = makeCard({
    kind: "discussion",
    discussion_state: "archived",
    todo_state: undefined,
    pinned_at: "2026-12-19T08:00:00Z",
  });
  assert.equal(getCardFocusReason(pinnedArchived), null);

  const mutedHumanReplyOnArchived = makeCard({
    kind: "discussion",
    discussion_state: "archived",
    todo_state: undefined,
    unread_human_reply_event_id: "evt-human-reply",
    unread_human_reply_sequence: 5,
  });
  assert.equal(getCardFocusReason(mutedHumanReplyOnArchived), null);

  const summary = buildFocusSummary([approval, critical, warning, pinned]);
  assert.equal(summary.cards.length, 4);
  assert.equal(new Set(summary.cards.map((card) => card.id)).size, 4);
  assert.deepEqual(
    summary.cards.map((card) => card.id),
    [approval.id, critical.id, warning.id, pinned.id],
  );
});

test("入口分类角标仍不因免打扰卡的人工运行或人工未读恢复提醒", () => {
  const cards = [
    makeCard({
      kind: "todo",
      current_attempt_status: "running",
      current_attempt_turn_source: "human",
    }),
    makeCard({
      kind: "todo",
      unread_human_reply_event_id: "evt-human-reply",
      unread_human_reply_sequence: 5,
    }),
  ];
  assert.equal(getKindVisualStatus(cards, "todo"), "idle");

  const withApproval = [
    ...cards,
    makeCard({ kind: "todo", pending_tool_approval_count: 1 }),
  ];
  assert.equal(getKindVisualStatus(withApproval, "todo"), "approval");
});

test("非免打扰卡的现有运行、未读与立即执行语义保持不变", () => {
  const queuedHuman = makeCard({
    notifications_muted: false,
    current_attempt_status: "queued",
    current_attempt_turn_source: "human",
  });
  assert.equal(getCardFocusReason(queuedHuman), "answering");
  assert.equal(getCardVisualStatus(queuedHuman), "answering");

  const autoRunning = makeCard({
    notifications_muted: false,
    current_attempt_status: "running",
    current_attempt_turn_source: "schedule",
  });
  assert.equal(getCardFocusReason(autoRunning), "answering");

  const plainUnread = makeCard({
    notifications_muted: false,
    unread: true,
  });
  assert.equal(getCardFocusReason(plainUnread), "unread");
  assert.equal(buildMutedHumanReplyFocus(plainUnread), null);

  const mutedHuman = makeCard({
    notifications_muted: true,
    current_attempt_status: "running",
    current_attempt_turn_source: "human",
  });
  assert.equal(getCardFocusReason(mutedHuman), "answering");
});

test("定位人工回复时首次已读只读到该回复序号，停留翻旧消息期间不自动清后续消息", () => {
  assert.equal(resolveInitialReadTargetSequence(8, 5), 5);
  assert.equal(resolveInitialReadTargetSequence(5, 8), 5);
  assert.equal(resolveInitialReadTargetSequence(8, null), undefined);
  assert.equal(resolveInitialReadTargetSequence(8, undefined), undefined);
  assert.equal(resolveInitialReadTargetSequence(8, 0), undefined);
  assert.equal(resolveInitialReadTargetSequence(0, 5), 5);

  assert.equal(
    shouldDeferStayAutoRead({ nearBottom: false, readThroughSequence: 5 }),
    true,
  );
  assert.equal(
    shouldDeferStayAutoRead({ nearBottom: true, readThroughSequence: 5 }),
    false,
  );
  assert.equal(shouldDeferStayAutoRead({ nearBottom: false }), false);
  assert.equal(
    shouldDeferStayAutoRead({ nearBottom: false, readThroughSequence: null }),
    false,
  );
});

test("同卡本人发言、人工未读与后续定时报告并存，各入口独立定位", () => {
  const card = makeCard({
    unread: true,
    current_attempt_status: "running",
    current_attempt_turn_source: "schedule",
    unread_human_reply_event_id: "evt-human-reply",
    unread_human_reply_sequence: 5,
    latest_message_sequence: 8,
  });
  const recent = { eventID: "evt-human-comment", sequence: 4 };
  assert.deepEqual(resolveQuickSwitcherFocusMessage("recent", card, recent), recent);
  assert.equal(resolveQuickSwitcherFocusMessage("recent", card, null), undefined);
  assert.deepEqual(resolveQuickSwitcherFocusMessage("focus", card, recent), {
    eventID: "evt-human-reply", sequence: 5, readThroughSequence: 5,
  });
  for (const tab of ["discussion", "ongoing", "todo", "working", "review", "done"]) {
    assert.equal(resolveQuickSwitcherFocusMessage(tab, card, recent), undefined, tab);
  }
});

test("非免打扰未读、人工运行和待审批不借用最近或人工未读定位", () => {
  const recent = { eventID: "evt-human-comment", sequence: 4 };
  for (const override of [
    { notifications_muted: false },
    { current_attempt_status: "running", current_attempt_turn_source: "human" },
    { pending_tool_approval_count: 1 },
  ]) {
    const card = makeCard({
      unread: true,
      unread_human_reply_event_id: "evt-human-reply",
      unread_human_reply_sequence: 5,
      ...override,
    });
    assert.equal(resolveQuickSwitcherFocusMessage("focus", card, recent), undefined);
    assert.deepEqual(resolveQuickSwitcherFocusMessage("recent", card, recent), recent);
  }
});
