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
const { ConversationView } = await server.ssrLoadModule(
  "/src/features/timeline/ConversationView.tsx",
);
const { PendingTurnQueue } = await server.ssrLoadModule(
  "/src/features/cards/PendingTurnQueue.tsx",
);
const { ConversationComposer } = await server.ssrLoadModule(
  "/src/features/cards/ConversationComposer.tsx",
);
const { CardHeaderInfoCard } = await server.ssrLoadModule(
  "/src/features/cards/CardHeaderInfoCard.tsx",
);
const { WorkSidebar } = await server.ssrLoadModule(
  "/src/features/board/WorkSidebar.tsx",
);
const { default: BoardPage } = await server.ssrLoadModule(
  "/src/features/board/BoardPage.tsx",
);
const { PlanSidebar } = await server.ssrLoadModule(
  "/src/features/plans/PlanSidebar.tsx",
);
const { default: PlanPage } = await server.ssrLoadModule(
  "/src/features/plans/PlanPage.tsx",
);
const { stripMarkdownSummary } = await server.ssrLoadModule(
  "/src/shared/lib/markdown.ts",
);
const { TooltipProvider } = await server.ssrLoadModule(
  "/src/shared/ui/tooltip.tsx",
);
const { ProjectContext } = await server.ssrLoadModule(
  "/src/app/project-context.ts",
);
const { api: apiClient } = await server.ssrLoadModule("/src/shared/api/client.ts");
const { canSendWithAgentStatus } = await server.ssrLoadModule(
  "/src/features/models/useAgentStatus.ts",
);
const { keys: queryKeys } = await server.ssrLoadModule("/src/app/query.ts");
const { default: SettingsPage } = await server.ssrLoadModule(
  "/src/features/settings/SettingsPage.tsx",
);
const {
  default: NexusDockPage,
  groupDeviceSkills,
  groupDeviceDynamicMcp,
} = await server.ssrLoadModule("/src/features/nexusdock/NexusDockPage.tsx");
const { ToolApprovalCard } = await server.ssrLoadModule(
  "/src/features/timeline/ToolApprovalCard.tsx",
);
const { i18n } = await server.ssrLoadModule("/src/shared/preferences.ts");
const queryClient = new QueryClient();
queryClient.setQueryData(["agent-status"], { model_configured: true });
function renderToStaticMarkup(element) {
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
              projects: [],
              projectID: "project",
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
const attempt = {
  id: "execution",
  turn_id: "turn",
  source_event_id: "input",
  status: "completed",
  progress_summary: "正在生成卡片",
  started_at: "2026-10-29T00:00:00Z",
  finished_at: "2026-10-29T00:00:12Z",
  created_at: "2026-10-29T00:00:00Z",
};
const comment = {
  id: "input",
  type: "comment",
  actor_kind: "human",
  content: "生成卡片",
  sequence: 1,
};
const result = {
  id: "answer",
  type: "result",
  actor_kind: "agent",
  content: "已生成卡片",
  attempt_id: attempt.id,
  sequence: 2,
};
function render(events, execution = attempt, live = null) {
  const current = ["queued", "running"].includes(execution.status);
  return renderToStaticMarkup(
    createElement(ConversationView, {
      events,
      live,
      cardKind: "discussion",
      pendingTurns: [],
      currentAttempt: current ? execution : null,
      attemptHistory: current ? [] : [execution],
      onCancelTurn() {},
      onRetryAttempt() {},
      onChooseOption() {},
    }),
  );
}

test("完成后只展示结果及耗时，清除旧进度", () => {
  const html = render([comment, result]);
  assert.match(html, /已生成卡片/);
  assert.match(html, /0:12/);
  assert.doesNotMatch(html, /正在生成卡片/);
  assert.equal((html.match(/data-execution-id=/g) || []).length, 1);
});

test("完成但没有结果时保留状态，不展示旧进度", () => {
  const html = render([comment]);
  assert.match(html, /执行完成/);
  assert.doesNotMatch(html, /正在生成卡片/);
});

test("用户轮次尚无可见回复时保持三点加载态，不出现阶段文案或等待秒数", () => {
  const running = {
    ...attempt,
    status: "running",
    progress_summary: undefined,
    current_stage: undefined,
    finished_at: undefined,
  };
  const html = render([comment], running);
  // 等待期间气泡只有原来的三点加载态：不显示“等待模型响应 / 正在执行工具 / 已等待 x 秒”等阶段文案。
  assert.equal((html.match(/chat-loading-dot/g) || []).length, 3);
  assert.match(html, /aria-label="正在思考并生成回复"/);
  assert.equal(html.includes("data-waiting"), false);
  for (const text of ["等待模型响应", "正在执行工具", "已等待", "等待执行"]) {
    assert.equal(html.includes(text), false, `不应出现等待阶段文案: ${text}`);
  }

  // 方向气泡发出后沿用原行为：方向内容可见，等待仍在继续时同样只有三点加载态。
  const direction = {
    id: "direction",
    type: "message",
    actor_kind: "cycle_agent",
    actor_name: "Cycle",
    content: "我先检查卡片和环境，再回报结论。",
    message: { type: "text", content: "我先检查卡片和环境，再回报结论。", end_turn: false },
    priority: 0,
    sequence: 2,
  };
  const withDirection = render([comment, direction], running);
  assert.match(withDirection, /我先检查卡片和环境，再回报结论。/);
  assert.equal((withDirection.match(/chat-loading-dot/g) || []).length, 3);
  for (const text of ["等待模型响应", "正在执行工具", "已等待"]) {
    assert.equal(withDirection.includes(text), false, `方向气泡后不应出现阶段文案: ${text}`);
  }
});

test("已完成和被替代执行的问题正文仍可见", () => {
  for (const status of ["completed", "superseded"]) {
    const prompt = { ...result, type: "comment", content: "请确认卡片标题" };
    const html = render([comment, prompt], {
      ...attempt,
      status,
      progress_summary: "请确认卡片标题",
      error_summary: status === "superseded" ? "superseded by human reply" : "",
    });
    assert.equal((html.match(/请确认卡片标题/g) || []).length, 1);
    assert.doesNotMatch(html, /superseded by human reply/);
  }
});

test("失败展示错误与重试入口，不展示旧进度", () => {
  const html = render([comment], {
    ...attempt,
    status: "failed",
    error_summary: "连接失败",
    can_retry: true,
  });
  assert.match(html, /连接失败/);
  assert.match(html, /重试/);
  assert.doesNotMatch(html, /正在生成卡片/);
});

test("同次执行的多条消息独立展示，状态位于最新消息之后", () => {
  const update = { ...result, type: "comment", content: "我先检查已有卡片" };
  const progress = {
    ...result,
    id: "progress",
    sequence: 3,
    type: "progress",
    content: "检查结束",
  };
  const html = render([comment, update, progress], {
    ...attempt,
    status: "failed",
    error_summary: "连接失败",
  });
  assert.match(html, /我先检查已有卡片/);
  assert.ok(html.indexOf("检查结束") > html.indexOf("我先检查已有卡片"));
  assert.ok(html.indexOf("执行失败") > html.indexOf("检查结束"));
  assert.equal((html.match(/data-execution-id=/g) || []).length, 1);
});

test("最终 Message 展示完成耗时，过程消息不重复附加状态", () => {
  const progress = {
    ...result,
    id: "progress-message",
    type: "message",
    content: "检查中",
    message: { type: "text", content: "检查中", end_turn: false },
  };
  const final = {
    ...result,
    type: "message",
    sequence: 3,
    message: { type: "text", content: result.content, end_turn: true },
  };
  const html = render([comment, progress, final]);
  assert.match(html, /检查中/);
  assert.match(html, /已生成卡片/);
  assert.match(html, /0:12/);
  assert.equal((html.match(/data-execution-id=/g) || []).length, 1);
});

test("选择气泡把选项渲染成按钮，不再拼编号文本", () => {
  const choice = {
    ...result,
    type: "message",
    content: "",
    message: {
      type: "choice",
      end_turn: true,
      widget: {
        question: "请选择部署目标",
        options: [
          { value: "a", label: "目标 A" },
          { value: "b", label: "目标 B" },
        ],
      },
    },
  };
  const html = render([comment, choice], {
    ...attempt,
    status: "completed",
    progress_summary: "请选择部署目标",
  });
  assert.equal((html.match(/请选择部署目标/g) || []).length, 1);
  // 选项必须渲染成按钮，且当前问题尚未被回答时保持可点
  assert.match(html, /<button[^>]*data-choice-option="a"[^>]*>目标 A<\/button>/);
  assert.match(html, /<button[^>]*data-choice-option="b"[^>]*>目标 B<\/button>/);
  assert.doesNotMatch(html, /data-choice-option="a"[^>]*disabled=""/);
  // 正文与引用里不应再出现旧的编号列表写法
  assert.doesNotMatch(html, /1\. 目标 A/);
});

test("选择气泡被人类回答后选项保留但置灰", () => {
  const choice = {
    ...result,
    id: "choice",
    type: "message",
    content: "",
    sequence: 2,
    message: {
      type: "choice",
      end_turn: true,
      widget: {
        question: "请选择部署目标",
        options: [{ value: "a", label: "目标 A" }],
      },
    },
  };
  const answered = {
    id: "input-2",
    type: "comment",
    actor_kind: "human",
    content: "a",
    sequence: 3,
    created_at: "2026-10-29T00:01:00Z",
  };
  const html = render([comment, choice, answered], {
    ...attempt,
    status: "completed",
    progress_summary: "请选择部署目标",
  });
  assert.match(html, /data-choice-option="a"[^>]*disabled=""/);
});

function chatEvent(
  sequence,
  actor_kind = "agent",
  actor_name = "Agent A",
  minutes = sequence,
) {
  return {
    id: `chat-${sequence}`,
    sequence,
    type: "message",
    actor_kind,
    actor_name,
    content: `消息 ${sequence}`,
    created_at: new Date(Date.UTC(2026, 9, 29, 0, minutes)).toISOString(),
  };
}

function groupStarts(html) {
  return [...html.matchAll(/data-message-group-start="(true|false)"/g)].map(
    (match) => match[1] === "true",
  );
}

test("连续消息只在组首展示发送者，切换后再次出现仍开启新组", () => {
  const html = render([
    chatEvent(1),
    chatEvent(2),
    chatEvent(3, "human", "小明"),
    chatEvent(4, "human", "小明"),
    chatEvent(5),
    chatEvent(6, "agent", "Agent B"),
  ]);
  assert.deepEqual(groupStarts(html), [true, false, true, false, true, true]);
  assert.equal((html.match(/>Agent A</g) || []).length, 2);
  assert.doesNotMatch(html, />小明<|lucide-user|pr-12/);
  for (let i = 1; i <= 6; i++) assert.match(html, new RegExp(`消息 ${i}`));
});

test("显示名同为 Cycle 的连续气泡合并，不再重复名称", () => {
  const html = render([
    chatEvent(1, "cycle_agent", "Cycle Agent", 0),
    chatEvent(2, "cycle_agent", "Cycle", 1),
  ]);
  assert.deepEqual(groupStarts(html), [true, false]);
  assert.equal((html.match(/>Cycle</g) || []).length, 1);
  assert.doesNotMatch(html, /lucide-bot/);
});

test("同名但不同角色不能合并，五分钟内连续消息合并，超过五分钟重新展示发送者", () => {
  const html = render([
    chatEvent(1, "agent", "同名", 0),
    chatEvent(2, "agent", "同名", 5),
    chatEvent(3, "agent", "同名", 11),
    chatEvent(4, "human", "同名", 12),
  ]);
  assert.deepEqual(groupStarts(html), [true, false, true, true]);
});

test("系统事件和未知时间不会把不同轮次合并", () => {
  const system = render([
    chatEvent(1),
    { ...chatEvent(2), type: "status_change" },
    chatEvent(3),
  ]);
  assert.deepEqual(groupStarts(system), [true, true]);
  const unknownTime = render([
    chatEvent(1),
    { ...chatEvent(2), created_at: "invalid" },
  ]);
  assert.deepEqual(groupStarts(unknownTime), [true, true]);
});

test("状态变化事件转为中文并带有状态圆点，不再展示英文原词", () => {
  const html = render([
    {
      id: "status-1",
      sequence: 1,
      type: "status_change",
      content: "review -> working",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      created_at: "2026-10-29T00:00:00Z",
    },
  ]);
  assert.match(html, /状态变化/);
  assert.match(html, /待审核/);
  assert.match(html, /进行中/);
  assert.doesNotMatch(html, /review -> working/);
});

test("完成状态和耗时位于消息组的 Agent 名称右侧", () => {
  const first = { ...chatEvent(1), attempt_id: attempt.id };
  const final = {
    ...chatEvent(2),
    attempt_id: attempt.id,
    message: { type: "text", content: "已完成", end_turn: true },
  };
  const html = render([first, final]);
  const header = html.match(
    /<span[^>]*>Agent A<\/span>(.*?)<div class="flex flex-wrap items-end/s,
  )?.[1];
  assert.ok(header, "消息组名称旁应包含完成信息");
  assert.match(header, /执行完成/);
  assert.match(header, /0:12/);
  assert.equal((html.match(/data-execution-id=/g) || []).length, 1);
  assert.deepEqual(groupStarts(html), [true, false]);
});

test("正在操作的设备位于正文气泡右侧，耗时保留在名称旁", () => {
  const html = render(
    [
      comment,
      {
        ...result,
        id: "preview-event",
        type: "message",
        content: "正在生成",
        message: {
          type: "text",
          content: "正在生成",
          preview: true,
          preview_id: "preview",
          end_turn: false,
        },
      },
    ],
    { ...attempt, status: "running" },
    {
      attemptID: attempt.id,
      stage: "正在执行",
      startedAt: attempt.started_at,
      deviceName: "RN",
      replies: [{ id: "preview", order: 0, text: "正在生成的正文" }],
    },
  );
  const bubbleAt = html.indexOf("正在生成的正文");
  const deviceAt = html.indexOf('data-operating-device="RN"');
  const durationAt = html.indexOf("tabular-nums");
  assert.ok(durationAt >= 0 && durationAt < bubbleAt && deviceAt > bubbleAt);
  assert.match(html.slice(bubbleAt), /正在操作 <strong[^>]*>RN<\/strong>/);
  assert.equal((html.match(/正在生成的正文/g) || []).length, 1);
  assert.doesNotMatch(html, /aria-label="正在思考并生成回复"/);
});

test("尚未输出正文时，正在操作位于运行气泡右侧", () => {
  const html = render(
    [comment],
    { ...attempt, status: "running", progress_summary: "" },
    {
      attemptID: attempt.id,
      stage: "正在执行",
      deviceName: "RN",
      replies: [],
    },
  );
  const dotsAt = html.indexOf('aria-label="正在思考并生成回复"');
  const deviceAt = html.indexOf('data-operating-device="RN"');
  assert.ok(dotsAt >= 0 && deviceAt > dotsAt);
  assert.match(html.slice(dotsAt), /正在操作 <strong[^>]*>RN<\/strong>/);
});

test("同一轮 Cycle 回复后面的运行气泡不再重复名称", () => {
  const progress = {
    ...result,
    id: "progress-message",
    type: "message",
    actor_kind: "cycle_agent",
    actor_name: "Cycle Agent",
    content: "正在分析磁盘",
    created_at: new Date().toISOString(),
    message: { type: "text", content: "正在分析磁盘", end_turn: false },
  };
  const html = render(
    [comment, progress],
    { ...attempt, status: "running", progress_summary: "" },
    {
      attemptID: attempt.id,
      startedAt: attempt.started_at,
      deviceName: "xxdeMacBook-Air.local",
      replies: [],
    },
  );
  assert.match(html, /正在分析磁盘/);
  assert.doesNotMatch(html, /lucide-bot/);
  assert.equal((html.match(/>Cycle</g) || []).length, 1);

  const dotsAt = html.indexOf('aria-label="正在思考并生成回复"');
  const deviceAt = html.indexOf(
    'data-operating-device="xxdeMacBook-Air.local"',
  );
  assert.ok(dotsAt >= 0 && deviceAt > dotsAt);
  assert.match(
    html.slice(dotsAt),
    /正在操作 <strong[^>]*>xxdeMacBook-Air.local<\/strong>/,
  );
});

test("新一轮运行紧挨上一轮回复时仍展示名称", () => {
  const html = render(
    [comment, { ...result, created_at: new Date().toISOString() }],
    {
      ...attempt,
      id: "next",
      status: "running",
      source_event_id: "input",
      progress_summary: "",
    },
    { attemptID: "next", startedAt: attempt.started_at, replies: [] },
  );
  assert.equal((html.match(/>Cycle</g) || []).length, 2);
  assert.doesNotMatch(html, /lucide-bot/);
});

test("正文流式输出时只展示正文，隐藏呼吸圆点和重复占位", () => {
  const html = render(
    [comment],
    { ...attempt, status: "running" },
    {
      attemptID: attempt.id,
      stage: "正在执行",
      replies: [{ id: "preview", order: 0, text: "正在生成的正文" }],
    },
  );
  assert.equal((html.match(/正在生成的正文/g) || []).length, 1);
  assert.doesNotMatch(html, /aria-label="正在思考并生成回复"/);
  assert.match(html, /Cycle/);
});

test("持久消息接替同一预览，不重复展示正文或残留呼吸圆点", () => {
  const html = render([comment, result], attempt, {
    attemptID: attempt.id,
    stage: "正在执行",
    finished: true,
    replies: [
      { id: "preview", order: 0, text: "已生成卡片", eventID: result.id },
    ],
  });
  assert.equal((html.match(/已生成卡片/g) || []).length, 1);
  assert.doesNotMatch(html, /aria-label="正在思考并生成回复"/);
  assert.match(html, /执行完成/);
  assert.doesNotMatch(html, /message-enter/);
});

test("失败的临时回复明确标记未发送", () => {
  const html = render(
    [comment],
    { ...attempt, status: "failed", error_summary: "连接中断" },
    {
      attemptID: attempt.id,
      stage: "正在执行",
      finished: true,
      replies: [
        { id: "preview", order: 0, text: "未完成的正文", failed: true },
      ],
    },
  );
  assert.match(html, /未完成的正文/);
  assert.match(html, /消息未发送/);
  assert.doesNotMatch(html, /aria-label="正在思考并生成回复"/);
});

test("未领取的输入只在紧凑队列中显示，领取后恢复为用户消息", () => {
  const input = {
    ...comment,
    id: "queued-input",
    content: "稍后检查磁盘空间",
    sequence: 3,
  };
  const pending = {
    id: "queued-turn",
    source_event_id: input.id,
    source: "human",
    content: input.content,
    sequence: 3,
    dispatch_mode: "enqueue",
  };
  const props = {
    events: [comment, input],
    live: null,
    cardKind: "todo",
    currentAttempt: { ...attempt, status: "running" },
    attemptHistory: [],
    onRetryAttempt() {},
  };
  const queuedTimeline = renderToStaticMarkup(
    createElement(ConversationView, { ...props, pendingTurns: [pending] }),
  );
  assert.doesNotMatch(queuedTimeline, /queued-input|稍后检查磁盘空间/);
  const queue = renderToStaticMarkup(
    createElement(PendingTurnQueue, {
      turns: [pending],
      cancelingTurnID: "",
      steeringTurnID: "",
      onCancel() {},
      onSteer() {},
    }),
  );
  assert.match(queue, /data-queued-turn="queued-turn"/);
  assert.match(queue, /引导/);
  assert.match(queue, /取消排队/);
  assert.match(queue, /aria-label="编辑内容"/);
  assert.doesNotMatch(queue, /排队消息操作|查看完整内容/);
  assert.doesNotMatch(queue, /<article/);
  const claimedTimeline = renderToStaticMarkup(
    createElement(ConversationView, {
      ...props,
      pendingTurns: [],
      currentAttempt: {
        ...attempt,
        status: "running",
        source_event_id: input.id,
      },
    }),
  );
  assert.match(claimedTimeline, /id="event-queued-input"/);
  assert.match(claimedTimeline, /稍后检查磁盘空间/);
});

test("引导后明确显示优先等待，保留编辑和取消入口", () => {
  const html = renderToStaticMarkup(
    createElement(PendingTurnQueue, {
      turns: [
        {
          id: "steered-turn",
          source: "human",
          content: "补充要求",
          sequence: 1,
          dispatch_mode: "interrupt",
        },
      ],
      cancelingTurnID: "",
      steeringTurnID: "",
      onCancel() {},
      onSteer() {},
      onEdit() {},
    }),
  );
  assert.match(html, /role="status"[^>]*[\s\S]*?优先等待执行/);
  assert.doesNotMatch(html, /aria-label="引导"/);
  assert.match(html, /<button[^>]*aria-label="取消排队"[^>]*>/);
  assert.match(html, /<button[^>]*aria-label="编辑内容"[^>]*>/);
  assert.doesNotMatch(html, /disabled=""/);
});

test("下一轮的运行气泡位于迟到的上一轮回复下方、排队列表上方", () => {
  const nextInput = {
    ...comment,
    id: "next-input",
    sequence: 2,
    content: "继续处理",
  };
  const previousReply = {
    ...result,
    sequence: 3,
    content: "上一轮已经发送的回复",
  };
  const queuedInput = {
    ...comment,
    id: "queued-input",
    sequence: 4,
    content: "稍后处理",
  };
  const pending = {
    id: "queued-turn",
    source_event_id: queuedInput.id,
    source: "human",
    content: queuedInput.content,
    sequence: 4,
    dispatch_mode: "enqueue",
  };
  const html = renderToStaticMarkup(
    createElement(
      "div",
      null,
      createElement(ConversationView, {
        events: [comment, nextInput, previousReply, queuedInput],
        live: null,
        cardKind: "discussion",
        pendingTurns: [pending],
        currentAttempt: {
          ...attempt,
          id: "next-execution",
          source_event_id: nextInput.id,
          status: "running",
          progress_summary: "",
          finished_at: undefined,
        },
        attemptHistory: [attempt],
        onRetryAttempt() {},
      }),
      createElement(PendingTurnQueue, {
        turns: [pending],
        cancelingTurnID: "",
        steeringTurnID: "",
        onCancel() {},
        onSteer() {},
      }),
    ),
  );
  const inputAt = html.indexOf('id="event-next-input"');
  const replyAt = html.indexOf("上一轮已经发送的回复");
  const runningAt = html.indexOf('data-execution-id="next-execution"');
  const queueAt = html.indexOf('data-queued-turn="queued-turn"');
  assert.ok(inputAt >= 0 && inputAt < replyAt);
  assert.ok(replyAt < runningAt, "当前运行气泡必须在已经发送的回复下方");
  assert.ok(runningAt < queueAt, "当前运行气泡必须在排队输入上方");
  assert.equal(
    (html.match(/aria-label="正在思考并生成回复"/g) || []).length,
    1,
  );
});

test("尚无消息的运行会话只显示运行状态，不展示开始协作占位", () => {
  const html = render([], { ...attempt, status: "running" });
  assert.match(html, /aria-label="正在思考并生成回复"/);
  assert.doesNotMatch(html, /从第一句话开始|开始协作|系统触发/);
});

test("输入框只保留一个主按钮，执行中空输入用于中止，输入后用于发送", () => {
  const base = {
    comment: "",
    setComment() {},
    blocked: false,
    hasCurrent: true,
    sendPending: false,
    streamConnected: true,
    cancelPending: false,
    onSubmit() {},
    onCancel() {},
  };
  for (const [overrides, label, type, disabled] of [
    [{}, "中止", "button", false],
    [{ comment: "   " }, "中止", "button", false],
    [{ cancelPending: true }, "中止", "button", true],
    [{ comment: "继续检查" }, "发送", "submit", false],
    [{ hasCurrent: false }, "发送", "submit", true],
    [{ blocked: true, comment: "已归档" }, "发送", "submit", true],
  ]) {
    const html = renderToStaticMarkup(
      createElement(ConversationComposer, { ...base, ...overrides }),
    );
    const buttons = (html.match(/<button\b[^>]*>/g) || []).filter((button) =>
      /aria-label="(?:中止|发送)"/.test(button),
    );
    assert.equal(buttons.length, 1);
    assert.match(buttons[0], new RegExp(`aria-label="${label}"`));
    assert.match(buttons[0], new RegExp(`type="${type}"`));
    assert.equal(buttons[0].includes("disabled="), disabled);
    assert.doesNotMatch(html, /<select|取消执行/);
  }
});

test("取消和替代仍显示正文，状态与耗时只出现在气泡上方", () => {
  for (const [status, label] of [
    ["cancelled", "已停止生成"],
    ["superseded", "已由新消息替代"],
  ]) {
    const html = render([comment, result], {
      ...attempt,
      status,
      can_retry: status === "cancelled",
    });
    assert.match(html, /已生成卡片/);
    const header = html.match(
      /<span[^>]*>Cycle<\/span>(.*?)<div class="flex flex-wrap items-end/s,
    )?.[1];
    assert.ok(header);
    assert.ok(header.includes(label));
    assert.match(header, /0:12/);
    assert.doesNotMatch(html, /border-l-2/);
    assert.equal((html.match(/data-execution-id=/g) || []).length, 1);
    if (status === "cancelled") assert.match(header, /重试/);
  }
});

test("上一轮被替代的流式正文保留在新输入前，取消状态不替换气泡", () => {
  const nextInput = { ...comment, id: "next", sequence: 2, content: "新要求" };
  const next = {
    ...attempt,
    id: "next-attempt",
    source_event_id: nextInput.id,
    status: "running",
  };
  const html = renderToStaticMarkup(
    createElement(ConversationView, {
      events: [comment, nextInput],
      pendingTurns: [],
      cardKind: "discussion",
      currentAttempt: next,
      attemptHistory: [{ ...attempt, status: "superseded" }],
      live: {
        attemptID: next.id,
        replies: [],
        previous: [
          {
            attemptID: attempt.id,
            startedAt: attempt.started_at,
            replies: [
              {
                id: "old-preview",
                order: 0,
                text: "尚未完成的长文",
                failed: true,
              },
            ],
          },
        ],
      },
      onRetryAttempt() {},
    }),
  );
  assert.match(html, /尚未完成的长文/);
  assert.ok(html.indexOf("尚未完成的长文") < html.indexOf('id="event-next"'));
  assert.match(html, /已由新消息替代/);
  assert.doesNotMatch(html, /消息未发送|border-l-2/);
});

test("没有正文的取消、替代、静默完成与排队展示为单行圆角小胶囊，不再出现假气泡", () => {
  for (const [status, label] of [
    ["cancelled", "已停止生成"],
    ["superseded", "已由新消息替代"],
    ["completed", "执行完成"],
    ["queued", "等待执行"],
  ]) {
    const html = render([comment], {
      ...attempt,
      status,
      can_retry: status === "cancelled",
    });
    assert.doesNotMatch(html, /lucide-bot/);
    assert.doesNotMatch(html, />Cycle</);
    assert.doesNotMatch(html, /暂无已保存的正文/);
    const statusChunk = html.slice(html.indexOf('data-execution-id="execution"'));
    assert.doesNotMatch(statusChunk, /rounded-2xl bg-muted/);
    assert.doesNotMatch(statusChunk, /group-hover:opacity-100/);
    assert.doesNotMatch(html, /border-l-2/);
    assert.match(html, /rounded-full border border-line\/50 bg-muted\/20/);
    assert.ok(html.includes(label));
    assert.match(html, /0:12/);
    assert.equal((html.match(/data-execution-id=/g) || []).length, 1);
    if (status === "cancelled") assert.match(html, /重试/);
  }

  const humanRepliedHtml = render([comment], {
    ...attempt,
    status: "superseded",
    error_summary: "superseded by human reply",
  });
  assert.match(humanRepliedHtml, /已收到回复/);
  assert.doesNotMatch(humanRepliedHtml, /暂无已保存的正文/);
});

test("选择气泡正常完成并展示耗时，不占用等待状态", () => {
  const choice = {
    ...result,
    type: "message",
    content: "",
    message: {
      type: "choice",
      end_turn: true,
      widget: {
        question: "请选择主题",
        options: [{ value: "a", label: "生活" }],
      },
    },
  };
  const html = render([comment, choice], {
    ...attempt,
    status: "completed",
    progress_summary: "请选择主题",
  });
  assert.match(html, /执行完成/);
  assert.doesNotMatch(html, /等待你的回复|系统触发/);
  assert.match(html, /请选择主题/);
  assert.match(html, /生活/);
  assert.match(html, /data-choice-option="a"/);
  assert.doesNotMatch(html, /border-l-2/);
  assert.equal((html.match(/执行完成/g) || []).length, 1);
  assert.equal((html.match(/data-execution-id=/g) || []).length, 1);
});

test("刷新后从持久预览恢复取消和替代的正文，无需页面内存", () => {
  for (const status of ["cancelled", "superseded"]) {
    const preview = {
      ...result,
      type: "message",
      content: "刷新后仍然可见的半篇正文",
      message: {
        type: "text",
        content: "刷新后仍然可见的半篇正文",
        end_turn: false,
        preview_id: "generation:call",
        preview: true,
      },
    };
    const html = render([comment, preview], { ...attempt, status });
    assert.equal((html.match(/刷新后仍然可见的半篇正文/g) || []).length, 1);
    assert.doesNotMatch(html, /lucide-bot/);
    assert.match(html, />Cycle</);
    assert.doesNotMatch(html, /暂无已保存的正文|border-l-2/);
  }
});

test("持久预览与 SSE 使用同一气泡，实时正文接替快照且不重复运行占位", () => {
  const preview = {
    ...result,
    type: "message",
    content: "已保存",
    message: {
      type: "text",
      content: "已保存",
      end_turn: false,
      preview_id: "generation:call",
      preview: true,
    },
  };
  const execution = { ...attempt, status: "running", finished_at: undefined };
  const live = {
    attemptID: attempt.id,
    startedAt: attempt.started_at,
    replies: [
      { id: "generation:call", order: 0, text: "已保存以及最新的实时片段" },
    ],
  };
  const html = render([comment, preview], execution, live);
  assert.equal((html.match(/已保存/g) || []).length, 1);
  assert.match(html, /已保存以及最新的实时片段/);
  assert.doesNotMatch(html, /aria-label="正在思考并生成回复"/);
  assert.equal((html.match(/data-execution-id=/g) || []).length, 1);
  const refreshed = render([comment, preview], execution);
  assert.match(refreshed, /已保存/);
  assert.doesNotMatch(refreshed, /aria-label="正在思考并生成回复"/);
});

test("数据库快照比 SSE 更新时正文不倒退", () => {
  const preview = {
    ...result,
    type: "message",
    content: "数据库已经保存了完整前缀",
    message: {
      type: "text",
      content: "数据库已经保存了完整前缀",
      end_turn: false,
      preview_id: "generation:call",
      preview: true,
    },
  };
  const html = render(
    [comment, preview],
    { ...attempt, status: "running" },
    {
      attemptID: attempt.id,
      replies: [{ id: "generation:call", order: 0, text: "数据库已经保存" }],
    },
  );
  assert.match(html, /数据库已经保存了完整前缀/);
  assert.equal((html.match(/数据库已经保存/g) || []).length, 1);
});

test("提交验收气泡采用与普通气泡一致的自适应宽度，仅在待验收的最新确认气泡上展示通过验收按钮", () => {
  const oldConfirm = {
    id: "confirm-old",
    type: "confirm",
    actor_kind: "cycle_agent",
    actor_name: "Cycle Agent",
    content: "第一轮验证说明：`npm run build` 通过",
    sequence: 2,
  };
  const latestConfirm = {
    id: "confirm-latest",
    type: "confirm",
    actor_kind: "cycle_agent",
    actor_name: "Cycle Agent",
    content: "第二轮验证说明：**全部测试通过**",
    sequence: 3,
  };
  const reviewHtml = renderToStaticMarkup(
    createElement(ConversationView, {
      events: [comment, oldConfirm, latestConfirm],
      live: null,
      cardKind: "todo",
      pendingTurns: [],
      currentAttempt: null,
      attemptHistory: [attempt],
      canApproveReview: true,
      onApproveReview() {},
      onRetryAttempt() {},
    }),
  );
  assert.match(reviewHtml, /<code>npm run build<\/code>/);
  assert.match(reviewHtml, /<strong>全部测试通过<\/strong>/);
  assert.doesNotMatch(reviewHtml, /calc\(85% -/);
  assert.equal((reviewHtml.match(/通过验收/g) || []).length, 1);

  const workingHtml = renderToStaticMarkup(
    createElement(ConversationView, {
      events: [comment, oldConfirm, latestConfirm],
      live: null,
      cardKind: "todo",
      pendingTurns: [],
      currentAttempt: null,
      attemptHistory: [attempt],
      canApproveReview: false,
      onApproveReview() {},
      onRetryAttempt() {},
    }),
  );
  assert.doesNotMatch(workingHtml, /通过验收/);
});

test("巡检事件按轻重分级折叠：正常与历史/已确认默认折叠单行，仅最新未确认异常默认展开", () => {
  const olderWarning = {
    id: "checkin-old",
    type: "checkin",
    checkin_status: "warning",
    actor_kind: "cycle_agent",
    actor_name: "Cycle Agent",
    content: "历史告警：磁盘占用 **82%**，需留意。",
    sequence: 2,
    created_at: "2026-11-02T10:00:00Z",
  };
  const latestWarning = {
    id: "checkin-latest",
    type: "checkin",
    checkin_status: "warning",
    actor_kind: "cycle_agent",
    actor_name: "Cycle Agent",
    content: "下午已经过了，没有喝水记录。**按要求不补记成已喝**。",
    sequence: 3,
    created_at: "2026-11-02T15:00:00Z",
  };

  // 最新且未确认的 warning：最新一条默认展开并渲染富文本与“已确认”，历史 warning 保持默认折叠
  const unackHtml = renderToStaticMarkup(
    createElement(ConversationView, {
      events: [comment, olderWarning, latestWarning],
      live: null,
      cardKind: "ongoing",
      pendingTurns: [],
      currentAttempt: null,
      attemptHistory: [attempt],
      canAcknowledgeCheckin: true,
      onAcknowledgeCheckin() {},
      onRetryAttempt() {},
    }),
  );
  assert.match(
    unackHtml,
    /id="event-checkin-old"[^>]*data-checkin-expanded="false"/,
  );
  assert.match(
    unackHtml,
    /id="event-checkin-latest"[^>]*data-checkin-expanded="true"/,
  );
  assert.match(unackHtml, /巡检/);
  assert.match(unackHtml, /需留意/);
  assert.match(unackHtml, /<strong>按要求不补记成已喝<\/strong>/);
  assert.match(unackHtml, /已确认/);
  assert.doesNotMatch(unackHtml, /<strong>82%<\/strong>/);

  // 已确认（canAcknowledgeCheckin=false）时，即使是 warning 也默认折叠
  const ackedHtml = renderToStaticMarkup(
    createElement(ConversationView, {
      events: [comment, latestWarning],
      live: null,
      cardKind: "ongoing",
      pendingTurns: [],
      currentAttempt: null,
      attemptHistory: [attempt],
      canAcknowledgeCheckin: false,
      onAcknowledgeCheckin() {},
      onRetryAttempt() {},
    }),
  );
  assert.match(
    ackedHtml,
    /id="event-checkin-latest"[^>]*data-checkin-expanded="false"/,
  );
  assert.match(ackedHtml, /按要求不补记成已喝/);
  assert.doesNotMatch(ackedHtml, /<strong>按要求不补记成已喝<\/strong>/);

  // 正常（healthy）巡检默认折叠为单行摘要
  const healthyCheckin = {
    id: "checkin-ok",
    type: "checkin",
    checkin_status: "healthy",
    actor_kind: "cycle_agent",
    actor_name: "Cycle Agent",
    content: "服务响应 **120ms**，CPU 与内存均在正常阈值内。",
    sequence: 4,
    created_at: "2026-11-02T16:00:00Z",
  };
  const healthyHtml = renderToStaticMarkup(
    createElement(ConversationView, {
      events: [comment, healthyCheckin],
      live: null,
      cardKind: "ongoing",
      pendingTurns: [],
      currentAttempt: null,
      attemptHistory: [attempt],
      canAcknowledgeCheckin: false,
      onRetryAttempt() {},
    }),
  );
  assert.match(
    healthyHtml,
    /id="event-checkin-ok"[^>]*data-checkin-expanded="false"/,
  );
  assert.match(healthyHtml, /正常/);
  assert.match(healthyHtml, /服务响应 120ms/);
  assert.doesNotMatch(healthyHtml, /<strong>120ms<\/strong>/);
});

test("右侧卡片详情面板独立渲染标题、描述、来源讨论与实时进度", () => {
  const html = renderToStaticMarkup(
    createElement(CardHeaderInfoCard, {
      card: {
        id: "card-1",
        project_id: "project-1",
        title: "优化提交审核展示UI",
        description: "提交审核的气泡采用与其他气泡一致的宽度",
        kind: "todo",
        todo_state: "review",
        ongoing_state: "",
        source_discussion_id: "disc-1",
      },
      projectCards: [
        {
          id: "disc-1",
          project_id: "project-1",
          title: "UI体验讨论",
          description: "",
          kind: "discussion",
        },
      ],
      task: {
        title: "优化提交审核展示UI",
        status: "in_progress",
        step_count: 2,
        completed_step_count: 1,
        steps: [
          { id: "s1", title: "实现气泡宽度自适应", status: "completed" },
          { id: "s2", title: "验证审核按钮闭环", status: "in_progress" },
        ],
      },
    }),
  );
  assert.match(html, /<section[^>]*aria-label="任务详情"/);
  assert.match(html, /优化提交审核展示UI/);
  assert.match(html, /提交审核的气泡采用与其他气泡一致的宽度/);
  assert.match(html, /UI体验讨论/);
  assert.match(html, /\(50%\)/);
  assert.match(html, /验证审核按钮闭环/);
});

test("尚无消息的待办卡片空白状态渲染完整标题与 Markdown 描述，任务与定时列表隐藏卡片描述预览", () => {
  const card = {
    id: "todo-empty-1",
    project_id: "project",
    title: "重构前端空白状态（Empty State）布局与完整长标题展示，不再硬性截断",
    description:
      "问题背景：\n需要支持 `ReactMarkdown` 渲染与 **层级强化**，清理列表预览里的 `inline_code` 反引号。",
    kind: "todo",
    todo_state: "todo",
    ongoing_state: "",
    updated_at: "2026-11-01T00:00:00Z",
  };
  const ongoingCard = {
    id: "ongoing-clean-1",
    project_id: "project",
    title: "每日服务巡检计划",
    description: "定时检查核心服务健康状态，不应在定时列表卡片中平铺展示该描述。",
    kind: "ongoing",
    todo_state: "",
    ongoing_state: "active",
    health: "healthy",
    updated_at: "2026-11-01T00:00:00Z",
  };
  const emptyHtml = renderToStaticMarkup(
    createElement(ConversationView, {
      card,
      events: [],
      live: null,
      cardKind: "todo",
      pendingTurns: [],
      currentAttempt: null,
      attemptHistory: [],
      onRetryAttempt() {},
    }),
  );
  assert.match(
    emptyHtml,
    /重构前端空白状态（Empty State）布局与完整长标题展示，不再硬性截断/,
  );
  assert.doesNotMatch(emptyHtml, /line-clamp-2[^>]*>重构前端空白状态/);
  assert.match(emptyHtml, /<code>ReactMarkdown<\/code>/);
  assert.match(emptyHtml, /<strong>层级强化<\/strong>/);

  const headerInfoHtml = renderToStaticMarkup(
    createElement(CardHeaderInfoCard, {
      card,
    }),
  );
  assert.match(headerInfoHtml, /ReactMarkdown/);

  const summary = stripMarkdownSummary(card.description);
  assert.ok(!summary.includes("`"));
  assert.ok(!summary.includes("**"));
  assert.match(summary, /ReactMarkdown/);
  assert.match(summary, /层级强化/);

  const sidebarHtml = renderToStaticMarkup(
    createElement(WorkSidebar, {
      cards: [card],
      activeCardID: card.id,
      onSelect() {},
    }),
  );
  assert.match(sidebarHtml, /重构前端空白状态/);
  assert.doesNotMatch(
    sidebarHtml,
    /问题背景|ReactMarkdown|inline_code|层级强化/,
  );

  const planSidebarHtml = renderToStaticMarkup(
    createElement(PlanSidebar, {
      cards: [ongoingCard],
      activeCardID: ongoingCard.id,
      onSelect() {},
    }),
  );
  assert.match(planSidebarHtml, /每日服务巡检计划/);
  assert.doesNotMatch(planSidebarHtml, /不应在定时列表卡片中平铺展示/);

  try {
    queryClient.setQueryData(["cards", "project"], [card, ongoingCard]);
    queryClient.setQueryData(["project-schedules", "project"], []);

    const boardHtml = renderToStaticMarkup(createElement(BoardPage));
    assert.match(boardHtml, /重构前端空白状态/);
    assert.doesNotMatch(boardHtml, /问题背景|ReactMarkdown|层级强化/);

    const planPageHtml = renderToStaticMarkup(createElement(PlanPage));
    assert.match(planPageHtml, /每日服务巡检计划/);
    assert.doesNotMatch(planPageHtml, /不应在定时列表卡片中平铺展示/);
  } finally {
    queryClient.removeQueries({ queryKey: ["cards", "project"] });
    queryClient.removeQueries({ queryKey: ["project-schedules", "project"] });
  }
});

test("缺少模型时保留草稿并提示设置，恢复配置后允许发送", () => {
  try {
    for (const role of ["owner", "member"]) {
      queryClient.setQueryData(["agent-status"], { model_configured: false });
      queryClient.setQueryData(["me"], { role });
      const html = renderToStaticMarkup(createElement(ConversationComposer, {
        comment: "保留这份草稿", setComment() {}, blocked: false,
        hasCurrent: false, sendPending: false, streamConnected: true,
        cancelPending: false, onSubmit() {}, onCancel() {},
      }));
      assert.match(html, /尚未配置可用模型/);
      assert.match(html, /保留这份草稿/);
      const sendButton = (html.match(/<button\b[^>]*>/g) || []).find((button) => button.includes('aria-label="发送"'));
      assert.match(sendButton, /disabled=""/);
      if (role === "owner") assert.match(html, /href="\/settings\/models"/);
      else {
        assert.match(html, /请联系工作区所有者配置并启用模型/);
        assert.doesNotMatch(html, /href="\/settings\/models"/);
      }
    }
    queryClient.setQueryData(["agent-status"], { model_configured: true });
    const restored = renderToStaticMarkup(createElement(ConversationComposer, {
      comment: "保留这份草稿", setComment() {}, blocked: false,
      hasCurrent: false, sendPending: false, streamConnected: true,
      cancelPending: false, onSubmit() {}, onCancel() {},
    }));
    assert.doesNotMatch(restored, /尚未配置可用模型/);
    const sendButton = (restored.match(/<button\b[^>]*>/g) || []).find((button) => button.includes('aria-label="发送"'));
    assert.doesNotMatch(sendButton, /disabled=/);
  } finally {
    queryClient.setQueryData(["agent-status"], { model_configured: true });
    queryClient.removeQueries({ queryKey: ["me"] });
  }
});

test("关闭内置 Cycle Agent 后即使未配置模型也允许发送，并展示外部 MCP 接管提示", () => {
  try {
    queryClient.setQueryData(["me"], { role: "owner" });
    queryClient.setQueryData(["agent-status"], {
      model_configured: false,
      builtin_agent_enabled: false,
      builtin_agent_runtime_enabled: true,
    });
    const workspaceOffHtml = renderToStaticMarkup(createElement(ConversationComposer, {
      comment: "交给 Antigravity 认领", setComment() {}, blocked: false,
      hasCurrent: false, sendPending: false, streamConnected: true,
      cancelPending: false, onSubmit() {}, onCancel() {},
    }));
    assert.match(workspaceOffHtml, /内置 Cycle Agent 已关闭/);
    assert.match(workspaceOffHtml, /href="\/settings\/models"/);
    assert.doesNotMatch(workspaceOffHtml, /尚未配置可用模型/);
    const sendButton = (workspaceOffHtml.match(/<button\b[^>]*>/g) || []).find((button) => button.includes('aria-label="发送"'));
    assert.doesNotMatch(sendButton, /disabled=/);

    queryClient.setQueryData(["agent-status"], {
      model_configured: false,
      builtin_agent_enabled: false,
      builtin_agent_runtime_enabled: false,
    });
    const runtimeOffHtml = renderToStaticMarkup(createElement(ConversationComposer, {
      comment: "部署级关闭也允许发送", setComment() {}, blocked: false,
      hasCurrent: false, sendPending: false, streamConnected: true,
      cancelPending: false, onSubmit() {}, onCancel() {},
    }));
    assert.match(runtimeOffHtml, /当前部署已关闭内置 Cycle Agent/);
    assert.doesNotMatch(runtimeOffHtml, /href="\/settings\/models"/);
    const runtimeSendBtn = (runtimeOffHtml.match(/<button\b[^>]*>/g) || []).find((button) => button.includes('aria-label="发送"'));
    assert.doesNotMatch(runtimeSendBtn, /disabled=/);
  } finally {
    queryClient.setQueryData(["agent-status"], {
      model_configured: true,
      builtin_agent_enabled: true,
      builtin_agent_runtime_enabled: true,
    });
    queryClient.removeQueries({ queryKey: ["me"] });
  }
});

test("设置页移除设备守卫入口，远程设备页按当前选中设备展示守卫状态与权限控制", () => {
  try {
    queryClient.setQueryData(["me"], {
      email: "owner@example.com",
      role: "owner",
      workspace: { id: "ws-1", name: "Demo" },
    });
    queryClient.setQueryData(["authorized-ai-clients"], []);
    const settingsHtml = renderStatic(
      createElement(
        MemoryRouter,
        { initialEntries: ["/settings/clients"] },
        createElement(
          QueryClientProvider,
          { client: queryClient },
          createElement(SettingsPage, { role: "owner" }),
        ),
      ),
    );
    assert.match(settingsHtml, /MCP 服务/);
    assert.match(settingsHtml, /AI 客户端/);
    assert.doesNotMatch(settingsHtml, /设备守卫/);
    assert.doesNotMatch(settingsHtml, /\/settings\/device-guards/);

    queryClient.setQueryData(["nexus"], { available: true, connected: true });
    queryClient.setQueryData(["nexus", "fleet", "ws-1"], {
      available: true,
      connected: true,
      devices: [
        {
          id: "node-rn",
          name: "RN Server",
          online: true,
          os: "linux",
          arch: "amd64",
          skills: [],
          dynamic_mcp: [],
        },
      ],
    });
    queryClient.setQueryData(["device-tool-guards", "ws-1"], [
      {
        id: "guard-rn",
        device_node_id: "node-rn",
        device_name: "RN Server",
        enabled: true,
      },
    ]);
    queryClient.setQueryData(["tool-guard"], {
      mode: "block_high_risk",
      model_route_id: "",
      timeout_seconds: 10,
      custom_rules: "严禁直接执行 docker rm",
    });

    const ownerNexusHtml = renderToStaticMarkup(createElement(NexusDockPage));
    assert.match(ownerNexusHtml, /data-device-guard-row="node-rn"/);
    assert.match(ownerNexusHtml, /设备安全守卫/);
    assert.match(ownerNexusHtml, /已开启/);
    assert.match(ownerNexusHtml, /仅拦截高危/);
    assert.match(ownerNexusHtml, /全局规则设置/);

    queryClient.setQueryData(["me"], {
      email: "member@example.com",
      role: "member",
      workspace: { id: "ws-1", name: "Demo" },
    });
    const memberNexusHtml = renderToStaticMarkup(createElement(NexusDockPage));
    assert.match(memberNexusHtml, /设备安全守卫/);
    assert.match(memberNexusHtml, /仅拦截高危/);
    assert.match(memberNexusHtml, /仅所有者可修改/);
    assert.doesNotMatch(memberNexusHtml, /全局规则设置/);
  } finally {
    queryClient.removeQueries({ queryKey: ["me"] });
    queryClient.removeQueries({ queryKey: ["nexus"] });
    queryClient.removeQueries({ queryKey: ["device-tool-guards"] });
    queryClient.removeQueries({ queryKey: ["tool-guard"] });
  }
});

test("工具安全守卫卡片待确认时保留三按钮并默认折叠参数，处理后收敛为单行状态条", () => {
  const baseApproval = {
    id: "approval-1",
    tool_name: "exec_command",
    arguments: { node_id: "node-rn", cmd: "docker restart nginx" },
    risk_level: "high",
    reversible: false,
    reason: "重启容器具有短暂中断风险",
    status: "pending",
    created_at: "2026-11-13T00:00:00Z",
  };

  const pendingHtml = renderToStaticMarkup(
    createElement(ToolApprovalCard, {
      cardID: "card-1",
      approval: baseApproval,
    }),
  );
  assert.match(pendingHtml, /允许本次执行/);
  assert.match(pendingHtml, /本卡片内同类操作不再询问/);
  assert.match(pendingHtml, /拒绝并补充说明/);
  assert.match(pendingHtml, /展开参数/);
  assert.doesNotMatch(pendingHtml, /docker restart nginx/);

  const deviceNamedHtml = renderToStaticMarkup(
    createElement(ToolApprovalCard, {
      cardID: "card-1",
      approval: {
        ...baseApproval,
        scope_type: "device",
        scope_target: "node-rn",
        scope_label: "RN Server",
        allow_session_whitelist: true,
      },
    }),
  );
  assert.match(deviceNamedHtml, /本卡片允许 RN Server/);
  assert.match(deviceNamedHtml, /设备 · RN Server/);

  const deviceUnnamedHtml = renderToStaticMarkup(
    createElement(ToolApprovalCard, {
      cardID: "card-1",
      approval: {
        ...baseApproval,
        scope_type: "device",
        scope_target: "node-rn",
        allow_session_whitelist: true,
      },
    }),
  );
  assert.match(deviceUnnamedHtml, /本卡片允许此设备/);

  const mcpNamedHtml = renderToStaticMarkup(
    createElement(ToolApprovalCard, {
      cardID: "card-1",
      approval: {
        ...baseApproval,
        tool_name: "call_mcp_tool",
        scope_type: "mcp",
        scope_target: "github",
        scope_label: "github",
        allow_session_whitelist: true,
      },
    }),
  );
  assert.match(mcpNamedHtml, /本卡片允许 github/);
  assert.match(mcpNamedHtml, /MCP · github/);

  const mcpUnnamedHtml = renderToStaticMarkup(
    createElement(ToolApprovalCard, {
      cardID: "card-1",
      approval: {
        ...baseApproval,
        tool_name: "call_mcp_tool",
        scope_type: "mcp",
        scope_target: "github",
        allow_session_whitelist: true,
      },
    }),
  );
  assert.match(mcpUnnamedHtml, /本卡片允许此 MCP/);

  const criticalRedlineHtml = renderToStaticMarkup(
    createElement(ToolApprovalCard, {
      cardID: "card-1",
      approval: {
        ...baseApproval,
        risk_level: "critical",
        scope_type: "device",
        scope_target: "node-rn",
        scope_label: "RN Server",
        allow_session_whitelist: false,
      },
    }),
  );
  assert.match(criticalRedlineHtml, /允许本次执行/);
  assert.match(criticalRedlineHtml, /拒绝并补充说明/);
  assert.doesNotMatch(criticalRedlineHtml, /data-action="approve-session"/);
  assert.doesNotMatch(criticalRedlineHtml, /本卡片允许/);

  const approvedHtml = renderToStaticMarkup(
    createElement(ToolApprovalCard, {
      cardID: "card-1",
      approval: { ...baseApproval, status: "approved" },
    }),
  );
  assert.match(approvedHtml, /exec_command/);
  assert.match(approvedHtml, /已允许执行/);
  assert.doesNotMatch(approvedHtml, /允许本次执行/);
  assert.doesNotMatch(approvedHtml, /重启容器具有短暂中断风险/);

  // 折叠态带 completedAttempt 与 onOpenTrace 时，顶部渲染与普通气泡一致的发送者与耗时/链路入口，审批胶囊仅保留展开详情按钮与下箭头
  const approvedWithTraceHtml = renderToStaticMarkup(
    createElement(ToolApprovalCard, {
      cardID: "card-1",
      approval: { ...baseApproval, status: "approved" },
      completedAttempt: attempt,
      onOpenTrace() {},
    }),
  );
  assert.match(
    approvedWithTraceHtml,
    /class="group my-1\.5 flex w-fit max-w-full flex-col items-start"/,
  );
  const headerMatch = approvedWithTraceHtml.match(
    /<div data-tool-approval-header="true"[\s\S]*?(?=<div data-tool-approval-card="true")/,
  );
  assert.ok(headerMatch, "耗时/链路入口应渲染在审批胶囊正上方");
  assert.match(headerMatch[0], />Cycle</);
  assert.match(
    headerMatch[0],
    /opacity-0 group-hover:opacity-100 group-focus-within:opacity-100/,
  );
  assert.match(headerMatch[0], /0:12 ›/);

  const cardMatch = approvedWithTraceHtml.match(
    /<div data-tool-approval-card="true"[\s\S]*$/,
  );
  assert.ok(cardMatch);
  const cardButtons = cardMatch[0].match(/<button\b[\s\S]*?<\/button>/g) || [];
  assert.equal(cardButtons.length, 1);
  const [capsuleButton] = cardButtons;
  assert.match(capsuleButton, /rounded-xl border/);
  assert.match(capsuleButton, /exec_command/);
  assert.match(capsuleButton, /已允许执行/);
  assert.match(capsuleButton, /lucide-chevron-down/);
  assert.doesNotMatch(capsuleButton, /0:12/);
  assert.doesNotMatch(capsuleButton, /›/);
  assert.doesNotMatch(capsuleButton, /•/);

  // 待确认态带 completedAttempt 时同样统一渲染在卡片正上方，不塞进卡片头部的风险标签旁
  const pendingWithTraceHtml = renderToStaticMarkup(
    createElement(ToolApprovalCard, {
      cardID: "card-1",
      approval: baseApproval,
      completedAttempt: attempt,
      onOpenTrace() {},
    }),
  );
  assert.match(
    pendingWithTraceHtml,
    /data-tool-approval-header="true"[\s\S]*?0:12 ›[\s\S]*?data-tool-approval-card="true"/,
  );
  const pendingCardBody = pendingWithTraceHtml.split(
    'data-tool-approval-card="true"',
  )[1];
  assert.doesNotMatch(pendingCardBody, /0:12 ›/);

  const rejectedHtml = renderToStaticMarkup(
    createElement(ToolApprovalCard, {
      cardID: "card-1",
      approval: {
        ...baseApproval,
        status: "rejected",
        resolution_comment: "改用只读日志查看",
      },
    }),
  );
  assert.match(rejectedHtml, /已拒绝执行/);
  assert.match(rejectedHtml, /改用只读日志查看/);
  assert.doesNotMatch(rejectedHtml, /重启容器具有短暂中断风险/);
});

test("设备守卫开关接口发送与后端一致的布尔 JSON 请求体", async (t) => {
  let captured;
  t.mock.method(globalThis, "fetch", async (url, init) => {
    captured = { url, init };
    return new Response(
      JSON.stringify({
        id: "guard-1",
        device_node_id: "node_tianyi",
        device_name: "TianYi",
        enabled: true,
      }),
      { status: 200 },
    );
  });

  const saved = await apiClient.saveDeviceToolGuard("node_tianyi", {
    device_node_id: "node_tianyi",
    device_name: "TianYi",
    enabled: true,
  });

  assert.equal(captured.url, "/api/v1/agent/device-tool-guards/node_tianyi");
  assert.equal(captured.init.method, "PUT");
  assert.equal(captured.init.headers["Content-Type"], "application/json");
  assert.deepEqual(JSON.parse(captured.init.body), {
    device_node_id: "node_tianyi",
    device_name: "TianYi",
    enabled: true,
  });
  assert.equal(saved.enabled, true);
});

test("旧的系统触发失败记录按发生时间穿插在历史位置，不被后续正常对话压在最底部", () => {
  const historyAttempts = [
    {
      id: "att-old-q",
      source_event_id: "ev-old-q",
      status: "completed",
      created_at: "2026-10-31T08:00:00Z",
      started_at: "2026-10-31T08:00:00Z",
      finished_at: "2026-10-31T08:00:10Z",
      attempt_number: 1,
    },
    {
      id: "att-sys-fail",
      status: "failed",
      error_summary: "定时巡检节点离线",
      can_retry: true,
      created_at: "2026-10-31T08:20:00Z",
      started_at: "2026-10-31T08:20:00Z",
      finished_at: "2026-10-31T08:20:05Z",
      attempt_number: 1,
    },
    {
      id: "att-new-q",
      source_event_id: "ev-new-q",
      status: "completed",
      created_at: "2026-10-31T11:30:00Z",
      started_at: "2026-10-31T11:30:00Z",
      finished_at: "2026-10-31T11:30:12Z",
      attempt_number: 1,
    },
  ];
  const events = [
    {
      id: "ev-old-q",
      sequence: 1,
      type: "comment",
      actor_kind: "human",
      actor_name: "测试用户",
      content: "早上先检查一下状态",
      created_at: "2026-10-31T08:00:00Z",
    },
    {
      id: "ev-old-a",
      sequence: 2,
      type: "result",
      actor_kind: "cycle_agent",
      actor_name: "Cycle",
      attempt_id: "att-old-q",
      content: "早上检查正常",
      created_at: "2026-10-31T08:00:10Z",
    },
    {
      id: "ev-new-q",
      sequence: 3,
      type: "comment",
      actor_kind: "human",
      actor_name: "测试用户",
      content: "现在重新检查一下",
      created_at: "2026-10-31T11:30:00Z",
    },
    {
      id: "ev-new-a",
      sequence: 4,
      type: "result",
      actor_kind: "cycle_agent",
      actor_name: "Cycle",
      attempt_id: "att-new-q",
      content: "最新检查一切正常",
      created_at: "2026-10-31T11:30:12Z",
    },
  ];
  const currentRunning = {
    id: "att-running-now",
    source_event_id: "ev-new-q",
    status: "running",
    current_stage: "正在汇总最新指标",
    created_at: "2026-10-31T11:31:00Z",
    started_at: "2026-10-31T11:31:00Z",
    attempt_number: 1,
  };
  const html = renderToStaticMarkup(
    createElement(ConversationView, {
      events,
      live: null,
      cardKind: "discussion",
      pendingTurns: [],
      currentAttempt: currentRunning,
      attemptHistory: historyAttempts,
      onCancelTurn() {},
      onRetryAttempt() {},
    }),
  );
  const oldReplyIndex = html.indexOf("早上检查正常");
  const standaloneHeaderIndex = html.indexOf("系统触发 / 未关联历史");
  const standaloneErrIndex = html.indexOf("定时巡检节点离线");
  const separatorIndex = html.indexOf("data-time-separator");
  const newQuestionIndex = html.indexOf("现在重新检查一下");
  const newReplyIndex = html.indexOf("最新检查一切正常");
  const runningIndex = html.indexOf("正在汇总最新指标");

  assert.ok(oldReplyIndex >= 0);
  assert.ok(standaloneHeaderIndex > oldReplyIndex);
  assert.ok(standaloneErrIndex > standaloneHeaderIndex);
  assert.ok(separatorIndex > standaloneErrIndex);
  assert.ok(newQuestionIndex > separatorIndex);
  assert.ok(newReplyIndex > newQuestionIndex);
  assert.ok(runningIndex > newReplyIndex);
  assert.match(html, /重试/);
});

test("系统触发执行打断前后同发送者消息时重新展示发送者，连续两小时内系统执行仅渲染一个分组标题", () => {
  const events = [
    {
      id: "msg-1",
      sequence: 1,
      type: "message",
      actor_kind: "cycle_agent",
      actor_name: "Cycle",
      content: "第一段输出",
      created_at: "2026-10-31T10:00:00Z",
    },
    {
      id: "msg-2",
      sequence: 2,
      type: "message",
      actor_kind: "cycle_agent",
      actor_name: "Cycle",
      content: "第二段输出",
      created_at: "2026-10-31T10:03:00Z",
    },
  ];
  const attempts = [
    {
      id: "sys-1",
      status: "failed",
      error_summary: "中间系统回调失败 1",
      created_at: "2026-10-31T10:01:00Z",
      started_at: "2026-10-31T10:01:00Z",
      attempt_number: 1,
    },
    {
      id: "sys-2",
      status: "failed",
      error_summary: "中间系统回调失败 2",
      created_at: "2026-10-31T10:02:00Z",
      started_at: "2026-10-31T10:02:00Z",
      attempt_number: 1,
    },
  ];
  const html = renderToStaticMarkup(
    createElement(ConversationView, {
      events,
      live: null,
      cardKind: "todo",
      pendingTurns: [],
      currentAttempt: null,
      attemptHistory: attempts,
      onCancelTurn() {},
      onRetryAttempt() {},
    }),
  );
  assert.equal((html.match(/系统触发 \/ 未关联历史/g) || []).length, 1);
  const msg1Idx = html.indexOf("第一段输出");
  const sys1Idx = html.indexOf("中间系统回调失败 1");
  const sys2Idx = html.indexOf("中间系统回调失败 2");
  const msg2Idx = html.indexOf("第二段输出");
  assert.ok(msg1Idx >= 0 && sys1Idx > msg1Idx && sys2Idx > sys1Idx && msg2Idx > sys2Idx);
  // msg-2 位于系统执行块之后，必须重新渲染发送者标题（与 msg-1 一样带 Cycle 发送者头）
  const betweenSys2AndMsg2 = html.slice(sys2Idx, msg2Idx);
  assert.match(betweenSys2AndMsg2, /Cycle/);
});

test("只有系统触发失败记录且无历史消息时正常展示，不显示空白协作占位", () => {
  const html = renderToStaticMarkup(
    createElement(ConversationView, {
      events: [],
      live: null,
      cardKind: "ongoing",
      pendingTurns: [],
      currentAttempt: null,
      attemptHistory: [
        {
          id: "sys-only",
          status: "failed",
          error_summary: "定时检查执行异常",
          can_retry: true,
          created_at: "2026-10-31T09:00:00Z",
          started_at: "2026-10-31T09:00:00Z",
          attempt_number: 1,
        },
      ],
      onCancelTurn() {},
      onRetryAttempt() {},
    }),
  );
  assert.match(html, /系统触发 \/ 未关联历史/);
  assert.match(html, /定时检查执行异常/);
  assert.doesNotMatch(html, /从第一句话开始|开始协作/);
});

test("已失效的工具审批默认收起为灰色轻量状态条且隐藏操作按钮", () => {
  const supersededApproval = {
    id: "approval-superseded-1",
    tool_name: "exec_command",
    arguments: { command: "rm -rf /tmp/demo" },
    risk_level: "high",
    reversible: false,
    reason: "包含危险清理命令",
    status: "superseded",
    resolution_comment: "已有后续新对话，旧审批已自动失效",
    resolved_at: "2026-11-18T12:00:00Z",
    created_at: "2026-11-18T11:55:00Z",
  };
  const html = renderToStaticMarkup(
    createElement(ToolApprovalCard, {
      cardID: "card-1",
      approval: supersededApproval,
    }),
  );
  assert.match(html, /data-approval-status="superseded"/);
  assert.match(html, /exec_command/);
  assert.match(html, /已失效（已有后续推进）/);
  assert.match(html, /已有后续新对话，旧审批已自动失效/);
  assert.doesNotMatch(html, /允许本次执行|拒绝并补充说明|data-action="approve-once"/);

  const pendingHtml = renderToStaticMarkup(
    createElement(ToolApprovalCard, {
      cardID: "card-1",
      approval: { ...supersededApproval, status: "pending", resolution_comment: "" },
    }),
  );
  assert.match(pendingHtml, /data-action="approve-once"/);
  assert.match(pendingHtml, /允许本次执行/);
});

test("正式 end_turn 回复已落库或 live.replied=true 时，即使 currentAttempt 仍为 running 也不渲染三个点加载气泡", () => {
  const runningAttempt = { ...attempt, status: "running", finished_at: undefined };
  const finalMsg = {
    ...result,
    type: "message",
    message: { type: "text", content: result.content, end_turn: true },
  };
  const htmlWithFinalMsg = render([comment, finalMsg], runningAttempt);
  assert.match(htmlWithFinalMsg, /已生成卡片/);
  assert.doesNotMatch(htmlWithFinalMsg, /aria-label="正在思考并生成回复"/);
  const htmlWithLiveReplied = render([comment], runningAttempt, {
    attemptID: runningAttempt.id,
    stage: "正在执行",
    replied: true,
    replies: [],
  });
  assert.doesNotMatch(htmlWithLiveReplied, /aria-label="正在思考并生成回复"/);
});

test("NexusDockPage 按插件与来源分组整理 Skill 和动态 MCP", () => {
  const pluginMap = new Map([
    [
      "cloudflare",
      {
        name: "cloudflare",
        version: "1.2.0",
        enabled: true,
        description: "Cloudflare Workers 与 API 管理插件",
      },
    ],
    [
      "context7",
      {
        name: "context7",
        version: "0.9.1",
        enabled: false,
        description: "文档查询插件",
      },
    ],
  ]);

  const skillResult = groupDeviceSkills(
    [
      { name: "cloudflare", source_type: "plugin", plugin_name: "cloudflare" },
      { name: "durable-objects", source_type: "plugin", plugin_name: "cloudflare" },
      { name: "legacy-plugin-skill", source_type: "plugin" },
      { name: "personal-dev-guard", source_type: "managed" },
      { name: "team-shared", source_type: "shared" },
    ],
    pluginMap,
  );

  assert.equal(skillResult.pluginItemsCount, 3);
  assert.equal(skillResult.pluginGroups.length, 2);
  assert.equal(skillResult.pluginGroups[0].pluginName, "cloudflare");
  assert.equal(skillResult.pluginGroups[0].pluginMeta?.version, "1.2.0");
  assert.deepEqual(
    skillResult.pluginGroups[0].items.map((item) => item.name),
    ["cloudflare", "durable-objects"],
  );
  assert.equal(skillResult.pluginGroups[1].pluginName, "");
  assert.equal(skillResult.managedItems.length, 1);
  assert.equal(skillResult.sharedItems.length, 1);

  const mcpResult = groupDeviceDynamicMcp(
    [
      {
        name: "plugin.cloudflare.cloudflare-api",
        display_name: "cloudflare-api",
        source_type: "plugin",
        plugin_name: "cloudflare",
        status: "active",
      },
      {
        name: "plugin.context7.context7",
        display_name: "context7",
        source_type: "plugin",
        plugin_name: "context7",
        status: "active",
      },
      {
        name: "bitwarden",
        display_name: "Bitwarden",
        source_type: "managed",
        status: "active",
      },
    ],
    pluginMap,
  );

  assert.equal(mcpResult.pluginItemsCount, 2);
  assert.deepEqual(
    mcpResult.pluginGroups.map((group) => group.pluginName),
    ["cloudflare", "context7"],
  );
  assert.equal(mcpResult.pluginGroups[1].pluginMeta?.enabled, false);
  assert.deepEqual(
    mcpResult.standaloneItems.map((item) => item.name),
    ["bitwarden"],
  );

  queryClient.setQueryData(["me"], {
    email: "owner@example.com",
    role: "owner",
    workspace: { id: "ws-1", name: "Demo" },
  });
  queryClient.setQueryData(["nexus"], { available: true, connected: true });
  queryClient.setQueryData(["nexus", "fleet", "ws-1"], {
    available: true,
    connected: true,
    devices: [
      {
        id: "node-plugin",
        name: "TianYi",
        online: true,
        os: "windows",
        arch: "amd64",
        plugins: [
          { name: "cloudflare", version: "1.2.0", enabled: true },
          { name: "context7", version: "0.9.1", enabled: true },
        ],
        skills: [
          { name: "cloudflare", source_type: "plugin", plugin_name: "cloudflare" },
        ],
        dynamic_mcp: [
          {
            name: "plugin.context7.context7",
            display_name: "context7",
            source_type: "plugin",
            plugin_name: "context7",
          },
        ],
      },
    ],
  });
  queryClient.setQueryData(["device-tool-guards", "ws-1"], []);
  queryClient.setQueryData(["agent-settings"], { configured: true, routes: [] });
  queryClient.setQueryData(["tool-guard"], {
    mode: "block_high_risk",
    model_route_id: "",
    timeout_seconds: 10,
    custom_rules: "",
  });

  try {
    const html = renderToStaticMarkup(createElement(NexusDockPage));
    assert.match(html, /2 插件/);
    assert.match(html, /已装插件.*2/);
    assert.match(html, /1 个插件/);
  } finally {
    queryClient.removeQueries({ queryKey: ["me"] });
    queryClient.removeQueries({ queryKey: ["nexus"] });
    queryClient.removeQueries({ queryKey: ["device-tool-guards"] });
    queryClient.removeQueries({ queryKey: ["agent-settings"] });
    queryClient.removeQueries({ queryKey: ["tool-guard"] });
  }
});

test("chat bubble markdown table renders inside horizontal scroll wrapper with cell width guard", () => {
  const markdownTable = [
    "| 服务名 | 节点 | 分支 | 状态 | 耗时 | 说明 |",
    "| --- | --- | --- | :---: | ---: | --- |",
    "| cycledock-api | TianYi | `fix/chat-table-horizontal-scroll` | healthy | 18ms | 这是一段非常长的排障说明文字，用于在窄屏下验证超过最大列宽后自然折行而不是把表格无限拉宽。 |",
  ].join("\n");

  const html = render([
    {
      ...result,
      content: markdownTable,
    },
  ]);

  assert.match(
    html,
    /data-chat-table-scroll="true"/,
    "Markdown 表格应标记独立横向滚动容器以配合移动端手势避让",
  );
  assert.match(
    html,
    /class="[^"]*prose-chat-table-wrap[^"]*overflow-x-auto[^"]*"/,
    "Markdown 表格外层容器应启用横向滚动",
  );
  assert.match(
    html,
    /<table class="[^"]*w-max min-w-full border-collapse[^"]*">/,
    "内部 table 应还原标准表格布局并保护最小自然宽度",
  );
  assert.match(
    html,
    /<td style="text-align:right"><div class="prose-chat-table-cell">18ms<\/div><\/td>/,
    "单元格应保留列对齐并包裹列宽保护容器",
  );
});

test("用户评论附带图片与过期图片渲染，输入框支持纯图片发送", () => {
  const withImageHtml = renderToStaticMarkup(
    createElement(ConversationView, {
      cardID: "card-img",
      events: [
        {
          id: "evt-img-1",
          type: "comment",
          actor_kind: "human",
          actor_name: "Alice",
          content: "帮我看看这张截图",
          message: {
            attachments: [
              {
                id: "att-1",
                mime_type: "image/jpeg",
                size_bytes: 20480,
                width: 800,
                height: 600,
                url: "/api/v1/workspaces/ws-1/attachments/att-1",
                status: "active",
              },
              {
                id: "att-2",
                mime_type: "image/png",
                size_bytes: 12000,
                width: 400,
                height: 300,
                url: "/api/v1/workspaces/ws-1/attachments/att-2",
                status: "purged",
              },
            ],
          },
          sequence: 1,
          created_at: "2026-10-29T00:00:00Z",
        },
      ],
      attemptHistory: [],
      pendingTurns: [],
    }),
  );
  assert.match(withImageHtml, /\/api\/v1\/workspaces\/ws-1\/attachments\/att-1/);
  assert.match(withImageHtml, /attachment-expired-placeholder/);
  assert.match(withImageHtml, /图片已过期/);
  assert.doesNotMatch(withImageHtml, /节省磁盘空间|自动淘汰/);
  assert.match(withImageHtml, /帮我看看这张截图/);

  const composerWithImageHtml = renderToStaticMarkup(
    createElement(ConversationComposer, {
      cardID: "card-img",
      projectID: "project",
      comment: "",
      setComment() {},
      images: [
        {
          localID: "local-1",
          previewURL: "blob:preview-1",
          name: "shot.png",
          status: "ready",
          attachment: {
            id: "att-ready-1",
            mime_type: "image/jpeg",
            size_bytes: 10240,
            width: 640,
            height: 480,
            url: "/api/v1/workspaces/ws-1/attachments/att-ready-1",
            status: "active",
          },
        },
      ],
      uploadingImages: false,
      onAddImages() {},
      onRemoveImage() {},
      blocked: false,
      hasCurrent: false,
      sendPending: false,
      streamConnected: true,
      cancelPending: false,
      onSubmit() {},
      onCancel() {},
    }),
  );
  assert.match(composerWithImageHtml, /composer-image-tray/);
  assert.match(composerWithImageHtml, /composer-image-button/);
  // 纯图片待发时发送按钮处于可用态（不带 disabled 属性）
  assert.match(composerWithImageHtml, /type="submit"[^>]*aria-label="发送"/);
  assert.doesNotMatch(
    composerWithImageHtml,
    /<button[^>]*type="submit"[^>]*disabled[^>]*aria-label="发送"/,
  );
});

test("Markdown 代码块渲染语法高亮、语言标签与独立复制按钮", () => {
  const markdown = [
    "下面是三段示例：",
    "",
    "```go",
    "package main",
    "",
    "func main() {",
    '  println("hello")',
    "}",
    "```",
    "",
    "```tsx",
    "export function Demo({ ok }: { ok: boolean }) {",
    "  return <span>{ok ? 'yes' : 'no'}</span>;",
    "}",
    "```",
    "",
    "```text",
    "plain text output",
    "```",
  ].join("\n");

  const codeMsg = {
    ...result,
    id: "code-highlight-msg",
    type: "message",
    content: markdown,
    message: {
      type: "text",
      content: markdown,
      end_turn: true,
    },
  };

  const html = render([comment, codeMsg], attempt);

  // 三个代码块各自有独立的 prose-chat-codeblock 容器与复制按钮
  const blockCount = (html.match(/prose-chat-codeblock/g) || []).length;
  const copyBtnCount = (html.match(/aria-label="复制代码"/g) || []).length;
  assert.equal(blockCount, 3);
  assert.equal(copyBtnCount, 3);

  // 头部正确展示语言标签（go / tsx / text）
  assert.match(html, />go<\/span>/);
  assert.match(html, />tsx<\/span>/);
  assert.match(html, />text<\/span>/);

  // Go 和 TSX 代码块经 rehype-highlight 产生 hljs 语法 token
  assert.match(html, /class="hljs language-go"/);
  assert.match(html, /class="hljs language-tsx"/);
  assert.match(html, /hljs-keyword/);
  assert.match(html, /hljs-string/);

  // text 代码块保持纯文本不着色
  assert.match(html, /class="language-text"/);
  assert.match(html, /plain text output/);
});

test("未启动的待办卡片空态展示一键开始执行按钮，且 createTodo/startCard 透传参数", async (t) => {
  const emptyTodoHtml = renderToStaticMarkup(
    createElement(ConversationView, {
      card: {
        id: "todo-backlog-1",
        project_id: "proj-1",
        kind: "todo",
        title: "先建卡留档待办",
        description: "后续确认排期后再一键启动。",
        todo_state: "todo",
      },
      events: [],
      live: null,
      cardKind: "todo",
      pendingTurns: [],
      currentAttempt: null,
      attemptHistory: [],
      canStartCard: true,
      startingCard: false,
      onStartCard() {},
      onRetryAttempt() {},
    }),
  );
  assert.match(emptyTodoHtml, /先建卡留档待办/);
  assert.match(emptyTodoHtml, /开始执行/);
  assert.match(emptyTodoHtml, /当前待办尚未开始执行/);

  const calls = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    calls.push({
      url: String(url),
      method: init.method,
      headers: init.headers,
      body: init.body ? JSON.parse(init.body) : null,
    });
    return new Response(
      JSON.stringify({ id: "card-1", turn_id: "turn-1", reused: false }),
    );
  });
  await apiClient.createTodo("proj-1", "留档任务", "暂不执行");
  await apiClient.createTodo("proj-1", "立即执行任务", "马上开工", true);
  await apiClient.startCard("card-1", {
    idempotencyKey: "start-card:card-1",
    preferred_model_route_id: "route-1",
  });
  assert.equal(calls.length, 3);
  assert.deepEqual(calls[0].body, {
    title: "留档任务",
    description: "暂不执行",
    auto_start: false,
  });
  assert.deepEqual(calls[1].body, {
    title: "立即执行任务",
    description: "马上开工",
    auto_start: true,
  });
  assert.equal(calls[2].url, "/api/v1/cards/card-1/start");
  assert.equal(calls[2].method, "POST");
  assert.equal(calls[2].headers["Idempotency-Key"], "start-card:card-1");
  assert.deepEqual(calls[2].body, { preferred_model_route_id: "route-1" });
});

