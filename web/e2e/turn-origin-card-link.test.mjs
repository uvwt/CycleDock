import test, { after } from "node:test";
import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { createServer } from "vite";

const server = await createServer({ server: { middlewareMode: true, hmr: false, ws: false }, appType: "custom" });
after(() => server.close());
const { i18n } = await server.ssrLoadModule("/src/shared/preferences.ts");
const { turnOriginRows } = await server.ssrLoadModule("/src/features/timeline/execution.ts");
const { TurnOriginSuffix } = await server.ssrLoadModule("/src/features/timeline/TurnOriginLine.tsx");

// 截图里的两种相邻消息：前者正文里已经有子卡大卡片，后者只有说明。
const REVIEW = {
  source: "system",
  kind: "review",
  card_id: "todo-b",
  card_title: "核对 RN 日志并记录结论",
  content: "子任务终态回调：检查 RN 服务器异常日志 已进入 Review。",
  created_at: "2026-12-19T06:00:00Z",
};
const NOTICE = {
  source: "system",
  kind: "notice",
  card_id: "todo-c",
  card_title: "记录结论并提出合入建议",
  filtered: true,
  created_at: "2026-12-19T06:05:00Z",
};

function render(origin) {
  return renderToStaticMarkup(
    createElement(MemoryRouter, null, createElement(TurnOriginSuffix, { origin })),
  );
}
function row(id, attempt_id) {
  return { kind: "event", row: { event: { id, attempt_id, type: "message", actor_kind: "cycle_agent" } } };
}

test("相邻的回调与待确认消息各自跳到自己的子卡", () => {
  const attempts = [
    { id: "a1", turn_id: "t1", origin: REVIEW },
    { id: "a2", turn_id: "t2", origin: NOTICE },
  ];
  const origins = turnOriginRows([row("m1", "a1"), row("m2", "a2")], attempts);
  const callbacks = render(origins.get("m1"));
  const notice = render(origins.get("m2"));
  assert.match(callbacks, /子任务回调/);
  assert.match(callbacks, /href="\/cards\/todo-b"/);
  assert.match(notice, /后续跟进待人工确认/);
  assert.match(notice, /href="\/cards\/todo-c"/);
  // 翻历史重新渲染走的是同一份结构化来源，入口与目标稳定不变。
  assert.equal(render(origins.get("m1")), callbacks);
});

test("只有该轮首个气泡带入口，同一 Turn 的重试与后续消息不重复", () => {
  const attempts = [
    { id: "a1", turn_id: "t1", origin: REVIEW },
    { id: "a1-retry", turn_id: "t1", origin: REVIEW },
  ];
  const replay = turnOriginRows(
    [row("first", "a1-retry"), row("second", "a1"), row("third", "a1-retry")],
    attempts,
  );
  assert.deepEqual([...replay.keys()], ["first"]);
  assert.match(render(replay.get("first")), /href="\/cards\/todo-b"/);
});

test("没有结构化关联时不出入口，也不从正文里猜目标卡", () => {
  const bare = {
    source: "system",
    kind: "followup",
    content: "子卡 [记录结论](/cards/demo-project/todo-c) 已进入 Review，请核对。",
    created_at: "2026-12-19T06:10:00Z",
  };
  const html = render(bare);
  assert.match(html, /后续跟进核查/);
  assert.doesNotMatch(html, /href|查看卡片|todo-c/);
  // 外部事件与自唤醒没有可验证的目标卡，同样不补猜测入口。
  assert.doesNotMatch(render({ source: "trigger", kind: "webhook", summary: true, content: "GitHub CI 完成" }), /查看卡片/);
  assert.doesNotMatch(render({ source: "trigger", kind: "wakeup", card_id: undefined }), /查看卡片/);
});

test("入口只做一次站内跳转，不折叠、不验收、不塞第二个大卡片", () => {
  const html = render(REVIEW);
  assert.match(html, /<a [^>]*href="\/cards\/todo-b"/);
  assert.match(html, /aria-label="查看卡片: 核对 RN 日志并记录结论"/);
  // 原生 a[href] 即可聚焦，没有 aria-expanded、没有按钮、也没有负向 tabindex。
  assert.doesNotMatch(html, /aria-expanded|<button|tabindex="-1"/);
  // 后缀自身不渲染块级结构，卡片标题不会被摊开成正文或另一个卡片。
  assert.doesNotMatch(html, /<div|<p |<img|核对 RN 日志并记录结论<\/span>/);
  // 窄屏约束：标签可截断，入口不被压缩。
  assert.match(html, /min-w-0 truncate/);
  assert.match(html, /shrink-0/);
});

test("中英文都给出可识别的入口文案", async () => {
  assert.match(render(REVIEW), />查看卡片</);
  await i18n.changeLanguage("en");
  try {
    const english = render(REVIEW);
    assert.match(english, />View card</);
    assert.match(english, /aria-label="View card: 核对 RN 日志并记录结论"/);
  } finally {
    await i18n.changeLanguage("zh");
  }
  assert.match(render(REVIEW), />查看卡片</);
});
