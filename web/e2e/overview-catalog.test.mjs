import test, { after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true, hmr: false },
  appType: "custom",
  logLevel: "silent",
});
after(() => server.close());

const { buildResultSections, filterWorkbenchEntries, resolveWorkbench, workbenchGroupCounts } =
  await server.ssrLoadModule("/src/features/overview/overview-workbench.ts");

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

function layoutItem(key, kind, status, extra = {}) {
  return {
    key,
    kind,
    status,
    title: key,
    detail: "",
    card_id: `card-${key}`,
    card_kind: "todo",
    actions: kind === "attention" ? ["open_card"] : ["open_card"],
    ...extra,
  };
}

// 目录条目与布局条目共用同一份真实事项的身份（key/卡片/消息），只是不带受控组件外观。
function catalogItem(item) {
  return {
    key: item.key,
    kind: item.kind,
    category: item.category,
    status: item.status,
    title: item.title,
    next_step: item.detail,
    ai_refined: item.ai_refined,
    card_id: item.card_id,
    card_kind: item.card_kind,
    message_event_id: item.message_event_id,
    waits_for_approval: item.waits_for_approval,
    checkin_at: item.checkin_at,
    execution_status: item.execution_status,
  };
}

const alertItem = layoutItem("ongoing_alert:critical:ongoing-1", "attention", "critical", {
  category: "alert",
  title: "存储节点磁盘占用 92%，巡检报异常",
  detail: "先确认告警，再安排清理。",
  card_id: "ongoing-1",
  card_kind: "ongoing",
});
const clipAlertItem = layoutItem("ongoing_alert:warning:ongoing-5", "attention", "warning", {
  category: "alert",
  title: "构建产物体积超阈值，等你确认口径",
  card_id: "ongoing-5",
  card_kind: "ongoing",
});
const approvalItem = layoutItem("pending_approval:pending:todo-1", "attention", "pending", {
  category: "approval",
  title: "等待你放行清理脚本",
  waits_for_approval: true,
  card_id: "todo-1",
});
const otherPendingItem = layoutItem("pending_approval:pending:todo-6", "attention", "pending", {
  category: "approval",
  title: "等你放行备份脚本",
  waits_for_approval: true,
  card_id: "todo-6",
});
const sameCardPendingItem = layoutItem("pending_approval:pending:todo-4", "attention", "pending", {
  category: "approval",
  title: "等你放行日报导出的推送命令",
  waits_for_approval: true,
  card_id: "todo-4",
});
const runningItem = layoutItem("running_attempt:running:todo-4", "running", "running", {
  title: "日报导出任务正在执行",
  detail: "当前执行正在运行，已持续 3 分钟。",
  card_id: "todo-4",
  execution_status: "running",
});
const replyItem = layoutItem("message:discussion-1", "attention", "new_reply", {
  category: "message",
  title: "服务器巡检计划有新回复",
  card_id: "discussion-1",
  card_kind: "discussion",
  message_event_id: "event-2",
  actions: ["open_card", "open_message"],
});
const reviewItem = layoutItem("review_waiting:review:todo-2", "attention", "review", {
  category: "review",
  title: "磁盘扩容脚本待验收",
  card_id: "todo-2",
});
const checkinItem = layoutItem("checkin:ongoing-1", "checkin", "critical", {
  title: "每天检查服务器健康",
  card_id: "ongoing-1",
  card_kind: "ongoing",
  checkin_at: "2026-12-23T01:50:00Z",
});

const evidence = (item) => ({
  key: item.key,
  kind: item.kind,
  category: item.category,
  status: item.status,
  title: item.title,
  card_id: item.card_id,
  card_kind: item.card_kind,
  message_event_id: item.message_event_id,
  waits_for_approval: Boolean(item.waits_for_approval),
});

function assessment() {
  return {
    verdict: "action_needed",
    headline: "先确认磁盘告警，再放行清理脚本最后那条设备命令。",
    priorities: [
      {
        title: "磁盘占用 92% 卡住了清理脚本的放行",
        why: "磁盘巡检报异常且未确认，清理脚本停在等你放行。",
        impact: "不处理可能影响写入。",
        next_step: "先确认磁盘告警，再放行清理脚本。",
        evidence: [evidence(alertItem), evidence(approvalItem)],
      },
    ],
    handling: [
      {
        title: "日报导出正在后台跑",
        owner: "已有执行在跑，已持续 3 分钟",
        next_step: "不用你操作，等这一轮跑完看结果",
        evidence: [evidence(runningItem)],
      },
    ],
    watch: [
      {
        title: "服务器巡检计划有新回复",
        why: "讨论里在等你决定是否继续沿用当前检查范围。",
        evidence: [evidence(replyItem)],
      },
    ],
    limits: "",
  };
}