test("工具守卫完成状态与气泡组首或审批卡片融合，不再另起一行执行完成", () => {
  const approvalEvent = {
    id: "ev-approval-1",
    sequence: 2,
    type: "tool_approval",
    actor_kind: "system",
    attempt_id: attempt.id,
    created_at: "2026-10-29T00:00:05Z",
    tool_approval: {
      id: "ap-1",
      tool_name: "exec_command",
      arguments: { cmd: "dir" },
      risk_level: "medium",
      reversible: true,
      reason: "检查目录",
      status: "approved",
      created_at: "2026-10-29T00:00:05Z",
      resolved_at: "2026-10-29T00:00:08Z",
    },
  };
  const processMsg = {
    id: "ev-process-1",
    sequence: 1,
    type: "message",
    actor_kind: "cycle_agent",
    attempt_id: attempt.id,
    content: "正在检查，请先允许工具执行。",
    created_at: "2026-10-29T00:00:02Z",
    message: {
      type: "text",
      content: "正在检查，请先允许工具执行。",
      end_turn: false,
    },
  };

  // 场景 1：无 end_turn 但前面有过程气泡时，完成状态与耗时归并到 Cycle 组首
  const withProcessHtml = renderToStaticMarkup(
    createElement(ConversationView, {
      events: [comment, processMsg, approvalEvent],
      live: null,
      cardKind: "todo",
      pendingTurns: [],
      currentAttempt: attempt,
      attemptHistory: [],
      onRetryAttempt() {},
      onOpenTrace() {},
    }),
  );
  assert.match(withProcessHtml, /正在检查，请先允许工具执行/);
  assert.match(withProcessHtml, /exec_command/);
  assert.equal((withProcessHtml.match(/0:12/g) || []).length, 1);
  assert.doesNotMatch(withProcessHtml, /data-execution-status="completed"/);

  // 场景 2：无任何 Agent 回复气泡、仅有工具守卫卡片时，耗时/链路入口与普通气泡一致展示在审批胶囊上方
  const approvalOnlyHtml = renderToStaticMarkup(
    createElement(ConversationView, {
      events: [comment, approvalEvent],
      live: null,
      cardKind: "todo",
      pendingTurns: [],
      currentAttempt: attempt,
      attemptHistory: [],
      onRetryAttempt() {},
      onOpenTrace() {},
    }),
  );
  assert.match(approvalOnlyHtml, /data-tool-approval-card/);
  assert.match(approvalOnlyHtml, /0:12 ›/);
  assert.match(
    approvalOnlyHtml,
    /data-tool-approval-header="true"[\s\S]*?>Cycle<[\s\S]*?0:12 ›[\s\S]*?data-tool-approval-card="true"[\s\S]*?已允许执行/,
  );
  assert.doesNotMatch(approvalOnlyHtml, /执行完成/);
  assert.doesNotMatch(approvalOnlyHtml, /data-execution-status="completed"/);
});

