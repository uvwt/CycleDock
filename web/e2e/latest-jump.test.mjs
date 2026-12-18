import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import {
  countUnseenBelow,
  latestJumpCopy,
  resolveScrollAffordances,
} from "../src/features/timeline/latestJump.ts";

function event(sequence, type = "message") {
  return { sequence, type };
}

test("只把离开底部之后到达的可见消息算成下方新消息", () => {
  const events = [
    event(1, "comment"),
    event(2, "message"),
    event(3, "attempt_started"),
    event(4, "message"),
    event(5, "checkin"),
    event(6, "comment"),
  ];
  // 用户离开底部时已经看到序号 2，之后只新增了 4（message）与 6（comment）两条可见消息。
  assert.equal(countUnseenBelow(events, 2), 2);
  assert.equal(countUnseenBelow(events, 6), 0);
  assert.equal(countUnseenBelow(events, null), 0);
});

test("离开底部时不会有上方未读被计进下方新消息", () => {
  // 上方的历史未读序号小于基准，因此不参与向下入口的计数。
  const events = [event(3, "message"), event(4, "message"), event(8, "message")];
  assert.equal(countUnseenBelow(events, 4), 1);
});

test("下方还有内容就给向下的回到最新入口，同时保留上方未读入口", () => {
  assert.deepEqual(
    resolveScrollAffordances({ nearBottom: false, unreadPillVisible: false }),
    { showLatestJump: true, showUnreadPill: false },
  );
  // 上下都有未读：两个入口同时存在，语义各自独立。
  assert.deepEqual(
    resolveScrollAffordances({ nearBottom: false, unreadPillVisible: true }),
    { showLatestJump: true, showUnreadPill: true },
  );
  // 到底后不再显示向下入口。
  assert.deepEqual(
    resolveScrollAffordances({ nearBottom: true, unreadPillVisible: true }),
    { showLatestJump: false, showUnreadPill: true },
  );
});

test("回到最新入口的文案始终指向最新一条，计数只表示下方新消息", () => {
  assert.deepEqual(latestJumpCopy(0), { key: "回到最新消息", count: 0 });
  const withCount = latestJumpCopy(3);
  assert.equal(withCount.count, 3);
  assert.match(withCount.key, /回到最新消息/);
  assert.match(withCount.key, /{{count}} 条新消息/);
  assert.equal(withCount.key.includes("未读"), false);
  // 英文词典必须覆盖这两个新文案，避免英文界面回落成中文 key。
  const dictSource = readFileSync(
    new URL("../src/shared/preferences.ts", import.meta.url),
    "utf8",
  );
  assert.match(dictSource, /"回到最新消息":\s*"Jump to latest/);
  assert.match(
    dictSource,
    /"回到最新消息（\{\{count\}\} 条新消息）":\s*"Jump to latest[^"]*\{\{count\}\}/,
  );
});
