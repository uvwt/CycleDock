import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useNavigate, useSearchParams } from "react-router-dom";
import {
  DndContext,
  DragOverlay,
  KeyboardSensor,
  MouseSensor,
  TouchSensor,
  useDraggable,
  useDroppable,
  useSensor,
  useSensors,
  type DragEndEvent,
  type DragStartEvent,
} from "@dnd-kit/core";
import {
  BellOff,
  Check,
  CheckCircle2,
  ImagePlus,
  ListChecks,
  ListPlus,
  Loader2,
  Pin,
} from "lucide-react";
import { toast } from "sonner";
import { useTranslation } from "react-i18next";
import { api } from "../../shared/api/client";
import { keys, queryClient } from "../../app/query";
import {
  Button,
  ErrorView,
  Field,
  Modal,
  Spinner,
  Switch,
  TextArea,
  TextInput,
} from "../../shared/ui/components";
import { BoardSkeleton } from "./BoardSkeleton";
import {
  CardStatusDot,
  getCardVisualStatus,
} from "../../shared/ui/CardStatusDot";
import { CardClaimBadge } from "../../shared/ui/CardClaimBadge";
import {
  getCardClaimInfo,
  useClaimTimeTick,
} from "../../shared/lib/card-claim";
import { loadCardPage } from "../../app/route-preload";
import { upsertCachedProjectCard } from "../../shared/lib/card-cache";
import {
  isAllReviewSelected,
  reconcileReviewSelection,
  toggleReviewSelection,
  toggleSelectAllReview,
} from "../../shared/lib/review-acceptance";
import { useBatchCompleteReviewCards } from "../../shared/lib/useCompleteReviewCard";
import type { Card, Project, TodoState } from "../../shared/api/types";
import { useProject } from "../../app/project-context";
import {
  COMPOSER_FILE_ACCEPT,
  MAX_COMPOSER_IMAGES,
  useComposerImages,
} from "../cards/useComposerImages";
import { ComposerImageTray } from "../timeline/AttachmentGallery";

const states: TodoState[] = ["todo", "working", "review", "done"];
const labels: Record<TodoState, string> = {
  todo: "待办",
  working: "进行中",
  review: "待验收",
  done: "已完成",
};

const laneAccentMap: Record<TodoState, { badge: string; activeTab: string; dot: string }> = {
  todo: {
    badge: "border-slate-200 bg-slate-100/80 text-slate-600 dark:border-slate-800 dark:bg-slate-900/60 dark:text-slate-400",
    activeTab: "border-slate-300 bg-surface text-foreground shadow-xs dark:border-slate-700",
    dot: "bg-slate-400",
  },
  working: {
    badge: "border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-900/60 dark:bg-sky-950/40 dark:text-sky-300",
    activeTab: "border-sky-300/80 bg-surface text-sky-700 shadow-xs dark:border-sky-700/80 dark:text-sky-300",
    dot: "bg-sky-500",
  },
  review: {
    badge: "border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-900/60 dark:bg-amber-950/40 dark:text-amber-300",
    activeTab: "border-amber-300/80 bg-surface text-amber-700 shadow-xs dark:border-amber-700/80 dark:text-amber-300",
    dot: "bg-amber-500",
  },
  done: {
    badge: "border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-900/60 dark:bg-emerald-950/40 dark:text-emerald-300",
    activeTab: "border-emerald-300/80 bg-surface text-emerald-700 shadow-xs dark:border-emerald-700/80 dark:text-emerald-300",
    dot: "bg-emerald-500",
  },
};

function formatRelativeTime(dateStr?: string) {
  if (!dateStr) return "";
  const date = new Date(dateStr);
  const now = new Date();
  const diffMs = now.getTime() - date.getTime();
  if (Number.isNaN(diffMs)) return "";
  const diffMins = Math.floor(diffMs / (1000 * 60));
  const diffHours = Math.floor(diffMs / (1000 * 60 * 60));
  const diffDays = Math.floor(diffMs / (1000 * 60 * 60 * 24));
  if (diffMins < 5) return "刚刚";
  if (diffMins < 60) return `${diffMins}m`;
  if (diffHours < 24) return `${diffHours}h`;
  if (diffDays === 1) return "昨天";
  if (diffDays < 7) return `${diffDays}d`;
  return `${date.getMonth() + 1}/${date.getDate()}`;
}
interface LaneBatchAcceptance {
  active: boolean;
  selectedIDs: ReadonlySet<string>;
  allSelected: boolean;
  pending: boolean;
  onToggleMode: () => void;
  onToggleCard: (cardID: string) => void;
  onToggleSelectAll: () => void;
  onCancel: () => void;
  onSubmit: () => void;
}

