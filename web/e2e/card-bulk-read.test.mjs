import test from "node:test";
import assert from "node:assert/strict";
import {
  getReviewTabUnreadIDs,
  isSwitcherBatchReadTab,
} from "../src/shared/lib/card-read-state.ts";
import {
  BATCH_MARK_READ_LIMIT,
  normalizeBatchMarkReadIDs,
  planBatchMarkReadChunks,
  runBatchMarkRead,
} from "../src/shared/lib/batch-mark-read.ts";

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

// 后端单批上限 200：共享批量已读入口原先逐卡可处理任意数量，
// 改走单次接口后前端必须按去重后的 ID 快照自动分批，并如实汇总部分失败。
// 下面这组用例覆盖 200/201 边界、中途失败、重试与空集合。

function cardIDs(count, prefix = "card") {
  return Array.from(
    { length: count },
    (_, index) => `${prefix}-${String(index + 1).padStart(4, "0")}`,
  );
}

test("后端单批上限常量与接口约定一致", () => {
  assert.equal(BATCH_MARK_READ_LIMIT, 200);
});

test("去重快照保持原有顺序并剔除空值与重复项", () => {
  assert.deepEqual(
    normalizeBatchMarkReadIDs(["b", " a ", "", "b", "c", "a"]),
    ["b", "a", "c"],
  );
  assert.deepEqual(normalizeBatchMarkReadIDs([]), []);
});

test("200 张不切分，201 张切为 200 + 1", () => {
  const exactlyLimit = cardIDs(200);
  assert.equal(planBatchMarkReadChunks(exactlyLimit).length, 1);
  assert.deepEqual(planBatchMarkReadChunks(exactlyLimit)[0], exactlyLimit);

  const overLimit = cardIDs(201);
  const chunks = planBatchMarkReadChunks(overLimit);
  assert.deepEqual(
    chunks.map((chunk) => chunk.length),
    [200, 1],
  );
  assert.deepEqual(chunks[0], overLimit.slice(0, 200));
  assert.deepEqual(chunks[1], overLimit.slice(200));

  assert.deepEqual(
    planBatchMarkReadChunks(cardIDs(401)).map((chunk) => chunk.length),
    [200, 200, 1],
  );
});

test("去重后再分批：重复 ID 不会把 200 张推过上限", () => {
  const exactlyLimit = cardIDs(200);
  const withDuplicates = [...exactlyLimit, ...exactlyLimit.slice(0, 5)];
  const chunks = planBatchMarkReadChunks(withDuplicates);
  assert.equal(chunks.length, 1);
  assert.equal(chunks[0].length, 200);
});

test("不超过上限时只发一次请求", async () => {
  const calls = [];
  const ids = cardIDs(200);
  const outcome = await runBatchMarkRead(ids, async (chunk) => {
    calls.push([...chunk]);
    return { updated_count: chunk.length };
  });
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0], ids);
  assert.equal(outcome.status, "success");
  assert.equal(outcome.requestCount, 1);
  assert.equal(outcome.updatedCount, 200);
  assert.equal(outcome.failedCount, 0);
  assert.equal(outcome.pendingCount, 0);
});

test("201 张按快照顺序分两批发送，更新数相加", async () => {
  const calls = [];
  const ids = cardIDs(201);
  const outcome = await runBatchMarkRead(ids, async (chunk) => {
    calls.push([...chunk]);
    return { updated_count: chunk.length };
  });
  assert.equal(calls.length, 2);
  assert.deepEqual(calls[0], ids.slice(0, 200));
  assert.deepEqual(calls[1], ids.slice(200));
  assert.equal(outcome.status, "success");
  assert.equal(outcome.requestCount, 2);
  assert.equal(outcome.updatedCount, 201);
  assert.deepEqual(outcome.succeededIDs, ids);
  assert.deepEqual(outcome.failedIDs, []);
  assert.deepEqual(outcome.pendingIDs, []);
});

test("服务端没有需要变更的卡片时 updated_count 为 0，但分片仍算已接受", async () => {
  const outcome = await runBatchMarkRead(cardIDs(10), async () => ({
    updated_count: 0,
  }));
  assert.equal(outcome.status, "success");
  assert.equal(outcome.updatedCount, 0);
  assert.equal(outcome.succeededIDs.length, 10);
  assert.equal(outcome.failedCount, 0);
});

test("空集合不发请求", async () => {
  let calls = 0;
  const outcome = await runBatchMarkRead([], async () => {
    calls += 1;
    return { updated_count: 0 };
  });
  assert.equal(calls, 0);
  assert.equal(outcome.status, "empty");
  assert.equal(outcome.requestCount, 0);
  assert.equal(outcome.totalCount, 0);
});

test("中途失败：停在失败分片，已成功分片保留、失败与未处理分别计数", async () => {
  const ids = cardIDs(450);
  const calls = [];
  const outcome = await runBatchMarkRead(ids, async (chunk) => {
    calls.push([...chunk]);
    if (calls.length === 2) {
      throw new Error("HTTP 500");
    }
    return { updated_count: chunk.length };
  });
  assert.equal(calls.length, 2, "失败后不应继续发送后续分片");
  assert.equal(outcome.status, "partial");
  assert.equal(outcome.requestCount, 2);
  assert.equal(outcome.updatedCount, 200);
  assert.equal(outcome.failedCount, 200);
  assert.equal(outcome.pendingCount, 50);
  assert.deepEqual(outcome.succeededIDs, ids.slice(0, 200));
  assert.deepEqual(outcome.failedIDs, ids.slice(200, 400));
  assert.deepEqual(outcome.pendingIDs, ids.slice(400));
});

test("第一批就失败：状态为 failed，其余分片记为未处理", async () => {
  const ids = cardIDs(250);
  const outcome = await runBatchMarkRead(ids, async () => {
    throw new Error("network down");
  });
  assert.equal(outcome.status, "failed");
  assert.equal(outcome.requestCount, 1);
  assert.equal(outcome.updatedCount, 0);
  assert.equal(outcome.failedCount, 200);
  assert.equal(outcome.pendingCount, 50);
  assert.deepEqual(outcome.succeededIDs, []);
});

test("中途失败后重试：只重发失败与未处理的分片，不重复请求已成功的卡", async () => {
  const ids = cardIDs(450);
  let failSecondChunk = true;
  const sent = [];
  const markChunk = async (chunk) => {
    sent.push([...chunk]);
    if (failSecondChunk && sent.length === 2) {
      throw new Error("HTTP 502");
    }
    return { updated_count: chunk.length };
  };

  const first = await runBatchMarkRead(ids, markChunk);
  assert.equal(first.status, "partial");
  failSecondChunk = false;

  const retryIDs = [...first.failedIDs, ...first.pendingIDs];
  const second = await runBatchMarkRead(retryIDs, markChunk);
  assert.equal(second.status, "success");
  assert.equal(second.updatedCount, 250);
  assert.deepEqual(second.succeededIDs, ids.slice(200));
  assert.equal(second.requestCount, 2);

  // 两轮合计每个 ID 只被成功提交一次，已成功的 200 张没有被重复发送。
  const attempted = sent.flat();
  assert.equal(attempted.length, 450 + 200, "只有失败分片被重试了一次");
  assert.deepEqual(
    new Set(second.succeededIDs).size + new Set(first.succeededIDs).size,
    450,
  );
  assert.deepEqual(
    [...first.succeededIDs, ...second.succeededIDs].sort(),
    [...ids].sort(),
  );
});
