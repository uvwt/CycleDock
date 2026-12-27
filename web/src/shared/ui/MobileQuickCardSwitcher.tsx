import { Fragment, useState, useMemo, useCallback, useEffect, useRef } from "react";
import { useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import {
  BellOff,
  Check,
  CheckCheck,
  ChevronDown,
  ChevronRight,
  History,
  Layers,
  ListChecks,
  ListTodo,
  Loader2,
  MessageSquare,
  PlayCircle,
  Search,
  ShieldCheck,
  CheckCircle2,
  CalendarClock,
  Pin,
  Sparkles,
  X,
} from "lucide-react";
import {
  Sheet as UISheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
} from "./sheet";
import type { Card } from "../api/types";
import { api } from "../api/client";
import { keys } from "../../app/query";
import { CardStatusDot, getCardVisualStatus } from "./CardStatusDot";
import {
  EXTERNAL_CLAIM_BADGE_CLASS,
  formatClaimSummary,
  getCardClaim,
} from "../lib/card-claim";
import {
  buildFocusSummary,
  getCardFocusReason,
  getFocusCardVisualStatus,
  groupFocusCards,
  resolveQuickSwitcherFocusMessage,
} from "../lib/card-focus";
import { patchCachedCard, removeCachedCard } from "../lib/card-cache";
import { useCardNotificationMute } from "../lib/useCardNotificationMute";
import {
  activeCardAutoReadSuppression,
  getReviewTabUnreadIDs,
} from "../lib/card-read-state";
import {
  useBatchMarkCardsRead,
  useCardReadState,
} from "../lib/useCardReadState";
import {
  buildDiscussionListSections,
  getUnreadDiscussionCardIDs,
  shouldDefaultExpandMutedDiscussions,
} from "../../features/chat/discussion-sidebar-model";
import {
  buildPlanSidebarGroups,
  getDefaultExpandedPlanGroups,
  getPlanCardFocusReason,
  getPlanCardVisualStatus,
  getUnreadPlanCardIDs,
  isPlanActivelyRunning,
  type PlanSidebarGroupKey,
} from "../../features/plans/plan-sidebar-model";
import { CheckinDisabledTag } from "./CheckinDisabledTag";
import { PlanRunningBadge } from "../../features/plans/PlanRunningBadge";
import { OngoingHealthBadge } from "./OngoingHealthBadge";
import {
  isAllReviewSelected,
  isReviewTodoCard,
  reconcileReviewSelection,
  toggleReviewSelection,
  toggleSelectAllReview,
} from "../lib/review-acceptance";
import {
  useBatchCompleteReviewCards,
  useCompleteReviewCard,
} from "../lib/useCompleteReviewCard";
import { CardRowActionSheet } from "../../features/cards/CardRowActionSheet";
import { buildCardSwipeActions } from "../../features/cards/card-swipe-actions";
import { ConfirmDialog } from "./components";
import { EditCardDialog } from "./EditCardDialog";
import { SwipeActionGroup, SwipeableRow } from "./SwipeableRow";
import { cn, safeRandomUUID } from "../lib/utils";
import { formatRelativeTime } from "../lib/relative-time";
import {
  buildRecentChatFocus,
  buildRecentChatMap,
  selectRecentChatCards,
} from "../lib/quick-switcher-recent";
import {
  QUICK_SWITCHER_TAB_ORDER,
  getSwitcherTabBadge,
  type SwitcherTab,
} from "../lib/quick-switcher-tabs";
import {
  canSwitchQuickSwitcherTabByArrow,
  collectVisibleSwitcherCards,
  isDesktopQuickSwitcherViewport,
  isImeComposingEvent,
  stepCircularIndex,
  stepSwitcherTab,
} from "../lib/quick-switcher-keyboard";

/** 「最近」点选时要回到的本人发言位置：Timeline 事件 ID 与事件序号。 */
type RecentChatFocus = {
  eventID: string;
  sequence: number;
  readThroughSequence?: number;
};

export interface QuickCardSwitcherTriggerProps {
  projectID: string;
  activeCardID?: string;
  activeAttemptStatus?: string;
  className?: string;
  onClick: () => void;
}

/**
 * 快速切换入口按钮
 * 仅负责渲染触发按钮与全局焦点（待确认 / 巡检异常 / 正在运行 / 未读回复 / 待验收 / 进行中 / 已置顶）角标，
 * 支持在移动端顶栏、桌面端工具栏等不同布局区域多次复用，避免重复挂载底层 SheetPortal 与全局键盘监听。
 */
export function QuickCardSwitcherTrigger({
  projectID,
  activeCardID,
  activeAttemptStatus,
  className = "",
  onClick,
}: QuickCardSwitcherTriggerProps) {
  const { t } = useTranslation();
  const cardsQuery = useQuery({
    queryKey: keys.cards(projectID),
    queryFn: () => api.cards(projectID),
    enabled: Boolean(projectID),
  });

  const cards: Card[] = useMemo(() => cardsQuery.data || [], [cardsQuery.data]);

  const focusSummary = useMemo(
    () => buildFocusSummary(cards, activeCardID, activeAttemptStatus),
    [cards, activeCardID, activeAttemptStatus],
  );

  const activeBadgeCount = focusSummary.cards.length;
  const badgeColorClass =
    focusSummary.highestVisualStatus === "answering"
      ? "bg-emerald-500 text-white shadow-[0_0_8px_rgba(16,185,129,0.5)]"
      : focusSummary.highestVisualStatus === "approval"
        ? "bg-orange-500 text-white shadow-[0_0_6px_rgba(249,115,22,0.45)]"
        : focusSummary.highestVisualStatus === "critical"
          ? "bg-rose-500 text-white shadow-[0_0_6px_rgba(244,63,94,0.45)]"
          : focusSummary.highestVisualStatus === "warning"
            ? "bg-amber-500 text-white shadow-[0_0_6px_rgba(245,158,11,0.45)]"
            : focusSummary.highestVisualStatus === "unread"
              ? "bg-sky-500 text-white shadow-[0_0_6px_rgba(14,165,233,0.45)]"
              : "bg-primary text-primary-foreground shadow";

  return (
    <button
      type="button"
      title={t("快速切换卡片 (⌘K)")}
      aria-label={t("快速切换卡片 (⌘K)")}
      onClick={onClick}
      className={cn(
        "relative inline-flex size-8 shrink-0 items-center justify-center rounded-lg border border-line bg-surface text-muted-foreground shadow-xs transition hover:bg-muted hover:text-foreground",
        className,
      )}
    >
      <Layers className="size-4" />
      {activeBadgeCount > 0 && (
        <span
          className={cn(
            "absolute -top-1 -right-1 flex h-4 min-w-4 items-center justify-center rounded-full px-1 text-[10px] font-bold tabular-nums",
            badgeColorClass,
          )}
        >
          {activeBadgeCount > 99 ? "99+" : activeBadgeCount}
        </span>
      )}
    </button>
  );
}

export interface QuickCardSwitcherModalProps {
  projectID: string;
  activeCardID?: string;
  activeAttemptStatus?: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

/**
 * 快速切换弹窗本体
 * 负责全局 ⌘K/Ctrl+K 快捷键、Tab 分类筛选、滑动操作与卡片跳转导航。
 * 移动端以标准底部 Sheet 呈现，桌面端转换为居中命令面板，且动画采用平滑渐隐缩放以消除位移冲突与掉帧。
 */
export function QuickCardSwitcherModal({
  projectID,
  activeCardID,
  activeAttemptStatus,
  open,
  onOpenChange,
}: QuickCardSwitcherModalProps) {
  const { t } = useTranslation();
  const navigate = useNavigate();

  const cardsQuery = useQuery({
    queryKey: keys.cards(projectID),
    queryFn: () => api.cards(projectID),
    enabled: Boolean(projectID),
  });

  const cards: Card[] = useMemo(() => cardsQuery.data || [], [cardsQuery.data]);

  // 分组统计与列表
  const {
    todoCards,
    workingCards,
    reviewCards,
    discussionCards,
    ongoingCards,
    doneCards,
  } = useMemo(() => {
    const todo: Card[] = [];
    const working: Card[] = [];
    const review: Card[] = [];
    const discussions: Card[] = [];
    const ongoing: Card[] = [];
    const done: Card[] = [];

    for (const card of cards) {
      if (card.kind === "discussion") {
        discussions.push(card);
        continue;
      }
      if (card.kind === "todo") {
        if (card.todo_state === "todo") {
          todo.push(card);
        } else if (card.todo_state === "working") {
          working.push(card);
        } else if (card.todo_state === "review") {
          review.push(card);
        } else if (card.todo_state === "done") {
          done.push(card);
        }
      } else if (card.kind === "ongoing") {
        // 定时任务与周期卡片归入专门的定时任务分类
        ongoing.push(card);
      }
    }

    // 排序：有置顶排前面，其次最新更新
    const sortFn = (a: Card, b: Card) => {
      const aPinned = Boolean(a.pinned_at);
      const bPinned = Boolean(b.pinned_at);
      if (aPinned !== bPinned) return aPinned ? -1 : 1;
      if (aPinned && bPinned) {
        return (b.pinned_at || "").localeCompare(a.pinned_at || "");
      }
      return b.updated_at.localeCompare(a.updated_at);
    };

    return {
      todoCards: todo.sort(sortFn),
      workingCards: working.sort(sortFn),
      reviewCards: review.sort(sortFn),
      discussionCards: discussions.sort(sortFn),
      ongoingCards: ongoing.sort(sortFn),
      doneCards: done.sort(sortFn),
    };
  }, [cards]);

  const focusSummary = useMemo(
    () => buildFocusSummary(cards, activeCardID, activeAttemptStatus),
    [cards, activeCardID, activeAttemptStatus],
  );
  const focusCards = focusSummary.cards;
  const activeBadgeCount = focusCards.length;

  const [selectedTab, setSelectedTab] = useState<SwitcherTab | null>(null);
  const [searchQuery, setSearchQuery] = useState("");
  const [batchProjectID, setBatchProjectID] = useState<string | null>(null);
  const [selectedReviewIDs, setSelectedReviewIDs] = useState<Set<string>>(
    () => new Set(),
  );
  const searchInputRef = useRef<HTMLInputElement>(null);
  const listContainerRef = useRef<HTMLDivElement>(null);
  const cardRowRefs = useRef<Map<string, HTMLDivElement>>(new Map());
  const tabButtonRefs = useRef<Map<SwitcherTab, HTMLButtonElement>>(new Map());
  const keyboardNavigatingRef = useRef(false);
  const lastPointerPosRef = useRef<{ x: number; y: number } | null>(null);
  const navigationSourceRef = useRef<"keyboard" | "pointer" | "reset">("reset");
  const [highlightState, setHighlightState] = useState<{
    listKey: string;
    index: number;
  } | null>(null);
  const [keyboardNavSeq, setKeyboardNavSeq] = useState(0);

  const defaultTab = useMemo((): SwitcherTab => {
    // 只要存在需要关注的焦点卡片（待确认 / 巡检异常 / 正在运行 / 未读回复 / 待验收 / 进行中 / 已置顶），
    // 打开面板时默认定位到「焦点」Tab，让手机上滑或 ⌘K 首屏即可一眼扫完所有动态。
    if (focusCards.length > 0) {
      return "focus";
    }
    if (activeCardID) {
      const currentCard = cards.find((c) => c.id === activeCardID);
      if (currentCard) {
        if (currentCard.kind === "discussion") return "discussion";
        if (currentCard.kind === "ongoing") return "ongoing";
        if (currentCard.kind === "todo") {
          if (currentCard.todo_state === "todo") return "todo";
          if (currentCard.todo_state === "review") return "review";
          if (currentCard.todo_state === "done") return "done";
          return "working";
        }
      }
    }
    return "discussion";
  }, [activeCardID, cards, focusCards.length]);

  const activeTab = selectedTab || defaultTab;

  const exitBatchMode = useCallback(() => {
    setBatchProjectID(null);
    setSelectedReviewIDs(new Set());
  }, []);

  const handleTabChange = useCallback(
    (tab: SwitcherTab) => {
      setSelectedTab(tab);
      if (tab !== "review") {
        exitBatchMode();
      }
    },
    [exitBatchMode],
  );

  const handleOpenChange = useCallback(
    (nextOpen: boolean) => {
      keyboardNavigatingRef.current = false;
      lastPointerPosRef.current = null;
      navigationSourceRef.current = "reset";
      setHighlightState(null);
      if (!nextOpen) {
        setSelectedTab(null);
        setSearchQuery("");
        exitBatchMode();
      }
      onOpenChange(nextOpen);
    },
    [exitBatchMode, onOpenChange],
  );

  useEffect(() => {
    if (!open) return;
    if (isDesktopQuickSwitcherViewport()) {
      const raf = requestAnimationFrame(() => {
        if (document.activeElement !== searchInputRef.current) {
          searchInputRef.current?.focus();
        }
      });
      return () => cancelAnimationFrame(raf);
    }
  }, [open]);

  const queryClient = useQueryClient();
  const [deleteTarget, setDeleteTarget] = useState<Card | null>(null);
  const [editTarget, setEditTarget] = useState<Card | null>(null);
  const [sheetTargetID, setSheetTargetID] = useState<string | null>(null);

  const mainDiscussion = useQuery({
    queryKey: keys.mainDiscussion(projectID),
    queryFn: () => api.mainDiscussion(projectID),
    enabled: open && Boolean(projectID),
  });
  const mainDiscussionID = mainDiscussion.data?.id || "";

  // 「最近」和卡片列表是两条独立查询：面板打开时才拉取本人发言，
  // 不在每次卡片列表刷新时额外增加请求。
  const recentChatsQuery = useQuery({
    queryKey: keys.recentChats(projectID),
    queryFn: () => api.recentChats(projectID),
    enabled: open && Boolean(projectID),
  });
  const recentChatsByCardID = useMemo(
    () => buildRecentChatMap(recentChatsQuery.data),
    [recentChatsQuery.data],
  );
  // 只保留当前快速切换可见的会话，并按本人最后发言时间倒序。
  // 服务端每个会话只返回一条本人最新发言，因此这里天然是「每会话一行」。
  const recentCards = useMemo(
    () => selectRecentChatCards(cards, recentChatsQuery.data),
    [cards, recentChatsQuery.data],
  );

  const pinMutation = useMutation({
    mutationFn: ({ id, pinned }: { id: string; pinned: boolean }) =>
      api.pinCard(id, pinned),
    onMutate: ({ id, pinned }) => {
      const target = cards.find((item) => item.id === id);
      const prevPinnedAt = target?.pinned_at;
      patchCachedCard(queryClient, id, projectID, {
        pinned_at: pinned ? new Date().toISOString() : undefined,
      });
      return { prevPinnedAt };
    },
    onSuccess: (updated) => {
      patchCachedCard(queryClient, updated.id, projectID, updated);
      void queryClient.invalidateQueries({ queryKey: keys.cards(projectID) });
    },
    onError: (_err, variables, context) => {
      patchCachedCard(queryClient, variables.id, projectID, {
        pinned_at: context?.prevPinnedAt,
      });
    },
  });

  const muteMutation = useCardNotificationMute();
  const readStateMutation = useCardReadState();
  const batchMarkRead = useBatchMarkCardsRead(projectID);
  const completeReviewMutation = useCompleteReviewCard();
  const batchComplete = useBatchCompleteReviewCards(projectID);

  const handleSelectCard = useCallback(
    (targetCard: Card, focusMessage?: RecentChatFocus) => {
      activeCardAutoReadSuppression.clearSuppressed(targetCard.id);
      if (
        targetCard.id === activeCardID &&
        targetCard.marked_unread &&
        typeof focusMessage?.readThroughSequence !== "number"
      ) {
        readStateMutation.mutate({
          id: targetCard.id,
          unread: false,
          projectID: targetCard.project_id,
          isActive: true,
        });
      }
      if (
        targetCard.id === activeCardID &&
        typeof focusMessage?.readThroughSequence === "number"
      ) {
        // 已在当前卡片内再次定位到较早的人工回复时，会话不会重新初始化；
        // 这里同样只按该回复序号推进已读游标，不吞掉后续消息。
        const upToSequence = focusMessage.readThroughSequence;
        void api
          .markCardRead(targetCard.id, upToSequence)
          .then(() =>
            queryClient.invalidateQueries({
              queryKey: keys.cards(targetCard.project_id),
            }),
          )
          .catch(() => {});
      }
      setSelectedTab(null);
      setSearchQuery("");
      setHighlightState(null);
      onOpenChange(false);
      const path =
        targetCard.kind === "discussion"
          ? `/chat/${targetCard.project_id}/${targetCard.id}`
          : targetCard.kind === "ongoing"
            ? `/plans/${targetCard.project_id}/${targetCard.id}`
            : `/cards/${targetCard.project_id}/${targetCard.id}`;
      // 「最近」要回到本人那条发言：把定位随导航带过去，
      // 会话页据此在时间线里找回它，而不是照常停在最新消息。
      navigate(
        path,
        focusMessage
          ? {
              state: {
                focusMessage: { ...focusMessage, nonce: safeRandomUUID() },
              },
            }
          : undefined,
      );
    },
    [activeCardID, navigate, onOpenChange, queryClient, readStateMutation],
  );

  // 所有入口（鼠标点选、键盘、悬停跳转）统一走这里：
  // 「最近」带上本人最后一条发言的位置，其余 Tab 维持原有直接跳转。
  const handleActivateCard = useCallback(
    (targetCard: Card) => {
      const chat =
        activeTab === "recent" ? recentChatsByCardID.get(targetCard.id) : undefined;
      const recentFocus = buildRecentChatFocus(chat) ?? undefined;
      const focusMessage = resolveQuickSwitcherFocusMessage(
        targetCard,
        recentFocus,
        targetCard.id === activeCardID,
        activeAttemptStatus,
      );
      handleSelectCard(targetCard, focusMessage);
    },
    [activeCardID, activeAttemptStatus, activeTab, handleSelectCard, recentChatsByCardID],
  );
  const sheetTarget = useMemo(
    () => cards.find((item) => item.id === sheetTargetID) || null,
    [cards, sheetTargetID],
  );

  const deleteMutation = useMutation({
    mutationFn: (card: Card) => api.deleteCard(card.id),
    onSuccess: (_, deletedCard) => {
      removeCachedCard(queryClient, deletedCard);
      void queryClient.invalidateQueries({ queryKey: keys.cards(projectID) });
      setDeleteTarget(null);
    },
  });

  const currentList = useMemo(() => {
    const keyword = searchQuery.trim().toLowerCase();
    let baseList: Card[];
    switch (activeTab) {
      case "focus":
        baseList = keyword ? cards : focusCards;
        break;
      case "recent":
        baseList = recentCards;
        break;
      case "todo":
        baseList = todoCards;
        break;
      case "working":
        baseList = workingCards;
        break;
      case "review":
        baseList = reviewCards;
        break;
      case "discussion":
        baseList = discussionCards;
        break;
      case "ongoing":
        baseList = ongoingCards;
        break;
      case "done":
        baseList = doneCards;
        break;
      default:
        baseList = [];
    }
    if (!keyword) return baseList;
    return baseList.filter(
      (card) =>
        (card.title || "").toLowerCase().includes(keyword) ||
        (card.description || "").toLowerCase().includes(keyword),
    );
  }, [
    activeTab,
    searchQuery,
    cards,
    focusCards,
    recentCards,
    todoCards,
    workingCards,
    reviewCards,
    discussionCards,
    ongoingCards,
    doneCards,
  ]);

  const visibleReviewIDs = useMemo(
    () =>
      activeTab === "review"
        ? currentList.filter((card) => isReviewTodoCard(card)).map((card) => card.id)
        : [],
    [activeTab, currentList],
  );

  // 「一键已读」只落在「待验收」Tab：候选集是待验收分组经搜索过滤后的未读卡片。
  // 其他 Tab 恒为空（getReviewTabUnreadIDs 内部把关），避免入口被放开后误清范围外卡片；
  // 与列表徽标、未读计数共用 isCardUnread 口径，只清读状态，不影响选择、生命周期和置顶。
  const reviewUnreadIDs = useMemo(
    () => getReviewTabUnreadIDs(activeTab, currentList, activeCardID),
    [activeTab, currentList, activeCardID],
  );
  // 仅在「待验收」Tab 且存在待验收卡片时保持批量验收态，切换 Tab 或列表清空后自动退出
  const isBatchMode =
    Boolean(projectID) &&
    batchProjectID === projectID &&
    activeTab === "review" &&
    reviewCards.length > 0;
  const effectiveSelectedIDs = useMemo(
    () =>
      isBatchMode
        ? reconcileReviewSelection(selectedReviewIDs, visibleReviewIDs)
        : new Set<string>(),
    [isBatchMode, selectedReviewIDs, visibleReviewIDs],
  );
  const allVisibleReviewSelected = isAllReviewSelected(
    effectiveSelectedIDs,
    visibleReviewIDs,
  );

  const handleBatchSubmit = useCallback(async () => {
    const ids = Array.from(effectiveSelectedIDs);
    if (ids.length === 0) return;
    const result = await batchComplete.completeBatch(ids);
    if (result.failedIDs.length === 0) {
      exitBatchMode();
    } else {
      setSelectedReviewIDs(new Set(result.failedIDs));
    }
  }, [batchComplete, effectiveSelectedIDs, exitBatchMode]);

  const tabFocusMeta = useMemo(() => {
    const summarize = (list: Card[]) => {
      const summary = buildFocusSummary(
        list,
        activeCardID,
        activeAttemptStatus,
      );
      return {
        count: summary.cards.length,
        status: summary.highestVisualStatus,
      };
    };
    return {
      focus: {
        count: focusCards.length,
        status: focusSummary.highestVisualStatus,
      },
      discussion: summarize(discussionCards),
      todo: summarize(todoCards),
      working: summarize(workingCards),
      review: summarize(reviewCards),
      done: summarize(doneCards),
      ongoing: summarize(ongoingCards),
    };
  }, [
    activeCardID,
    activeAttemptStatus,
    focusCards.length,
    focusSummary.highestVisualStatus,
    discussionCards,
    todoCards,
    workingCards,
    reviewCards,
    doneCards,
    ongoingCards,
  ]);

  const tabs = useMemo(() => {
    const list: {
      id: SwitcherTab;
      label: string;
      icon: typeof PlayCircle;
      colorClasses: string;
    }[] = [
      {
        id: "focus",
        label: t("焦点"),
        icon: Sparkles,
        colorClasses:
          "data-[state=active]:text-primary dark:data-[state=active]:text-primary",
      },
      {
        id: "recent",
        label: t("最近"),
        icon: History,
        colorClasses:
          "data-[state=active]:text-teal-600 dark:data-[state=active]:text-teal-400",
      },
      {
        id: "discussion",
        label: t("讨论"),
        icon: MessageSquare,
        colorClasses:
          "data-[state=active]:text-indigo-600 dark:data-[state=active]:text-indigo-400",
      },
      {
        id: "ongoing",
        label: t("定时任务"),
        icon: CalendarClock,
        colorClasses:
          "data-[state=active]:text-violet-600 dark:data-[state=active]:text-violet-400",
      },
      {
        id: "todo",
        label: t("待办"),
        icon: ListTodo,
        colorClasses:
          "data-[state=active]:text-slate-700 dark:data-[state=active]:text-slate-300",
      },
      {
        id: "working",
        label: t("进行中"),
        icon: PlayCircle,
        colorClasses:
          "data-[state=active]:text-sky-600 dark:data-[state=active]:text-sky-400",
      },
      {
        id: "review",
        label: t("待验收"),
        icon: ShieldCheck,
        colorClasses:
          "data-[state=active]:text-amber-600 dark:data-[state=active]:text-amber-400",
      },
      {
        id: "done",
        label: t("已完成"),
        icon: CheckCircle2,
        colorClasses:
          "data-[state=active]:text-emerald-600 dark:data-[state=active]:text-emerald-400",
      },
    ];
    list.sort(
      (a, b) =>
        QUICK_SWITCHER_TAB_ORDER.indexOf(a.id) -
        QUICK_SWITCHER_TAB_ORDER.indexOf(b.id),
    );
    return list;
  }, [t]);
  const renderedTabIDs = useMemo(() => tabs.map((tab) => tab.id), [tabs]);

  // 仅在「焦点」Tab 且未输入搜索词时按语义轻分组（需要关注 / 置顶常驻 / 进行中）；
  // 只有同时存在至少 2 个分组时才显示分隔标题，避免单一分组时出现多余小标题。
  const focusSections = useMemo(() => {
    if (activeTab !== "focus" || searchQuery.trim() !== "") {
      return [];
    }
    return groupFocusCards(focusCards, activeCardID, activeAttemptStatus);
  }, [activeTab, searchQuery, focusCards, activeCardID, activeAttemptStatus]);

  const showFocusSectionHeaders = focusSections.length > 1;

  // 讨论与定时任务 Tab 在非搜索态复用与侧边栏一致的免打扰折叠分组与置顶外留规则。
  const hasSearch = searchQuery.trim().length > 0;
  const discussionSections = useMemo(
    () =>
      activeTab === "discussion" && !hasSearch
        ? buildDiscussionListSections(discussionCards, {
            mainDiscussionID,
            activeCardID,
            activeAttemptStatus,
          })
        : null,
    [
      activeTab,
      hasSearch,
      discussionCards,
      mainDiscussionID,
      activeCardID,
      activeAttemptStatus,
    ],
  );
  const mutedDiscussionUnreadIDs = useMemo(
    () =>
      discussionSections
        ? getUnreadDiscussionCardIDs(discussionSections.muted, activeCardID)
        : [],
    [discussionSections, activeCardID],
  );
  const discussionMutedContextKey = `${open ? "open" : "closed"}:${projectID}:${activeCardID || ""}:${discussionSections?.muted.some((c) => c.id === activeCardID) ? "muted" : "normal"}`;
  const [manualDiscussionMuted, setManualDiscussionMuted] = useState<{
    contextKey: string;
    expanded: boolean;
  } | null>(null);
  const discussionMutedExpanded =
    manualDiscussionMuted?.contextKey === discussionMutedContextKey
      ? manualDiscussionMuted.expanded
      : discussionSections
        ? shouldDefaultExpandMutedDiscussions(discussionSections.muted, {
            activeCardID,
          })
        : false;

  const ongoingGroups = useMemo(
    () =>
      activeTab === "ongoing" && !hasSearch
        ? buildPlanSidebarGroups(ongoingCards, {
            activeCardID,
            activeAttemptStatus,
          })
        : [],
    [activeTab, hasSearch, ongoingCards, activeCardID, activeAttemptStatus],
  );
  const ongoingActiveGroupKey =
    ongoingGroups.find((group) =>
      group.cards.some((card) => card.id === activeCardID),
    )?.key || "";
  const ongoingExpansionContextKey = `${open ? "open" : "closed"}:${projectID}:${activeCardID || ""}:${ongoingActiveGroupKey}`;
  const defaultOngoingExpanded = useMemo(
    () =>
      getDefaultExpandedPlanGroups(ongoingGroups, {
        activeCardID,
      }),
    [ongoingGroups, activeCardID],
  );
  const [manualOngoingExpanded, setManualOngoingExpanded] = useState<{
    contextKey: string;
    expandedGroups: PlanSidebarGroupKey[];
  } | null>(null);
  const ongoingExpandedGroups =
    manualOngoingExpanded?.contextKey === ongoingExpansionContextKey
      ? manualOngoingExpanded.expandedGroups
      : defaultOngoingExpanded;

  const visibleCards = useMemo(
    () =>
      collectVisibleSwitcherCards({
        activeTab,
        hasSearch,
        currentList,
        showFocusSectionHeaders,
        focusSections,
        discussionSections,
        discussionMutedExpanded,
        ongoingGroups,
        ongoingExpandedGroups,
      }),
    [
      activeTab,
      hasSearch,
      currentList,
      showFocusSectionHeaders,
      focusSections,
      discussionSections,
      discussionMutedExpanded,
      ongoingGroups,
      ongoingExpandedGroups,
    ],
  );

  const visibleCardIndexMap = useMemo(() => {
    const map = new Map<string, number>();
    visibleCards.forEach((card, index) => {
      map.set(card.id, index);
    });
    return map;
  }, [visibleCards]);

  // 当列表项、分类 Tab 或搜索词变化时，listKey 随之变化，高亮自动回到第 1 项（空列表则为 -1）
  const visibleListKey = useMemo(
    () =>
      `${open ? "open" : "closed"}:${projectID}:${activeTab}:${searchQuery}:${visibleCards.map((card) => card.id).join(",")}`,
    [open, projectID, activeTab, searchQuery, visibleCards],
  );

  const highlightedIndex =
    visibleCards.length === 0
      ? -1
      : highlightState?.listKey === visibleListKey &&
          highlightState.index >= 0 &&
          highlightState.index < visibleCards.length
        ? highlightState.index
        : 0;
  const highlightedCard =
    highlightedIndex >= 0 ? visibleCards[highlightedIndex] : undefined;
  const highlightedCardID = highlightedCard?.id;
  const hasSubDialogOpen = Boolean(deleteTarget || editTarget || sheetTarget);

  // 仅在键盘上下移动高亮项时自动滚动到可视区，避免鼠标悬停造成列表抖动
  useEffect(() => {
    if (!open || !highlightedCardID) return;
    if (navigationSourceRef.current !== "keyboard") return;
    cardRowRefs.current.get(highlightedCardID)?.scrollIntoView({
      block: "nearest",
    });
  }, [open, highlightedCardID, keyboardNavSeq]);

  useEffect(() => {
    if (!open) return;
    listContainerRef.current?.scrollTo({ top: 0 });
  }, [open, activeTab, searchQuery]);

  useEffect(() => {
    if (!open || hasSubDialogOpen) return;

    const handlePanelKeyDown = (e: KeyboardEvent) => {
      // 输入法组词态或组合快捷键下不拦截，避免误触发跳转或打断编辑快捷键
      if (isImeComposingEvent(e)) return;
      if (e.metaKey || e.ctrlKey || e.altKey) return;

      const target = e.target instanceof HTMLElement ? e.target : null;
      const isOtherInputTarget =
        target !== null &&
        target !== searchInputRef.current &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.isContentEditable);
      if (isOtherInputTarget) return;

      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        if (visibleCards.length === 0) return;
        e.preventDefault();
        const delta = e.key === "ArrowDown" ? 1 : -1;
        const nextIndex = stepCircularIndex(
          highlightedIndex,
          visibleCards.length,
          delta,
        );
        keyboardNavigatingRef.current = true;
        navigationSourceRef.current = "keyboard";
        setHighlightState({ listKey: visibleListKey, index: nextIndex });
        setKeyboardNavSeq((seq) => seq + 1);
        return;
      }

      if (e.key === "ArrowLeft" || e.key === "ArrowRight") {
        if (!canSwitchQuickSwitcherTabByArrow(searchQuery)) return;
        if (e.shiftKey) return;
        e.preventDefault();
        const delta = e.key === "ArrowRight" ? 1 : -1;
        const nextTab = stepSwitcherTab(renderedTabIDs, activeTab, delta);
        if (nextTab !== activeTab) {
          navigationSourceRef.current = "reset";
          setHighlightState(null);
          handleTabChange(nextTab);
          tabButtonRefs.current.get(nextTab)?.scrollIntoView({
            block: "nearest",
            inline: "nearest",
          });
        }
        return;
      }

      if (e.key === "Enter") {
        if (isBatchMode) return;
        // 焦点位于「清空搜索 / 批量验收 / 全部已读 / 折叠分组」等按钮上时，保留其原生回车点击行为
        if (
          target?.closest("button") &&
          !target.closest("[data-switcher-tab]")
        ) {
          return;
        }
        if (!highlightedCard) return;
        e.preventDefault();
        handleActivateCard(highlightedCard);
      }
    };

    window.addEventListener("keydown", handlePanelKeyDown);
    return () => {
      window.removeEventListener("keydown", handlePanelKeyDown);
    };
  }, [
    open,
    hasSubDialogOpen,
    visibleCards.length,
    highlightedIndex,
    visibleListKey,
    searchQuery,
    renderedTabIDs,
    activeTab,
    handleTabChange,
    isBatchMode,
    highlightedCard,
    handleActivateCard,
  ]);

  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      // 桌面端快捷键：Cmd+K (macOS) 或 Ctrl+K (Windows/Linux)
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        handleOpenChange(!open);
      }
    };
    const handleOpenEvent = () => handleOpenChange(true);
    window.addEventListener("keydown", handleKeyDown);
    window.addEventListener("cycledock:open-quick-switcher", handleOpenEvent);
    return () => {
      window.removeEventListener("keydown", handleKeyDown);
      window.removeEventListener(
        "cycledock:open-quick-switcher",
        handleOpenEvent,
      );
    };
  }, [open, handleOpenChange]);

  return (
    <UISheet open={open} onOpenChange={handleOpenChange}>
      <SheetContent
        side="bottom"
        showCloseButton={false}
        aria-describedby={undefined}
        onOpenAutoFocus={(e) => {
          e.preventDefault();
          if (isDesktopQuickSwitcherViewport()) {
            searchInputRef.current?.focus();
          }
        }}
        className={cn(
          "fixed inset-x-0 bottom-0 z-50 flex max-h-[82vh] h-[70vh] flex-col rounded-t-2xl border-t border-line bg-surface p-0 shadow-2xl focus:outline-none sm:max-w-none",
          // 桌面端（>= 768px）形态转换为居中悬浮命令面板：
          // 1. 使用 inset-x-0 mx-auto 纯盒模型居中，避免 translate-x-[-50%] 与 CSS keyframe exit 的 X 位移冲突
          // 2. 覆盖默认 slide-out-to-bottom 为 slide-out-to-bottom-0，改用渐隐 + 缩放 (fade-out-0 zoom-out-95)
          // 3. 关闭桌面端 transition，使 200ms 的 exit keyframe 动画干净执行，消除双重 transform 过渡导致的掉帧与白屏闪烁
          "md:bottom-auto md:top-[12vh] md:inset-x-0 md:mx-auto md:translate-x-0 md:w-full md:max-w-xl md:h-[600px] md:max-h-[76vh] md:rounded-2xl md:border",
          "md:transition-none md:data-[state=open]:duration-200 md:data-[state=closed]:duration-200",
          "md:data-[state=open]:slide-in-from-bottom-0 md:data-[state=open]:fade-in-0 md:data-[state=open]:zoom-in-95",
          "md:data-[state=closed]:slide-out-to-bottom-0 md:data-[state=closed]:fade-out-0 md:data-[state=closed]:zoom-out-95",
        )}
      >
        {/* 拖动提示条（仅移动端触屏展示） */}
        <div className="flex w-full items-center justify-center pt-2.5 pb-1 md:hidden">
          <span className="h-1.5 w-10 rounded-full bg-muted-foreground/25" />
        </div>

        <SheetHeader className="border-b border-divider px-4 py-2.5 text-left">
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-2">
              <SheetTitle className="text-base font-semibold text-foreground">
                {t("快速切换")}
              </SheetTitle>
              <span className="hidden md:inline-flex items-center rounded border border-line bg-muted/60 px-1.5 py-0.5 text-[10px] font-mono text-muted-foreground">
                ⌘K / Ctrl+K
              </span>
            </div>
            {activeBadgeCount > 0 && (
              <div className="flex items-center gap-1.5">
                {focusSummary.approvalCount > 0 && (
                  <span className="inline-flex items-center gap-1 rounded-full bg-orange-500/15 px-2 py-0.5 text-[11px] font-medium text-orange-700 dark:text-orange-300">
                    <span className="size-1.5 rounded-full bg-orange-500" />
                    {t("{{count}} 待确认", {
                      count: focusSummary.approvalCount,
                    })}
                  </span>
                )}
                {focusSummary.criticalCount > 0 && (
                  <span className="inline-flex items-center gap-1 rounded-full bg-rose-500/15 px-2 py-0.5 text-[11px] font-medium text-rose-700 dark:text-rose-300">
                    <span className="size-1.5 rounded-full bg-rose-500" />
                    {t("{{count}} 异常", {
                      count: focusSummary.criticalCount,
                    })}
                  </span>
                )}
                {focusSummary.warningCount > 0 && (
                  <span className="inline-flex items-center gap-1 rounded-full bg-amber-500/15 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300">
                    <span className="size-1.5 rounded-full bg-amber-500" />
                    {t("{{count}} 需留意", {
                      count: focusSummary.warningCount,
                    })}
                  </span>
                )}
                {focusSummary.answeringCount > 0 && (
                  <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/15 px-2 py-0.5 text-[11px] font-medium text-emerald-700 dark:text-emerald-300">
                    <span className="size-1.5 rounded-full bg-emerald-500 animate-pulse" />
                    {t("{{count}} 运行中", {
                      count: focusSummary.answeringCount,
                    })}
                  </span>
                )}
                {focusSummary.unreadCount > 0 && (
                  <span className="inline-flex items-center gap-1 rounded-full bg-sky-500/15 px-2 py-0.5 text-[11px] font-medium text-sky-700 dark:text-sky-300">
                    <span className="size-1.5 rounded-full bg-sky-500" />
                    {t("{{count}} 未读", { count: focusSummary.unreadCount })}
                  </span>
                )}
                {focusSummary.pinnedCount > 0 && (
                  <span className="inline-flex items-center gap-1 rounded-full bg-amber-500/12 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300">
                    <Pin className="size-2.5 fill-current" />
                    {t("{{count}} 置顶", { count: focusSummary.pinnedCount })}
                  </span>
                )}
                {focusSummary.answeringCount === 0 &&
                  focusSummary.approvalCount === 0 &&
                  focusSummary.criticalCount === 0 &&
                  focusSummary.warningCount === 0 &&
                  focusSummary.unreadCount === 0 &&
                  focusSummary.pinnedCount === 0 && (
                    <span className="rounded-full bg-primary/10 px-2 py-0.5 text-xs font-medium text-primary">
                      {t("{{count}} 个焦点事项", { count: activeBadgeCount })}
                    </span>
                  )}
              </div>
            )}
          </div>

          {/* 搜索过滤框 */}
          <div className="mt-2.5 flex flex-wrap items-center gap-2">
            <div className="relative min-w-0 flex-1 basis-44">
              <Search className="pointer-events-none absolute top-1/2 left-3 size-3.5 -translate-y-1/2 text-muted-foreground" />
              <input
                ref={searchInputRef}
                type="text"
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder={t("搜索卡片标题或描述...")}
                aria-label={t("搜索卡片标题或描述...")}
                className="h-8 w-full rounded-lg border border-line/80 bg-canvas/80 pr-8 pl-8 text-xs text-foreground placeholder:text-muted-foreground/70 focus:border-primary/50 focus:bg-surface focus:ring-2 focus:ring-primary/15 focus:outline-none"
              />
              {searchQuery && (
                <button
                  type="button"
                  aria-label={t("清空搜索")}
                  onClick={() => {
                    setSearchQuery("");
                    searchInputRef.current?.focus();
                  }}
                  className="absolute top-1/2 right-2 inline-flex size-5 -translate-y-1/2 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
                >
                  <X className="size-3.5" />
                </button>
              )}
            </div>
            {/* 待验收的批量操作成组出现：窄屏放不下时整体换到第二行，不与搜索框互相挤压 */}
            {activeTab === "review" && reviewCards.length > 0 && (
              <div className="ms-auto flex shrink-0 items-center gap-1.5">
                {reviewUnreadIDs.length > 0 && (
                  <button
                    type="button"
                    disabled={batchMarkRead.isPending}
                    aria-label={t("一键已读待验收的 {{count}} 张未读卡片", {
                      count: reviewUnreadIDs.length,
                    })}
                    title={t("一键已读待验收的 {{count}} 张未读卡片", {
                      count: reviewUnreadIDs.length,
                    })}
                    onClick={() =>
                      void batchMarkRead.markBatchRead(reviewUnreadIDs)
                    }
                    className="inline-flex h-8 shrink-0 items-center gap-1 rounded-lg border border-sky-500/35 bg-sky-500/10 px-2.5 text-xs font-medium whitespace-nowrap text-sky-700 transition-colors hover:bg-sky-500/20 disabled:opacity-50 dark:text-sky-300"
                  >
                    {batchMarkRead.isPending ? (
                      <Loader2 className="size-3.5 animate-spin" />
                    ) : (
                      <CheckCheck className="size-3.5" />
                    )}
                    <span>
                      {t("一键已读 ({{count}})", {
                        count: reviewUnreadIDs.length,
                      })}
                    </span>
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => {
                    if (isBatchMode) {
                      exitBatchMode();
                    } else {
                      setSelectedReviewIDs(new Set());
                      setBatchProjectID(projectID);
                    }
                  }}
                  className={cn(
                    "inline-flex h-8 shrink-0 items-center gap-1 rounded-lg border px-2.5 text-xs font-medium whitespace-nowrap transition-colors",
                    isBatchMode
                      ? "border-emerald-500/40 bg-emerald-500/12 text-emerald-700 hover:bg-emerald-500/20 dark:text-emerald-300"
                      : "border-line/80 bg-surface text-muted-foreground hover:border-emerald-500/40 hover:bg-emerald-500/8 hover:text-emerald-700 dark:hover:text-emerald-300",
                  )}
                >
                  <ListChecks className="size-3.5" />
                  <span>{isBatchMode ? t("取消") : t("批量验收")}</span>
                </button>
              </div>
            )}
          </div>

          {/* 分类 Tabs */}
          <div className="mt-2 flex items-center gap-1.5 overflow-x-auto pb-1 scrollbar-none">
            {tabs.map((tab) => {
              const Icon = tab.icon;
              const isActive = activeTab === tab.id;
              const badge = getSwitcherTabBadge(tab.id, tabFocusMeta);
              return (
                <button
                  key={tab.id}
                  ref={(el) => {
                    if (el) {
                      tabButtonRefs.current.set(tab.id, el);
                    } else {
                      tabButtonRefs.current.delete(tab.id);
                    }
                  }}
                  type="button"
                  data-switcher-tab={tab.id}
                  data-state={isActive ? "active" : "inactive"}
                  onClick={() => {
                    navigationSourceRef.current = "reset";
                    setHighlightState(null);
                    handleTabChange(tab.id);
                    if (isDesktopQuickSwitcherViewport()) {
                      searchInputRef.current?.focus();
                    }
                  }}
                  className={cn(
                    "flex shrink-0 items-center gap-1.5 rounded-lg px-2.5 py-1.5 text-xs font-medium transition",
                    isActive
                      ? "bg-primary/10 font-semibold text-primary shadow-xs"
                      : "text-muted-foreground hover:bg-muted hover:text-foreground",
                  )}
                >
                  <Icon
                    className={cn("size-3.5", isActive ? "" : "opacity-70")}
                  />
                  <span>{tab.label}</span>
                  {badge && (
                    <span
                      className={cn(
                        "rounded-full px-1.5 py-0.2 text-[10px] font-bold tabular-nums",
                        badge.status === "answering"
                          ? "bg-emerald-500 text-white"
                          : badge.status === "approval"
                            ? "bg-orange-500 text-white"
                            : badge.status === "critical"
                              ? "bg-rose-500 text-white"
                              : badge.status === "warning"
                                ? "bg-amber-500 text-white"
                                : badge.status === "unread"
                                  ? "bg-sky-500 text-white"
                                  : tab.id === "review"
                                    ? "bg-amber-500/20 text-amber-700 dark:text-amber-300"
                                    : isActive
                                      ? "bg-primary text-primary-foreground"
                                      : "bg-muted text-muted-foreground",
                      )}
                    >
                      {badge.count}
                    </span>
                  )}
                </button>
              );
            })}
          </div>
        </SheetHeader>

        {/* 任务/讨论列表 */}
        <div
          ref={listContainerRef}
          className="flex-1 overflow-y-auto px-3 py-2.5 min-h-0"
        >
          {currentList.length === 0 ? (
            <div className="flex h-40 flex-col items-center justify-center text-center text-muted-foreground">
              <p className="text-xs">
                {searchQuery.trim()
                  ? t("未找到匹配的卡片")
                  : activeTab === "focus"
                    ? t("当前没有待确认、正在运行、未读、待处理或置顶的事项")
                    : activeTab === "recent"
                      ? t("最近还没有你亲自发过言的会话")
                      : t("该分类下暂无卡片")}
              </p>
            </div>
          ) : (() => {
            const renderCardRow = (card: Card) => {
              const isActive = card.id === activeCardID;
              const isMain = card.id === mainDiscussionID;
              const isPinned = isMain || Boolean(card.pinned_at);
              const isMuted = Boolean(card.notifications_muted);
              const attemptStatus = isActive ? activeAttemptStatus : undefined;
              // 定时卡按定时列表口径判定：只有真正 running 才算运行中，关闭巡检后不再拿旧巡检结果提示。
              const isPlanCard = card.kind === "ongoing";
              const planActiveRunning =
                isPlanCard &&
                isPlanActivelyRunning(card, isActive ? card.id : undefined, attemptStatus);
              // 焦点 Tab 左侧状态点与焦点入选原因保持一致：静音置顶降级为 pinned 时不亮蓝/绿点
              const visualStatus = isPlanCard
                ? getPlanCardVisualStatus(card, isActive, attemptStatus)
                : activeTab === "focus"
                  ? getFocusCardVisualStatus(card, isActive, attemptStatus)
                  : getCardVisualStatus(card, isActive, attemptStatus);
              const focusReason = isPlanCard
                ? getPlanCardFocusReason(card, isActive, attemptStatus)
                : getCardFocusReason(card, isActive, attemptStatus);
              const claim = getCardClaim(card);
                const kindLabel =
                  card.kind === "discussion"
                    ? t("讨论")
                    : card.kind === "ongoing"
                      ? t("定时")
                      : t("任务");

                const swipeActions = buildCardSwipeActions({
                  card,
                  isMain,
                  isActive,
                  t,
                  onComplete:
                    !isMain && isReviewTodoCard(card)
                      ? () => {
                          completeReviewMutation.mutate({
                            id: card.id,
                            projectID: card.project_id,
                          });
                        }
                      : undefined,
                  onToggleRead: (nextUnread) => {
                    readStateMutation.mutate({
                      id: card.id,
                      unread: nextUnread,
                      projectID: card.project_id,
                      isActive,
                    });
                  },
                  onTogglePin: !isMain
                    ? () => {
                        pinMutation.mutate({
                          id: card.id,
                          pinned: !card.pinned_at,
                        });
                      }
                    : undefined,
                  onToggleMute: () => {
                    muteMutation.mutate({
                      id: card.id,
                      muted: !isMuted,
                      projectID: card.project_id,
                    });
                  },
                  onDelete: !isMain
                    ? () => {
                        setDeleteTarget(card);
                      }
                    : undefined,
                });
                const isSelectedInBatch =
                  isBatchMode && effectiveSelectedIDs.has(card.id);
                const cardIndex = visibleCardIndexMap.get(card.id);
                const isHighlighted =
                  cardIndex !== undefined && cardIndex === highlightedIndex;
                // 「最近」的每一行都带本人那条发言的预览与时间；
                // 其它 Tab 仍按原样只显示标题。
                const recentChat =
                  activeTab === "recent"
                    ? recentChatsByCardID.get(card.id)
                    : undefined;

                return (
                  <SwipeableRow
                    key={card.id}
                    id={card.id}
                    actions={swipeActions}
                    disabled={isBatchMode}
                    onLongPress={
                      isBatchMode ? undefined : () => setSheetTargetID(card.id)
                    }
                    className="rounded-xl"
                  >
                    <div
                      ref={(el) => {
                        if (el) {
                          cardRowRefs.current.set(card.id, el);
                        } else {
                          cardRowRefs.current.delete(card.id);
                        }
                      }}
                      role={isBatchMode ? "checkbox" : "button"}
                      aria-checked={isBatchMode ? isSelectedInBatch : undefined}
                      data-switcher-card-row={card.id}
                      data-highlighted={isHighlighted ? "true" : "false"}
                      tabIndex={0}
                      onFocus={() => {
                        if (
                          cardIndex !== undefined &&
                          cardIndex !== highlightedIndex
                        ) {
                          navigationSourceRef.current = "pointer";
                          setHighlightState({
                            listKey: visibleListKey,
                            index: cardIndex,
                          });
                        }
                      }}
                      onPointerMove={(e) => {
                        if (e.pointerType !== "mouse") return;
                        const prev = lastPointerPosRef.current;
                        const moved =
                          !prev ||
                          prev.x !== e.clientX ||
                          prev.y !== e.clientY;
                        if (keyboardNavigatingRef.current) {
                          // 键盘滚动导致鼠标下方元素变化时会触发同坐标伪事件，需等待真实鼠标位移后再恢复悬停联动
                          if (!prev) {
                            lastPointerPosRef.current = {
                              x: e.clientX,
                              y: e.clientY,
                            };
                            return;
                          }
                          if (!moved) return;
                          keyboardNavigatingRef.current = false;
                        }
                        lastPointerPosRef.current = {
                          x: e.clientX,
                          y: e.clientY,
                        };
                        if (
                          cardIndex !== undefined &&
                          cardIndex !== highlightedIndex
                        ) {
                          navigationSourceRef.current = "pointer";
                          setHighlightState({
                            listKey: visibleListKey,
                            index: cardIndex,
                          });
                        }
                      }}
                      onClick={() => {
                        if (isBatchMode) {
                          setSelectedReviewIDs((prev) =>
                            toggleReviewSelection(prev, card.id),
                          );
                          return;
                        }
                        handleActivateCard(card);
                      }}
                      onKeyDown={(e) => {
                        if (isImeComposingEvent(e)) return;
                        if (e.key === " ") {
                          e.preventDefault();
                          if (isBatchMode) {
                            setSelectedReviewIDs((prev) =>
                              toggleReviewSelection(prev, card.id),
                            );
                          } else {
                            handleActivateCard(card);
                          }
                        } else if (e.key === "Enter" && isBatchMode) {
                          e.preventDefault();
                          e.stopPropagation();
                          setSelectedReviewIDs((prev) =>
                            toggleReviewSelection(prev, card.id),
                          );
                        }
                      }}
                      className={cn(
                        "group relative flex w-full select-none items-center justify-between rounded-xl border px-3.5 py-2.5 text-left transition active:scale-[0.99] cursor-pointer",
                        isSelectedInBatch
                          ? cn(
                              "border-emerald-500/50 bg-emerald-500/8 text-foreground ring-1 ring-emerald-500/25 shadow-xs",
                              isHighlighted &&
                                "md:ring-2 md:ring-primary/35 dark:md:ring-sky-400/40",
                            )
                          : isHighlighted
                            ? cn(
                                isActive
                                  ? "border-primary/40 bg-primary/5 text-foreground ring-1 ring-primary/25 shadow-xs"
                                  : "border-line/60 bg-canvas/70 hover:border-line hover:bg-muted/70",
                                "md:border-primary/55 md:bg-primary/[0.08] md:text-foreground md:ring-1 md:ring-primary/35 md:shadow-xs md:hover:border-primary/55 md:hover:bg-primary/[0.08] dark:md:border-sky-400/55 dark:md:bg-sky-400/12 dark:md:ring-sky-400/35 dark:md:hover:border-sky-400/55 dark:md:hover:bg-sky-400/12",
                              )
                            : isActive
                              ? "border-primary/40 bg-primary/5 text-foreground ring-1 ring-primary/25 shadow-xs md:ring-0 md:border-primary/30 md:bg-primary/[0.04] dark:md:border-sky-400/30 dark:md:bg-sky-400/[0.06]"
                              : "border-line/60 bg-canvas/70 hover:border-line hover:bg-muted/70",
                      )}
                    >
                      <div className="flex min-w-0 flex-1 items-center gap-2.5">
                        {isBatchMode && (
                          <span
                            aria-hidden="true"
                            className={cn(
                              "grid size-4.5 shrink-0 place-items-center rounded-md border transition-colors",
                              isSelectedInBatch
                                ? "border-emerald-600 bg-emerald-600 text-white"
                                : "border-line bg-surface text-transparent",
                            )}
                          >
                            <Check className="size-3 stroke-[2.5]" />
                          </span>
                        )}
                        <div className="flex shrink-0 items-center gap-1.5">
                          {visualStatus !== "idle" ? (
                            <CardStatusDot
                              status={visualStatus}
                              muted={isMuted}
                              className="size-2.5"
                              claim={card}
                            />
                          ) : card.kind === "discussion" ? (
                            <MessageSquare className="size-3.5 text-indigo-500" />
                          ) : card.kind === "ongoing" ? (
                            <CalendarClock className="size-3.5 text-violet-500" />
                          ) : card.todo_state === "todo" ? (
                            <ListTodo className="size-3.5 text-slate-500" />
                          ) : card.todo_state === "review" ? (
                            <ShieldCheck className="size-3.5 text-amber-500" />
                          ) : card.todo_state === "done" ? (
                            <CheckCircle2 className="size-3.5 text-emerald-500" />
                          ) : (
                            <PlayCircle className="size-3.5 text-sky-500" />
                          )}
                        </div>
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-1.5">
                            {(activeTab === "focus" ||
                              activeTab === "recent" ||
                              Boolean(searchQuery.trim())) && (
                              <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
                                {kindLabel}
                              </span>
                            )}
                            <h4
                              className={cn(
                                "truncate text-xs font-medium leading-snug",
                                isActive
                                  ? "text-primary font-semibold"
                                  : "text-foreground",
                              )}
                            >
                              {card.title ||
                                (card.kind === "discussion"
                                  ? t("未命名讨论")
                                  : card.kind === "ongoing"
                                    ? t("未命名定时任务")
                                    : t("未命名卡片"))}
                            </h4>
                            {isPinned && (
                              <Pin className="size-3 shrink-0 text-amber-500 fill-amber-500 rotate-45" />
                            )}
                            {isMuted && (
                              <span
                                title={t("通知已静音")}
                                aria-label={t("通知已静音")}
                              >
                                <BellOff className="size-3 shrink-0 text-muted-foreground/75" />
                              </span>
                            )}
                          </div>
                          {recentChat && (
                            <p className="mt-0.5 flex items-baseline gap-1.5 text-[11px] leading-snug text-muted-foreground">
                              <span className="min-w-0 flex-1 truncate">
                                {recentChat.preview || t("图片或附件消息")}
                              </span>
                              <span className="shrink-0 tabular-nums text-muted-foreground/70">
                                {formatRelativeTime(recentChat.occurred_at)}
                              </span>
                            </p>
                          )}
                        </div>
                      </div>

                      {/* 状态徽标与当前标记 */}
                      <div className="ml-2 flex shrink-0 items-center gap-1.5">
                        {!isBatchMode && isReviewTodoCard(card) && (
                          <button
                            type="button"
                            disabled={completeReviewMutation.isPending}
                            title={t("验收完成")}
                            aria-label={t("验收完成")}
                            onClick={(e) => {
                              e.stopPropagation();
                              e.preventDefault();
                              completeReviewMutation.mutate({
                                id: card.id,
                                projectID: card.project_id,
                              });
                            }}
                            className="hidden [@media(hover:hover)]:group-hover:inline-flex items-center gap-1 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[10px] font-medium text-emerald-700 transition-colors hover:bg-emerald-500/20 disabled:opacity-50 dark:text-emerald-300"
                          >
                            <CheckCircle2 className="size-3" />
                            <span>{t("完成")}</span>
                          </button>
                        )}
                        {/* 定时卡：运行标识主显（与上次巡检提示并存时也不被覆盖），关闭巡检照常提示 */}
                        {planActiveRunning && <PlanRunningBadge card={card} size="xs" />}
                        {isPlanCard && (
                          <CheckinDisabledTag
                            disabled={card.checkin_disabled}
                            size="xs"
                          />
                        )}
                        {focusReason === "approval" && (
                          <span className="rounded-full bg-orange-500/10 px-2 py-0.5 text-[10px] font-medium text-orange-700 dark:text-orange-300">
                            {t("待确认")}
                          </span>
                        )}
                        {focusReason === "critical" && (
                          <span className="rounded-full bg-rose-500/10 px-2 py-0.5 text-[10px] font-medium text-rose-700 dark:text-rose-300">
                            {t("异常")}
                          </span>
                        )}
                        {focusReason === "warning" && (
                          // 运行中也不再降级：左边绿点表示在跑，「需留意」照其他卡一样给药丸。
                          <OngoingHealthBadge
                            health={card.health}
                            size="xs"
                            hideWhenUnknown={card.checkin_disabled}
                          />
                        )}
                        {/* 定时卡的运行标识统一由上面的 PlanRunningBadge 展示，避免重复 */}
                        {focusReason === "answering" && !isPlanCard && (
                          <span
                            title={
                              claim ? formatClaimSummary(claim, t) : undefined
                            }
                            className={`rounded-full px-2 py-0.5 text-[10px] font-medium ${
                              claim?.external
                                ? EXTERNAL_CLAIM_BADGE_CLASS
                                : "bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                            }`}
                          >
                            {t("运行中")}
                          </span>
                        )}
                        {focusReason === "unread" && (
                          <span className="rounded-full bg-sky-500/10 px-2 py-0.5 text-[10px] font-medium text-sky-700 dark:text-sky-300">
                            {card.marked_unread &&
                            (card.latest_message_sequence ?? 0) <=
                              (card.last_read_message_sequence ?? 0)
                              ? t("未读")
                              : t("新消息")}
                          </span>
                        )}
                        {focusReason === "review" && (
                          <span className="rounded-full bg-amber-500/10 px-2 py-0.5 text-[10px] font-medium text-amber-700 dark:text-amber-300">
                            {t("待验收")}
                          </span>
                        )}
                        {focusReason === "working" && activeTab === "focus" && (
                          <span className="rounded-full bg-muted px-2 py-0.5 text-[10px] font-medium text-muted-foreground">
                            {t("进行中")}
                          </span>
                        )}
                        {focusReason === "pinned" && activeTab === "focus" && (
                          <span className="rounded-full bg-amber-500/10 px-2 py-0.5 text-[10px] font-medium text-amber-700 dark:text-amber-300">
                            {t("已置顶")}
                          </span>
                        )}
                        {isActive && (
                          <span className="flex items-center gap-1 rounded-full bg-primary/15 px-2 py-0.5 text-[10px] font-semibold text-primary">
                            <Sparkles className="size-2.5" />
                            {t("当前")}
                          </span>
                        )}
                        {isHighlighted && !isBatchMode && (
                          <kbd
                            aria-hidden="true"
                            className="hidden md:inline-flex items-center rounded border border-primary/30 bg-surface/90 px-1 py-0.5 font-mono text-[10px] leading-none text-primary/80 dark:border-sky-400/35 dark:text-sky-300"
                          >
                            ↵
                          </kbd>
                        )}
                      </div>
                    </div>
                  </SwipeableRow>
              );
            };

            const labelForOngoingGroup = (key: PlanSidebarGroupKey) => {
              switch (key) {
                case "attention":
                  return t("需关注");
                case "active":
                  return t("运行中");
                case "muted":
                  return t("免打扰");
                case "inactive":
                  return t("已暂停 / 已归档");
              }
            };

            return (
              <SwipeActionGroup className="flex flex-col gap-2 p-1">
                {showFocusSectionHeaders
                  ? focusSections.map((section, sectionIndex) => {
                      const sectionLabel =
                        section.key === "attention"
                          ? t("需要关注")
                          : section.key === "pinned"
                            ? t("置顶常驻")
                            : t("进行中");
                      return (
                        <Fragment key={section.key}>
                          <div
                            role="presentation"
                            data-focus-section={section.key}
                            className={cn(
                              "flex items-center gap-2 px-1.5 text-[11px] font-medium text-muted-foreground",
                              sectionIndex > 0 ? "mt-2 pt-1" : "pt-0.5",
                            )}
                          >
                            <span>{sectionLabel}</span>
                            <span className="tabular-nums text-[10px] text-muted-foreground/75">
                              {section.cards.length}
                            </span>
                            <span
                              className="h-px flex-1 bg-divider/80"
                              aria-hidden="true"
                            />
                          </div>
                          {section.cards.map((card) => renderCardRow(card))}
                        </Fragment>
                      );
                    })
                  : discussionSections && discussionSections.muted.length > 0
                    ? (
                      <>
                        {discussionSections.pinned.map((card) =>
                          renderCardRow(card),
                        )}
                        <section
                          data-switcher-discussion-group="muted"
                          className="rounded-xl border border-line/70 bg-muted/35 p-1"
                        >
                          <div className="flex items-center gap-1">
                            <button
                              type="button"
                              aria-expanded={discussionMutedExpanded}
                              onClick={() =>
                                setManualDiscussionMuted({
                                  contextKey: discussionMutedContextKey,
                                  expanded: !discussionMutedExpanded,
                                })
                              }
                              className="flex min-w-0 flex-1 items-center gap-1.5 rounded-lg px-2 py-1.5 text-left text-xs font-medium text-muted-foreground transition hover:bg-surface/70 hover:text-foreground"
                            >
                              {discussionMutedExpanded ? (
                                <ChevronDown className="size-3.5 shrink-0 text-faint" />
                              ) : (
                                <ChevronRight className="size-3.5 shrink-0 text-faint" />
                              )}
                              <BellOff className="size-3 shrink-0 text-muted-foreground/75" />
                              <span className="min-w-0 flex-1 truncate">
                                {t("免打扰")}
                              </span>
                              {mutedDiscussionUnreadIDs.length > 0 && (
                                <span className="inline-flex shrink-0 items-center gap-1 rounded-full bg-surface/90 px-1.5 py-0.5 text-[10px] font-normal leading-none tabular-nums text-muted-foreground">
                                  <span
                                    aria-hidden="true"
                                    className="inline-flex size-1.5 rounded-full bg-muted-foreground/50"
                                  />
                                  {t("{{count}} 未读", {
                                    count: mutedDiscussionUnreadIDs.length,
                                  })}
                                </span>
                              )}
                              <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-normal leading-none tabular-nums text-faint">
                                {discussionSections.muted.length}
                              </span>
                            </button>
                            {mutedDiscussionUnreadIDs.length > 0 && (
                              <button
                                type="button"
                                disabled={batchMarkRead.isPending}
                                aria-label={t("全部已读")}
                                onClick={() =>
                                  void batchMarkRead.markBatchRead(
                                    mutedDiscussionUnreadIDs,
                                  )
                                }
                                className="inline-flex h-7 shrink-0 items-center gap-1 rounded-lg px-2 text-[11px] font-medium text-muted-foreground transition hover:bg-surface/80 hover:text-foreground disabled:opacity-50"
                              >
                                {batchMarkRead.isPending ? (
                                  <Loader2 className="size-3.5 animate-spin" />
                                ) : (
                                  <CheckCheck className="size-3.5" />
                                )}
                                <span>{t("全部已读")}</span>
                              </button>
                            )}
                          </div>
                          {discussionMutedExpanded && (
                            <div className="mt-1.5 flex flex-col gap-1.5 border-t border-divider/70 pt-1.5">
                              {discussionSections.muted.map((card) =>
                                renderCardRow(card),
                              )}
                            </div>
                          )}
                        </section>
                        {discussionSections.regular.map((card) =>
                          renderCardRow(card),
                        )}
                      </>
                    )
                    : activeTab === "ongoing" &&
                        !hasSearch &&
                        ongoingGroups.length > 0
                      ? ongoingGroups.map((group, groupIndex) => {
                          const isMutedGroup = group.key === "muted";
                          const isInactiveGroup = group.key === "inactive";
                          const isCollapsible = isMutedGroup || isInactiveGroup;
                          const isExpanded =
                            !isCollapsible ||
                            ongoingExpandedGroups.includes(group.key);
                          const isAttention = group.key === "attention";
                          const hasCritical =
                            isAttention &&
                            group.cards.some(
                              (card) => card.health === "critical",
                            );
                          const groupUnreadIDs = isMutedGroup
                            ? getUnreadPlanCardIDs(group.cards, activeCardID)
                            : [];

                          if (isCollapsible) {
                            return (
                              <section
                                key={group.key}
                                data-switcher-plan-group={group.key}
                                className={cn(
                                  "rounded-xl border border-line/70 bg-muted/35 p-1",
                                  groupIndex > 0 ? "mt-1" : "",
                                )}
                              >
                                <div className="flex items-center gap-1">
                                  <button
                                    type="button"
                                    aria-expanded={isExpanded}
                                    onClick={() =>
                                      setManualOngoingExpanded({
                                        contextKey: ongoingExpansionContextKey,
                                        expandedGroups: isExpanded
                                          ? ongoingExpandedGroups.filter(
                                              (k) => k !== group.key,
                                            )
                                          : [
                                              ...ongoingExpandedGroups,
                                              group.key,
                                            ],
                                      })
                                    }
                                    className="flex min-w-0 flex-1 items-center gap-1.5 rounded-lg px-2 py-1.5 text-left text-xs font-medium text-muted-foreground transition hover:bg-surface/70 hover:text-foreground"
                                  >
                                    {isExpanded ? (
                                      <ChevronDown className="size-3.5 shrink-0 text-faint" />
                                    ) : (
                                      <ChevronRight className="size-3.5 shrink-0 text-faint" />
                                    )}
                                    {isMutedGroup && (
                                      <BellOff className="size-3 shrink-0 text-muted-foreground/75" />
                                    )}
                                    <span className="min-w-0 flex-1 truncate">
                                      {labelForOngoingGroup(group.key)}
                                    </span>
                                    {isMutedGroup &&
                                      groupUnreadIDs.length > 0 && (
                                        <span className="inline-flex shrink-0 items-center gap-1 rounded-full bg-surface/90 px-1.5 py-0.5 text-[10px] font-normal leading-none tabular-nums text-muted-foreground">
                                          <span
                                            aria-hidden="true"
                                            className="inline-flex size-1.5 rounded-full bg-muted-foreground/50"
                                          />
                                          {t("{{count}} 未读", {
                                            count: groupUnreadIDs.length,
                                          })}
                                        </span>
                                      )}
                                    <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-normal leading-none tabular-nums text-faint">
                                      {group.cards.length}
                                    </span>
                                  </button>
                                  {isMutedGroup &&
                                    groupUnreadIDs.length > 0 && (
                                      <button
                                        type="button"
                                        disabled={batchMarkRead.isPending}
                                        aria-label={t("全部已读")}
                                        onClick={() =>
                                          void batchMarkRead.markBatchRead(
                                            groupUnreadIDs,
                                          )
                                        }
                                        className="inline-flex h-7 shrink-0 items-center gap-1 rounded-lg px-2 text-[11px] font-medium text-muted-foreground transition hover:bg-surface/80 hover:text-foreground disabled:opacity-50"
                                      >
                                        {batchMarkRead.isPending ? (
                                          <Loader2 className="size-3.5 animate-spin" />
                                        ) : (
                                          <CheckCheck className="size-3.5" />
                                        )}
                                        <span>{t("全部已读")}</span>
                                      </button>
                                    )}
                                </div>
                                {isExpanded && (
                                  <div className="mt-1.5 flex flex-col gap-1.5 border-t border-divider/70 pt-1.5">
                                    {group.cards.map((card) =>
                                      renderCardRow(card),
                                    )}
                                  </div>
                                )}
                              </section>
                            );
                          }

                          return (
                            <Fragment key={group.key}>
                              {ongoingGroups.length > 1 && (
                                <div
                                  role="presentation"
                                  data-switcher-plan-group={group.key}
                                  className={cn(
                                    "flex items-center gap-2 px-1.5 text-[11px] font-medium",
                                    isAttention
                                      ? hasCritical
                                        ? "text-rose-600 dark:text-rose-400"
                                        : "text-amber-700 dark:text-amber-400"
                                      : "text-muted-foreground",
                                    groupIndex > 0 ? "mt-2 pt-1" : "pt-0.5",
                                  )}
                                >
                                  <span>{labelForOngoingGroup(group.key)}</span>
                                  <span className="tabular-nums text-[10px] opacity-75">
                                    {group.cards.length}
                                  </span>
                                  <span
                                    className="h-px flex-1 bg-divider/80"
                                    aria-hidden="true"
                                  />
                                </div>
                              )}
                              {group.cards.map((card) => renderCardRow(card))}
                            </Fragment>
                          );
                        })
                      : currentList.map((card) => renderCardRow(card))}
              </SwipeActionGroup>
            );
          })()}
        </div>

        {!isBatchMode && (
          <div
            data-switcher-keyboard-hints="true"
            className="hidden md:flex shrink-0 items-center justify-between gap-3 rounded-b-2xl border-t border-divider bg-canvas/60 px-4 py-2 text-[11px] text-muted-foreground"
          >
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
              <span className="inline-flex items-center gap-1">
                <kbd className="inline-flex items-center rounded border border-line bg-surface px-1 py-0.5 font-mono text-[10px] leading-none text-foreground/80">
                  ↑↓
                </kbd>
                <span>{t("选择")}</span>
              </span>
              <span className="inline-flex items-center gap-1">
                <kbd className="inline-flex items-center rounded border border-line bg-surface px-1 py-0.5 font-mono text-[10px] leading-none text-foreground/80">
                  ←→
                </kbd>
                <span>{t("切换分组")}</span>
              </span>
              <span className="inline-flex items-center gap-1">
                <kbd className="inline-flex items-center rounded border border-line bg-surface px-1 py-0.5 font-mono text-[10px] leading-none text-foreground/80">
                  ↵
                </kbd>
                <span>{t("打开")}</span>
              </span>
              <span className="inline-flex items-center gap-1">
                <kbd className="inline-flex items-center rounded border border-line bg-surface px-1 py-0.5 font-mono text-[10px] leading-none text-foreground/80">
                  Esc
                </kbd>
                <span>{t("关闭")}</span>
              </span>
            </div>
          </div>
        )}

        {isBatchMode && (
          <div className="flex shrink-0 items-center justify-between gap-2 border-t border-divider bg-surface/95 px-4 py-2.5 pb-[calc(env(safe-area-inset-bottom,0px)+0.625rem)] backdrop-blur-xs">
            <button
              type="button"
              disabled={batchComplete.isPending || visibleReviewIDs.length === 0}
              onClick={() =>
                setSelectedReviewIDs((prev) =>
                  toggleSelectAllReview(
                    reconcileReviewSelection(prev, visibleReviewIDs),
                    visibleReviewIDs,
                  ),
                )
              }
              className="inline-flex h-8 items-center gap-1.5 rounded-lg px-2 text-xs font-medium text-foreground transition hover:bg-muted disabled:opacity-50"
            >
              <span
                aria-hidden="true"
                className={cn(
                  "grid size-4 place-items-center rounded border transition-colors",
                  allVisibleReviewSelected
                    ? "border-emerald-600 bg-emerald-600 text-white"
                    : "border-line bg-canvas text-transparent",
                )}
              >
                <Check className="size-3 stroke-[2.5]" />
              </span>
              <span>
                {allVisibleReviewSelected ? t("取消全选") : t("全选")}
              </span>
            </button>

            <div className="flex items-center gap-2">
              <button
                type="button"
                disabled={batchComplete.isPending}
                onClick={exitBatchMode}
                className="inline-flex h-8 items-center rounded-lg border border-line bg-surface px-3 text-xs font-medium text-muted-foreground transition hover:bg-muted hover:text-foreground disabled:opacity-50"
              >
                {t("取消")}
              </button>
              <button
                type="button"
                disabled={
                  batchComplete.isPending || effectiveSelectedIDs.size === 0
                }
                onClick={() => void handleBatchSubmit()}
                className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-emerald-600 px-3 text-xs font-medium text-white shadow-xs transition hover:bg-emerald-700 active:scale-[0.99] disabled:opacity-50"
              >
                {batchComplete.isPending ? (
                  <Loader2 className="size-3.5 animate-spin" />
                ) : (
                  <CheckCircle2 className="size-3.5" />
                )}
                <span>
                  {t("完成所选 ({{count}})", {
                    count: effectiveSelectedIDs.size,
                  })}
                </span>
              </button>
            </div>
          </div>
        )}

        <ConfirmDialog
          open={Boolean(deleteTarget)}
          onOpenChange={(isOpen) => !isOpen && setDeleteTarget(null)}
          title={t("删除这个卡片？")}
          description={t("删除卡片将同步清理相关记录，该操作无法撤销。")}
          confirmLabel={t("删除卡片")}
          pending={deleteMutation.isPending}
          onConfirm={() => {
            if (deleteTarget) {
              deleteMutation.mutate(deleteTarget);
            }
          }}
        />

        <EditCardDialog
          card={editTarget}
          open={Boolean(editTarget)}
          onOpenChange={(isOpen) => !isOpen && setEditTarget(null)}
        />

        <CardRowActionSheet
          card={sheetTarget}
          open={Boolean(sheetTarget)}
          onOpenChange={(isOpen) => !isOpen && setSheetTargetID(null)}
          preserve={Boolean(sheetTarget && sheetTarget.id === mainDiscussionID)}
          isActive={Boolean(sheetTarget && sheetTarget.id === activeCardID)}
          completePending={completeReviewMutation.isPending}
          readPending={readStateMutation.isPending}
          pinPending={pinMutation.isPending}
          mutePending={muteMutation.isPending}
          deletePending={deleteMutation.isPending}
          onComplete={(target) => {
            completeReviewMutation.mutate({
              id: target.id,
              projectID: target.project_id,
            });
          }}
          onToggleRead={(target, nextUnread) => {
            readStateMutation.mutate({
              id: target.id,
              unread: nextUnread,
              projectID: target.project_id,
              isActive: target.id === activeCardID,
            });
          }}
          onTogglePin={(target) => {
            pinMutation.mutate({
              id: target.id,
              pinned: !target.pinned_at,
            });
          }}
          onToggleMute={(target) => {
            muteMutation.mutate({
              id: target.id,
              muted: !target.notifications_muted,
              projectID: target.project_id,
            });
          }}
          onEdit={(target) => setEditTarget(target)}
          onDelete={(target) => setDeleteTarget(target)}
        />
      </SheetContent>
    </UISheet>
  );
}

