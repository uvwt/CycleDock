import test, { after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true, hmr: false },
  appType: "custom",
  logLevel: "silent",
});
after(() => server.close());

const { normalizeAssessment, resolveWorkbench } = await server.ssrLoadModule(
  "/src/features/overview/overview-workbench.ts",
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

function item(key, kind, status, extra = {}) {
  return {
    key,
    kind,
    status,
    title: key,
    detail: "",
    card_id: `card-${key}`,
    card_kind: "todo",
    actions: ["open_card"],
    ...extra,
  };
}

function evidence(key, status, extra = {}) {
  return {
    key,
    status,
    title: key,
    kind: "attention",
    card_id: `card-${key}`,
    card_kind: "todo",
    ...extra,
  };
}

function assessment(overrides = {}) {
  return {
    verdict: "action_needed",
    headline: "先处理证书过期巡检，再放行生产发布脚本的 2 个工具调用。",
    priorities: [
      {
        title: "证书到期导致巡检异常并卡住发布",
        why: "证书巡检异常未确认，发布脚本有 2 个工具调用在等放行。",
        impact: "不推进则发布验证无法收口。",
        next_step: "先确认证书巡检异常，再放行发布脚本。",
        evidence: [evidence("fact:alert", "critical", { card_kind: "ongoing" }), evidence("fact:pending", "pending")],
      },
    ],
    handling: [
      {
        title: "文档站构建正在运行",
        owner: "当前执行运行中，已持续 12 分钟",
        next_step: "等这一轮跑完看结果",
        evidence: [evidence("fact:running", "running", { card_kind: "todo" })],
      },
    ],
    watch: [],
    limits: "",
    ...overrides,
  };
}

// 后端在「有判断」时下发的精选布局：只留支撑判断的区块 + 一个紧凑可追溯区块 + 计数条。
function curatedLayout() {
  return {
    version: 1,
    source: "ai",
    sections: [
      section("summary", "hero", "概要"),
      // 布局里既有已经被判断引用的证据（fact:alert / fact:pending / fact:running），
      // 也有不在判断覆盖范围内的独立事项（fact:independent / fact:review / message:card-discussion）。
      section("attention_list", "primary", "先处理", [
        item("fact:alert", "attention", "critical", { card_kind: "ongoing" }),
        item("fact:independent", "attention", "warning", { card_kind: "ongoing" }),
        item("fact:pending", "attention", "pending"),
      ]),
      section("timeline", "compact", "其余事项（可追溯）", [
        item("fact:review", "attention", "review", { card_kind: "todo" }),
        item("fact:running", "running", "running", { card_kind: "todo", execution_status: "running" }),
        item("message:card-discussion", "attention", "new_reply", {
          card_kind: "discussion",
          message_event_id: "event-9",
          actions: ["open_card", "open_message"],
        }),
      ]),
      section("stat_strip", "compact", "实时计数"),
    ],
  };
}

function overview(overrides = {}) {
  return {
    project_id: "proj-1",
    state: "ready",
    summary: "证书巡检异常卡着发布，另有 2 个工具调用等你放行。",
    summary_source: "ai",
    generated_at: "2026-12-22T10:00:00Z",
    facts_as_of: "2026-12-22T10:02:00Z",
    refreshing: false,
    layout: curatedLayout(),
    assessment: assessment(),
    counts: { ...emptyCounts, critical: 1, pending_approvals: 2, review: 1, new_replies: 1, running: 1, attention_total: 4 },
    items: [],
    routine: { healthy_ongoings: [], notes: [] },
    ...overrides,
  };
}

test("判断只接受闭集结论，action_needed 没有可展示证据时整块作废", () => {
  const ok = normalizeAssessment(assessment());
  assert.equal(ok?.verdict, "action_needed");
  assert.equal(ok.priorities.length, 1);
  assert.equal(ok.priorities[0].evidence.length, 2);
  assert.equal(ok.priorities[0].evidence[1].status, "pending");

  // 证据必须带原卡入口；没有卡片归属的证据丢弃。
  const noCard = normalizeAssessment(
    assessment({
      priorities: [
        {
          title: "只有文字没有卡片",
          next_step: "去确认",
          evidence: [{ key: "fact:x", status: "critical", title: "x" }],
        },
      ],
    }),
  );
  assert.equal(noCard, null);

  // 未知结论、空标题都不展示。
  assert.equal(normalizeAssessment(assessment({ verdict: "urgent" })), null);
  assert.equal(normalizeAssessment(assessment({ headline: "   " })), null);
  assert.equal(normalizeAssessment(undefined), null);

  // 非 action_needed 结论不展示优先项（不能一边说没事一边催人）。
  const watch = normalizeAssessment(assessment({ verdict: "watch" }));
  assert.equal(watch?.priorities.length, 0);
  assert.equal(watch?.handling.length, 1);

  // 信息不足必须带上局限说明，否则无法说明信息局限。
  const insufficientWithoutLimits = normalizeAssessment(
    assessment({ verdict: "insufficient_info", priorities: [], limits: "" }),
  );
  assert.equal(insufficientWithoutLimits, null);
  const insufficient = normalizeAssessment(
    assessment({ verdict: "insufficient_info", priorities: [], limits: "只有一张没有事实的讨论卡。" }),
  );
  assert.equal(insufficient?.limits, "只有一张没有事实的讨论卡。");
});

test("有判断时工作台走精选布局，证据保留原卡入口与消息入口", () => {
  const model = resolveWorkbench(overview());
  assert.equal(model.source, "ai");
  assert.equal(model.fallback, false);
  assert.equal(model.assessment?.verdict, "action_needed");
  const first = model.assessment.priorities[0];
  assert.equal(first.evidence[0].cardID, "card-fact:alert");
  assert.equal(first.evidence[0].cardKind, "ongoing");
  assert.equal(model.assessment.handling[0].owner, "当前执行运行中，已持续 12 分钟");

  // 正文只含 AI 选中区块与可追溯区块，不再按类别补齐巡检/例行。
  const components = model.sections.map((s) => s.component);
  assert.deepEqual(components, ["summary", "attention_list", "timeline", "stat_strip"]);
  // 判断里已经用证据讲清的事项不再作为相同待办重复出现；独立事项一条不少。
  const primary = model.sections.find((s) => s.component === "attention_list");
  assert.deepEqual(primary.entries.map((entry) => entry.key), ["fact:independent"]);
  const trace = model.sections.find((s) => s.component === "timeline");
  assert.equal(trace.title, "其余事项（可追溯）");
  assert.deepEqual(trace.entries.map((entry) => entry.key), ["fact:review", "message:card-discussion"]);
  const replyEntry = trace.entries.find((entry) => entry.key === "message:card-discussion");
  assert.equal(replyEntry?.messageEventID, "event-9");
});

test("去重按证据与动作：同卡同动作也被判断收走，整块被收完的区块不留空壳", () => {
  // 判断引用的是 pending_approval 键；布局里用另一种写法描述同一张卡的同一种待放行动作。
  const model = resolveWorkbench(
    overview({
      layout: {
        version: 1,
        source: "ai",
        sections: [
          section("summary", "hero", "概要"),
          section("attention_list", "primary", "先处理", [
            item("pending_approval:pending:card-fact:pending", "attention", "pending", {
              card_id: "card-fact:pending",
            }),
          ]),
          section("timeline", "compact", "其余事项（可追溯）", [
            item("review_waiting:review:card-other", "attention", "review", { card_kind: "todo" }),
          ]),
          section("stat_strip", "compact", "实时计数"),
        ],
      },
    }),
  );
  // 全部被判断收走：不再出现空壳区块，也不退回逐卡程序布局。
  assert.deepEqual(model.sections.map((s) => s.component), ["summary", "timeline", "stat_strip"]);
  const trace = model.sections.find((s) => s.component === "timeline");
  assert.deepEqual(trace.entries.map((entry) => entry.key), ["review_waiting:review:card-other"]);
  // 这不是布局损坏，不应提示「有无效内容」。
  assert.equal(model.corrected, false);
});

test("同卡不同动作不算同一件事：独立告警不被判断的放行证据吞掉", () => {
  const model = resolveWorkbench(
    overview({
      layout: {
        version: 1,
        source: "ai",
        sections: [
          section("summary", "hero", "概要"),
          section("attention_list", "primary", "先处理", [
            // 同一张卡的独立告警（critical），与判断里引用的 pending 动作不是同一件事。
            item("ongoing_alert:critical:card-fact:pending", "attention", "critical", { card_kind: "ongoing" }),
          ]),
          section("stat_strip", "compact", "实时计数"),
        ],
      },
    }),
  );
  const primary = model.sections.find((s) => s.component === "attention_list");
  assert.deepEqual(primary.entries.map((entry) => entry.key), ["ongoing_alert:critical:card-fact:pending"]);
});

test("判断不可展示时不做任何去重：正文口径与旧行为一致", () => {
  const model = resolveWorkbench(
    overview({
      assessment: assessment({
        priorities: [{ title: "无证据优先项", next_step: "去看看", evidence: [] }],
      }),
    }),
  );
  assert.equal(model.assessment, null);
  const primary = model.sections.find((s) => s.component === "attention_list");
  assert.deepEqual(primary.entries.map((entry) => entry.key), ["fact:alert", "fact:independent", "fact:pending"]);
  const trace = model.sections.find((s) => s.component === "timeline");
  assert.deepEqual(trace.entries.map((entry) => entry.key), ["fact:review", "fact:running", "message:card-discussion"]);
});

test("旧快照没有判断时保持原展示口径，不凭空出现判断块", () => {
  const legacy = overview({});
  delete legacy.assessment;
  const model = resolveWorkbench(legacy);
  assert.equal(model.assessment, null);
  assert.deepEqual(
    model.sections.map((s) => s.component),
    ["summary", "attention_list", "timeline", "stat_strip"],
  );
  // 没有判断就没有覆盖关系：所有条目照旧全部展示。
  assert.equal(model.sections.find((s) => s.component === "attention_list").entries.length, 3);
  assert.equal(model.sections.find((s) => s.component === "timeline").entries.length, 3);

  // 程序回退布局（state 非 ready / layout.source 非 ai）即使带判断字段也不展示。
  const fallback = resolveWorkbench({
    ...overview(),
    state: "failed",
    layout: { ...curatedLayout(), source: "program" },
  });
  assert.equal(fallback.source, "program");
  assert.equal(fallback.assessment, null);
  assert.ok(fallback.sections.some((s) => s.component === "attention_list"));
});

test("只有判断没有证据的判断块不会渲染成无法追溯的结论", () => {
  const model = resolveWorkbench(
    overview({
      assessment: assessment({
        priorities: [{ title: "无证据优先项", next_step: "去看看", evidence: [] }],
      }),
    }),
  );
  assert.equal(model.assessment, null);
  // 正文区块仍照常展示，不受判断块作废影响。
  assert.ok(model.sections.some((s) => s.component === "attention_list"));
});
