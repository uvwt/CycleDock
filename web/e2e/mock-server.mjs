// Local visual smoke fixture. Never used by the production build or API.
// Run after npm run build: node e2e/mock-server.mjs
import http from "node:http";
import fs from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "../dist",
);
const project = {
  id: "demo-project",
  name: "NexusDock 运维",
  description: "服务器和自动化任务",
  created_at: new Date().toISOString(),
  updated_at: new Date().toISOString(),
};
const secondProject = {
  id: "demo-project-b",
  name: "产品发布",
  description: "发布计划与上线检查",
  created_at: new Date().toISOString(),
  updated_at: new Date().toISOString(),
};
const projects = [project, secondProject];
let nexusConnected = true;
// 工作区级「待办完成/待验收通知」默认开关，仅用于本地视觉核对。
let todoNotificationDefault = false;
const now = () => new Date().toISOString();
const hoursAgo = (hours) =>
  new Date(Date.now() - hours * 60 * 60 * 1000).toISOString();
const minutesAgo = (minutes) =>
  new Date(Date.now() - minutes * 60 * 1000).toISOString();
const minutesFromNow = (minutes) =>
  new Date(Date.now() + minutes * 60 * 1000).toISOString();
// 设备执行记录样例：三种展示状态（全部成功 / 含失败 / 重试合并）各有对应卡片。
const deviceUsageRow = (minutes, fields) => ({
  observed_at: minutesAgo(minutes),
  attempt_status: "completed",
  duration_ms: 0,
  turn_number: 1,
  attempt_number: 1,
  source: "human",
  ...fields,
});
const deviceUsageSamples = (cardID) => {
  if (cardID === "discussion-1" || cardID === "todo-b") {
    return [];
  }
  if (cardID === "todo-many") {
    // 同一台设备 12 条记录：用来核对设备名只在组头出现一次。
    return Array.from({ length: 12 }, (_, index) =>
      deviceUsageRow(6 + index * 5, {
        device_name: "Leslie",
        device_node_id: "node_leslie",
        status: index === 7 ? "failed" : "succeeded",
        duration_ms: 800 + index * 120,
        purpose: ["确认服务是否已启动", "先看日志再重启服务", "核对备份目录权限"][
          index % 3
        ],
        error_summary: index === 7 ? "端口 8080 上没有进程在监听" : undefined,
        turn_id: `turn-many-${index + 1}`,
        turn_number: 30 + index,
      }),
    );
  }
  if (cardID === "ongoing-1") {
    return [
      deviceUsageRow(68, {
        device_name: "TianYi",
        device_node_id: "node_tianyi",
        status: "succeeded",
        duration_ms: 5000,
        turn_id: "turn-demo-21",
        turn_number: 21,
        attempt_number: 2,
      }),
      deviceUsageRow(70, {
        device_name: "TianYi",
        device_node_id: "node_tianyi",
        status: "failed",
        duration_ms: 4000,
        error_summary: "远程设备连接超时\n second line must stay hidden",
        attempt_status: "failed",
        turn_id: "turn-demo-21",
        turn_number: 21,
        source: "schedule",
        schedule_id: "schedule-demo",
        scheduled_for: minutesAgo(71),
      }),
      deviceUsageRow(180, {
        device_name: "MacMini",
        device_node_id: "node_macmini",
        status: "succeeded",
        duration_ms: 1200,
        turn_id: "turn-demo-20",
        turn_number: 20,
      }),
      deviceUsageRow(300, {
        device_name: "MacMini",
        device_node_id: "node_macmini",
        status: "failed",
        duration_ms: 95000,
        purpose: "排查备份目录为什么写不进去",
        error_summary: "云端备份目录不可写，检查磁盘空间是否已满",
        turn_id: "turn-demo-19",
        turn_number: 19,
      }),
    ];
  }
  // 默认样例覆盖三种展示：同一目的下连续两步合并为一行、换目的另起一行、没写目的只显示动作。
  return [
    deviceUsageRow(36, {
      device_name: "MacMini",
      device_node_id: "node_macmini",
      status: "succeeded",
      duration_ms: 1200,
      purpose: "先确认备份脚本卡在哪一步",
      turn_id: "turn-demo-12",
      turn_number: 12,
    }),
    deviceUsageRow(35, {
      device_name: "MacMini",
      device_node_id: "node_macmini",
      status: "succeeded",
      duration_ms: 1500,
      purpose: "先确认备份脚本卡在哪一步",
      turn_id: "turn-demo-12",
      turn_number: 12,
    }),
    deviceUsageRow(34, {
      device_name: "MacMini",
      device_node_id: "node_macmini",
      status: "succeeded",
      duration_ms: 1800,
      purpose: "改用增量同步后重跑备份",
      turn_id: "turn-demo-12",
      turn_number: 12,
    }),
    deviceUsageRow(180, {
      device_name: "TianYi",
      device_node_id: "node_tianyi",
      status: "succeeded",
      duration_ms: 800,
      turn_id: "turn-demo-11",
      turn_number: 11,
    }),
    deviceUsageRow(1500, {
      device_name: "MacMini",
      device_node_id: "node_macmini",
      status: "succeeded",
      duration_ms: 2600,
      turn_id: "turn-demo-10",
      turn_number: 10,
    }),
  ];
};
let remoteChannels = [
  {
    id: "ch-feishu-main",
    workspace_id: "demo-workspace",
    name: "运维主聊天 · 飞书机器人",
    platform: "feishu",
    role: "main_chat",
    transport: "websocket",
    enabled: true,
    project_id: project.id,
    target_card_id: null,
    push_filter: "all",
    mirror_web_messages: true,
    group_policy: "mention_only",
    allow_from: ["ou_ops_lead", "oc_ops_group"],
    config: { domain: "feishu", app_id: "cli_a8f92e10", target_chat_id: "oc_ops_group" },
    has_secrets: true,
    secret_hints: { app_secret: "fs_****9a21" },
    runtime_status: "connected",
    last_error: "",
    last_heartbeat_at: now(),
    created_at: hoursAgo(12),
    updated_at: now(),
  },
  {
    id: "ch-wecom-scheduled",
    workspace_id: "demo-workspace",
    name: "企微值班群 · 定时巡检独立推送",
    platform: "wecom",
    role: "scheduled_push",
    transport: "webhook",
    enabled: true,
    project_id: project.id,
    target_card_id: null,
    push_filter: "warnings_only",
    mirror_web_messages: false,
    group_policy: "mention_only",
    allow_from: [],
    config: {},
    has_secrets: true,
    secret_hints: { webhook_url: "https://qyapi.weixin.qq.com/****8b3c" },
    runtime_status: "connected",
    last_error: "",
    last_heartbeat_at: now(),
    created_at: hoursAgo(8),
    updated_at: now(),
  },
  {
    id: "ch-weixin-main",
    workspace_id: "demo-workspace",
    name: "个人微信 · 随身助手",
    platform: "weixin",
    role: "main_chat",
    transport: "long_poll",
    enabled: true,
    project_id: secondProject.id,
    target_card_id: null,
    push_filter: "all",
    mirror_web_messages: false,
    group_policy: "mention_only",
    allow_from: [],
    config: { base_url: "https://ilinkai.weixin.qq.com" },
    has_secrets: false,
    secret_hints: {},
    runtime_status: "starting",
    last_error: "等待扫码绑定微信账号",
    created_at: hoursAgo(2),
    updated_at: now(),
  },
  {
    id: "ch-weixin-backlog",
    workspace_id: "demo-workspace",
    name: "个人微信 · 积压通知待补发",
    platform: "weixin",
    role: "main_chat",
    transport: "long_poll",
    enabled: true,
    project_id: secondProject.id,
    target_card_id: null,
    push_filter: "all",
    mirror_web_messages: true,
    group_policy: "mention_only",
    allow_from: ["wxid_demo_user"],
    config: { base_url: "https://ilinkai.weixin.qq.com", target_chat_id: "wxid_demo_user" },
    has_secrets: true,
    secret_hints: { bot_token: "wx_****7fQ2" },
    runtime_status: "connected",
    last_error: "",
    last_heartbeat_at: now(),
    created_at: hoursAgo(1),
    updated_at: now(),
    undelivered_notices: [
      {
        id: "notice-waiting-1",
        status: "waiting",
        reason: "quota_exhausted",
        label: "4 条通知合并（待验收 1、主聊天消息 3）",
        item_count: 4,
        important: true,
        attempts: 1,
        next_retry_at: minutesFromNow(9),
        first_failed_at: minutesAgo(6),
        last_failed_at: minutesAgo(2),
      },
      {
        id: "notice-undelivered-1",
        status: "undelivered",
        reason: "platform_throttled",
        label: "2 条通知合并（执行异常 1、主聊天消息 1）",
        item_count: 2,
        important: true,
        attempts: 5,
        first_failed_at: hoursAgo(3),
        last_failed_at: hoursAgo(2),
      },
    ],
  },
  {
    id: "ch-tg-topics",
    workspace_id: "demo-workspace",
    name: "Telegram 巡检 Topic",
    platform: "telegram",
    role: "scheduled_push",
    transport: "long_poll",
    enabled: true,
    project_id: secondProject.id,
    target_card_id: null,
    push_filter: "all",
    mirror_web_messages: false,
    group_policy: "mention_only",
    allow_from: [],
    config: { target_chat_id: "-100238901234", message_thread_id: 42 },
    has_secrets: true,
    secret_hints: { bot_token: "7412****x9Qf" },
    runtime_status: "connected",
    last_error: "",
    last_heartbeat_at: now(),
    created_at: hoursAgo(5),
    updated_at: now(),
  },
];
const wxLoginSessions = new Map();
let deviceToolGuards = [
  {
    id: "guard-rn",
    device_node_id: "node-rn",
    device_name: "RN Server",
    enabled: false,
    created_at: now(),
    updated_at: now(),
  },
];

let triggers = [
  {
    id: "trig-gh-ci",
    name: "GitHub Actions CI 完成唤醒",
    provider: "github",
    auth_mode: "github_hmac_sha256",
    signature_header: "X-Hub-Signature-256",
    secret_hint: "whsec_9a...4f2c",
    webhook_path: "/api/v1/webhooks/trig-gh-ci",
    enabled: true,
    routing_mode: "match_watchers",
    dispatch_mode: "enqueue",
    filter_config: {
      events: ["workflow_run"],
      actions: ["completed"],
      repositories: ["cycledock/cycledock"],
    },
    cooldown_seconds: 15,
    last_triggered_at: hoursAgo(1),
    last_delivery_status: "triggered",
    last_delivery_reason: "matched 1 armed watcher",
    last_delivery_at: hoursAgo(1),
    created_at: hoursAgo(24),
    updated_at: hoursAgo(1),
  },
  {
    id: "trig-generic-alert",
    name: "生产告警自动建单",
    provider: "generic",
    auth_mode: "bearer",
    signature_header: "",
    secret_hint: "tok_7e...18bd",
    webhook_path: "/api/v1/webhooks/trig-generic-alert",
    enabled: true,
    routing_mode: "create_todo",
    target_project_id: project.id,
    target_project_name: project.name,
    dispatch_mode: "interrupt",
    filter_config: {
      json_matches: { severity: "critical", env: "prod" },
      match_key_path: "alert.fingerprint",
    },
    cooldown_seconds: 60,
    last_delivery_status: "filtered",
    last_delivery_reason: "filter_config json_matches mismatch",
    last_delivery_at: hoursAgo(3),
    created_at: hoursAgo(48),
    updated_at: hoursAgo(3),
  },
  {
    id: "trig-circleci-deploy",
    name: "CircleCI 发布流水线",
    provider: "circleci",
    auth_mode: "circleci_hmac_sha256",
    signature_header: "circleci-signature",
    secret_hint: "cci_3c...89a0",
    webhook_path: "/api/v1/webhooks/trig-circleci-deploy",
    enabled: false,
    routing_mode: "fixed_card",
    target_card_id: "ongoing-1",
    target_card_project_id: project.id,
    target_card_kind: "ongoing",
    target_card_title: "每天检查服务器健康",
    dispatch_mode: "enqueue",
    filter_config: {
      events: ["workflow-completed"],
      branches: ["main"],
    },
    cooldown_seconds: 0,
    created_at: hoursAgo(72),
    updated_at: hoursAgo(12),
  },
];

let triggerDeliveries = [
  {
    id: "deliv-1",
    trigger_id: "trig-gh-ci",
    trigger_name: "GitHub Actions CI 完成唤醒",
    delivery_id: "gh-987654",
    provider: "github",
    event_type: "workflow_run",
    event_action: "completed",
    signature_valid: true,
    status: "triggered",
    reason: "",
    match_keys: [
      "github:cycledock/cycledock:pr:128:ci_completed",
      "github:cycledock/cycledock:branch:feat/triggers-and-watchers-ui:ci_completed",
    ],
    payload_summary:
      "GitHub workflow_run.completed: CI on cycledock/cycledock@feat/triggers-and-watchers-ui (conclusion=success)",
    triggered_turn_id: "turn-ci-1",
    triggered_watcher_turn_ids: ["turn-ci-1"],
    linked_cards: [
      {
        id: "todo-1",
        project_id: project.id,
        kind: "todo",
        title: "检查 RN 服务器异常日志",
      },
    ],
    received_at: hoursAgo(1),
  },
  {
    id: "deliv-2",
    trigger_id: "trig-generic-alert",
    trigger_name: "生产告警自动建单",
    delivery_id: "alert-551",
    provider: "generic",
    event_type: "alert.firing",
    event_action: "",
    signature_valid: true,
    status: "filtered",
    reason: "filter_config json_matches mismatch (severity=warning)",
    match_keys: ["generic:trig-generic-alert:disk-usage-node-2"],
    payload_summary: "Generic webhook alert.firing: severity=warning on node-2",
    triggered_watcher_turn_ids: [],
    linked_cards: [],
    received_at: hoursAgo(3),
  },
  {
    id: "deliv-3",
    trigger_id: "trig-gh-ci",
    trigger_name: "GitHub Actions CI 完成唤醒",
    delivery_id: "gh-987600",
    provider: "github",
    event_type: "workflow_run",
    event_action: "completed",
    signature_valid: false,
    status: "rejected",
    reason: "invalid signature",
    match_keys: [],
    payload_summary: "Signature verification failed for incoming GitHub webhook",
    triggered_watcher_turn_ids: [],
    linked_cards: [],
    received_at: hoursAgo(6),
  },
];