// 后端在「有判断」时下发的精选布局：正文只保留判断没讲清的事项。
function curatedLayout() {
  return {
    version: 1,
    source: "ai",
    sections: [
      section("summary", "hero", "概要"),
      section("attention_list", "primary", "先处理", [clipAlertItem]),
      section("timeline", "compact", "其余事项（可追溯）", [otherPendingItem, reviewItem]),
      section("stat_strip", "compact", "实时计数", [], { ai_sourced: false }),
    ],
  };
}

function fullCatalog() {
  return [
    alertItem,
    clipAlertItem,
    approvalItem,
    sameCardPendingItem,
    otherPendingItem,
    runningItem,
    replyItem,
    reviewItem,
    checkinItem,
  ].map(catalogItem);
}

function overview(overrides = {}) {
  return {
    project_id: "proj-1",
    state: "ready",
    summary: "磁盘异常卡着清理脚本的放行，另有一条独立事项等你看。",
    summary_source: "ai",
    generated_at: "2026-12-23T01:55:00Z",
    facts_as_of: "2026-12-23T01:58:00Z",
    refreshing: false,
    layout: curatedLayout(),
    assessment: assessment(),
    counts: { ...emptyCounts, critical: 1, warning: 1, pending_approvals: 3, review: 1, new_replies: 1, running: 1, checkin_total: 1, attention_total: 6 },
    items: [],
    routine: { healthy_ongoings: [], notes: [] },
    ...overrides,
  };
}

const JUDGED_KEYS = [
  "ongoing_alert:critical:ongoing-1", // 磁盘告警：判断里那件事的因
  "pending_approval:pending:todo-1", // 清理脚本放行：同一件事的果
  "running_attempt:running:todo-4", // 已有负责人处理的运行中任务
  "message:discussion-1", // 值得留意的新回复
];

test("修复前口径：只按正文条目计数，判断引用过的告警/运行/回复在侧栏归零", () => {
  // 旧接口没有完整目录，前端只能看到正文区块里剩下的条目——这就是回归现场。
  const legacy = resolveWorkbench(overview({ catalog: undefined }));
  const counts = workbenchGroupCounts(legacy.entries);
  assert.equal(counts.critical, 0);
  assert.equal(counts.running, 0);
  assert.equal(counts.new_reply, 0);
  assert.equal(counts.checkin, 0);
  // 首屏判断照样把它们讲清楚了：看得见，但数不到、搜不到。
  assert.equal(legacy.assessment.priorities[0].evidence[0].key, JUDGED_KEYS[0]);
  assert.equal(legacy.assessment.handling[0].evidence[0].key, JUDGED_KEYS[2]);
  assert.equal(legacy.assessment.watch[0].evidence[0].key, JUDGED_KEYS[3]);
  for (const key of JUDGED_KEYS) {
    assert.equal(filterWorkbenchEntries(legacy.entries, "all", " ").some((entry) => entry.key === key), false);
  }
});

test("完整目录让分类计数覆盖判断引用过的事项，且每个身份只算一次", () => {
  const model = resolveWorkbench(overview({ catalog: fullCatalog() }));
  const counts = workbenchGroupCounts(model.entries);
  assert.equal(counts.all, 9);
  assert.equal(counts.critical, 1);
  assert.equal(counts.warning, 1);
  assert.equal(counts.pending, 3);
  assert.equal(counts.review, 1);
  assert.equal(counts.new_reply, 1);
  assert.equal(counts.running, 1);
  assert.equal(counts.checkin, 1);
  // 按真实身份去重：判断覆盖过的事项仍在目录里，且不重复计数。
  const keys = model.entries.map((entry) => entry.key);
  assert.equal(new Set(keys).size, keys.length);
  for (const key of JUDGED_KEYS) {
    assert.ok(keys.includes(key), "判断引用过的事项必须留在目录里: " + key);
  }
  // 同卡不同动作各算一条：运行中与另一处待放行都属于 todo-4，但不是同一件事。
  assert.ok(keys.includes("running_attempt:running:todo-4"));
  assert.ok(keys.includes("pending_approval:pending:todo-4"));
});

test("分组与关键词检索命中判断引用过的事项，并保留原卡与具体消息入口", () => {
  const model = resolveWorkbench(overview({ catalog: fullCatalog() }));

  const critical = filterWorkbenchEntries(model.entries, "critical", "");
  assert.deepEqual(critical.map((entry) => entry.key), [JUDGED_KEYS[0]]);
  assert.equal(critical[0].cardID, "ongoing-1");
  assert.equal(critical[0].cardKind, "ongoing");
  assert.ok(critical[0].actions.includes("open_card"));

  const disk = filterWorkbenchEntries(model.entries, "all", "磁盘占用");
  assert.equal(disk.length, 1);
  assert.equal(disk[0].key, JUDGED_KEYS[0]);
  assert.equal(disk[0].bucket, "critical");

  const reply = filterWorkbenchEntries(model.entries, "new_reply", "回复");
  assert.equal(reply.length, 1);
  assert.equal(reply[0].key, JUDGED_KEYS[3]);
  assert.equal(reply[0].messageEventID, "event-2");
  assert.ok(reply[0].actions.includes("open_card") && reply[0].actions.includes("open_message"));

  const running = filterWorkbenchEntries(model.entries, "running", "");
  assert.equal(running.length, 1);
  assert.equal(running[0].executionStatus, "running");
  assert.equal(running[0].cardID, "todo-4");

  // 巡检项正文里没有，也必须能被筛出来并指回原卡（分组与关键词两种入口都要通）。
  const checkin = filterWorkbenchEntries(model.entries, "checkin", "");
  assert.equal(checkin.length, 1);
  const checkinSearch = filterWorkbenchEntries(model.entries, "all", "健康");
  assert.deepEqual(checkinSearch.map((entry) => entry.key), ["checkin:ongoing-1"]);
  assert.equal(checkin.length, 1);
  assert.equal(checkin[0].cardID, "ongoing-1");
  assert.equal(checkin[0].checkinAt, "2026-12-23T01:50:00Z");
});

