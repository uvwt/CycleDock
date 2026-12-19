import test, { after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true, hmr: false },
  appType: "custom",
});
after(() => server.close());

const {
  attemptStatusLabel,
  formatOverviewUpdatedAt,
  overviewCardPath,
  overviewFallbackSummary,
  overviewMessagePath,
  overviewStateNotice,
  overviewStatusMeta,
  overviewSummaryText,
} = await server.ssrLoadModule("/src/shared/lib/home-overview.ts");

const {
  COMPONENT_REGISTRY,
  filterWorkbenchEntries,
  filterWorkbenchSections,
  resolveWorkbench,
  WORKBENCH_GROUP_ORDER,
  workbenchGroupCounts,
} = await server.ssrLoadModule("/src/features/overview/overview-workbench.ts");

// 与 i18next 一致：插值 {{name}}，未给参数时原样保留占位符。
const t = (key, options = {}) =>
  key.replace(/\{\{(\w+)\}\}/g, (match, name) =>
    options && name in options ? String(options[name]) : match,
  );

const emptyCounts = {
  critical: 0,
  warning: 0,
  pending_approvals: 0,
  review: 0,
  new_replies: 0,
  running: 0,
  checkin_total: 0,
  checkin_alerts: 0,
  routine_healthy: 0,
  attention_total: 0,
};

function section(component, emphasis, title, items = [], extra = {}) {
  return { component, emphasis, title, hint: "", ai_sourced: true, items, ...extra };
}

function entryItem(key, kind, status, extra = {}) {
  return {
    key,
    kind,
    status,
    title: key,
    detail: "",
    card_id: `card-${key}`,
    card_kind: "ongoing",
    actions: ["open_card"],
    ...extra,
  };
}

function makeOverview(overrides = {}) {
  return {
    project_id: "proj-1",
    state: "ready",
    summary: "磁盘告警和一条待审批卡着发布，先处理这两件。",
    summary_source: "ai",
    generated_at: "2026-12-18T10:00:00Z",
    facts_as_of: "2026-12-18T10:02:00Z",
    refreshing: false,
    layout: {
      version: 1,
      source: "ai",
      sections: [
        section("summary", "hero", "概要"),
        section("attention_list", "primary", "需要先处理", [
          entryItem("fact:critical", "attention", "critical", { card_kind: "ongoing" }),
          entryItem("fact:pending", "attention", "pending", {
            card_kind: "todo",
            execution_status: "running",
            actions: ["open_card"],
          }),
          entryItem("message:discussion-1", "attention", "new_reply", {
            card_kind: "discussion",
            message_event_id: "event-2",
            actions: ["open_card", "open_message"],
          }),
        ]),
        section("checkin_board", "secondary", "巡检状态", [
          entryItem("checkin:ongoing-1", "checkin", "critical"),
          entryItem("checkin:ongoing-2", "checkin", "healthy"),
        ]),
        section("stat_strip", "compact", "实时计数"),
        section("routine_list", "compact", "例行正常", [
          entryItem("routine:ongoing-2", "routine", "healthy"),
        ]),
      ],
    },
    counts: { ...emptyCounts, critical: 1, pending_approvals: 1, new_replies: 1, checkin_total: 2 },
    items: [],
    routine: { healthy_ongoings: [], notes: [] },
    ...overrides,
  };
}

test("可信摘要优先；缺失时只用程序计数陈述，不说一切正常", () => {
  const ai = makeOverview();
  assert.equal(overviewSummaryText(ai, t), ai.summary);

  const fallback = makeOverview({
    state: "failed",
    summary: "",
    summary_source: "program",
    counts: { ...emptyCounts, critical: 1, warning: 2, pending_approvals: 1, review: 1, new_replies: 1, running: 1 },
  });
  assert.equal(
    overviewSummaryText(fallback, t),
    "1 项巡检异常待处理，2 项巡检需留意，1 个工具审批待确认，1 项任务待验收，1 个会话有新回复。另有 1 项任务正在运行。",
  );

  const empty = overviewFallbackSummary(emptyCounts, t);
  assert.equal(empty, "当前没有需要你处理的异常或确认事项。");

  const runningOnly = overviewFallbackSummary({ ...emptyCounts, running: 2 }, t);
  assert.equal(
    runningOnly,
    "2 项任务正在运行，当前没有需要你处理的异常或确认事项。",
  );
});

test("状态标签覆盖 warning/critical/acknowledged/disabled 且不混淆巡检关闭", () => {
  assert.deepEqual(overviewStatusMeta("critical"), { label: "巡检异常", tone: "critical" });
  assert.deepEqual(overviewStatusMeta("warning"), { label: "需要留意", tone: "warning" });
  assert.deepEqual(overviewStatusMeta("acknowledged"), { label: "已确认", tone: "acknowledged" });
  assert.deepEqual(overviewStatusMeta("disabled"), { label: "巡检已关闭", tone: "muted" });
  assert.deepEqual(overviewStatusMeta("unknown"), { label: "巡检状态未知", tone: "muted" });
  assert.deepEqual(overviewStatusMeta("pending"), { label: "待确认", tone: "pending" });
  assert.deepEqual(overviewStatusMeta("running"), { label: "运行中", tone: "running" });
  assert.equal(attemptStatusLabel("running"), "运行中");
  assert.equal(attemptStatusLabel("queued"), "排队中");
  assert.equal(attemptStatusLabel("working"), "");
});

