export type LiveReply = {
  id: string;
  order: number;
  text: string;
  eventID?: string;
  failed?: boolean;
};

export type TaskStep = { title: string; status?: string };

export type TaskProgress = {
  id: string;
  title: string;
  status?: string;
  completed_step_count: number;
  step_count: number;
  current_step?: string;
  summary?: string;
  blocker?: string;
  steps?: TaskStep[];
};

export type LiveAttempt = {
  attemptID: string;
  replies: LiveReply[];
  discardedReplyIDs?: Record<string, true>;
  stage: string;
  deviceName?: string;
  task?: TaskProgress;
  startedAt?: string;
  finished?: boolean;
  // replied 表示本轮 end_turn 正式回复已经落库，Attempt 可能仍在做 Session 收尾。
  replied?: boolean;
  previous?: { attemptID: string; replies: LiveReply[]; startedAt?: string }[];
};

export type CardStreamEvent = {
  attempt_id?: string;
  reply_id?: string;
  event_id?: string;
  text?: string;
  order?: number;
  stage?: string;
  device_name?: string;
  task?: TaskProgress;
  started_at?: string;
  replied?: boolean;
  replies?: {
    id: string;
    order: number;
    text: string;
    event_id?: string;
    failed?: boolean;
  }[];
};

/** 参数预览使用完整正文快照，重复通知不会重复拼字；正式消息按事件 ID 接替。 */
export function applyCardStreamEvent(
  live: LiveAttempt | null,
  type: string,
  event: CardStreamEvent,
): LiveAttempt | null {
  if (type === "timeline.truncated") return null;
  if (!event.attempt_id) return live;
  if (type === "attempt.started" || type === "attempt.snapshot") {
    // 下一次执行可以接替运行状态，但不能撤回用户已经看见的正文。
    const previous = [...(live?.previous || [])];
    if (live && live.attemptID !== event.attempt_id) {
      // 已提交（带 eventID）的正文也随上一轮保留：正式消息可能因为时间线刷新延迟
      // 还没出现在事件列表里，此时不能因下一轮开始就把已显示的气泡撤掉。
      // 未提交的正文仍标为失败；已提交的保持原样，等正式事件上屏后再由待显示筛选撤下。
      const replies = live.replies.map((reply) =>
        reply.eventID ? reply : { ...reply, failed: true },
      );
      if (replies.length)
        previous.push({
          attemptID: live.attemptID,
          startedAt: live.startedAt,
          replies,
        });
    }
    return {
      previous,
      attemptID: event.attempt_id,
      replies: (event.replies || []).map((reply) => ({
        id: reply.id,
        order: reply.order,
        text: reply.text,
        eventID: reply.event_id,
        failed: reply.failed,
      })),
      stage: event.stage || "正在执行",
      deviceName: event.device_name || "",
      task: event.task,
      startedAt: event.started_at,
      replied: event.replied,
    };
  }
  if (!live || live.attemptID !== event.attempt_id || live.finished)
    return live;
  switch (type) {
    case "attempt.replied":
      return { ...live, replied: true };
    case "attempt.stage":
      return { ...live, stage: event.stage || live.stage };
    case "attempt.device":
      // 缺省设备名表示这次调用已经结束。阶段轮询不带该字段，因此不能在 attempt.stage 里清设备。
      return { ...live, deviceName: event.device_name || "" };
    case "attempt.task":
      if (!event.task?.id) return live;
      return { ...live, task: event.task };
    case "reply.preview": {
      if (!event.reply_id || !event.text) return live;
      if (live.discardedReplyIDs?.[event.reply_id]) return live;
      const existing = live.replies.find(
        (reply) => reply.id === event.reply_id,
      );
      if (existing?.eventID || existing?.failed) return live;
      const reply = {
        id: event.reply_id,
        text: event.text,
        order: event.order || 0,
      };
      return {
        ...live,
        replies: existing
          ? live.replies.map((item) => (item.id === reply.id ? reply : item))
          : [...live.replies, reply].sort((a, b) => a.order - b.order),
      };
    }
    case "reply.committed":
      return {
        ...live,
        replies: live.replies.map((reply) =>
          reply.id === event.reply_id
            ? { ...reply, eventID: event.event_id }
            : reply,
        ),
      };
    case "reply.discarded":
      if (!event.reply_id) return live;
      return {
        ...live,
        replies: live.replies.filter((reply) => reply.id !== event.reply_id),
        discardedReplyIDs: {
          ...live.discardedReplyIDs,
          [event.reply_id]: true,
        },
      };
    case "reply.reset":
      return {
        ...live,
        replies: live.replies.map((reply) =>
          reply.eventID ? reply : { ...reply, failed: true },
        ),
      };
    case "attempt.finished":
    case "attempt.failed":
      return {
        ...live,
        finished: true,
        deviceName: "",
        replies: live.replies.map((reply) =>
          reply.eventID ? reply : { ...reply, failed: true },
        ),
      };
    default:
      return live;
  }
}