let cardWatchers = [
  {
    id: "watcher-1",
    card_id: "todo-1",
    project_id: project.id,
    project_name: project.name,
    card_title: "检查 RN 服务器异常日志",
    card_kind: "todo",
    kind: "event",
    match_key: "github:cycledock/cycledock:pr:128:ci_completed",
    note: "等待 PR #128 CI 构建完成后自动复核日志并推进验收",
    dispatch_mode: "enqueue",
    status: "armed",
    expires_at: minutesFromNow(42),
    created_at: hoursAgo(0.3),
    updated_at: hoursAgo(0.3),
  },
  {
    id: "watcher-2",
    card_id: "todo-1",
    project_id: project.id,
    project_name: project.name,
    card_title: "检查 RN 服务器异常日志",
    card_kind: "todo",
    kind: "wakeup",
    note: "15 分钟后自动复查容器重启计数与内存趋势",
    dispatch_mode: "interrupt",
    status: "armed",
    expires_at: minutesFromNow(15),
    created_at: hoursAgo(0.1),
    updated_at: hoursAgo(0.1),
  },
  {
    id: "watcher-3",
    card_id: "ongoing-1",
    project_id: project.id,
    project_name: project.name,
    card_title: "每天检查服务器健康",
    card_kind: "ongoing",
    kind: "wakeup",
    note: "2 小时后复检磁盘水位",
    dispatch_mode: "enqueue",
    status: "armed",
    expires_at: minutesFromNow(120),
    created_at: hoursAgo(0.5),
    updated_at: hoursAgo(0.5),
  },
  {
    id: "watcher-4",
    card_id: "todo-1",
    project_id: project.id,
    project_name: project.name,
    card_title: "检查 RN 服务器异常日志",
    card_kind: "todo",
    kind: "event",
    match_key: "github:cycledock/cycledock:pr:127:ci_completed",
    note: "上一轮 PR #127 CI 等待",
    dispatch_mode: "enqueue",
    status: "triggered",
    expires_at: hoursAgo(2),
    resolved_reason: "matched webhook delivery",
    resolved_at: hoursAgo(2.5),
    created_at: hoursAgo(3),
    updated_at: hoursAgo(2.5),
  },
];
// live-handoff 场景下统计卡片详情读取次数，用于在测试中制造可控的拉取延迟。
let detailReads = 0;
const cards = [
  {
    id: "discussion-1",
    project_id: project.id,
    kind: "discussion",
    title: "讨论服务器巡检计划",
    description: "决定每天的检查范围和告警方式。",
    discussion_state: "active",
    created_at: now(),
    updated_at: now(),
  },
  {
    id: "discussion-2",
    project_id: project.id,
    kind: "discussion",
    title: "讨论告警通知渠道",
    description: "确认告警走邮件还是即时通知。",
    discussion_state: "active",
    created_at: now(),
    updated_at: now(),
  },
  {
    id: "discussion-b",
    project_id: secondProject.id,
    kind: "discussion",
    title: "讨论版本发布",
    description: "确认发布窗口、检查项与回滚条件。",
    discussion_state: "active",
    created_at: now(),
    updated_at: now(),
  },
  {
    id: "todo-b",
    project_id: secondProject.id,
    kind: "todo",
    source_discussion_id: "discussion-b",
    title: "准备发布清单",
    description: "核对变更、备份和回滚步骤",
    todo_state: "todo",
    created_at: now(),
    updated_at: now(),
  },
  {
    id: "todo-many",
    project_id: secondProject.id,
    kind: "todo",
    source_discussion_id: "discussion-b",
    title: "同一台设备连续排查的十几步",
    description: "核对设备执行记录里设备名只出现一次",
    todo_state: "working",
    created_at: now(),
    updated_at: now(),
  },
  {
    id: "todo-1",
    project_id: project.id,
    kind: "todo",
    source_discussion_id: "discussion-1",
    title: "检查 RN 服务器异常日志",
    description: "重点检查最近24小时的 Docker 和系统错误日志",
    todo_state: "working",
    current_attempt_status: "running",
    current_attempt_started_at: new Date(Date.now() - 8 * 60 * 1000).toISOString(),
    current_attempt_runner_name: "Cycle Agent",
    current_attempt_runner_kind: "cycle_agent",
    pending_tool_approval_count: 1,
    created_at: now(),
    updated_at: now(),
  },
  {
    id: "ongoing-1",
    project_id: project.id,
    kind: "ongoing",
    source_discussion_id: "discussion-1",
    title: "每天检查服务器健康",
    description: "CPU、内存、容器运行状态",
    checkin_criteria: "能取到信息就算健康，没发现好价不算异常。",
    ongoing_state: "active",
    health: "healthy",
    created_at: now(),
    updated_at: now(),
  },
];
let seq = 10;
const events = {
  "discussion-1": [
    {
      id: "event-1",
      sequence: 1,
      type: "comment",
      content: "我们需要每天自动检查服务器状态。",
      actor_kind: "human",
      actor_name: "测试用户",
      created_at: hoursAgo(3),
    },
    {
      id: "event-2",
      sequence: 2,
      type: "finding",
      content: "建议监控 CPU、内存和容器健康，并记录异常。",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      created_at: now(),
    },
  ],
  "discussion-b": [
    {
      id: "event-b1",
      sequence: 1,
      type: "comment",
      content: "这周安排一次版本发布。",
      actor_kind: "human",
      actor_name: "测试用户",
      created_at: now(),
    },
  ],
  "todo-b": [],
  "todo-1": [
    {
      id: "event-8",
      sequence: 1,
      type: "comment",
      content: "先检查昨天的日志。",
      actor_kind: "human",
      actor_name: "测试用户",
      created_at: hoursAgo(5),
    },
    {
      id: "event-9",
      sequence: 2,
      type: "comment",
      content: "先检查上一轮日志。",
      actor_kind: "human",
      actor_name: "测试用户",
      created_at: hoursAgo(1),
    },
    {
      id: "event-3",
      sequence: 3,
      type: "comment",
      content: "检查一下 RN 最近的错误日志。",
      actor_kind: "human",
      actor_name: "测试用户",
      // 触发 attempt-running（8 分钟前开始）的人类提问，时间需早于认领开始时间以保证因果顺序。
      created_at: hoursAgo(0.15),
    },
    {
      id: "event-4",
      sequence: 4,
      type: "status_change",
      content: "todo -> working",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      created_at: now(),
    },
    {
      id: "event-5",
      sequence: 5,
      type: "finding",
      content: "已经找到日志目录，正在分析错误频次。",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      attempt_id: "attempt-running",
      created_at: now(),
    },
    {
      id: "event-7",
      sequence: 6,
      type: "comment",
      content: "顺便检查磁盘空间。",
      actor_kind: "human",
      actor_name: "测试用户",
      created_at: now(),
    },
    {
      id: "event-10",
      sequence: 7,
      type: "result",
      content: "**上一轮日志检查完成**\n\n没有发现新的错误。",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      attempt_id: "attempt-completed",
      // 归属上一轮 attempt-completed（hoursAgo(1) ~ hoursAgo(0.9)），与 finished_at 对齐避免压到当前轮之后。
      created_at: hoursAgo(0.9),
    },
    {
      id: "event-tool-approval-1",
      sequence: 8,
      type: "tool_approval",
      content: "工具「exec_command」调用已被安全守卫拦截并挂起（风险等级：high）。等待人工确认后恢复执行。",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      tool_approval_id: "approval-demo-1",
      tool_approval: {
        id: "approval-demo-1",
        tool_name: "exec_command",
        arguments: {
          node_id: "node-rn",
          cmd: "docker restart nginx-proxy && rm -f /var/log/nginx/error.log.old",
        },
        risk_level: "high",
        reversible: false,
        reason: "命令包含重启线上网关容器及删除历史日志文件，属于不可逆高风险写操作，需人工确认。",
        scope_type: "device",
        scope_target: "node-rn",
        scope_label: "RN Server",
        allow_session_whitelist: true,
        purpose: "重启网关并清掉旧日志，让新配置生效",
        status: "pending",
        created_at: now(),
      },
      created_at: now(),
    },
  ],
  "ongoing-1": [
    {
      id: "event-6",
      sequence: 6,
      type: "checkin",
      content: "资源使用正常",
      checkin_status: "healthy",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      created_at: now(),
    },
  ],
};
// 翻看历史时下方来新消息的场景（仅在 MOCK_SCROLL_SCENARIO=arrivals 时启用，默认 fixture 行为不变）：
// 先给 todo-1 追加一屏以上的历史消息，滚动起来后才能上翻历史观察右下角入口。
if (process.env.MOCK_SCROLL_SCENARIO === "arrivals") {
  const historyCount = Number(process.env.MOCK_SCROLL_HISTORY_EVENTS || 22);
  const rows = events["todo-1"];
  for (let index = 0; index < historyCount; index += 1) {
    rows.push({
      id: `event-scroll-history-${index}`,
      sequence: ++seq,
      type: "comment",
      content: `历史记录 ${index + 1}：上一轮核对的细节，用来撑开可滚动的时间线高度。`,
      actor_kind: index % 2 === 0 ? "human" : "cycle_agent",
      actor_name: index % 2 === 0 ? "测试用户" : "Cycle Agent",
      created_at: new Date(
        Date.now() - (historyCount - index) * 60000,
      ).toISOString(),
    });
  }
}

const failFirstComment = new Set();
let failNextDiscussionCreate = false;

// 首页「概要」夹具：默认给出异常 + 待审批 + 讨论新回复的混排，方便视觉与交互冒烟；
// 通过 /api/v1/__fixture/overview-mode 切换场景：mixed/clear/single/warning/multi（AI 编排夹具）、
// focus/columns/dashboard（三种版式主题 + 右栏 AI 区块）、generating/outdated/failed/no_model（没有任何 AI 概览的
// 首次等待与失败态）、retain_refreshing/retain_failed/retain_no_model（已有上一版 AI 概览时的刷新中/失败保留）
// 与 invalid/legacy/program_many（降级、旧快照与超量程序条目夹具）。
let overviewMode = "mixed";
let overviewRequestCount = 0;
// 手动刷新夹具：POST 才算一次显式触发，GET 只读；生成用 600ms 模拟，
// 结束后解除忙态并让概要文本变化，便于浏览器验证「生成结束自动更新」。
let overviewRefreshCount = 0;
let overviewRefreshInFlight = false;
let overviewRefreshGeneration = 0;
let overviewRefreshError = "";
let overviewRefreshLastFailure = "";

function overviewRefreshFacts() {
  const facts = { in_flight: overviewRefreshInFlight };
  if (overviewRefreshLastFailure) {
    facts.last_attempt = {
      status: "failed",
      error_code: overviewRefreshLastFailure,
      finished_at: minutesAgo(1),
    };
  } else if (overviewRefreshGeneration > 0) {
    facts.last_attempt = { status: "success", finished_at: minutesAgo(0) };
  }
  return facts;
}

function overviewSection(component, emphasis, title, items = [], extra = {}) {
  return {
    component,
    emphasis,
    title,
    hint: "",
    ai_sourced: true,
    items,
    ...extra,
  };
}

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

const alertItem = {
  key: "ongoing_alert:critical:ongoing-1",
  kind: "attention",
  category: "alert",
  status: "critical",
  urgency: "critical",
  title: "存储节点磁盘占用 92%，巡检报异常",
  detail: "先确认告警，再安排清理，避免写入失败。",
  card_id: "ongoing-1",
  card_kind: "ongoing",
  updated_at: minutesAgo(6),
  ai_refined: true,
  actions: ["open_card"],
};
const approvalItem = {
  key: "pending_approval:pending:todo-1",
  kind: "attention",
  category: "approval",
  status: "pending",
  urgency: "high",
  title: "等待你放行清理脚本",
  detail: "挂起的设备命令在等人工确认，Agent 停在这里。",
  card_id: "todo-1",
  card_kind: "todo",
  updated_at: minutesAgo(4),
  execution_status: "running",
  execution_started_at: minutesAgo(3),
  ai_refined: true,
  actions: ["open_card"],
};
const replyItem = {
  key: "message:discussion-1",
  kind: "attention",
  category: "message",
  status: "new_reply",
  urgency: "normal",
  title: "服务器巡检计划有新回复",
  detail: "查看 Cycle 的回复，决定是否沿用当前检查范围。",
  card_id: "discussion-1",
  card_kind: "discussion",
  message_event_id: "event-2",
  updated_at: minutesAgo(9),
  ai_refined: true,
  actions: ["open_card", "open_message"],
};
const checkinCritical = {
  key: "checkin:ongoing-1",
  kind: "checkin",
  status: "critical",
  title: "每天检查服务器健康",
  card_id: "ongoing-1",
  card_kind: "ongoing",
  checkin_at: minutesAgo(6),
  updated_at: minutesAgo(6),
  actions: ["open_card"],
};
const checkinHealthy = {
  key: "checkin:ongoing-2",
  kind: "checkin",
  status: "healthy",
  title: "每天备份数据库",
  card_id: "ongoing-2",
  card_kind: "ongoing",
  checkin_at: minutesAgo(40),
  updated_at: minutesAgo(40),
  actions: ["open_card"],
};
const routineHealthy = {
  key: "routine:routine-1",
  kind: "routine",
  status: "healthy",
  title: "每天检查服务器健康",
  card_id: "routine-1",
  card_kind: "ongoing",
  checkin_at: minutesAgo(35),
  updated_at: minutesAgo(35),
  actions: ["open_card"],
};
const routineNote = {
  key: "routine:discussion-2",
  kind: "routine",
  status: "note",
  title: "讨论告警通知渠道",
  detail: "已确认走即时通知，无需进一步动作。",
  card_id: "discussion-2",
  card_kind: "discussion",
  updated_at: minutesAgo(50),
  ai_refined: true,
  actions: ["open_card"],
};

const mixedCounts = {
  critical: 1,
  warning: 0,
  pending_approvals: 1,
  review: 0,
  new_replies: 1,
  running: 1,
  checkin_total: 2,
  checkin_alerts: 1,
  routine_healthy: 1,
  attention_total: 3,
};

function assessmentOverview(projectID) {
  // 跨卡判断夹具：首屏先给结论与优先项，正文只留支撑判断的区块，其余事实收进可追溯区块。
  // 数据刻意覆盖三件事：① 判断里的证据（磁盘告警 + 清理脚本放行）在正文里仍被布局重复列出；
  // ② 清理脚本的运行态条目写着「正在执行」，但它的具体操作其实停在等人工放行；
  // ③ 另有一条独立紧急告警（构建产物体积）和一条独立待放行脚本，都不属于判断覆盖范围。
  const reviewItem = {
    key: "review_waiting:review:todo-2",
    kind: "attention",
    category: "review",
    status: "review",
    urgency: "normal",
    title: "磁盘扩容脚本待验收",
    detail: "任务已到待验收，确认后才算完成。",
    card_id: "todo-2",
    card_kind: "todo",
    updated_at: minutesAgo(12),
    actions: ["open_card"],
  };
  // 与判断覆盖无关的独立运行中任务：真的在跑，由执行负责人看着。
  const runningItem = {
    key: "running_attempt:running:todo-4",
    kind: "running",
    status: "running",
    title: "日报导出任务正在执行",
    detail: "当前执行正在运行，已持续 3 分钟。",
    card_id: "todo-4",
    card_kind: "todo",
    execution_status: "running",
    execution_started_at: minutesAgo(3),
    updated_at: minutesAgo(3),
    actions: ["open_card"],
  };
  // 独立紧急告警：不在判断里，必须照常出现在正文。
  const clipAlertItem = {
    key: "ongoing_alert:warning:ongoing-5",
    kind: "attention",
    category: "alert",
    status: "warning",
    urgency: "high",
    title: "构建产物体积超阈值，等你确认口径",
    detail: "巡检连续两次报超阈值，阈值口径还没定。",
    card_id: "ongoing-5",
    card_kind: "ongoing",
    updated_at: minutesAgo(8),
    actions: ["open_card"],
  };
  // 独立待放行脚本：任务在跑，但操作停在等人工放行，正文条目应显示「等待放行」而不是「运行中」。
  const otherPendingItem = {
    key: "pending_approval:pending:todo-6",
    kind: "attention",
    category: "approval",
    status: "pending",
    urgency: "high",
    title: "等你放行备份脚本",
    detail: "挂起的设备命令在等人工确认，Agent 停在这里。",
    card_id: "todo-6",
    card_kind: "todo",
    updated_at: minutesAgo(5),
    execution_status: "running",
    execution_started_at: minutesAgo(5),
    waits_for_approval: true,
    actions: ["open_card"],
  };
  const blockedApprovalItem = {
    ...approvalItem,
    detail: "前半段命令已跑完，最后一条设备命令在等人工确认放行。",
    waits_for_approval: true,
  };
  const evidence = (item) => ({
    key: item.key,
    kind: item.kind || "attention",
    category: item.category,
    status: item.status,
    title: item.title,
    card_id: item.card_id,
    card_kind: item.card_kind,
    message_event_id: item.message_event_id,
    waits_for_approval: Boolean(item.waits_for_approval),
  });
  // 完整事项目录（后端新口径）：正文按判断覆盖去重后只剩一部分，但分类计数与搜索必须按整份目录算。
  // 目录刻意多放两条正文里看不到的真实事项——同卡的巡检项、以及运行中那项任务上另一处待放行动作，
  // 用来证明「不在正文、也没被判断引用」的事项同样要能被数到、搜到、点得开。
  const checkinItem = {
    key: "checkin:ongoing-1",
    kind: "checkin",
    status: "critical",
    title: "每天检查服务器健康",
    card_id: "ongoing-1",
    card_kind: "ongoing",
    checkin_at: minutesAgo(6),
    updated_at: minutesAgo(6),
    actions: ["open_card"],
  };
  const sameCardPendingItem = {
    key: "pending_approval:pending:todo-4",
    kind: "attention",
    category: "approval",
    status: "pending",
    urgency: "high",
    title: "等你放行日报导出的推送命令",
    detail: "日报导出跑完后还有一条推送命令在等人工放行。",
    card_id: "todo-4",
    card_kind: "todo",
    updated_at: minutesAgo(3),
    waits_for_approval: true,
    actions: ["open_card"],
  };
  const catalog = [
    alertItem,
    clipAlertItem,
    blockedApprovalItem,
    runningItem,
    sameCardPendingItem,
    otherPendingItem,
    replyItem,
    reviewItem,
    checkinItem,
  ];
  return {
    project_id: projectID,
    state: "ready",
    summary: "磁盘异常卡着清理脚本的放行；另有两条独立事项等你看。",
    summary_source: "ai",
    generated_at: minutesAgo(4),
    facts_as_of: minutesAgo(1),
    refreshing: false,
    layout: {
      version: 1,
      source: "ai",
      sections: [
        overviewSection("summary", "hero", "概要"),
        overviewSection("attention_list", "primary", "先处理", [alertItem, clipAlertItem, blockedApprovalItem]),
        overviewSection("timeline", "compact", "其余事项（可追溯）", [runningItem, otherPendingItem, replyItem, reviewItem]),
        overviewSection("stat_strip", "compact", "实时计数", [], { ai_sourced: false }),
      ],
    },
    assessment: {
      verdict: "action_needed",
      headline: "先确认磁盘告警，再放行清理脚本最后那条设备命令。",
      priorities: [
        {
          title: "磁盘占用 92% 卡住了清理脚本的放行",
          why: "存储节点磁盘巡检报异常且还没确认；清理脚本前半段命令已跑完，最后一条设备命令停在等你放行，不是还在自主执行。",
          impact: "不处理可能影响写入，清理脚本会一直停在最后一步。",
          next_step: "先确认磁盘告警，再放行清理脚本最后那条设备命令。",
          evidence: [evidence(alertItem), evidence(blockedApprovalItem)],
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
          why: "讨论里在等你决定是否沿用当前检查范围。",
          evidence: [evidence(replyItem)],
        },
      ],
      limits: "",
    },
    counts: { ...mixedCounts, warning: 1, pending_approvals: 2, attention_total: 5 },
    items: mixedCountsItems(),
    catalog,
    routine: { healthy_ongoings: [], notes: [] },
  };
}