test("状态提示覆盖生成中、过期、失败与无模型，ready 保持安静", () => {
  assert.equal(overviewStateNotice(makeOverview()), null);

  const generating = overviewStateNotice(makeOverview({ state: "generating", refreshing: true }));
  assert.equal(generating?.key, "正在整理你的项目近况…");

  const refreshing = overviewStateNotice(makeOverview({ state: "outdated", refreshing: true }));
  assert.equal(refreshing?.key, "有新变化，正在刷新…");
  assert.equal(refreshing?.spin, true);

  const stale = overviewStateNotice(makeOverview({ state: "outdated", refreshing: false }));
  assert.equal(stale?.key, "刷新失败，显示已核实的事项");
  assert.equal(stale?.tone, "warn");

  assert.equal(overviewStateNotice(makeOverview({ state: "failed" }))?.key, "概要生成失败，先显示已核实的事项");
  assert.equal(overviewStateNotice(makeOverview({ state: "no_model" }))?.key, "未配置模型，仅显示已核实的事项");
});

test("时间与入口路径", () => {
  const now = new Date("2026-12-18T10:10:00Z").getTime();
  assert.equal(formatOverviewUpdatedAt("2026-12-18T10:09:30Z", t, now), "刚刚");
  assert.equal(formatOverviewUpdatedAt("2026-12-18T10:00:00Z", t, now), "10 分钟前");
  assert.equal(formatOverviewUpdatedAt(undefined, t, now), "");
  assert.equal(overviewCardPath("p", "c", "discussion"), "/chat/p/c");
  assert.equal(overviewCardPath("p", "c", "todo"), "/cards/p/c");
  assert.equal(overviewCardPath("p", "c", "ongoing"), "/plans/p/c");
  assert.equal(overviewMessagePath("p", "c", "discussion", "e 1"), "/chat/p/c?event=e%201");
});

test("注册表只认识受控组件，解析后顺序/强调与后端布局一致", () => {
  assert.deepEqual(
    Object.keys(COMPONENT_REGISTRY).sort(),
    ["attention_list", "checkin_board", "routine_list", "running_list", "stat_strip", "summary"],
  );
  const model = resolveWorkbench(makeOverview());
  assert.equal(model.source, "ai");
  assert.equal(model.degraded, false);
  assert.deepEqual(
    model.sections.map((s) => `${s.component}:${s.emphasis}`),
    [
      "summary:hero",
      "attention_list:primary",
      "checkin_board:secondary",
      "stat_strip:compact",
      "routine_list:compact",
    ],
  );
  const statuses = model.entries.map((entry) => `${entry.bucket}:${entry.status}`);
  assert.deepEqual(statuses, [
    "critical:critical",
    "pending:pending",
    "new_reply:new_reply",
    "checkin:critical",
    "checkin:healthy",
    "routine:healthy",
  ]);
  const pending = model.entries.find((entry) => entry.key === "fact:pending");
  assert.equal(pending.executionStatus, "running");
  const reply = model.entries.find((entry) => entry.key === "message:discussion-1");
  assert.deepEqual(reply.actions, ["open_card", "open_message"]);
});

test("不同场景（全正常 / 单异常 / 多异常）产生不同的可见布局与计数", () => {
  const calm = resolveWorkbench(
    makeOverview({
      summary: "巡检都正常。",
      layout: {
        version: 1,
        source: "ai",
        sections: [
          section("summary", "hero", "概要"),
          section("checkin_board", "secondary", "巡检状态", [entryItem("checkin:a", "checkin", "healthy")]),
          section("stat_strip", "compact", "实时计数"),
        ],
      },
      counts: { ...emptyCounts, checkin_total: 1 },
    }),
  );
  const single = resolveWorkbench(
    makeOverview({
      layout: {
        version: 1,
        source: "ai",
        sections: [
          section("summary", "hero", "概要"),
          section("attention_list", "primary", "先处理", [entryItem("fact:critical", "attention", "critical")]),
          section("stat_strip", "compact", "实时计数"),
        ],
      },
      counts: { ...emptyCounts, critical: 1 },
    }),
  );
  const multi = resolveWorkbench(makeOverview());
  assert.notDeepEqual(
    calm.sections.map((s) => s.component),
    single.sections.map((s) => s.component),
  );
  assert.notDeepEqual(
    single.sections.map((s) => s.component),
    multi.sections.map((s) => s.component),
  );
  assert.equal(calm.counts.critical, 0);
  assert.equal(single.counts.critical, 1);
  assert.equal(multi.counts.critical, 1);
  // 同一输入两次解析完全一致，不会每次刷新乱跳。
  assert.deepEqual(resolveWorkbench(makeOverview()), resolveWorkbench(makeOverview()));
});

