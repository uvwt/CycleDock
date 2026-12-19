import type { TimelineEvent } from "../../shared/api/types";
import { isReadCursorMessageEvent } from "./unreadDivider.ts";

type SequenceOnlyEvent = Pick<TimelineEvent, "type" | "sequence">;

/**
 * 统计「用户离开底部之后才到达、尚未看到」的可见消息条数。
 *
 * baselineSequence 是用户离开底部那一刻已经看到的最新消息序号（可为 0）；
 * 只计入 comment / message 两类推进已读游标的气泡，与未读分隔符口径一致，
 * 因此上方历史未读不会被算成下方新消息，也不会把系统事件混进计数。
 */
export function countUnseenBelow(
  events: ReadonlyArray<SequenceOnlyEvent>,
  baselineSequence: number | null,
): number {
  if (baselineSequence === null) return 0;
  let count = 0;
  for (const event of events) {
    if (!isReadCursorMessageEvent(event)) continue;
    if (event.sequence > baselineSequence) count += 1;
  }
  return count;
}

/**
 * 决定底部两个入口的可见性：两者可以同时出现，但语义各自独立。
 *
 * - 只要下方还有没看到的内容，就给「回到最新消息」（朝下、指向最新一条）；
 * - 上方历史未读沿用原有「查看未读 N 条消息」入口，不因下方箭头出现而被压掉。
 */
export function resolveScrollAffordances(params: {
  nearBottom: boolean;
  unreadPillVisible: boolean;
}): { showLatestJump: boolean; showUnreadPill: boolean } {
  return {
    showLatestJump: !params.nearBottom,
    showUnreadPill: params.unreadPillVisible,
  };
}

/** 「回到最新消息」按钮文案：方向与目标始终指向最新一条，计数只代表下方新消息。 */
export function latestJumpCopy(unseenBelow: number): {
  key: string;
  count: number;
} {
  return unseenBelow > 0
    ? { key: "回到最新消息（{{count}} 条新消息）", count: unseenBelow }
    : { key: "回到最新消息", count: 0 };
}
