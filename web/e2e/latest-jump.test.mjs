import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { resolveScrollAffordances } from "../src/features/timeline/latestJump.ts";

test("翻历史时只给居中的向下箭头，未读浮标不与它同屏", () => {
  assert.deepEqual(
    resolveScrollAffordances({ nearBottom: false, unreadPillVisible: false }),
    { showLatestJump: true, showUnreadPill: false },
  );
  // 上方有未读、下方又来新消息时，仍然只有这一个向下箭头，不消失也不被替换。
  assert.deepEqual(
    resolveScrollAffordances({ nearBottom: false, unreadPillVisible: true }),
    { showLatestJump: true, showUnreadPill: false },
  );
});

test("贴底时向下箭头隐藏，未读回看只在仍有未读锚点时单独出现", () => {
  assert.deepEqual(
    resolveScrollAffordances({ nearBottom: true, unreadPillVisible: true }),
    { showLatestJump: false, showUnreadPill: true },
  );
  assert.deepEqual(
    resolveScrollAffordances({ nearBottom: true, unreadPillVisible: false }),
    { showLatestJump: false, showUnreadPill: false },
  );
});

test("跳转入口的无障碍名称有英文翻译", () => {
  const dict = readFileSync(
    new URL("../src/shared/preferences.ts", import.meta.url),
    "utf8",
  );
  assert.match(dict, /跳到最新:\s*"Jump to latest"/);
});
