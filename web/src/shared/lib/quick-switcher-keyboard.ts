import type { Card } from "../api/types";
import type { FocusCardSection } from "./card-focus";
import type { DiscussionListSections } from "../../features/chat/discussion-sidebar-model";
import type {
  PlanSidebarGroup,
  PlanSidebarGroupKey,
} from "../../features/plans/plan-sidebar-model";
import type { SwitcherTab } from "./quick-switcher-tabs";

export const QUICK_SWITCHER_DESKTOP_MEDIA_QUERY = "(min-width: 768px)";

export interface VisibleSwitcherCardsInput {
  activeTab: SwitcherTab;
  hasSearch: boolean;
  currentList: readonly Card[];
  showFocusSectionHeaders: boolean;
  focusSections: readonly FocusCardSection[];
  discussionSections: DiscussionListSections | null;
  discussionMutedExpanded: boolean;
  ongoingGroups: readonly PlanSidebarGroup[];
  ongoingExpandedGroups: readonly PlanSidebarGroupKey[];
}

/**
 * 收集当前快速切换面板中真实可见、按渲染自上而下顺序排列的可跳转卡片列表。
 * 折叠中的免打扰讨论和已折叠定时任务分组不会纳入键盘导航目标，避免高亮落到隐藏卡片上。
 */
export function collectVisibleSwitcherCards({
  activeTab,
  hasSearch,
  currentList,
  showFocusSectionHeaders,
  focusSections,
  discussionSections,
  discussionMutedExpanded,
  ongoingGroups,
  ongoingExpandedGroups,
}: VisibleSwitcherCardsInput): Card[] {
  if (currentList.length === 0) {
    return [];
  }

  if (showFocusSectionHeaders) {
    return focusSections.flatMap((section) => section.cards);
  }

  if (discussionSections && discussionSections.muted.length > 0) {
    return [
      ...discussionSections.pinned,
      ...(discussionMutedExpanded ? discussionSections.muted : []),
      ...discussionSections.regular,
    ];
  }

  if (activeTab === "ongoing" && !hasSearch && ongoingGroups.length > 0) {
    const visible: Card[] = [];
    for (const group of ongoingGroups) {
      const isCollapsible =
        group.key === "muted" || group.key === "inactive";
      if (!isCollapsible || ongoingExpandedGroups.includes(group.key)) {
        visible.push(...group.cards);
      }
    }
    return visible;
  }

  return [...currentList];
}

/**
 * 在可见列表长度范围内循环移动高亮索引；列表为空时返回 -1 表示不高亮。
 */
export function stepCircularIndex(
  currentIndex: number,
  length: number,
  delta: 1 | -1,
): number {
  if (length <= 0) {
    return -1;
  }
  if (currentIndex < 0 || currentIndex >= length) {
    return delta > 0 ? 0 : length - 1;
  }
  return (currentIndex + delta + length) % length;
}

/**
 * 按当前实际渲染的顶部 Tab 顺序循环切换上一个 / 下一个分组。
 */
export function stepSwitcherTab(
  tabs: readonly SwitcherTab[],
  activeTab: SwitcherTab,
  delta: 1 | -1,
): SwitcherTab {
  if (tabs.length === 0) {
    return activeTab;
  }
  const currentIndex = tabs.indexOf(activeTab);
  const nextIndex = stepCircularIndex(currentIndex, tabs.length, delta);
  return tabs[nextIndex] ?? activeTab;
}

/**
 * 判断键盘事件是否处于中文/日文等输入法组词态（兼容原生与 React 合成事件及旧浏览器 keyCode=229）。
 */
export function isImeComposingEvent(event: {
  isComposing?: boolean;
  keyCode?: number;
  nativeEvent?: {
    isComposing?: boolean;
    keyCode?: number;
  };
}): boolean {
  return Boolean(
    event.isComposing ||
      event.nativeEvent?.isComposing ||
      event.keyCode === 229 ||
      event.nativeEvent?.keyCode === 229,
  );
}

/**
 * 仅在搜索框内容为空时允许 ← / → 切换顶部 Tab，避免干扰搜索文本内的光标移动。
 */
export function canSwitchQuickSwitcherTabByArrow(searchQuery: string): boolean {
  return searchQuery.length === 0;
}

/**
 * 仅在桌面端（>= 768px）打开快速切换面板时自动聚焦搜索框，避免移动端误弹软键盘。
 */
export function isDesktopQuickSwitcherViewport(
  win: Pick<Window, "matchMedia" | "innerWidth"> | undefined = typeof window !==
  "undefined"
    ? window
    : undefined,
): boolean {
  if (!win) {
    return false;
  }
  if (typeof win.matchMedia === "function") {
    return win.matchMedia(QUICK_SWITCHER_DESKTOP_MEDIA_QUERY).matches;
  }
  return win.innerWidth >= 768;
}
