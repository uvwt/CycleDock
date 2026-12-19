import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentType,
} from "react";
import {
  useLocation,
  useNavigate,
  useParams,
  useSearchParams,
} from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  AlertCircle,
  AlertTriangle,
  ArrowUpRight,
  CheckCircle2,
  ChevronRight,
  ClipboardCheck,
  LayoutGrid,
  LoaderCircle,
  MessageCircle,
  MessageSquare,
  RefreshCw,
  Search,
  ShieldAlert,
  Sparkles,
  X,
} from "lucide-react";
import { api } from "../../shared/api/client";
import { keys } from "../../app/query";
import { useProject } from "../../app/project-context";
import { Skeleton } from "../../shared/ui/components";
import {
  Sheet as SheetRoot,
  SheetContent,
  SheetHeader,
  SheetTitle,
} from "../../shared/ui/sheet";
import {
  formatOverviewUpdatedAt,
  overviewCardPath,
  overviewKindKey,
  overviewMessagePath,
  overviewStateNotice,
  overviewSummaryText,
} from "../../shared/lib/home-overview";
import type { Card, ProjectOverview } from "../../shared/api/types";
import {
  attemptStatusLabel,
  buildWorkbenchEntries,
  filterWorkbenchEntries,
  WORKBENCH_ITEM_GROUPS,
  workbenchGroupCounts,
  type WorkbenchEntry,
  type WorkbenchGroupId,
} from "./overview-workbench";

type GroupMeta = {
  labelKey: string;
  icon: ComponentType<{ className?: string }>;
  iconWrap: string;
  chip: string;
};

const GROUP_META: Record<WorkbenchGroupId, GroupMeta> = {
  all: {
    labelKey: "需要我处理",
    icon: LayoutGrid,
    iconWrap: "bg-muted text-muted-foreground",
    chip: "bg-muted text-muted-foreground",
  },
  critical: {
    labelKey: "异常",
    icon: AlertCircle,
    iconWrap: "bg-rose-500/12 text-rose-600 dark:text-rose-300",
    chip: "bg-rose-500/10 text-rose-700 dark:text-rose-300",
  },
  pending: {
    labelKey: "待确认",
    icon: ShieldAlert,
    iconWrap: "bg-orange-500/12 text-orange-600 dark:text-orange-300",
    chip: "bg-orange-500/10 text-orange-700 dark:text-orange-300",
  },
  review: {
    labelKey: "待验收",
    icon: ClipboardCheck,
    iconWrap: "bg-amber-500/12 text-amber-600 dark:text-amber-300",
    chip: "bg-amber-500/10 text-amber-700 dark:text-amber-300",
  },
  warning: {
    labelKey: "需留意",
    icon: AlertTriangle,
    iconWrap: "bg-amber-500/12 text-amber-600 dark:text-amber-300",
    chip: "bg-amber-500/10 text-amber-700 dark:text-amber-300",
  },
  new_reply: {
    labelKey: "新回复",
    icon: MessageSquare,
    iconWrap: "bg-sky-500/12 text-sky-600 dark:text-sky-300",
    chip: "bg-sky-500/10 text-sky-700 dark:text-sky-300",
  },
  routine: {
    labelKey: "例行正常",
    icon: CheckCircle2,
    iconWrap: "bg-emerald-500/12 text-emerald-600 dark:text-emerald-300",
    chip: "bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
  },
};

const GROUP_ORDER: WorkbenchGroupId[] = [
  "all",
  ...WORKBENCH_ITEM_GROUPS,
  "routine",
];

const HEALTH_LABEL: Record<string, string> = {
  healthy: "巡检正常",
  abnormal: "巡检异常",
  unknown: "巡检状态未知",
};

function isGroupID(value: string): value is WorkbenchGroupId {
  return (GROUP_ORDER as string[]).includes(value);
}

function useWideLayout() {
  const [wide, setWide] = useState(
    () =>
      typeof window !== "undefined" &&
      window.matchMedia("(min-width: 1280px)").matches,
  );
  useEffect(() => {
    const query = window.matchMedia("(min-width: 1280px)");
    const onChange = () => setWide(query.matches);
    onChange();
    query.addEventListener("change", onChange);
    return () => query.removeEventListener("change", onChange);
  }, []);
  return wide;
}

function entryMeta(entry: WorkbenchEntry): GroupMeta & { labelOverride?: string } {
  if (entry.group === "routine") {
    if (!entry.note) return { ...GROUP_META.routine, labelOverride: "巡检正常" };
    return { ...GROUP_META.routine, labelOverride: "进展" };
  }
  return GROUP_META[entry.group];
}

