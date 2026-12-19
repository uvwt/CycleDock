import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  AlertCircle,
  AlertTriangle,
  ArrowUpRight,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  ClipboardCheck,
  Clock,
  MessageSquare,
  RefreshCw,
  ShieldAlert,
  Sparkles,
} from "lucide-react";
import { api } from "../../shared/api/client";
import { keys } from "../../app/query";
import { Skeleton } from "../../shared/ui/components";
import {
  formatOverviewUpdatedAt,
  overviewCardPath,
  overviewKindKey,
  overviewItemStatus,
  overviewMessagePath,
  overviewRoutineCount,
  overviewStateNotice,
  overviewSummaryText,
  type OverviewItemTone,
} from "../../shared/lib/home-overview";
import type {
  CardKind,
  ProjectOverview,
  ProjectOverviewItem,
} from "../../shared/api/types";

const TONE_VISUAL: Record<
  OverviewItemTone,
  { icon: typeof AlertCircle; iconWrap: string; chip: string }
> = {
  critical: {
    icon: AlertCircle,
    iconWrap: "bg-rose-500/12 text-rose-600 dark:text-rose-300",
    chip: "bg-rose-500/10 text-rose-700 dark:text-rose-300",
  },
  warning: {
    icon: AlertTriangle,
    iconWrap: "bg-amber-500/12 text-amber-600 dark:text-amber-300",
    chip: "bg-amber-500/10 text-amber-700 dark:text-amber-300",
  },
  pending: {
    icon: ShieldAlert,
    iconWrap: "bg-orange-500/12 text-orange-600 dark:text-orange-300",
    chip: "bg-orange-500/10 text-orange-700 dark:text-orange-300",
  },
  review: {
    icon: ClipboardCheck,
    iconWrap: "bg-amber-500/12 text-amber-600 dark:text-amber-300",
    chip: "bg-amber-500/10 text-amber-700 dark:text-amber-300",
  },
  reply: {
    icon: MessageSquare,
    iconWrap: "bg-sky-500/12 text-sky-600 dark:text-sky-300",
    chip: "bg-sky-500/10 text-sky-700 dark:text-sky-300",
  },
  muted: {
    icon: MessageSquare,
    iconWrap: "bg-muted text-muted-foreground",
    chip: "bg-muted text-muted-foreground",
  },
};

