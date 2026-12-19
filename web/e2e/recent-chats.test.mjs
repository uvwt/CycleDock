import test from "node:test";
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { createServer } from "vite";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const webRoot = path.resolve(__dirname, "..");

const vite = await createServer({
  root: webRoot,
  server: { middlewareMode: true, hmr: false },
  appType: "custom",
  logLevel: "error",
});

test.after(async () => {
  await vite.close();
});

const { QUICK_SWITCHER_TAB_ORDER, getSwitcherTabBadge } =
  await vite.ssrLoadModule("/src/shared/lib/quick-switcher-tabs.ts");
const { i18n } = await vite.ssrLoadModule("/src/shared/preferences.ts");
const {
  buildRecentChatFocus,
  buildRecentChatMap,
  selectRecentChatCards,
} = await vite.ssrLoadModule("/src/shared/lib/quick-switcher-recent.ts");

function makeCard(id, overrides = {}) {
  return {
    id,
    project_id: "proj-1",
    kind: "todo",
    title: `卡片 ${id}`,
    description: "",
    todo_state: "todo",
    unread: false,
    marked_unread: false,
    notifications_muted: false,
    created_at: "2026-12-19T01:00:00Z",
    updated_at: "2026-12-19T09:00:00Z",
    ...overrides,
  };
}

function makeChat(cardId, overrides = {}) {
  return {
    card_id: cardId,
    message_id: `event-${cardId}`,
    sequence: 100,
    preview: `${cardId} 的本人发言`,
    occurred_at: "2026-12-19T02:00:00Z",
    ...overrides,
  };
}

test("「最近」标签紧跟在「焦点」之后，不新增主导航", () => {
  assert.equal(QUICK_SWITCHER_TAB_ORDER[0], "focus");
  assert.equal(QUICK_SWITCHER_TAB_ORDER[1], "recent");
  assert.equal(QUICK_SWITCHER_TAB_ORDER[2], "discussion");
  assert.equal(
    QUICK_SWITCHER_TAB_ORDER.filter((tab) => tab === "recent").length,
    1,
  );
});

test("「最近」标签在中英文下分别显示为最近 / Recent", async () => {
  const originalLanguage = i18n.language;
  try {
    await i18n.changeLanguage("zh");
    assert.equal(i18n.t("最近"), "最近");
    await i18n.changeLanguage("en");
    assert.equal(i18n.t("最近"), "Recent");
  } finally {
    await i18n.changeLanguage(originalLanguage);
  }
});

test("「最近」不显示数量角标，其余标签沿用原有计数与状态配色", () => {
  const badges = {
    focus: { count: 4, status: "approval" },
    discussion: { count: 2, status: "unread" },
    ongoing: { count: 1, status: "critical" },
    todo: { count: 0, status: "idle" },
    working: { count: 3, status: "answering" },
    review: { count: 1, status: "idle" },
    done: { count: 0, status: "idle" },
  };
  assert.equal(getSwitcherTabBadge("recent", badges), null);
  assert.equal(getSwitcherTabBadge("recent", {
    ...badges, recent: { count: 60, status: "warning" },
  }), null);
  for (const [tab, badge] of Object.entries(badges)) {
    assert.deepEqual(getSwitcherTabBadge(tab, badges), badge.count ? badge : null);
  }
});

test("混排会话按本人最后发言时间倒序，不看卡片更新时间", () => {
  const cards = [
    makeCard("todo-a", { updated_at: "2026-12-19T09:00:00Z" }),
    makeCard("discussion-b", { kind: "discussion", updated_at: "2026-12-19T09:30:00Z" }),
    makeCard("ongoing-c", { kind: "ongoing", updated_at: "2026-12-19T08:00:00Z" }),
  ];
  const chats = [
    makeChat("todo-a", { occurred_at: "2026-12-19T07:00:00Z" }),
    makeChat("discussion-b", { occurred_at: "2026-12-19T00:10:00Z" }),
    makeChat("ongoing-c", { occurred_at: "2026-12-19T05:00:00Z" }),
  ];

  const rows = selectRecentChatCards(cards, chats);
  assert.deepEqual(
    rows.map((card) => card.id),
    ["todo-a", "ongoing-c", "discussion-b"],
  );
});

test("本人没发过言的会话不进入「最近」", () => {
  const cards = [makeCard("todo-a"), makeCard("todo-b"), makeCard("todo-c")];
  // todo-b 只有自动巡检轮次、Agent 输出和卡片更新，没有本人发言记录。
  const chats = [makeChat("todo-a"), makeChat("todo-c")];

  const rows = selectRecentChatCards(cards, chats);
  assert.deepEqual(
    rows.map((card) => card.id),
    ["todo-a", "todo-c"],
  );
});

test("每会话只保留一行，同一会话多条记录取本人最新那条", () => {
  const chats = [
    makeChat("todo-a", { occurred_at: "2026-12-19T03:00:00Z", preview: "早一点" }),
    makeChat("todo-a", { occurred_at: "2026-12-19T06:00:00Z", preview: "晚一点" }),
  ];

  const map = buildRecentChatMap(chats);
  assert.equal(map.size, 1);
  assert.equal(map.get("todo-a").preview, "晚一点");

  const rows = selectRecentChatCards([makeCard("todo-a")], chats);
  assert.deepEqual(
    rows.map((card) => card.id),
    ["todo-a"],
  );
});

test("可见范围外的会话（例如搜索过滤后不在列表里）不进「最近」", () => {
  const chats = [makeChat("todo-a"), makeChat("todo-hidden")];
  const rows = selectRecentChatCards([makeCard("todo-a")], chats);
  assert.deepEqual(
    rows.map((card) => card.id),
    ["todo-a"],
  );
});

test("空列表与缺失数据都不抛错", () => {
  assert.deepEqual(selectRecentChatCards([], undefined), []);
  assert.deepEqual(selectRecentChatCards([], []), []);
  assert.equal(buildRecentChatMap(undefined).size, 0);
});

test("点选带出本人那条发言的定位点", () => {
  const focus = buildRecentChatFocus(
    makeChat("todo-a", { message_id: "event-xyz", sequence: 42 }),
  );
  assert.deepEqual(focus, { eventID: "event-xyz", sequence: 42 });
  assert.equal(buildRecentChatFocus(undefined), null);
});
