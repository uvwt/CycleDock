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

const { isAllowedSiteHref, parseMarkdown, parseMarkdownInline } = await server.ssrLoadModule(
  "/src/features/overview/overview-markdown.ts",
);

const {
  COMPONENT_REGISTRY,
  filterWorkbenchEntries,
  filterWorkbenchSections,
  MAX_SECTION_ITEMS,
  MAX_WORKBENCH_BULLETS,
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
    [
      "attention_list",
      "bullet_list",
      "checkin_board",
      "metric_card",
      "progress_card",
      "routine_list",
      "running_list",
      "stat_strip",
      "summary",
      "text_block",
      "timeline",
    ],
  );
  const model = resolveWorkbench(makeOverview());
  assert.equal(model.source, "ai");
  assert.equal(model.corrected, false);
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
  assert.equal(model.corrected, true);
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
  assert.equal(fallback.corrected, true);
  assert.equal(fallback.fallback, false);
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

test("新组件：自由文本、要点、时间线、数字卡与进度卡按受控字段解析", () => {
  const overview = makeOverview({
    layout: {
      version: 2,
      source: "ai",
      intro: "**优先**看巡检告警与待确认。",
      sections: [
        section("summary", "hero", "概要"),
        section("metric_card", "primary", "异常数", [], {
          width: "half",
          height: "short",
          metric: { key: "critical", value: 1, tone: "critical" },
        }),
        section("progress_card", "secondary", "巡检健康", [], {
          width: "half",
          progress: { key: "checkin_healthy", kind: "ratio", percent: 50, value: "1", total: "2" },
        }),
        section("text_block", "secondary", "说明", [], {
          body: "## 本周\n- **先**处理告警",
        }),
        section("bullet_list", "compact", "要点", [], {
          bullets: ["一条要点", "**第二条**"],
        }),
        section("stat_strip", "compact", "实时计数"),
        section("timeline", "secondary", "近期动态", [
          entryItem("fact:critical", "attention", "critical"),
          entryItem("checkin:ongoing-2", "checkin", "healthy", { actions: ["open_card"] }),
          entryItem("routine:ongoing-2", "routine", "healthy"),
        ]),
      ],
    },
  });
  const model = resolveWorkbench(overview);
  assert.equal(model.intro, "**优先**看巡检告警与待确认。");
  assert.equal(model.corrected, false);
  assert.deepEqual(
    model.sections.map((s) => `${s.component}:${s.width}:${s.height}`),
    [
      "summary:full:normal",
      "metric_card:half:short",
      "progress_card:half:normal",
      "text_block:full:normal",
      "bullet_list:full:normal",
      "stat_strip:full:normal",
      "timeline:full:normal",
    ],
  );
  const metric = model.sections.find((s) => s.component === "metric_card");
  assert.deepEqual(metric.metric, { key: "critical", value: 1, tone: "critical" });
  const progress = model.sections.find((s) => s.component === "progress_card");
  assert.equal(progress.progress.percent, 50);
  assert.equal(progress.progress.value, "1");
  const text = model.sections.find((s) => s.component === "text_block");
  assert.match(text.body, /继续|本周/);
  const bullets = model.sections.find((s) => s.component === "bullet_list");
  assert.deepEqual(bullets.bullets, ["一条要点", "**第二条**"]);
  // 时间线接受任意真实来源条目（attention/checkin/routine），其条目仍按受控动作收敛。
  const timeline = model.sections.find((s) => s.component === "timeline");
  assert.deepEqual(timeline.entries.map((e) => e.kind), ["attention", "checkin", "routine"]);
  assert.deepEqual(model.entries.filter((e) => e.component === "timeline").map((e) => e.key), [
    "fact:critical",
    "checkin:ongoing-2",
    "routine:ongoing-2",
  ]);
});

test("非法宽高、缺失正文/指标的新组件被丢弃并回落到默认摆放", () => {
  const model = resolveWorkbench(
    makeOverview({
      layout: {
        version: 2,
        source: "ai",
        sections: [
          section("summary", "hero", "概要"),
          section("attention_list", "primary", "要处理", [entryItem("fact:critical", "attention", "critical")], {
            width: "half",
            height: "extra-tall",
          }),
          section("text_block", "secondary", "空文本", [], { body: "   " }),
          section("bullet_list", "secondary", "空要点", [], { bullets: [] }),
          section("metric_card", "secondary", "缺指标"),
          section("progress_card", "secondary", "缺进度"),
          section("stat_strip", "compact", "实时计数", [], { width: "half" }),
        ],
      },
    }),
  );
  const components = model.sections.filter((s) => s.aiSourced).map((s) => s.component);
  assert.deepEqual(components, ["summary", "attention_list", "stat_strip"]);
  const attention = model.sections.find((s) => s.component === "attention_list");
  assert.equal(attention.width, "half");
  assert.equal(attention.height, "normal");
  assert.equal(model.corrected, true);
  // 没被提及的真实事项仍由程序补全，不会消失。
  assert.ok(model.entries.some((e) => e.key === "fact:critical"));
});

