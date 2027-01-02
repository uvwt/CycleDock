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
const { PlanSidebar } = await server.ssrLoadModule(
  "/src/features/plans/PlanSidebar.tsx",
);
const { default: PlanPage } = await server.ssrLoadModule(
  "/src/features/plans/PlanPage.tsx",
);
const {
  buildPlanSidebarGroups,
  getPlanCardFocusReason,
  getPlanCardVisualStatus,
  isPlanActivelyRunning,
} = await server.ssrLoadModule("/src/features/plans/plan-sidebar-model.ts");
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

// 运行中 / 运行结束 / 关闭巡检的测试数据：全部是隔离环境里的临时卡，不碰真实任务。
const runningWarnCard = makeCard("run-warn", "磁盘空间巡检", {
  health: "warning",
  current_attempt_status: "running",
});
const finishedWarnCard = makeCard("done-warn", "证书到期巡检", {
  health: "warning",
  current_attempt_status: "completed",
});
const finishedHealthyCard = makeCard("done-ok", "备份恢复演练", {
  health: "healthy",
  current_attempt_status: "completed",
});
const disabledRunningCard = makeCard("off-run", "日志归档", {
  checkin_disabled: true,
  health: "critical",
  current_attempt_status: "running",
});
const queuedWarnCard = makeCard("queued-warn", "排队中的报表", {
  health: "warning",
  current_attempt_status: "queued",
});
const runningCriticalCard = makeCard("run-crit", "服务探活", {
  health: "critical",
  current_attempt_status: "running",
});

const cards = [
  runningWarnCard,
  finishedWarnCard,
  finishedHealthyCard,
  disabledRunningCard,
  queuedWarnCard,
  runningCriticalCard,
];
const schedules = cards.map((card) => makeSchedule(card));

const WARNING_INLINE =
  /<span data-health-status="warning" class="inline-flex items-center gap-1 leading-none/;
const WARNING_PILL =
  /<span data-health-status="warning" class="inline-flex items-center rounded-full border/;
// 运行标识已收敛为行首状态点：没有文字，识别靠 data-testid 与绿/青底色。
const RUNNING_DOT =
  /<span data-testid="plan-running-badge"[^>]*aria-label="正在执行"/;

// 列表行与侧边栏条目都是 <button>，按标题定位到具体一行，避免读到其他卡片或分组标题。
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

