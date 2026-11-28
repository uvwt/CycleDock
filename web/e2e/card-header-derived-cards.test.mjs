import test from "node:test";
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router-dom";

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

const { i18n } = await vite.ssrLoadModule("/src/shared/preferences.ts");
const {
  DERIVED_CARDS_COLLAPSED_LIMIT,
  getDerivedCardsView,
  selectDerivedCards,
} = await vite.ssrLoadModule("/src/features/cards/derived-cards.ts");
const { CardHeaderInfoCard } = await vite.ssrLoadModule(
  "/src/features/cards/CardHeaderInfoCard.tsx",
);
const { TooltipProvider } = await vite.ssrLoadModule(
  "/src/shared/ui/tooltip.tsx",
);

function makeCard(overrides = {}) {
  return {
    id: overrides.id ?? "card-1",
    project_id: overrides.project_id ?? "proj-1",
    kind: overrides.kind ?? "todo",
    title: overrides.title ?? "示例卡片",
    description: overrides.description ?? "",
    todo_state: overrides.todo_state ?? "todo",
    unread: false,
    marked_unread: false,
    notifications_muted: false,
    created_at: overrides.created_at ?? "2026-11-24T08:00:00Z",
    updated_at: overrides.updated_at ?? "2026-11-24T08:00:00Z",
    ...overrides,
  };
}

function renderHeader(card, projectCards, variant = "popover") {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return renderToStaticMarkup(
    React.createElement(
      QueryClientProvider,
      { client: qc },
      React.createElement(
        MemoryRouter,
        { initialEntries: [`/chat/${card.project_id}/${card.id}`] },
        React.createElement(
          TooltipProvider,
          null,
          React.createElement(CardHeaderInfoCard, {
            card,
            projectCards,
            variant,
          }),
        ),
      ),
    ),
  );
}

test("selectDerivedCards 仅筛选当前讨论派生卡片，并按活跃优先级与最近更新时间倒序排序", () => {
  const discussion = makeCard({
    id: "disc-1",
    kind: "discussion",
    discussion_state: "active",
    title: "架构讨论",
  });
  const otherDiscussion = makeCard({
    id: "disc-2",
    kind: "discussion",
    discussion_state: "active",
    title: "其他讨论",
  });

  const projectCards = [
    discussion,
    otherDiscussion,
    makeCard({
      id: "done-newest",
      kind: "todo",
      todo_state: "done",
      source_discussion_id: "disc-1",
      title: "已完成但刚更新",
      updated_at: "2026-11-28T12:00:00Z",
    }),
    makeCard({
      id: "todo-queued",
      kind: "todo",
      todo_state: "todo",
      source_discussion_id: "disc-1",
      title: "待开始任务",
      updated_at: "2026-11-28T11:00:00Z",
    }),
    makeCard({
      id: "ongoing-paused",
      kind: "ongoing",
      ongoing_state: "paused",
      source_discussion_id: "disc-1",
      title: "已暂停巡检",
      updated_at: "2026-11-28T10:00:00Z",
    }),
    makeCard({
      id: "working-older",
      kind: "todo",
      todo_state: "working",
      source_discussion_id: "disc-1",
      title: "进行中旧任务",
      updated_at: "2026-11-28T07:00:00Z",
    }),
    makeCard({
      id: "review-mid",
      kind: "todo",
      todo_state: "review",
      source_discussion_id: "disc-1",
      title: "待验收任务",
      updated_at: "2026-11-28T08:00:00Z",
    }),
    makeCard({
      id: "ongoing-active-newest",
      kind: "ongoing",
      ongoing_state: "active",
      source_discussion_id: "disc-1",
      title: "运行中定时巡检",
      updated_at: "2026-11-28T09:00:00Z",
    }),
    makeCard({
      id: "other-derived",
      kind: "todo",
      todo_state: "working",
      source_discussion_id: "disc-2",
      title: "其他讨论的派生卡",
      updated_at: "2026-11-28T13:00:00Z",
    }),
  ];

  const sorted = selectDerivedCards(discussion, projectCards);
  assert.deepEqual(
    sorted.map((item) => item.id),
    [
      "ongoing-active-newest",
      "review-mid",
      "working-older",
      "todo-queued",
      "ongoing-paused",
      "done-newest",
    ],
  );

  // 非讨论卡不返回已派生卡片
  assert.deepEqual(
    selectDerivedCards(
      makeCard({ id: "disc-1", kind: "todo", todo_state: "working" }),
      projectCards,
    ),
    [],
  );
});