function Lane({
  state,
  cards,
  onOpen,
  className = "",
  hasMoreDone,
  loadingMoreDone,
  onLoadMoreDone,
  batchAcceptance,
  claimNowMs,
}: {
  state: TodoState;
  cards: Card[];
  onOpen: (card: Card) => void;
  className?: string;
  hasMoreDone?: boolean;
  loadingMoreDone?: boolean;
  onLoadMoreDone?: () => void;
  batchAcceptance?: LaneBatchAcceptance;
  claimNowMs?: number;
}) {
  const { t } = useTranslation();
  const { setNodeRef, isOver } = useDroppable({ id: state });
  const accent = laneAccentMap[state];
  const isBatchActive = Boolean(batchAcceptance?.active);

  return (
    <section
      ref={setNodeRef}
      className={
        "flex min-h-0 flex-col rounded-2xl border p-3.5 transition-colors " +
        (isOver
          ? "border-sky-300 bg-sky-50/50 dark:bg-sky-950/20 "
          : "border-line bg-muted/40 ") +
        className
      }
    >
      <header className="mb-2 flex shrink-0 items-center justify-between px-1">
        <div className="flex items-center gap-2">
          <h2 className="text-sm font-semibold tracking-tight text-foreground">
            {t(labels[state])}
          </h2>
          <span
            className={
              "inline-flex h-5 min-w-5 items-center justify-center rounded-full border px-1.5 text-xs font-medium tabular-nums " +
              accent.badge
            }
          >
            {cards.length}
          </span>
        </div>
        {batchAcceptance && cards.length > 0 && (
          <button
            type="button"
            onClick={batchAcceptance.onToggleMode}
            className={
              "inline-flex h-7 items-center gap-1 rounded-lg border px-2 text-xs font-medium whitespace-nowrap transition-colors " +
              (isBatchActive
                ? "border-emerald-500/40 bg-emerald-500/12 text-emerald-700 hover:bg-emerald-500/20 dark:text-emerald-300"
                : "border-line bg-surface text-muted-foreground hover:border-emerald-500/40 hover:bg-emerald-500/8 hover:text-emerald-700 dark:hover:text-emerald-300")
            }
          >
            <ListChecks className="size-3.5" />
            <span>{isBatchActive ? t("取消") : t("批量验收")}</span>
          </button>
        )}
      </header>
      {isBatchActive && batchAcceptance && (
        <div className="mb-2 flex shrink-0 flex-wrap items-center justify-between gap-2 rounded-xl border border-emerald-500/25 bg-emerald-500/8 px-2.5 py-2">
          <button
            type="button"
            disabled={batchAcceptance.pending}
            onClick={batchAcceptance.onToggleSelectAll}
            className="inline-flex h-7 items-center gap-1.5 rounded-md px-1.5 text-xs font-medium text-foreground transition hover:bg-surface/80 disabled:opacity-50"
          >
            <span
              aria-hidden="true"
              className={
                "grid size-4 place-items-center rounded border transition-colors " +
                (batchAcceptance.allSelected
                  ? "border-emerald-600 bg-emerald-600 text-white"
                  : "border-line bg-surface text-transparent")
              }
            >
              <Check className="size-3 stroke-[2.5]" />
            </span>
            <span>
              {batchAcceptance.allSelected ? t("取消全选") : t("全选")}
            </span>
          </button>
          <div className="flex items-center gap-1.5">
            <button
              type="button"
              disabled={batchAcceptance.pending}
              onClick={batchAcceptance.onCancel}
              className="inline-flex h-7 items-center rounded-lg border border-line bg-surface px-2.5 text-xs font-medium text-muted-foreground transition hover:bg-muted hover:text-foreground disabled:opacity-50"
            >
              {t("取消")}
            </button>
            <button
              type="button"
              disabled={
                batchAcceptance.pending ||
                batchAcceptance.selectedIDs.size === 0
              }
              onClick={batchAcceptance.onSubmit}
              className="inline-flex h-7 items-center gap-1 rounded-lg bg-emerald-600 px-2.5 text-xs font-medium text-white shadow-2xs transition hover:bg-emerald-700 disabled:opacity-50"
            >
              {batchAcceptance.pending ? (
                <Loader2 className="size-3.5 animate-spin" />
              ) : (
                <CheckCircle2 className="size-3.5" />
              )}
              <span>
                {t("完成所选 ({{count}})", {
                  count: batchAcceptance.selectedIDs.size,
                })}
              </span>
            </button>
          </div>
        </div>
      )}
      <div className="scrollbar-thin flex min-h-0 flex-1 flex-col space-y-2.5 overflow-y-auto px-1 pt-1.5 pb-24 lg:pb-2">
        {cards.map((c) => (
          <TaskCard
            key={c.id}
            card={c}
            onOpen={onOpen}
            selectable={isBatchActive}
            selected={Boolean(batchAcceptance?.selectedIDs.has(c.id))}
            onToggleSelect={batchAcceptance?.onToggleCard}
            claimNowMs={claimNowMs}
          />
        ))}
        {state === "done" && hasMoreDone && (
          <div className="pt-2 pb-1 text-center">
            <button
              type="button"
              disabled={loadingMoreDone}
              onClick={onLoadMoreDone}
              className="inline-flex items-center gap-1.5 rounded-lg border border-line bg-surface px-3 py-1.5 text-xs font-medium text-muted-foreground shadow-xs hover:bg-muted/70 hover:text-foreground disabled:opacity-50 transition-colors"
            >
              {loadingMoreDone ? (
                <>
                  <Spinner text="" />
                  <span>{t("加载中...")}</span>
                </>
              ) : (
                <span>{t("加载更早的已完成卡片")}</span>
              )}
            </button>
          </div>
        )}
        {!cards.length && (
          <div className="grid flex-1 place-items-center rounded-xl border border-dashed border-line/70 bg-surface/30 p-6 text-center">
            <p className="text-xs text-faint">{t("没有任务")}</p>
          </div>
        )}
      </div>
    </section>
  );
}