test("failed 与 expired 使用圆角浅红提示卡片，彻底淘汰 border-l-2 左竖杠", () => {
  for (const [status, label] of [
    ["failed", "执行失败"],
    ["expired", "执行已过期"],
  ]) {
    const html = render([comment], {
      ...attempt,
      status,
      can_retry: true,
      error_summary: "连接节点超时",
    });
    assert.doesNotMatch(html, /border-l-2/);
    assert.ok(html.includes(`data-execution-status="${status}"`));
    assert.match(html, /rounded-2xl border border-rose-500\/35 bg-rose-500/);
    assert.ok(html.includes(label));
    assert.match(html, /0:12/);
    assert.match(html, /重试/);
    assert.match(html, /连接节点超时/);
  }
});

test("status_change 穿插在同轮后续气泡之前，不再被挤到整轮末尾", () => {
  const q1 = {
    id: "q1",
    sequence: 1,
    type: "comment",
    actor_kind: "human",
    created_at: "2026-10-31T10:00:00Z",
  };
  const statusChange = {
    id: "st1",
    sequence: 2,
    type: "status_change",
    actor_kind: "system",
    content: "todo -> working",
    created_at: "2026-10-31T10:00:03Z",
  };
  const a1 = {
    id: "a1",
    sequence: 3,
    type: "message",
    actor_kind: "cycle_agent",
    attempt_id: "att1",
    content: "已经开始推进任务",
    created_at: "2026-10-31T10:00:10Z",
    message: { type: "text", content: "已经开始推进任务", end_turn: true },
  };
  const att1 = {
    ...attempt,
    id: "att1",
    source_event_id: "q1",
    created_at: "2026-10-31T10:00:00Z",
    started_at: "2026-10-31T10:00:01Z",
    finished_at: "2026-10-31T10:00:12Z",
  };

  const html = renderToStaticMarkup(
    createElement(ConversationView, {
      events: [q1, statusChange, a1],
      live: null,
      cardKind: "todo",
      pendingTurns: [],
      currentAttempt: att1,
      attemptHistory: [],
      onRetryAttempt() {},
    }),
  );
  const qIdx = html.indexOf('id="event-q1"');
  const stIdx = html.indexOf('id="event-st1"');
  const aIdx = html.indexOf('id="event-a1"');
  assert.ok(qIdx >= 0 && stIdx > qIdx && aIdx > stIdx);
});

