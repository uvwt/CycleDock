import test, { after } from "node:test";
import assert from "node:assert/strict";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createElement } from "react";
import { renderToStaticMarkup as renderStatic } from "react-dom/server";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true, hmr: false },
  appType: "custom",
});
after(() => server.close());

await server.ssrLoadModule("/src/shared/preferences.ts");
const { CheckinDisabledTag } = await server.ssrLoadModule(
  "/src/shared/ui/CheckinDisabledTag.tsx",
);
const { PlanSidebar } = await server.ssrLoadModule(
  "/src/features/plans/PlanSidebar.tsx",
);
const { default: PlanPage } = await server.ssrLoadModule(
  "/src/features/plans/PlanPage.tsx",
);
const { buildPlanSidebarGroups } = await server.ssrLoadModule(
  "/src/features/plans/plan-sidebar-model.ts",
);
const { TooltipProvider } = await server.ssrLoadModule(
  "/src/shared/ui/tooltip.tsx",
);
const { ProjectContext } = await server.ssrLoadModule(
  "/src/app/project-context.ts",
);
const { keys } = await server.ssrLoadModule("/src/app/query.ts");

const PROJECT_ID = "proj-1";
const project = {
  id: PROJECT_ID,
  name: "默认项目",
  description: "",
  created_at: "2026-11-01T00:00:00Z",
  updated_at: "2026-11-01T00:00:00Z",
};
const projectValue = {
  projects: [project],
  projectID: PROJECT_ID,
  project,
  isPending: false,
  error: null,
  refetch: () => {},
  setProjectID: () => {},
};

// 所有用例共用同一批测试数据：覆盖关闭巡检、暂停计划、已开启有结果/无记录、旧数据缺字段与关闭后残留旧健康结果。
function makeCard(id, title, overrides = {}) {
  return {
    id,
    project_id: PROJECT_ID,
    kind: "ongoing",
    title,
    description: "",
    ongoing_state: "active",
    health: "unknown",
    created_at: "2026-11-20T08:00:00Z",
    updated_at: "2026-11-22T08:00:00Z",
    ...overrides,
  };
}

function makeSchedule(card, overrides = {}) {
  return {
    id: `sched-${card.id}`,
    card_id: card.id,
    card_title: card.title,
    ongoing_state: card.ongoing_state || "active",
    enabled: true,
    frequency: "daily",
    hour: 8,
    minute: 17,
    timezone: "Asia/Shanghai",
    next_trigger_at: new Date(Date.now() + 24 * 60 * 60 * 1000).toISOString(),
    ...overrides,
  };
}

const disabledCard = makeCard("plan-off", "夜间备份任务", {
  checkin_disabled: true,
});
const healthyCard = makeCard("plan-on", "每日资讯汇总", {
  health: "healthy",
  checkin_disabled: false,
});
const noRecordCard = makeCard("plan-new", "全新模板", {
  health: "unknown",
  checkin_disabled: false,
});
const legacyCard = makeCard("plan-legacy", "旧版定时卡", {
  health: "healthy",
});
const pausedEnabledCard = makeCard("plan-paused-on", "周末报表", {
  ongoing_state: "paused",
  health: "healthy",
  checkin_disabled: false,
});
const pausedDisabledCard = makeCard("plan-paused-off", "节庆提醒", {
  ongoing_state: "paused",
  checkin_disabled: true,
});
const staleCriticalCard = makeCard("plan-off-stale", "磁盘巡检", {
  health: "critical",
  checkin_disabled: true,
});
const warningCard = makeCard("plan-warn", "内存观察", {
  health: "warning",
  checkin_disabled: false,
});

const cards = [
  disabledCard,
  healthyCard,
  noRecordCard,
  legacyCard,
  pausedEnabledCard,
  pausedDisabledCard,
  staleCriticalCard,
  warningCard,
];
const schedules = cards.map((card) => makeSchedule(card));

// 列表行在两种视图里都是 <button>，按标题定位到具体一行，避免读到页面上其他卡片或筛选器的文案。
function rowHTML(html, title) {
  const matches = html
    .split("<button")
    .filter((chunk) => chunk.includes(title))
    .map((chunk) => chunk.split("</button>")[0]);
  assert.equal(matches.length, 1, `应该只匹配到一行「${title}」`);
  return matches[0];
}

