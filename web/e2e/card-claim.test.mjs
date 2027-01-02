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

// 初始化 i18next，保证 SSR 中 t() 与真实浏览器使用同一份文案。
const { i18n } = await server.ssrLoadModule("/src/shared/preferences.ts");

const { formatClaimSummary, formatClaimTime, getCardClaim } =
  await server.ssrLoadModule("/src/shared/lib/card-claim.ts");
const { CardStatusDot } = await server.ssrLoadModule(
  "/src/shared/ui/CardStatusDot.tsx",
);
const { default: BoardPage } = await server.ssrLoadModule(
  "/src/features/board/BoardPage.tsx",
);
const { CardHeaderInfoCard } = await server.ssrLoadModule(
  "/src/features/cards/CardHeaderInfoCard.tsx",
);
const { ConversationView } = await server.ssrLoadModule(
  "/src/features/timeline/ConversationView.tsx",
);
const { ExecutionStatus } = await server.ssrLoadModule(
  "/src/features/timeline/ExecutionStatus.tsx",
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
            TooltipProvider,
            null,
            element,
          ),
        ),
      ),
    ),
  );
}

// 用本地时间构造认领时刻，避免断言依赖运行机器的时区。
const claimedDate = new Date(2026, 11, 2, 19, 20, 30);
const claimedAt = claimedDate.toISOString();
const claimedTime = "2026-12-02 19:20";
const claimedTimeZh = "2026年12月2日 19:20";

const externalClaimFields = {
  current_attempt_status: "running",
  current_attempt_started_at: claimedAt,
  current_attempt_runner_name: "Google Antigravity",
  current_attempt_runner_kind: "oauth_client",
};
const builtinClaimFields = {
  current_attempt_status: "running",
  current_attempt_started_at: claimedAt,
  current_attempt_runner_name: "Cycle Agent",
  current_attempt_runner_kind: "cycle_agent",
};

function todoCard(id, title, fields = {}) {
  return {
    id,
    project_id: "proj-1",
    kind: "todo",
    title,
    description: "",
    todo_state: "working",
    created_at: claimedAt,
    updated_at: claimedAt,
    ...fields,
  };
}

test("只有 running 且带认领来源的 Attempt 才算已认领，并区分外部与内置", () => {
  const external = getCardClaim(externalClaimFields);
  assert.equal(external.external, true);
  assert.equal(external.runnerName, "Google Antigravity");
  assert.equal(external.startedAt, claimedAt);

  assert.equal(getCardClaim(builtinClaimFields).external, false);
  assert.equal(
    getCardClaim({ ...externalClaimFields, current_attempt_status: "queued" }),
    null,
  );
  assert.equal(
    getCardClaim({
      current_attempt_status: "running",
      current_attempt_started_at: claimedAt,
    }),
    null,
  );
  assert.equal(getCardClaim(undefined), null);
});

test("认领摘要包含来源与本地认领时间，时间缺失时只展示来源", () => {
  const identity = (key) => key;
  assert.equal(formatClaimTime(claimedAt), claimedTime);
  assert.equal(formatClaimTime("not-a-date"), "");
  assert.equal(formatClaimTime("not-a-date", "zh"), "");
  assert.equal(
    formatClaimTime(new Date(2026, 0, 4, 0, 5).toISOString(), "zh"),
    "2026年1月4日 00:05",
  );

  assert.equal(
    formatClaimSummary(getCardClaim(externalClaimFields), identity),
    `外部认领 · Google Antigravity · ${claimedTime}`,
  );
  assert.equal(
    formatClaimSummary(getCardClaim(builtinClaimFields), identity),
    `内置 Cycle · ${claimedTime}`,
  );
  assert.equal(
    formatClaimSummary(
      getCardClaim({ ...externalClaimFields, current_attempt_started_at: "" }),
      identity,
    ),
    "外部认领 · Google Antigravity",
  );
});

test("状态点：内置 Cycle 保持绿色，外部认领换青色，悬停提示认领来源与时间", () => {
  const builtinHtml = renderApp(
    createElement(CardStatusDot, {
      status: "answering",
      claim: builtinClaimFields,
    }),
  );
  assert.match(builtinHtml, /bg-emerald-500/);
  assert.doesNotMatch(builtinHtml, /cyan/);
  assert.match(builtinHtml, new RegExp(`title="内置 Cycle · ${claimedTime}"`));

  const externalHtml = renderApp(
    createElement(CardStatusDot, {
      status: "answering",
      claim: externalClaimFields,
    }),
  );
  assert.match(externalHtml, /bg-cyan-500/);
  assert.doesNotMatch(externalHtml, /emerald/);
  assert.match(
    externalHtml,
    new RegExp(`title="外部认领 · Google Antigravity · ${claimedTime}"`),
  );

  // 排队中或旧快照没有认领来源时，保持原有绿色与默认提示。
  const queuedHtml = renderApp(
    createElement(CardStatusDot, {
      status: "answering",
      claim: { ...externalClaimFields, current_attempt_status: "queued" },
    }),
  );
  assert.match(queuedHtml, /bg-emerald-500/);
  assert.match(queuedHtml, /title="Agent 正在回答…"/);
});