test("ConversationView 在首条未读消息正上方渲染未读消息分隔符并打断同发送者消息合并", () => {
  const events = [
    {
      id: "u1",
      sequence: 1,
      type: "comment",
      actor_kind: "human",
      actor_name: "开发者",
      content: "麻烦核实一下发布清单",
      created_at: "2026-10-31T10:00:00Z",
    },
    {
      id: "u2",
      sequence: 2,
      type: "message",
      actor_kind: "cycle_agent",
      actor_name: "Cycle",
      content: "已核实前两项配置",
      created_at: "2026-10-31T10:00:10Z",
      message: { type: "text", content: "已核实前两项配置", end_turn: false },
    },
    {
      id: "u3",
      sequence: 3,
      type: "message",
      actor_kind: "cycle_agent",
      actor_name: "Cycle",
      content: "第三项也已完成，可以上线",
      created_at: "2026-10-31T10:00:20Z",
      message: {
        type: "text",
        content: "第三项也已完成，可以上线",
        end_turn: false,
      },
    },
    {
      id: "u4",
      sequence: 4,
      type: "message",
      actor_kind: "cycle_agent",
      actor_name: "Cycle",
      content: "另外顺手补了监控告警规则",
      created_at: "2026-10-31T10:00:25Z",
      message: {
        type: "text",
        content: "另外顺手补了监控告警规则",
        end_turn: true,
      },
    },
  ];

  const html = renderToStaticMarkup(
    createElement(ConversationView, {
      events,
      live: null,
      cardKind: "discussion",
      pendingTurns: [],
      currentAttempt: null,
      attemptHistory: [],
      unreadDividerAfterSequence: 2,
      onRetryAttempt() {},
    }),
  );

  const u2Idx = html.indexOf('id="event-u2"');
  const dividerIdx = html.indexOf('data-unread-divider="true"');
  const u3Idx = html.indexOf('id="event-u3"');
  assert.ok(u2Idx >= 0 && dividerIdx > u2Idx && u3Idx > dividerIdx);
  assert.ok(html.includes('data-unread-count="2"'));
  assert.ok(html.includes("2 条未读消息"));
  // 右侧「查看未读 N 条消息」浮标与分隔符同源：进入会话默认停在最新，浮标才是回到未读起点的入口。
  assert.ok(html.includes('data-testid="unread-jump-fab"'));
  assert.ok(html.includes("查看未读 2 条消息"));

  // 无未读水位线时不渲染分隔符
  const htmlWithoutDivider = renderToStaticMarkup(
    createElement(ConversationView, {
      events,
      live: null,
      cardKind: "discussion",
      pendingTurns: [],
      currentAttempt: null,
      attemptHistory: [],
      unreadDividerAfterSequence: null,
      onRetryAttempt() {},
    }),
  );
  assert.equal(htmlWithoutDivider.includes("data-unread-divider"), false);
  assert.equal(htmlWithoutDivider.includes("unread-jump-fab"), false);
});