function mixedCountsItems() {
  return [alertItem, approvalItem, replyItem].map((item) => ({
    key: item.key,
    category: item.category,
    status: item.status,
    urgency: item.urgency,
    title: item.title,
    next_step: item.detail,
    ai_refined: true,
    card_id: item.card_id,
    card_kind: item.card_kind,
    message_event_id: item.message_event_id,
  }));
}

function mockOverview(projectID) {
  if (overviewMode === "assessment") {
    return assessmentOverview(projectID);
  }
  // 「refresh」场景复用默认混排内容，只把概要文本改成与手动生成次数相关，
  // 让冒烟能验证生成结束后页面自动更新，而不是停在旧内容。
  if (overviewMode === "refresh") {
    const previousMode = overviewMode;
    overviewMode = "mixed";
    const payload = mockOverview(projectID);
    overviewMode = previousMode;
    payload.summary = `手动刷新夹具：已完成 ${overviewRefreshGeneration} 次生成。${payload.summary}`;
    payload.generated_at = minutesAgo(0);
    payload.state = "ready";
    payload.refreshing = false;
    return payload;
  }
  const facts_as_of = minutesAgo(1);
  const base = {
    project_id: projectID,
    state: "ready",
    summary: "磁盘告警和一条待审批卡着发布，先处理这两件。",
    summary_source: "ai",
    generated_at: minutesAgo(4),
    facts_as_of,
    refreshing: false,
    layout: { version: 1, source: "ai", sections: [] },
    counts: { ...emptyCounts },
    items: [],
    routine: { healthy_ongoings: [], notes: [] },
  };

  if (projectID !== project.id) {
    const healthyCard = { card_id: "routine-1", title: "每天检查服务器健康" };
    return {
      ...base,
      summary: "巡检都正常，现在没有需要你处理的异常或确认事项。",
      generated_at: minutesAgo(12),
      counts: { ...emptyCounts, checkin_total: 1, routine_healthy: 1 },
      layout: {
        version: 1,
        source: "ai",
        sections: [
          overviewSection("summary", "hero", "概要"),
          overviewSection("checkin_board", "secondary", "巡检状态", [routineHealthy]),
          overviewSection("routine_list", "compact", "例行正常", [routineHealthy]),
          overviewSection("stat_strip", "compact", "实时计数"),
        ],
      },
      routine: { healthy_ongoings: [healthyCard], notes: [] },
    };
  }

  const mixedAttention = [alertItem, approvalItem, replyItem];
  const mixedProgramSections = [
    overviewSection("summary", "hero", "概要", [], {
      ai_sourced: false,
    }),
    overviewSection("attention_list", "primary", "需要处理的异常", mixedAttention, {
      ai_sourced: false,
    }),
    overviewSection("checkin_board", "secondary", "巡检状态", [checkinCritical, checkinHealthy], {
      ai_sourced: false,
    }),
    overviewSection("stat_strip", "compact", "实时计数", [], { ai_sourced: false }),
    overviewSection("routine_list", "compact", "例行正常", [routineHealthy, routineNote], {
      ai_sourced: false,
    }),
  ];
  const mixedItems = mixedAttention.map((item) => ({
    key: item.key,
    category: item.category,
    status: item.status,
    urgency: item.urgency,
    title: item.title,
    next_step: item.detail,
    ai_refined: true,
    card_id: item.card_id,
    card_kind: item.card_kind,
    message_event_id: item.message_event_id,
  }));
  const mixedRoutine = {
    healthy_ongoings: [{ card_id: "routine-1", title: "每天检查服务器健康" }],
    notes: [
      {
        card_id: "discussion-2",
        card_kind: "discussion",
        title: "讨论告警通知渠道",
        note: "已确认走即时通知，无需进一步动作。",
      },
    ],
  };

  switch (overviewMode) {
    case "no_target": {
      // 没有卡片目标的事项：只做事实展示，点了不应该跳转（工作台一次点击直达卡的边界）。
      const noTargetNote = {
        key: "note:program-1",
        kind: "routine",
        status: "note",
        title: "程序核实的例行结论（没有卡片目标）",
        detail: "这条只是事实展示，点它不会跳转到任何卡片。",
        updated_at: minutesAgo(20),
        ai_refined: false,
        actions: [],
      };
      return {
        ...base,
        summary: "有一条没有卡片目标的事实，用于验证点击不会乱跳。",
        counts: { ...emptyCounts, checkin_total: 1, routine_healthy: 1 },
        items: [],
        routine: { healthy_ongoings: [{ card_id: "routine-1", title: "每天检查服务器健康" }], notes: [] },
        layout: {
          version: 1,
          source: "ai",
          sections: [
            overviewSection("summary", "hero", "概要"),
            overviewSection("routine_list", "compact", "例行正常", [routineHealthy, noTargetNote]),
            overviewSection("stat_strip", "compact", "实时计数"),
          ],
        },
      };
    }
    case "clear": {
      const healthyCheckinA = { ...checkinHealthy, key: "checkin:routine-1", card_id: "routine-1", title: "每天检查服务器健康" };
      return {
        ...base,
        summary: "巡检都正常，现在没有需要你处理的异常或确认事项。",
        generated_at: minutesAgo(5),
        counts: { ...emptyCounts, checkin_total: 2, routine_healthy: 1 },
        items: [],
        routine: {
          healthy_ongoings: [{ card_id: "routine-1", title: "每天检查服务器健康" }],
          notes: [],
        },
        layout: {
          version: 1,
          source: "ai",
          sections: [
            overviewSection("summary", "hero", "概要"),
            overviewSection("checkin_board", "secondary", "巡检状态", [healthyCheckinA, checkinHealthy]),
            overviewSection("routine_list", "compact", "例行正常", [routineHealthy]),
            overviewSection("stat_strip", "compact", "实时计数"),
          ],
        },
      };
    }
    case "single": {
      const singleCounts = { ...emptyCounts, critical: 1, checkin_total: 2, checkin_alerts: 1, routine_healthy: 1, attention_total: 1 };
      return {
        ...base,
        summary: "磁盘巡检报异常，先确认告警再安排清理。",
        counts: singleCounts,
        items: [mixedItems[0]],
        routine: mixedRoutine,
        layout: {
          version: 1,
          source: "ai",
          sections: [
            overviewSection("summary", "hero", "概要"),
            overviewSection("attention_list", "primary", "先处理磁盘异常", [alertItem]),
            overviewSection("checkin_board", "secondary", "巡检状态", [checkinCritical, checkinHealthy]),
            overviewSection("stat_strip", "compact", "实时计数"),
            overviewSection("routine_list", "compact", "例行正常", [routineHealthy]),
          ],
        },
      };
    }
    case "warning": {
      const warningItem = {
        key: "ongoing_alert:warning:ongoing-3",
        kind: "attention",
        category: "alert",
        status: "warning",
        urgency: "high",
        title: "证书有效期不足 7 天",
        detail: "最新巡检结果需要留意，尚未确认。",
        card_id: "ongoing-3",
        card_kind: "ongoing",
        updated_at: minutesAgo(8),
        actions: ["open_card"],
      };
      const checkinWarning = {
        key: "checkin:ongoing-3",
        kind: "checkin",
        status: "warning",
        title: "证书到期巡检",
        card_id: "ongoing-3",
        card_kind: "ongoing",
        checkin_at: minutesAgo(8),
        actions: ["open_card"],
      };
      const checkinAcknowledged = {
        key: "checkin:ongoing-4",
        kind: "checkin",
        status: "acknowledged",
        title: "磁盘容量巡检",
        card_id: "ongoing-4",
        card_kind: "ongoing",
        checkin_at: minutesAgo(20),
        actions: ["open_card"],
      };
      const checkinDisabled = {
        key: "checkin:ongoing-5",
        kind: "checkin",
        status: "disabled",
        title: "旧版日志巡检",
        card_id: "ongoing-5",
        card_kind: "ongoing",
        checkin_disabled: true,
        actions: ["open_card"],
      };
      return {
        ...base,
        state: "ready",
        summary: "证书快到期需要留意；另一项异常你已确认，无需重复处理。",
        counts: { ...emptyCounts, warning: 1, checkin_total: 3, checkin_alerts: 1, attention_total: 1 },
        items: [
          {
            key: warningItem.key,
            category: "alert",
            status: "warning",
            urgency: "high",
            title: warningItem.title,
            next_step: warningItem.detail,
            ai_refined: false,
            card_id: warningItem.card_id,
            card_kind: "ongoing",
          },
        ],
        routine: { healthy_ongoings: [], notes: [] },
        layout: {
          version: 1,
          source: "ai",
          sections: [
            overviewSection("summary", "hero", "概要"),
            overviewSection("attention_list", "primary", "需要留意", [warningItem]),
            overviewSection("checkin_board", "primary", "巡检状态", [checkinWarning, checkinAcknowledged, checkinDisabled]),
            overviewSection("stat_strip", "compact", "实时计数"),
          ],
        },
      };
    }
    case "multi": {
      const critical2 = {
        ...alertItem,
        key: "ongoing_alert:critical:ongoing-6",
        title: "证书链不完整，HTTPS 握手失败",
        detail: "最新巡检结果为异常，尚未确认。",
        card_id: "ongoing-6",
      };
      const warning2 = {
        ...alertItem,
        key: "ongoing_alert:warning:ongoing-7",
        status: "warning",
        urgency: "high",
        title: "备份延迟 3 小时",
        detail: "最新巡检结果需要留意，尚未确认。",
        card_id: "ongoing-7",
      };
      const reviewItem = {
        key: "review_waiting:review:todo-2",
        kind: "attention",
        category: "review",
        status: "review",
        urgency: "normal",
        title: "磁盘扩容脚本待验收",
        detail: "任务已到待验收，确认后才算完成。",
        card_id: "todo-2",
        card_kind: "todo",
        updated_at: minutesAgo(12),
        actions: ["open_card"],
      };
      const approval2 = { ...approvalItem, key: "pending_approval:pending:todo-3", card_id: "todo-3" };
      const checkin6 = { ...checkinCritical, key: "checkin:ongoing-6", title: "HTTPS 证书巡检", card_id: "ongoing-6" };
      const runningItem = {
        key: "running_attempt:running:todo-1",
        kind: "running",
        status: "running",
        title: "部署服务",
        card_id: "todo-1",
        card_kind: "todo",
        execution_status: "running",
        execution_started_at: minutesAgo(10),
        updated_at: minutesAgo(2),
        actions: ["open_card"],
      };
      return {
        ...base,
        summary: "两项巡检异常、一项待留意、一项待确认和一项待验收，先处理异常与放行。",
        counts: {
          ...emptyCounts,
          critical: 2,
          warning: 1,
          pending_approvals: 1,
          review: 1,
          running: 1,
          checkin_total: 3,
          checkin_alerts: 2,
          attention_total: 5,
        },
        items: [alertItem, critical2, warning2, approval2, reviewItem].map((item) => ({
          key: item.key,
          category: item.category,
          status: item.status,
          urgency: item.urgency,
          title: item.title,
          next_step: item.detail,
          ai_refined: Boolean(item.ai_refined),
          card_id: item.card_id,
          card_kind: item.card_kind,
        })),
        routine: { healthy_ongoings: [], notes: [] },
        layout: {
          version: 1,
          source: "ai",
          sections: [
            overviewSection("summary", "hero", "概要"),
            overviewSection("attention_list", "primary", "异常和待验收优先", [alertItem, critical2, warning2, approval2, reviewItem]),
            overviewSection("running_list", "secondary", "正在执行", [runningItem]),
            overviewSection("checkin_board", "secondary", "巡检状态", [checkinCritical, checkin6, checkinHealthy]),
            overviewSection("stat_strip", "compact", "实时计数"),
          ],
        },
      };
    }
    case "wide": {
      // 布局上限取证夹具：主区排满 12 块（放宽后的上限），右栏 2 块。
      // 用来确认「放宽主区块数上限」之后桌面与窄屏都不会破版，与真实模型无关。
      // 这里只用本作用域自带的条目：别的 case 里的 runningItem / reviewItem 是块级局部变量。
      const runningItem = {
        key: "running_attempt:running:todo-1",
        kind: "running",
        status: "running",
        title: "正在执行：清理磁盘脚本",
        card_id: "todo-1",
        card_kind: "todo",
        execution_status: "running",
        execution_started_at: minutesAgo(10),
        updated_at: minutesAgo(2),
        actions: ["open_card"],
      };
      const reviewItem = {
        key: "review_waiting:review:todo-2",
        kind: "attention",
        category: "review",
        status: "review",
        urgency: "normal",
        title: "待验收：巡检报告模板",
        detail: "任务已到待验收，确认后才算完成。",
        card_id: "todo-2",
        card_kind: "todo",
        updated_at: minutesAgo(12),
        actions: ["open_card"],
      };
      const confirmItem = {
        key: "pending_confirm:pending:todo-3",
        kind: "attention",
        category: "approval",
        status: "pending",
        urgency: "normal",
        title: "待确认：放宽后的巡检阈值",
        detail: "等待你确认新的巡检判定口径。",
        card_id: "todo-3",
        card_kind: "todo",
        updated_at: minutesAgo(15),
        actions: ["open_card"],
      };
      return {
        ...base,
        summary: "按放宽后的上限排满：主区 12 块、右栏 2 块。",
        generated_at: minutesAgo(2),
        counts: mixedCounts,
        items: mixedItems,
        routine: mixedRoutine,
        layout: {
          version: 2,
          source: "ai",
          intro: "**布局上限取证**：主区 12 块成对成行，右栏固定两块。",
          sections: [
            overviewSection("summary", "hero", "概要"),
            overviewSection("attention_list", "primary", "需要处理", [alertItem, approvalItem]),
            // attention_list 用到 3 块：正好是它的 max_sections 上限，证明同组件重复到上限也不破版。
            overviewSection("attention_list", "secondary", "待验收", [reviewItem]),
            overviewSection("attention_list", "secondary", "待确认", [confirmItem]),
            overviewSection("running_list", "secondary", "正在执行", [runningItem]),
            overviewSection("checkin_board", "secondary", "巡检状态", [checkinCritical, checkinHealthy]),
            overviewSection("stat_strip", "compact", "实时计数"),
            // 数字卡/进度卡在页面上取的是后端算好的对象（key/value/tone），不是裸 key 字符串，
            // 给错形状会被前端直接丢掉，等于这块没渲染。
            overviewSection("metric_card", "compact", "严重异常", [], {
              width: "half",
              metric: { key: "critical", value: 1, tone: "critical" },
            }),
            overviewSection("metric_card", "compact", "待放行", [], {
              width: "half",
              metric: { key: "pending_approvals", value: 1, tone: "warning" },
            }),
            overviewSection("progress_card", "secondary", "巡检健康占比", [], {
              progress: { key: "checkin_healthy", kind: "ratio", percent: 50, value: "1", total: "2" },
            }),
            overviewSection("text_block", "secondary", "本周重点", [], {
              width: "half",
              body: "**先清盘**，再处理放行，最后复核巡检。",
            }),
            overviewSection("bullet_list", "secondary", "下一步", [], {
              width: "half",
              bullets: ["清理磁盘", "放行清理脚本", "复核巡检结论"],
            }),
          ],
          aside: [
            overviewSection("text_block", "secondary", "怎么读今天", [], {
              body: "先看主区前四块，其余是背景。",
            }),
            overviewSection("bullet_list", "secondary", "待你决策", [], {
              bullets: ["放行清理脚本", "确认告警后安排清盘"],
            }),
          ],
        },
      };
    }
    case "focus": {
      // 版式主题：重点突出型——概要短、两件动作占主位、计数退到次要。
      return {
        ...base,
        summary: "今天只盯两件：磁盘告警、清理脚本放行；巡检其余正常。",
        generated_at: minutesAgo(3),
        counts: mixedCounts,
        items: mixedItems,
        routine: mixedRoutine,
        layout: {
          version: 2,
          source: "ai",
          intro: "**两件事**：先看磁盘告警，再放行清理脚本。",
          sections: [
            overviewSection("summary", "hero", "概要"),
            overviewSection("attention_list", "primary", "今天的两个动作", [alertItem, approvalItem], { height: "tall" }),
            overviewSection("checkin_board", "secondary", "巡检状态", [checkinCritical, checkinHealthy]),
            overviewSection("stat_strip", "compact", "实时计数", [], { height: "short" }),
          ],
          aside: [
            overviewSection("text_block", "secondary", "怎么读今天", [], {
              body: "先后顺序：**告警 → 放行**。其余不需要动作。",
            }),
            overviewSection("bullet_list", "secondary", "待你决策", [], {
              bullets: ["放行清理脚本", "确认告警后安排清盘"],
            }),
          ],
        },
      };
    }
    case "columns": {
      // 版式主题：双栏并排型——异常与巡检各占半栏，下面接时间线。
      return {
        ...base,
        summary: "两件事并排：磁盘告警 + 巡检健康，其余按时间线走。",
        generated_at: minutesAgo(2),
        counts: mixedCounts,
        items: mixedItems,
        routine: mixedRoutine,
        layout: {
          version: 2,
          source: "ai",
          intro: "左右两栏分别是**待处理**与**巡检**，下面是时间线。",
          sections: [
            overviewSection("summary", "hero", "概要"),
            overviewSection("attention_list", "primary", "需要处理", [alertItem], { width: "half" }),
            overviewSection("checkin_board", "secondary", "巡检状态", [checkinCritical], { width: "half" }),
            overviewSection("timeline", "secondary", "近期动态", [replyItem, routineNote]),
            overviewSection("stat_strip", "compact", "实时计数"),
          ],
          aside: [overviewSection("attention_list", "secondary", "风险雷达", [approvalItem])],
        },
      };
    }
    case "dashboard": {
      // 版式主题：数字看板型——计数条 + 数字卡 + 进度卡，异常清单压缩成一条。
      return {
        ...base,
        summary: "先看数字：异常 1、待放行 1、巡检健康 1/2。",
        generated_at: minutesAgo(5),
        counts: mixedCounts,
        items: mixedItems,
        routine: mixedRoutine,
        layout: {
          version: 2,
          source: "ai",
          sections: [
            overviewSection("summary", "hero", "概要"),
            overviewSection("stat_strip", "primary", "关键计数", [], { height: "short" }),
            overviewSection("metric_card", "primary", "异常数", [], {
              width: "half",
              height: "short",
              metric: { key: "critical", value: 1, tone: "critical" },
            }),
            overviewSection("progress_card", "secondary", "巡检健康占比", [], {
              width: "half",
              height: "normal",
              progress: { key: "checkin_healthy", kind: "ratio", percent: 50, value: "1", total: "2" },
            }),
            overviewSection("attention_list", "compact", "待处理清单", [alertItem]),
          ],
          aside: [
            overviewSection("checkin_board", "secondary", "巡检一览", [checkinCritical, checkinHealthy]),
            overviewSection("bullet_list", "secondary", "本周复盘", [], {
              bullets: ["磁盘占用仍在涨", "备份任务正常"],
            }),
          ],
        },
      };
    }
    // 首次生成中/首次过期/首次失败/未配置模型：从来没有成功保存过 AI 概览，
    // 摘要留空（不再拿计数拼段落），页面据 state 给出诚实的等待或失败提示。
    case "generating":
      return {
        ...base,
        state: "generating",
        refreshing: true,
        summary: "",
        summary_source: "program",
        generated_at: undefined,
        counts: mixedCounts,
        items: mixedItems,
        routine: mixedRoutine,
        layout: { version: 1, source: "program", sections: mixedProgramSections },
      };
    case "outdated":
      return {
        ...base,
        state: "outdated",
        refreshing: true,
        summary: "",
        summary_source: "program",
        generated_at: undefined,
        counts: mixedCounts,
        items: mixedItems,
        routine: mixedRoutine,
        layout: { version: 1, source: "program", sections: mixedProgramSections },
      };
    case "failed":
      return {
        ...base,
        state: "failed",
        error_code: "model_error",
        summary: "",
        summary_source: "program",
        generated_at: undefined,
        counts: mixedCounts,
        items: mixedItems,
        routine: mixedRoutine,
        layout: { version: 1, source: "program", sections: mixedProgramSections },
      };
    case "no_model":
      return {
        ...base,
        state: "no_model",
        summary: "",
        summary_source: "program",
        generated_at: undefined,
        counts: mixedCounts,
        items: mixedItems,
        routine: mixedRoutine,
        layout: { version: 1, source: "program", sections: mixedProgramSections },
      };
    // 已有上一版成功 AI 概览：事实变化/刷新中/刷新失败/没有模型都不再把整页换回程序内容。
    // 摘要是上一版 AI 的原话与真实生成时间，编排沿用上一版；新出现的异常由程序补在末尾。
    case "retain_refreshing":
    case "retain_failed":
    case "retain_no_model": {
      const newAlert = {
        ...alertItem,
        key: "ongoing_alert:critical:new",
        title: "备份节点磁盘占用 98%，巡检刚报异常",
        detail: "新出现的异常：先确认备份写入是否已暂停。",
        card_id: "new-ongoing-1",
        card_kind: "ongoing",
        updated_at: minutesAgo(1),
        ai_refined: false,
      };
      const retained = {
        ...base,
        summary: "上一版 AI 判断：磁盘告警和一条待审批卡着发布，先处理这两件。",
        summary_source: "ai",
        generated_at: minutesAgo(9),
        counts: { ...mixedCounts, critical: 2, attention_total: 4 },
        items: [...mixedItems, { ...newAlert, next_step: newAlert.detail }],
        routine: mixedRoutine,
        layout: {
          version: 1,
          source: "ai",
          sections: [
            overviewSection("summary", "hero", "概要"),
            overviewSection("attention_list", "primary", "上一版优先处理", [alertItem, approvalItem]),
            overviewSection("checkin_board", "secondary", "巡检状态", [checkinCritical, checkinHealthy]),
            overviewSection("stat_strip", "compact", "实时计数"),
            // 只有新出现的事实在 AI 布局里没有位置，由程序补齐（ai_sourced:false），旧判断藏不住它。
            overviewSection("attention_list", "primary", "新出现的异常", [newAlert], { ai_sourced: false }),
          ],
        },
      };
      if (overviewMode === "retain_refreshing") {
        return { ...retained, state: "outdated", refreshing: true };
      }
      if (overviewMode === "retain_failed") {
        return {
          ...retained,
          state: "outdated",
          refreshing: false,
          error_code: "model_error",
          refresh: {
            in_flight: false,
            last_attempt: { status: "failed", error_code: "model_error", finished_at: minutesAgo(1) },
          },
        };
      }
      return { ...retained, state: "no_model", refreshing: false };
    }
    case "program_many": {
      // 修复前的主线后端：程序区块完全不截断，某块条目可能远超每块上限（待验收/新回复/巡检/例行都容易超）。
      // 前端只能截断展示，不能因此报“布局中有无效内容”，也不该把程序布局本身当成错误。
      const many = (base, key, extra = {}) => ({ ...base, key, ...extra });
      const manyAttention = Array.from({ length: 11 }, (_, i) =>
        many(alertItem, `ongoing_alert:critical:many-${i}`, {
          status: i === 0 ? "warning" : "critical",
          urgency: i === 0 ? "warning" : "critical",
          title: `存储节点磁盘占用 ${90 - i}%，巡检报异常`,
          card_id: `many-ongoing-${i}`,
        }),
      );
      const manyCheckins = Array.from({ length: 10 }, (_, i) =>
        many(checkinHealthy, `checkin:many-${i}`, {
          card_id: `many-checkin-${i}`,
          title: `例行巡检 ${i}`,
        }),
      );
      const manyRoutines = Array.from({ length: 9 }, (_, i) =>
        many(routineHealthy, `routine:many-${i}`, {
          card_id: `many-routine-${i}`,
          title: `例行任务 ${i}`,
        }),
      );
      return {
        ...base,
        state: "ready",
        summary: "33 个事项，部分区块超过每块 8 条的展示上限；布局由程序生成，没有非法内容。",
        summary_source: "program",
        generated_at: undefined,
        counts: {
          ...emptyCounts,
          critical: 10,
          warning: 1,
          attention_total: 11,
          checkin_total: 10,
          checkin_alerts: 10,
          routine_healthy: 9,
        },
        items: manyAttention,
        routine: {
          healthy_ongoings: manyRoutines.map((r) => ({ card_id: r.card_id, title: r.title })),
          notes: [],
        },
        layout: {
          version: 1,
          source: "program",
          sections: [
            overviewSection("summary", "hero", "概要", [], { ai_sourced: false }),
            overviewSection("attention_list", "primary", "需要处理的异常", manyAttention, { ai_sourced: false }),
            overviewSection("checkin_board", "secondary", "巡检状态", manyCheckins, { ai_sourced: false }),
            overviewSection("stat_strip", "compact", "实时计数", [], { ai_sourced: false }),
            overviewSection("routine_list", "secondary", "例行正常", manyRoutines, { ai_sourced: false }),
          ],
        },
      };
    }
    case "invalid": {
      // 模拟后端/快照异常：AI 布局里混入未知组件、越权动作与不存在的条目，应被前端注册表丢弃并回退。
      const badLayout = [
        overviewSection("html_panel", "hero", "恶意面板", [{ ...alertItem, key: "xss:1" }]),
        overviewSection("attention_list", "primary", "正常标题", [
          alertItem,
          {
            ...approvalItem,
            key: "pending_approval:pending:evil",
            actions: ["open_card", "run_shell"],
          },
        ]),
        overviewSection("routine_list", "primary", "非法强调级别", [routineNote]),
        // 文本里的 HTML/脚本/外链/协议链接：只能按纯文字降级，绝不落成元素或可点链接。
        overviewSection("text_block", "secondary", "注入文本", [], {
          body:
            "**粗体** <img src=x onerror=\"window.__xss=1\"> 与 [外链](https://evil.example/x)、[脚本](javascript:alert(1))、[站内](/chat/demo-project/discussion-1) 混排",
        }),
      ];
      return {
        ...base,
        state: "ready",
        summary: "磁盘告警和一条待审批卡着发布，先处理这两件。",
        summary_source: "ai",
        counts: mixedCounts,
        items: mixedItems,
        routine: mixedRoutine,
        layout: { version: 1, source: "ai", sections: badLayout },
      };
    }
    case "legacy": {
      // 上一轮（放宽自由度之前）存下的旧快照：没有 width/height，也没有文本块/要点/数字卡等新字段，
      // 新版前端必须原样渲染这些已知组件，不能当成非法输出整体退回程序布局。
      const legacySections = [
        overviewSection("summary", "hero", "概要"),
        overviewSection("attention_list", "primary", "需要处理的异常", [alertItem]),
        overviewSection("checkin_board", "secondary", "巡检状态", [checkinCritical, checkinHealthy]),
        overviewSection("stat_strip", "compact", "实时计数"),
        overviewSection("routine_list", "compact", "例行正常", [routineHealthy, routineNote]),
      ];
      return {
        ...base,
        state: "ready",
        summary: "磁盘告警和一条待审批卡着发布，先处理这两件。",
        summary_source: "ai",
        counts: mixedCounts,
        items: mixedItems,
        routine: mixedRoutine,
        layout: { version: 1, source: "ai", sections: legacySections },
      };
    }
    default:
      // 混排夹具覆盖放宽后的编排自由度：半栏并排（数字卡 + 进度卡）、自由文本块（受限 Markdown）、
      // 要点列表、时间线与整行/半栏混排；文本里故意留一段 HTML 注入片段验证只按文本渲染。
      return {
        ...base,
        counts: mixedCounts,
        items: mixedItems,
        routine: mixedRoutine,
        layout: {
          version: 2,
          source: "ai",
          intro:
            "**今天先处理 2 件**：存储告警影响写入，清理脚本待你放行；定时任务其余正常，巡检健康 1/2。",
          sections: [
            overviewSection("summary", "hero", "概要"),
            overviewSection("metric_card", "primary", "异常数", [], {
              width: "half",
              height: "short",
              metric: { key: "critical", value: 1, tone: "critical" },
            }),
            overviewSection("progress_card", "secondary", "巡检健康占比", [], {
              width: "half",
              height: "short",
              progress: { key: "checkin_healthy", kind: "ratio", percent: 50, value: "1", total: "2" },
            }),
            overviewSection("attention_list", "primary", "需要先处理", mixedAttention),
            overviewSection("text_block", "secondary", "编排说明", [], {
              width: "half",
              body:
                "## 本周重点\n- **先处理**磁盘告警与待审批\n- 首页入口 `overview`\n- 详情见 [服务器巡检计划](/chat/demo-project/discussion-1)",
            }),
            overviewSection("bullet_list", "secondary", "下一步", [], {
              width: "half",
              bullets: [
                "确认**存储节点**告警后安排清理",
                "放行 [清理脚本](/cards/demo-project/todo-1)",
                "查看 [新回复](/chat/demo-project/discussion-1)",
              ],
            }),
            overviewSection("checkin_board", "secondary", "巡检状态", [checkinCritical]),
            overviewSection("timeline", "secondary", "近期动态", [checkinHealthy, routineNote]),
            overviewSection("stat_strip", "compact", "实时计数"),
            overviewSection("routine_list", "compact", "例行正常", [routineHealthy]),
          ],
          aside: [
            overviewSection("text_block", "secondary", "一句话结论", [], {
              body: "**先告警后放行**：磁盘告警影响写入，清理脚本待放行；其余无需动作。",
            }),
            overviewSection("bullet_list", "secondary", "待你决策", [], {
              bullets: [
                "确认**存储节点**告警后安排清理",
                "放行 [清理脚本](/cards/demo-project/todo-1)",
              ],
            }),
          ],
        },
      };
  }
}
let settings = {
  configured: true,
  builtin_agent_enabled: true,
  builtin_agent_runtime_enabled: true,
  api_credentials: [
    {
      id: "00000000-0000-4000-8000-000000000201",
      name: "api.example.com",
      base_url: "https://api.example.com/v1",
      api_key_env: "CYCLEDOCK_MODEL_API_KEY",
      api_key_configured: true,
    },
  ],
  routes:
    process.env.MOCK_ROUTE_VARIANT === "legacy-builtin"
      ? [
          {
            // 模拟升级后的接口回显：这条路由在数据库里存着旧内置档位表推断的快照
            // （low,medium,high,xhigh,max / source=builtin），升级后的读取路径统一过滤掉它，
            // 所以接口只回显用户当时选的路由默认档位 high，档位本身为空——界面应显示未知并可手填。
            id: "00000000-0000-4000-8000-000000000102",
            enabled: true,
            provider_type: "openai_compatible",
            credential_id: "",
            api_credential_id: "00000000-0000-4000-8000-000000000201",
            api_credential_name: "api.example.com",
            provider_base_url: "https://api.example.com/v1",
            model: "gpt-6.3-astra",
            api_key_env: "CYCLEDOCK_MODEL_API_KEY",
            api_key_configured: true,
            reasoning_effort: "high",
            reasoning_delivery: "model_suffix",
            reasoning_suffix_compatible: true,
            reasoning_levels: [],
            reasoning_levels_source: "",
          },
        ]
      : [
          {
            id: "00000000-0000-4000-8000-000000000101",
            enabled: true,
            provider_type: "openai_compatible",
            credential_id: "",
            api_credential_id: "00000000-0000-4000-8000-000000000201",
            api_credential_name: "api.example.com",
            provider_base_url: "https://api.example.com/v1",
            model: "example-model",
            api_key_env: "CYCLEDOCK_MODEL_API_KEY",
            api_key_configured: true,
          },
        ],
  system_instructions: "先检查现场，再确认结果",
};
let toolGuardSettings = {
  mode: "block_high_risk",
  model_route_id: "00000000-0000-4000-8000-000000000101",
  timeout_seconds: 10,
  custom_rules: "允许在独立 Git worktree 中自由修改测试代码；涉及线上容器重启、删除日志或修改生产配置必须触发人工确认。",
};
const session = {
  human_account_id: "demo-human",
  display_name: "测试用户",
  role: "owner",
  email: "demo@example.com",
  workspace: { id: "demo-workspace", name: "演示空间" },
  source: { id: "demo-source", name: "测试用户", kind: "human" },
};
const workspaces = [
  {
    id: "demo-workspace",
    name: "演示空间",
    role: "owner",
    is_personal: true,
  },
  {
    id: "demo-workspace-2",
    name: "第二空间",
    role: "member",
    is_personal: false,
  },
];
let mcp = [
  {
    id: "mcp-demo",
    name: "示例 MCP",
    url: "https://example.com/mcp",
    enabled: true,
    token_configured: false,
    timeout_ms: 30000,
    tool_guard_enabled: true,
  },
];
const data = (response, body, status = 200) => {
  response.writeHead(status, {
    "Content-Type": "application/json; charset=utf-8",
    "Cache-Control": "no-store",
  });
  response.end(JSON.stringify(body));
};
const failure = (res) =>
  data(
    res,
    { error: { code: "not_found", message: "Mock endpoint unavailable" } },
    404,
  );
