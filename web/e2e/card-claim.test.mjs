import test, { after } from "node:test";
import assert from "node:assert/strict";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createElement } from "react";
import { renderToStaticMarkup as renderStatic } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true },
  appType: "custom",
});
after(() => server.close());

// 初始化 i18next 实例，确保 SSR 测试中 t("{{name}} 已认领", ...) 与真实浏览器一致执行插值。
await server.ssrLoadModule("/src/shared/preferences.ts");

const {
  buildClaimTooltip,
  formatClaimClockTime,
  formatClaimCompactSubtitle,
  formatClaimElapsed,
  formatClaimFullTime,
  formatClaimRunnerName,
  getCardClaimInfo,
} = await server.ssrLoadModule("/src/shared/lib/card-claim.ts");
const { default: BoardPage } = await server.ssrLoadModule(
  "/src/features/board/BoardPage.tsx",
);
const { WorkSidebar } = await server.ssrLoadModule(
  "/src/features/board/WorkSidebar.tsx",
);
const { CardHeaderInfoCard } = await server.ssrLoadModule(
  "/src/features/cards/CardHeaderInfoCard.tsx",
);
const { ConversationView } = await server.ssrLoadModule(
  "/src/features/timeline/ConversationView.tsx",
);
const { default: PlanPage } = await server.ssrLoadModule(
  "/src/features/plans/PlanPage.tsx",
);
const { TooltipProvider } = await server.ssrLoadModule(
  "/src/shared/ui/tooltip.tsx",
);
const { ProjectContext } = await server.ssrLoadModule(
  "/src/app/project-context.ts",
);
const { keys } = await server.ssrLoadModule("/src/app/query.ts");
const { ModelSelection } = await server.ssrLoadModule(
  "/src/features/models/model-selection.ts",
);

function renderApp(element, cards = []) {
  const queryClient = new QueryClient();
  queryClient.setQueryData(keys.cards("proj-1"), cards);
  queryClient.setQueryData(keys.schedules("proj-1"), []);
  queryClient.setQueryData(["agent-status"], { model_configured: true });
  return renderStatic(
    createElement(
      MemoryRouter,
      null,
      createElement(
        QueryClientProvider,
        { client: queryClient },
        createElement(
          ProjectContext.Provider,
          {
            value: {
              projects: [{ id: "proj-1", name: "默认项目", description: "" }],
              projectID: "proj-1",
              isPending: false,
              refetch() {},
              setProjectID() {},
            },
          },
          createElement(
            ModelSelection.Provider,
            { value: { selectedRouteId: null, selectRouteId() {} } },
            createElement(TooltipProvider, null, element),
          ),
        ),
      ),
    ),
  );
}

test("getCardClaimInfo 区分 running 已认领、queued 排队中与外部/内置认领者", () => {
  const externalClaim = getCardClaimInfo({
    current_attempt_status: "running",
    current_attempt_started_at: "2026-12-01T13:45:00Z",
    current_attempt_runner_name: "Google Antigravity",
    current_attempt_runner_kind: "oauth_client",
  });
  assert.deepEqual(externalClaim, {
    claimed: true,
    runnerName: "Google Antigravity",
    runnerKind: "oauth_client",
    isExternal: true,
    claimedAt: "2026-12-01T13:45:00Z",
  });

  const builtinClaim = getCardClaimInfo({
    current_attempt_status: "running",
    current_attempt_started_at: "2026-12-01T13:45:00Z",
    current_attempt_runner_name: "Cycle Agent",
    current_attempt_runner_kind: "cycle_agent",
  });
  assert.equal(builtinClaim.claimed, true);
  assert.equal(builtinClaim.runnerName, "Cycle");
  assert.equal(builtinClaim.isExternal, false);

  const queued = getCardClaimInfo({
    current_attempt_status: "queued",
    current_attempt_runner_name: "Cycle Agent",
    current_attempt_runner_kind: "cycle_agent",
  });
  assert.equal(queued.claimed, false);

  const clearedByLive = getCardClaimInfo(
    {
      current_attempt_status: "running",
      current_attempt_started_at: "2026-12-01T13:45:00Z",
      current_attempt_runner_name: "Google Antigravity",
      current_attempt_runner_kind: "oauth_client",
    },
    { status: "running", finished: true },
  );
  assert.equal(clearedByLive.claimed, false);

  assert.equal(formatClaimRunnerName("Cycle Agent", "cycle_agent"), "Cycle");
  assert.equal(formatClaimRunnerName("", "cycle_agent"), "Cycle");
  assert.equal(formatClaimRunnerName("Claude Code", "oauth_client"), "Claude Code");
});

test("认领时间格式化覆盖当日、同年跨日、跨年、持续时长与悬停文案", () => {
  const nowDate = new Date(2026, 11, 1, 21, 50, 0);
  const nowMs = nowDate.getTime();

  const sameDay = new Date(2026, 11, 1, 21, 45, 12).toISOString();
  assert.equal(formatClaimClockTime(sameDay, nowMs), "21:45");
  assert.equal(formatClaimFullTime(sameDay), "2026-12-01 21:45:12");
  assert.equal(formatClaimElapsed(sameDay, nowMs), "4m");

  const justNow = new Date(2026, 11, 1, 21, 49, 30).toISOString();
  assert.equal(formatClaimElapsed(justNow, nowMs), "刚刚");

  const yesterday = new Date(2026, 10, 30, 9, 5, 0).toISOString();
  assert.equal(formatClaimClockTime(yesterday, nowMs), "11/30 09:05");
  assert.equal(formatClaimElapsed(yesterday, nowMs), "1d 12h");

  const lastYear = new Date(2025, 4, 8, 8, 3, 0).toISOString();
  assert.equal(formatClaimClockTime(lastYear, nowMs), "2025/05/08 08:03");

  assert.equal(formatClaimClockTime("", nowMs), "");
  assert.equal(formatClaimClockTime("not-a-date", nowMs), "");

  const claim = getCardClaimInfo({
    current_attempt_status: "running",
    current_attempt_started_at: sameDay,
    current_attempt_runner_name: "Google Antigravity",
    current_attempt_runner_kind: "oauth_client",
  });
  assert.equal(
    formatClaimCompactSubtitle(claim, nowMs),
    "Google Antigravity · 21:45",
  );
  const tooltip = buildClaimTooltip(claim, nowMs);
  assert.match(tooltip, /Google Antigravity 已认领/);
  assert.match(tooltip, /认领时间：2026-12-01 21:45:12/);
  assert.match(tooltip, /已持续 4m/);
});

