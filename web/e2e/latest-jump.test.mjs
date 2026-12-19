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

test("向下入口是居中的纯图标圆按钮：无文案、无计数角标、无右侧副本", () => {
  const src = readFileSync(
    new URL("../src/features/timeline/ConversationView.tsx", import.meta.url),
    "utf8",
  );
  const start = src.indexOf('data-testid="latest-jump-fab"');
  assert.ok(start > 0);
  const jsx = src.slice(start, src.indexOf("</button>", start));
  assert.match(jsx, /data-jump-direction="down"/);
  assert.match(jsx, /title=\{t\("跳到最新"\)\}/);
  assert.match(jsx, /aria-label=\{t\("跳到最新"\)\}/);
  assert.match(
    jsx,
    /pointer-events-auto grid size-9 place-items-center rounded-full border border-line bg-surface/,
  );
  // 纯图标：按钮里只有箭头，没有文字或数字角标。
  assert.doesNotMatch(jsx, /<span/);
  assert.doesNotMatch(jsx, /count|\d+\s*条/);
  // 位置：底部水平居中于消息区（inset-x-0 + justify-center），不是右侧竖排栈。
  const row = src.slice(
    src.indexOf('data-testid="latest-jump-fab-row"') - 260,
    start,
  );
  assert.match(row, /absolute inset-x-0 z-10 flex justify-center/);
  assert.equal(src.includes("scroll-jump-stack"), false);
  // 不再退回旧判断：向下箭头的可见性不依赖未读浮标是否显示。
  assert.equal(/showLatest\s*&&\s*!showUnreadPill/.test(src), false);
});

test("无障碍名称保留「跳到最新」，中英文词典都覆盖", () => {
  const dict = readFileSync(
    new URL("../src/shared/preferences.ts", import.meta.url),
    "utf8",
  );
  assert.match(dict, /跳到最新:\s*"Jump to latest"/);
});