test("气泡轻引用按正文复杂度自动切换行内混排与顶部单行，输入框引用条同步去粗竖线", () => {
  const quotePayload = {
    event_id: "evt-orig-1",
    sender: "Cycle",
    text: "已确认将引用样式调整为极简轻引用，并保留平滑回跳能力",
  };
  const events = [
    {
      id: "evt-inline",
      sequence: 1,
      type: "comment",
      actor_kind: "human",
      actor_name: "你",
      content: "这个方案很干净，直接改吧",
      created_at: "2026-11-27T10:00:00Z",
      message: {
        type: "text",
        content: "这个方案很干净，直接改吧",
        quote: quotePayload,
      },
    },
    {
      id: "evt-stacked-md",
      sequence: 2,
      type: "message",
      actor_kind: "cycle_agent",
      actor_name: "Cycle",
      content: "## 改动清单\n- 重构气泡引用\n- 同步简化输入框引用条",
      created_at: "2026-11-27T10:01:00Z",
      message: {
        type: "text",
        content: "## 改动清单\n- 重构气泡引用\n- 同步简化输入框引用条",
        quote: quotePayload,
      },
    },
    {
      id: "evt-stacked-img",
      sequence: 3,
      type: "message",
      actor_kind: "cycle_agent",
      actor_name: "Cycle",
      content: "附上验证截图",
      created_at: "2026-11-27T10:02:00Z",
      message: {
        type: "text",
        content: "附上验证截图",
        images: ["https://example.com/preview.png"],
        quote: {
          event_id: "",
          sender: "你",
          text: "发一下亮暗对比图",
        },
      },
    },
  ];

  const html = renderToStaticMarkup(
    createElement(ConversationView, {
      events,
      live: null,
      cardKind: "discussion",
      pendingTurns: [],
      currentAttempt: null,
      attemptHistory: [],
      onRetryAttempt() {},
    }),
  );

  // 简单短句使用行内混排，保留既有 data-* 属性且不渲染粗左竖线
  assert.ok(html.includes('data-testid="message-quote-block"'));
  assert.ok(html.includes('data-quote-ignore="true"'));
  assert.ok(html.includes('data-quote-layout="inline"'));
  assert.ok(html.includes('data-quote-layout="stacked"'));
  assert.ok(html.includes('data-quote-target-event-id="evt-orig-1"'));
  assert.equal(html.includes("border-l-3"), false);

  // 无跳转目标的引用依然渲染为可点击查看全文浮层的 button
  const imgEventIdx = html.indexOf('id="event-evt-stacked-img"');
  assert.ok(imgEventIdx >= 0);
  const imgEventSlice = html.slice(imgEventIdx);
  assert.ok(imgEventSlice.includes('data-quote-layout="stacked"'));
  assert.ok(imgEventSlice.includes("<button"));

  // 输入框引用条去粗左竖线并使用统一轻引用外观
  const composerHtml = renderToStaticMarkup(
    createElement(ConversationComposer, {
      cardID: "card-1",
      projectID: "proj-1",
      comment: "",
      setComment() {},
      placeholder: "输入消息...",
      onSubmit() {},
      replyTo: {
        id: "evt-orig-1",
        sender: "Cycle",
        text: "请确认暗色模式下的对比度与浮层边界夹紧",
      },
      onCancelReply() {},
    }),
  );
  assert.ok(composerHtml.includes('data-testid="chat-reply-bar"'));
  assert.ok(composerHtml.includes("请确认暗色模式下的对比度与浮层边界夹紧"));
  assert.equal(composerHtml.includes("border-l-3"), false);
});

