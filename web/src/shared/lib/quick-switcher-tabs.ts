import type { CardVisualStatus } from "./card-focus";

/**
 * 快速切换器分类 Tab 固定顺序：
 * 将最常用的「焦点 → 最近聊过 → 讨论 → 定时」置前，其余任务状态按原相对顺序紧随其后。
 */
export const QUICK_SWITCHER_TAB_ORDER = [
  "focus",
  "recent",
  "discussion",
  "ongoing",
  "todo",
  "working",
  "review",
  "done",
] as const;

export type SwitcherTab = (typeof QUICK_SWITCHER_TAB_ORDER)[number];

type TabBadge = { count: number; status: CardVisualStatus };

// 「最近聊过」是有上限的历史列表，条数不表示有待处理的事项。
export function getSwitcherTabBadge(
  tab: SwitcherTab,
  badges: Record<Exclude<SwitcherTab, "recent">, TabBadge>,
): TabBadge | null {
  if (tab === "recent") return null;
  const badge = badges[tab];
  return badge.count > 0 ? badge : null;
}