test("看板卡片只通过状态点颜色区分认领来源，不新增徽章与动效", () => {
  const html = renderApp(createElement(BoardPage), [
    todoCard("todo-external", "外部认领任务", externalClaimFields),
    todoCard("todo-builtin", "内置执行任务", builtinClaimFields),
    todoCard("todo-idle", "未执行任务", { todo_state: "todo" }),
  ]);
  assert.equal((html.match(/bg-cyan-500/g) || []).length, 1);
  assert.equal((html.match(/bg-emerald-500 shadow/g) || []).length, 1);
  assert.match(
    html,
    new RegExp(`title="外部认领 · Google Antigravity · ${claimedTime}"`),
  );
  assert.match(html, new RegExp(`title="内置 Cycle · ${claimedTime}"`));
  assert.doesNotMatch(html, /claimed-card|data-claimed/);
});

test("卡片详情信息卡用元信息小字展示认领来源与时间，并在执行结束后隐藏", () => {
  const externalCard = todoCard("todo-external", "外部认领任务", externalClaimFields);
  const externalHtml = renderApp(
    createElement(CardHeaderInfoCard, { card: externalCard }),
    [externalCard],
  );
  assert.match(
    externalHtml,
    new RegExp(`外部认领 · Google Antigravity · ${claimedTimeZh}`),
  );
  assert.match(externalHtml, /text-cyan-600/);

  const builtinCard = todoCard("todo-builtin", "内置执行任务", builtinClaimFields);
  const builtinHtml = renderApp(
    createElement(CardHeaderInfoCard, { card: builtinCard }),
    [builtinCard],
  );
  assert.match(builtinHtml, new RegExp(`内置 Cycle · ${claimedTimeZh}`));
  // 内置认领这一行退成中性元信息色，前置圆点同样中性；外部认领与上方状态标识保持原配色。
  const builtinClaimMarkup = builtinHtml.slice(
    builtinHtml.lastIndexOf("<div", builtinHtml.indexOf("内置 Cycle · ")),
    builtinHtml.indexOf("内置 Cycle · "),
  );
  assert.match(builtinClaimMarkup, /text-muted-foreground/);
  assert.match(builtinClaimMarkup, /bg-muted-foreground\/60/);
  assert.doesNotMatch(builtinClaimMarkup, /emerald|cyan/);

  // 详情快照已无 running Attempt 时不再残留认领信息。
  const finishedHtml = renderApp(
    createElement(CardHeaderInfoCard, {
      card: externalCard,
      detail: {
        card: externalCard,
        current_attempt: null,
        timeline: [],
        pending_turns: [],
        attempt_history: [],
        schedules: [],
        health: "unknown",
        last_checkin: null,
      },
    }),
    [externalCard],
  );
  assert.doesNotMatch(
    finishedHtml,
    new RegExp(`Google Antigravity|外部认领 ·|内置 Cycle ·|${claimedTime}`),
  );

  const idleCard = todoCard("todo-idle", "未执行任务", { todo_state: "todo" });
  const idleHtml = renderApp(
    createElement(CardHeaderInfoCard, { card: idleCard }),
    [idleCard],
  );
  assert.doesNotMatch(
    idleHtml,
    new RegExp(`外部认领 ·|内置 Cycle ·|${claimedTime}`),
  );
});

test("英文卡片详情沿用原日期格式", async () => {
  const originalLanguage = i18n.language;
  await i18n.changeLanguage("en");
  try {
    const card = todoCard("todo-builtin", "Built-in task", builtinClaimFields);
    const html = renderApp(createElement(CardHeaderInfoCard, { card }), [card]);
    assert.ok(html.includes(`Built-in Cycle · ${claimedTime}`));
    assert.ok(!html.includes(claimedTimeZh));
  } finally {
    await i18n.changeLanguage(originalLanguage);
  }
});