test("卡片级内置 Cycle Agent 开关：单卡关闭允许无模型排队发送，全局关闭时单卡开关禁用且保留单卡偏好", () => {
  // 1. 纯逻辑：单卡关闭或全局关闭时，即使未配置模型路由（model_configured=false）也允许发送消息排队。
  assert.equal(
    canSendWithAgentStatus(
      {
        model_configured: false,
        builtin_agent_enabled: true,
        builtin_agent_runtime_enabled: true,
      },
      true,
    ),
    false,
  );
  assert.equal(
    canSendWithAgentStatus(
      {
        model_configured: false,
        builtin_agent_enabled: true,
        builtin_agent_runtime_enabled: true,
      },
      false,
    ),
    true,
  );
  assert.equal(
    canSendWithAgentStatus(
      {
        model_configured: false,
        builtin_agent_enabled: false,
        builtin_agent_runtime_enabled: true,
      },
      true,
    ),
    true,
  );

  const prevStatus = queryClient.getQueryData(queryKeys.agentStatus);
  try {
    // 2. 工作区开启但未配置模型路由 + 单卡关闭：展示非阻塞单卡队列提示，发送按钮不被锁定。
    queryClient.setQueryData(queryKeys.agentStatus, {
      model_configured: false,
      builtin_agent_enabled: true,
      builtin_agent_runtime_enabled: true,
    });
    const offComposerHtml = renderToStaticMarkup(
      createElement(ConversationComposer, {
        cardID: "card-off",
        projectID: "proj-1",
        cardBuiltInAgentEnabled: false,
        comment: "等待外部认领的指令",
        setComment() {},
        blocked: false,
        hasCurrent: false,
        sendPending: false,
        streamConnected: true,
        cancelPending: false,
        onSubmit() {},
        onCancel() {},
      }),
    );
    assert.ok(
      offComposerHtml.includes('data-testid="card-builtin-agent-disabled-notice"'),
    );
    assert.ok(
      offComposerHtml.includes(
        "本卡片已关闭内置 Cycle Agent，新消息将保留在待处理队列，等待外部 MCP 客户端认领。",
      ),
    );
    const submitButtonMatch = offComposerHtml.match(/<button[^>]*type="submit"[^>]*>/);
    assert.ok(submitButtonMatch, "expected submit button");
    assert.doesNotMatch(submitButtonMatch[0], /\sdisabled(?:=""|\s|>)/);

    // 3. 详情卡片：单卡开启态 vs 单卡关闭态 vs 全局关闭时单卡置灰但保留偏好值（aria-checked="true"）。
    const baseCard = {
      id: "todo-card-switch",
      project_id: "proj-1",
      kind: "todo",
      title: "验证单卡开关",
      description: "",
      todo_state: "todo",
      builtin_agent_enabled: true,
      created_at: "2026-12-02T10:00:00Z",
      updated_at: "2026-12-02T10:00:00Z",
    };

    const enabledDetailHtml = renderToStaticMarkup(
      createElement(CardHeaderInfoCard, {
        card: baseCard,
        projectCards: [baseCard],
      }),
    );
    assert.ok(
      enabledDetailHtml.includes('data-testid="card-detail-builtin-agent-switch"'),
    );
    assert.ok(enabledDetailHtml.includes('aria-checked="true"'));
    assert.ok(enabledDetailHtml.includes("自动认领本卡待处理任务"));

    const disabledCardHtml = renderToStaticMarkup(
      createElement(CardHeaderInfoCard, {
        card: { ...baseCard, builtin_agent_enabled: false },
        projectCards: [{ ...baseCard, builtin_agent_enabled: false }],
      }),
    );
    assert.ok(disabledCardHtml.includes('aria-checked="false"'));
    assert.ok(disabledCardHtml.includes("已关闭，待处理队列留给外部 MCP 客户端"));

    queryClient.setQueryData(queryKeys.agentStatus, {
      model_configured: true,
      builtin_agent_enabled: false,
      builtin_agent_runtime_enabled: true,
    });
    const globalDisabledHtml = renderToStaticMarkup(
      createElement(CardHeaderInfoCard, {
        card: baseCard, // 单卡自身仍为 true，不得被全局关闭覆盖
        projectCards: [baseCard],
      }),
    );
    assert.ok(
      globalDisabledHtml.includes("工作区或服务端已关闭内置 Cycle Agent"),
    );
    const switchMatch = globalDisabledHtml.match(
      /<button[^>]*data-testid="card-detail-builtin-agent-switch"[^>]*>/,
    );
    assert.ok(switchMatch, "expected card-detail-builtin-agent-switch button");
    assert.ok(switchMatch[0].includes('aria-checked="true"'));
    assert.match(switchMatch[0], /\sdisabled(?:=""|\s|>)/);

    // 4. WorkSidebar：单卡关闭时展示轻量外部认领标识。
    const sidebarHtml = renderToStaticMarkup(
      createElement(WorkSidebar, {
        cards: [
          {
            ...baseCard,
            id: "todo-ext",
            title: "外部执行卡",
            todo_state: "working",
            builtin_agent_enabled: false,
          },
        ],
        activeCardID: "todo-ext",
        onSelect() {},
      }),
    );
    assert.ok(sidebarHtml.includes('data-testid="sidebar-external-badge"'));
  } finally {
    queryClient.setQueryData(queryKeys.agentStatus, prevStatus);
  }
});

