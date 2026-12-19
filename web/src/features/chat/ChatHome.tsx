import { useCallback, useMemo, useState } from "react";
import {
  useSwipeGesture,
  useSwipeUpGesture,
} from "../../shared/lib/useSwipeGesture";
import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "react-router-dom";
import {
  BellOff,
  BotOff,
  CalendarClock,
  ChevronRight,
  CheckCircle2,
  ListTodo,
  MessageSquare,
  MessageSquareText,
  PanelLeft,
  Pin,
  PlayCircle,
  ShieldCheck,
  Sparkles,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { api } from "../../shared/api/client";
import { keys } from "../../app/query";
import { ErrorView, Sheet, Skeleton } from "../../shared/ui/components";
import { ContextSidebarSkeleton } from "../../shared/ui/ContextSidebar";
import { CardStatusDot } from "../../shared/ui/CardStatusDot";
import {
  EXTERNAL_CLAIM_BADGE_CLASS,
  formatClaimSummary,
  getCardClaim,
} from "../../shared/lib/card-claim";
import {
  buildFocusSummary,
  getCardFocusReason,
  getFocusCardVisualStatus,
} from "../../shared/lib/card-focus";
import type { Card, CardKind } from "../../shared/api/types";
import { useProject } from "../../app/project-context";
import { useContextSidebarVisible } from "../../app/context-sidebar";
import { DiscussionSidebar } from "./DiscussionSidebar";
import {
  QuickCardSwitcherTrigger,
  QuickCardSwitcherModal,
} from "../../shared/ui/MobileQuickCardSwitcher";
import { DiscussionStartComposer } from "./DiscussionStartComposer";
import { HomeOverview } from "./HomeOverview";
import {
  overviewCardPath,
  overviewMessagePath,
} from "../../shared/lib/home-overview";

// 首页默认展示「概要」，用户切到「焦点」后记住选择；存储不可用时仍回落到「概要」。
type HomeMode = "overview" | "focus";
const HOME_MODE_KEY = "cycledock.home.mode";

function readHomeMode(): HomeMode {
  try {
    return localStorage.getItem(HOME_MODE_KEY) === "focus" ? "focus" : "overview";
  } catch {
    return "overview";
  }
}

export default function ChatHome() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const listVisible = useContextSidebarVisible();
  const [mobileListOpen, setMobileListOpen] = useState(false);
  const [quickSwitcherOpen, setQuickSwitcherOpen] = useState(false);
  const [homeMode, setHomeModeState] = useState<HomeMode>(readHomeMode);

  function setHomeMode(next: HomeMode) {
    setHomeModeState(next);
    try {
      localStorage.setItem(HOME_MODE_KEY, next);
    } catch {
      /* browsing without storage */
    }
  }

  // 手机端聊天框区域上滑手势：快速呼出卡片切换面板
  const composerRef = useSwipeUpGesture<HTMLDivElement>({
    onSwipeUp: () => setQuickSwitcherOpen(true),
  });

  const handleSwipeRight = useCallback(() => {
    if (
      typeof window !== "undefined" &&
      window.innerWidth < 768 &&
      !mobileListOpen
    ) {
      setMobileListOpen(true);
    }
  }, [mobileListOpen]);

  const handleSwipeLeft = useCallback(() => {
    if (
      typeof window !== "undefined" &&
      window.innerWidth < 768 &&
      mobileListOpen
    ) {
      setMobileListOpen(false);
    }
  }, [mobileListOpen]);

  // 移动端仅在当前打开了移动端抽屉列表时才激活向左滑关闭手势；
  // 避免未展开移动抽屉时向左滑与列表项的 SwipeableRow（如向左滑置顶/删除）发生手势冲突；
  // 不设 edgeWidth，允许在除会话输入窗口外的页面任意空白区域右滑呼出讨论列表
  const containerRef = useSwipeGesture<HTMLElement>({
    onSwipeRight: handleSwipeRight,
    onSwipeLeft: mobileListOpen ? handleSwipeLeft : undefined,
    threshold: 45,
    horizontalRatio: 1.2,
  });
  const {
    projectID,
    isPending: projectsPending,
    error: projectsError,
    refetch: refetchProjects,
  } = useProject();

  const cards = useQuery({
    queryKey: keys.cards(projectID),
    queryFn: () => api.cards(projectID),
    enabled: Boolean(projectID),
  });
  const discussions = useMemo(
    () =>
      (cards.data || []).filter((card) => card.kind === "discussion") as Card[],
    [cards.data],
  );
  const focusSummary = useMemo(
    () => buildFocusSummary(cards.data || []),
    [cards.data],
  );

  function selectDiscussion(card: Card) {
    setMobileListOpen(false);
    navigate(`/chat/${card.project_id}/${card.id}`);
  }

  const openOverviewCard = useCallback(
    (cardID: string, kind: CardKind) => {
      setMobileListOpen(false);
      navigate(overviewCardPath(projectID, cardID, kind));
    },
    [navigate, projectID],
  );

  const openOverviewMessage = useCallback(
    (cardID: string, kind: CardKind, eventID: string) => {
      setMobileListOpen(false);
      navigate(overviewMessagePath(projectID, cardID, kind, eventID));
    },
    [navigate, projectID],
  );

  function openFocusCard(card: Card) {
    setMobileListOpen(false);
    if (card.kind === "discussion") {
      navigate(`/chat/${card.project_id}/${card.id}`);
    } else if (card.kind === "ongoing") {
      navigate(`/plans/${card.project_id}/${card.id}`);
    } else {
      navigate(`/cards/${card.project_id}/${card.id}`);
    }
  }

  function startDiscussion() {
    setMobileListOpen(false);
    navigate(`/chat?project=${encodeURIComponent(projectID)}`);
  }

  if (projectsPending) {
    return (
      <main className="relative flex h-full min-h-0 flex-1 flex-col bg-surface">
        <div
          className={`grid h-full min-h-0 ${listVisible ? "md:grid-cols-[280px_minmax(0,1fr)]" : "grid-cols-1"}`}
        >
          <div
            className={`${listVisible ? "hidden md:block" : "hidden"} min-h-0 border-r border-line`}
          >
            <ContextSidebarSkeleton ariaLabel={t("讨论列表")} />
          </div>
          <div className="flex h-full min-h-0 flex-col items-center justify-center p-6 text-center">
            <Skeleton className="size-14 rounded-2xl mb-4" />
            <Skeleton className="h-5 w-44 mb-2" />
            <Skeleton className="h-3.5 w-64" />
          </div>
        </div>
      </main>
    );
  }

  if (projectsError && !projectID) {
    return (
      <main className="mx-auto w-full max-w-xl p-6">
        <ErrorView error={projectsError} onRetry={refetchProjects} />
      </main>
    );
  }

  return (
    <main className="relative flex h-full min-h-0 flex-1 flex-col bg-surface">
      {projectID ? (
        <div
          className={`grid h-full min-h-0 ${listVisible ? "md:grid-cols-[280px_minmax(0,1fr)]" : "grid-cols-1"}`}
        >
          <div
            className={`${listVisible ? "hidden md:block" : "hidden"} min-h-0 border-r border-line`}
          >
            <DiscussionSidebar
              discussions={discussions}
              onSelect={selectDiscussion}
              onCreate={startDiscussion}
              loading={cards.isPending}
            />
          </div>

          <section
            ref={containerRef}
            className="relative flex min-h-0 min-w-0 flex-col"
          >
            <div className="absolute top-[calc(env(safe-area-inset-top,0px)+0.75rem)] left-3 z-10 flex items-center gap-1.5 md:hidden">
              <button
                type="button"
                title={t("打开讨论列表")}
                aria-label={t("打开讨论列表")}
                onClick={() => setMobileListOpen(true)}
                className="inline-flex size-8 items-center justify-center rounded-lg border border-line bg-surface text-muted-foreground shadow-xs transition hover:bg-muted hover:text-foreground"
              >
                <PanelLeft className="size-4" />
              </button>
            </div>

            {/* 移动端右上角快速切换（桌面端统一在左侧主栏底部常驻） */}
            <div className="absolute top-[calc(env(safe-area-inset-top,0px)+0.75rem)] right-3 z-10 flex items-center gap-1.5 md:hidden">
              <QuickCardSwitcherTrigger
                projectID={projectID}
                onClick={() => setQuickSwitcherOpen(true)}
              />
            </div>

            <div className="flex min-h-0 flex-1 flex-col items-center overflow-y-auto px-5 pt-14 pb-8 md:pt-8">
              <div className="w-full max-w-3xl my-auto">
                <div
                  role="tablist"
                  aria-label={t("首页视图")}
                  className="mb-5 flex justify-center"
                >
                  <div className="inline-flex items-center gap-0.5 rounded-full border border-line bg-muted/40 p-0.5">
                    {(["overview", "focus"] as const).map((value) => (
                      <button
                        key={value}
                        type="button"
                        role="tab"
                        aria-selected={homeMode === value}
                        data-testid={`home-mode-${value}`}
                        onClick={() => setHomeMode(value)}
                        className={`rounded-full px-3 py-1 text-xs font-medium transition ${
                          homeMode === value
                            ? "bg-surface text-heading shadow-xs"
                            : "text-muted-foreground hover:text-foreground"
                        }`}
                      >
                        {value === "overview" ? t("概要") : t("焦点")}
                      </button>
                    ))}
                  </div>
                </div>

                {projectID && homeMode === "overview" && (
                  <HomeOverview
                    projectID={projectID}
                    onOpenCard={openOverviewCard}
                    onOpenMessage={openOverviewMessage}
                  />
                )}

                {homeMode === "focus" && (
                  <div className="mb-6 text-center">
                    <h1 className="text-xl font-semibold tracking-tight text-heading sm:text-2xl">
                      {t("今天想推进什么？")}
                    </h1>
                  </div>
                )}

                <div
                  ref={composerRef}
                  data-no-swipe="true"
                  className={homeMode === "overview" ? "mt-6 w-full" : "w-full"}
                >
                  {homeMode === "overview" && (
                    <div className="mb-2 text-center">
                      <h1 className="text-sm font-medium text-muted-foreground">
                        {t("今天想推进什么？")}
                      </h1>
                    </div>
                  )}
                  <DiscussionStartComposer
                    key={projectID}
                    projectID={projectID}
                  />
                </div>

                {homeMode === "focus" && focusSummary.cards.length > 0 && (
                  <div
                    aria-label={t("当前焦点")}
                    className="mt-6 w-full space-y-2.5"
                  >
                    <div className="flex items-center justify-between gap-2 px-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-muted-foreground">
                          <Sparkles className="size-3.5 text-primary" />
                          {t("当前焦点")}
                        </span>
                        {focusSummary.approvalCount > 0 && (
                          <span className="inline-flex items-center gap-1 rounded-full bg-orange-500/12 px-2 py-0.5 text-[11px] font-medium text-orange-700 dark:text-orange-300">
                            <span className="size-1.5 rounded-full bg-orange-500" />
                            {t("{{count}} 待确认", {
                              count: focusSummary.approvalCount,
                            })}
                          </span>
                        )}
                        {focusSummary.criticalCount > 0 && (
                          <span className="inline-flex items-center gap-1 rounded-full bg-rose-500/12 px-2 py-0.5 text-[11px] font-medium text-rose-700 dark:text-rose-300">
                            <span className="size-1.5 rounded-full bg-rose-500" />
                            {t("{{count}} 异常", {
                              count: focusSummary.criticalCount,
                            })}
                          </span>
                        )}
                        {focusSummary.warningCount > 0 && (
                          <span className="inline-flex items-center gap-1 rounded-full bg-amber-500/12 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300">
                            <span className="size-1.5 rounded-full bg-amber-500" />
                            {t("{{count}} 需留意", {
                              count: focusSummary.warningCount,
                            })}
                          </span>
                        )}
                        {focusSummary.answeringCount > 0 && (
                          <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/12 px-2 py-0.5 text-[11px] font-medium text-emerald-700 dark:text-emerald-300">
                            <span className="size-1.5 rounded-full bg-emerald-500 animate-pulse" />
                            {t("{{count}} 运行中", {
                              count: focusSummary.answeringCount,
                            })}
                          </span>
                        )}
                        {focusSummary.unreadCount > 0 && (
                          <span className="inline-flex items-center gap-1 rounded-full bg-sky-500/12 px-2 py-0.5 text-[11px] font-medium text-sky-700 dark:text-sky-300">
                            <span className="size-1.5 rounded-full bg-sky-500" />
                            {t("{{count}} 未读", {
                              count: focusSummary.unreadCount,
                            })}
                          </span>
                        )}
                        {focusSummary.reviewCount > 0 && (
                          <span className="inline-flex items-center gap-1 rounded-full bg-amber-500/12 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300">
                            {t("{{count}} 待验收", {
                              count: focusSummary.reviewCount,
                            })}
                          </span>
                        )}
                        {focusSummary.pinnedCount > 0 && (
                          <span className="inline-flex items-center gap-1 rounded-full bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300">
                            <Pin className="size-2.5 fill-current rotate-45" />
                            {t("{{count}} 置顶", {
                              count: focusSummary.pinnedCount,
                            })}
                          </span>
                        )}
                      </div>

                      <button
                        type="button"
                        onClick={() => setQuickSwitcherOpen(true)}
                        className="inline-flex items-center gap-0.5 text-xs font-medium text-muted-foreground transition hover:text-foreground"
                      >
                        <span>
                          {t("全部 ({{count}})", {
                            count: focusSummary.cards.length,
                          })}
                        </span>
                        <ChevronRight className="size-3.5" />
                      </button>
                    </div>

                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                      {focusSummary.cards.slice(0, 6).map((card, index) => {
                        const visualStatus = getFocusCardVisualStatus(card);
                        const reason = getCardFocusReason(card);
                        const claim = getCardClaim(card);
                        const kindLabel =
                          card.kind === "discussion"
                            ? t("讨论")
                            : card.kind === "ongoing"
                              ? t("定时")
                              : t("任务");
                        return (
                          <button
                            key={card.id}
                            type="button"
                            onClick={() => openFocusCard(card)}
                            // 手机端最多展示前 3 条，避免挤压输入框与软键盘空间；平板/桌面端展示最多 6 条
                            className={`${
                              index >= 3 ? "hidden sm:flex" : "flex"
                            } group items-center justify-between gap-2.5 rounded-xl border border-line/80 bg-canvas/70 px-3 py-2.5 text-left shadow-2xs transition hover:border-line hover:bg-muted/60 active:scale-[0.99]`}
                          >
                            <div className="flex min-w-0 flex-1 items-center gap-2">
                              {visualStatus !== "idle" ? (
                                <CardStatusDot
                                  status={visualStatus}
                                  className="size-2.5"
                                  claim={card}
                                />
                              ) : card.kind === "discussion" ? (
                                <MessageSquare className="size-3.5 shrink-0 text-indigo-500" />
                              ) : card.kind === "ongoing" ? (
                                <CalendarClock className="size-3.5 shrink-0 text-violet-500" />
                              ) : card.todo_state === "todo" ? (
                                <ListTodo className="size-3.5 shrink-0 text-slate-500" />
                              ) : card.todo_state === "review" ? (
                                <ShieldCheck className="size-3.5 shrink-0 text-amber-500" />
                              ) : card.todo_state === "done" ? (
                                <CheckCircle2 className="size-3.5 shrink-0 text-emerald-500" />
                              ) : (
                                <PlayCircle className="size-3.5 shrink-0 text-sky-500" />
                              )}
                              <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
                                {kindLabel}
                              </span>
                              <span className="truncate text-xs font-medium text-foreground group-hover:text-primary">
                                {card.title ||
                                  (card.kind === "discussion"
                                    ? t("未命名讨论")
                                    : card.kind === "ongoing"
                                      ? t("未命名定时任务")
                                      : t("未命名卡片"))}
                              </span>
                              {Boolean(card.pinned_at) && (
                                <Pin
                                  aria-label={t("已置顶")}
                                  className="size-3 shrink-0 text-amber-500 fill-amber-500 rotate-45"
                                />
                              )}
                              {card.notifications_muted && (
                                <BellOff
                                  aria-label={t("通知已静音")}
                                  className="size-3 shrink-0 text-muted-foreground/75"
                                />
                              )}
                              {card.builtin_agent_enabled === false && (
                                <span
                                  title={t("已关闭内置 Cycle Agent，仅外部认领")}
                                  className="inline-flex shrink-0 items-center gap-0.5 rounded bg-amber-500/12 px-1 py-0.2 text-[10px] font-medium text-amber-700 dark:text-amber-300"
                                >
                                  <BotOff className="size-2.5 shrink-0" />
                                  <span>{t("外部")}</span>
                                </span>
                              )}
                            </div>

                            <div className="flex shrink-0 items-center gap-1.5">
                              {reason === "approval" && (
                                <span className="rounded-full bg-orange-500/10 px-2 py-0.5 text-[10px] font-medium text-orange-700 dark:text-orange-300">
                                  {t("待确认")}
                                </span>
                              )}
                              {reason === "critical" && (
                                <span className="rounded-full bg-rose-500/10 px-2 py-0.5 text-[10px] font-medium text-rose-700 dark:text-rose-300">
                                  {t("异常")}
                                </span>
                              )}
                              {reason === "warning" && (
                                <span className="rounded-full bg-amber-500/10 px-2 py-0.5 text-[10px] font-medium text-amber-700 dark:text-amber-300">
                                  {t("需留意")}
                                </span>
                              )}
                              {reason === "answering" && (
                                <span
                                  title={
                                    claim
                                      ? formatClaimSummary(claim, t)
                                      : undefined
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
                              {reason === "unread" && (
                                <span className="rounded-full bg-sky-500/10 px-2 py-0.5 text-[10px] font-medium text-sky-700 dark:text-sky-300">
                                  {t("新消息")}
                                </span>
                              )}
                              {reason === "review" && (
                                <span className="rounded-full bg-amber-500/10 px-2 py-0.5 text-[10px] font-medium text-amber-700 dark:text-amber-300">
                                  {t("待验收")}
                                </span>
                              )}
                              {reason === "working" && (
                                <span className="rounded-full bg-muted px-2 py-0.5 text-[10px] font-medium text-muted-foreground">
                                  {t("进行中")}
                                </span>
                              )}
                              {reason === "pinned" && (
                                <span className="rounded-full bg-amber-500/10 px-2 py-0.5 text-[10px] font-medium text-amber-700 dark:text-amber-300">
                                  {t("已置顶")}
                                </span>
                              )}
                            </div>
                          </button>
                        );
                      })}
                    </div>

                    {focusSummary.cards.length > 3 && (
                      <button
                        type="button"
                        onClick={() => setQuickSwitcherOpen(true)}
                        className={`${
                          focusSummary.cards.length <= 6 ? "sm:hidden" : ""
                        } flex w-full items-center justify-center gap-1 rounded-xl border border-dashed border-line/80 py-2 text-xs font-medium text-muted-foreground transition hover:bg-muted/50 hover:text-foreground`}
                      >
                        <span>
                          {t("查看全部 {{count}} 个焦点事项", {
                            count: focusSummary.cards.length,
                          })}
                        </span>
                        <ChevronRight className="size-3.5" />
                      </button>
                    )}
                  </div>
                )}
              </div>
            </div>
          </section>
        </div>
      ) : (
        <div className="grid h-full place-items-center px-5 text-center">
          <div>
            <MessageSquareText className="mx-auto size-9 text-placeholder" />
            <h1 className="mt-4 text-xl font-semibold">{t("还没有项目")}</h1>
            <p className="mt-2 text-sm text-muted-foreground">
              {t("请先创建一个项目。")}
            </p>
            <Link
              className="mt-5 inline-block text-sm font-medium text-sky-700"
              to="/board"
            >
              {t("前往任务")}
            </Link>
          </div>
        </div>
      )}

      {projectID && (
        <Sheet
          open={mobileListOpen}
          onOpenChange={setMobileListOpen}
          title={t("讨论列表")}
          side="left"
          padded={false}
          showCloseButton={false}
          className="bg-canvas"
        >
          <div
            className="flex h-full min-h-0 flex-col"
            onClick={(e) => {
              if ((e.target as HTMLElement).closest("a")) {
                setMobileListOpen(false);
              }
            }}
          >
            <DiscussionSidebar
              discussions={discussions}
              onSelect={selectDiscussion}
              onCreate={startDiscussion}
            />
          </div>
        </Sheet>
      )}

      {/* 页面全局快速切换弹窗（单例挂载，避免多端 CSS 响应式断点导致 Portal 重复渲染与动画打架） */}
      <QuickCardSwitcherModal
        projectID={projectID}
        open={quickSwitcherOpen}
        onOpenChange={setQuickSwitcherOpen}
      />
    </main>
  );
}