function entryLabelKey(entry: WorkbenchEntry): string {
  return entryMeta(entry).labelOverride || entryMeta(entry).labelKey;
}

function entryStatus(entry: WorkbenchEntry): string {
  return entry.group === "routine" ? "routine" : entry.group;
}

export default function OverviewPage() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const { projectID, projects } = useProject();
  const { projectID: pathProjectID } = useParams();
  const location = useLocation();
  const [searchParams, setSearchParams] = useSearchParams();
  const wide = useWideLayout();
  const listRef = useRef<HTMLDivElement>(null);

  // 直达根路径或切换项目后，把当前项目写回地址栏，刷新/分享都落在同一项目的工作台。
  useEffect(() => {
    if (!projectID || pathProjectID === projectID) return;
    navigate(
      `/overview/${encodeURIComponent(projectID)}${location.search}`,
      { replace: true },
    );
  }, [projectID, pathProjectID, navigate, location.search]);

  const groupParam = searchParams.get("group") || "all";
  const group: WorkbenchGroupId = isGroupID(groupParam) ? groupParam : "all";
  const query = searchParams.get("q") || "";
  const focusKey = searchParams.get("focus") || "";

  const projectName = useMemo(
    () => projects.find((project) => project.id === projectID)?.name || "",
    [projects, projectID],
  );

  const overview = useQuery({
    queryKey: keys.overview(projectID),
    queryFn: () => api.projectOverview(projectID),
    enabled: Boolean(projectID),
    refetchInterval: (result) => {
      const data = result.state.data as ProjectOverview | undefined;
      if (!data) return 15_000;
      if (data.refreshing || data.state === "generating") return 5_000;
      if (data.state === "outdated") return 10_000;
      return 20_000;
    },
  });
  const cards = useQuery({
    queryKey: keys.cards(projectID),
    queryFn: () => api.cards(projectID),
    enabled: Boolean(projectID),
  });

  const data = overview.data;
  const entries = useMemo(
    () => buildWorkbenchEntries(data, cards.data as Card[] | undefined),
    [data, cards.data],
  );
  const counts = useMemo(() => workbenchGroupCounts(entries), [entries]);
  const visible = useMemo(
    () => filterWorkbenchEntries(entries, group, query),
    [entries, group, query],
  );
  const focusEntry = useMemo(
    () => visible.find((entry) => entry.key === focusKey) || null,
    [visible, focusKey],
  );
  const previewEntry = focusEntry || (wide ? visible[0] || null : null);

  const updateParams = useCallback(
    (patch: Record<string, string | undefined>) => {
      const next = new URLSearchParams(searchParams);
      for (const [key, value] of Object.entries(patch)) {
        if (value) next.set(key, value);
        else next.delete(key);
      }
      setSearchParams(next, { replace: true });
    },
    [searchParams, setSearchParams],
  );

  function selectGroup(nextGroup: WorkbenchGroupId) {
    // 切换分组时清掉不属于新分组的高亮，列表回到顶部。
    updateParams({
      group: nextGroup === "all" ? undefined : nextGroup,
      focus: undefined,
    });
    if (listRef.current) listRef.current.scrollTop = 0;
  }

  function selectEntry(entry: WorkbenchEntry) {
    updateParams({ focus: entry.key });
  }

  function closeFocus() {
    updateParams({ focus: undefined });
  }

  const openCard = useCallback(
    (entry: WorkbenchEntry) => {
      navigate(overviewCardPath(projectID, entry.cardID, entry.cardKind));
    },
    [navigate, projectID],
  );
  const openMessage = useCallback(
    (entry: WorkbenchEntry) => {
      if (!entry.messageEventID) return;
      navigate(
        overviewMessagePath(
          projectID,
          entry.cardID,
          entry.cardKind,
          entry.messageEventID,
        ),
      );
    },
    [navigate, projectID],
  );

  // 从来源卡片返回时恢复列表滚动位置和筛选（筛选项本来就在 URL 里）。
  useEffect(() => {
    if (!projectID) return;
    const storageKey = `cycledock.overview.scroll:${projectID}`;
    const el = listRef.current;
    if (!el) return;
    try {
      const saved = Number(window.sessionStorage.getItem(storageKey) || "");
      if (Number.isFinite(saved) && saved > 0) el.scrollTop = saved;
    } catch {
      /* browsing without storage */
    }
    const onScroll = () => {
      try {
        window.sessionStorage.setItem(storageKey, String(el.scrollTop));
      } catch {
        /* browsing without storage */
      }
    };
    el.addEventListener("scroll", onScroll, { passive: true });
    return () => el.removeEventListener("scroll", onScroll);
  }, [projectID, Boolean(data), Boolean(cards.data), group]);

  if (overview.isPending) {
    return (
      <main
        data-testid="overview-workbench"
        className="flex h-full min-h-0 w-full flex-col overflow-hidden bg-canvas"
      >
        <div className="mx-auto w-full max-w-6xl space-y-4 px-4 py-6">
          <Skeleton className="h-7 w-32" />
          <Skeleton className="h-20 w-full rounded-2xl" />
          <div className="space-y-2">
            <Skeleton className="h-14 w-full rounded-xl" />
            <Skeleton className="h-14 w-full rounded-xl" />
            <Skeleton className="h-14 w-full rounded-xl" />
          </div>
        </div>
      </main>
    );
  }

  const notice = data ? overviewStateNotice(data) : null;
  const updatedText = formatOverviewUpdatedAt(data?.generated_at, t);
  const summaryText = data
    ? overviewSummaryText(data, t)
    : t("暂时取不到概要数据。");
  const summarySource = data?.summary_source === "ai" ? "ai" : "fallback";
  const refreshing = overview.isFetching || Boolean(data?.refreshing);

  return (
    <main
      data-testid="overview-workbench"
      data-state={data?.state || "loading"}
      className="flex h-full min-h-0 w-full flex-col overflow-hidden bg-canvas"
    >
      <div className="shrink-0 px-3 pt-3 sm:px-5 sm:pt-4">
        <div className="flex items-start justify-between gap-3">
          <div className="hidden min-w-0 sm:block">
            <h1 className="flex items-center gap-2 text-lg font-semibold tracking-tight text-heading">
              <Sparkles className="size-4 text-primary" />
              {t("工作台")}
            </h1>
            {projectName && (
              <p className="mt-0.5 truncate text-xs text-muted-foreground">
                {projectName}
              </p>
            )}
          </div>
          <div className="ml-auto flex shrink-0 items-center gap-1.5">
            {updatedText && (
              <span
                data-testid="overview-updated"
                className="hidden text-[11px] text-muted-foreground sm:inline"
              >
                {t("更新于 {{time}}", { time: updatedText })}
              </span>
            )}
            <button
              type="button"
              data-testid="overview-refresh"
              onClick={() => {
                void overview.refetch();
                void cards.refetch();
              }}
              title={t("刷新")}
              aria-label={t("刷新")}
              className="inline-flex size-8 items-center justify-center rounded-lg border border-line bg-surface text-muted-foreground shadow-xs transition hover:bg-muted hover:text-foreground"
            >
              <RefreshCw
                className={`size-4 ${refreshing ? "animate-spin" : ""}`}
              />
            </button>
            <button
              type="button"
              data-testid="overview-open-chat"
              onClick={() =>
                navigate(
                  projectID
                    ? `/chat?project=${encodeURIComponent(projectID)}`
                    : "/chat",
                )
              }
              className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-line bg-surface px-2.5 text-xs font-medium text-muted-foreground shadow-xs transition hover:bg-muted hover:text-foreground lg:hidden"
            >
              <MessageCircle className="size-3.5" />
              {t("聊天")}
            </button>
          </div>
        </div>

        <div
          data-testid="overview-summary"
          data-source={summarySource}
          className="mt-3 flex items-start gap-2.5 rounded-2xl border border-line/80 bg-surface px-3.5 py-3 shadow-2xs"
        >
          <Sparkles className="mt-0.5 size-4 shrink-0 text-primary" />
          <p className="min-w-0 flex-1 text-sm leading-relaxed font-medium text-heading">
            {summaryText}
          </p>
          <span
            className={`shrink-0 rounded-full px-2 py-0.5 text-[10px] font-medium ${
              summarySource === "ai"
                ? "bg-primary/10 text-primary"
                : "bg-muted text-muted-foreground"
            }`}
          >
            {summarySource === "ai" ? t("AI 摘要") : t("程序核实")}
          </span>
        </div>

        {notice && (
          <div
            data-testid="overview-status"
            data-tone={notice.tone}
            className={`mt-2 flex items-center gap-1.5 rounded-lg px-2.5 py-1.5 text-[11px] ${
              notice.tone === "warn"
                ? "bg-amber-500/10 text-amber-700 dark:text-amber-300"
                : "bg-muted/70 text-muted-foreground"
            }`}
          >
            {notice.spin && <LoaderCircle className="size-3 animate-spin" />}
            {t(notice.key)}
          </div>
        )}
      </div>

      <div
        data-testid="overview-group-chips"
        className="mt-3 flex shrink-0 gap-1.5 overflow-x-auto px-3 pb-1 sm:px-5 lg:hidden"
      >
        {GROUP_ORDER.map((id) => {
          const meta = GROUP_META[id];
          const active = group === id;
          return (
            <button
              key={id}
              type="button"
              data-testid="overview-group-chip"
              data-group={id}
              aria-pressed={active}
              onClick={() => selectGroup(id)}
              className={`inline-flex shrink-0 items-center gap-1 rounded-full border px-2.5 py-1 text-xs font-medium transition ${
                active
                  ? "border-primary/40 bg-primary/10 text-primary"
                  : "border-line bg-surface text-muted-foreground hover:text-foreground"
              }`}
            >
              <meta.icon className="size-3.5" />
              {t(meta.labelKey)}
              <span className="tabular-nums opacity-70">{counts[id]}</span>
            </button>
          );
        })}
      </div>

      <div className="grid min-h-0 flex-1 gap-4 px-3 pt-3 pb-3 sm:px-5 xl:grid-cols-[196px_minmax(0,1fr)_330px]">
        <nav
          aria-label={t("工作台分组")}
          className="hidden min-h-0 flex-col gap-0.5 overflow-y-auto xl:flex"
        >
          {GROUP_ORDER.map((id) => {
            const meta = GROUP_META[id];
            const active = group === id;
            return (
              <button
                key={id}
                type="button"
                data-testid="overview-group"
                data-group={id}
                aria-current={active ? "true" : undefined}
                onClick={() => selectGroup(id)}
                className={`flex items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-left text-[13px] transition ${
                  active
                    ? "bg-primary/10 font-semibold text-primary"
                    : "text-muted-foreground hover:bg-muted/70 hover:text-foreground"
                }`}
              >
                <span className="flex min-w-0 items-center gap-2">
                  <meta.icon className="size-3.5 shrink-0" />
                  <span className="truncate">{t(meta.labelKey)}</span>
                </span>
                <span className="shrink-0 text-[11px] tabular-nums opacity-70">
                  {counts[id]}
                </span>
              </button>
            );
          })}
        </nav>

        <section
          aria-label={t("事项列表")}
          className="flex min-h-0 min-w-0 flex-col"
        >
          <div className="flex shrink-0 items-center gap-2 pb-2">
            <label className="relative flex min-w-0 flex-1 items-center">
              <Search className="pointer-events-none absolute left-2.5 size-3.5 text-muted-foreground" />
              <input
                type="search"
                data-testid="overview-search"
                value={query}
                onChange={(event) =>
                  updateParams({ q: event.target.value || undefined })
                }
                placeholder={t("筛选标题或下一步")}
                className="h-8 w-full rounded-lg border border-line bg-surface pr-7 pl-8 text-xs text-heading placeholder:text-muted-foreground focus:border-primary/50 focus:outline-none"
              />
              {query && (
                <button
                  type="button"
                  aria-label={t("清空搜索")}
                  onClick={() => updateParams({ q: undefined })}
                  className="absolute right-2 text-muted-foreground hover:text-foreground"
                >
                  <X className="size-3.5" />
                </button>
              )}
            </label>
            <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">
              {t("{{count}} 项", { count: visible.length })}
            </span>
          </div>

          <div
            ref={listRef}
            data-testid="overview-list"
            className="scrollbar-thin min-h-0 flex-1 space-y-1 overflow-y-auto pr-0.5"
          >
            {visible.length === 0 && (
              <div
                data-testid="overview-empty"
                className="flex flex-col items-center justify-center gap-2 rounded-xl border border-dashed border-line px-4 py-10 text-center"
              >
                <p className="text-sm text-muted-foreground">
                  {query
                    ? t("没有匹配「{{query}}」的事项。", { query })
                    : group === "all"
                      ? t("现在没有需要你处理的事项。")
                      : group === "routine"
                        ? t("暂时没有例行正常或进展记录。")
                        : t("这一组暂时没有事项。")}
                </p>
                {query ? (
                  <button
                    type="button"
                    onClick={() => updateParams({ q: undefined })}
                    className="rounded-lg border border-line bg-surface px-2.5 py-1 text-xs font-medium text-muted-foreground hover:text-foreground"
                  >
                    {t("清空搜索")}
                  </button>
                ) : group !== "routine" && counts.routine > 0 ? (
                  <button
                    type="button"
                    onClick={() => selectGroup("routine")}
                    className="rounded-lg border border-line bg-surface px-2.5 py-1 text-xs font-medium text-muted-foreground hover:text-foreground"
                  >
                    {t("看例行正常 ({{count}})", { count: counts.routine })}
                  </button>
                ) : null}
              </div>
            )}
            {visible.map((entry) => {
              const meta = entryMeta(entry);
              const active = previewEntry?.key === entry.key;
              const updated = formatOverviewUpdatedAt(entry.updatedAt, t);
              const attempt = attemptStatusLabel(entry.attemptStatus);
              return (
                <button
                  key={entry.key}
                  type="button"
                  data-testid="overview-entry"
                  data-key={entry.key}
                  data-group={entry.group}
                  data-status={entryStatus(entry)}
                  aria-current={active ? "true" : undefined}
                  onClick={() => selectEntry(entry)}
                  className={`group flex w-full items-start gap-2.5 rounded-xl border px-2.5 py-2.5 text-left transition sm:px-3 ${
                    active
                      ? "border-primary/35 bg-primary/5 shadow-2xs"
                      : "border-line/60 bg-surface hover:border-line hover:bg-muted/40"
                  }`}
                >
                  <span
                    className={`mt-0.5 grid size-6 shrink-0 place-items-center rounded-lg ${meta.iconWrap}`}
                  >
                    <meta.icon className="size-3.5" />
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-sm font-medium text-heading">
                      {entry.title}
                    </span>
                    <span className="mt-1 flex flex-wrap items-center gap-x-1.5 gap-y-1 text-[11px] text-muted-foreground">
                      <span
                        className={`rounded-full px-1.5 py-px text-[10px] font-medium ${meta.chip}`}
                      >
                        {t(entryLabelKey(entry))}
                      </span>
                      <span>{t(overviewKindKey(entry.cardKind))}</span>
                      {updated && (
                        <>
                          <span className="opacity-40">·</span>
                          <span>{updated}</span>
                        </>
                      )}
                      {attempt && (
                        <span className="inline-flex items-center gap-1 rounded-full bg-indigo-500/10 px-1.5 py-px text-[10px] font-medium text-indigo-600 dark:text-indigo-300">
                          <LoaderCircle className="size-2.5 animate-spin" />
                          {t(attempt)}
                        </span>
                      )}
                      {entry.pendingApprovals > 0 && (
                        <span className="rounded-full bg-orange-500/10 px-1.5 py-px text-[10px] font-medium text-orange-700 dark:text-orange-300">
                          {t("{{count}} 待人工确认", {
                            count: entry.pendingApprovals,
                          })}
                        </span>
                      )}
                    </span>
                  </span>
                  <ChevronRight className="mt-1 size-4 shrink-0 text-muted-foreground/50 transition group-hover:translate-x-0.5 group-hover:text-foreground" />
                </button>
              );
            })}
          </div>
        </section>

        {wide && (
          <aside
            aria-label={t("事项预览")}
            className="hidden min-h-0 overflow-y-auto xl:block"
          >
            <div className="rounded-2xl border border-line/80 bg-surface p-4 shadow-2xs">
              {previewEntry ? (
                <PreviewContent
                  entry={previewEntry}
                  onOpenCard={openCard}
                  onOpenMessage={openMessage}
                />
              ) : (
                <p className="py-10 text-center text-xs text-muted-foreground">
                  {t("选一项查看详情")}
                </p>
              )}
            </div>
          </aside>
        )}
      </div>

      {!wide && (
        <SheetRoot
          open={Boolean(focusEntry)}
          onOpenChange={(open) => {
            if (!open) closeFocus();
          }}
        >
          <SheetContent
            side="bottom"
            data-testid="overview-preview-sheet"
            className="max-h-[78vh] overflow-y-auto rounded-t-2xl border-t border-line bg-surface px-4 pt-4 pb-[max(1rem,env(safe-area-inset-bottom,0px))]"
          >
            <SheetHeader className="sr-only">
              <SheetTitle>{t("事项预览")}</SheetTitle>
            </SheetHeader>
            {focusEntry && (
              <PreviewContent
                entry={focusEntry}
                onOpenCard={openCard}
                onOpenMessage={openMessage}
              />
            )}
          </SheetContent>
        </SheetRoot>
      )}
    </main>
  );
}