test("跨卡片委派与非跨卡片外部评论在标签、链接和颜色样式上严格区分", async () => {
  const delegated = {
    id: "evt-delegate-1",
    sequence: 1,
    type: "comment",
    actor_kind: "cycle_agent",
    actor_name: "Cycle Agent",
    source_card_id: "card-source-42",
    source_card_title: "主控讨论：前端样式排查",
    content: "请协助核查发布前样式清单。",
    created_at: "2026-12-02T10:00:00Z",
  };
  const externalMcp = {
    id: "evt-external-mcp-1",
    sequence: 2,
    type: "comment",
    actor_kind: "oauth_client",
    actor_name: "Google Antigravity",
    content: "已接手本任务，先排查时间线渲染逻辑。",
    created_at: "2026-12-02T10:01:00Z",
  };
  const directAgent = {
    id: "evt-direct-agent-1",
    sequence: 3,
    type: "comment",
    actor_kind: "cycle_agent",
    actor_name: "Cycle Agent",
    content: "补充说明：已完成本卡片上下文同步。",
    created_at: "2026-12-02T10:02:00Z",
  };

  const renderEvents = (events) =>
    renderToStaticMarkup(
      createElement(ConversationView, {
        events,
        live: null,
        cardKind: "todo",
        pendingTurns: [],
        currentAttempt: null,
        attemptHistory: [],
        onRetryAttempt() {},
      }),
    );

  // 1. 跨卡片委派：保留 indigo 靛蓝色、来源卡片链接与「跨卡片委派」标签
  const delegateHtml = renderEvents([delegated]);
  assert.match(delegateHtml, /跨卡片委派/);
  assert.match(delegateHtml, /主控讨论：前端样式排查/);
  assert.match(delegateHtml, /href="\/cards\/card-source-42"/);
  assert.match(delegateHtml, /border-indigo-200/);
  assert.match(delegateHtml, /bg-indigo-50/);
  assert.doesNotMatch(delegateHtml, /外部评论|border-teal-|bg-teal-/);

  // 2. 外部 MCP 客户端直接评论：展示「外部评论」与 teal 青绿色，不误标为跨卡片委派
  const externalHtml = renderEvents([externalMcp]);
  assert.match(externalHtml, /Google Antigravity/);
  assert.match(externalHtml, /外部评论/);
  assert.match(externalHtml, /border-teal-200/);
  assert.match(externalHtml, /bg-teal-50/);
  assert.match(externalHtml, /dark:border-teal-700/);
  assert.match(externalHtml, /dark:bg-teal-950/);
  assert.doesNotMatch(externalHtml, /跨卡片委派|border-indigo-|bg-indigo-/);

  // 3. 非跨卡片的普通 Agent comment（无 source_card_id）同样归入外部评论样式
  const directAgentHtml = renderEvents([directAgent]);
  assert.match(directAgentHtml, /外部评论/);
  assert.match(directAgentHtml, /border-teal-200/);
  assert.doesNotMatch(directAgentHtml, /跨卡片委派|border-indigo-/);

  // 4. 英文 i18n 同步区分 Delegated 与 External comment
  const prevLang = i18n.language;
  await i18n.changeLanguage("en");
  try {
    const enHtml = renderEvents([delegated, externalMcp]);
    assert.match(enHtml, /Delegated/);
    assert.match(enHtml, /External comment/);
    assert.match(enHtml, /View source session: 主控讨论：前端样式排查/);
  } finally {
    await i18n.changeLanguage(prevLang || "zh");
  }
});