test("未知组件、非法强调、越权动作与未知条目被丢弃；全部非法时降级到程序布局", () => {
  const bad = makeOverview({
    layout: {
      version: 1,
      source: "ai",
      sections: [
        section("html_panel", "hero", "恶意面板", [entryItem("xss:1", "attention", "critical")]),
        section("attention_list", "primary", "需要先处理", [
          entryItem("fact:critical", "attention", "critical"),
          entryItem("fact:evil", "attention", "pending", { actions: ["open_card", "run_shell"] }),
          entryItem("wrong-kind", "checkin", "healthy"),
        ]),
        section("routine_list", "primary", "非法强调级别", [entryItem("routine:1", "routine", "healthy")]),
      ],
    },
    items: [
      {
        key: "fact:critical",
        category: "alert",
        status: "critical",
        urgency: "critical",
        title: "磁盘异常",
        next_step: "先处理",
        ai_refined: false,
        card_id: "c1",
        card_kind: "ongoing",
      },
    ],
    routine: {
      healthy_ongoings: [{ card_id: "r1", title: "例行巡检" }],
      notes: [],
    },
  });
  const model = resolveWorkbench(bad);
  assert.equal(model.degraded, true);
  assert.equal(model.source, "ai");
  const components = model.sections.map((s) => `${s.component}:${s.emphasis}`);
  assert.ok(!components.some((c) => c.startsWith("html_panel")));
  assert.ok(!components.some((c) => c.startsWith("routine_list")));
  assert.ok(components.includes("stat_strip:compact"));
  const keys = model.entries.map((e) => e.key);
  assert.ok(keys.includes("fact:critical"));
  assert.ok(!keys.includes("xss:1"));
  assert.ok(!keys.includes("wrong-kind"));
  const evil = model.entries.find((e) => e.key === "fact:evil");
  assert.deepEqual(evil.actions, ["open_card"]);

  // 布局里没有任何合法条目区块：按后端真实 items/routine 生成程序布局。
  const fallback = resolveWorkbench(
    makeOverview({
      layout: {
        version: 1,
        source: "ai",
        sections: [
          section("evil_component", "hero", "全部非法", [entryItem("x", "attention", "critical")]),
        ],
      },
      items: [
        {
          key: "fact:critical",
          category: "alert",
          status: "critical",
          urgency: "critical",
          title: "磁盘异常",
          next_step: "先处理",
          ai_refined: false,
          card_id: "c1",
          card_kind: "ongoing",
        },
      ],
      routine: {
        healthy_ongoings: [{ card_id: "r1", title: "例行巡检" }],
        notes: [],
      },
    }),
  );
  assert.equal(fallback.source, "program");
  assert.equal(fallback.degraded, true);
  assert.equal(fallback.sections[0].component, "attention_list");
  assert.equal(fallback.sections[0].entries[0].title, "磁盘异常");
  assert.ok(fallback.sections.some((s) => s.component === "routine_list"));
  assert.ok(fallback.sections.some((s) => s.component === "stat_strip"));
});

test("没有数据或空布局时安全返回，不渲染任何伪造条目", () => {
  const none = resolveWorkbench(undefined);
  assert.equal(none.entries.length, 0);
  assert.equal(none.counts.critical, 0);
  const emptyProject = resolveWorkbench(
    makeOverview({
      layout: { version: 1, source: "program", sections: [] },
      counts: { ...emptyCounts },
      items: [],
      routine: { healthy_ongoings: [], notes: [] },
    }),
  );
  assert.equal(emptyProject.entries.length, 0);
  assert.ok(emptyProject.sections.every((s) => s.component === "stat_strip"));
});

test("分组筛选按真实桶互不重复计数，并保留筛选后的区块结构", () => {
  const model = resolveWorkbench(makeOverview());
  const counts = workbenchGroupCounts(model.entries);
  assert.equal(counts.all, 6);
  assert.equal(counts.critical, 1);
  assert.equal(counts.pending, 1);
  assert.equal(counts.new_reply, 1);
  assert.equal(counts.checkin, 2);
  assert.equal(counts.routine, 1);
  assert.equal(
    filterWorkbenchEntries(model.entries, "all", "").length,
    model.entries.length,
  );
  assert.ok(WORKBENCH_GROUP_ORDER.includes("checkin"));

  const onlyPending = filterWorkbenchEntries(model.entries, "pending", "");
  assert.deepEqual(onlyPending.map((e) => e.key), ["fact:pending"]);
  const sections = filterWorkbenchSections(model.sections, onlyPending);
  const itemSections = sections.filter((s) => COMPONENT_REGISTRY[s.component].itemKind);
  assert.equal(itemSections.length, 1);
  assert.equal(itemSections[0].component, "attention_list");
  assert.equal(itemSections[0].entries.length, 1);

  const keyword = filterWorkbenchEntries(model.entries, "all", "PENDING");
  assert.equal(keyword.length, 1);
  const none = filterWorkbenchEntries(model.entries, "review", "");
  assert.equal(none.length, 0);
});
