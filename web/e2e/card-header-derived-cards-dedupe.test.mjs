import test from "node:test";
import assert from "node:assert/strict";
import path from "node:path";
import { readFile } from "node:fs/promises";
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

// 48 张派生卡片：手机端「讨论详情」抽屉实际遇到的规模。
function makeDiscussionWithDerived(count = 48) {
  const discussion = makeCard({
    id: "disc-main",
    kind: "discussion",
    discussion_state: "active",
    title: "主聊天",
    // 描述留空：RichText 需要 ProjectProvider，本用例只关注派生卡片区块结构。
    description: "",
  });
  const derived = Array.from({ length: count }, (_, idx) =>
    makeCard({
      id: `derived-${idx + 1}`,
      source_discussion_id: discussion.id,
      todo_state: idx % 2 === 0 ? "working" : "done",
      title: `派生任务-${idx + 1}`,
      updated_at: `2026-11-28T${String(idx % 24).padStart(2, "0")}:00:00Z`,
    }),
  );
  return { discussion, projectCards: [discussion, ...derived] };
}

test("CardHeaderInfoCard 里「已派生卡片」与「设备执行记录」是同级兄弟，key 必须互不相同", async () => {
  // 回归背景：这两处曾同为 key={card.id}。兄弟级共用同一个 key 时，父级每次重渲染都会漏掉
  // 条件区块的卸载，旧 DOM 子树残留在抽屉里并逐次叠加，表现为「已派生卡片」整块重复出现多份。
  const source = await readFile(
    path.join(webRoot, "src/features/cards/CardHeaderInfoCard.tsx"),
    "utf8",
  );
  assert.doesNotMatch(source, /key={card\.id}/);
  const keys = source.match(/key={`[^`]*card\.id[^`]*`}/g) ?? [];
  assert.deepEqual(
    [...new Set(keys)].sort(),
    ["key={`derived-${card.id}`}", "key={`device-${card.id}`}"].sort(),
  );
  // 两处都必须仍然绑定 card.id：否则切换讨论卡时折叠状态不会重置。
  assert.equal(keys.length, 2);
});

test("sheet 形态详情只渲染一块「已派生卡片」", async () => {
  await i18n.changeLanguage("zh");
  const { discussion, projectCards } = makeDiscussionWithDerived(48);
  const html = renderHeader(discussion, projectCards, "sheet");

  assert.equal((html.match(/已派生卡片/g) || []).length, 1);
  assert.equal((html.match(/展开全部 \(48\)/g) || []).length, 1);
  // 折叠态默认只列出 4 条，防止整表 48 条被一次性铺开。
  assert.equal((html.match(/派生任务-/g) || []).length, 4);
});

test("桌面端嵌入卡片形态保持不变：自带滚动、仍是单份派生区", async () => {
  await i18n.changeLanguage("zh");
  const { discussion, projectCards } = makeDiscussionWithDerived(48);
  const html = renderHeader(discussion, projectCards, "popover");

  assert.equal((html.match(/已派生卡片/g) || []).length, 1);
  assert.equal((html.match(/展开全部 \(48\)/g) || []).length, 1);
  assert.match(html, /w-80/);
  assert.match(html, /overflow-y-auto/);
});