function withProviders(queryClient, element, route) {
  return renderStatic(
    createElement(
      QueryClientProvider,
      { client: queryClient },
      createElement(
        MemoryRouter,
        { initialEntries: [route] },
        createElement(
          ProjectContext.Provider,
          { value: projectValue },
          createElement(TooltipProvider, null, element),
        ),
      ),
    ),
  );
}

function renderPlanPage(planCards, planSchedules) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  queryClient.setQueryData(keys.cards(PROJECT_ID), planCards);
  queryClient.setQueryData(keys.schedules(PROJECT_ID), planSchedules);
  return withProviders(
    queryClient,
    createElement(
      Routes,
      null,
      createElement(Route, {
        path: "/plans/:projectID",
        element: createElement(PlanPage),
      }),
    ),
    `/plans/${PROJECT_ID}`,
  );
}

function renderSidebar(sidebarCards, sidebarSchedules, activeCardID) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  queryClient.setQueryData(keys.schedules(PROJECT_ID), sidebarSchedules);
  return withProviders(
    queryClient,
    createElement(PlanSidebar, {
      cards: sidebarCards,
      projectID: PROJECT_ID,
      activeCardID,
      onSelect: () => {},
    }),
    `/plans/${PROJECT_ID}/${activeCardID}`,
  );
}

test("只有明确 checkin_disabled === true 才渲染「巡检已关闭」标签", () => {
  const shown = renderStatic(
    createElement(CheckinDisabledTag, { disabled: true }),
  );
  assert.match(shown, /巡检已关闭/);
  assert.match(shown, /data-testid="checkin-disabled-tag"/);
  // 中性灰标签 + 文字，不靠颜色或悬浮提示才能辨认
  assert.match(shown, /text-muted-foreground/);
  assert.match(shown, /HeartOff|svg/);

  for (const value of [false, undefined, null, "true", 1, {}]) {
    const hidden = renderStatic(
      createElement(CheckinDisabledTag, { disabled: value }),
    );
    assert.equal(hidden, "", `disabled=${JSON.stringify(value)} 不应渲染标签`);
  }
});

test("关闭巡检但计划仍启用：列表行标出「巡检已关闭」，不误标成暂停、异常或待巡检", () => {
  const html = renderPlanPage(cards, schedules);
  const row = rowHTML(html, disabledCard.title);

  assert.match(row, /巡检已关闭/);
  assert.match(row, /data-testid="checkin-disabled-tag"/);
  // 计划本身仍启用：执行时间与下次执行时间照常展示
  assert.match(row, /每天 08:17/);
  assert.match(row, /下次/);

  assert.doesNotMatch(row, /已暂停/);
  assert.doesNotMatch(row, /已归档/);
  assert.doesNotMatch(row, /异常/);
  assert.doesNotMatch(row, /待首次巡检/);
  assert.doesNotMatch(row, /data-health-status/);
});

test("暂停计划与巡检开关互不影响：各自只表达自己的状态", () => {
  const html = renderPlanPage(cards, schedules);

  const pausedOn = rowHTML(html, pausedEnabledCard.title);
  assert.match(pausedOn, /已暂停/);
  assert.doesNotMatch(pausedOn, /巡检已关闭/);
  assert.doesNotMatch(pausedOn, /data-testid="checkin-disabled-tag"/);
  // 暂停的计划仍保留巡检开启时的健康结果
  assert.match(pausedOn, /data-health-status="healthy"/);

  const pausedOff = rowHTML(html, pausedDisabledCard.title);
  assert.match(pausedOff, /已暂停/);
  assert.match(pausedOff, /巡检已关闭/);
  assert.doesNotMatch(pausedOff, /data-health-status/);

  const sidebar = renderSidebar(cards, schedules, pausedEnabledCard.id);
  const sidebarPausedOn = rowHTML(sidebar, pausedEnabledCard.title);
  assert.match(sidebarPausedOn, /已暂停/);
  assert.doesNotMatch(sidebarPausedOn, /巡检已关闭/);

  const sidebarOff = renderSidebar(cards, schedules, pausedDisabledCard.id);
  const sidebarPausedOff = rowHTML(sidebarOff, pausedDisabledCard.title);
  assert.match(sidebarPausedOff, /已暂停/);
  assert.match(sidebarPausedOff, /巡检已关闭/);
});

