import { Suspense, lazy, useId, useMemo, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Link2, ListChecks, Calendar, Activity, Bell, BellOff, Bot, BotOff, Check, Settings2, CheckCircle2, Clock, AlertCircle, X, ChevronDown, ChevronUp } from "lucide-react";
import { toast } from "sonner";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { api } from "../../shared/api/client";
import { keys, queryClient } from "../../app/query";
import type { Card, CardDetail } from "../../shared/api/types";
import { patchCachedCard } from "../../shared/lib/card-cache";
import { useCardBuiltInAgentToggle } from "../../shared/lib/useCardBuiltInAgentToggle";
import {
  EXTERNAL_CLAIM_SOLID_CLASS,
  EXTERNAL_CLAIM_TEXT_CLASS,
  formatClaimSummary,
  getCardClaim,
} from "../../shared/lib/card-claim";
import { useCardNotificationMute } from "../../shared/lib/useCardNotificationMute";
import { useCardTodoNotificationMode } from "../../shared/lib/useCardTodoNotificationMode";
import {
  todoCompletionNotificationsEnabled,
  useNotificationPreferences,
} from "../../shared/lib/useNotificationPreferences";
import { useAgentStatus } from "../models/useAgentStatus";
import type { TaskProgress } from "../../shared/realtime/cardStreamState";
import { Badge } from "../../shared/ui/badge";
import { Spinner, Switch } from "../../shared/ui/components";
import { OngoingHealthBadge } from "../../shared/ui/OngoingHealthBadge";
import { CardStatusSwitch } from "./CardStatusSwitch";
import { CardToolWhitelistsSection } from "./CardToolWhitelistsSection";
import { CardWatchersSection } from "./CardWatchersSection";
import { CardDeviceUsageSection } from "./CardDeviceUsageSection";
import { getDerivedCardsView, selectDerivedCards } from "./derived-cards";
import { RichText } from "../timeline/RichText";
import { MessageAttachmentGrid } from "../timeline/AttachmentGallery";

const ScheduleEditor = lazy(() =>
  import("./TaskDetailsPanel").then((m) => ({ default: m.ScheduleEditor })),
);
const CheckinCriteriaEditor = lazy(() =>
  import("./CheckinCriteriaEditor").then((m) => ({ default: m.CheckinCriteriaEditor })),
);

function CardDescriptionCollapsible({ description }: { description: string }) {
  const { t } = useTranslation();
  const [expanded, setExpanded] = useState(false);
  // 描述文本超过 180 字符或换行超过 3 行时显示折叠/展开
  const isLong = description.length > 180 || description.split("\n").length > 3;

  return (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between text-[11px] font-medium text-muted-foreground">
        <span>{t("描述")}</span>
        {isLong && (
          <button
            type="button"
            onClick={() => setExpanded((prev) => !prev)}
            className="inline-flex items-center gap-0.5 text-[11px] text-muted-foreground hover:text-foreground transition-colors cursor-pointer"
          >
            <span>{expanded ? t("收起") : t("展开全部")}</span>
            {expanded ? <ChevronUp className="size-3" /> : <ChevronDown className="size-3" />}
          </button>
        )}
      </div>
      <div
        className={`relative rounded-lg bg-canvas/60 p-2.5 text-xs leading-relaxed text-secondary-foreground break-words border border-line/40 transition-all ${
          !expanded && isLong ? "max-h-24 overflow-hidden" : ""
        }`}
      >
        <RichText
          content={description}
          className="text-xs leading-relaxed text-secondary-foreground"
        />
        {!expanded && isLong && (
          <div className="pointer-events-none absolute inset-x-0 bottom-0 h-8 bg-gradient-to-t from-canvas/90 to-transparent" />
        )}
      </div>
    </div>
  );
}

