import { useDeviceSelection } from "../devices/device-selection";
import { DeviceMenu } from "../devices/DeviceMenu";
import {
  Suspense,
  lazy,
  useEffect,
  useMemo,
  useRef,
  useState,
  useCallback,
} from "react";
import { useSwipeGesture, useSwipeUpGesture } from "../../shared/lib/useSwipeGesture";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useLocation, useNavigate, useParams } from "react-router-dom";
import { BellOff, Bot, BotOff, Check, Info, PanelLeft, Radar, ShieldCheck } from "lucide-react";
import { toast } from "sonner";
import { useTranslation } from "react-i18next";
import { api } from "../../shared/api/client";
import { keys, queryClient } from "../../app/query";
import { useCardStream } from "../../shared/realtime/useCardStream";
import { ErrorView, Sheet } from "../../shared/ui/components";
import type {
  Attempt,
  Card,
  CardDetail,
  CommentQuote,
  DeviceTarget,
  Identity,
  PendingTurn,
  TimelineEvent,
} from "../../shared/api/types";
import {
  applyOptimisticSentTurn,
  patchCachedCard,
} from "../../shared/lib/card-cache";
import { useCardBuiltInAgentToggle } from "../../shared/lib/useCardBuiltInAgentToggle";
import { useAgentStatus } from "../models/useAgentStatus";
import { activeCardAutoReadSuppression } from "../../shared/lib/card-read-state";
import {
  ConversationView,
  type ChoiceSelection,
  type QuotedMessage,
} from "../timeline/ConversationView";
import { useUnreadDividerSession } from "../timeline/useUnreadDividerSession";
import { ConversationSkeleton } from "../timeline/ConversationSkeleton";
import { CardHeaderInfoCard } from "./CardHeaderInfoCard";
import { CardStatusSwitch } from "./CardStatusSwitch";
import { CardStatusDot } from "../../shared/ui/CardStatusDot";
import {
  formatClaimSummary,
  getCardClaim,
} from "../../shared/lib/card-claim";
import { OngoingHealthBadge } from "../../shared/ui/OngoingHealthBadge";
import { PendingTurnQueue } from "./PendingTurnQueue";
import { ConversationComposer } from "./ConversationComposer";
import { useComposerImages } from "./useComposerImages";
import { DiscussionSidebar } from "../chat/DiscussionSidebar";
import { PlanSidebar } from "../plans/PlanSidebar";
import { WorkSidebar } from "../board/WorkSidebar";
import { useProject } from "../../app/project-context";
import { useContextSidebarVisible } from "../../app/context-sidebar";
import {
  QuickCardSwitcherTrigger,
  QuickCardSwitcherModal,
} from "../../shared/ui/MobileQuickCardSwitcher";

const AgentTracePanel = lazy(() =>
  import("../trace/AgentTracePanel").then((m) => ({
    default: m.AgentTracePanel,
  })),
);

type NavigationState = {
  initialMessage?: string;
  initialDeviceTarget?: DeviceTarget | null;
  initialIdempotencyKey?: string;
};

export default function CardPage() {
  const { t } = useTranslation();
  const { projectID = "", cardID = "" } = useParams();
  const location = useLocation();
  const navigate = useNavigate();
  const listVisible = useContextSidebarVisible();
  const { projectID: activeProjectID } = useProject();
  const [contextSidebarOpen, setContextSidebarOpen] = useState(false);
  const [activeAttemptStatus, setActiveAttemptStatus] = useState<string | undefined>();

  // 监听屏幕断点（<1024px 为移动/平板端，对应 Tailwind lg 断点）
  // 用于严格控制 Radix Dialog/Sheet 等 Portal 浮层组件的挂载，防止桌面端同时渲染出 body 浮层
  const [isMobile, setIsMobile] = useState(() => {
    if (typeof window !== "undefined" && window.matchMedia) {
      return window.matchMedia("(max-width: 1023px)").matches;
    }
    return false;
  });

  useEffect(() => {
    if (typeof window === "undefined" || !window.matchMedia) return;
    const media = window.matchMedia("(max-width: 1023px)");
    const handler = (e: MediaQueryListEvent) => setIsMobile(e.matches);
    media.addEventListener("change", handler);
    return () => media.removeEventListener("change", handler);
  }, []);

  const isDiscussion = location.pathname.startsWith("/chat");
  const isOngoing = location.pathname.startsWith("/plans");
  const actualProjectID = projectID || activeProjectID;

  // 会话列表按项目缓存查询；会话间切换时直接复用，不重新挂载整个侧边栏
  const projectCards = useQuery({
    queryKey: keys.cards(actualProjectID),
    queryFn: () => api.cards(actualProjectID),
    enabled: Boolean(actualProjectID),
  });

  const discussions = useMemo(
    () =>
      (projectCards.data || []).filter(
        (item) => item.kind === "discussion",
      ) as Card[],
    [projectCards.data],
  );

  function openDiscussion(item: Card) {
    activeCardAutoReadSuppression.clearSuppressed(item.id);
    setContextSidebarOpen(false);
    navigate(`/chat/${item.project_id}/${item.id}`);
  }

  function startDiscussion() {
    setContextSidebarOpen(false);
    navigate(`/chat?project=${encodeURIComponent(actualProjectID)}`);
  }

  function openWork(item: Card) {
    activeCardAutoReadSuppression.clearSuppressed(item.id);
    setContextSidebarOpen(false);
    navigate(
      `/${item.kind === "ongoing" ? "plans" : "cards"}/${item.project_id}/${item.id}`,
    );
  }

  const discussionSidebar =
    isDiscussion && actualProjectID ? (
      <DiscussionSidebar
        discussions={discussions}
        activeCardID={cardID}
        activeAttemptStatus={activeAttemptStatus}
        onSelect={openDiscussion}
        onCreate={startDiscussion}
        loading={projectCards.isPending}
      />
    ) : null;

  const workSidebar =
    !isDiscussion && !isOngoing && actualProjectID ? (
      <WorkSidebar
        cards={projectCards.data || []}
        activeCardID={cardID}
        activeAttemptStatus={activeAttemptStatus}
        onSelect={openWork}
        loading={projectCards.isPending}
      />
    ) : null;

  function openPlansOverview() {
    setContextSidebarOpen(false);
    navigate(
      actualProjectID
        ? `/plans?project=${encodeURIComponent(actualProjectID)}`
        : "/plans",
    );
  }

  const contextSidebar = isDiscussion ? (
    discussionSidebar
  ) : isOngoing ? (
    <PlanSidebar
      cards={projectCards.data || []}
      projectID={actualProjectID}
      activeCardID={cardID}
      activeAttemptStatus={activeAttemptStatus}
      onSelect={openWork}
      onOpenOverview={openPlansOverview}
      loading={projectCards.isPending}
    />
  ) : (
    workSidebar
  );

  return (
    <main className="flex flex-1 h-full min-h-0 w-full flex-col bg-canvas">
      <div className="flex flex-1 h-full min-h-0 w-full overflow-hidden">
        {/* 侧边栏：在会话切换或加载过程中始终保持挂载，绝不被遮挡或卸载 */}
        <div
          className={`${listVisible ? "hidden lg:block" : "hidden"} h-full min-h-0 w-[260px] xl:w-[280px] shrink-0 border-r border-line`}
        >
          {contextSidebar}
        </div>

        {/* 右侧会话主内容区：按 cardID 挂载，未加载完成时仅右侧展示骨架屏 */}
        <CardPageContent
          key={cardID}
          cardID={cardID}
          projectID={actualProjectID}
          isDiscussion={isDiscussion}
          isOngoing={isOngoing}
          isMobile={isMobile}
          projectCards={projectCards.data || []}
          onOpenSidebar={() => setContextSidebarOpen(true)}
          onAttemptStatusChange={setActiveAttemptStatus}
        />
      </div>

      {/* 移动端侧边栏抽屉：同样在切换会话时不被硬拔掉 */}
      {isMobile && contextSidebar && (
        <Sheet
          open={contextSidebarOpen}
          onOpenChange={setContextSidebarOpen}
          title={
            isDiscussion
              ? t("讨论列表")
              : isOngoing
                ? t("定时列表")
                : t("任务列表")
          }
          side="left"
          padded={false}
          showCloseButton={false}
          className="bg-canvas"
        >
          <div
            className="flex h-full min-h-0 flex-col"
            onClick={(e) => {
              if ((e.target as HTMLElement).closest("a")) {
                setContextSidebarOpen(false);
              }
            }}
          >
            {contextSidebar}
          </div>
        </Sheet>
      )}
    </main>
  );
}