test("时间线运行中气泡只保留执行方与实时耗时，不再输出绝对认领时间", () => {
  const externalCard = todoCard("todo-external", "外部认领任务", externalClaimFields);
  const runningAttempt = {
    id: "att-ext",
    turn_id: "turn-1",
    source_event_id: "ev-1",
    attempt_number: 1,
    reason: "initial",
    status: "running",
    created_at: claimedAt,
    started_at: claimedAt,
  };
  const externalHtml = renderApp(
    createElement(ConversationView, {
      card: externalCard,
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
      currentAttempt: runningAttempt,
      attemptHistory: [],
      onRetryAttempt() {},
      onOpenTrace() {},
    }),
    [externalCard],
  );
  assert.match(externalHtml, /text-cyan-600[^>]*>Google Antigravity</);
  // 认领来源照旧区分，但红框里的绝对认领时间与多余分隔符不再渲染。
  assert.doesNotMatch(externalHtml, new RegExp(claimedTime));
  assert.doesNotMatch(externalHtml, /\d{4}-\d{2}-\d{2} \d{2}:\d{2}/);
  // 实时耗时与执行链路展开入口保留。
  assert.match(externalHtml, /\d+:\d{2} ›/);

  const builtinCard = todoCard("todo-builtin", "内置执行任务", builtinClaimFields);
  const builtinHtml = renderApp(
    createElement(ConversationView, {
      card: builtinCard,
      events: [],
      cardKind: "todo",
      pendingTurns: [],
      currentAttempt: runningAttempt,
      attemptHistory: [],
      onRetryAttempt() {},
      onOpenTrace() {},
    }),
    [builtinCard],
  );
  assert.match(builtinHtml, />Cycle</);
  assert.doesNotMatch(builtinHtml, new RegExp(claimedTime));
  assert.doesNotMatch(builtinHtml, /\d{4}-\d{2}-\d{2} \d{2}:\d{2}/);
  assert.match(builtinHtml, /\d+:\d{2} ›/);
});

test("已完成消息仍保留状态、耗时与链路入口，不出现绝对时间", () => {
  const card = todoCard("todo-external", "外部认领任务", externalClaimFields);
  const completedAttempt = {
    id: "att-done",
    turn_id: "turn-1",
    source_event_id: "ev-1",
    attempt_number: 1,
    reason: "initial",
    status: "completed",
    created_at: claimedAt,
    started_at: claimedAt,
    finished_at: new Date(2026, 11, 2, 19, 20, 33).toISOString(),
  };
  const html = renderApp(
    createElement(ExecutionStatus, {
      attempts: [{ kind: "history", value: completedAttempt }],
      onRetryAttempt() {},
      onOpenTrace() {},
    }),
    [card],
  );
  assert.match(html, /执行完成/);
  assert.match(html, /0:03 ›/);
  assert.doesNotMatch(html, new RegExp(claimedTime));
  assert.doesNotMatch(html, /\d{4}-\d{2}-\d{2} \d{2}:\d{2}/);
});

test("定时任务总览页的「正在执行」是绿点：外部认领青点区分，来源写进悬停提示", () => {
  const externalOngoing = {
    id: "ongoing-ext",
    project_id: "proj-1",
    kind: "ongoing",
    title: "外部认领巡检",
    description: "",
    ongoing_state: "active",
    health: "healthy",
    created_at: claimedAt,
    updated_at: claimedAt,
    ...externalClaimFields,
  };
  const builtinOngoing = {
    id: "ongoing-builtin",
    project_id: "proj-1",
    kind: "ongoing",
    title: "内置定时巡检",
    description: "",
    ongoing_state: "active",
    health: "healthy",
    created_at: claimedAt,
    updated_at: claimedAt,
    ...builtinClaimFields,
  };
  const html = renderApp(createElement(PlanPage), [
    externalOngoing,
    builtinOngoing,
  ]);
  // 运行标识已收成纯圆点：颜色区分照旧，文字说明只在 title/aria-label 里
  // 运行标识收敛为行首状态点，每张卡只有一个圆点
  const runningDots =
    html.match(
      /<span data-testid="plan-running-badge"[^>]*>[\s\S]*?<\/span><\/span>/g,
    ) ?? [];
  assert.equal(runningDots.length, 2, "两张运行中的卡各有一个圆点");
  assert.equal(
    runningDots.filter((tag) => tag.includes("bg-cyan-500")).length,
    1,
    "外部认领保持青点",
  );
  assert.equal(
    runningDots.filter((tag) => tag.includes("bg-emerald-500")).length,
    1,
    "内置认领保持绿点",
  );
  assert.doesNotMatch(html, />正在执行</);
  assert.match(
    html,
    new RegExp(
      `title="正在执行 · 外部认领 · Google Antigravity · ${claimedTime}"`,
    ),
  );
  assert.match(
    html,
    new RegExp(`title="正在执行 · 内置 Cycle · ${claimedTime}"`),
  );
});