test("getDerivedCardsView 在未超阈值、默认折叠与展开态下返回正确的可见切片", () => {
  const fourCards = Array.from({ length: DERIVED_CARDS_COLLAPSED_LIMIT }, (_, idx) =>
    makeCard({ id: `c-${idx + 1}`, title: `派生任务 ${idx + 1}` }),
  );
  const atLimit = getDerivedCardsView(fourCards, false);
  assert.equal(atLimit.totalCount, DERIVED_CARDS_COLLAPSED_LIMIT);
  assert.equal(atLimit.hasOverflow, false);
  assert.equal(atLimit.isExpanded, false);
  assert.equal(atLimit.visibleCards.length, DERIVED_CARDS_COLLAPSED_LIMIT);

  // 即使外部传入 expanded=true，未超出阈值时也不进入滚动展开态
  const atLimitExpanded = getDerivedCardsView(fourCards, true);
  assert.equal(atLimitExpanded.hasOverflow, false);
  assert.equal(atLimitExpanded.isExpanded, false);

  const eightCards = Array.from({ length: 8 }, (_, idx) =>
    makeCard({ id: `c-${idx + 1}`, title: `派生任务 ${idx + 1}` }),
  );
  const collapsed = getDerivedCardsView(eightCards, false);
  assert.equal(collapsed.totalCount, 8);
  assert.equal(collapsed.hasOverflow, true);
  assert.equal(collapsed.isExpanded, false);
  assert.deepEqual(
    collapsed.visibleCards.map((item) => item.id),
    ["c-1", "c-2", "c-3", "c-4"],
  );

  const expanded = getDerivedCardsView(eightCards, true);
  assert.equal(expanded.totalCount, 8);
  assert.equal(expanded.hasOverflow, true);
  assert.equal(expanded.isExpanded, true);
  assert.equal(expanded.visibleCards.length, 8);
});

test("CardHeaderInfoCard 已派生卡片少于或等于阈值时不显示折叠按钮", async () => {
  await i18n.changeLanguage("zh");
  const discussion = makeCard({
    id: "disc-small",
    kind: "discussion",
    discussion_state: "active",
    title: "小型讨论",
  });
  const derived = Array.from({ length: DERIVED_CARDS_COLLAPSED_LIMIT }, (_, idx) =>
    makeCard({
      id: `small-${idx + 1}`,
      source_discussion_id: discussion.id,
      todo_state: "working",
      title: `子任务-${idx + 1}`,
      updated_at: `2026-11-28T0${idx + 1}:00:00Z`,
    }),
  );

  const html = renderHeader(discussion, [discussion, ...derived]);
  assert.match(html, /已派生卡片/);
  for (let idx = 1; idx <= DERIVED_CARDS_COLLAPSED_LIMIT; idx += 1) {
    assert.match(html, new RegExp(`子任务-${idx}`));
  }
  assert.doesNotMatch(html, /展开全部/);
  assert.doesNotMatch(html, /aria-expanded=/);
  assert.doesNotMatch(html, /max-h-60/);
});

test("CardHeaderInfoCard 已派生卡片超过阈值时默认折叠并支持中英文 i18n", async () => {
  const discussion = makeCard({
    id: "disc-many",
    kind: "discussion",
    discussion_state: "active",
    title: "高频派发主聊天",
  });
  const derived = [
    makeCard({
      id: "d-active-1",
      source_discussion_id: discussion.id,
      todo_state: "working",
      title: "活跃任务一",
      updated_at: "2026-11-28T12:00:00Z",
    }),
    makeCard({
      id: "d-active-2",
      source_discussion_id: discussion.id,
      todo_state: "review",
      title: "待验收任务二",
      updated_at: "2026-11-28T11:00:00Z",
    }),
    makeCard({
      id: "d-active-3",
      source_discussion_id: discussion.id,
      kind: "ongoing",
      ongoing_state: "active",
      title: "活跃巡检三",
      updated_at: "2026-11-28T10:00:00Z",
    }),
    makeCard({
      id: "d-queued-4",
      source_discussion_id: discussion.id,
      todo_state: "todo",
      title: "待开始任务四",
      updated_at: "2026-11-28T09:00:00Z",
    }),
    makeCard({
      id: "d-done-5",
      source_discussion_id: discussion.id,
      todo_state: "done",
      title: "历史完成任务五",
      updated_at: "2026-11-28T15:00:00Z",
    }),
    makeCard({
      id: "d-done-6",
      source_discussion_id: discussion.id,
      todo_state: "done",
      title: "历史完成任务六",
      updated_at: "2026-11-28T14:00:00Z",
    }),
  ];

  await i18n.changeLanguage("zh");
  const zhHtml = renderHeader(discussion, [discussion, ...derived], "popover");
  assert.match(zhHtml, /已派生卡片/);
  assert.match(zhHtml, />6</);
  assert.match(zhHtml, /活跃任务一/);
  assert.match(zhHtml, /待验收任务二/);
  assert.match(zhHtml, /活跃巡检三/);
  assert.match(zhHtml, /待开始任务四/);
  assert.doesNotMatch(zhHtml, /历史完成任务五/);
  assert.doesNotMatch(zhHtml, /历史完成任务六/);
  assert.match(zhHtml, /aria-expanded="false"/);
  assert.match(zhHtml, /展开全部 \(6\)/);
  assert.doesNotMatch(zhHtml, /max-h-60/);

  // 移动端 sheet 变体同样默认折叠
  const sheetHtml = renderHeader(discussion, [discussion, ...derived], "sheet");
  assert.match(sheetHtml, /展开全部 \(6\)/);
  assert.doesNotMatch(sheetHtml, /历史完成任务五/);

  // 英文 i18n 文案校验
  await i18n.changeLanguage("en");
  const enHtml = renderHeader(discussion, [discussion, ...derived], "popover");
  assert.match(enHtml, /Derived cards/);
  assert.match(enHtml, /Show all \(6\)/);
  await i18n.changeLanguage("zh");
});
