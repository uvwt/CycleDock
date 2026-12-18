import test, { after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true, hmr: false },
  appType: "custom",
});
after(() => server.close());

const {
  formatOverviewUpdatedAt,
  overviewCardPath,
  overviewFallbackSummary,
  overviewItemStatus,
  overviewMessagePath,
  overviewRoutineCount,
  overviewStateNotice,
  overviewSummaryText,
} = await server.ssrLoadModule("/src/shared/lib/home-overview.ts");

function makeOverview(overrides = {}) {
  return {
    project_id: "proj-1",
    state: "ready",
    summary: "磁盘告警和一条待审批卡着发布，先处理这两件。",
    summary_source: "ai",
    generated_at: "2026-12-18T10:00:00Z",
    refreshing: false,
    items: [],
    routine: { healthy_ongoings: [], notes: [] },
    ...overrides,
  };
}

const t = (key, options = {}) => {
  if (!options || Object.keys(options).length === 0) return key;
  return `${key}|${JSON.stringify(options)}`;
};

test("可信 AI 摘要优先展示，非 AI 来源时回退到程序核实的数量描述", () => {
  const ai = makeOverview();
  assert.equal(overviewSummaryText(ai, t), ai.summary);

  const failed = makeOverview({
    state: "failed",
    summary: "旧的 AI 结论不应该再出现",
    summary_source: "fallback",
    items: [
      { urgency: "critical" },
      { urgency: "high" },
      { urgency: "normal" },
    ],
  });
  assert.equal(
    overviewSummaryText(failed, t),
    '有 {{count}} 项待处理，其中 {{urgent}} 项较紧急。|{"count":3,"urgent":2}',
  );
});

test("没有事项时的回退句不宣称一切正常，也不伪造数量", () => {
  const empty = makeOverview({ summary: "", summary_source: "fallback" });
  assert.equal(
    overviewFallbackSummary(empty, t),
    "暂未发现需要你处理的事项。",
  );
  const onlyNormal = makeOverview({
    summary: "",
    summary_source: "fallback",
    items: [{ urgency: "normal" }, { urgency: "low" }],
  });
  assert.equal(
    overviewFallbackSummary(onlyNormal, t),
    '有 {{count}} 项待处理，按紧急程度排列。|{"count":2}',
  );
});

test("状态提示覆盖生成中、过期、失败与无模型，ready 保持安静", () => {
  assert.equal(overviewStateNotice(makeOverview()), null);

  const generating = overviewStateNotice(
    makeOverview({ state: "generating", refreshing: true }),
  );
  assert.equal(generating?.key, "正在整理你的项目近况…");
  assert.equal(generating?.spin, false);

  const refreshing = overviewStateNotice(
    makeOverview({ state: "outdated", refreshing: true }),
  );
  assert.equal(refreshing?.key, "有新变化，正在刷新…");
  assert.equal(refreshing?.spin, true);

  const stale = overviewStateNotice(
    makeOverview({ state: "outdated", refreshing: false, error_code: "timeout" }),
  );
  assert.equal(stale?.key, "刷新失败，显示上次概要");
  assert.equal(stale?.tone, "warn");

  const failed = overviewStateNotice(makeOverview({ state: "failed" }));
  assert.equal(failed?.key, "概要生成失败，先显示已核实的事项");

  const noModel = overviewStateNotice(makeOverview({ state: "no_model" }));
  assert.equal(noModel?.key, "未配置模型，仅显示已核实的事项");
});

test("事项状态映射为短标签与配色语义", () => {
  assert.deepEqual(overviewItemStatus("critical"), {
    labelKey: "异常",
    tone: "critical",
  });
  assert.deepEqual(overviewItemStatus("warning"), {
    labelKey: "需留意",
    tone: "warning",
  });
  assert.deepEqual(overviewItemStatus("pending"), {
    labelKey: "待确认",
    tone: "pending",
  });
  assert.deepEqual(overviewItemStatus("review"), {
    labelKey: "待验收",
    tone: "review",
  });
  assert.deepEqual(overviewItemStatus("new_reply"), {
    labelKey: "新回复",
    tone: "reply",
  });
});

test("更新时间只给相对时间，跨天回落到具体日期", () => {
  const now = Date.parse("2026-12-18T10:00:00Z");
  assert.equal(formatOverviewUpdatedAt(undefined, t, now), "");
  assert.equal(
    formatOverviewUpdatedAt("2026-12-18T09:59:40Z", t, now),
    "刚刚",
  );
  assert.equal(
    formatOverviewUpdatedAt("2026-12-18T09:42:00Z", t, now),
    '{{count}} 分钟前|{"count":18}',
  );
  assert.equal(
    formatOverviewUpdatedAt("2026-12-18T07:00:00Z", t, now),
    '{{count}} 小时前|{"count":3}',
  );
  const older = formatOverviewUpdatedAt("2026-12-16T03:00:00Z", t, now);
  assert.ok(!older.includes("{{count}}"), "跨天应给出具体时间");
});

test("折叠区计数只统计例行正常巡检与进展提示", () => {
  const overview = makeOverview({
    routine: {
      healthy_ongoings: [{ card_id: "ongoing-1", title: "每天检查服务器健康" }],
      notes: [{ card_id: "discussion-2", card_kind: "discussion", title: "讨论告警通知渠道", note: "已确认走即时通知" }],
    },
  });
  assert.equal(overviewRoutineCount(overview), 2);
});

test("处理入口按卡片类型落到对应路由，来源消息附带 event 参数", () => {
  assert.equal(
    overviewCardPath("proj-1", "discussion-1", "discussion"),
    "/chat/proj-1/discussion-1",
  );
  assert.equal(
    overviewCardPath("proj-1", "todo-1", "todo"),
    "/plans/proj-1/todo-1",
  );
  assert.equal(
    overviewCardPath("proj-1", "ongoing-1", "ongoing"),
    "/cards/proj-1/ongoing-1",
  );
  assert.equal(
    overviewMessagePath("proj-1", "discussion-1", "discussion", "event-2"),
    "/chat/proj-1/discussion-1?event=event-2",
  );
  assert.equal(
    overviewMessagePath("proj-1", "todo-1", "todo", "event/odd id"),
    "/plans/proj-1/todo-1?event=event%2Fodd%20id",
  );
});
