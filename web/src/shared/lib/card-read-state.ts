import type { Card } from "../api/types.ts";

/**
 * 判断一张卡片是否处于未读状态（用于左滑按钮 / 操作菜单文案切换）。
 * 当卡片为当前激活卡片时，只有用户显式标为未读（marked_unread === true）才视为未读；
 * 非当前激活卡片则由 unread 或 marked_unread 任一成立判定为未读。
 */
export function isCardUnread(
  card: Pick<Card, "unread" | "marked_unread">,
  isActive: boolean = false,
): boolean {
  if (card.marked_unread) return true;
  if (isActive) return false;
  return Boolean(card.unread);
}

/**
 * 汇总一组卡片里的未读卡片 ID，口径与 `isCardUnread` 完全一致：
 * 当前打开着的那张卡只有被手动标为未读才算未读，其余卡片看 unread / marked_unread。
 *
 * 列表徽标、未读筛选、分组「未读」计数和「一键已读」都走这一个口径，
 * 避免入口之间出现「数了 13 张、只清掉 10 张」这类假计数。
 */
export function getUnreadCardIDs(
  cards: readonly Pick<Card, "id" | "unread" | "marked_unread">[],
  activeCardID?: string,
): string[] {
  const ids: string[] = [];
  for (const card of cards) {
    if (isCardUnread(card, Boolean(activeCardID && card.id === activeCardID))) {
      ids.push(card.id);
    }
  }
  return ids;
}

/**
 * 判断当前 Tab 是否允许出现「一键已读」入口。
 *
 * 用户明确要求批量已读只落在「待验收」分组，不要在焦点、最近、讨论、定时任务、
 * 待办、进行中、已完成等其他 Tab 暴露，避免一键清掉范围外的未读状态。
 */
export function isSwitcherBatchReadTab(tab: string): boolean {
  return tab === "review";
}

/**
 * 快速切卡面板「一键已读」的候选集：只在「待验收」Tab 下生效。
 *
 * 传入的 `reviewList` 应是待验收分组经搜索过滤后的当前列表；口径仍走 `getUnreadCardIDs`，
 * 与列表未读徽标和分组未读计数保持一致。其他 Tab 一律返回空集合，
 * 即使调用方传了非空列表也不会提交任何卡片。
 */
export function getReviewTabUnreadIDs(
  activeTab: string,
  reviewList: readonly Pick<Card, "id" | "unread" | "marked_unread">[],
  activeCardID?: string,
): string[] {
  if (!isSwitcherBatchReadTab(activeTab)) return [];
  return getUnreadCardIDs(reviewList, activeCardID);
}

/**
 * 追踪当前已打开卡片被用户手动「标为未读」时的自动已读抑制状态。
 *
 * 规则：
 * 1. 用户在列表中把当前正在查看的卡片手动标为未读时，记录当时的可见消息序号（baselineSequence）；
 * 2. 只要用户仍停留在同一张卡片且可见消息序号没有推进（<= baselineSequence），禁止自动触发 markCardRead；
 * 3. 一旦出现下列任一动作，立即解除抑制并恢复自动已读：
 *    - 用户手动点击「标为已读」；
 *    - 用户重新点击该列表项切入该卡片，或切换到其他卡片再切回；
 *    - 该卡片收到或发送了新消息（latestVisibleMessageSequence > baselineSequence）。
 */
export interface AutoReadSuppressionStore {
  markSuppressed(cardID: string, baselineSequence: number): void;
  clearSuppressed(cardID: string): void;
  clearAllExcept(activeCardID: string): void;
  shouldSuppressAutoRead(cardID: string, latestVisibleSequence: number): boolean;
  reset(): void;
}

export function createAutoReadSuppressionStore(): AutoReadSuppressionStore {
  const suppressedByCardID = new Map<string, number>();

  return {
    markSuppressed(cardID: string, baselineSequence: number) {
      if (!cardID) return;
      suppressedByCardID.set(cardID, Math.max(0, baselineSequence || 0));
    },
    clearSuppressed(cardID: string) {
      if (!cardID) return;
      suppressedByCardID.delete(cardID);
    },
    clearAllExcept(activeCardID: string) {
      for (const id of Array.from(suppressedByCardID.keys())) {
        if (id !== activeCardID) {
          suppressedByCardID.delete(id);
        }
      }
    },
    shouldSuppressAutoRead(
      cardID: string,
      latestVisibleSequence: number,
    ): boolean {
      if (!cardID) return false;
      const baseline = suppressedByCardID.get(cardID);
      if (baseline === undefined) return false;
      const currentSeq = Math.max(0, latestVisibleSequence || 0);
      if (currentSeq > baseline) {
        suppressedByCardID.delete(cardID);
        return false;
      }
      return true;
    },
    reset() {
      suppressedByCardID.clear();
    },
  };
}

export const activeCardAutoReadSuppression = createAutoReadSuppressionStore();
