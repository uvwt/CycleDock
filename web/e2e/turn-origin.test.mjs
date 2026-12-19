import test, { after } from "node:test";
import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { createServer } from "vite";

const server = await createServer({ server: { middlewareMode: true, hmr: false, ws: false }, appType: "custom" });
after(() => server.close());
await server.ssrLoadModule("/src/shared/preferences.ts");
const { turnOriginRows } = await server.ssrLoadModule("/src/features/timeline/execution.ts");
const { TurnOriginLine } = await server.ssrLoadModule("/src/features/timeline/TurnOriginLine.tsx");

const review = { source: "system", kind: "review", card_id: "child", card_title: "<b>title</b>", content: "private until opened" };
const attempts = [
  { id: "a", turn_id: "one", origin: review },
  { id: "retry", turn_id: "one", origin: review },
  { id: "b", turn_id: "two", origin: { ...review, card_id: "another" } },
  { id: "old", turn_id: "three" },
  { id: "h", turn_id: "four", origin: { source: "human" } },
  { id: "s", turn_id: "five", origin: { source: "schedule" } },
];
function row(id, attempt_id, type = "message", actor_kind = "cycle_agent") {
  return { kind: "event", row: { event: { id, attempt_id, type, actor_kind } } };
}
test("first visible reply per turn, not per attempt, status or sender", () => {
  const items = [
    row("status", "a", "status_change"), row("first", "a"), row("second", "a"),
    { kind: "standalone" }, row("retry", "retry"), row("human", "b", "comment", "human"),
    row("user reply", "h"), row("different", "b"), row("old", "old"), row("scheduled", "s", "checkin"),
  ];
  assert.deepEqual([...turnOriginRows(items, attempts).keys()], ["first", "different", "scheduled"]);
  assert.equal(turnOriginRows(items.slice(2), attempts).get("second"), review);
});
test("collapsed, escaped, linked only by structured target; no invented callback", () => {
  const render = (origin) => renderToStaticMarkup(createElement(MemoryRouter, null, createElement(TurnOriginLine, { origin })));
  const html = render(review);
  assert.match(html, /aria-expanded="false"/);
  assert.match(html, /href="\/cards\/child"/);
  assert.match(html, /&lt;b&gt;title/);
  // 窄屏：类别 chip 吸收结果、标题单行截断并保留完整 title；桌面保留来源 · 类别与独立结果。
  assert.match(html, /sm:hidden[^>]*>系统回调<span[^>]*>·待验收/);
  assert.match(html, /hidden sm:inline[^>]*>系统触发 · 子任务回调/);
  assert.match(html, /title="&lt;b&gt;title&lt;\/b&gt;"/);
  assert.match(html, /min-w-0 max-w-\[11.5rem\][^"]*flex-nowrap/);
  assert.match(html, /min-w-0 shrink truncate/);
  assert.doesNotMatch(html, /private until opened/);
  assert.doesNotMatch(render({ source: "system" }), /review|子任务回调|href=/);
  assert.equal(render({ source: "unknown" }), "");
});