test("已开启巡检的卡片保持原样：有结果照常显示健康徽章，无记录不误标关闭", () => {
  const html = renderPlanPage(cards, schedules);

  const healthyRow = rowHTML(html, healthyCard.title);
  assert.match(healthyRow, /data-health-status="healthy"/);
  assert.match(healthyRow, /正常/);
  assert.doesNotMatch(healthyRow, /巡检已关闭/);
  assert.doesNotMatch(healthyRow, /data-testid="checkin-disabled-tag"/);

  const noRecordRow = rowHTML(html, noRecordCard.title);
  assert.doesNotMatch(noRecordRow, /巡检已关闭/);
  assert.doesNotMatch(noRecordRow, /data-health-status/);
  assert.doesNotMatch(noRecordRow, /待首次巡检/);

  // 侧边栏：已开启且有结果、需关注的卡仍展示原健康徽章，不出现巡检关闭标签
  const sidebar = renderSidebar(cards, schedules, healthyCard.id);
  const sidebarWarn = rowHTML(sidebar, warningCard.title);
  assert.match(sidebarWarn, /data-health-status="warning"/);
  assert.match(sidebarWarn, /需留意/);
  assert.doesNotMatch(sidebarWarn, /巡检已关闭/);
  const sidebarHealthy = rowHTML(sidebar, healthyCard.title);
  assert.doesNotMatch(sidebarHealthy, /巡检已关闭/);
  assert.doesNotMatch(sidebarHealthy, /data-health-status/);
});

test("字段缺失的旧数据不得显示「巡检已关闭」", () => {
  assert.equal(legacyCard.checkin_disabled, undefined);
  const html = renderPlanPage(cards, schedules);
  const legacyRow = rowHTML(html, legacyCard.title);
  assert.doesNotMatch(legacyRow, /巡检已关闭/);
  assert.match(legacyRow, /data-health-status="healthy"/);

  const sidebar = renderSidebar(cards, schedules, disabledCard.id);
  const sidebarLegacy = rowHTML(sidebar, legacyCard.title);
  assert.doesNotMatch(sidebarLegacy, /巡检已关闭/);
});

test("开关切换后标签跟随刷新出现与移除，关闭时旧健康结果不泄露", () => {
  const off = makeCard("plan-toggle", "开关切换卡", {
    checkin_disabled: false,
    health: "healthy",
  });
  const on = { ...off, checkin_disabled: true, health: "unknown" };
  const toggleSchedules = [makeSchedule(off)];

  const pageOff = renderPlanPage([off], toggleSchedules);
  assert.doesNotMatch(rowHTML(pageOff, off.title), /巡检已关闭/);
  assert.match(rowHTML(pageOff, off.title), /data-health-status="healthy"/);

  const pageOn = renderPlanPage([on], toggleSchedules);
  assert.match(rowHTML(pageOn, on.title), /巡检已关闭/);
  assert.doesNotMatch(rowHTML(pageOn, on.title), /data-health-status/);

  const pageBackOff = renderPlanPage([off], toggleSchedules);
  assert.doesNotMatch(rowHTML(pageBackOff, off.title), /巡检已关闭/);

  const sidebarOff = renderSidebar([off], toggleSchedules, off.id);
  assert.doesNotMatch(rowHTML(sidebarOff, off.title), /巡检已关闭/);
  const sidebarOn = renderSidebar([on], toggleSchedules, on.id);
  assert.match(rowHTML(sidebarOn, on.title), /巡检已关闭/);

  // 后端在关闭巡检后会把 health 归为 unknown；这里额外验证即使旧数据还带着 critical，
  // 列表行也不展示可见的健康徽章（角落状态点走既有焦点规则，不随本次改动）。
  const stale = rowHTML(
    renderPlanPage([staleCriticalCard], [makeSchedule(staleCriticalCard)]),
    staleCriticalCard.title,
  );
  assert.match(stale, /巡检已关闭/);
  assert.doesNotMatch(stale, /data-health-status/);
  assert.doesNotMatch(stale, />异常</);

  const groups = buildPlanSidebarGroups([staleCriticalCard, warningCard]);
  assert.deepEqual(
    groups.map((group) => group.key),
    ["attention", "active"],
  );
  assert.deepEqual(
    groups[0].cards.map((card) => card.id),
    [warningCard.id],
  );
  assert.deepEqual(
    groups[1].cards.map((card) => card.id),
    [staleCriticalCard.id],
  );
});