test("筛选结果按真实来源分组，不混成一条固定摘要", () => {
  const model = resolveWorkbench(overview({ catalog: fullCatalog() }));
  // 「磁盘」在真实数据里命中两条不同来源的事项（磁盘告警与磁盘扩容待验收），按分组各自成块。
  const sections = buildResultSections(filterWorkbenchEntries(model.entries, "all", "磁盘"));
  assert.deepEqual(sections.map((section) => section.title), ["异常", "待验收"]);
  assert.equal(sections[0].component, "attention_list");
  assert.deepEqual(sections[0].entries.map((entry) => entry.key), [JUDGED_KEYS[0]]);
  assert.deepEqual(sections[1].entries.map((entry) => entry.key), ["review_waiting:review:todo-2"]);

  // 跨分组搜索：命中几条就只列这几条，按分组顺序分组，不掺固定摘要。
  const mixed = buildResultSections(filterWorkbenchEntries(model.entries, "all", "放行"));
  assert.deepEqual(mixed.map((section) => section.title), ["待确认"]);
  assert.deepEqual(
    mixed[0].entries.map((entry) => entry.key).sort(),
    [
      "pending_approval:pending:todo-1",
      "pending_approval:pending:todo-4",
      "pending_approval:pending:todo-6",
    ],
  );
});

test("默认正文仍然去重：被判断讲清的事项不在正文里重复列出", () => {
  const model = resolveWorkbench(overview({ catalog: fullCatalog() }));
  const bodyKeys = model.sections.flatMap((section) =>
    Array.isArray(section.entries) ? section.entries.map((entry) => entry.key) : [],
  );
  for (const key of JUDGED_KEYS) {
    assert.equal(bodyKeys.includes(key), false, "正文不应重复列出已归入判断的事项: " + key);
  }
  assert.ok(bodyKeys.includes("ongoing_alert:warning:ongoing-5"));
  assert.ok(bodyKeys.includes("pending_approval:pending:todo-6"));
});

test("目录里的无效项与重复项不会变成假计数或打不开的空壳", () => {
  const dirty = [
    catalogItem(alertItem),
    catalogItem(alertItem), // 重复身份：只能算一条
    { key: "ghost:no-card", kind: "attention", status: "critical", title: "没有原卡" },
    { key: "ghost:no-kind", kind: "unknown", status: "critical", title: "未知类型", card_id: "x", card_kind: "todo" },
    { key: "ghost:no-status", kind: "attention", status: "  ", title: "没有状态", card_id: "y", card_kind: "todo" },
    { key: "ghost:no-card-kind", kind: "attention", status: "critical", title: "没有卡片类型", card_id: "z" },
  ];
  const model = resolveWorkbench(overview({ catalog: dirty, assessment: undefined }));
  const counts = workbenchGroupCounts(model.entries);
  assert.equal(counts.all, 1);
  assert.equal(counts.critical, 1);
  assert.deepEqual(model.entries.map((entry) => entry.key), [alertItem.key]);
  for (const entry of model.entries) {
    assert.equal(entry.cardID !== "", true);
    assert.equal(entry.cardKind !== "", true);
  }
});

test("程序回退与旧快照：正文与目录口径一致，不凭空多出也不漏掉事项", () => {
  const program = overview({
    layout: { version: 1, source: "program", sections: [] },
    assessment: undefined,
    catalog: fullCatalog(),
    items: [alertItem, clipAlertItem, approvalItem],
  });
  const model = resolveWorkbench(program);
  assert.equal(model.source, "program");
  assert.equal(model.entries.length, 9);
  const bodyKeys = model.sections.flatMap((section) =>
    Array.isArray(section.entries) ? section.entries.map((entry) => entry.key) : [],
  );
  // 程序布局按真实事项铺开，目录不会比正文多出「正文没有也不存在」的事项。
  assert.equal(bodyKeys.includes(alertItem.key), true);
  const counts = workbenchGroupCounts(model.entries);
  assert.equal(counts.critical, 1);
});