function PreviewContent({
  entry,
  onOpenCard,
  onOpenMessage,
}: {
  entry: WorkbenchEntry;
  onOpenCard: (entry: WorkbenchEntry) => void;
  onOpenMessage: (entry: WorkbenchEntry) => void;
}) {
  const { t } = useTranslation();
  const meta = entryMeta(entry);
  const updated = formatOverviewUpdatedAt(entry.updatedAt, t);
  const attempt = attemptStatusLabel(entry.attemptStatus);
  const started = formatOverviewUpdatedAt(entry.attemptStartedAt, t);
  const health = HEALTH_LABEL[entry.health] || "";
  const hasMeta =
    Boolean(updated) || Boolean(attempt) || entry.pendingApprovals > 0 || Boolean(health);

  return (
    <div data-testid="overview-preview" data-key={entry.key}>
      <div className="flex flex-wrap items-center gap-1.5">
        <span
          className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium ${meta.chip}`}
        >
          <meta.icon className="size-3" />
          {t(entryLabelKey(entry))}
        </span>
        <span className="text-[11px] text-muted-foreground">
          {t(overviewKindKey(entry.cardKind))}
        </span>
        <span className="ml-auto rounded-full bg-muted px-2 py-0.5 text-[10px] font-medium text-muted-foreground">
          {entry.aiRefined ? t("AI 整理") : t("程序核实")}
        </span>
      </div>

      <h2
        data-testid="overview-preview-title"
        className="mt-2.5 text-[15px] leading-snug font-semibold text-heading"
      >
        {entry.title}
      </h2>

      {(entry.nextStep || entry.note) && (
        <p
          data-testid="overview-preview-next"
          className="mt-1.5 text-[13px] leading-relaxed text-muted-foreground"
        >
          {entry.nextStep || entry.note}
        </p>
      )}

      {hasMeta && (
        <dl className="mt-3 grid grid-cols-2 gap-2 text-[11px]">
          {updated && (
            <div className="rounded-lg bg-muted/60 px-2.5 py-1.5">
              <dt className="text-muted-foreground">{t("最近更新")}</dt>
              <dd className="mt-0.5 font-medium text-heading">{updated}</dd>
            </div>
          )}
          {attempt && (
            <div className="rounded-lg bg-indigo-500/10 px-2.5 py-1.5">
              <dt className="text-indigo-600/80 dark:text-indigo-300/80">
                {t("当前执行")}
              </dt>
              <dd className="mt-0.5 font-medium text-indigo-700 dark:text-indigo-300">
                {t(attempt)}
                {started ? ` · ${t("{{time}} 开始", { time: started })}` : ""}
              </dd>
            </div>
          )}
          {entry.pendingApprovals > 0 && (
            <div className="rounded-lg bg-orange-500/10 px-2.5 py-1.5">
              <dt className="text-orange-700/80 dark:text-orange-300/80">
                {t("待人工确认")}
              </dt>
              <dd className="mt-0.5 font-medium text-orange-700 dark:text-orange-300">
                {t("{{count}} 个工具调用", { count: entry.pendingApprovals })}
              </dd>
            </div>
          )}
          {health && (
            <div className="rounded-lg bg-emerald-500/10 px-2.5 py-1.5">
              <dt className="text-emerald-700/80 dark:text-emerald-300/80">
                {t("最近巡检")}
              </dt>
              <dd className="mt-0.5 font-medium text-emerald-700 dark:text-emerald-300">
                {t(health)}
              </dd>
            </div>
          )}
        </dl>
      )}

      <div className="mt-3.5 flex flex-wrap gap-2">
        <button
          type="button"
          data-testid="overview-preview-open"
          onClick={() => onOpenCard(entry)}
          className="inline-flex h-9 flex-1 items-center justify-center gap-1.5 rounded-lg bg-primary px-3 text-xs font-semibold text-primary-foreground shadow-xs transition hover:opacity-90"
        >
          {t("打开卡片")}
          <ArrowUpRight className="size-3.5" />
        </button>
        {entry.messageEventID && (
          <button
            type="button"
            data-testid="overview-preview-message"
            onClick={() => onOpenMessage(entry)}
            className="inline-flex h-9 items-center justify-center gap-1.5 rounded-lg border border-line bg-surface px-3 text-xs font-medium text-heading transition hover:bg-muted"
          >
            {t("定位来源消息")}
          </button>
        )}
      </div>
    </div>
  );
}