test("常规项目某块条目超过上限时只截断，不再误报“布局中有无效内容”", () => {
  // 39 个事项的常规项目里，待验收/新回复/巡检/例行任一区块都会超过上限。
  const manyAlerts = Array.from({ length: MAX_SECTION_ITEMS + 6 }, (_, i) =>
    entryItem(`fact:alert-${i}`, "attention", "critical"),
  );
  const manyReplies = Array.from({ length: MAX_SECTION_ITEMS + 2 }, (_, i) =>
    entryItem(`message:reply-${i}`, "attention", "new_reply", { card_kind: "discussion" }),
  );
  const manyRoutines = Array.from({ length: MAX_SECTION_ITEMS + 1 }, (_, i) =>
    entryItem(`routine:${i}`, "routine", "healthy"),
  );
  const model = resolveWorkbench(
    makeOverview({
      layout: {
        version: 1,
        source: "program",
        sections: [
          section("summary", "hero", "概要", [], { ai_sourced: false }),
          section("attention_list", "primary", "需要处理的异常", manyAlerts, { ai_sourced: false }),
          section("attention_list", "secondary", "有新回复的会话", manyReplies, { ai_sourced: false }),
          section("stat_strip", "compact", "实时计数", [], { ai_sourced: false }),
          section("routine_list", "secondary", "例行正常", manyRoutines, { ai_sourced: false }),
        ],
      },
    }),
  );
  assert.equal(model.source, "program");
  assert.equal(model.corrected, false, "超上限截断不是非法内容");
  assert.equal(model.fallback, true, "后端程序布局属于正常回退");
  assert.equal(model.sections.find((s) => s.component === "attention_list").entries.length, MAX_SECTION_ITEMS);
  assert.ok(model.sections.every((s) => s.entries.length <= MAX_SECTION_ITEMS));

  // 要点超过上限同样只截断。
  const bulletOverflow = resolveWorkbench(
    makeOverview({
      layout: {
        version: 1,
        source: "program",
        sections: [
          section("summary", "hero", "概要", [], { ai_sourced: false }),
          section("attention_list", "primary", "需要处理的异常", [
            entryItem("fact:critical", "attention", "critical"),
          ], { ai_sourced: false }),
          section("bullet_list", "secondary", "要点", [], {
            bullets: Array.from({ length: MAX_WORKBENCH_BULLETS + 2 }, (_, i) => `要点 ${i}`),
          }),
          section("stat_strip", "compact", "实时计数", [], { ai_sourced: false }),
        ],
      },
    }),
  );
  assert.equal(bulletOverflow.corrected, false);
  assert.equal(bulletOverflow.sections.find((s) => s.component === "bullet_list").bullets.length, MAX_WORKBENCH_BULLETS);
});

test("AI 编排不可用回退程序布局不提示无效内容，真正非法布局仍然提示", () => {
  const programFallback = resolveWorkbench(
    makeOverview({
      layout: {
        version: 1,
        source: "program",
        sections: [
          section("summary", "hero", "概要", [], { ai_sourced: false }),
          section("attention_list", "primary", "需要处理的异常", [
            entryItem("fact:critical", "attention", "critical"),
          ], { ai_sourced: false }),
          section("checkin_board", "secondary", "巡检状态", [], { ai_sourced: false }),
          section("stat_strip", "compact", "实时计数", [], { ai_sourced: false }),
          section("routine_list", "secondary", "例行正常", [], { ai_sourced: false }),
        ],
      },
    }),
  );
  assert.equal(programFallback.source, "program");
  assert.equal(programFallback.corrected, false);
  assert.equal(programFallback.fallback, true);

  // 连 layout 都没有（旧快照）同样不能误报。
  const withoutLayout = resolveWorkbench(makeOverview({ layout: undefined }));
  assert.equal(withoutLayout.corrected, false);

  // 真正的非法布局（越界宽高 + 缺 stat_strip）仍然判为已校正并补齐必需组件。
  const illegal = resolveWorkbench(
    makeOverview({
      layout: {
        version: 1,
        source: "ai",
        sections: [
          section("summary", "hero", "概要"),
          section("attention_list", "primary", "需要处理的异常", [
            entryItem("fact:critical", "attention", "critical"),
          ], { width: "wide" }),
        ],
      },
    }),
  );
  assert.equal(illegal.corrected, true);
  assert.equal(illegal.fallback, false);
  assert.ok(illegal.sections.some((s) => s.component === "stat_strip"));
});