export interface QuickCardSwitcherProps {
  projectID: string;
  activeCardID?: string;
  activeAttemptStatus?: string;
  className?: string;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  triggerOnly?: boolean;
  modalOnly?: boolean;
}

/**
 * 完整组合版 QuickCardSwitcher
 * 提供向后兼容性；当仅需按钮时可传 triggerOnly，仅需弹窗时可传 modalOnly。
 */
export function MobileQuickCardSwitcher({
  projectID,
  activeCardID,
  activeAttemptStatus,
  className = "",
  open: controlledOpen,
  onOpenChange: controlledOnOpenChange,
  triggerOnly = false,
  modalOnly = false,
}: QuickCardSwitcherProps) {
  const [internalOpen, setInternalOpen] = useState(false);
  const isControlled = controlledOpen !== undefined;
  const open = isControlled ? controlledOpen : internalOpen;

  const setOpen = useCallback(
    (nextOpen: boolean) => {
      if (!isControlled) {
        setInternalOpen(nextOpen);
      }
      controlledOnOpenChange?.(nextOpen);
    },
    [isControlled, controlledOnOpenChange],
  );

  if (triggerOnly) {
    return (
      <QuickCardSwitcherTrigger
        projectID={projectID}
        activeCardID={activeCardID}
        activeAttemptStatus={activeAttemptStatus}
        className={className}
        onClick={() => setOpen(true)}
      />
    );
  }

  if (modalOnly) {
    return (
      <QuickCardSwitcherModal
        projectID={projectID}
        activeCardID={activeCardID}
        activeAttemptStatus={activeAttemptStatus}
        open={open}
        onOpenChange={setOpen}
      />
    );
  }

  return (
    <>
      <QuickCardSwitcherTrigger
        projectID={projectID}
        activeCardID={activeCardID}
        activeAttemptStatus={activeAttemptStatus}
        className={className}
        onClick={() => setOpen(true)}
      />
      <QuickCardSwitcherModal
        projectID={projectID}
        activeCardID={activeCardID}
        activeAttemptStatus={activeAttemptStatus}
        open={open}
        onOpenChange={setOpen}
      />
    </>
  );
}

export { MobileQuickCardSwitcher as QuickCardSwitcher };
