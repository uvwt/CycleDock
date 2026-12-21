import test from "node:test";
import assert from "node:assert/strict";
import {
  getReviewTabUnreadIDs,
  isSwitcherBatchReadTab,
} from "../src/shared/lib/card-read-state.ts";

// 一键已读的落点由用户确认：只在「待验收」Tab 出现，候选集是该分组里的未读卡。
// 下面这组用例锁死 Tab 条件，避免以后入口又被放开到焦点等其他 Tab。

function reviewCard(id, overrides = {}) {
  return {
    id,
    unread: false,
    marked_unread: false,
    ...overrides,
  };
}

const REVIEW_LIST = [
  reviewCard("review-unread-1", { unread: true }),
  reviewCard("review-unread-2", { unread: true }),
  reviewCard("review-marked", { marked_unread: true }),
  reviewCard("review-read"),
];

const OTHER_TABS = [
  "focus",
  "recent",
  "discussion",
  "ongoing",
  "todo",
  "working",
  "done",
  "",
  "REVIEW",
];

test("isSwitcherBatchReadTab 只认「待验收」Tab", () => {
  assert.equal(isSwitcherBatchReadTab("review"), true);
  for (const tab of OTHER_TABS) {
    assert.equal(isSwitcherBatchReadTab(tab), false, `${tab} 不应允许一键已读`);
  }
});

test("非待验收 Tab 即使传入未读列表也拿不到任何候选卡片", () => {
  for (const tab of OTHER_TABS) {
    assert.deepEqual(
      getReviewTabUnreadIDs(tab, REVIEW_LIST),
      [],
      `${tab} Tab 不应有一键已读候选`,
    );
  }
});

test("待验收 Tab 的候选集是该分组里的未读卡，口径与未读徽标一致", () => {
  assert.deepEqual(getReviewTabUnreadIDs("review", REVIEW_LIST), [
    "review-unread-1",
    "review-unread-2",
    "review-marked",
  ]);
});

test("待验收 Tab 下当前激活卡片默认不算未读，手动标为未读才算", () => {
  assert.deepEqual(
    getReviewTabUnreadIDs("review", REVIEW_LIST, "review-unread-1"),
    ["review-unread-2", "review-marked"],
  );
  assert.deepEqual(
    getReviewTabUnreadIDs("review", REVIEW_LIST, "review-marked"),
    ["review-unread-1", "review-unread-2", "review-marked"],
  );
});

test("待验收 Tab 的候选集只覆盖搜索过滤后的当前列表", () => {
  const filtered = REVIEW_LIST.filter((card) => card.id === "review-unread-2");
  assert.deepEqual(getReviewTabUnreadIDs("review", filtered), ["review-unread-2"]);
  assert.deepEqual(getReviewTabUnreadIDs("review", []), []);
});

test("待验收分组全部已读后候选集为空，入口自动消失", () => {
  const allRead = REVIEW_LIST.map((card) => ({
    ...card,
    unread: false,
    marked_unread: false,
  }));
  assert.deepEqual(getReviewTabUnreadIDs("review", allRead), []);
});