function renderSidebar(sidebarCards, sidebarSchedules, activeCardID = "") {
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

test("运行中判定只认实时 running：排队、启用计划、上次执行结果都不算", () => {
  const running = { id: "a", current_attempt_status: "running" };
  const queued = { id: "a", current_attempt_status: "queued" };
  const completed = { id: "a", current_attempt_status: "completed" };

  assert.equal(isPlanActivelyRunning(running), true);
  assert.equal(isPlanActivelyRunning(queued), false);
  assert.equal(isPlanActivelyRunning(completed), false);
  // 没有任何执行状态的启用卡片（计划在跑不代表 Agent 正在执行）
  assert.equal(isPlanActivelyRunning({ id: "a" }), false);

  // 正在查看的卡片以流式状态为准：列表缓存还停在 running，但流式已结束
  assert.equal(isPlanActivelyRunning(running, "a", "completed"), false);
  assert.equal(isPlanActivelyRunning(running, "a", "queued"), false);
  assert.equal(isPlanActivelyRunning({ id: "a" }, "a", "running"), true);
  // 其他卡片的实时状态不影响这张卡
  assert.equal(isPlanActivelyRunning(queued, "b", "running"), false);
});

test("状态点：排队不再亮运行绿点，「需留意」照常显示", () => {
  assert.equal(getPlanCardVisualStatus(runningWarnCard), "answering");
  assert.equal(getPlanCardVisualStatus(queuedWarnCard), "warning");
  assert.equal(getPlanCardVisualStatus(finishedWarnCard), "warning");
  assert.equal(getPlanCardVisualStatus(finishedHealthyCard), "idle");
});

test("列表行：执行中是绿点主显，「需留意」恢复与其他卡一致的琥珀药丸", () => {
  const html = renderPlanPage(cards, schedules);
  const row = rowHTML(html, "磁盘空间巡检");

  // 运行标识只剩行首一个绿点，不再占文字位置，也不再额外渲染右侧徽标
  assert.match(row, RUNNING_DOT);
  assert.match(row, /data-testid="plan-running-badge"/);
  assert.match(row, /aria-label="正在执行"/);
  assert.doesNotMatch(row, />正在执行</);
  assert.equal(
    (row.match(/data-testid="plan-running-badge"/g) ?? []).length,
    1,
    "同一行只应有一个运行标识圆点",
  );
  assert.equal(
    (row.match(/bg-emerald-500/g) ?? []).length,
    1,
    "同一行只应有一个运行绿点",
  );
  // 警告没有被清除，也不再降级成无底色小字
  assert.match(row, /需留意/);
  assert.match(row, WARNING_PILL);
  assert.doesNotMatch(row, WARNING_INLINE);
  // 主次顺序：绿点排在「需留意」之前
  assert.ok(
    row.indexOf("正在执行") < row.indexOf("需留意"),
    "运行标识应该排在「需留意」之前",
  );
});

test("列表行：运行结束仍是「需留意」时恢复完整警告徽章", () => {
  const row = rowHTML(renderPlanPage(cards, schedules), "证书到期巡检");

  assert.doesNotMatch(row, /data-testid="plan-running-badge"/);
  assert.doesNotMatch(row, /正在执行/);
  assert.match(row, /需留意/);
  assert.match(row, WARNING_PILL);
});

test("列表行：运行结束恢复健康时显示正常状态，不再提示需留意", () => {
  const row = rowHTML(renderPlanPage(cards, schedules), "备份恢复演练");

  assert.doesNotMatch(row, /data-testid="plan-running-badge"/);
  assert.doesNotMatch(row, /需留意/);
  assert.match(row, /data-health-status="healthy"/);
});

test("列表行：巡检关闭但正在执行时，运行标识与「巡检已关闭」都可见", () => {
  const row = rowHTML(renderPlanPage(cards, schedules), "日志归档");

  assert.match(row, /data-testid="plan-running-badge"/);
  assert.match(row, /data-testid="checkin-disabled-tag"/);
  assert.match(row, /巡检已关闭/);
  // 关闭巡检后旧的健康结果仍按既有规则屏蔽
  assert.doesNotMatch(row, /data-health-status/);
  assert.ok(
    row.indexOf("正在执行") < row.indexOf("巡检已关闭"),
    "运行标识应该排在「巡检已关闭」之前",
  );
});

test("列表行：排队中不算运行中，警告保持完整徽章", () => {
  const row = rowHTML(renderPlanPage(cards, schedules), "排队中的报表");

  assert.doesNotMatch(row, /data-testid="plan-running-badge"/);
  assert.doesNotMatch(row, /正在执行/);
  assert.match(row, WARNING_PILL);
});

test("列表行：异常（critical）优先级不受影响", () => {
  const row = rowHTML(renderPlanPage(cards, schedules), "服务探活");

  assert.match(row, /data-testid="plan-running-badge"/);
  assert.match(
    row,
    /<span data-health-status="critical" class="inline-flex items-center rounded-full border/,
  );
});

test("侧边栏：执行中是绿点主显，「需留意」保持琥珀药丸", () => {
  const row = rowHTML(renderSidebar(cards, schedules), "磁盘空间巡检");

  assert.match(row, RUNNING_DOT);
  assert.match(row, /aria-label="正在执行"/);
  assert.match(row, /需留意/);
  assert.match(row, WARNING_PILL);
  assert.doesNotMatch(row, WARNING_INLINE);
  assert.ok(row.indexOf("正在执行") < row.indexOf("需留意"));

  // 分组与排序不变：仍需留意卡片留在「需关注」分组
  const groups = buildPlanSidebarGroups(cards);
  const attention = groups.find((group) => group.key === "attention");
  assert.ok(
    attention.cards.some((card) => card.id === "run-warn"),
    "运行中的需留意卡片应继续留在需关注分组",
  );
});

test("运行标识：内置认领是绿点，外部认领用青点区分且说明写进悬停提示", () => {
  const externalCard = makeCard("run-ext", "外部认领巡检", {
    health: "healthy",
    current_attempt_status: "running",
    current_attempt_runner_kind: "oauth_client",
    current_attempt_runner_name: "Codex",
  });
  const builtinCard = makeCard("run-builtin", "内置认领巡检", {
    health: "healthy",
    current_attempt_status: "running",
    current_attempt_runner_kind: "builtin_cycle",
  });
  const html = renderPlanPage(
    [externalCard, builtinCard],
    [makeSchedule(externalCard), makeSchedule(builtinCard)],
  );
  const dots =
    html.match(
      /<span data-testid="plan-running-badge"[^>]*>[\s\S]*?<\/span><\/span>/g,
    ) ?? [];

  assert.equal(dots.length, 2, "两张运行中的卡各有一个圆点");
  assert.equal(
    dots.filter((tag) => tag.includes("bg-cyan-500")).length,
    1,
    "外部认领必须用青点，不能与内置绿点混在一起",
  );
  assert.equal(
    dots.filter((tag) => tag.includes("bg-emerald-500")).length,
    1,
    "内置认领保持绿点",
  );
  // 圆点不占文字，但悬停/读屏仍能读到「正在执行」和认领来源
  assert.match(
    rowHTML(html, "外部认领巡检"),
    /title="正在执行 · 外部认领 · Codex/,
  );
  assert.match(rowHTML(html, "内置认领巡检"), /title="正在执行 · 内置 Cycle/);
});

test("侧边栏：运行结束后按最新巡检结果恢复展示", () => {
  const html = renderSidebar(cards, schedules);

  const recoveredWarn = rowHTML(html, "证书到期巡检");
  assert.doesNotMatch(recoveredWarn, /data-testid="plan-running-badge"/);
  assert.match(recoveredWarn, WARNING_PILL);

  const recoveredHealthy = rowHTML(html, "备份恢复演练");
  assert.doesNotMatch(recoveredHealthy, /正在执行/);
  assert.doesNotMatch(recoveredHealthy, /data-health-status/);
});

test("侧边栏：巡检关闭的运行中卡片同时显示运行标识与「巡检已关闭」", () => {
  const row = rowHTML(renderSidebar(cards, schedules), "日志归档");

  assert.match(row, /data-testid="plan-running-badge"/);
  assert.match(row, /巡检已关闭/);
  assert.doesNotMatch(row, /data-health-status/);
  assert.ok(row.indexOf("正在执行") < row.indexOf("巡检已关闭"));
});

// 手机侧边栏列表是快速切换器（Sheet 内容走 portal，SSR 渲染为空），这里只校验它复用的判定口径，
// 实际渲染由 e2e/plan-checkin-disabled-proof.py 在 390 宽浏览器里核对。
test("手机列表口径：运行中的定时卡进入焦点时仍保留「需留意」原因，排队不算运行中", () => {
  assert.equal(getPlanCardFocusReason(runningWarnCard), "warning");
  assert.equal(getPlanCardFocusReason(queuedWarnCard), "warning");
  assert.equal(getPlanCardFocusReason(finishedWarnCard), "warning");
  assert.equal(getPlanCardFocusReason(finishedHealthyCard), null);
  assert.equal(
    getPlanCardFocusReason(
      makeCard("plain-run", "普通定时任务", {
        current_attempt_status: "running",
      }),
    ),
    "answering",
  );
});

test("手机列表口径：关闭巡检后不再拿旧巡检结果当焦点原因", () => {
  assert.equal(getPlanCardFocusReason(disabledRunningCard), "answering");
  assert.equal(
    getPlanCardFocusReason(
      makeCard("off-idle", "关闭巡检的旧异常卡", {
        checkin_disabled: true,
        health: "critical",
      }),
    ),
    null,
  );
});