export function HomeOverview({
  projectID,
  onOpenCard,
  onOpenMessage,
}: {
  projectID: string;
  onOpenCard: (cardID: string, kind: CardKind) => void;
  onOpenMessage: (cardID: string, kind: CardKind, eventID: string) => void;
}) {
  const { t } = useTranslation();
  const [expandedKey, setExpandedKey] = useState<string | null>(null);

  const overview = useQuery({
    queryKey: keys.overview(projectID),
    queryFn: () => api.projectOverview(projectID),
    enabled: Boolean(projectID),
    // 后台聚合节奏由服务端配置；生成中/过期时加快前端轮询，稳定后放慢。
    refetchInterval: (query) => {
      const data = query.state.data as ProjectOverview | undefined;
      if (!data) return 15_000;
      if (data.refreshing || data.state === "generating") return 5_000;
      if (data.state === "outdated") return 10_000;
      return 20_000;
    },
  });

  const data = overview.data;
  const items = useMemo(() => data?.items ?? [], [data]);
  const routine = data?.routine;
  const routineCount = data ? overviewRoutineCount(data) : 0;

  if (overview.isPending) {
    return (
      <section
        aria-label={t("AI 概要")}
        data-testid="home-overview"
        className="w-full space-y-2.5"
      >
        <div className="flex items-center gap-2 px-1">
          <Sparkles className="size-3.5 text-primary" />
          <span className="text-xs font-semibold text-muted-foreground">
            {t("AI 概要")}
          </span>
        </div>
        <Skeleton className="h-4 w-3/4" />
        <Skeleton className="h-16 w-full rounded-xl" />
        <Skeleton className="h-16 w-full rounded-xl" />
      </section>
    );
  }

  if (overview.isError && !data) {
    return (
      <section
        aria-label={t("AI 概要")}
        data-testid="home-overview"
        className="w-full"
      >
        <div className="flex items-center justify-between gap-2 rounded-xl border border-rose-500/25 bg-rose-500/[0.04] px-3 py-2 text-xs text-rose-700 dark:text-rose-300">
          <span className="inline-flex items-center gap-1.5">
            <AlertCircle className="size-3.5" />
            {t("概要加载失败")}
          </span>
          <button
            type="button"
            onClick={() => void overview.refetch()}
            className="rounded-md px-1.5 py-0.5 font-medium underline-offset-2 hover:underline"
          >
            {t("重试")}
          </button>
        </div>
      </section>
    );
  }

  if (!data) return null;

  const notice = overviewStateNotice(data);
  const summaryText = overviewSummaryText(data, t);
  const updatedLabel = formatOverviewUpdatedAt(data.generated_at, t);

  return (
    <section
      aria-label={t("AI 概要")}
      data-testid="home-overview"
      data-state={data.state}
      data-items={items.length}
      className="w-full space-y-2.5"
    >
      <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1 px-1">
        <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-muted-foreground">
          <Sparkles className="size-3.5 text-primary" />
          {t("AI 概要")}
        </span>
        <span className="flex flex-wrap items-center justify-end gap-x-2 gap-y-1 text-[11px] text-muted-foreground">
          {notice && (
            <span
              data-testid="home-overview-status"
              className={`inline-flex items-center gap-1 ${
                notice.tone === "warn"
                  ? "text-amber-700 dark:text-amber-300"
                  : "text-muted-foreground"
              }`}
            >
              {notice.spin ? (
                <RefreshCw className="size-3 animate-spin" />
              ) : (
                <Clock className="size-3" />
              )}
              {t(notice.key)}
            </span>
          )}
          {updatedLabel && (
            <span data-testid="home-overview-updated" className="shrink-0">
              {t("更新于 {{time}}", { time: updatedLabel })}
            </span>
          )}
        </span>
      </div>

      <p
        data-testid="home-overview-summary"
        className="px-1 text-[15px] font-medium leading-relaxed text-heading sm:text-base"
      >
        {summaryText}
      </p>

      {items.length > 0 ? (
        <ul className="w-full space-y-2">
          {items.map((item) => (
            <OverviewItemRow
              key={item.key}
              item={item}
              expanded={expandedKey === item.key}
              onToggleDetails={() =>
                setExpandedKey(expandedKey === item.key ? null : item.key)
              }
              onOpenCard={() => onOpenCard(item.card_id, item.card_kind)}
              onOpenMessage={() => {
                if (item.message_event_id) {
                  onOpenMessage(
                    item.card_id,
                    item.card_kind,
                    item.message_event_id,
                  );
                }
              }}
              projectID={projectID}
            />
          ))}
        </ul>
      ) : (
        <div
          data-testid="home-overview-empty"
          className="flex items-center gap-2.5 rounded-xl border border-line bg-muted/20 px-3 py-3 sm:px-3.5"
        >
          <CheckCircle2 className="size-4 shrink-0 text-emerald-500" />
          <div className="min-w-0">
            <p className="text-sm font-medium text-heading">
              {t("现在没有需要你处理的事")}
            </p>
            <p className="text-xs text-muted-foreground">
              {t("例行正常与进展会收在下方折叠区。")}
            </p>
          </div>
        </div>
      )}

      {routineCount > 0 && (
        <details
          data-testid="home-overview-routine"
          className="group rounded-xl border border-line/80 bg-muted/15 px-3 py-2 sm:px-3.5"
        >
          <summary className="flex cursor-pointer list-none items-center justify-between gap-2 text-xs font-medium text-muted-foreground [&::-webkit-details-marker]:hidden">
            <span>
              {t("例行正常与进展（{{count}}）", { count: routineCount })}
            </span>
            <ChevronDown className="size-3.5 shrink-0 transition group-open:rotate-180" />
          </summary>
          <ul className="mt-2 space-y-1">
            {(routine?.notes ?? []).map((note) => (
              <li key={`note-${note.card_id}`}>
                <button
                  type="button"
                  onClick={() => onOpenCard(note.card_id, note.card_kind)}
                  className="flex w-full items-start gap-2 rounded-lg px-1 py-1 text-left text-xs text-muted-foreground transition hover:bg-muted/40 hover:text-foreground"
                >
                  <span className="mt-1.5 size-1.5 shrink-0 rounded-full bg-sky-500/70" />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate font-medium text-foreground/80">
                      {note.title}
                    </span>
                    <span className="block text-[11px] leading-relaxed text-muted-foreground">
                      {note.note}
                    </span>
                  </span>
                </button>
              </li>
            ))}
            {(routine?.healthy_ongoings ?? []).map((ongoing) => (
              <li key={`healthy-${ongoing.card_id}`}>
                <button
                  type="button"
                  onClick={() => onOpenCard(ongoing.card_id, "ongoing")}
                  className="flex w-full items-center gap-2 rounded-lg px-1 py-1 text-left text-xs text-muted-foreground transition hover:bg-muted/40 hover:text-foreground"
                >
                  <CheckCircle2 className="size-3 shrink-0 text-emerald-500/80" />
                  <span className="min-w-0 flex-1 truncate">
                    {ongoing.title}
                  </span>
                  <span className="shrink-0 text-[10px] text-muted-foreground/80">
                    {t("巡检正常")}
                  </span>
                </button>
              </li>
            ))}
          </ul>
        </details>
      )}
    </section>
  );
}

