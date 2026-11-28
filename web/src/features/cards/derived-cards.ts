import type { Card } from "../../shared/api/types";

/** 讨论卡片「已派生卡片」默认折叠展示上限，超出后默认收起其余项。 */
export const DERIVED_CARDS_COLLAPSED_LIMIT = 4;

/**
 * 派生卡片展示优先级（数值越小越靠前）：
 * 0：活跃/需关注（进行中、待验收、运行中的定时卡、活跃讨论）
 * 1：待开始或已暂停（未开始待办、已暂停定时卡）
 * 2：已完成或已归档
 */
function getDerivedCardPriority(card: Card): number {
  if (card.kind === "ongoing") {
    if (card.ongoing_state === "active") return 0;
    if (card.ongoing_state === "paused") return 1;
    return 2;
  }
  if (card.kind === "discussion") {
    return card.discussion_state === "archived" ? 2 : 0;
  }
  if (card.todo_state === "working" || card.todo_state === "review") return 0;
  if (card.todo_state === "done") return 2;
  return 1;
}

function parseCardTimestamp(card: Card): number {
  const raw = card.updated_at || card.created_at;
  if (!raw) return 0;
  const parsed = Date.parse(raw);
  return Number.isNaN(parsed) ? 0 : parsed;
}

/** 筛选当前讨论卡片派生的子卡片，并按活跃优先级与最近更新时间倒序排列。 */
export function selectDerivedCards(
  card: Pick<Card, "id" | "kind">,
  projectCards: readonly Card[],
): Card[] {
  if (card.kind !== "discussion") return [];
  return projectCards
    .filter((item) => item.source_discussion_id === card.id)
    .sort((a, b) => {
      const priorityDiff =
        getDerivedCardPriority(a) - getDerivedCardPriority(b);
      if (priorityDiff !== 0) return priorityDiff;
      const timeDiff = parseCardTimestamp(b) - parseCardTimestamp(a);
      if (timeDiff !== 0) return timeDiff;
      return a.id.localeCompare(b.id);
    });
}

export type DerivedCardsView = {
  totalCount: number;
  hasOverflow: boolean;
  isExpanded: boolean;
  visibleCards: Card[];
};

/** 计算已派生卡片列表在当前展开态下的可见切片与溢出标记。 */
export function getDerivedCardsView(
  cards: readonly Card[],
  expanded: boolean,
  limit = DERIVED_CARDS_COLLAPSED_LIMIT,
): DerivedCardsView {
  const totalCount = cards.length;
  const hasOverflow = totalCount > limit;
  const isExpanded = hasOverflow && expanded;
  const visibleCards = isExpanded ? [...cards] : cards.slice(0, limit);
  return {
    totalCount,
    hasOverflow,
    isExpanded,
    visibleCards,
  };
}