async function body(req) {
  let raw = "";
  for await (const part of req) raw += part;
  return raw ? JSON.parse(raw) : {};
}
function createInitialCardSchedules() {
  return {
    "ongoing-1": [
      {
        id: "schedule-demo",
        enabled: true,
        frequency: "daily",
        hour: 9,
        minute: 0,
        timezone: "Asia/Shanghai",
        next_trigger_at: new Date(Date.now() + 86400000).toISOString(),
      },
    ],
  };
}
let cardSchedules = createInitialCardSchedules();

// 独立浏览器回归：停用规则故意放在前面，附带更早的触发时间和失败状态。
// 每个场景独立启动；默认 smoke fixture 不变。
const scheduleVariant = process.env.MOCK_SCHEDULE_VARIANT;
function nextFixtureTrigger(hour, minute) {
  // 日程回归场景固定为上海时区的每日规则，返回次日对应时刻，避免依赖运行机器时区。
  const tomorrow = new Date(Date.now() + 32 * 3600000).toISOString().slice(0, 10);
  const clock = [hour, minute].map((n) => String(n).padStart(2, "0")).join(":");
  return `${tomorrow}T${clock}:00+08:00`;
}
if (scheduleVariant) {
  const enabled = {
    id: "schedule-demo",
    enabled: true,
    frequency: "daily",
    hour: 19,
    minute: 0,
    timezone: "Asia/Shanghai",
    next_trigger_at: nextFixtureTrigger(19, 0),
  };
  const legacy = {
    ...enabled,
    id: "schedule-legacy-off",
    enabled: false,
    hour: 11,
    next_trigger_at: nextFixtureTrigger(11, 0),
    last_attempt_status: "failed",
  };
  cardSchedules["ongoing-1"] =
    scheduleVariant === "all-off" ? [legacy] : [legacy, enabled];
  if (scheduleVariant === "paused") {
    cards.find((card) => card.id === "ongoing-1").ongoing_state = "paused";
  }
}
const cardPendingTurns = {
  "todo-1": [
    {
      id: "turn-queued",
      sequence: 6,
      source: "human",
      dispatch_mode: "enqueue",
      source_event_id: "event-7",
      content: "顺便检查磁盘空间。",
      created_at: now(),
    },
  ],
};
// 快速切换「免打扰卡人工运行/未读回复」截图验证专用数据（仅 MUTED_FOCUS_PROOF=1 时启用）。
if (process.env.MUTED_FOCUS_PROOF === "1") {
  cards.length = 0;
  for (const key of Object.keys(events)) delete events[key];
  cards.push(
    {
      id: "muted-approval",
      project_id: project.id,
      kind: "todo",
      title: "免打扰 · 待审批",
      description: "挂起审批仍穿透静音并优先展示",
      todo_state: "working",
      notifications_muted: true,
      pending_tool_approval_count: 1,
      current_attempt_status: "running",
      current_attempt_turn_source: "human",
      unread: true,
      unread_human_reply_event_id: "evt-approval-reply",
      unread_human_reply_sequence: 1,
      latest_message_sequence: 2,
      created_at: now(),
      updated_at: now(),
    },
    {
      id: "muted-human-running",
      project_id: project.id,
      kind: "todo",
      title: "免打扰 · 人工运行中",
      description: "用户发消息或立即执行后真实 running",
      todo_state: "working",
      notifications_muted: true,
      current_attempt_status: "running",
      current_attempt_turn_source: "human",
      current_attempt_started_at: minutesAgo(2),
      current_attempt_runner_name: "Cycle Agent",
      current_attempt_runner_kind: "cycle_agent",
      created_at: now(),
      updated_at: now(),
    },
    {
      id: "muted-human-queued",
      project_id: project.id,
      kind: "todo",
      title: "免打扰 · 人工排队中",
      description: "排队不算真实运行，不应进入焦点",
      todo_state: "working",
      notifications_muted: true,
      current_attempt_status: "queued",
      current_attempt_turn_source: "human",
      created_at: now(),
      updated_at: now(),
    },
    {
      id: "muted-auto-running",
      project_id: project.id,
      kind: "todo",
      title: "免打扰 · 定时运行中",
      description: "自动来源运行不进入焦点",
      todo_state: "working",
      notifications_muted: true,
      current_attempt_status: "running",
      current_attempt_turn_source: "schedule",
      created_at: now(),
      updated_at: now(),
    },
    {
      id: "muted-working-only",
      project_id: project.id,
      kind: "todo",
      title: "免打扰 · 仅 Working",
      description: "没有真实运行和人工未读，不进入焦点",
      todo_state: "working",
      notifications_muted: true,
      created_at: now(),
      updated_at: now(),
    },
    {
      id: "muted-human-unread",
      project_id: project.id,
      kind: "todo",
      title: "免打扰 · 人工回复未读",
      description: "人工回复未读后又有自动运行与报告",
      todo_state: "working",
      notifications_muted: true,
      current_attempt_status: "running",
      current_attempt_turn_source: "system",
      unread: true,
      marked_unread: false,
      last_read_message_sequence: 2,
      latest_message_sequence: 8,
      unread_human_reply_event_id: "evt-proof-human-reply",
      unread_human_reply_sequence: 5,
      created_at: now(),
      updated_at: now(),
    },
    {
      id: "muted-auto-unread",
      project_id: project.id,
      kind: "todo",
      title: "免打扰 · 自动未读",
      description: "普通/自动未读不进入焦点",
      todo_state: "working",
      notifications_muted: true,
      unread: true,
      last_read_message_sequence: 0,
      latest_message_sequence: 3,
      created_at: now(),
      updated_at: now(),
    },
    {
      id: "muted-pinned",
      project_id: project.id,
      kind: "todo",
      title: "免打扰 · 置顶常驻",
      description: "保留置顶豁免，状态点为 idle",
      todo_state: "working",
      notifications_muted: true,
      pinned_at: minutesAgo(30),
      created_at: now(),
      updated_at: now(),
    },
    {
      id: "normal-human-queued",
      project_id: project.id,
      kind: "todo",
      title: "非免打扰 · 人工排队",
      description: "非静音卡原有排队运行语义不变",
      todo_state: "working",
      notifications_muted: false,
      current_attempt_status: "queued",
      current_attempt_turn_source: "human",
      created_at: now(),
      updated_at: now(),
    },
  );
  events["muted-human-unread"] = [
    {
      id: "evt-proof-human-old",
      sequence: 1,
      type: "comment",
      content: "最早的人工问题（已读）",
      actor_kind: "human",
      actor_name: "测试用户",
      created_at: hoursAgo(2),
    },
    {
      id: "evt-proof-old-reply",
      sequence: 2,
      type: "comment",
      content: "更早的自动回复（已读）",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      created_at: hoursAgo(2),
    },
    {
      id: "evt-proof-system",
      sequence: 3,
      type: "status_change",
      content: "系统唤醒前状态",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      created_at: hoursAgo(1),
    },
    {
      id: "evt-proof-human-request",
      sequence: 4,
      type: "comment",
      content: "人工追问：请检查磁盘并给结论",
      actor_kind: "human",
      actor_name: "测试用户",
      created_at: hoursAgo(1),
    },
    {
      id: "evt-proof-human-reply",
      sequence: 5,
      type: "comment",
      content: "人工轮次的 Agent 回复：磁盘还剩 18%，建议清理缓存。",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      created_at: minutesAgo(40),
    },
    {
      id: "evt-proof-auto-run",
      sequence: 6,
      type: "comment",
      content: "自动定时运行后续报告：缓存目录又增长了。",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      created_at: minutesAgo(30),
    },
    {
      id: "evt-proof-auto-new",
      sequence: 7,
      type: "finding",
      content: "系统触发的后续新消息（不应被误清）。",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      created_at: minutesAgo(20),
    },
    {
      id: "evt-proof-auto-latest",
      sequence: 8,
      type: "status_change",
      content: "自动轮次已结束",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      created_at: minutesAgo(10),
    },
  ];
  events["muted-approval"] = [
    {
      id: "evt-approval-human",
      sequence: 1,
      type: "comment",
      content: "请执行清理脚本",
      actor_kind: "human",
      actor_name: "测试用户",
      created_at: minutesAgo(15),
    },
    {
      id: "evt-approval-reply",
      sequence: 2,
      type: "comment",
      content: "脚本已准备好，等待人工放行。",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      created_at: minutesAgo(14),
    },
  ];
  events["muted-human-running"] = [
    {
      id: "evt-running-human",
      sequence: 1,
      type: "comment",
      content: "手动立即执行检查",
      actor_kind: "human",
      actor_name: "测试用户",
      created_at: minutesAgo(2),
    },
  ];
  events["normal-human-queued"] = [
    {
      id: "evt-normal-human",
      sequence: 1,
      type: "comment",
      content: "非静音卡的人工排队请求",
      actor_kind: "human",
      actor_name: "测试用户",
      created_at: minutesAgo(5),
    },
  ];
}
function details(id) {
  const card = cards.find((x) => x.id === id);
  if (!card) return null;
  return {
    card: {
      ...card,
      builtin_agent_enabled: card.builtin_agent_enabled !== false,
    },
    timeline: events[id] || [],
    current_attempt: card.current_attempt_status
      ? {
          id: "attempt-running",
          turn_id: "turn-running",
          source_event_id: "event-3",
          attempt_number: 1,
          reason: "initial",
          status: card.current_attempt_status,
          current_stage: "分析错误日志",
          created_at: now(),
          started_at:
            card.current_attempt_started_at ||
            new Date(Date.now() - 32000).toISOString(),
        }
      : null,
    pending_turns: cardPendingTurns[id] || [],
    attempt_history:
      id === "todo-1"
        ? [
            {
              id: "attempt-failed",
              turn_id: "turn-failed",
              source_event_id: "event-8",
              attempt_number: 1,
              reason: "initial",
              status: "failed",
              error_summary: "远程节点暂时不可用",
              can_retry: true,
              created_at: hoursAgo(5),
              started_at: hoursAgo(5),
              finished_at: hoursAgo(4.9),
            },
            {
              id: "attempt-completed",
              turn_id: "turn-completed",
              source_event_id: "event-9",
              attempt_number: 1,
              reason: "initial",
              status: "completed",
              result_summary: "**上一轮日志检查完成**\n\n没有发现新的错误。",
              can_retry: false,
              created_at: hoursAgo(1),
              started_at: hoursAgo(1),
              finished_at: hoursAgo(0.9),
            },
            {
              id: "attempt-schedule-history",
              turn_id: "turn-schedule-history",
              attempt_number: 1,
              reason: "initial",
              status: "completed",
              result_summary: "巡检完成",
              can_retry: false,
              created_at: hoursAgo(2),
              started_at: hoursAgo(2),
              finished_at: hoursAgo(1.9),
            },
          ]
        : [],
    schedules: card.kind === "ongoing" ? cardSchedules[id] || [] : [],
    health: card.health || "unknown",
    last_checkin: id === "ongoing-1" ? events[id][0] : null,
    has_more_before: (events[id] || []).length > 50,
  };
}
http
  .createServer(async (req, res) => {
    const url = new URL(req.url || "/", "http://localhost");
    const p = url.pathname;
    try {
      if (p.startsWith("/api/v1")) {
        const route = p.slice(7);
        if (route === "/notifications/preferences") {
          if (req.method === "PUT") {
            const input = await body(req);
            todoNotificationDefault = Boolean(
              input?.todo_completion_notifications_enabled,
            );
          }
          return data(res, {
            todo_completion_notifications_enabled: todoNotificationDefault,
          });
        }
        if (route === "/me") return data(res, session);
        if (process.env.MUTED_FOCUS_PROOF === "1" && route === `/projects/${project.id}/recent-chats`) {
          const cardID = "muted-human-unread";
          const last = events[cardID].findLast((event) => event.actor_kind === "human");
          return data(res, [{
            card_id: cardID,
            message_id: last.id,
            sequence: last.sequence,
            preview: last.content,
            occurred_at: last.created_at,
          }]);
        }
        if (route === "/workspaces" && req.method === "GET")
          return data(res, workspaces);
        const workspaceSwitch = route.match(/^\/workspaces\/([^/]+)\/switch$/);
        if (workspaceSwitch && req.method === "POST") {
          const workspace = workspaces.find(
            (item) => item.id === workspaceSwitch[1],
          );
          if (!workspace) return failure(res);
          session.workspace = { id: workspace.id, name: workspace.name };
          session.role = workspace.role;
          return data(res, session);
        }
        if (route === "/auth/methods")
          return data(res, { password: true, providers: [] });
        if (
          route === "/__fixture/fail-next-discussion" &&
          req.method === "POST"
        ) {
          failNextDiscussionCreate = true;
          return data(res, { ok: true });
        }
        if (route === "/projects" && req.method === "GET")
          return data(res, projects);
        if (route === "/projects" && req.method === "POST") {
          return data(
            res,
            { ...project, ...(await body(req)), id: "project-new" },
            201,
          );
        }
        if (route === `/projects/${project.id}` && req.method === "PATCH") {
          Object.assign(project, await body(req));
          return data(res, project);
        }
        if (route === "/__fixture/overview-mode" && req.method === "POST") {
          const input = await body(req);
          overviewMode =
            typeof input?.mode === "string" ? input.mode : "mixed";
          return data(res, { mode: overviewMode });
        }
        if (route === "/__fixture/overview-requests" && req.method === "GET") {
          return data(res, { count: overviewRequestCount });
        }
        if (route === "/__fixture/overview-refresh" && req.method === "GET") {
          return data(res, {
            count: overviewRefreshCount,
            generation: overviewRefreshGeneration,
            in_flight: overviewRefreshInFlight,
            error: overviewRefreshError,
            last_failure: overviewRefreshLastFailure,
          });
        }
        if (route === "/__fixture/overview-refresh" && req.method === "POST") {
          const input = (await body(req)) ?? {};
          if (input.reset) {
            overviewRefreshCount = 0;
            overviewRefreshGeneration = 0;
            overviewRefreshInFlight = false;
            overviewRefreshError = "";
            overviewRefreshLastFailure = "";
          }
          if (typeof input.error === "string") overviewRefreshError = input.error;
          return data(res, {
            count: overviewRefreshCount,
            generation: overviewRefreshGeneration,
            in_flight: overviewRefreshInFlight,
            error: overviewRefreshError,
          });
        }
        const overviewRefreshPath = route.match(
          /^\/projects\/([^/]+)\/overview\/refresh$/,
        );
        if (overviewRefreshPath && req.method === "POST") {
          // 显式写入口：GET/打开页面/轮询都不经过这里，只有主动点刷新才会 +1。
          overviewRefreshCount += 1;
          if (overviewRefreshError === "no_model") {
            return data(
              res,
              {
                error: {
                  code: "overview_no_model",
                  message: "当前工作区没有可用的模型路由",
                },
              },
              409,
            );
          }
          if (overviewRefreshInFlight) {
            // 同一项目已经有生成在途：只回在途事实，不排队也不重复生成。
            return data(res, { status: "in_flight" }, 202);
          }
          overviewRefreshInFlight = true;
          setTimeout(() => {
            overviewRefreshInFlight = false;
            if (overviewRefreshError === "failed") {
              // 生成失败也要结束忙态，并让页面能从 last_attempt 给出失败原因。
              overviewRefreshLastFailure = "model_error";
              return;
            }
            overviewRefreshGeneration += 1;
          }, 600);
          return data(res, { status: "started" }, 202);
        }
        const overviewPath = route.match(/^\/projects\/([^/]+)\/overview$/);
        if (overviewPath && req.method === "GET") {
          overviewRequestCount += 1;
          const payload = mockOverview(overviewPath[1]);
          // 真实在途事实单独给出：页面不能用 refreshing 当忙态。
          payload.refresh = overviewRefreshFacts();
          return data(res, payload);
        }
        const activityAgents = [
          {
            id: "11111111-1111-4111-8111-111111111111",
            name: "Cycle Agent",
            kind: "cycle_agent",
          },
          {
            id: "22222222-2222-4222-8222-222222222222",
            name: "Codex",
            kind: "oauth_client",
          },
          {
            id: "33333333-3333-4333-8333-333333333333",
            name: "Claude Code",
            kind: "oauth_client",
          },
        ];
        const agentsPath = route.match(
          /^\/projects\/([^/]+)\/activity\/agents$/,
        );
        if (agentsPath && req.method === "GET")
          return data(res, activityAgents);
        const activityPath = route.match(/^\/projects\/([^/]+)\/activity$/);
        if (activityPath && req.method === "GET") {
          const sourceID = url.searchParams.get("source_id");
          const items =
            activityPath[1] === project.id
              ? [
                  {
                    id: "activity-cycle",
                    card_id: "todo-1",
                    card_title: "检查 RN 服务器异常日志",
                    card_kind: "todo",
                    activity_type: "attempt",
                    status: "running",
                    content: "Cycle 正在检查日志",
                    source_id: activityAgents[0].id,
                    source_kind: "cycle_agent",
                    actor_name: "Cycle Agent",
                    occurred_at: now(),
                  },
                  {
                    id: "activity-codex",
                    card_id: "ongoing-1",
                    card_title: "每天检查服务器健康",
                    card_kind: "ongoing",
                    activity_type: "event",
                    status: "checkin",
                    content: "Codex 已完成巡检",
                    source_id: activityAgents[1].id,
                    source_kind: "oauth_client",
                    actor_name: "Codex",
                    occurred_at: hoursAgo(1),
                  },
                ]
              : [];
          return data(
            res,
            items
              .filter((item) => !sourceID || item.source_id === sourceID)
              .slice(0, Number(url.searchParams.get("limit") || 60)),
          );
        }
        const projectSchedules = route.match(
          /^\/projects\/([^/]+)\/schedules$/,
        );
        if (projectSchedules && req.method === "GET") {
          return data(
            res,
            cards
              .filter(
                (card) =>
                  card.project_id === projectSchedules[1] &&
                  card.kind === "ongoing",
              )
              .flatMap((card) =>
                details(card.id).schedules.map((schedule) => ({
                  ...schedule,
                  card_id: card.id,
                  card_title: card.title,
                  ongoing_state: card.ongoing_state,
                })),
              ),
          );
        }
        const mainDiscussion = route.match(
          /^\/projects\/([^/]+)\/main-discussion$/,
        );
        if (mainDiscussion && (req.method === "GET" || req.method === "POST")) {
          const projectID = decodeURIComponent(mainDiscussion[1]);
          let card = cards.find(
            (item) => item.project_id === projectID && item.main_chat,
          );
          if (!card && req.method === "POST") {
            card = {
              id: "main-" + projectID,
              project_id: projectID,
              kind: "discussion",
              title: "主聊天",
              description: "项目的主聊天。",
              discussion_state: "active",
              pinned_at: now(),
              main_chat: true,
              created_at: now(),
              updated_at: now(),
            };
            cards.unshift(card);
            events[card.id] = [];
          }
          if (!card) return failure(res);
          return data(
            res,
            { ...card, builtin_agent_enabled: card.builtin_agent_enabled !== false },
            req.method === "POST" ? 201 : 200,
          );
        }
        const projectCards = route.match(/^\/projects\/([^/]+)\/cards$/);
        if (projectCards && req.method === "GET") {
          return data(
            res,
            cards
              .filter((card) => card.project_id === projectCards[1])
              .map((card) => ({
                ...card,
                builtin_agent_enabled: card.builtin_agent_enabled !== false,
              })),
          );
        }
        const projectDoneCards = route.match(/^\/projects\/([^/]+)\/cards\/done$/);
        if (projectDoneCards && req.method === "GET") {
          const limit = Number(url.searchParams.get("limit") || 30);
          const offset = Number(url.searchParams.get("offset") || 0);
          const doneList = cards.filter(
            (card) =>
              card.project_id === projectDoneCards[1] &&
              card.kind === "todo" &&
              card.todo_state === "done",
          );
          const paged = doneList.slice(offset, offset + limit);
          return data(res, {
            cards: paged,
            total_count: doneList.length,
            has_more: offset + paged.length < doneList.length,
          });
        }
        if (
          route === `/projects/${project.id}/discussions` &&
          req.method === "POST"
        ) {
          if (failNextDiscussionCreate) {
            failNextDiscussionCreate = false;
            return data(
              res,
              {
                error: {
                  code: "fixture_discussion_create_failure",
                  message: "模拟 Discussion 创建失败",
                },
              },
              503,
            );
          }
          const input = await body(req).catch(() => ({}));
          const card = {
            id: "discussion-" + Date.now(),
            project_id: project.id,
            kind: "discussion",
            title: "",
            description: "",
            discussion_state: "active",
            builtin_agent_enabled: input.builtin_agent_enabled !== false,
            created_at: now(),
            updated_at: now(),
          };
          cards.unshift(card);
          events[card.id] = [];
          failFirstComment.add(card.id);
          return data(res, card, 201);
        }
        if (
          route === `/projects/${project.id}/todos` &&
          req.method === "POST"
        ) {
          const input = await body(req);
          const card = {
            id: "todo-" + Date.now(),
            project_id: project.id,
            kind: "todo",
            title: input.title,
            description: input.description || "",
            todo_state: input.auto_start ? "working" : "todo",
            current_attempt_status: input.auto_start ? "running" : undefined,
            builtin_agent_enabled: input.builtin_agent_enabled !== false,
            created_at: now(),
            updated_at: now(),
          };
          cards.unshift(card);
          events[card.id] = input.auto_start
            ? [
                {
                  id: "event-" + ++seq,
                  sequence: seq,
                  type: "status_change",
                  content: "todo -> working",
                  actor_kind: "cycle_agent",
                  actor_name: "Cycle",
                  created_at: now(),
                },
              ]
            : [];
          return data(res, card, 201);
        }
        const cardMatch = route.match(/^\/cards\/([^/]+)(?:\/(.*))?$/);
        if (cardMatch) {
          const [, id, rest] = cardMatch;
          const card = cards.find((x) => x.id === id);
          if (!card) return failure(res);
          if (rest === "device-usage") {
            const offset = url.searchParams.has("cursor") ? 20 : 0;
            const entries = deviceUsageSamples(id);
            return data(res, { items: entries.slice(offset, offset + 20), ...(entries.length > offset + 20 ? { next_cursor: "demo-older" } : {}) });
          }
          if (rest === "stream") {
            res.writeHead(200, {
              "Content-Type": "text/event-stream",
              "Cache-Control": "no-cache",
              Connection: "keep-alive",
            });
            res.write(": connected\n\n");
            if (id === "todo-1") {
              const send = (event, obj) =>
                res.write(`event: ${event}\ndata: ${JSON.stringify(obj)}\n\n`);
              if (process.env.MOCK_STREAM_SCENARIO === "live-handoff") {
                // 收尾交接场景：流式预览 → 正式消息落库 → Attempt 收尾。
                // 只在该环境变量开启时生效，默认 fixture 行为保持不变。
                const attemptID = "attempt-running";
                const replyID = "preview-live";
                const finalText =
                  "日志已核对：最近 24 小时没有新的错误，容器重启记录与预期一致。";
                const trailing = Number(
                  process.env.MOCK_HANDOFF_TRAILING_EVENTS || 0,
                );
                const persistedPreview =
                  process.env.MOCK_HANDOFF_PERSIST_PREVIEW === "1";
                const previewEventID = "event-preview-live";
                const appendPreviewRow = (content, seqValue) => {
                  const rows = events["todo-1"];
                  const existing = rows.find(
                    (item) => item.id === previewEventID,
                  );
                  const message = {
                    type: "text",
                    content,
                    preview_id: replyID,
                    preview: true,
                  };
                  if (existing) {
                    existing.content = content;
                    existing.message = message;
                    return seqValue;
                  }
                  const sequence = seqValue;
                  rows.push({
                    id: previewEventID,
                    sequence,
                    attempt_id: attemptID,
                    type: "message",
                    actor_kind: "cycle_agent",
                    actor_name: "Cycle Agent",
                    content,
                    message,
                    created_at: now(),
                  });
                  return sequence;
                };
                const timers = [
                  setTimeout(
                    () =>
                      send("attempt.started", {
                        attempt_id: attemptID,
                        started_at: new Date(Date.now() - 35000).toISOString(),
                      }),
                    300,
                  ),
                  setTimeout(() => {
                    if (persistedPreview) {
                      const sequence = appendPreviewRow("日志已核对：", ++seq);
                      send("event.created", { sequence });
                    }
                    send("reply.preview", {
                      attempt_id: attemptID,
                      reply_id: replyID,
                      order: 1,
                      text: "日志已核对：",
                    });
                  }, 800),
                  setTimeout(
                    () => {
                      if (persistedPreview) appendPreviewRow(finalText, 0);
                      send("reply.preview", {
                        attempt_id: attemptID,
                        reply_id: replyID,
                        order: 1,
                        text: finalText,
                      });
                    },
                    1400,
                  ),
                  setTimeout(() => {
                    const eventID = "event-live-final";
                    // 真实后端可能不回显 preview_id：此时前端只能靠 reply.committed 的 event_id 绑定原位。
                    const finalMessage =
                      process.env.MOCK_HANDOFF_FINAL_WITHOUT_PREVIEW_ID === "1"
                        ? {
                            type: "text",
                            content: finalText,
                            preview: false,
                            end_turn: true,
                          }
                        : {
                            type: "text",
                            content: finalText,
                            preview_id: replyID,
                            preview: false,
                            end_turn: true,
                          };
                    const previewRow = events["todo-1"].find(
                      (item) => item.id === previewEventID,
                    );
                    // 本批新事件先落地时，正式消息就不是这一批里的第一条，会被逐条放出节奏推迟。
                    if (process.env.MOCK_HANDOFF_TRAILING_BEFORE === "1") {
                      for (let index = 0; index < trailing; index += 1) {
                        events["todo-1"].push({
                          id: `event-trailing-${index}`,
                          sequence: ++seq,
                          attempt_id: attemptID,
                          type: "progress",
                          actor_kind: "cycle_agent",
                          actor_name: "Cycle Agent",
                          content: `收尾步骤 ${index + 1}`,
                          created_at: now(),
                        });
                      }
                    }
                    if (previewRow) {
                      // 与真实服务端一致：正式提交原地更新同一事件并移除 preview 标记。
                      previewRow.content = finalText;
                      previewRow.message = finalMessage;
                    } else {
                      events["todo-1"].push({
                        id: eventID,
                        sequence: ++seq,
                        attempt_id: attemptID,
                        type: "message",
                        actor_kind: "cycle_agent",
                        actor_name: "Cycle Agent",
                        content: finalText,
                        message: finalMessage,
                        created_at: now(),
                      });
                    }
                    for (let index = 0; index < trailing; index += 1) {
                      events["todo-1"].push({
                        id: `event-trailing-${index}`,
                        sequence: ++seq,
                        attempt_id: attemptID,
                        type: "progress",
                        actor_kind: "cycle_agent",
                        actor_name: "Cycle Agent",
                        content: `收尾步骤 ${index + 1}`,
                        created_at: now(),
                      });
                    }
                    if (process.env.MOCK_HANDOFF_SKIP_COMMITTED !== "1") {
                      send("reply.committed", {
                        attempt_id: attemptID,
                        reply_id: replyID,
                        event_id: previewRow ? previewEventID : eventID,
                      });
                    }
                  }, 1800),
                  setTimeout(
                    () =>
                      send("attempt.replied", {
                        attempt_id: attemptID,
                        replied: true,
                      }),
                    2000,
                  ),
                  setTimeout(() => {
                    const card = cards.find((x) => x.id === id);
                    if (card) card.current_attempt_status = "completed";
                    send("attempt.finished", { attempt_id: attemptID });
                  }, 2300),
                  setTimeout(() => {
                    if (process.env.MOCK_HANDOFF_NEXT_ATTEMPT !== "1") return;
                    const card = cards.find((x) => x.id === id);
                    if (card) card.current_attempt_status = "running";
                    send("attempt.started", {
                      attempt_id: "attempt-next",
                      started_at: new Date().toISOString(),
                    });
                  }, 3000),
                ];
                req.on("close", () => timers.forEach(clearTimeout));
                return;
              }
              if (process.env.MOCK_SCROLL_SCENARIO === "arrivals") {
                // 翻看历史时下方来新消息：按固定节奏把消息追加到时间线，并用 event.created 通知前端刷新。
                // 仅在显式开启时生效，默认 fixture 行为保持不变。
                const arrivalDelay = Number(
                  process.env.MOCK_SCROLL_ARRIVAL_DELAY_MS || 2000,
                );
                const arrivalGap = Number(
                  process.env.MOCK_SCROLL_ARRIVAL_GAP_MS || 400,
                );
                const arrivalCount = Number(
                  process.env.MOCK_SCROLL_ARRIVALS || 2,
                );
                let pushed = 0;
                const pushArrival = () => {
                  if (res.writableEnded) return;
                  pushed += 1;
                  const content = `新到的回复 ${pushed}：这是刚刚到达、位于时间线最底部的新消息。`;
                  const arrival = {
                    id: `event-scroll-arrival-${pushed}`,
                    sequence: ++seq,
                    type: "message",
                    content,
                    actor_kind: "cycle_agent",
                    actor_name: "Cycle Agent",
                    created_at: now(),
                    message: { type: "text", content, end_turn: true },
                  };
                  events["todo-1"].push(arrival);
                  send("event.created", {
                    card_id: "todo-1",
                    event_id: arrival.id,
                  });
                  if (pushed < arrivalCount) {
                    setTimeout(pushArrival, arrivalGap);
                  }
                };
                const arrivalTimer = setTimeout(pushArrival, arrivalDelay);
                req.on("close", () => clearTimeout(arrivalTimer));
                return;
              }
              const timers = [
                setTimeout(
                  () =>
                    send("attempt.started", {
                      attempt_id: "attempt-running",
                      started_at: new Date(Date.now() - 35000).toISOString(),
                    }),
                  500,
                ),
                setTimeout(
                  () =>
                    send("reply.preview", {
                      attempt_id: "attempt-running",
                      reply_id: "preview-logs", order: 0,
                      text: "正在读取 RN 服务器日志。",
                    }),
                  1100,
                ),
                setTimeout(
                  () =>
                    send("reply.preview", {
                      attempt_id: "attempt-running",
                      reply_id: "preview-logs", order: 0,
                      text: "正在读取 RN 服务器日志。\n\n已定位 Docker 容器的错误记录。",
                    }),
                  1600,
                ),
              ];
              req.on("close", () => timers.forEach(clearTimeout));
            }
            return;
          }
          if (!rest && req.method === "GET") {
            if (
              process.env.MOCK_STREAM_SCENARIO === "live-handoff" &&
              id === "todo-1"
            ) {
              detailReads += 1;
              const delay = Number(
                process.env.MOCK_HANDOFF_DETAIL_DELAY_MS || 0,
              );
              if (detailReads > 1 && delay > 0) {
                await new Promise((resolve) => setTimeout(resolve, delay));
              }
            }
            return data(res, details(id));
          }
          if (rest === "timeline" && req.method === "GET") {
            const beforeSeq = Number(
              url.searchParams.get("before_sequence") || Number.MAX_SAFE_INTEGER,
            );
            const limit = Number(url.searchParams.get("limit") || 50);
            const allEvents = (events[id] || []).filter(
              (item) => (item.sequence || 0) < beforeSeq,
            );
            const hasMoreBefore = allEvents.length > limit;
            const slice = hasMoreBefore
              ? allEvents.slice(allEvents.length - limit)
              : allEvents;
            return data(res, {
              timeline: slice,
              has_more_before: hasMoreBefore,
              oldest_sequence: slice.length > 0 ? slice[0].sequence : 0,
            });
          }
          if (!rest && req.method === "PATCH") {
            Object.assign(card, await body(req));
            return data(res, card);
          }
          if (rest === "pin" && req.method === "POST") {
            const input = await body(req);
            card.pinned_at = input.pinned ? now() : undefined;
            card.updated_at = now();
            return data(res, card);
          }
          if (rest === "notifications" && req.method === "POST") {
            const input = await body(req);
            // 同一端点同时承载静音与待办通知覆盖；缺省字段不覆盖已有值。
            if (typeof input.muted === "boolean") {
              card.notifications_muted = input.muted;
            }
            if (
              input.todo_notification_mode === "default" ||
              input.todo_notification_mode === "on" ||
              input.todo_notification_mode === "off"
            ) {
              card.todo_notification_mode =
                input.todo_notification_mode === "default"
                  ? undefined
                  : input.todo_notification_mode;
            }
            card.updated_at = now();
            return data(res, card);
          }
          if (rest === "model-route" && req.method === "POST") {
            const input = await body(req);
            // 与真实服务端保持一致：卡上没有覆盖时该字段不出现在响应里，
            // 前端不能把「字段缺失」理解为「沿用上一次别的会话的选择」。
            card.preferred_model_route_id =
              input.preferred_model_route_id || undefined;
            card.updated_at = now();
            return data(res, card);
          }
          if (rest === "builtin-agent" && req.method === "PUT") {
            const input = await body(req);
            if (typeof input.enabled !== "boolean") {
              return data(
                res,
                {
                  error: {
                    code: "invalid_builtin_agent_enabled",
                    message: "enabled is required.",
                  },
                },
                400,
              );
            }
            card.builtin_agent_enabled = input.enabled;
            card.updated_at = now();
            return data(res, {
              ...card,
              builtin_agent_enabled: card.builtin_agent_enabled !== false,
            });
          }
          if (!rest && req.method === "DELETE") {
            cards.splice(cards.indexOf(card), 1);
            return data(res, null, 204);
          }
          if (rest === "move" && req.method === "POST") {
            const input = await body(req);
            const old = card.todo_state;
            card.todo_state = input.state;
            events[id].push({
              id: "event-" + ++seq,
              sequence: seq,
              type: "status_change",
              actor_kind: "human",
              actor_name: "测试用户",
              content: old + " -> " + input.state,
              created_at: now(),
            });
            return data(res, card);
          }
          if (rest === "discussion-state" && req.method === "POST") {
            card.discussion_state = "archived";
            return data(res, card);
          }
          if (rest === "read" && req.method === "POST") {
            const list = events[id] || [];
            const latestSeq = list.reduce(
              (max, item) => Math.max(max, item.sequence || 0),
              0,
            );
            if (process.env.MUTED_FOCUS_PROOF === "1") {
              const rawUpTo = Number(url.searchParams.get("up_to_sequence") || 0);
              const upTo =
                Number.isFinite(rawUpTo) && rawUpTo > 0
                  ? Math.min(latestSeq, rawUpTo)
                  : latestSeq;
              card.last_read_message_sequence = upTo;
              card.marked_unread = false;
              const humanSeq = card.unread_human_reply_sequence || 0;
              if (humanSeq > 0 && upTo >= humanSeq) {
                delete card.unread_human_reply_event_id;
                delete card.unread_human_reply_sequence;
              }
              card.unread = latestSeq > upTo;
              return data(res, {
                last_read_message_sequence: upTo,
                marked_unread: false,
                unread: card.unread,
              });
            }
            card.last_read_message_sequence = latestSeq;
            card.marked_unread = false;
            card.unread = false;
            return data(res, {
              last_read_message_sequence: latestSeq,
              marked_unread: false,
              unread: false,
            });
          }
          if (rest === "unread" && req.method === "POST") {
            const lastReadSeq = card.last_read_message_sequence || 0;
            card.marked_unread = true;
            card.unread = true;
            return data(res, {
              last_read_message_sequence: lastReadSeq,
              marked_unread: true,
              unread: true,
            });
          }
          if (rest === "ongoing-state" && req.method === "POST") {
            card.ongoing_state = (await body(req)).state;
            return data(res, card);
          }
          if (rest === "start" && req.method === "POST") {
            if (card.kind === "todo" && card.todo_state === "todo") {
              card.todo_state = "working";
            }
            card.current_attempt_status = "running";
            card.updated_at = now();
            events[id] = events[id] || [];
            events[id].push({
              id: "event-" + ++seq,
              sequence: seq,
              type: "status_change",
              content: "todo -> working",
              actor_kind: "cycle_agent",
              actor_name: "Cycle",
              created_at: now(),
            });
            return data(
              res,
              { turn_id: "turn-start-" + Date.now(), reused: false },
              201,
            );
          }
          if (rest === "comments" && req.method === "POST") {
            const input = await body(req);
            if (failFirstComment.delete(id)) {
              return data(
                res,
                {
                  error: {
                    code: "fixture_first_message_failure",
                    message: "模拟首条消息网络失败，请重试",
                  },
                },
                503,
              );
            }
            for (const item of events[id] || []) {
              if (item.tool_approval?.status === "pending") {
                item.tool_approval.status = "superseded";
                item.tool_approval.resolution_comment = "已有后续新对话，旧审批已自动失效";
                item.tool_approval.resolved_at = now();
              }
            }
            card.pending_tool_approval_count = 0;
            const eventID = "event-" + ++seq;
            const turnID = "turn-" + seq;
            events[id].push({
              id: eventID,
              sequence: seq,
              type: "comment",
              content: input.content,
              actor_kind: "human",
              actor_name: "测试用户",
              created_at: now(),
            });
            if (
              card.builtin_agent_enabled === false ||
              settings.builtin_agent_enabled === false ||
              settings.builtin_agent_runtime_enabled === false
            ) {
              cardPendingTurns[id] = [
                ...(cardPendingTurns[id] || []),
                {
                  id: turnID,
                  sequence: seq,
                  source: "human",
                  dispatch_mode: input.dispatch_mode || "enqueue",
                  source_event_id: eventID,
                  content: input.content,
                  created_at: now(),
                },
              ];
            }
            return data(
              res,
              { event_id: eventID, turn_id: turnID },
              201,
            );
          }
          if (rest === "reply" && req.method === "POST") {
            const input = await body(req);
            const eventID = "event-" + ++seq;
            events[id].push({
              id: eventID,
              sequence: seq,
              type: "comment",
              content: input.content,
              actor_kind: "human",
              actor_name: "测试用户",
              created_at: now(),
            });
            const turnID = "turn-demo-" + seq;
            if (
              card.builtin_agent_enabled === false ||
              settings.builtin_agent_enabled === false ||
              settings.builtin_agent_runtime_enabled === false
            ) {
              cardPendingTurns[id] = [
                ...(cardPendingTurns[id] || []),
                {
                  id: turnID,
                  sequence: seq,
                  source: "human",
                  dispatch_mode: input.dispatch_mode || "enqueue",
                  source_event_id: eventID,
                  content: input.content,
                  created_at: now(),
                },
              ];
            }
            return data(res, { event_id: eventID, turn_id: turnID }, 201);
          }
          if (rest?.startsWith("tool-approvals/") && rest.endsWith("/resolve") && req.method === "POST") {
            const approvalID = rest.split("/")[1];
            const input = await body(req);
            const ev = (events[id] || []).find((e) => e.tool_approval?.id === approvalID);
            if (ev && ev.tool_approval) {
              ev.tool_approval.status = input.action === "reject" ? "rejected" : "approved";
              ev.tool_approval.resolution_comment = input.comment || "";
              ev.tool_approval.resolved_at = now();
            }
            return data(res, {
              approval: ev?.tool_approval,
              turn_id: "turn-demo",
            });
          }
          if (rest === "schedules" && req.method === "POST") {
            const created = {
              id: "schedule-" + Date.now(),
              ...(await body(req)),
              enabled: true,
              next_trigger_at: now(),
            };
            if (scheduleVariant) {
              created.next_trigger_at = nextFixtureTrigger(created.hour, created.minute);
            }
            cardSchedules[id] = [...(cardSchedules[id] || []), created];
            return data(res, created, 201);
          }
          if (rest?.startsWith("schedules/")) {
            const scheduleID = rest.slice("schedules/".length);
            const list = cardSchedules[id] || [];
            const index = list.findIndex((item) => item.id === scheduleID);
            if (index === -1) return failure(res);
            if (req.method === "DELETE") {
              cardSchedules[id] = list.filter((item) => item.id !== scheduleID);
              res.writeHead(204, { "Cache-Control": "no-store" });
              res.end();
              return;
            }
            if (req.method === "PUT") {
              const updated = {
                ...list[index],
                ...(await body(req)),
                id: scheduleID,
              };
              if (scheduleVariant) {
                updated.next_trigger_at = nextFixtureTrigger(updated.hour, updated.minute);
              }
              list[index] = updated;
              return data(res, updated, 200);
            }
          }
          if (rest && !rest.startsWith("watchers/") && rest.includes("/cancel"))
            return data(res, {});
          if (rest?.includes("/retry")) {
            if (
              card.builtin_agent_enabled === false ||
              settings.builtin_agent_enabled === false ||
              settings.builtin_agent_runtime_enabled === false
            ) {
              return data(
                res,
                {
                  error: {
                    code: "builtin_agent_disabled",
                    message: "Built-in Cycle Agent is disabled for this card.",
                  },
                },
                409,
              );
            }
            return data(res, { attempt_id: "attempt-retry-demo" });
          }
        }
        if (route === "/agent/status") {
          const runtimeEnabled = settings.builtin_agent_runtime_enabled !== false;
          const workspaceEnabled = settings.builtin_agent_enabled !== false;
          return data(res, {
            model_configured: settings.routes.some((route) => route.enabled),
            builtin_agent_enabled: workspaceEnabled && runtimeEnabled,
            builtin_agent_runtime_enabled: runtimeEnabled,
          });
        }
        if (route === "/agent/builtin-agent" && req.method === "PUT") {
          const input = await body(req);
          settings = {
            ...settings,
            builtin_agent_enabled: Boolean(input.enabled),
          };
          return data(res, settings);
        }
        if (route === "/agent/api-credentials") {
          if (req.method === "GET")
            return data(res, settings.api_credentials || []);
          if (req.method === "POST") {
            const input = await body(req);
            const baseURL = String(input.base_url || "")
              .trim()
              .replace(/\/+$/, "");
            let defaultName = baseURL;
            try {
              defaultName = new URL(baseURL).hostname || baseURL;
            } catch {}
            const created = {
              id: "00000000-0000-4000-8000-" + String(Date.now()).slice(-12),
              name: String(input.name || "").trim() || defaultName,
              base_url: baseURL,
              api_key_env: String(input.api_key_env || "").trim(),
              api_key_configured: Boolean(
                String(input.api_key || "").trim() ||
                  String(input.api_key_env || "").trim(),
              ),
            };
            settings.api_credentials = [
              ...(settings.api_credentials || []),
              created,
            ];
            return data(res, created, 201);
          }
        }
        if (route.startsWith("/agent/api-credentials/")) {
          const credID = decodeURIComponent(route.split("/").at(-1));
          const list = settings.api_credentials || [];
          const existing = list.find((c) => c.id === credID);
          if (!existing) return failure(res);
          if (req.method === "DELETE") {
            settings.api_credentials = list.filter((c) => c.id !== credID);
            settings.routes = (settings.routes || []).filter(
              (r) => r.api_credential_id !== credID,
            );
            return data(res, null, 204);
          }
          if (req.method === "PUT") {
            const input = await body(req);
            const baseURL = String(input.base_url || existing.base_url)
              .trim()
              .replace(/\/+$/, "");
            existing.base_url = baseURL;
            if (String(input.name || "").trim()) {
              existing.name = String(input.name).trim();
            }
            if (input.clear_api_key) {
              existing.api_key_configured = false;
              existing.api_key_env = "";
            } else if (String(input.api_key || "").trim()) {
              existing.api_key_configured = true;
            }
            settings.routes = (settings.routes || []).map((r) =>
              r.api_credential_id === credID
                ? {
                    ...r,
                    api_credential_name: existing.name,
                    provider_base_url: existing.base_url,
                    api_key_configured: existing.api_key_configured,
                    api_key_env: existing.api_key_env,
                  }
                : r,
            );
            return data(res, existing);
          }
        }
        if (route === "/agent/settings") {
          if (req.method === "PUT") {
            const incoming = await body(req);
            const creds = [...(settings.api_credentials || [])];
            const nextRoutes = (incoming.routes || []).map((r) => {
              if ((r.provider_type || "openai_compatible") !== "openai_compatible")
                return r;
              const normalizedURL = String(r.provider_base_url || "")
                .trim()
                .replace(/\/+$/, "");
              let cred =
                creds.find((c) => c.id === r.api_credential_id) ||
                creds.find((c) => c.base_url === normalizedURL);
              if (!cred && normalizedURL) {
                let host = normalizedURL;
                try {
                  host = new URL(normalizedURL).hostname || normalizedURL;
                } catch {}
                cred = {
                  id:
                    "00000000-0000-4000-8000-" +
                    String(Date.now() + Math.floor(Math.random() * 1000)).slice(
                      -12,
                    ),
                  name: host,
                  base_url: normalizedURL,
                  api_key_env: String(r.api_key_env || "").trim(),
                  api_key_configured: Boolean(
                    String(r.api_key || "").trim() ||
                      String(r.api_key_env || "").trim(),
                  ),
                };
                creds.push(cred);
              } else if (cred && String(r.api_key || "").trim()) {
                cred.api_key_configured = true;
              }
              // 夹具按新语义回填档位：手填优先（逗号分隔文本），其次上游声明，否则未知。
              const manualLevels = String(r.reasoning_levels_manual || "")
                .split(/[,，、;；\s]+/)
                .map((level) => level.trim().toLowerCase())
                .filter(Boolean);
              const declaredLevels =
                String(r.model || "") === "example-model-pro" ? ["low", "high"] : [];
              const effectiveLevels = manualLevels.length
                ? manualLevels
                : declaredLevels;
              return {
                ...r,
                api_credential_id: cred ? cred.id : r.api_credential_id,
                api_credential_name: cred ? cred.name : r.api_credential_name,
                provider_base_url: cred ? cred.base_url : normalizedURL,
                api_key_env: cred ? cred.api_key_env : r.api_key_env,
                api_key_configured: cred
                  ? cred.api_key_configured
                  : Boolean(r.api_key_configured),
                reasoning_levels: effectiveLevels,
                reasoning_levels_source: manualLevels.length
                  ? "manual"
                  : declaredLevels.length
                    ? "provider"
                    : "",
                reasoning_levels_manual: manualLevels,
              };
            });
            settings = {
              ...settings,
              ...incoming,
              api_credentials: creds,
              routes: nextRoutes,
            };
            return data(res, settings);
          }
          return data(res, settings);
        }
        if (route === "/agent/provider-models" && req.method === "POST") {
          return data(res, [
            { id: "example-model", name: "Example Model" },
            {
              // 普通服务明确声明了两档：自动识别可直接采用。
              id: "example-model-pro",
              name: "Example Model Pro",
              reasoning_levels: ["low", "high"],
              reasoning_levels_source: "provider",
            },
            {
              // CPA 中转站的 /models 只给模型 ID，不给档位声明。
              id: "deepseek-v4.1-flash",
              name: "DeepSeek V4.1 Flash",
            },
            {
              // 旧内置档位表里的模型：上游同样不声明档位，升级后只能显示未知。
              id: "gpt-6.3-astra",
              name: "GPT 6.3 Astra",
            },
          ]);
        }
        if (route === "/agent/model-auth")
          return data(res, [
            {
              provider: "chatgpt",
              available: false,
              connected: false,
              accounts: [],
            },
            {
              provider: "grok",
              available: true,
              connected: false,
              accounts: [],
            },
          ]);
        if (route === "/agent/nexusdock/devices")
          return data(res, { available: true, connected: nexusConnected, devices: nexusConnected ? [
            { id: "node-rn", name: "RN Server", online: true, os: "linux", arch: "amd64", agent_version: "1.1.1" },
            { id: "node-mac", name: "MacBook Pro", online: true, os: "darwin", arch: "arm64", agent_version: "1.1.1" },
            { id: "node-win", name: "Office PC", online: false, os: "windows", arch: "amd64", agent_version: "1.1.0" },
          ] : [] });
        if (route === "/agent/nexusdock/fleet")
          return data(res, {
            available: true,
            connected: nexusConnected,
            devices: nexusConnected
              ? [
                  {
                    id: "node-rn",
                    name: "RN Server",
                    online: true,
                    os: "linux",
                    arch: "amd64",
                    agent_version: "1.1.1",
                    capabilities: ["exec_command", "file_edit"],
                    plugins: [
                      {
                        name: "cloudflare",
                        version: "1.2.0",
                        enabled: true,
                        description: "Cloudflare Workers、Pages 与 MCP 管理套件",
                        skills_count: 2,
                        mcp_count: 1,
                        format: "portable",
                      },
                      {
                        name: "context7",
                        version: "0.9.1",
                        enabled: true,
                        description: "实时文档检索与上下文增强插件",
                        skills_count: 0,
                        mcp_count: 1,
                        format: "portable",
                      },
                    ],
                    skills: [
                      {
                        name: "docker-ops",
                        description: "巡检与管理容器运行状态",
                        source_type: "managed",
                      },
                      {
                        name: "cloudflare",
                        description: "部署与诊断 Cloudflare Workers 与 KV/D1 资源",
                        source_type: "plugin",
                        plugin_name: "cloudflare",
                      },
                      {
                        name: "durable-objects",
                        description: "管理 Durable Objects 状态与迁移",
                        source_type: "plugin",
                        plugin_name: "cloudflare",
                      },
                      {
                        name: "team-standards",
                        description: "团队共享研发与发布检查清单",
                        source_type: "shared",
                      },
                    ],
                    dynamic_mcp: [
                      {
                        name: "plugin.cloudflare.cloudflare-api",
                        display_name: "cloudflare-api",
                        description: "Cloudflare API 管理接口",
                        status: "active",
                        tool_count: 14,
                        source_type: "plugin",
                        plugin_name: "cloudflare",
                      },
                      {
                        name: "plugin.context7.context7",
                        display_name: "context7",
                        description: "第三方库官方文档检索服务",
                        status: "active",
                        tool_count: 2,
                        source_type: "plugin",
                        plugin_name: "context7",
                      },
                      {
                        name: "bitwarden",
                        display_name: "Bitwarden",
                        description: "独立托管的凭据与密钥库 MCP 服务",
                        status: "active",
                        tool_count: 6,
                        source_type: "managed",
                      },
                    ],
                  },
                  {
                    id: "node-mac",
                    name: "MacBook Pro",
                    online: true,
                    os: "darwin",
                    arch: "arm64",
                    agent_version: "1.1.1",
                    capabilities: ["exec_command", "browser_open"],
                    skills: [],
                    dynamic_mcp: [],
                  },
                  {
                    id: "node-win",
                    name: "Office PC",
                    online: false,
                    os: "windows",
                    arch: "amd64",
                    agent_version: "1.1.0",
                    capabilities: [],
                    skills: [],
                    dynamic_mcp: [],
                  },
                ]
              : [],
          });
        if (route === "/agent/nexusdock") {
          if (req.method === "DELETE") nexusConnected = false;
          return data(res, { available: true, connected: nexusConnected });
        }
        if (route === "/agent/device-tool-guards") {
          return data(res, deviceToolGuards);
        }
        if (route === "/agent/tool-guard") {
          if (req.method === "GET") {
            return data(res, toolGuardSettings);
          }
          if (req.method === "PUT") {
            const input = await body(req);
            const mode = String(input.mode || "").trim();
            if (!["block_high_risk", "strict"].includes(mode)) {
              return data(
                res,
                {
                  error: {
                    code: "invalid_mode",
                    message: "mode must be block_high_risk or strict",
                  },
                },
                400,
              );
            }
            const timeout =
              input.timeout_seconds === undefined || input.timeout_seconds === null
                ? 10
                : input.timeout_seconds;
            if (typeof timeout !== "number" || !Number.isInteger(timeout) || timeout < 2 || timeout > 60) {
              return data(
                res,
                {
                  error: {
                    code: "invalid_timeout",
                    message: "timeout_seconds must be between 2 and 60",
                  },
                },
                400,
              );
            }
            toolGuardSettings = {
              mode,
              model_route_id:
                typeof input.model_route_id === "string" ? input.model_route_id.trim() : "",
              timeout_seconds: timeout,
              custom_rules:
                typeof input.custom_rules === "string" ? input.custom_rules : "",
            };
            return data(res, toolGuardSettings);
          }
        }
        if (route.startsWith("/agent/device-tool-guards/")) {
          const nodeID = decodeURIComponent(route.split("/").at(-1));
          const existing = deviceToolGuards.find((g) => g.device_node_id === nodeID);
          if (req.method === "GET") {
            if (existing) return data(res, existing);
            return data(res, { device_node_id: nodeID, enabled: false });
          }
          if (req.method === "PUT") {
            const input = await body(req);
            const allowedKeys = new Set([
              "device_node_id",
              "device_name",
              "enabled",
            ]);
            if (
              !input ||
              typeof input !== "object" ||
              Array.isArray(input) ||
              Object.keys(input).some((key) => !allowedKeys.has(key))
            ) {
              return data(
                res,
                { error: { code: "invalid_json", message: "invalid JSON request" } },
                400,
              );
            }
            if (
              input.device_node_id !== undefined &&
              input.device_node_id !== null &&
              String(input.device_node_id).trim() !== "" &&
              String(input.device_node_id).trim() !== nodeID
            ) {
              return data(
                res,
                {
                  error: {
                    code: "invalid_node_id",
                    message: "device_node_id must match URL nodeID",
                  },
                },
                400,
              );
            }
            if (typeof input.enabled !== "boolean") {
              return data(
                res,
                { error: { code: "invalid_json", message: "invalid JSON request" } },
                400,
              );
            }
            const normalized = {
              device_node_id: nodeID,
              device_name:
                typeof input.device_name === "string" ? input.device_name.trim() : "",
              enabled: input.enabled,
            };
            if (existing) {
              Object.assign(existing, normalized, { updated_at: now() });
              return data(res, existing);
            }
            const created = { id: "guard-" + Date.now(), ...normalized, created_at: now(), updated_at: now() };
            deviceToolGuards.push(created);
            return data(res, created);
          }
          if (req.method === "DELETE") {
            deviceToolGuards = deviceToolGuards.filter((g) => g.device_node_id !== nodeID);
            return data(res, { ok: true });
          }
        }
        if (route === "/agent/mcp-connections") {
          if (req.method === "GET") return data(res, mcp);
          if (req.method === "POST") {
            const { bearer_token, ...settings } = await body(req);
            const item = { id: "mcp-" + Date.now(), ...settings, token_configured: !!bearer_token };
            mcp.push(item);
            return data(res, item, 201);
          }
        }
        if (route.startsWith("/agent/mcp-connections/")) {
          const id = route.split("/").at(-1);
          const item = mcp.find((x) => x.id === id);
          if (req.method === "DELETE") {
            mcp = mcp.filter((x) => x.id !== id);
            return data(res, {}, 204);
          }
          if (req.method === "PUT") {
            const { bearer_token, clear_bearer_token, ...settings } = await body(req);
            Object.assign(item, settings);
            if (bearer_token) item.token_configured = true;
            if (clear_bearer_token) item.token_configured = false;
            return data(res, item);
          }
        }
        if (route === "/agent/mcp-test") {
          const input = await body(req);
          // Match Go decodeJSON's strict contract; passing MCP.enabled would fail in production.
          const allowed = ["name", "url", "bearer_token", "connection_id", "clear_bearer_token", "timeout_ms"];
          if (Object.keys(input).some((key) => !allowed.includes(key)))
            return data(
              res,
              {
                error: {
                  code: "invalid_json",
                  message: "unexpected MCP test field",
                },
              },
              400,
            );
          return data(res, {
            ok: true,
            code: "ok",
            message: "测试连接成功",
            duration_ms: 52,
            tool_count: 2,
          });
        }
        if (route === "/agent/provider-test")
          return data(res, {
            ok: true,
            code: "ok",
            message: "测试连接成功",
            duration_ms: 52,
            tool_count: 2,
          });
        if (route === "/channels" && req.method === "GET")
          return data(res, { channels: remoteChannels });
        if (route === "/channels" && req.method === "POST") {
          const input = await body(req);
          const created = {
            id: "ch-" + Date.now(),
            workspace_id: "demo-workspace",
            name: input.name || "新建通道",
            platform: input.platform,
            role: input.role,
            transport: input.transport,
            enabled: input.enabled ?? true,
            project_id: input.project_id,
            target_card_id: input.target_card_id || null,
            push_filter: input.push_filter || "all",
            mirror_web_messages: Boolean(input.mirror_web_messages),
            group_policy: input.group_policy || "mention_only",
            allow_from: input.allow_from || [],
            config: input.config || {},
            has_secrets: Boolean(
              input.secrets && Object.values(input.secrets).some(Boolean),
            ),
            secret_hints: input.secrets
              ? Object.fromEntries(
                  Object.entries(input.secrets)
                    .filter(([, v]) => Boolean(v))
                    .map(([k]) => [k, "****configured"]),
                )
              : {},
            runtime_status: input.enabled === false ? "disabled" : "connected",
            last_error: "",
            created_at: now(),
            updated_at: now(),
          };
          remoteChannels = [created, ...remoteChannels];
          return data(res, { channel: created }, 201);
        }
        if (route === "/channels/weixin/login/start" && req.method === "POST") {
          const input = await body(req);
          const sid = "wx-sess-" + Date.now();
          const sess = {
            session_id: sid,
            channel_id: input.channel_id || "",
            qrcode_id: "qr-" + sid,
            qrcode_content: "https://ilinkai.weixin.qq.com/qr/demo-cycledock-" + sid,
            status: "wait",
            base_url: input.base_url || "https://ilinkai.weixin.qq.com",
            expires_at: new Date(Date.now() + 5 * 60_000).toISOString(),
            created_at: now(),
            updated_at: now(),
          };
          wxLoginSessions.set(sid, sess);
          return data(res, { session: sess }, 201);
        }
        const wxPollMatch = route.match(/^\/channels\/weixin\/login\/([^/]+)$/);
        if (wxPollMatch && req.method === "GET") {
          const sess = wxLoginSessions.get(wxPollMatch[1]);
          if (!sess) return failure(res);
          return data(res, { session: sess });
        }
        const chTestMatch = route.match(/^\/channels\/([^/]+)\/test$/);
        if (chTestMatch && req.method === "POST") {
          const item = remoteChannels.find((c) => c.id === chTestMatch[1]);
          if (!item) return failure(res);
          return data(res, { ok: true, message: "测试消息已成功发送", channel: item });
        }
        const chToggleMatch = route.match(/^\/channels\/([^/]+)\/enabled$/);
        if (chToggleMatch && req.method === "POST") {
          const item = remoteChannels.find((c) => c.id === chToggleMatch[1]);
          if (!item) return failure(res);
          const input = await body(req);
          item.enabled = Boolean(input.enabled);
          item.runtime_status = item.enabled ? "connected" : "disabled";
          item.updated_at = now();
          return data(res, { channel: item });
        }
        const chMatch = route.match(/^\/channels\/([^/]+)$/);
        if (chMatch) {
          const idx = remoteChannels.findIndex((c) => c.id === chMatch[1]);
          if (idx === -1) return failure(res);
          if (req.method === "DELETE") {
            remoteChannels.splice(idx, 1);
            return data(res, { deleted: true, id: chMatch[1] });
          }
          if (req.method === "PUT") {
            const input = await body(req);
            Object.assign(remoteChannels[idx], {
              name: input.name,
              role: input.role,
              transport: input.transport,
              enabled: input.enabled ?? remoteChannels[idx].enabled,
              project_id: input.project_id,
              target_card_id: input.target_card_id || null,
              push_filter: input.push_filter || "all",
              mirror_web_messages: Boolean(input.mirror_web_messages),
              group_policy: input.group_policy || "mention_only",
              allow_from: input.allow_from || [],
              config: input.config || {},
              updated_at: now(),
            });
            return data(res, { channel: remoteChannels[idx] });
          }
        }
        if (route === "/notifications/push" && req.method === "GET")
          return data(res, { public_key: "" });
        if (route === "/triggers" && req.method === "GET") {
          return data(res, { triggers });
        }
        if (route === "/triggers" && req.method === "POST") {
          const input = await body(req);
          const id = `trig-${Date.now().toString(36)}`;
          const secret =
            input.secret ||
            `whsec_demo_${Math.random().toString(36).slice(2, 12)}_${Date.now().toString(36)}`;
          const targetProject = projects.find(
            (pr) => pr.id === input.target_project_id,
          );
          const targetCard = cards.find((c) => c.id === input.target_card_id);
          const created = {
            id,
            name: input.name,
            provider: input.provider || "github",
            auth_mode: input.auth_mode || "github_hmac_sha256",
            signature_header: input.signature_header || "",
            secret_hint: `${secret.slice(0, 6)}...${secret.slice(-4)}`,
            webhook_path: `/api/v1/webhooks/${id}`,
            enabled: input.enabled ?? true,
            routing_mode: input.routing_mode || "match_watchers",
            target_project_id: input.target_project_id || undefined,
            target_project_name: targetProject?.name,
            target_card_id: input.target_card_id || undefined,
            target_card_project_id: targetCard?.project_id,
            target_card_kind: targetCard?.kind,
            target_card_title: targetCard?.title,
            dispatch_mode: input.dispatch_mode || "enqueue",
            filter_config: input.filter_config || {},
            cooldown_seconds: input.cooldown_seconds || 0,
            created_at: now(),
            updated_at: now(),
          };
          triggers = [created, ...triggers];
          return data(res, { trigger: created, secret }, 201);
        }
        if (route === "/triggers/deliveries" && req.method === "GET") {
          return data(res, { deliveries: triggerDeliveries });
        }
        const trigMatch = route.match(/^\/triggers\/([^/]+)$/);
        if (trigMatch) {
          const id = decodeURIComponent(trigMatch[1]);
          const idx = triggers.findIndex((t) => t.id === id);
          if (idx === -1) return failure(res, 404);
          if (req.method === "PATCH") {
            const input = await body(req);
            const cur = triggers[idx];
            const next = {
              ...cur,
              ...input,
              updated_at: now(),
            };
            const targetProject = projects.find(
              (pr) => pr.id === next.target_project_id,
            );
            const targetCard = cards.find((c) => c.id === next.target_card_id);
            next.target_project_name = targetProject?.name;
            next.target_card_project_id = targetCard?.project_id;
            next.target_card_kind = targetCard?.kind;
            next.target_card_title = targetCard?.title;
            triggers[idx] = next;
            return data(res, { trigger: next });
          }
          if (req.method === "DELETE") {
            triggers.splice(idx, 1);
            triggerDeliveries = triggerDeliveries.filter(
              (d) => d.trigger_id !== id,
            );
            return data(res, { deleted: true });
          }
        }
        const trigRotateMatch = route.match(
          /^\/triggers\/([^/]+)\/rotate-secret$/,
        );
        if (trigRotateMatch && req.method === "POST") {
          const id = decodeURIComponent(trigRotateMatch[1]);
          const item = triggers.find((t) => t.id === id);
          if (!item) return failure(res, 404);
          const secret = `whsec_rot_${Math.random().toString(36).slice(2, 12)}_${Date.now().toString(36)}`;
          item.secret_hint = `${secret.slice(0, 6)}...${secret.slice(-4)}`;
          item.updated_at = now();
          return data(res, { trigger: item, secret });
        }
        const trigDelivMatch = route.match(/^\/triggers\/([^/]+)\/deliveries$/);
        if (trigDelivMatch && req.method === "GET") {
          const id = decodeURIComponent(trigDelivMatch[1]);
          return data(res, {
            deliveries: triggerDeliveries.filter((d) => d.trigger_id === id),
          });
        }
        if (route === "/watchers" && req.method === "GET") {
          const armedOnly = url.searchParams.get("armed_only") !== "false";
          const projID = url.searchParams.get("project_id") || "";
          const filtered = cardWatchers.filter((w) => {
            if (armedOnly && w.status !== "armed") return false;
            if (projID && w.project_id !== projID) return false;
            return true;
          });
          return data(res, { watchers: filtered });
        }
        const cardWatchersMatch = route.match(/^\/cards\/([^/]+)\/watchers$/);
        if (cardWatchersMatch && req.method === "GET") {
          const cid = decodeURIComponent(cardWatchersMatch[1]);
          const armedOnly = url.searchParams.get("armed_only") === "true";
          const filtered = cardWatchers.filter(
            (w) => w.card_id === cid && (!armedOnly || w.status === "armed"),
          );
          return data(res, { watchers: filtered });
        }
        const cancelWatcherMatch = route.match(
          /^\/cards\/([^/]+)\/watchers\/([^/]+)\/cancel$/,
        );
        if (cancelWatcherMatch && req.method === "POST") {
          const cid = decodeURIComponent(cancelWatcherMatch[1]);
          const wid = decodeURIComponent(cancelWatcherMatch[2]);
          const item = cardWatchers.find(
            (w) => w.card_id === cid && w.id === wid,
          );
          if (!item) return failure(res, 404);
          item.status = "cancelled";
          item.resolved_reason = "manual_cancelled";
          item.resolved_at = now();
          item.updated_at = now();
          return data(res, { watcher: item });
        }
        if (
          (route === "/notifications/push/subscription" &&
            (req.method === "PUT" || req.method === "DELETE")) ||
          ((route === "/notifications/push/presence" ||
            route === "/notifications/push/inactive" ||
            route === "/notifications/push/seen") &&
            req.method === "POST")
        ) {
          await body(req).catch(() => ({}));
          return data(res, {}, 204);
        }
        return failure(res);
      }
      const dest = path.resolve(root, "." + (p === "/" ? "/index.html" : p));
      let file = dest.startsWith(root + path.sep)
        ? dest
        : path.join(root, "index.html");
      let result;
      try {
        result = await fs.readFile(file);
      } catch {
        file = path.join(root, "index.html");
        result = await fs.readFile(file);
      }
      const type = file.endsWith(".js")
        ? "text/javascript"
        : file.endsWith(".css")
          ? "text/css"
          : file.endsWith(".svg")
            ? "image/svg+xml"
            : "text/html";
      res.writeHead(200, { "Content-Type": type + "; charset=utf-8" });
      res.end(result);
    } catch (e) {
      console.error("Fixture error", e);
      data(res, { error: { code: "fixture_error", message: String(e) } }, 500);
    }
  })
  .listen(Number(process.env.MOCK_PORT || 4188), "127.0.0.1", function () {
    console.log(`CycleDock smoke fixture: http://127.0.0.1:${this.address().port}`);
  });