function DerivedCardsSection({
  cards,
  onSelect,
}: {
  cards: Card[];
  onSelect: (card: Card) => void;
}) {
  const { t } = useTranslation();
  const [expanded, setExpanded] = useState(false);
  const { totalCount, hasOverflow, isExpanded, visibleCards } =
    getDerivedCardsView(cards, expanded);

  return (
    <div className="space-y-2 rounded-lg border border-line/60 bg-surface/40 p-2.5">
      <div className="flex items-center justify-between gap-2 text-xs">
        <span className="flex items-center gap-1.5 font-medium text-foreground">
          <Link2 className="size-3.5 shrink-0 text-primary" />
          <span>{t("已派生卡片")}</span>
        </span>
        <span className="text-[11px] text-muted-foreground font-mono tabular-nums">
          {totalCount}
        </span>
      </div>
      <div
        className={`space-y-1.5 ${
          isExpanded
            ? "max-h-60 overflow-y-auto overscroll-contain pr-1 scrollbar-thin"
            : ""
        }`}
      >
        {visibleCards.map((dCard) => (
          <button
            key={dCard.id}
            type="button"
            onClick={() => onSelect(dCard)}
            className="flex w-full cursor-pointer items-center justify-between rounded border border-line/40 bg-surface/80 px-2 py-1.5 text-left text-xs transition hover:border-line hover:bg-muted/60"
          >
            <div className="flex items-center gap-1.5 min-w-0 pr-2">
              <span
                className={`inline-block size-1.5 shrink-0 rounded-full ${
                  dCard.kind === "ongoing"
                    ? dCard.ongoing_state === "active"
                      ? "bg-emerald-500"
                      : "bg-slate-400"
                    : dCard.todo_state === "working"
                      ? "bg-sky-500"
                      : dCard.todo_state === "review"
                        ? "bg-amber-500"
                        : dCard.todo_state === "done"
                          ? "bg-emerald-500"
                          : "bg-slate-400"
                }`}
              />
              <span className="truncate text-secondary-foreground">
                {dCard.title}
              </span>
            </div>
            <Badge variant="outline" className="shrink-0 text-[10px] px-1 py-0 h-4">
              {dCard.kind === "ongoing"
                ? t("定时")
                : dCard.kind === "discussion"
                  ? t("讨论")
                  : t("任务")}
            </Badge>
          </button>
        ))}
      </div>
      {hasOverflow && (
        <button
          type="button"
          aria-expanded={isExpanded}
          onClick={() => setExpanded((prev) => !prev)}
          className="flex w-full cursor-pointer items-center justify-center gap-1 rounded-md border border-dashed border-line/60 bg-canvas/40 py-1 text-[11px] font-medium text-muted-foreground transition-colors hover:border-line hover:bg-muted/60 hover:text-foreground"
        >
          <span>
            {isExpanded
              ? t("收起")
              : t("展开全部 ({{count}})", { count: totalCount })}
          </span>
          {isExpanded ? (
            <ChevronUp className="size-3 shrink-0" />
          ) : (
            <ChevronDown className="size-3 shrink-0" />
          )}
        </button>
      )}
    </div>
  );
}

const statusLabels: Record<string, string> = {
  active: "进行中",
  blocked: "已阻塞",
  completed: "已完成",
  pending: "未开始",
  in_progress: "进行中",
  pass: "已通过",
  failed: "未通过",
};

