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
const { TurnOriginSuffix, TurnOriginDetail } = await server.ssrLoadModule("/src/features/timeline/TurnOriginLine.tsx");
const { hasTurnOriginDetail } = await server.ssrLoadModule("/src/features/timeline/turnOriginDetail.ts");

const review = { source: "system", kind: "review", card_id: "child", card_title: "<b>title</b>", content: "private until opened", created_at: "2026-12-19T06:00:00Z" };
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
test("sender suffix: short single-line label only, never the card title", () => {
  const render = (origin) => renderToStaticMarkup(createElement(TurnOriginSuffix, { origin }));
  const html = render(review);
  assert.match(html, /data-turn-origin="review"/);
  assert.match(html, /whitespace-nowrap/);
  assert.match(html, /·\s*<\/span\u003e子任务回调/);
  // 后缀只有类别短标签：不带卡片标题、不带原文、不是可点击或可折叠控件。
  assert.doesNotMatch(html, /title|private until opened|href|aria-expanded|\u003cbutton/);
  assert.doesNotMatch(html, /系统触发/);
  assert.match(render({ source: "system", kind: "webhook" }), /Webhook/);
  assert.match(render({ source: "system", kind: "notice" }), /后续跟进待人工确认/);
  // 取不到短标签时退回来源类别，而不是拿卡片全名凑长度。
  assert.match(render({ source: "system" }, ), /系统触发/);
  assert.equal(render({ source: "human" }), "");
  assert.equal(render({ source: "unknown" }), "");
});

test("trace detail: time, source, linked card and trimmed raw text open by default", () => {
  const render = (origin) => renderToStaticMarkup(createElement(MemoryRouter, null, createElement(TurnOriginDetail, { origin })));
  const html = render(review);
  assert.match(html, /href="\/cards\/child"/);
  assert.match(html, /&lt;b&gt;title&lt;\/b&gt;/);
  assert.match(html, /<time dateTime="2026-12-19T06:00:00Z"/);
  assert.doesNotMatch(html, /Invalid Date/);
  assert.match(html, /系统触发 · 子任务回调/);
  assert.match(html, /触发原文/);
  assert.match(html, /private until opened/);
  // 默认展开：没有折叠按钮、没有 aria-expanded 二级控件。
  assert.doesNotMatch(html, /aria-expanded|<button/);
  assert.match(render({ ...review, filtered: true }), /触发原文（已过滤）/);
  // 无原文时只保留来源与卡片，不渲染空 pre。
  assert.doesNotMatch(render({ ...review, content: "" }), /<pre/);
  assert.equal(render({ source: "unknown" }), "");
});

test("trigger summary: readable digest instead of a bare timestamp", () => {
  const render = (origin) => renderToStaticMarkup(createElement(MemoryRouter, null, createElement(TurnOriginDetail, { origin })));
  const webhook = { source: "trigger", kind: "webhook", summary: true, content: "GitHub 事件：workflow_run/completed；CI 通过", created_at: "2026-12-19T06:00:00Z" };
  const html = render(webhook);
  assert.match(html, /事件触发 · Webhook/);
  // 重算出来的描述标成「触发摘要」，不冒充触发原文。
  assert.match(html, /触发摘要/);
  assert.doesNotMatch(html, /触发原文/);
  assert.match(html, /workflow_run\/completed/);
  // 类别、摘要、关联任务三者齐全时才算有明细；只留来源 + 时间的系统触发不再渲染空壳。
  assert.equal(render({ source: "system" }), "");
  assert.equal(render({ source: "system", created_at: "2026-12-19T06:00:00Z" }), "");
  assert.equal(hasTurnOriginDetail({ source: "system", created_at: "2026-12-19T06:00:00Z" }), false);
  assert.equal(hasTurnOriginDetail(webhook), true);
  // 只有类别（摘要确实取不到）时仍然展示类别，不硬凑内容。
  const kindOnly = { source: "trigger", kind: "timeout", created_at: "2026-12-19T06:00:00Z" };
  assert.match(render(kindOnly), /事件触发 · 等待事件超时/);
  assert.doesNotMatch(render(kindOnly), /<pre|触发原文|触发摘要/);
  // 人类发言与定时执行的来源标签本身就是事实，保持原样。
  assert.match(render({ source: "human", created_at: "2026-12-19T06:00:00Z" }), /用户发言/);
});