function OverviewItemRow({
  item,
  expanded,
  onToggleDetails,
  onOpenCard,
  onOpenMessage,
  projectID,
}: {
  item: ProjectOverviewItem;
  expanded: boolean;
  onToggleDetails: () => void;
  onOpenCard: () => void;
  onOpenMessage: () => void;
  projectID: string;
}) {
  const { t } = useTranslation();
  const status = overviewItemStatus(item.status);
  const visual = TONE_VISUAL[status.tone];
  const Icon = visual.icon;
  // 入口与详情按钮共用同一目标：有来源消息去原消息，否则回对应卡片。
  const targetPath = item.message_event_id
    ? overviewMessagePath(
        projectID,
        item.card_id,
        item.card_kind,
        item.message_event_id,
      )
    : overviewCardPath(projectID, item.card_id, item.card_kind);
  const openTarget = item.message_event_id ? onOpenMessage : onOpenCard;

  return (
    <li
      data-testid="home-overview-item"
      data-status={item.status}
      data-urgency={item.urgency}
      data-card-id={item.card_id}
      data-target={targetPath}
      className="group relative overflow-hidden rounded-xl border border-line bg-surface transition hover:border-primary/35 hover:shadow-xs"
    >
      {/* 整行可点：透明按钮铺满卡片，内容层不拦截点击，只有「详情」按钮单独可点。 */}
      <button
        type="button"
        onClick={openTarget}
        aria-label={`${item.title} · ${item.next_step}`}
        className="absolute inset-0 z-0 cursor-pointer"
      />
      <div className="pointer-events-none relative flex items-start gap-2.5 px-3 py-2.5 sm:px-3.5">
        <span
          className={`mt-0.5 inline-flex size-7 shrink-0 items-center justify-center rounded-lg ${visual.iconWrap}`}
        >
          <Icon className="size-4" />
        </span>
        <span className="min-w-0 flex-1">
          <span className="block text-pretty text-sm font-medium leading-snug text-heading">
            {item.title}
          </span>
          <span className="mt-0.5 block text-pretty text-xs leading-relaxed text-muted-foreground">
            {item.next_step}
          </span>
          <span className="mt-1.5 flex items-center gap-1.5 pr-12">
            <span
              className={`rounded-full px-1.5 py-0.5 text-[10px] font-semibold ${visual.chip}`}
            >
              {t(status.labelKey)}
            </span>
            <span className="text-[10px] font-medium text-muted-foreground">
              {t(overviewKindKey(item.card_kind))}
            </span>
          </span>
        </span>
        <ChevronRight className="mt-1 size-4 shrink-0 text-muted-foreground/60 transition group-hover:text-primary" />
        <button
          type="button"
          aria-expanded={expanded}
          onClick={onToggleDetails}
          className="pointer-events-auto absolute right-2 bottom-1.5 z-10 inline-flex cursor-pointer items-center gap-0.5 rounded-md px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground transition hover:bg-muted/60 hover:text-foreground"
        >
          {expanded ? t("收起详情") : t("详情")}
          <ChevronDown
            className={`size-3 transition ${expanded ? "rotate-180" : ""}`}
          />
        </button>
      </div>
      {expanded ? (
        <div
          data-testid="home-overview-item-details"
          className="relative z-10 flex items-center justify-between gap-2 border-t border-line/70 bg-muted/20 px-3 py-1.5 sm:px-3.5"
        >
          <span className="truncate text-[11px] text-muted-foreground">
            {t("来源：{{kind}} · {{source}}", {
              kind: t(overviewKindKey(item.card_kind)),
              source: item.ai_refined ? t("AI 整理") : t("程序核实"),
            })}
          </span>
          <button
            type="button"
            onClick={openTarget}
            className="inline-flex shrink-0 items-center gap-1 text-[11px] font-medium text-primary hover:underline"
          >
            {item.message_event_id ? t("回到原消息") : t("打开卡片")}
            <ArrowUpRight className="size-3" />
          </button>
        </div>
      ) : null}
    </li>
  );
}