function CardPageContent({
  cardID,
  projectID,
  isDiscussion,
  isOngoing,
  isMobile,
  projectCards,
  onOpenSidebar,
  onAttemptStatusChange,
}: {
  cardID: string;
  projectID: string;
  isDiscussion: boolean;
  isOngoing: boolean;
  isMobile: boolean;
  projectCards: Card[];
  onOpenSidebar: () => void;
  onAttemptStatusChange: (status?: string) => void;
}) {
  const { target } = useDeviceSelection();
  const { t } = useTranslation();
  const navigate = useNavigate();
  const location = useLocation();
  const navState = (location.state as NavigationState | null) || null;
  const [pendingInitialTurn, setPendingInitialTurn] = useState<string | null>(
    navState?.initialMessage?.trim() || null,
  );
  const { projectID: activeProjectID, setProjectID } = useProject();

  const detail = useQuery({
    queryKey: keys.card(cardID),
    queryFn: () => api.card(cardID),
    enabled: Boolean(cardID),
    // 切回卡片时缓存里的 running 只是离开前的快照，先刷新再决定是否显示执行中占位。
    refetchOnMount: "always",
  });
  const cardWatchers = useQuery({
    queryKey: keys.cardWatchers(cardID),
    queryFn: () => api.cardWatchers(cardID, false),
    enabled: Boolean(cardID),
    staleTime: 10_000,
  });
  const armedWatcherCount = useMemo(
    () => (cardWatchers.data || []).filter((w) => w.status === "armed").length,
    [cardWatchers.data],
  );
  const cardToolWhitelists = useQuery({
    queryKey: keys.cardToolWhitelists(cardID),
    queryFn: () => api.cardToolWhitelists(cardID),
    enabled: Boolean(cardID),
    staleTime: 10_000,
  });
  const toolWhitelistCount = cardToolWhitelists.data?.length || 0;
  const card = detail.data?.card;
  const actualProjectID = card?.project_id || projectID;
  const stream = useCardStream(cardID, actualProjectID);
  const agentStatus = useAgentStatus();
  const toggleBuiltInAgent = useCardBuiltInAgentToggle(card);
  const globalBuiltInDisabled =
    agentStatus.data?.builtin_agent_enabled === false;
  const cardBuiltInEnabled = card?.builtin_agent_enabled !== false;

  useEffect(() => {
    if (card?.project_id && card.project_id !== activeProjectID) {
      setProjectID(card.project_id);
    }
  }, [card?.project_id, activeProjectID, setProjectID]);

  const activeAttemptStatus = stream.live
    ? stream.live.finished || stream.live.replied
      ? "completed"
      : "running"
    : detail.data?.current_attempt?.status;

  useEffect(() => {
    onAttemptStatusChange(activeAttemptStatus);
  }, [activeAttemptStatus, onAttemptStatusChange]);

  const blocked = Boolean(
    isDiscussion && card?.discussion_state === "archived",
  );
  const current = detail.data?.current_attempt;
  const hasCurrent =
    Boolean(current) &&
    ["queued", "running"].includes(current?.status || "");

  const [infoOpen, setInfoOpen] = useState(false);
  const [comment, setComment] = useState("");
  const composerImages = useComposerImages({ cardID, disabled: blocked });
  const [replyTo, setReplyTo] = useState<QuotedMessage | null>(null);
  const [selectionQuote, setSelectionQuote] = useState<QuotedMessage | null>(
    null,
  );
  const composerInputRef = useRef<HTMLTextAreaElement>(null);
  const [cancelingTurnID, setCancelingTurnID] = useState("");
  const [steeringTurnID, setSteeringTurnID] = useState("");
  const [retryingAttemptID, setRetryingAttemptID] = useState("");
  const [regeneratingEventID, setRegeneratingEventID] = useState("");
  const [traceAttemptID, setTraceAttemptID] = useState("");
  const composerDockRef = useRef<HTMLDivElement>(null);
  const [composerDockHeight, setComposerDockHeight] = useState(96);
  const [quickSwitcherOpen, setQuickSwitcherOpen] = useState(false);

  const applyQuoteToComposer = useCallback((quote: QuotedMessage) => {
    setReplyTo(quote);
    setSelectionQuote(null);
    window.getSelection()?.removeAllRanges();
    window.requestAnimationFrame(() => {
      composerInputRef.current?.focus();
    });
  }, []);

  // 手机端聊天框区域上滑手势：快速呼出卡片切换面板
  useSwipeUpGesture({
    targetRef: composerDockRef,
    onSwipeUp: () => setQuickSwitcherOpen(true),
    enabled: isMobile,
  });

  // 手机端滑动手势：右滑呼出左侧导航/卡片抽屉，左滑呼出右侧任务详情
  const handleSwipeRight = useCallback(() => {
    if (!isMobile) return;
    if (infoOpen) {
      setInfoOpen(false);
    } else {
      onOpenSidebar();
    }
  }, [infoOpen, isMobile, onOpenSidebar]);

  const handleSwipeLeft = useCallback(() => {
    if (!isMobile) return;
    setInfoOpen(true);
  }, [isMobile]);

  const containerRef = useSwipeGesture<HTMLElement>({
    onSwipeRight: handleSwipeRight,
    onSwipeLeft: handleSwipeLeft,
    threshold: 45,
    horizontalRatio: 1.2,
  });

  useEffect(() => {
    const el = composerDockRef.current;
    if (!el) return;
    const measure = () => {
      const next = Math.ceil(el.getBoundingClientRect().height);
      if (next > 0) {
        setComposerDockHeight((prev) => (prev !== next ? next : prev));
      }
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [
    card?.id,
    card?.todo_state,
    blocked,
    replyTo?.id,
    selectionQuote?.id,
    detail.data?.pending_turns?.length,
  ]);

  const [olderEvents, setOlderEvents] = useState<TimelineEvent[]>([]);
  const [olderAttempts, setOlderAttempts] = useState<Attempt[]>([]);
  const [hasMoreBefore, setHasMoreBefore] = useState(false);
  const [loadingMoreBefore, setLoadingMoreBefore] = useState(false);
  const loadingMoreBeforeRef = useRef(false);
  const hasMoreBeforeRef = useRef(false);
  const olderEventsRef = useRef<TimelineEvent[]>([]);
  useEffect(() => {
    hasMoreBeforeRef.current = hasMoreBefore;
    olderEventsRef.current = olderEvents;
  }, [hasMoreBefore, olderEvents]);

  // 当切换卡片时重置向前分页状态
  useEffect(() => {
    setOlderEvents([]);
    setOlderAttempts([]);
    setHasMoreBefore(false);
    setLoadingMoreBefore(false);
    loadingMoreBeforeRef.current = false;
    hasMoreBeforeRef.current = false;
    olderEventsRef.current = [];
    setSelectionQuote(null);
  }, [cardID]);

  // 当卡片详情更新时，若尚未加载过更早历史批次，则同步后端基于真实数据量判断的 has_more_before 分页标识
  useEffect(() => {
    if (detail.data && olderEvents.length === 0) {
      const nextHasMore = Boolean(detail.data.has_more_before);
      setHasMoreBefore(nextHasMore);
      hasMoreBeforeRef.current = nextHasMore;
    }
  }, [detail.data, olderEvents.length]);

  const loadMoreBefore = async (): Promise<boolean> => {
    if (!cardID || loadingMoreBeforeRef.current || !hasMoreBeforeRef.current) {
      return false;
    }
    const allCurrentEvents = [
      ...olderEventsRef.current,
      ...(detail.data?.timeline || []),
    ];
    const minSeq = allCurrentEvents.reduce(
      (min, ev) => (ev.sequence && ev.sequence < min ? ev.sequence : min),
      allCurrentEvents[0]?.sequence || 0,
    );
    if (!minSeq || minSeq <= 1) {
      hasMoreBeforeRef.current = false;
      setHasMoreBefore(false);
      return false;
    }
    loadingMoreBeforeRef.current = true;
    setLoadingMoreBefore(true);
    try {
      const res = await api.cardTimelineBefore(cardID, minSeq, 50);
      const loadedEvents = res.timeline || [];
      if (loadedEvents.length > 0) {
        const nextOlder = [...loadedEvents, ...olderEventsRef.current];
        olderEventsRef.current = nextOlder;
        setOlderEvents(nextOlder);
      }
      setOlderAttempts((prev) => [...(res.attempt_history || []), ...prev]);
      hasMoreBeforeRef.current = res.has_more_before;
      setHasMoreBefore(res.has_more_before);
      return loadedEvents.length > 0;
    } catch (err) {
      console.error("Failed to load older timeline events", err);
      return false;
    } finally {
      loadingMoreBeforeRef.current = false;
      setLoadingMoreBefore(false);
    }
  };

  const combinedAttempts = useMemo(() => {
    const attempts = new Map(olderAttempts.map((attempt) => [attempt.id, attempt]));
    for (const attempt of detail.data?.attempt_history || []) attempts.set(attempt.id, attempt);
    if (detail.data?.current_attempt) attempts.delete(detail.data.current_attempt.id);
    return [...attempts.values()];
  }, [olderAttempts, detail.data?.attempt_history, detail.data?.current_attempt]);

  const combinedTimeline = useMemo(() => {
    const rawTimeline = detail.data?.timeline || [];
    if (!olderEvents.length) return rawTimeline;
    const seen = new Set<string>();
    const res: TimelineEvent[] = [];
    for (const ev of [...olderEvents, ...rawTimeline]) {
      const key = `${ev.type}-${ev.id || ev.sequence}`;
      if (!seen.has(key)) {
        seen.add(key);
        res.push(ev);
      }
    }
    return res;
  }, [olderEvents, detail.data?.timeline]);

  useEffect(() => {
    if (actualProjectID && actualProjectID !== activeProjectID) {
      setProjectID(actualProjectID);
    }
  }, [activeProjectID, actualProjectID, setProjectID]);

  useEffect(() => {
    if (!card) return;
    const path =
      (card.kind === "discussion"
        ? "/chat/"
        : card.kind === "ongoing"
          ? "/plans/"
          : "/cards/") +
      card.project_id +
      "/" +
      card.id;
    if (location.pathname !== path)
      navigate(path, { replace: true, state: location.state });
  }, [card, navigate, location.pathname, location.state]);

  // 切换到新卡片时，清理其他卡片遗留的手动未读自动已读抑制标记
  useEffect(() => {
    activeCardAutoReadSuppression.clearAllExcept(cardID);
  }, [cardID]);

  const cachedProjectCard = useMemo(
    () => projectCards.find((item) => item.id === cardID) || null,
    [projectCards, cardID],
  );

  // 进入卡片时先捕获未读水位线快照再自动标已读，停留期间保持分隔符可见；
  // 主动发消息或切走重进后再自然清除。
  const {
    unreadDividerAfterSequence,
    clearUnreadDivider,
    handleNearBottomChange,
    markCurrentCardRead,
  } = useUnreadDividerSession({
    cardID,
    projectID: actualProjectID,
    detailCard: card,
    cachedCard: cachedProjectCard,
    timeline: combinedTimeline,
    active: Boolean(cardID),
    detailFetching: detail.isFetching,
    detailReady: Boolean(detail.data?.card),
  });

  const sync = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: keys.card(cardID) }),
      actualProjectID
        ? queryClient.invalidateQueries({
            queryKey: keys.cards(actualProjectID),
          })
        : Promise.resolve(),
    ]);
  };

  const send = useMutation({
    mutationFn: async () => {
      const text = comment.trim();
      const attachments = composerImages.readyAttachments;
      const quote: CommentQuote | null = replyTo
        ? {
            event_id: replyTo.id,
            sender: replyTo.sender,
            text: replyTo.text,
          }
        : null;
      const deviceTarget = target;
      const result = await api.send(
        cardID,
        text,
        "enqueue",
        undefined,
        deviceTarget,
        card?.preferred_model_route_id || undefined,
        attachments.map((att) => att.id),
        quote,
      );
      return { ...result, content: text, attachments, quote, deviceTarget };
    },
    onSuccess: (result) => {
      activeCardAutoReadSuppression.clearSuppressed(cardID);
      clearUnreadDivider();
      if (card?.project_id) {
        markCurrentCardRead(cardID, card.project_id);
      }
      setComment("");
      setReplyTo(null);
      setSelectionQuote(null);
      composerImages.clear();
      const me = queryClient.getQueryData<Identity>(keys.me);
      applyOptimisticSentTurn(queryClient, cardID, {
        eventID: result.event_id,
        turnID: result.turn_id,
        content: result.content,
        attachments: result.attachments,
        quote: result.quote,
        actorName: me?.display_name,
        deviceTarget: result.deviceTarget,
      });
      void sync();
    },
    onError: (error) =>
      toast.error(error instanceof Error ? error.message : t("发送失败")),
  });

  // 选择气泡的作答直接复用 Human /reply：服务端按 attempt_id + message_id 校验选项值并创建继承当前 Session 的新 Turn。
  // 这里只提交选项 value，不做本地文本拼装，也不乐观插入气泡，避免与落库后的人类消息内容不一致。
  const chooseOption = useMutation({
    mutationFn: (choice: ChoiceSelection) =>
      api.reply(cardID, choice.value, choice.attemptID, choice.messageID),
    onSuccess: () => void sync(),
    onError: (error) =>
      toast.error(error instanceof Error ? error.message : t("选择失败")),
  });

  const cancelAttempt = useMutation({
    mutationFn: () => api.cancelAttempt(cardID, current!.id),
    onSuccess: () => {
      queryClient.setQueryData<CardDetail>(keys.card(cardID), (old) =>
        old && old.card ? { ...old, current_attempt: null } : old,
      );
      void sync();
    },
    onError: (error) =>
      toast.error(error instanceof Error ? error.message : t("取消失败")),
  });

  const cancelTurn = useMutation({
    mutationFn: (turnID: string) => api.cancelTurn(cardID, turnID),
    onMutate: (turnID) => setCancelingTurnID(turnID),
    onSuccess: (_, turnID) => {
      queryClient.setQueryData<CardDetail>(keys.card(cardID), (old) => {
        if (!old || !old.card) return old;
        const removed = old.pending_turns.find((item) => item.id === turnID);
        return {
          ...old,
          pending_turns: old.pending_turns.filter((item) => item.id !== turnID),
          timeline: removed?.source_event_id
            ? old.timeline.filter((ev) => ev.id !== removed.source_event_id)
            : old.timeline,
        };
      });
      void sync();
    },
    onError: (error) =>
      toast.error(error instanceof Error ? error.message : t("取消排队失败")),
    onSettled: () => setCancelingTurnID(""),
  });

  const steerTurn = useMutation({
    mutationFn: (turnID: string) => api.steerTurn(cardID, turnID),
    onMutate: (turnID) => setSteeringTurnID(turnID),
    onSuccess: (_, turnID) => {
      queryClient.setQueryData<CardDetail>(keys.card(cardID), (old) => {
        if (!old || !old.card) return old;
        const steered = old.pending_turns.find((item) => item.id === turnID);
        return {
          ...old,
          pending_turns: old.pending_turns.filter((item) => item.id !== turnID),
          current_attempt:
            old.current_attempt && steered
              ? {
                  ...old.current_attempt,
                  turn_id: steered.id,
                  source_event_id:
                    steered.source_event_id ||
                    old.current_attempt.source_event_id,
                }
              : old.current_attempt,
        };
      });
      void sync();
    },
    onError: (error) =>
      toast.error(error instanceof Error ? error.message : t("引导失败")),
    onSettled: () => setSteeringTurnID(""),
  });

  const retryAttempt = useMutation({
    mutationFn: ({
      attemptID,
      preferredModelRouteID,
    }: {
      attemptID: string;
      preferredModelRouteID?: string | null;
    }) => api.retryAttempt(cardID, attemptID, preferredModelRouteID),
    onMutate: ({ attemptID }) => setRetryingAttemptID(attemptID),
    onSuccess: () => {
      void sync();
    },
    onError: (error) =>
      toast.error(error instanceof Error ? error.message : t("重试失败")),
    onSettled: () => setRetryingAttemptID(""),
  });

  const regenerateMessage = useMutation({
    mutationFn: ({
      eventID,
      preferredModelRouteID,
    }: {
      eventID: string;
      preferredModelRouteID: string | null;
    }) => api.regenerateMessage(cardID, eventID, preferredModelRouteID),
    onMutate: ({ eventID }) => setRegeneratingEventID(eventID),
    onSuccess: () => {
      setOlderEvents([]);
      setOlderAttempts([]);
      void sync();
    },
    onSettled: () => setRegeneratingEventID(""),
  });

  const approveReview = useMutation({
    mutationFn: () => api.moveTodo(cardID, "done"),
    onMutate: async () => {
      await Promise.all([
        queryClient.cancelQueries({ queryKey: keys.card(cardID) }),
        card?.project_id
          ? queryClient.cancelQueries({ queryKey: keys.cards(card.project_id) })
          : Promise.resolve(),
      ]);
      const prevDetail = queryClient.getQueryData<CardDetail>(
        keys.card(cardID),
      );
      const prevCards = card?.project_id
        ? queryClient.getQueryData<Card[]>(keys.cards(card.project_id))
        : undefined;

      patchCachedCard(queryClient, cardID, card?.project_id, {
        todo_state: "done",
        updated_at: new Date().toISOString(),
      });
      return { prevDetail, prevCards };
    },
    onError: (error, _variables, context) => {
      if (context?.prevDetail) {
        queryClient.setQueryData(keys.card(cardID), context.prevDetail);
      }
      if (context?.prevCards && card?.project_id) {
        queryClient.setQueryData(keys.cards(card.project_id), context.prevCards);
      }
      toast.error(error instanceof Error ? error.message : t("状态更新失败"));
    },
    onSuccess: (updatedCard) => {
      if (updatedCard) {
        patchCachedCard(queryClient, cardID, card?.project_id, updatedCard);
      }
      void sync();
      toast.success(t("已通过验收"));
    },
  });

  const acknowledgeCheckin = useMutation({
    mutationFn: () => api.acknowledgeCheckin(cardID),
    onSuccess: () => {
      queryClient.setQueryData<CardDetail>(keys.card(cardID), (old) =>
        old && old.card
          ? {
              ...old,
              health: "acknowledged",
              card: { ...old.card, health: "acknowledged" },
            }
          : old,
      );
      patchCachedCard(queryClient, cardID, card?.project_id, {
        health: "acknowledged",
      });
      void sync();
      toast.success(t("已标记为已确认"));
    },
    onError: (error) =>
      toast.error(error instanceof Error ? error.message : t("状态更新失败")),
  });

  const startCard = useMutation({
    mutationFn: () =>
      api.startCard(cardID, {
        idempotencyKey: `start-card:${cardID}`,
        device_target: target,
        preferred_model_route_id: card?.preferred_model_route_id ?? null,
      }),
    onSuccess: () => {
      void sync();
      toast.success(t("已开始执行"));
    },
    onError: (error) =>
      toast.error(error instanceof Error ? error.message : t("启动失败")),
  });

  const canStartCard = Boolean(
    card &&
      ((card.kind === "todo" && card.todo_state === "todo") ||
        (card.kind === "ongoing" && card.ongoing_state === "active")) &&
      !combinedTimeline.length &&
      !combinedAttempts.length &&
      !detail.data?.current_attempt &&
      !detail.data?.pending_turns.length &&
      !stream.live &&
      !pendingInitialTurn,
  );

  function submit() {
    const hasContent =
      Boolean(comment.trim()) || composerImages.readyAttachments.length > 0;
    if (!hasContent || blocked || send.isPending || composerImages.uploading) {
      return;
    }
    send.mutate();
  }

  // 当由首页新建讨论快速跳转进入时，承接并在后台自动发送首条消息
  useEffect(() => {
    if (!cardID || !pendingInitialTurn) return;
    const messageToSend = pendingInitialTurn;
    const initialKey = navState?.initialIdempotencyKey;
    const initialDevice = navState?.initialDeviceTarget ?? target;

    // 避免重复触发，清理路由 state
    navigate(location.pathname, { replace: true, state: {} });

    api
      .send(cardID, messageToSend, "enqueue", initialKey, initialDevice)
      .then(async () => {
        setPendingInitialTurn(null);
        await sync();
      })
      .catch((error) => {
        setPendingInitialTurn(null);
        // 发送失败时将消息填入输入框，方便用户重试
        setComment(messageToSend);
        toast.error(
          error instanceof Error
            ? error.message
            : t("首条消息发送失败，已保留在输入框"),
        );
      });
    // 仅挂载时根据 initialMessage 触发一次
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [cardID]);

  // 首次加载或会话 401 正在切回登录页时展示骨架屏；
  // 若已有卡片缓存数据（如 SSE 重连或切回前台触发的后台静默刷新），偶发报错不卸载当前会话界面。
  if (
    detail.isPending ||
    (!detail.data &&
      detail.error &&
      typeof detail.error === "object" &&
      "status" in detail.error &&
      detail.error.status === 401)
  ) {
    return (
      <section
        ref={containerRef}
        className="relative flex flex-1 min-h-0 min-w-0 flex-col overflow-hidden bg-canvas"
      >
        <ConversationSkeleton
          isDiscussion={isDiscussion}
          onOpenSidebar={onOpenSidebar}
        />
      </section>
    );
  }

  if (!detail.data || !card) {
    return (
      <section
        ref={containerRef}
        className="relative flex flex-1 min-h-0 min-w-0 flex-col overflow-hidden bg-canvas"
      >
        <div className="mx-auto w-full max-w-xl p-5 pt-12">
          <ErrorView
            error={detail.error}
            onRetry={() => void detail.refetch()}
          />
        </div>
      </section>
    );
  }

  const liveTask = stream.live?.task;
  const liveTaskTotal = liveTask?.step_count || liveTask?.steps?.length || 0;
  const liveTaskCompleted = Math.min(
    liveTask?.completed_step_count || 0,
    liveTaskTotal || liveTask?.completed_step_count || 0,
  );
  const activeClaim =
    activeAttemptStatus === "completed" ? null : getCardClaim(card);
  const headerTitle = activeClaim
    ? `${card.title || t("任务详情")} · ${formatClaimSummary(activeClaim, t)}`
    : card.title || t("任务详情");
  const titleStatusDotClass =
    card.kind === "todo"
      ? card.todo_state === "working"
        ? "bg-sky-500"
        : card.todo_state === "review"
          ? "bg-amber-500"
          : card.todo_state === "done"
            ? "bg-emerald-500"
            : "bg-slate-400"
      : card.kind === "ongoing"
        ? card.ongoing_state === "active"
          ? "bg-emerald-500"
          : card.ongoing_state === "paused"
            ? "bg-amber-500"
            : "bg-slate-400"
        : null;

  return (
    <>
    <section
      ref={containerRef}
      className="relative flex flex-1 min-h-0 min-w-0 flex-col overflow-hidden bg-canvas"
    >
          {/* 手机端悬浮顶部栏：统一极简对称 左 [侧栏] | 中 [● 标题 ⓘ] | 右 [快速切换] */}
          <div
            data-mobile-top-surface
            className="absolute top-0 inset-x-0 z-20 flex items-center justify-between gap-2 px-3 pt-[calc(env(safe-area-inset-top,0px)+0.75rem)] pb-4 sm:px-4 md:hidden pointer-events-none bg-gradient-to-b from-canvas/95 via-canvas/75 to-transparent"
          >
            <div className="flex shrink-0 items-center gap-1.5 pointer-events-auto">
              <button
                type="button"
                title={
                  isDiscussion
                    ? t("打开讨论列表")
                    : isOngoing
                      ? t("打开定时列表")
                      : t("打开任务列表")
                }
                aria-label={
                  isDiscussion
                    ? t("打开讨论列表")
                    : isOngoing
                      ? t("打开定时列表")
                      : t("打开任务列表")
                }
                onClick={onOpenSidebar}
                className="inline-flex size-8 shrink-0 items-center justify-center rounded-lg border border-line bg-surface text-muted-foreground shadow-xs transition hover:bg-muted hover:text-foreground"
              >
                <PanelLeft className="size-4" />
              </button>
            </div>

            <button
              type="button"
              aria-expanded={infoOpen}
              aria-label={t("任务详情")}
              onClick={() => setInfoOpen((prev) => !prev)}
              title={headerTitle}
              className={`pointer-events-auto inline-flex h-8 min-w-0 max-w-[64vw] items-center gap-1.5 rounded-lg border px-2.5 text-xs shadow-xs transition ${
                infoOpen
                  ? "border-primary/40 bg-primary/10 text-primary font-semibold"
                  : "border-line bg-surface text-foreground hover:bg-muted"
              }`}
            >
              {activeClaim ? (
                <CardStatusDot
                  status="answering"
                  claim={card}
                  className="size-2"
                />
              ) : titleStatusDotClass ? (
                <span
                  aria-hidden="true"
                  className={`size-1.5 shrink-0 rounded-full ${titleStatusDotClass}`}
                />
              ) : null}
              <span className="truncate font-medium">
                {card.title ||
                  (isDiscussion
                    ? t("未命名讨论")
                    : isOngoing
                      ? t("未命名定时任务")
                      : t("未命名卡片"))}
              </span>
              {card.notifications_muted && (
                <BellOff
                  aria-label={t("通知已静音")}
                  className="size-3 shrink-0 text-muted-foreground/75"
                />
              )}
              {card.builtin_agent_enabled === false && (
                <BotOff
                  aria-label={t("仅外部认领")}
                  className="size-3 shrink-0 text-amber-600 dark:text-amber-400"
                />
              )}
              {liveTaskTotal > 0 && (
                <span className="shrink-0 tabular-nums text-[11px] opacity-80">
                  {liveTaskCompleted}/{liveTaskTotal}
                </span>
              )}
              {armedWatcherCount > 0 && (
                <span
                  aria-label={t("有 {{count}} 个挂起等待项", {
                    count: armedWatcherCount,
                  })}
                  className="inline-flex shrink-0 items-center gap-0.5 rounded-full bg-amber-500/15 px-1.5 py-0.5 text-[10px] font-medium text-amber-700 dark:text-amber-300"
                >
                  <Radar className="size-2.5" />
                  <span className="tabular-nums">{armedWatcherCount}</span>
                </span>
              )}
              {toolWhitelistCount > 0 && (
                <span
                  data-testid="mobile-header-whitelist-badge"
                  aria-label={t("本卡片已临时放行 {{count}} 项工具白名单", {
                    count: toolWhitelistCount,
                  })}
                  className="inline-flex shrink-0 items-center gap-0.5 rounded-full bg-emerald-500/15 px-1.5 py-0.5 text-[10px] font-medium text-emerald-700 dark:text-emerald-300"
                >
                  <ShieldCheck className="size-2.5" />
                  <span className="tabular-nums">{toolWhitelistCount}</span>
                </span>
              )}
            </button>

            <div className="relative flex shrink-0 items-center gap-1.5 pointer-events-auto">
              <QuickCardSwitcherTrigger
                projectID={card.project_id}
                activeCardID={cardID}
                activeAttemptStatus={activeAttemptStatus}
                onClick={() => setQuickSwitcherOpen(true)}
              />
            </div>
          </div>

          {/* 平板/桌面端：操作按钮悬浮在右上角 */}
          <div className="hidden md:flex absolute top-3 right-3 z-20 max-w-[calc(100vw-1.5rem)] flex-col items-end gap-2 sm:right-4">
            <div className="flex items-center gap-1.5">
              {/* 卡片级内置 Cycle Agent 快捷开关：全局关闭时置灰禁用并展示原因，不覆盖单卡偏好 */}
              <div
                data-testid="card-header-builtin-agent-control"
                title={
                  globalBuiltInDisabled
                    ? t("工作区或服务端已关闭内置 Cycle Agent")
                    : cardBuiltInEnabled
                      ? t("本卡片已开启内置 Cycle Agent，点击可关闭以留给外部 MCP 客户端")
                      : t("本卡片已关闭内置 Cycle Agent，新消息将留给外部 MCP 客户端认领")
                }
                className={`inline-flex h-8 shrink-0 items-center gap-1.5 rounded-lg border px-2 text-xs shadow-xs transition ${
                  globalBuiltInDisabled
                    ? "border-line bg-muted/70 text-muted-foreground"
                    : !cardBuiltInEnabled
                      ? "border-amber-500/35 bg-amber-500/10 text-amber-800 dark:text-amber-200"
                      : "border-line bg-surface text-muted-foreground"
                }`}
              >
                {globalBuiltInDisabled ? (
                  <BotOff className="size-3.5 shrink-0 text-muted-foreground" />
                ) : cardBuiltInEnabled ? (
                  <Bot className="size-3.5 shrink-0 text-primary" />
                ) : (
                  <BotOff className="size-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
                )}
                <span className="hidden xl:inline font-medium">
                  {t("内置 Agent")}
                </span>
                <button
                  type="button"
                  role="switch"
                  data-testid="card-header-builtin-agent-switch"
                  aria-checked={cardBuiltInEnabled}
                  aria-label={t("内置 Cycle Agent")}
                  disabled={globalBuiltInDisabled || toggleBuiltInAgent.isPending}
                  onClick={() =>
                    toggleBuiltInAgent.mutate({
                      id: card.id,
                      enabled: !cardBuiltInEnabled,
                      projectID: card.project_id,
                    })
                  }
                  className={`relative inline-flex h-4.5 w-8 shrink-0 items-center rounded-full border transition-colors focus:outline-none focus:ring-2 focus:ring-ring ${
                    globalBuiltInDisabled
                      ? "cursor-not-allowed opacity-50"
                      : "cursor-pointer disabled:opacity-50"
                  } ${
                    cardBuiltInEnabled
                      ? globalBuiltInDisabled
                        ? "border-line bg-muted-foreground/40"
                        : "border-primary/80 bg-primary"
                      : "border-line bg-muted"
                  }`}
                >
                  <span
                    className={`pointer-events-none inline-block size-3 rounded-full bg-white shadow-xs transition-transform ${
                      cardBuiltInEnabled ? "translate-x-4" : "translate-x-0.5"
                    }`}
                  />
                </button>
              </div>
              <button
                type="button"
                aria-expanded={infoOpen}
                aria-label={t("任务详情")}
                title={t("任务详情")}
                onClick={() => setInfoOpen((prev) => !prev)}
                className={`inline-flex h-8 shrink-0 items-center justify-center gap-1.5 rounded-lg border text-xs leading-none shadow-xs transition ${
                  liveTaskTotal > 0 ||
                  armedWatcherCount > 0 ||
                  toolWhitelistCount > 0
                    ? "px-2.5"
                    : "w-8 sm:w-auto sm:px-2.5"
                } ${
                  infoOpen
                    ? "border-primary/40 bg-primary/10 text-primary font-medium"
                    : "border-line bg-surface text-muted-foreground hover:bg-muted hover:text-foreground"
                }`}
              >
                <Info className="size-4 sm:size-3.5" />
                <span className="hidden sm:inline">{t("任务详情")}</span>
                {liveTaskTotal > 0 && (
                  <span className="tabular-nums text-[11px] opacity-80">
                    {liveTaskCompleted}/{liveTaskTotal}
                  </span>
                )}
                {armedWatcherCount > 0 && (
                  <span
                    aria-label={t("有 {{count}} 个挂起等待项", {
                      count: armedWatcherCount,
                    })}
                    className="inline-flex items-center gap-0.5 rounded-full bg-amber-500/15 px-1.5 py-0.5 text-[10px] font-medium text-amber-700 dark:text-amber-300"
                  >
                    <Radar className="size-2.5" />
                    <span className="tabular-nums">{armedWatcherCount}</span>
                  </span>
                )}
                {toolWhitelistCount > 0 && (
                  <span
                    data-testid="desktop-header-whitelist-badge"
                    aria-label={t("本卡片已临时放行 {{count}} 项工具白名单", {
                      count: toolWhitelistCount,
                    })}
                    className="inline-flex items-center gap-0.5 rounded-full bg-emerald-500/15 px-1.5 py-0.5 text-[10px] font-medium text-emerald-700 dark:text-emerald-300"
                  >
                    <ShieldCheck className="size-2.5" />
                    <span className="tabular-nums">{toolWhitelistCount}</span>
                  </span>
                )}
              </button>
              <DeviceMenu className="hidden md:inline-flex" />
              {!isDiscussion && <CardStatusSwitch card={card} />}
            </div>
          </div>

          {/* 全局卡片快速切换弹窗（单例挂载，避免多端 CSS 响应式断点导致 Portal 重复渲染与动画打架） */}
          <QuickCardSwitcherModal
            projectID={card.project_id}
            activeCardID={card.id}
            activeAttemptStatus={current?.status}
            open={quickSwitcherOpen}
            onOpenChange={setQuickSwitcherOpen}
          />

          {/* 移动/平板端窄屏：展开任务详情抽屉（使用 Sheet，支持右滑收起与遮罩关闭）。
              注意：Radix UI 的 SheetContent 基于 Dialog.Portal 直接挂载到 document.body 根节点，
              纯 CSS 类名 lg:hidden 无法阻止 Portal 渲染，必须在 React 逻辑层由 isMobile 控制挂载，
              避免桌面端（>=1024px）展开详情时同时出现桌面嵌入卡片与全屏抽屉两个任务详情浮层。 */}
          {isMobile && (
            <div className="lg:hidden">
              <Sheet
                open={infoOpen}
                onOpenChange={setInfoOpen}
                side="right"
                title={
                  isDiscussion
                    ? t("讨论详情")
                    : isOngoing
                      ? t("定时详情")
                      : t("任务详情")
                }
              >
                <CardHeaderInfoCard
                  card={card}
                  detail={detail.data}
                  projectCards={projectCards}
                  task={stream.live?.task}
                  variant="sheet"
                  onSync={sync}
                />
              </Sheet>
            </div>
          )}

          {/* 平板/桌面端：左上角悬浮当前卡片标题胶囊与侧栏切换 */}
          <div className="hidden md:flex absolute top-3 left-3 z-20 max-w-[42%] items-center gap-1.5 sm:left-4">
            <button
              type="button"
              title={
                isDiscussion
                  ? t("打开讨论列表")
                  : isOngoing
                    ? t("打开定时列表")
                    : t("打开任务列表")
              }
              aria-label={
                isDiscussion
                  ? t("打开讨论列表")
                  : isOngoing
                    ? t("打开定时列表")
                    : t("打开任务列表")
              }
              onClick={onOpenSidebar}
              className="inline-flex size-8 shrink-0 items-center justify-center rounded-lg border border-line bg-surface text-muted-foreground shadow-xs transition hover:bg-muted hover:text-foreground lg:hidden"
            >
              <PanelLeft className="size-4" />
            </button>
            <button
              type="button"
              onClick={() => setInfoOpen((prev) => !prev)}
              title={headerTitle}
              className="inline-flex h-8 min-w-0 items-center gap-1.5 rounded-lg border border-line/80 bg-surface/90 px-3 text-xs font-medium text-foreground shadow-xs backdrop-blur-xs transition hover:bg-muted"
            >
              {activeClaim ? (
                <CardStatusDot
                  status="answering"
                  claim={card}
                  className="size-2"
                />
              ) : titleStatusDotClass ? (
                <span
                  aria-hidden="true"
                  className={`size-1.5 shrink-0 rounded-full ${titleStatusDotClass}`}
                />
              ) : null}
              <span className="truncate">
                {card.title ||
                  (isDiscussion
                    ? t("未命名讨论")
                    : isOngoing
                      ? t("未命名定时任务")
                      : t("未命名卡片"))}
              </span>
              {card.notifications_muted && (
                <BellOff
                  aria-label={t("通知已静音")}
                  className="size-3 shrink-0 text-muted-foreground/75"
                />
              )}
            </button>
            {card.builtin_agent_enabled === false && (
              <span
                data-testid="card-header-external-badge"
                title={t("已关闭内置 Cycle Agent，新消息留给外部 MCP 客户端认领")}
                className="inline-flex h-6 shrink-0 items-center gap-1 rounded-full border border-amber-500/30 bg-amber-500/10 px-2 text-[11px] font-medium text-amber-700 shadow-2xs dark:text-amber-300"
              >
                <BotOff className="size-3 shrink-0" />
                <span>{t("仅外部认领")}</span>
              </span>
            )}
            {isOngoing && (
              <OngoingHealthBadge
                health={detail.data.health ?? card.health}
                hideWhenUnknown
                size="xs"
                className="shrink-0 shadow-xs"
              />
            )}
          </div>

          <div className="flex flex-1 min-h-0 min-w-0">
            <div className="relative flex flex-1 min-h-0 min-w-0 flex-col">
              <ConversationView
                key={cardID}
                card={card}
                events={combinedTimeline}
                live={stream.live}
                cardKind={card.kind}
                pendingTurns={
                  pendingInitialTurn &&
                  !detail.data.pending_turns.some(
                    (turn) => turn.content === pendingInitialTurn,
                  )
                    ? [
                        {
                          id: "initial-temp",
                          sequence: 0,
                          source: "human",
                          dispatch_mode: "enqueue",
                          content: pendingInitialTurn,
                          created_at: new Date().toISOString(),
                        } as PendingTurn,
                        ...detail.data.pending_turns,
                      ]
                    : detail.data.pending_turns
                }
                currentAttempt={detail.data.current_attempt}
                attemptHistory={combinedAttempts}
                bottomInsetPx={composerDockHeight}
                hasMoreBefore={hasMoreBefore}
                loadingMoreBefore={loadingMoreBefore}
                onLoadMoreBefore={loadMoreBefore}
                unreadDividerAfterSequence={unreadDividerAfterSequence}
                onNearBottomChange={handleNearBottomChange}
                retryingAttemptID={retryingAttemptID}
                regeneratingEventID={regeneratingEventID}
                onRetryAttempt={(attemptID, preferredModelRouteID) =>
                  retryAttempt.mutate({ attemptID, preferredModelRouteID })
                }
                onRegenerateMessage={
                  !blocked && card.todo_state !== "done"
                    ? async (eventID, preferredModelRouteID) => {
                        await regenerateMessage.mutateAsync({
                          eventID,
                          preferredModelRouteID,
                        });
                      }
                    : undefined
                }
                onOpenTrace={(attemptID) => setTraceAttemptID(attemptID)}
                canApproveReview={
                  card.kind === "todo" && card.todo_state === "review"
                }
                approvingReview={approveReview.isPending}
                onApproveReview={() => approveReview.mutate()}
                canAcknowledgeCheckin={
                  card.kind === "ongoing" &&
                  ((detail.data.health ?? card.health) === "warning" ||
                    (detail.data.health ?? card.health) === "critical")
                }
                acknowledgingCheckin={acknowledgeCheckin.isPending}
                onAcknowledgeCheckin={() => acknowledgeCheckin.mutate()}
                canStartCard={canStartCard}
                startingCard={startCard.isPending}
                onStartCard={() => startCard.mutate()}
                onReply={applyQuoteToComposer}
                onChooseOption={(choice) => chooseOption.mutate(choice)}
                choosingMessageID={
                  chooseOption.isPending
                    ? chooseOption.variables?.messageID
                    : undefined
                }
                onSelectionQuoteChange={setSelectionQuote}
                onEditMessage={
                  !blocked && card.todo_state !== "done"
                    ? async (eventID, content) => {
                        await api.editComment(cardID, eventID, content);
                        setOlderEvents([]);
                        setOlderAttempts([]);
                        queryClient.setQueryData<CardDetail>(
                          keys.card(cardID),
                          (old) =>
                            old && old.card
                              ? {
                                  ...old,
                                  timeline: old.timeline.map((ev) =>
                                    ev.id === eventID
                                      ? { ...ev, content }
                                      : ev,
                                  ),
                                }
                              : old,
                        );
                        void sync();
                      }
                    : undefined
                }
              />

              <div
                data-composer-dock
                className="pointer-events-none absolute inset-x-0 bottom-0 z-30 flex flex-col justify-end bg-gradient-to-t from-canvas via-canvas/95 to-transparent pt-8"
              >
                <div
                  ref={composerDockRef}
                  data-no-swipe="true"
                  className="pointer-events-auto mx-auto w-full max-w-3xl px-2.5 pt-2 pb-[max(0.5rem,calc(env(safe-area-inset-bottom,0px)*0.6))] sm:px-6 sm:pb-3"
                >
                  {card.kind === "todo" && card.todo_state === "review" && (
                    <div className="mb-2 flex items-center justify-between gap-2 rounded-xl border border-amber-500/25 bg-surface/95 px-3 py-1.5 text-xs shadow-2xs backdrop-blur-xs">
                      <div className="flex min-w-0 items-center gap-2">
                        <span className="size-2 shrink-0 rounded-full bg-amber-500" />
                        <span className="truncate font-medium text-foreground/90">
                          {t("任务待验收")}
                        </span>
                      </div>
                      <div className="flex shrink-0 items-center gap-1.5">
                        <CardStatusSwitch
                          card={card}
                          className="h-7 px-2 text-[11px]"
                        />
                        <button
                          type="button"
                          disabled={approveReview.isPending}
                          onClick={() => approveReview.mutate()}
                          className="inline-flex h-7 shrink-0 cursor-pointer items-center gap-1 rounded-lg bg-emerald-600 px-2.5 text-xs font-medium text-white shadow-2xs transition hover:bg-emerald-500 active:scale-95 disabled:opacity-50"
                        >
                          <Check className="size-3.5" />
                          <span>{t("通过验收")}</span>
                        </button>
                      </div>
                    </div>
                  )}
                  {card.kind === "ongoing" &&
                    ((detail.data.health ?? card.health) === "warning" ||
                      (detail.data.health ?? card.health) === "critical") && (
                      <div
                        className={`mb-2 flex items-center justify-between gap-2 rounded-xl border bg-surface/95 px-3 py-1.5 text-xs shadow-2xs backdrop-blur-xs ${
                          (detail.data.health ?? card.health) === "critical"
                            ? "border-rose-500/25"
                            : "border-amber-500/25"
                        }`}
                      >
                        <div className="flex min-w-0 items-center gap-2">
                          <span
                            className={`size-2 shrink-0 rounded-full ${
                              (detail.data.health ?? card.health) === "critical"
                                ? "bg-rose-500"
                                : "bg-amber-500"
                            }`}
                          />
                          <span className="truncate font-medium text-foreground/90">
                            {(detail.data.health ?? card.health) === "critical"
                              ? t("巡检状态：异常")
                              : t("巡检状态：需留意")}
                          </span>
                        </div>
                        <div className="flex shrink-0 items-center gap-1.5">
                          <button
                            type="button"
                            disabled={acknowledgeCheckin.isPending}
                            onClick={() => acknowledgeCheckin.mutate()}
                            className="inline-flex h-7 shrink-0 cursor-pointer items-center gap-1 rounded-lg bg-emerald-600 px-2.5 text-xs font-medium text-white shadow-2xs transition hover:bg-emerald-500 active:scale-95 disabled:opacity-50"
                          >
                            <Check className="size-3.5" />
                            <span>{t("已确认")}</span>
                          </button>
                        </div>
                      </div>
                    )}
                  {blocked && (
                    <p className="mb-2 text-center text-xs text-faint">
                      {t("此讨论已归档，不能继续发送消息")}
                    </p>
                  )}
                  <PendingTurnQueue
                    turns={detail.data.pending_turns}
                    cancelingTurnID={cancelingTurnID}
                    steeringTurnID={steeringTurnID}
                    onCancel={(turnID) => cancelTurn.mutate(turnID)}
                    onSteer={(turnID) => steerTurn.mutate(turnID)}
                    onEdit={async (turnID, content) => {
                      await api.editTurn(cardID, turnID, content);
                      queryClient.setQueryData<CardDetail>(
                        keys.card(cardID),
                        (old) => {
                          if (!old || !old.card) return old;
                          const edited = old.pending_turns.find(
                            (item) => item.id === turnID,
                          );
                          return {
                            ...old,
                            pending_turns: old.pending_turns.map((item) =>
                              item.id === turnID ? { ...item, content } : item,
                            ),
                            timeline: edited?.source_event_id
                              ? old.timeline.map((ev) =>
                                  ev.id === edited.source_event_id
                                    ? { ...ev, content }
                                    : ev,
                                )
                              : old.timeline,
                          };
                        },
                      );
                      void sync();
                    }}
                  />
                  <ConversationComposer
                    cardID={cardID}
                    projectID={actualProjectID}
                    selectedRouteId={card?.preferred_model_route_id ?? null}
                    cardBuiltInAgentEnabled={card?.builtin_agent_enabled}
                    comment={comment}
                    setComment={setComment}
                    images={composerImages.items}
                    uploadingImages={composerImages.uploading}
                    onAddImages={(files) => void composerImages.addFiles(files)}
                    onRemoveImage={composerImages.removeItem}
                    replyTo={replyTo}
                    onCancelReply={() => setReplyTo(null)}
                    selectionQuote={selectionQuote}
                    onApplySelectionQuote={applyQuoteToComposer}
                    inputRef={composerInputRef}
                    blocked={blocked}
                    hasCurrent={hasCurrent}
                    sendPending={send.isPending}
                    streamConnected={stream.connected}
                    streamError={stream.lastError}
                    cancelPending={cancelAttempt.isPending}
                    onSubmit={submit}
                    onCancel={() => cancelAttempt.mutate()}
                  />
                </div>
              </div>
            </div>

            {/* 桌面端：右上角嵌入圆角详情卡片（非全高侧边栏），展开时左侧聊天与输入框自动左移让位 */}
            {!isMobile && infoOpen && (
              <div className="hidden lg:block shrink-0 pt-14 pr-4 pb-4">
                <CardHeaderInfoCard
                  card={card}
                  detail={detail.data}
                  projectCards={projectCards}
                  task={stream.live?.task}
                  onSync={sync}
                  onClose={() => setInfoOpen(false)}
                />
              </div>
            )}
          </div>
        </section>
        {traceAttemptID && (
          <Suspense fallback={null}>
            <AgentTracePanel
              cardID={cardID}
              attemptID={traceAttemptID}
              onClose={() => setTraceAttemptID("")}
            />
          </Suspense>
        )}
    </>
  );
}