function TaskCard({
  card,
  onOpen,
  isOverlay = false,
  selectable = false,
  selected = false,
  onToggleSelect,
  claimNowMs,
}: {
  card: Card;
  onOpen?: (c: Card) => void;
  isOverlay?: boolean;
  selectable?: boolean;
  selected?: boolean;
  onToggleSelect?: (cardID: string) => void;
  claimNowMs?: number;
}) {
  const { t } = useTranslation();
  const { attributes, listeners, setNodeRef, isDragging } = useDraggable({
    id: card.id,
    disabled: selectable,
  });
  const visualStatus = getCardVisualStatus(card);
  const claim = getCardClaimInfo(card);
  const updatedTime = formatRelativeTime(card.updated_at);
  const attachmentCount =
    card.attachment_count ?? card.attachments?.length ?? 0;

  if (isOverlay) {
    return (
      <div
        data-claimed={claim.claimed ? "true" : undefined}
        className={
          "w-full rounded-xl border bg-surface p-3 text-left shadow-2xl ring-2 rotate-1 cursor-grabbing select-none " +
          (claim.claimed
            ? "claimed-card-shimmer border-emerald-500/65 ring-emerald-500/25"
            : "border-sky-400/80 ring-sky-400/20")
        }
      >
        <div className="flex items-start gap-2.5">
          <div className="mt-1 shrink-0">
            <CardStatusDot
              status={visualStatus}
              muted={Boolean(card.notifications_muted)}
            />
          </div>
          <div className="min-w-0 flex-1">
            <div className="flex items-start justify-between gap-2">
              <div className="flex min-w-0 flex-1 items-center gap-1.5">
                <h3 className="line-clamp-2 text-sm font-medium leading-snug text-foreground">
                  {card.title}
                </h3>
                {card.pinned_at && (
                  <Pin className="size-3 shrink-0 text-amber-500 fill-amber-500 rotate-45" />
                )}
                {card.notifications_muted && (
                  <BellOff className="size-3 shrink-0 text-muted-foreground/75" />
                )}
              </div>
              {updatedTime && (
                <span className="shrink-0 text-[11px] font-normal tabular-nums text-faint/70">
                  {updatedTime}
                </span>
              )}
            </div>
          </div>
        </div>
        {claim.claimed && (
          <CardClaimBadge claim={claim} nowMs={claimNowMs} variant="card" />
        )}
      </div>
    );
  }

  return (
    <button
      ref={setNodeRef}
      {...(selectable ? {} : attributes)}
      {...(selectable ? {} : listeners)}
      role={selectable ? "checkbox" : undefined}
      aria-checked={selectable ? selected : undefined}
      data-claimed={claim.claimed ? "true" : undefined}
      onClick={() => {
        if (selectable) {
          onToggleSelect?.(card.id);
          return;
        }
        onOpen?.(card);
      }}
      className={
        "group relative w-full rounded-xl border p-3 text-left shadow-xs transition-all duration-150 " +
        (selected
          ? "border-emerald-500/60 bg-emerald-500/8 ring-1 ring-emerald-500/25 "
          : claim.claimed
            ? "claimed-card-shimmer claimed-card-surface border-emerald-500/45 bg-emerald-500/[0.035] hover:-translate-y-0.5 hover:border-emerald-500/75 hover:shadow-md dark:border-emerald-400/40 dark:bg-emerald-500/[0.07] dark:hover:border-emerald-400/65 "
            : "border-line bg-surface hover:-translate-y-0.5 hover:border-sky-300 hover:shadow-md dark:hover:border-sky-700/80 ") +
        (isDragging ? "opacity-25 border-dashed border-sky-400/80" : "")
      }
    >
      <div className="flex items-start gap-2.5">
        {selectable ? (
          <span
            aria-hidden="true"
            className={
              "mt-0.5 grid size-4 shrink-0 place-items-center rounded border transition-colors " +
              (selected
                ? "border-emerald-600 bg-emerald-600 text-white"
                : "border-line bg-canvas text-transparent")
            }
          >
            <Check className="size-3 stroke-[2.5]" />
          </span>
        ) : (
          <div className="mt-1 shrink-0">
            <CardStatusDot
              status={visualStatus}
              muted={Boolean(card.notifications_muted)}
            />
          </div>
        )}
        <div className="min-w-0 flex-1">
          <div className="flex items-start justify-between gap-2">
            <div className="flex min-w-0 flex-1 items-center gap-1.5">
              <h3 className="line-clamp-2 text-sm font-medium leading-snug text-foreground group-hover:text-primary">
                {card.title}
              </h3>
              {card.pinned_at && (
                <Pin className="size-3 shrink-0 text-amber-500 fill-amber-500 rotate-45" />
              )}
              {card.notifications_muted && (
                <BellOff className="size-3 shrink-0 text-muted-foreground/75" />
              )}
              {attachmentCount > 0 && (
                <span
                  className="inline-flex shrink-0 items-center gap-0.5 rounded-md bg-muted/70 px-1.5 py-0.5 text-[10px] font-medium tabular-nums text-muted-foreground"
                  title={t("附带 {{count}} 个附件", { count: attachmentCount })}
                >
                  <ImagePlus className="size-2.5" />
                  <span>{attachmentCount}</span>
                </span>
              )}
            </div>
            {updatedTime && (
              <span className="shrink-0 text-[11px] font-normal tabular-nums text-faint/70">
                {updatedTime}
              </span>
            )}
          </div>
        </div>
      </div>
      {claim.claimed && (
        <CardClaimBadge claim={claim} nowMs={claimNowMs} variant="card" />
      )}
    </button>
  );
}
export default function BoardPage() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const [creating, setCreating] = useState(false);
  const [creatingTodo, setCreatingTodo] = useState(false);
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [todoTitle, setTodoTitle] = useState("");
  const [todoDescription, setTodoDescription] = useState("");
  const [todoImageDragOver, setTodoImageDragOver] = useState(false);
  const [todoAutoStart, setTodoAutoStart] = useState(false);
  const todoImageInputRef = useRef<HTMLInputElement | null>(null);
  const todoImages = useComposerImages({});

  function closeCreateTodoModal() {
    setCreatingTodo(false);
    setTodoImageDragOver(false);
    setTodoAutoStart(false);
    todoImages.clear();
  }
  const [isDesktop, setIsDesktop] = useState(() => {
    if (typeof window !== "undefined" && window.matchMedia) {
      return window.matchMedia("(min-width: 1024px)").matches;
    }
    return true;
  });

  useEffect(() => {
    if (typeof window === "undefined" || !window.matchMedia) return;
    const media = window.matchMedia("(min-width: 1024px)");
    const listener = (e: MediaQueryListEvent) => setIsDesktop(e.matches);
    media.addEventListener("change", listener);
    return () => media.removeEventListener("change", listener);
  }, []);

  const {
    projectID,
    isPending: projectsPending,
    error: projectsError,
    refetch: refetchProjects,
    setProjectID,
  } = useProject();

  const [moreDoneCards, setMoreDoneCards] = useState<Card[]>([]);
  const [hasMoreDone, setHasMoreDone] = useState(false);
  const [loadingMoreDone, setLoadingMoreDone] = useState(false);

  // When projectID changes, reset extra loaded done cards
  useEffect(() => {
    setMoreDoneCards([]);
    setHasMoreDone(false);
  }, [projectID]);

  const cards = useQuery({
    queryKey: keys.cards(projectID || ""),
    queryFn: () => api.cards(projectID!),
    enabled: !!projectID,
  });

  // Check if initial active cards list hit the 30 done cards limit
  useEffect(() => {
    if (!cards.data) return;
    const initialDone = cards.data.filter(
      (c) => c.kind === "todo" && c.todo_state === "done",
    );
    // If backend truncated at 30 items, there might be more
    if (initialDone.length >= 30 && moreDoneCards.length === 0) {
      setHasMoreDone(true);
    }
  }, [cards.data, moreDoneCards.length]);

  const handleLoadMoreDone = async () => {
    if (!projectID || loadingMoreDone) return;
    setLoadingMoreDone(true);
    try {
      const offset = (cards.data || []).filter(
        (c) => c.kind === "todo" && c.todo_state === "done",
      ).length + moreDoneCards.length;
      const res = await api.projectDoneCards(projectID, 30, offset);
      if (res.cards.length === 0) {
        setHasMoreDone(false);
      } else {
        setMoreDoneCards((prev) => {
          const map = new Map<string, Card>();
          for (const c of prev) map.set(c.id, c);
          for (const c of res.cards) map.set(c.id, c);
          return Array.from(map.values());
        });
        setHasMoreDone(res.has_more);
      }
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t("加载失败"));
    } finally {
      setLoadingMoreDone(false);
    }
  };

  const cardsByState = useMemo(() => {
    const map: Record<TodoState, Card[]> = {
      todo: [],
      working: [],
      review: [],
      done: [],
    };
    for (const c of cards.data || []) {
      if (c.kind === "todo" && c.todo_state && states.includes(c.todo_state)) {
        map[c.todo_state].push(c);
      }
    }
    if (moreDoneCards.length > 0) {
      const doneMap = new Map<string, Card>();
      for (const c of map.done) doneMap.set(c.id, c);
      for (const c of moreDoneCards) doneMap.set(c.id, c);
      map.done = Array.from(doneMap.values());
    }
    return map;
  }, [cards.data, moreDoneCards]);

  const hasClaimedTodo = useMemo(
    () =>
      (cards.data || []).some(
        (c) => c.kind === "todo" && getCardClaimInfo(c).claimed,
      ),
    [cards.data],
  );
  const claimNowMs = useClaimTimeTick(hasClaimedTodo);

  // 默认激活用户最需要关注的列：working > todo > 首个非空列 > working
  const [selectedTab, setSelectedTab] = useState<TodoState | null>(null);
  const [reviewBatchProjectID, setReviewBatchProjectID] = useState<string | null>(
    null,
  );
  const [selectedReviewIDs, setSelectedReviewIDs] = useState<Set<string>>(
    () => new Set(),
  );
  const batchComplete = useBatchCompleteReviewCards(projectID || undefined);
  const reviewCardIDs = useMemo(
    () => cardsByState.review.map((card) => card.id),
    [cardsByState.review],
  );
  const isReviewBatchMode =
    Boolean(projectID) &&
    reviewBatchProjectID === projectID &&
    reviewCardIDs.length > 0;
  const effectiveSelectedReviewIDs = useMemo(
    () =>
      isReviewBatchMode
        ? reconcileReviewSelection(selectedReviewIDs, reviewCardIDs)
        : new Set<string>(),
    [isReviewBatchMode, reviewCardIDs, selectedReviewIDs],
  );
  const allReviewSelected = isAllReviewSelected(
    effectiveSelectedReviewIDs,
    reviewCardIDs,
  );

  const exitReviewBatchMode = useCallback(() => {
    setReviewBatchProjectID(null);
    setSelectedReviewIDs(new Set());
  }, []);

  const handleReviewBatchSubmit = useCallback(async () => {
    const ids = Array.from(effectiveSelectedReviewIDs);
    if (ids.length === 0) return;
    const result = await batchComplete.completeBatch(ids);
    if (result.failedIDs.length === 0) {
      exitReviewBatchMode();
    } else {
      setSelectedReviewIDs(new Set(result.failedIDs));
    }
  }, [batchComplete, effectiveSelectedReviewIDs, exitReviewBatchMode]);

  const reviewBatchAcceptance: LaneBatchAcceptance = {
    active: isReviewBatchMode,
    selectedIDs: effectiveSelectedReviewIDs,
    allSelected: allReviewSelected,
    pending: batchComplete.isPending,
    onToggleMode: () => {
      if (isReviewBatchMode) {
        exitReviewBatchMode();
      } else if (projectID) {
        setSelectedReviewIDs(new Set());
        setReviewBatchProjectID(projectID);
      }
    },
    onToggleCard: (cardID: string) => {
      setSelectedReviewIDs((prev) => toggleReviewSelection(prev, cardID));
    },
    onToggleSelectAll: () => {
      setSelectedReviewIDs((prev) =>
        toggleSelectAllReview(
          reconcileReviewSelection(prev, reviewCardIDs),
          reviewCardIDs,
        ),
      );
    },
    onCancel: exitReviewBatchMode,
    onSubmit: () => {
      void handleReviewBatchSubmit();
    },
  };

  const activeTab: TodoState = useMemo(() => {
    if (selectedTab) return selectedTab;
    if (cardsByState.working.length > 0) return "working";
    if (cardsByState.todo.length > 0) return "todo";
    const firstNonEmpty = states.find((s) => cardsByState[s].length > 0);
    return firstNonEmpty || "working";
  }, [selectedTab, cardsByState]);

  const mobileContainerRef = useRef<HTMLDivElement>(null);
  const isProgrammaticScrollRef = useRef(false);

  // 初始化或当激活 Tab 变化时无动画同步对齐移动端滑动容器（首屏渲染前直接到位，避免每次进页面播滑动动画）
  useLayoutEffect(() => {
    if (isDesktop || isProgrammaticScrollRef.current) return;
    const container = mobileContainerRef.current;
    if (!container) return;
    const targetIndex = states.indexOf(activeTab);
    if (targetIndex >= 0) {
      const targetScrollLeft = targetIndex * container.clientWidth;
      if (Math.abs(container.scrollLeft - targetScrollLeft) > 2) {
        container.scrollTo({
          left: targetScrollLeft,
          behavior: "instant",
        });
      }
    }
  }, [activeTab, isDesktop, cards.isPending]);

  function handleTabSelect(state: TodoState) {
    setSelectedTab(state);
    if (state !== "review" && isReviewBatchMode) {
      exitReviewBatchMode();
    }
    const container = mobileContainerRef.current;
    if (!container) return;
    const targetIndex = states.indexOf(state);
    if (targetIndex >= 0) {
      isProgrammaticScrollRef.current = true;
      const targetScrollLeft = targetIndex * container.clientWidth;
      container.scrollTo({
        left: targetScrollLeft,
        behavior: "smooth",
      });
      setTimeout(() => {
        isProgrammaticScrollRef.current = false;
      }, 400);
    }
  }

  function handleMobileScroll() {
    if (isProgrammaticScrollRef.current) return;
    const container = mobileContainerRef.current;
    if (!container || container.clientWidth === 0) return;
    const scrollLeft = container.scrollLeft;
    const width = container.clientWidth;
    const index = Math.round(scrollLeft / width);
    if (index >= 0 && index < states.length) {
      const state = states[index];
      if (state !== activeTab) {
        setSelectedTab(state);
        if (state !== "review" && isReviewBatchMode) {
          exitReviewBatchMode();
        }
      }
    }
  }

  const creatingFromURL = searchParams.get("new") === "project";

  function setCreateProjectOpen(open: boolean) {
    setCreating(open);
    if (open || !creatingFromURL) return;

    const next = new URLSearchParams(searchParams);
    next.delete("new");
    setSearchParams(next, { replace: true });
  }

  const create = useMutation({
    mutationFn: () =>
      api.createProject({
        name: name.trim(),
        description: description.trim(),
      }),
    onSuccess: (project) => {
      setCreating(false);
      setName("");
      setDescription("");
      queryClient.setQueryData<Project[]>(keys.projects, (old) =>
        old ? [...old, project] : [project],
      );
      void queryClient.invalidateQueries({ queryKey: keys.projects });
      setProjectID(project.id);
      navigate("/board/" + project.id);
    },
    onError: (e) => toast.error(String(e)),
  });
  const createTodo = useMutation({
    mutationFn: () => {
      void loadCardPage();
      const attachmentIDs = todoImages.readyAttachments.map((att) => att.id);
      return api.createTodo(
        projectID!,
        todoTitle.trim(),
        todoDescription.trim(),
        attachmentIDs,
        todoAutoStart,
      );
    },
    onSuccess: (card) => {
      setCreatingTodo(false);
      setTodoTitle("");
      setTodoDescription("");
      setTodoImageDragOver(false);
      setTodoAutoStart(false);
      todoImages.clear();
      if (projectID) {
        upsertCachedProjectCard(queryClient, projectID, card);
        void queryClient.invalidateQueries({
          queryKey: keys.cards(projectID),
        });
      }
      navigate(`/cards/${projectID}/${card.id}`);
    },
    onError: (e) => toast.error(String(e)),
  });
  const move = useMutation({
    mutationFn: ({ id, state }: { id: string; state: TodoState }) =>
      api.moveTodo(id, state),
    onMutate: async ({ id, state }) => {
      // 1. 取消当前正在进行的重新获取，避免覆盖乐观更新
      await queryClient.cancelQueries({
        queryKey: keys.cards(projectID || ""),
      });

      // 2. 保存旧状态快照，用于网络异常时回滚
      const previousCards = queryClient.getQueryData<Card[]>(
        keys.cards(projectID || ""),
      );

      // 3. 乐观将卡片状态更新为目标列，让松手瞬间卡片立即出现在新列
      if (previousCards) {
        queryClient.setQueryData<Card[]>(
          keys.cards(projectID || ""),
          previousCards.map((c) =>
            c.id === id ? { ...c, todo_state: state } : c,
          ),
        );
      }

      return { previousCards };
    },
    onError: (e, _, context) => {
      // 失败时回滚到旧快照
      if (context?.previousCards) {
        queryClient.setQueryData(
          keys.cards(projectID || ""),
          context.previousCards,
        );
      }
      toast.error(e instanceof Error ? e.message : t("移动失败"));
    },
    onSettled: () => {
      // 无论成功还是失败，最终重新与服务端同步
      void queryClient.invalidateQueries({
        queryKey: keys.cards(projectID || ""),
      });
    },
  });
  const [activeCard, setActiveCard] = useState<Card | null>(null);

  const sensors = useSensors(
    useSensor(MouseSensor, { activationConstraint: { distance: 8 } }),
    useSensor(TouchSensor, {
      activationConstraint: {
        delay: 250,
        tolerance: 5,
      },
    }),
    useSensor(KeyboardSensor),
  );

  function handleDragStart(e: DragStartEvent) {
    const card = cards.data?.find((c) => c.id === e.active.id) || null;
    setActiveCard(card);
  }

  function handleDragEnd(e: DragEndEvent) {
    setActiveCard(null);
    dragEnd(e);
  }

  function handleDragCancel() {
    setActiveCard(null);
  }

  function dragEnd(e: DragEndEvent) {
    const state = e.over?.id as TodoState | undefined;
    const card = cards.data?.find((c) => c.id === e.active.id);
    if (
      !card ||
      !state ||
      !states.includes(state) ||
      card.kind !== "todo" ||
      card.todo_state === state
    )
      return;
    if (state === "done" && card.todo_state !== "review") return;
    move.mutate({ id: card.id, state });
  }
  function open(card: Card) {
    navigate(
      (card.kind === "discussion" ? "/chat/" : "/cards/") +
        projectID +
        "/" +
        card.id,
    );
  }
  return (
    <main className="mx-auto flex h-full w-full min-w-0 max-w-7xl flex-1 flex-col overflow-hidden px-4 py-3 md:px-8 md:py-8">
      <header className="mb-7 hidden shrink-0 flex-wrap items-center justify-between gap-4 md:flex">
        <div>
          <h1 className="text-3xl font-semibold tracking-tight text-heading">
            {t("任务")}
          </h1>
          <p className="mt-1 text-sm text-muted-foreground">
            {t("查看任务执行状态，跟踪待办进度。")}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {projectID && (
            <Button variant="primary" onClick={() => setCreatingTodo(true)}>
              <ListPlus className="size-4" />
              {t("新建待办")}
            </Button>
          )}
        </div>
      </header>
      {projectsPending && <BoardSkeleton />}
      {Boolean(projectsError) && !projectID && (
        <ErrorView error={projectsError} onRetry={refetchProjects} />
      )}
      {projectID && (
        <div className="flex min-h-0 flex-1 flex-col">
          {cards.isPending ? (
            <BoardSkeleton />
          ) : cards.error && !cards.data ? (
            <ErrorView
              error={cards.error}
              onRetry={() => void cards.refetch()}
            />
          ) : (
            <>
              {/* 移动端 (lg:hidden)：顶部分段 Tabs + 左右平滑滚动单列容器 */}
              {!isDesktop && (
                <div className="flex min-h-0 flex-1 flex-col">
                  {/* 顶部吸顶分段器 Tabs */}
                  <div className="flex shrink-0 items-center gap-2 pb-3">
                    <div className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto rounded-xl border border-line bg-muted/50 p-1 scrollbar-none">
                      {states.map((state) => {
                        const isActive = activeTab === state;
                        const count = cardsByState[state].length;
                        const accent = laneAccentMap[state];
                        return (
                          <button
                            key={state}
                            type="button"
                            onClick={() => handleTabSelect(state)}
                            className={
                              "flex flex-1 items-center justify-center gap-1 whitespace-nowrap rounded-lg px-2 py-1.5 text-xs font-medium transition-all " +
                              (isActive
                                ? accent.activeTab
                                : "text-muted-foreground hover:bg-muted hover:text-foreground")
                            }
                          >
                            <span
                              className={
                                "size-1.5 shrink-0 rounded-full transition-opacity " +
                                accent.dot +
                                (isActive ? " opacity-100" : " opacity-40")
                              }
                            />
                            <span>{t(labels[state])}</span>
                            <span
                              className={
                                "ml-0.5 rounded-full px-1.5 py-0.2 text-[10px] tabular-nums " +
                                (isActive
                                  ? "bg-muted font-semibold text-foreground"
                                  : "bg-muted/70 text-muted-foreground")
                              }
                            >
                              {count}
                            </span>
                          </button>
                        );
                      })}
                    </div>
                    <Button
                      variant="primary"
                      size="icon-sm"
                      title={t("新建待办")}
                      aria-label={t("新建待办")}
                      onClick={() => setCreatingTodo(true)}
                      className="size-9 shrink-0 rounded-xl md:hidden"
                    >
                      <ListPlus className="size-4" />
                    </Button>
                  </div>

                  {/* 移动端左右滑动单列卡片平铺容器 */}
                  {/* -mx-4 贴齐屏幕边缘消除滑动时的两侧裁切空白，单列内用 px-4 保持对齐 */}
                  <div
                    ref={mobileContainerRef}
                    onScroll={handleMobileScroll}
                    className="-mx-4 flex min-h-0 flex-1 snap-x snap-mandatory overflow-x-auto overflow-y-hidden scrollbar-none"
                  >
                    {states.map((state) => (
                      <div
                        key={state}
                        className="min-h-0 w-full shrink-0 snap-center snap-always px-4 pb-2"
                      >
                        <Lane
                          state={state}
                          cards={cardsByState[state]}
                          onOpen={open}
                          className="h-full"
                          hasMoreDone={state === "done" && hasMoreDone}
                          loadingMoreDone={state === "done" && loadingMoreDone}
                          onLoadMoreDone={handleLoadMoreDone}
                          batchAcceptance={
                            state === "review" ? reviewBatchAcceptance : undefined
                          }
                          claimNowMs={claimNowMs}
                        />
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {/* 桌面端 (hidden lg:flex)：成熟的 4 列并行看板与拖拽视图 */}
              {isDesktop && (
                <div className="flex min-h-0 flex-1 flex-col">
                  <DndContext
                    sensors={sensors}
                    onDragStart={handleDragStart}
                    onDragEnd={handleDragEnd}
                    onDragCancel={handleDragCancel}
                  >
                    <div className="grid min-h-0 flex-1 grid-cols-4 gap-3.5 overflow-visible">
                      {states.map((state) => (
                        <Lane
                          key={state}
                          state={state}
                          cards={cardsByState[state]}
                          onOpen={open}
                          hasMoreDone={state === "done" && hasMoreDone}
                          loadingMoreDone={state === "done" && loadingMoreDone}
                          onLoadMoreDone={handleLoadMoreDone}
                          batchAcceptance={
                            state === "review" ? reviewBatchAcceptance : undefined
                          }
                          claimNowMs={claimNowMs}
                        />
                      ))}
                    </div>
                    <DragOverlay dropAnimation={null}>
                      {activeCard ? (
                        <TaskCard
                          card={activeCard}
                          isOverlay
                          claimNowMs={claimNowMs}
                        />
                      ) : null}
                    </DragOverlay>
                  </DndContext>
                </div>
              )}
            </>
          )}
        </div>
      )}
      <Modal
        open={creating || creatingFromURL}
        onOpenChange={setCreateProjectOpen}
        title={t("新建项目")}
        description={t("创建一个新的项目看板来组织任务与 Agent 会话。")}
      >
        <form
          onSubmit={(e) => {
            e.preventDefault();
            create.mutate();
          }}
          className="space-y-4"
        >
          <Field label={t("项目名称")}>
            <TextInput
              autoFocus
              required
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder={t("输入项目名称")}
            />
          </Field>
          <Field label={t("项目描述")}>
            <TextArea
              rows={3}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder={t("描述该项目的工作范围或目标")}
            />
          </Field>
          <div className="flex justify-end gap-2 pt-2">
            <Button
              variant="secondary"
              type="button"
              onClick={() => setCreateProjectOpen(false)}
            >
              {t("取消")}
            </Button>
            <Button
              variant="primary"
              type="submit"
              disabled={!name.trim() || create.isPending}
            >
              {t("创建项目")}
            </Button>
          </div>
        </form>
      </Modal>
      <Modal
        open={creatingTodo}
        onOpenChange={(open) => {
          if (!open) {
            closeCreateTodoModal();
          } else {
            setCreatingTodo(true);
          }
        }}
        title={t("新建待办")}
        description={t("添加一个待办任务到当前项目看板中。")}
      >
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (todoImages.uploading || createTodo.isPending) return;
            createTodo.mutate();
          }}
          onPaste={(e) => {
            const pastedFiles: File[] = [];
            for (const item of Array.from(e.clipboardData?.items || [])) {
              if (item.kind === "file") {
                const file = item.getAsFile();
                if (file) pastedFiles.push(file);
              }
            }
            if (pastedFiles.length > 0) {
              e.preventDefault();
              void todoImages.addFiles(pastedFiles);
            }
          }}
          className="space-y-4"
        >
          <Field label={t("待办标题")}>
            <TextInput
              autoFocus
              required
              value={todoTitle}
              onChange={(e) => setTodoTitle(e.target.value)}
              placeholder={t("要完成什么？")}
            />
          </Field>
          <Field label={t("待办描述")}>
            <TextArea
              rows={3}
              value={todoDescription}
              onChange={(e) => setTodoDescription(e.target.value)}
              placeholder={t("补充目标、范围或完成条件")}
            />
          </Field>
          <Field
            label={t("附带附件（可选）")}
            hint={t("支持图片及纯文本/日志/代码文件（单文件 ≤ 2 MB），支持点击、拖拽或粘贴，最多 {{max}} 个。", {
              max: MAX_COMPOSER_IMAGES,
            })}
          >
            <div
              data-testid="todo-image-dropzone"
              onDragOver={(e) => {
                if (Array.from(e.dataTransfer.types).includes("Files")) {
                  e.preventDefault();
                  setTodoImageDragOver(true);
                }
              }}
              onDragLeave={(e) => {
                if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
                  setTodoImageDragOver(false);
                }
              }}
              onDrop={(e) => {
                e.preventDefault();
                setTodoImageDragOver(false);
                if (e.dataTransfer.files?.length) {
                  void todoImages.addFiles(e.dataTransfer.files);
                }
              }}
              className={
                "rounded-xl border border-dashed transition-colors " +
                (todoImageDragOver
                  ? "border-primary bg-primary/5"
                  : "border-line bg-canvas/50")
              }
            >
              <input
                ref={todoImageInputRef}
                type="file"
                accept={COMPOSER_FILE_ACCEPT}
                multiple
                data-testid="todo-image-input"
                className="hidden"
                onChange={(e) => {
                  const files = e.target.files;
                  if (files && files.length > 0) {
                    void todoImages.addFiles(files);
                  }
                  e.target.value = "";
                }}
              />
              <ComposerImageTray
                items={todoImages.items}
                onRemove={todoImages.removeItem}
              />
              <div className="flex items-center justify-between gap-2 px-3 py-2.5">
                <button
                  type="button"
                  disabled={
                    createTodo.isPending ||
                    todoImages.items.length >= MAX_COMPOSER_IMAGES
                  }
                  onClick={() => todoImageInputRef.current?.click()}
                  className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg border border-line bg-surface px-2.5 py-1.5 text-xs font-medium text-foreground transition hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50"
                >
                  <ImagePlus className="size-3.5 text-muted-foreground" />
                  <span>{t("添加图片 / 文件")}</span>
                </button>
                <span className="text-[11px] tabular-nums text-muted-foreground">
                  {todoImages.uploading
                    ? t("附件上传中...")
                    : `${todoImages.items.length}/${MAX_COMPOSER_IMAGES}`}
                </span>
              </div>
            </div>
          </Field>
          <div className="flex items-start justify-between gap-3 rounded-xl border border-line/70 bg-muted/20 px-3 py-2.5">
            <div className="min-w-0 space-y-0.5">
              <div className="text-xs font-semibold text-heading">
                {t("创建后立即开始执行")}
              </div>
              <p className="text-[11px] leading-relaxed text-muted-foreground">
                {todoAutoStart
                  ? t("创建后立即交给 Cycle 开始推进此待办。")
                  : t("仅先收入待办池留档，不消耗 Token，可随时在卡片内一键启动。")}
              </p>
            </div>
            <Switch
              aria-label={t("创建后立即开始执行")}
              checked={todoAutoStart}
              onCheckedChange={setTodoAutoStart}
              className="mt-0.5 shrink-0"
            />
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Button
              variant="secondary"
              type="button"
              onClick={closeCreateTodoModal}
            >
              {t("取消")}
            </Button>
            <Button
              variant="primary"
              type="submit"
              disabled={
                !todoTitle.trim() || createTodo.isPending || todoImages.uploading
              }
            >
              {todoImages.uploading
                ? t("上传中...")
                : todoAutoStart
                  ? t("创建并开始执行")
                  : t("创建待办")}
            </Button>
          </div>
        </form>
      </Modal>
    </main>
  );
}