function CardSettings({ card }: { card: Card }) {
  const { t } = useTranslation();
  const panelID = useId();
  // 同卡重渲染保持展开；卡片切换时复位为折叠。
  const [expanded, setExpanded] = useState(false);
  const [settingsCardID, setSettingsCardID] = useState(card.id);
  if (settingsCardID !== card.id) {
    setSettingsCardID(card.id);
    setExpanded(false);
  }
  const agentStatus = useAgentStatus();
  const toggleBuiltInAgent = useCardBuiltInAgentToggle(card);
  const globalBuiltInDisabled =
    agentStatus.data?.builtin_agent_enabled === false;
  const cardBuiltInEnabled = card.builtin_agent_enabled !== false;
  const notificationPrefs = useNotificationPreferences();
  const todoToggle = useCardTodoNotificationMode(card);
  const todoNotificationEnabled = todoCompletionNotificationsEnabled(
    card.todo_notification_mode,
    notificationPrefs.data?.todo_completion_notifications_enabled ?? false,
  );

  // 全局禁用优先解释原因，开关仍反映单卡偏好。
  let status = "";
  if (globalBuiltInDisabled) {
    status = agentStatus.data?.builtin_agent_runtime_enabled === false
      ? t("服务端已关闭内置 Agent")
      : t("工作区已关闭内置 Agent");
  } else if (!cardBuiltInEnabled) {
    status = t("内置 Cycle Agent 已关闭");
  }

  return (
    <div
      data-testid="card-detail-settings"
      className="rounded-lg border border-line/50 bg-canvas/50"
    >
      <button
        type="button"
        data-testid="card-detail-settings-toggle"
        aria-expanded={expanded}
        aria-controls={panelID}
        onClick={() => setExpanded((open) => !open)}
        className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-3 py-2 text-left text-xs font-medium hover:bg-muted/40 focus-visible:ring-2 focus-visible:ring-ring"
      >
        <Settings2 className="size-3.5 shrink-0 text-muted-foreground" />
        <span className="shrink-0">{t("卡片设置")}</span>
        {!expanded && status && (
          <span
            data-testid="card-detail-builtin-agent-status"
            className="text-[11px] font-normal text-secondary-foreground"
          >
            {status}
          </span>
        )}
        <ChevronDown
          className={`ml-auto size-3.5 shrink-0 text-muted-foreground ${expanded ? "rotate-180" : ""}`}
        />
      </button>
      <div id={panelID} hidden={!expanded}>
        {expanded && (
          <div
            data-testid="card-detail-builtin-agent-row"
            className="flex items-center justify-between gap-3 border-t border-line/40 px-3 py-2.5"
          >
            <div className="flex min-w-0 items-center gap-2">
              {globalBuiltInDisabled ? (
                <BotOff className="size-3.5 shrink-0 text-muted-foreground" />
              ) : cardBuiltInEnabled ? (
                <Bot className="size-3.5 shrink-0 text-primary" />
              ) : (
                <BotOff className="size-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
              )}
              <div className="min-w-0">
                <div className="text-xs font-medium text-foreground">
                  {t("内置 Cycle Agent")}
                </div>
                <div className="text-[11px] leading-snug text-muted-foreground">
                  {globalBuiltInDisabled
                    ? t("工作区或服务端已关闭内置 Cycle Agent")
                    : cardBuiltInEnabled
                      ? t("自动认领本卡待处理任务")
                      : t("已关闭，待处理队列留给外部 MCP 客户端")}
                </div>
              </div>
            </div>
            <button
              type="button"
              role="switch"
              data-testid="card-detail-builtin-agent-switch"
              aria-checked={cardBuiltInEnabled}
              aria-label={t("内置 Cycle Agent")}
              title={
                globalBuiltInDisabled
                  ? t("工作区或服务端已关闭内置 Cycle Agent")
                  : cardBuiltInEnabled
                    ? t("关闭本卡内置 Cycle Agent")
                    : t("开启本卡内置 Cycle Agent")
              }
              disabled={globalBuiltInDisabled || toggleBuiltInAgent.isPending}
              onClick={() =>
                toggleBuiltInAgent.mutate({
                  id: card.id,
                  enabled: !cardBuiltInEnabled,
                  projectID: card.project_id,
                })
              }
              className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors focus:outline-none focus:ring-2 focus:ring-ring ${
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
                className={`pointer-events-none inline-block size-3.5 rounded-full bg-white shadow-xs transition-transform ${
                  cardBuiltInEnabled ? "translate-x-4.5" : "translate-x-0.5"
                }`}
              />
            </button>
          </div>
        )}

          {/* 待办完成/待验收提醒默认不发；在本卡开启后每次完成或进入待验收提醒一次。失败、超时、熔断与工具审批不受该开关影响。 */}
          {card.kind === "todo" && (
            <div
              data-testid="card-todo-notification-row"
              className="space-y-2 border-t border-line/40 px-3 py-2.5"
            >
              <div className="flex items-center justify-between gap-3">
                <div className="min-w-0">
                  <div className="text-xs font-medium text-foreground">
                    {t("待验收/完成通知")}
                  </div>
                  <div className="text-[11px] text-muted-foreground">
                    {todoNotificationEnabled
                      ? t("已开启：待办完成或进入待验收时通知")
                      : t("默认不发；失败、超时、熔断和工具审批仍会通知")}
                  </div>
                </div>
                <button
                  type="button"
                  role="switch"
                  aria-label={t("待验收/完成通知")}
                  aria-checked={todoNotificationEnabled}
                  disabled={todoToggle.isPending || notificationPrefs.isLoading}
                  onClick={() =>
                    todoToggle.mutate({
                      id: card.id,
                      mode: todoNotificationEnabled ? "off" : "on",
                      projectID: card.project_id,
                    })
                  }
                  className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors focus:outline-none focus:ring-2 focus:ring-ring disabled:opacity-50 ${
                    todoNotificationEnabled
                      ? "border-primary/80 bg-primary"
                      : "border-line bg-muted"
                  }`}
                >
                  <span
                    className={`pointer-events-none inline-block size-3.5 rounded-full bg-white shadow-xs transition-transform ${
                      todoNotificationEnabled ? "translate-x-4.5" : "translate-x-0.5"
                    }`}
                  />
                </button>
              </div>
              <p className="text-[11px] leading-relaxed text-muted-foreground">
                {t("待办完成或进入待验收默认不发通知；在本卡开启后，完成或进入待验收会提醒一次。失败、超时、熔断和工具审批不受此开关影响。")}
              </p>
            </div>
          )}
      </div>
    </div>
  );
}

export function CardHeaderInfoCard({
  card,
  detail,
  projectCards = [],
  task,
  variant = "popover",
  onSync,
  onClose,
}: {
  card: Card;
  detail?: CardDetail;
  projectCards?: Card[];
  task?: TaskProgress;
  variant?: "popover" | "sheet";
  onSync?: () => Promise<void>;
  onClose?: () => void;
}) {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();

  const checkinDisabled = detail?.card.checkin_disabled ?? card.checkin_disabled ?? false;
  const checkinToggleID = useId();
  const checkinMutation = useMutation({
    mutationFn: (disabled: boolean) => api.setCheckinDisabled(card.id, disabled),
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.card(card.id) }),
        queryClient.invalidateQueries({ queryKey: keys.cards(card.project_id) }),
      ]);
    },
  });
  const currentHealth = detail?.health ?? card.health;
  const canAcknowledge =
    card.kind === "ongoing" &&
    !checkinDisabled &&
    (currentHealth === "warning" || currentHealth === "critical");

  const acknowledgeMutation = useMutation({
    mutationFn: () => api.acknowledgeCheckin(card.id),
    onSuccess: () => {
      queryClient.setQueryData<CardDetail>(keys.card(card.id), (old) =>
        old && old.card
          ? {
              ...old,
              health: "acknowledged",
              card: { ...old.card, health: "acknowledged" },
            }
          : old,
      );
      patchCachedCard(queryClient, card.id, card.project_id, {
        health: "acknowledged",
      });
      if (onSync) void onSync();
      toast.success(t("已标记为已确认"));
    },
    onError: (error) =>
      toast.error(error instanceof Error ? error.message : t("状态更新失败")),
  });

  const sourceDiscussion = useMemo(() => {
    if (!card.source_discussion_id) return undefined;
    return projectCards.find((item) => item.id === card.source_discussion_id);
  }, [card.source_discussion_id, projectCards]);

  const derivedCards = useMemo(
    () => selectDerivedCards(card, projectCards),
    [card, projectCards],
  );

  const kindLabel = useMemo(() => {
    if (card.kind === "discussion") return t("讨论");
    if (card.kind === "ongoing") return t("定时");
    return t("任务");
  }, [card.kind, t]);

  const totalSteps = task?.step_count || task?.steps?.length || 0;
  const completedSteps = Math.min(
    task?.completed_step_count || 0,
    totalSteps || task?.completed_step_count || 0,
  );
  const progressRatio = totalSteps > 0 ? Math.round((completedSteps / totalSteps) * 100) : 0;
  const normalizedCurrentStep = task?.current_step?.trim() || "";
  const currentStepMatchedInList = Boolean(
    normalizedCurrentStep &&
      task?.steps?.some((step) => step.title.trim() === normalizedCurrentStep),
  );
  const toggleMute = useCardNotificationMute(card);
  const isMuted = Boolean(card.notifications_muted);
  // 卡片详情若已拿到 current_attempt 快照，以其实时状态为准，避免流式结束后残留旧认领信息。
  const claim = detail
    ? detail.current_attempt?.status === "running"
      ? getCardClaim(card)
      : null
    : getCardClaim(card);
  // 仅详情标题下方的小字使用中文年月日，其他认领提示继续用默认格式。
  const claimDateStyle = i18n.language === "zh" ? "zh" : "iso";

  const showDistinctTaskTitle = Boolean(
    task?.title?.trim() && task.title.trim() !== card.title.trim(),
  );

  return (
    <section
      className={
        variant === "sheet"
          ? "w-full overflow-y-auto space-y-4"
          : "w-80 max-w-[calc(100vw-1.5rem)] max-h-[calc(100dvh-4.5rem)] overflow-y-auto scrollbar-thin rounded-2xl border border-line bg-surface/95 p-4 shadow-sm backdrop-blur transition-all space-y-3.5"
      }
      aria-label={t("任务详情")}
    >
      {/* 标题与类型状态概览 */}
      <div className="space-y-1.5">
        <div className="flex items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <Badge variant="outline" className="text-[10px] px-1.5 py-0 h-5 font-normal">
              {kindLabel}
            </Badge>
            {card.kind !== "discussion" && <CardStatusSwitch card={card} />}
            {card.kind === "ongoing" && !checkinDisabled && (
              <OngoingHealthBadge
                health={detail?.health ?? card.health}
                size="xs"
              />
            )}
          </div>
          {variant !== "sheet" && onClose && (
            <button
              type="button"
              onClick={onClose}
              className="inline-flex size-6 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:text-foreground hover:bg-muted/80 focus:outline-none focus:ring-1 focus:ring-ring transition-colors"
              aria-label={t("关闭")}
            >
              <X className="size-4" />
            </button>
          )}
        </div>
        <h2 className="text-sm font-semibold leading-snug text-foreground break-words">
          {card.title}
        </h2>
        {claim && (
          // 认领来源与时间沿用元信息小字，不额外加徽章。内置 Cycle 在这里用普通中性色，
          // 让这一行退成纯元信息；外部认领仍是青色，与上方状态点各自的语义保持一致。
          <div
            className={`flex items-center gap-1.5 text-[11px] tabular-nums ${
              claim.external
                ? EXTERNAL_CLAIM_TEXT_CLASS
                : "text-muted-foreground"
            }`}
          >
            <span
              aria-hidden="true"
              className={`size-1.5 shrink-0 rounded-full ${
                claim.external
                  ? EXTERNAL_CLAIM_SOLID_CLASS
                  : "bg-muted-foreground/60"
              }`}
            />
            <span>{formatClaimSummary(claim, t, claimDateStyle)}</span>
          </div>
        )}
      </div>

      {/* 详细描述 */}
      {card.description?.trim() ? (
        <CardDescriptionCollapsible description={card.description.trim()} />
      ) : null}

      {/* Ongoing 健康巡检开关：打开=启用巡检；关闭后不再展示健康状态，也不再接受巡检写入 */}
      {card.kind === "ongoing" && (
        <div className="space-y-1.5">
          <div className="flex items-center justify-between gap-3 text-sm text-secondary-foreground">
            <label htmlFor={checkinToggleID} className="cursor-pointer select-none">
              {t("健康巡检")}
            </label>
            <Switch
              id={checkinToggleID}
              aria-label={t("健康巡检")}
              checked={!checkinDisabled}
              disabled={checkinMutation.isPending}
              onCheckedChange={(checked) => checkinMutation.mutate(!checked)}
            />
          </div>
          {checkinMutation.isError && (
            <p role="alert" className="text-sm text-destructive">{checkinMutation.error.message}</p>
          )}
        </div>
      )}
      {card.kind === "ongoing" && !checkinDisabled ? (
        <Suspense fallback={null}>
          <CheckinCriteriaEditor card={detail?.card ?? card} />
        </Suspense>
      ) : null}

      {/* 卡片自身附带的附件（如新建待办时附带的图片或纯文本/日志/代码文件） */}
      {card.attachments && card.attachments.length > 0 ? (
        <div className="space-y-1.5" data-testid="card-header-attachments">
          <div className="text-[11px] font-medium text-muted-foreground">
            {t("附带附件（{{count}}）", { count: card.attachments.length })}
          </div>
          <MessageAttachmentGrid attachments={card.attachments} />
        </div>
      ) : null}

      {/* 推送通知开关：所有卡片（含主聊天、讨论、Todo、Ongoing）统一提供 */}
      <div className="flex items-center justify-between gap-3 rounded-lg border border-line/50 bg-canvas/50 px-3 py-2">
        <div className="flex min-w-0 items-center gap-2">
          {isMuted ? (
            <BellOff className="size-3.5 shrink-0 text-muted-foreground" />
          ) : (
            <Bell className="size-3.5 shrink-0 text-foreground/80" />
          )}
          <div className="min-w-0">
            <div className="text-xs font-medium text-foreground">
              {t("推送通知")}
            </div>
            <div className="truncate text-[11px] text-muted-foreground">
              {isMuted ? t("通知已静音") : t("接收新消息推送")}
            </div>
          </div>
        </div>
        <button
          type="button"
          role="switch"
          aria-checked={!isMuted}
          aria-label={isMuted ? t("取消静音") : t("静音通知")}
          disabled={toggleMute.isPending}
          onClick={() =>
            toggleMute.mutate({
              id: card.id,
              muted: !isMuted,
              projectID: card.project_id,
            })
          }
          className={`relative inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border transition-colors focus:outline-none focus:ring-2 focus:ring-ring disabled:opacity-50 ${
            !isMuted
              ? "border-primary/80 bg-primary"
              : "border-line bg-muted"
          }`}
        >
          <span
            className={`pointer-events-none inline-block size-3.5 rounded-full bg-white shadow-xs transition-transform ${
              !isMuted ? "translate-x-4.5" : "translate-x-0.5"
            }`}
          />
        </button>
      </div>

      <CardSettings card={card} />

      {card.kind === "ongoing" && !checkinDisabled && detail?.last_checkin && (
        <div className="space-y-1.5 rounded-lg border border-line/50 bg-canvas/50 p-2.5 text-xs">
          <div className="flex items-center justify-between gap-2">
            <div className="text-[11px] font-medium text-muted-foreground">
              {t("最近巡检")}
            </div>
            {canAcknowledge && (
              <button
                type="button"
                disabled={acknowledgeMutation.isPending}
                onClick={() => acknowledgeMutation.mutate()}
                className="inline-flex h-6 shrink-0 cursor-pointer items-center gap-1 rounded-md bg-emerald-600 px-2 text-[11px] font-medium text-white shadow-2xs transition hover:bg-emerald-500 active:scale-95 disabled:opacity-50"
              >
                <Check className="size-3" />
                <span>{t("已确认")}</span>
              </button>
            )}
          </div>
          <div className="text-secondary-foreground leading-relaxed break-words">
            {detail.last_checkin.content || t("已记录")}
          </div>
        </div>
      )}

      {/* 来源讨论关联 */}
      {sourceDiscussion && (
        <button
          type="button"
          onClick={() => navigate(`/chat/${sourceDiscussion.project_id}/${sourceDiscussion.id}`)}
          className="flex w-full items-center justify-between rounded-lg border border-line bg-surface/60 p-2 text-left text-xs transition hover:bg-muted"
        >
          <div className="flex items-center gap-2 min-w-0 pr-2">
            <Link2 className="size-3.5 shrink-0 text-muted-foreground" />
            <span className="truncate font-medium text-foreground">{sourceDiscussion.title}</span>
          </div>
          <Badge variant="secondary" className="shrink-0 text-[10px]">
            {t("讨论")}
          </Badge>
        </button>
      )}

      {/* 讨论派生出的卡片列表；key 用独立前缀绑定 card.id，切换讨论卡时折叠状态仍会重置。
          注意：它与下面的 CardDeviceUsageSection 是同级兄弟，两处 key 必须互不相同。
          兄弟级共用同一个 key 时，父级每次重渲染都会漏掉条件区块的卸载，旧 DOM 子树残留并叠加，
          表现就是抽屉里「已派生卡片」整块重复出现多份。 */}
      {derivedCards.length > 0 && (
        <DerivedCardsSection
          key={`derived-${card.id}`}
          cards={derivedCards}
          onSelect={(dCard) =>
            navigate(
              (dCard.kind === "discussion" ? "/chat/" : "/cards/") +
                `${dCard.project_id}/${dCard.id}`,
            )
          }
        />
      )}

      {/* 任务进度 & Subtasks / 步骤列表 */}
      {task && (
        <div className="space-y-2.5 rounded-xl border border-line/60 bg-canvas/40 p-3">
          <div className="flex items-center justify-between gap-2 text-xs">
            <span className="flex items-center gap-1.5 shrink-0 font-medium text-foreground">
              <ListChecks className="size-3.5 shrink-0 text-primary" />
              <span>{t("任务进度")}</span>
            </span>
            <div className="flex items-center gap-1.5 shrink-0 whitespace-nowrap text-[11px] text-muted-foreground">
              <span
                className={`inline-block size-1.5 shrink-0 rounded-full ${
                  task.status === "completed" || task.status === "pass"
                    ? "bg-emerald-500"
                    : task.status === "failed" || task.status === "blocked"
                      ? "bg-destructive"
                      : "bg-sky-500"
                }`}
              />
              <span>
                {task.status && task.status in statusLabels
                  ? t(statusLabels[task.status as keyof typeof statusLabels])
                  : task.status || t("进行中")}
              </span>
              {totalSteps > 0 && (
                <span className="tabular-nums font-mono">
                  {completedSteps}/{totalSteps} ({progressRatio}%)
                </span>
              )}
            </div>
          </div>

          {showDistinctTaskTitle && (
            <div className="text-xs font-medium leading-snug text-foreground break-words">
              {task.title}
            </div>
          )}

          {totalSteps > 0 && (
            <div className="h-1.5 overflow-hidden rounded-full bg-muted">
              <div
                className={`h-full rounded-full transition-all duration-300 ${
                  task.status === "failed" || task.status === "blocked"
                    ? "bg-destructive"
                    : task.status === "completed" || task.status === "pass"
                      ? "bg-emerald-500"
                      : "bg-primary"
                }`}
                style={{ width: `${progressRatio}%` }}
              />
            </div>
          )}

          {normalizedCurrentStep && !currentStepMatchedInList && (
            <div className="rounded-lg bg-surface/80 px-2.5 py-1.5 text-xs leading-relaxed text-secondary-foreground break-words border border-line/40">
              <span className="text-faint">{t("当前步骤")}：</span>
              {normalizedCurrentStep}
            </div>
          )}

          {task.blocker && (
            <div className="flex items-start gap-1.5 rounded-lg bg-destructive/10 p-2 text-xs leading-relaxed text-destructive break-words">
              <AlertCircle className="size-3.5 shrink-0 mt-0.5" />
              <span>{task.blocker}</span>
            </div>
          )}

          {task.summary && (
            <div className="text-xs text-muted-foreground leading-relaxed break-words">
              {task.summary}
            </div>
          )}

          {!!task.steps?.length && (
            <ul className="space-y-1.5 pt-0.5">
              {task.steps.map((step, index) => {
                const isPassed = step.status === "completed" || step.status === "pass";
                const isFailed = step.status === "failed" || step.status === "blocked";
                const isInProgress =
                  step.status === "in_progress" ||
                  step.status === "active" ||
                  (!isPassed &&
                    !isFailed &&
                    Boolean(normalizedCurrentStep) &&
                    step.title.trim() === normalizedCurrentStep);

                return (
                  <li
                    key={`${index}:${step.title}`}
                    className={`flex items-start gap-2 rounded-lg px-2 py-1.5 text-xs leading-relaxed transition-colors ${
                      isInProgress
                        ? "bg-sky-500/10 text-foreground font-medium"
                        : isPassed
                          ? "text-muted-foreground"
                          : "text-secondary-foreground"
                    }`}
                  >
                    {isPassed ? (
                      <CheckCircle2 className="size-3.5 shrink-0 mt-0.5 text-emerald-500" />
                    ) : isFailed ? (
                      <AlertCircle className="size-3.5 shrink-0 mt-0.5 text-destructive" />
                    ) : isInProgress ? (
                      <Activity className="size-3.5 shrink-0 mt-0.5 text-sky-500 animate-pulse" />
                    ) : (
                      <Clock className="size-3.5 shrink-0 mt-0.5 text-faint" />
                    )}
                    <span className="min-w-0 flex-1 break-words">{step.title}</span>
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      )}

      {/* 卡片临时工具守卫白名单（仅存在生效白名单时展示，支持逐条撤销或清空） */}
      <CardToolWhitelistsSection
        cardID={card.id}
        onChanged={() => {
          if (onSync) void onSync();
        }}
      />

      {/* 卡片等待与定时自唤醒 */}
      <CardDeviceUsageSection key={`device-${card.id}`} cardID={card.id} />
      <CardWatchersSection
        cardID={card.id}
        onChanged={() => {
          if (onSync) void onSync();
        }}
      />

      {/* Ongoing 计划调度配置 */}
      {card.kind === "ongoing" && onSync && detail && (
        <div className="space-y-1.5 border-t border-line/60 pt-2">
          <div className="flex items-center gap-1.5 text-xs font-medium text-foreground">
            <Calendar className="size-3.5 text-muted-foreground" />
            <span>{t("执行计划")}</span>
          </div>
          <Suspense
            fallback={
              <div className="py-2">
                <Spinner />
              </div>
            }
          >
            <ScheduleEditor
              cardID={card.id}
              schedules={detail.schedules || []}
              ongoingState={detail.card.ongoing_state ?? card.ongoing_state}
              onChange={async () => {
                // 详情与计划侧栏使用不同缓存，增删改后一起刷新。
                await Promise.all([
                  onSync(),
                  queryClient.invalidateQueries({
                    queryKey: keys.schedules(card.project_id),
                  }),
                ]);
              }}
            />
          </Suspense>
        </div>
      )}
    </section>
  );
}