test("跨卡片委派、外部评论与常规回复不跨语义合并，保留各自来源标签", () => {
  const events = [
    {
      id: "evt-grp-1",
      sequence: 1,
      type: "message",
      actor_kind: "oauth_client",
      actor_name: "Google Antigravity",
      content: "上一轮回复内容",
      created_at: "2026-12-02T10:00:00Z",
    },
    {
      id: "evt-grp-2",
      sequence: 2,
      type: "comment",
      actor_kind: "oauth_client",
      actor_name: "Google Antigravity",
      content: "外部客户端补充备注",
      created_at: "2026-12-02T10:01:00Z",
    },
    {
      id: "evt-grp-3",
      sequence: 3,
      type: "comment",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      source_card_id: "card-src-a",
      source_card_title: "源卡片 A",
      content: "来自源卡片 A 的委派",
      created_at: "2026-12-02T10:02:00Z",
    },
    {
      id: "evt-grp-4",
      sequence: 4,
      type: "comment",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      source_card_id: "card-src-b",
      source_card_title: "源卡片 B",
      content: "来自源卡片 B 的委派",
      created_at: "2026-12-02T10:03:00Z",
    },
    {
      id: "evt-grp-5",
      sequence: 5,
      type: "message",
      actor_kind: "cycle_agent",
      actor_name: "Cycle Agent",
      content: "当前卡片自身回复",
      created_at: "2026-12-02T10:04:00Z",
    },
  ];

  const html = renderToStaticMarkup(
    createElement(ConversationView, {
      events,
      live: null,
      cardKind: "todo",
      pendingTurns: [],
      currentAttempt: null,
      attemptHistory: [],
      onRetryAttempt() {},
    }),
  );

  assert.deepEqual(groupStarts(html), [true, true, true, true, true]);
  assert.match(html, /外部评论/);
  assert.match(html, /href="\/cards\/card-src-a"/);
  assert.match(html, /href="\/cards\/card-src-b"/);
});

test("外部 MCP 客户端写入的原生气泡与内置 Agent 共用同一套渲染", () => {
  // 外部 AI 通过 MCP reply_message 写入时 actor_kind 落 oauth_client，
  // 气泡字段与内置 Agent 完全一致，这里逐类断言四类气泡都能正常渲染。
  const externalEvents = [
    {
      id: "evt-ext-text",
      sequence: 1,
      type: "message",
      actor_kind: "oauth_client",
      actor_name: "Antigravity",
      content: "外部客户端写入的正文",
      created_at: "2026-12-02T10:00:00Z",
      message: { type: "text", content: "外部客户端写入的正文" },
    },
    {
      id: "evt-ext-images",
      sequence: 2,
      type: "message",
      actor_kind: "oauth_client",
      actor_name: "Antigravity",
      content: "外部客户端附带的截图",
      created_at: "2026-12-02T10:01:00Z",
      message: {
        type: "text",
        content: "外部客户端附带的截图",
        images: [
          "https://example.com/ext-a.png",
          "https://example.com/ext-b.png",
        ],
      },
    },
    {
      id: "evt-ext-choice",
      sequence: 3,
      type: "message",
      actor_kind: "oauth_client",
      actor_name: "Antigravity",
      content: "",
      created_at: "2026-12-02T10:02:00Z",
      message: {
        type: "choice",
        end_turn: true,
        widget: {
          question: "外部客户端请你选择",
          options: [
            { value: "a", label: "继续" },
            { value: "b", label: "停止" },
          ],
        },
      },
    },
    {
      id: "evt-ext-attachment",
      sequence: 4,
      type: "message",
      actor_kind: "oauth_client",
      actor_name: "Antigravity",
      content: "外部客户端附带的文件",
      created_at: "2026-12-02T10:03:00Z",
      message: {
        type: "attachment",
        content: "外部客户端附带的文件",
        url: "https://example.com/ext-report.pdf",
        alt: "外部报告 PDF",
      },
    },
  ];

  const html = renderToStaticMarkup(
    createElement(ConversationView, {
      events: externalEvents,
      live: null,
      cardKind: "discussion",
      pendingTurns: [],
      currentAttempt: null,
      attemptHistory: [],
      onRetryAttempt() {},
    }),
  );

  // text：正文可见，发送者展示外部客户端名称
  assert.ok(html.includes("外部客户端写入的正文"));
  assert.ok(html.includes("Antigravity"));

  // images：走统一图片网格，数量与直链都落到 DOM 上
  assert.ok(html.includes('data-testid="message-image-gallery"'));
  assert.ok(html.includes('data-image-count="2"'));
  assert.ok(html.includes("https://example.com/ext-a.png"));
  assert.ok(html.includes("https://example.com/ext-b.png"));

  // choice：问题正文与选项按钮都要出现
  assert.ok(html.includes("外部客户端请你选择"));
  assert.ok(html.includes("继续"));
  assert.ok(html.includes("停止"));

  // attachment：渲染成可点击下载链接，文案优先用 alt
  assert.ok(html.includes('href="https://example.com/ext-report.pdf"'));
  assert.ok(html.includes("外部报告 PDF"));
  assert.ok(html.includes('rel="noopener noreferrer"'));
});
