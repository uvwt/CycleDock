import type { TimelineEvent } from "../../shared/api/types";

/** 流式气泡在本模块里只关心「预览 id」与「正式消息落库后的 event id」。 */
export type LiveReplyLike = { id: string; eventID?: string };

/** 一次 Attempt 的实时输出：用于按 attempt 与预览 id 匹配正式消息。 */
export type LiveOutputLike = {
  attemptID: string;
  replies: ReadonlyArray<LiveReplyLike>;
};

type PersistedEventLike = Pick<TimelineEvent, "id"> &
  Pick<TimelineEvent, "message">;

/**
 * 正式消息是否已经覆盖了这条临时流式气泡。
 *
 * 两个绑定任一成立即算覆盖：落库消息的 id 等于该流式气泡的 eventID，
 * 或者落库消息的 preview_id 等于该流式气泡的 id。
 */
export function isLiveReplyPersisted(
  reply: LiveReplyLike,
  events: ReadonlyArray<PersistedEventLike>,
): boolean {
  return events.some(
    (event) =>
      event.id === reply.eventID || event.message?.preview_id === reply.id,
  );
}

/**
 * 还没上屏的临时流式气泡。
 *
 * 必须传入「当前真正渲染出来的事件」，不能用全量时间线：否则正式消息已落库、
 * 但还没被逐条放出来时，流式气泡就先被撤掉，中间出现空窗。
 */
export function selectPendingReplies<T extends LiveReplyLike>(
  replies: ReadonlyArray<T>,
  visibleEvents: ReadonlyArray<PersistedEventLike>,
): T[] {
  return replies.filter(
    (reply) => !isLiveReplyPersisted(reply, visibleEvents),
  );
}

/**
 * 需要立即放出到屏幕的最新生序号（不走逐条放出节奏）。
 *
 * 1. 事件的 id 已与某个流式气泡绑定（预览原位的 key 映射）；
 * 2. 事件 id 等于某个流式气泡落库后的 eventID（即使没有 preview_id 或 Attempt 已换轮）；
 * 3. 事件属于某次 Attempt 且 preview_id 命中该轮流式气泡。
 *
 * 这样流式气泡撤除与正式消息上屏永远发生在同一帧，不依赖固定延时。
 */
export function computeRevealThrough(
  orderedEvents: ReadonlyArray<
    Pick<TimelineEvent, "id" | "sequence" | "attempt_id" | "message">
  >,
  previewKeys: ReadonlyMap<string, string>,
  outputs: ReadonlyArray<LiveOutputLike>,
): number {
  return orderedEvents.reduce((sequence, event) => {
    const boundByPreviewKey = previewKeys.has(event.id);
    const boundByEventID = outputs.some((output) =>
      output.replies.some((reply) => reply.eventID === event.id),
    );
    const boundByAttemptPreview =
      !boundByPreviewKey &&
      !boundByEventID &&
      outputs.some(
        (output) =>
          output.attemptID === event.attempt_id &&
          output.replies.some(
            (reply) => reply.id === event.message?.preview_id,
          ),
      );
    return boundByPreviewKey || boundByEventID || boundByAttemptPreview
      ? Math.max(sequence, event.sequence)
      : sequence;
  }, 0);
}