test("受限 Markdown 白名单：只放行标题/列表/加粗/行内代码/站内链接，其余按文本", () => {
  const otherProject = "44444444-4444-4444-4444-444444444444";
  const project = "11111111-1111-1111-1111-111111111111";
  const card = "22222222-2222-2222-2222-222222222222";
  const event = "33333333-3333-3333-3333-333333333333";
  const blocks = parseMarkdown(
    `# 标题一\n## 标题二\n### 标题三\n\n- **加粗**与 \`代码\`\n1. 第一步 [看会话](/chat/${project}/${card})\n\n普通段落 <b>x</b>`,
  );
  assert.deepEqual(
    blocks.map((b) => b.type),
    ["heading", "heading", "heading", "list", "list", "paragraph"],
  );
  assert.equal(blocks[0].level, 1);
  assert.equal(blocks[2].level, 3);
  assert.equal(blocks[3].ordered, false);
  assert.equal(blocks[4].ordered, true);
  // 加粗 / 行内代码 / 站内链接映射为受控行内 AST
  const firstListSpans = blocks[3].items[0];
  assert.deepEqual(
    firstListSpans.map((s) => s.type),
    ["bold", "text", "code"],
  );
  const linkSpans = blocks[4].items[0];
  const link = linkSpans.find((s) => s.type === "link");
  assert.equal(link.href, `/chat/${project}/${card}`);
  // 原始 HTML 只能作为纯文本出现，解析结果里没有任何 HTML 节点类型
  const paragraphText = blocks[5].spans.map((s) => s.text).join("");
  assert.equal(paragraphText, "普通段落 <b>x</b>");

  // HTML 注入标签、脚本链接一律文本化
  const injected = parseMarkdownInline('<img src=x onerror="alert(1)"> <script>alert(2)</script>');
  assert.ok(injected.every((s) => s.type === "text"));

  // 外部 URL / 协议相对 / javascript: 链接降级成纯文字
  for (const href of [
    "https://evil.example/x",
    "//evil.example/x",
    "javascript:alert(1)",
    `/chat/${project}/${card}/../../admin`,
    `/unknown/${project}/${card}`,
  ]) {
    assert.equal(isAllowedSiteHref(href), false, href);
    const spans = parseMarkdownInline(`点[这里](${href})`);
    assert.ok(spans.every((s) => s.type === "text"), href);
    assert.equal(spans.map((s) => s.text).join(""), "点这里");
  }
  assert.equal(isAllowedSiteHref(`/cards/${project}/${card}?event=${event}`), true);
  assert.equal(isAllowedSiteHref(`/plans/${project}/${card}`), true);
  assert.equal(isAllowedSiteHref(`/chat/${project}/${card}?event=not-a-uuid`), false);
  // 路径结构合法但项目/卡片不存在的链接由后端解析层剔除；前端只按结构白名单渲染。
  assert.equal(isAllowedSiteHref(`/chat/${otherProject}/${card}`), true);

  // 同一行混排：外链/协议链接降级为文字，只有合法站内链接保留为链接（括号配对不吞掉后续链接）
  const mixedSpans = parseMarkdownInline(
    `**粗体** <img src=x onerror="x()"> 与 [外链](https://evil.example/x)、[脚本](javascript:alert(1))、[站内](/chat/${project}/${card}) 混排`,
  );
  assert.deepEqual(
    mixedSpans.filter((sp) => sp.type === "link").map((sp) => sp.href),
    [`/chat/${project}/${card}`],
  );
  const mixedText = mixedSpans.map((sp) => (sp.type === "link" ? sp.label : sp.type === "bold" ? "" : sp.text ?? "")).join("");
  assert.ok(mixedText.includes("外链") && mixedText.includes("脚本") && mixedText.includes("混排"), mixedText);

  // 未闭合的加粗/代码保持纯文本，不抛错
  const unclosed = parseMarkdownInline("**没闭合 和 `也没闭合");
  assert.ok(unclosed.every((s) => s.type === "text"));
  assert.equal(unclosed.map((s) => s.text).join(""), "**没闭合 和 `也没闭合");

  // 超长输入被截断且有上限
  const long = parseMarkdownInline("x".repeat(2000));
  const longText = long.map((s) => s.text).join("");
  assert.ok(longText.length <= 401, String(longText.length));
  const manyBlocks = parseMarkdown(Array.from({ length: 60 }, (_, i) => `- 第 ${i} 条`).join("\n"));
  assert.equal(manyBlocks.length, 1);
  const manyParagraphs = parseMarkdown(Array.from({ length: 60 }, (_, i) => `段落 ${i}`).join("\n\n"));
  assert.ok(manyParagraphs.length <= 24);
});