test("BoardPage、WorkSidebar、CardHeaderInfoCard、ExecutionStatus 与 PlanPage 正确渲染认领效果与认领时间", () => {
  const claimedAt = new Date(Date.now() - 5 * 60 * 1000).toISOString();
  const claimedTodo = {
    id: "todo-claimed",
    project_id: "proj-1",
    kind: "todo",
    title: "已认领的前端任务",
    description: "验证流光效果和认领时间",
    todo_state: "working",
    current_attempt_status: "running",
    current_attempt_started_at: claimedAt,
    current_attempt_runner_name: "Google Antigravity",
    current_attempt_runner_kind: "oauth_client",
    created_at: claimedAt,
    updated_at: claimedAt,
  };
  const idleTodo = {
    id: "todo-idle",
    project_id: "proj-1",
    kind: "todo",
    title: "未认领的待办任务",
    description: "",
    todo_state: "todo",
    created_at: claimedAt,
    updated_at: claimedAt,
  };
  const claimedOngoing = {
    id: "ongoing-claimed",
    project_id: "proj-1",
    kind: "ongoing",
    title: "定时巡检任务",
    description: "",
    ongoing_state: "active",
    health: "healthy",
    current_attempt_status: "running",
    current_attempt_started_at: claimedAt,
    current_attempt_runner_name: "Cycle Agent",
    current_attempt_runner_kind: "cycle_agent",
    created_at: claimedAt,
    updated_at: claimedAt,
  };

  // 1. 看板视图
  const boardHtml = renderApp(createElement(BoardPage), [claimedTodo, idleTodo]);
  assert.match(boardHtml, /data-claimed="true"/);
  assert.match(boardHtml, /claimed-card-shimmer/);
  assert.match(boardHtml, /claimed-card-surface/);
  assert.match(boardHtml, /Google Antigravity 已认领/);
  assert.match(boardHtml, /data-claimed-time="true"/);
  assert.match(boardHtml, /认领于/);
  assert.equal((boardHtml.match(/data-claimed="true"/g) || []).length, 1);

  // 2. 任务侧边栏（激活进行中任务，展开进行中分组后展示已认领标识与紧凑认领时刻）
  const sidebarHtml = renderApp(
    createElement(WorkSidebar, {
      cards: [claimedTodo, idleTodo],
      activeCardID: "todo-claimed",
      onSelect() {},
    }),
    [claimedTodo, idleTodo],
  );
  assert.equal((sidebarHtml.match(/data-claimed="true"/g) || []).length, 1);
  assert.match(sidebarHtml, /Google Antigravity ·/);

  // 3. 卡片详情信息卡
  const infoHtml = renderApp(
    createElement(CardHeaderInfoCard, {
      card: claimedTodo,
      detail: {
        card: claimedTodo,
        current_attempt: {
          id: "att-1",
          turn_id: "turn-1",
          attempt_number: 1,
          reason: "initial",
          status: "running",
          runner_name: "Google Antigravity",
          runner_kind: "oauth_client",
          created_at: claimedAt,
          started_at: claimedAt,
        },
        timeline: [],
        pending_turns: [],
        attempt_history: [],
        schedules: [],
        health: "unknown",
        last_checkin: null,
      },
    }),
    [claimedTodo],
  );
  assert.match(infoHtml, /data-testid="card-claim-info"/);
  assert.match(infoHtml, /认领状态/);
  assert.match(infoHtml, /外部客户端/);
  assert.match(infoHtml, /Google Antigravity/);
  assert.match(infoHtml, /认领时间/);

  // 4. 对话时间线运行中气泡显示外部认领者名称与认领时刻
  const timelineHtml = renderApp(
    createElement(ConversationView, {
      events: [
        {
          id: "ev-1",
          sequence: 1,
          type: "comment",
          actor_kind: "human",
          actor_name: "Human",
          content: "请执行",
          created_at: claimedAt,
        },
      ],
      cardKind: "todo",
      pendingTurns: [],
      currentAttempt: {
        id: "att-ext",
        turn_id: "turn-1",
        source_event_id: "ev-1",
        attempt_number: 1,
        reason: "initial",
        status: "running",
        runner_name: "Google Antigravity",
        runner_kind: "oauth_client",
        created_at: claimedAt,
        started_at: claimedAt,
      },
      attemptHistory: [],
      onRetryAttempt() {},
    }),
    [claimedTodo],
  );
  assert.match(timelineHtml, />Google Antigravity</);
  assert.match(timelineHtml, /认领于/);

  // 5. 定时任务总览页展示认领视觉与认领胶囊
  const planHtml = renderApp(createElement(PlanPage), [claimedOngoing]);
  assert.match(planHtml, /data-claimed="true"/);
  assert.match(planHtml, /Cycle 已认领/);
  assert.match(planHtml, /data-claimed-time="true"/);
});
