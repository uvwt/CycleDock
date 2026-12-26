import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ComponentType,
} from "react";
import { Link, useLocation, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Activity,
  AlertCircle,
  AlertTriangle,
  BadgeCheck,
  CheckCircle2,
  ChevronRight,
  ClipboardCheck,
  Gauge,
  LayoutGrid,
  LoaderCircle,
  PauseCircle,
  MessageCircle,
  MessageSquare,
  PowerOff,
  RefreshCw,
  Search,
  ShieldAlert,
  Sparkles,
  X,
} from "lucide-react";
import { APIError, api } from "../../shared/api/client";
import { keys } from "../../app/query";
import { useProject } from "../../app/project-context";
import { Skeleton } from "../../shared/ui/components";
import { useSwipeUpGesture } from "../../shared/lib/useSwipeGesture";
import { useNarrowViewport } from "../../shared/lib/useNarrowViewport";
import { DiscussionStartComposer } from "../chat/DiscussionStartComposer";
import {
  attemptStatusLabel,
  formatOverviewUpdatedAt,
  overviewCardPath,
  overviewKindKey,
  overviewMessagePath,
  overviewRefreshBusy,
  overviewRefreshFailureNotice,
  overviewStateNotice,
  overviewStatusMeta,
  overviewSummaryText,
} from "../../shared/lib/home-overview";
import type {
  OverviewCounts,
  OverviewHeight,
  OverviewMetric,
  OverviewProgress,
  OverviewWidth,
  ProjectOverview,
} from "../../shared/api/types";
import {
  buildResultSections,
  COMPONENT_REGISTRY,
  filterWorkbenchEntries,
  isOverviewComponent,
  resolveWorkbench,
  WORKBENCH_BUCKET_LABEL,
  WORKBENCH_GROUP_ORDER,
  workbenchGroupCounts,
  type WorkbenchAssessment,
  type WorkbenchAssessmentEntry,
  type WorkbenchEntry,
  type WorkbenchEvidence,
  type WorkbenchGroupId,
  type WorkbenchSection,
} from "./overview-workbench";
import {
  parseMarkdown,
  parseMarkdownInline,
  type MarkdownBlock,
  type MarkdownInline,
} from "./overview-markdown";

type GroupMeta = {
  icon: ComponentType<{ className?: string }>;
  iconWrap: string;
  chip: string;
};

const BUCKET_META: Record<WorkbenchGroupId, GroupMeta> = {
  all: {
    icon: LayoutGrid,
    iconWrap: "bg-muted text-muted-foreground",
    chip: "bg-muted text-muted-foreground",
  },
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
  new_reply: {
    icon: MessageSquare,
    iconWrap: "bg-sky-500/12 text-sky-600 dark:text-sky-300",
    chip: "bg-sky-500/10 text-sky-700 dark:text-sky-300",
  },
  checkin: {
    icon: Gauge,
    iconWrap: "bg-violet-500/12 text-violet-600 dark:text-violet-300",
    chip: "bg-violet-500/10 text-violet-700 dark:text-violet-300",
  },
  running: {
    icon: Activity,
    iconWrap: "bg-indigo-500/12 text-indigo-600 dark:text-indigo-300",
    chip: "bg-indigo-500/10 text-indigo-700 dark:text-indigo-300",
  },
  routine: {
    icon: CheckCircle2,
    iconWrap: "bg-emerald-500/12 text-emerald-600 dark:text-emerald-300",
    chip: "bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
  },
};

const STATUS_STYLE: Record<string, string> = {
  critical: "bg-rose-500/10 text-rose-700 dark:text-rose-300",
  warning: "bg-amber-500/10 text-amber-700 dark:text-amber-300",
  acknowledged: "bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
  pending: "bg-orange-500/10 text-orange-700 dark:text-orange-300",
  review: "bg-amber-500/10 text-amber-700 dark:text-amber-300",
  new_reply: "bg-sky-500/10 text-sky-700 dark:text-sky-300",
  running: "bg-indigo-500/10 text-indigo-700 dark:text-indigo-300",
  queued: "bg-indigo-500/10 text-indigo-700 dark:text-indigo-300",
  healthy: "bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
  disabled: "bg-muted text-muted-foreground",
  unknown: "bg-muted text-muted-foreground",
  note: "bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
};

function statusStyle(status: string): string {
  return STATUS_STYLE[status] || "bg-muted text-muted-foreground";
}

const STATUS_ICON: Record<string, ComponentType<{ className?: string }>> = {
  critical: AlertCircle,
  warning: AlertTriangle,
  acknowledged: BadgeCheck,
  pending: ShieldAlert,
  review: ClipboardCheck,
  new_reply: MessageSquare,
  running: Activity,
  queued: Activity,
  healthy: CheckCircle2,
  disabled: PowerOff,
  unknown: Gauge,
  note: CheckCircle2,
};

function isGroupID(value: string): value is WorkbenchGroupId {
  return (WORKBENCH_GROUP_ORDER as string[]).includes(value) ? true : false;
}

const COUNT_CHIPS: Array<{ key: keyof OverviewCounts; label: string; tone: string }> = [
  { key: "critical", label: "巡检异常", tone: "text-rose-600 dark:text-rose-300" },
  { key: "warning", label: "需留意", tone: "text-amber-600 dark:text-amber-300" },
  { key: "pending_approvals", label: "待审批", tone: "text-orange-600 dark:text-orange-300" },
  { key: "review", label: "待验收", tone: "text-amber-600 dark:text-amber-300" },
  { key: "new_replies", label: "新回复", tone: "text-sky-600 dark:text-sky-300" },
  { key: "running", label: "运行中", tone: "text-indigo-600 dark:text-indigo-300" },
  { key: "checkin_total", label: "巡检任务", tone: "text-violet-600 dark:text-violet-300" },
  { key: "routine_healthy", label: "例行正常", tone: "text-emerald-600 dark:text-emerald-300" },
];

function countValue(counts: OverviewCounts, key: keyof OverviewCounts): number {
  const value = counts[key];
  return Number.isFinite(value) ? value : 0;
}

export default function OverviewPage() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const { projectID, projects } = useProject();
  const { projectID: pathProjectID } = useParams();
  const location = useLocation();
  const [searchParams, setSearchParams] = useSearchParams();
  const listRef = useRef<HTMLDivElement>(null);

  // 直达根路径或切换项目后，把当前项目写回地址栏，刷新/分享都落在同一项目的工作台。
  useEffect(() => {
    if (!projectID || pathProjectID === projectID) return;
    navigate(`/overview/${encodeURIComponent(projectID)}${location.search}`, {
      replace: true,
    });
  }, [projectID, pathProjectID, navigate, location.search]);

  const groupParam = searchParams.get("group") || "all";
  const group: WorkbenchGroupId = isGroupID(groupParam) ? groupParam : "all";
  const query = searchParams.get("q") || "";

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
      // 有真实生成在途时必须更快跟上，页面才能在生成结束后立刻解除忙态。
      if (data.refresh?.in_flight) return 2_000;
      if (data.refreshing || data.state === "generating") return 5_000;
      if (data.state === "outdated") return 10_000;
      return 20_000;
    },
  });

  const data = overview.data as ProjectOverview | undefined;
  const model = useMemo(() => resolveWorkbench(data), [data]);
  const groupCounts = useMemo(() => workbenchGroupCounts(model.entries), [model.entries]);
  const visibleEntries = useMemo(
    () => filterWorkbenchEntries(model.entries, group, query),
    [model.entries, group, query],
  );
  // 默认视图是正文精选：判断里已经讲清楚的事项不再逐条重复。
  // 一旦切分组或输入关键词，就改用完整事项目录里的命中结果——被判断引用过的事项
  // 同样要能看见、能打开；清空搜索或切回「全部」就回到默认精选视图。
  const filtering = group !== "all" || query.trim().length > 0;
  const visibleSections = useMemo(
    () => (filtering ? buildResultSections(visibleEntries) : model.sections),
    [filtering, visibleEntries, model.sections],
  );
  // 模型指定的摆放：相邻两个 half 区块并排成两栏（窄屏自动降为单栏），其余整行。
  const sectionRows = useMemo(() => {
    const rows: WorkbenchSection[][] = [];
    for (const section of visibleSections) {
      const last = rows[rows.length - 1];
      if (section.width === "half" && last && last.length === 1 && last[0].width === "half") {
        last.push(section);
        continue;
      }
      rows.push([section]);
    }
    return rows;
  }, [visibleSections]);
  const hasAnyEntries = model.entries.length > 0;
  const hasData = Boolean(data);

  // 手机端输入区只在窄屏挂载：md:hidden 的隐藏组件在桌面仍会挂载并跑草稿读写副作用，
  // 这里按与 md 断点一致的窄屏判定决定是否渲染整块手机输入栏。
  const mountMobileComposer = useNarrowViewport();

  // 手机端输入区上滑手势：唤起已在 Shell 挂载的快速切卡面板，不新开第二套抽屉或按钮。
  const composerDockRef = useSwipeUpGesture<HTMLDivElement>({
    onSwipeUp: () => {
      window.dispatchEvent(new CustomEvent("cycledock:open-quick-switcher"));
    },
  });

  // 手动刷新是显式写操作：POST 只负责受理，真实忙态来自服务端租约（refresh.in_flight）。
  // 不能拿 refreshing 当在途状态——那只表示「按规则应该生成一次」。
  const [pendingProject, setPendingProject] = useState<string | null>(null);
  const [refreshError, setRefreshError] = useState<{
    projectID: string;
    code: string;
  } | null>(null);
  const refreshing = pendingProject === projectID || (data ? overviewRefreshBusy(data) : false);

  async function triggerRefresh() {
    if (!projectID) return;
    setPendingProject(projectID);
    setRefreshError(null);
    try {
      await api.refreshProjectOverview(projectID);
    } catch (error) {
      // 无模型、无权限或请求失败都要明确说出来，不能让按钮看起来「点了没反应」。
      setRefreshError({
        projectID,
        code: error instanceof APIError ? error.code : "request_failed",
      });
    } finally {
      // 忙态保持到这次回读落地：否则在轮询追上「在途」之前，按钮会闪一下又恢复可用。
      void overview.refetch().finally(() => setPendingProject(null));
    }
  }

  // 失败反馈优先用本次点击的结果，回落到服务端记录的上一次尝试结果；
  // 两者都只取错误码大类，不带原始错误文本或模型输出。
  let refreshFailureText = "";
  if (refreshError && refreshError.projectID === projectID) {
    refreshFailureText =
      refreshError.code === "overview_no_model"
        ? t("当前工作区没有可用的模型，无法生成 AI 概要。")
        : t("刷新失败，请稍后再试。");
  } else if (data) {
    refreshFailureText = overviewRefreshFailureNotice(data, t);
  }

  const updateParams = useCallback(
    (patch: Record<string, string | undefined>) => {
      // 用函数式更新基于最新参数合并，连续切换分组/输入搜索时不会互相覆盖。
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          for (const [key, value] of Object.entries(patch)) {
            if (value) next.set(key, value);
            else next.delete(key);
          }
          return next;
        },
        { replace: true },
      );
    },
    [setSearchParams],
  );

  function selectGroup(nextGroup: WorkbenchGroupId) {
    updateParams({
      group: nextGroup === "all" ? undefined : nextGroup,
    });
    if (listRef.current) listRef.current.scrollTop = 0;
  }

  const openCard = useCallback(
    (entry: WorkbenchEntry) => {
      if (!entry.cardID || !entry.cardKind) return;
      navigate(overviewCardPath(projectID, entry.cardID, entry.cardKind));
    },
    [navigate, projectID],
  );
  const openMessage = useCallback(
    (entry: WorkbenchEntry) => {
      if (!entry.messageEventID || !entry.cardID || !entry.cardKind) return;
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
  // 判断 Evidence 的原卡入口：带消息事件时直达消息，否则打开卡片。
  const openEvidence = useCallback(
    (evidence: WorkbenchEvidence) => {
      if (!evidence.cardID || !evidence.cardKind) return;
      if (evidence.messageEventID) {
        navigate(
          overviewMessagePath(
            projectID,
            evidence.cardID,
            evidence.cardKind,
            evidence.messageEventID,
          ),
        );
        return;
      }
      navigate(overviewCardPath(projectID, evidence.cardID, evidence.cardKind));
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
  }, [projectID, hasData, group]);

  if (overview.isPending) {
    return (
      <main
        data-testid="overview-workbench"
        className="flex h-full min-h-0 w-full flex-col overflow-hidden bg-canvas"
      >
        <div className="mx-auto w-full max-w-6xl space-y-4 px-4 py-6">
          <Skeleton className="h-7 w-32" />
          <Skeleton className="h-24 w-full rounded-2xl" />
          <div className="space-y-2">
            <Skeleton className="h-14 w-full rounded-xl" />
            <Skeleton className="h-14 w-full rounded-xl" />
            <Skeleton className="h-14 w-full rounded-xl" />
          </div>
        </div>
      </main>
    );
  }

  if (overview.isError || !data) {
    return (
      <main
        data-testid="overview-workbench"
        data-state="error"
        className="flex h-full min-h-0 w-full flex-col overflow-hidden bg-canvas"
      >
        <div className="mx-auto flex w-full max-w-4xl flex-col items-center gap-3 px-4 py-16 text-center">
          <AlertCircle className="size-6 text-rose-500" />
          <p className="text-sm text-muted-foreground">
            {t("工作台加载失败，请稍后重试。")}
          </p>
          <button
            type="button"
            onClick={() => overview.refetch()}
            className="rounded-lg border border-line bg-surface px-3 py-1.5 text-xs font-medium text-heading hover:bg-muted"
          >
            {t("重试")}
          </button>
        </div>
      </main>
    );
  }

  const notice = overviewStateNotice(data);
  const summaryText = overviewSummaryText(data, t);
  const generatedLabel = formatOverviewUpdatedAt(data.generated_at, t);
  const factsLabel = formatOverviewUpdatedAt(data.facts_as_of, t);
  const layoutSource = data.layout?.source === "ai" && model.source === "ai" ? "ai" : "program";

  // data-degraded 只表示“布局里有非法内容被校正”；AI 不可用/过期回退程序布局见 data-layout-fallback。
  return (
    <main
      data-testid="overview-workbench"
      data-state={data.state}
      data-layout-source={layoutSource}
      data-degraded={model.corrected ? "true" : "false"}
      data-layout-fallback={model.fallback ? "true" : "false"}
      className="flex h-full min-h-0 w-full flex-col overflow-hidden bg-canvas"
    >
      <div className="shrink-0 px-3 pt-3 sm:px-5 sm:pt-4">
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0">
            <h1 className="flex items-center gap-2 text-lg font-semibold tracking-tight text-heading">
              <Sparkles className="size-4 shrink-0 text-primary" />
              <span>{t("工作台")}</span>
            </h1>
            <p className="mt-0.5 truncate text-xs text-muted-foreground">
              {projectName || t("当前项目")}
              <span className="mx-1.5 opacity-40">·</span>
              {layoutSource === "ai" ? t("AI 编排布局") : t("程序默认布局")}
              <span className="mx-1.5 opacity-40">·</span>
              <span data-testid="overview-updated">
                {data.generated_at && data.summary_source === "ai"
                  ? t("更新于 {{time}}", { time: generatedLabel })
                  : factsLabel
                    ? t("事实截至 {{time}}", { time: factsLabel })
                    : ""}
              </span>
            </p>
          </div>
          <div className="ml-auto flex shrink-0 items-center gap-1.5">
            <button
              type="button"
              onClick={() => void triggerRefresh()}
              disabled={refreshing}
              aria-label={refreshing ? t("正在刷新工作台") : t("刷新工作台")}
              data-testid="overview-refresh"
              data-refreshing={refreshing ? "true" : "false"}
              className="inline-flex size-8 items-center justify-center rounded-lg border border-line bg-surface text-muted-foreground shadow-xs transition hover:bg-muted hover:text-foreground disabled:cursor-default disabled:opacity-70"
            >
              <RefreshCw className={`size-4 ${refreshing || overview.isFetching ? "animate-spin" : ""}`} />
            </button>
            <button
              type="button"
              onClick={() => navigate(`/chat?project=${encodeURIComponent(projectID)}`)}
              className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-line bg-surface px-2.5 text-xs font-medium text-muted-foreground shadow-xs transition hover:bg-muted hover:text-foreground lg:hidden"
            >
              <MessageCircle className="size-3.5" />
              {t("聊天")}
            </button>
          </div>
        </div>

        {model.corrected && (
          <div
            data-testid="overview-degraded"
            className="mt-2 flex items-center gap-1.5 text-[11px] text-amber-700 dark:text-amber-300"
          >
            <AlertTriangle className="size-3.5" />
            {t("布局中有无效内容，已按受控组件规则校正。")}
          </div>
        )}

        {refreshing && (
          <div
            data-testid="overview-refreshing"
            className="mt-2 flex items-center gap-1.5 text-[11px] text-muted-foreground"
          >
            <LoaderCircle className="size-3.5 animate-spin" />
            {t("正在刷新：正在为这个项目重新生成一次 AI 概要。")}
          </div>
        )}

        {refreshFailureText && (
          <div
            data-testid="overview-refresh-failure"
            className="mt-2 flex items-start gap-1.5 text-[11px] text-amber-700 dark:text-amber-300"
          >
            <AlertTriangle className="size-3.5 shrink-0" />
            <span>{refreshFailureText}</span>
          </div>
        )}

        {notice && (
          <div
            data-testid="overview-status"
            className={`mt-3 flex items-start gap-2.5 rounded-2xl border px-3.5 py-2.5 text-xs ${
              notice.tone === "warn"
                ? "border-amber-500/30 bg-amber-500/8 text-amber-800 dark:text-amber-200"
                : "border-line/80 bg-surface text-muted-foreground"
            }`}
          >
            {notice.spin ? (
              <LoaderCircle className="mt-0.5 size-3.5 shrink-0 animate-spin" />
            ) : (
              <AlertCircle className="mt-0.5 size-3.5 shrink-0" />
            )}
            <span className="min-w-0 flex-1 font-medium">{notice.key}</span>
          </div>
        )}

        {/* 窄屏分组筛选（触屏可用）。 */}
        <div className="mt-3 flex shrink-0 gap-1.5 overflow-x-auto px-0 pb-1 sm:px-0 lg:hidden">
          {WORKBENCH_GROUP_ORDER.map((id) => {
            const meta = BUCKET_META[id];
            const count = groupCounts[id];
            if (id !== "all" && count === 0) return null;
            return (
              <button
                key={id}
                type="button"
                data-testid="overview-group-chip"
                data-group={id}
                aria-current={group === id ? "true" : undefined}
                onClick={() => selectGroup(id)}
                className={`inline-flex shrink-0 items-center gap-1 rounded-full border px-2.5 py-1 text-xs font-medium transition ${
                  group === id
                    ? "border-primary/60 bg-primary/10 text-heading"
                    : "border-line bg-surface text-muted-foreground hover:text-foreground"
                }`}
              >
                <meta.icon className="size-3.5" />
                <span>{t(WORKBENCH_BUCKET_LABEL[id])}</span>
                <span className="tabular-nums opacity-70">{count}</span>
              </button>
            );
          })}
        </div>
      </div>

      <div
        className={`grid min-h-0 flex-1 gap-4 px-3 pt-3 pb-3 sm:px-5 ${
          model.aside.length > 0
            ? "xl:grid-cols-[196px_minmax(0,1fr)_330px]"
            : "xl:grid-cols-[196px_minmax(0,1fr)]"
        }`}
      >
        {/* 桌面左侧分组导航。 */}
        <nav
          aria-label={t("工作台分组")}
          className="hidden min-h-0 flex-col gap-0.5 overflow-y-auto xl:flex"
        >
          {WORKBENCH_GROUP_ORDER.map((id) => {
            const meta = BUCKET_META[id];
            const count = groupCounts[id];
            return (
              <button
                key={id}
                type="button"
                data-testid="overview-group"
                data-group={id}
                aria-current={group === id ? "true" : undefined}
                onClick={() => selectGroup(id)}
                className={`flex items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-left text-[13px] transition ${
                  group === id
                    ? "bg-primary/10 font-medium text-heading"
                    : "text-muted-foreground hover:bg-muted hover:text-foreground"
                }`}
              >
                <span className="flex min-w-0 items-center gap-2">
                  <meta.icon className="size-3.5 shrink-0" />
                  <span className="truncate">{t(WORKBENCH_BUCKET_LABEL[id])}</span>
                </span>
                <span className="shrink-0 text-[11px] tabular-nums opacity-70">{count}</span>
              </button>
            );
          })}
          <div className="mt-auto rounded-xl border border-line/70 bg-surface p-2.5 text-[11px] leading-relaxed text-muted-foreground">
            {layoutSource === "ai"
              ? t("模块与顺序由 AI 从受控组件中挑选，状态与数量始终按当前事实解析。")
              : t("当前使用程序默认布局；事实与数量始终按当前事实解析。")}
          </div>
        </nav>

        {/* 中央：按其编排顺序渲染受控组件。 */}
        <div className="flex min-h-0 min-w-0 flex-col">
          <div className="flex shrink-0 items-center gap-2 pb-2">
            <label className="relative flex min-w-0 flex-1 items-center">
              <Search className="pointer-events-none absolute left-2.5 size-3.5 text-muted-foreground" />
              <input
                data-testid="overview-search"
                value={query}
                onChange={(event) =>
                  updateParams({ q: event.target.value || undefined })
                }
                placeholder={t("搜索事项、提示或来源")}
                className="h-8 w-full rounded-lg border border-line bg-surface pr-7 pl-8 text-xs text-heading placeholder:text-muted-foreground focus:border-primary/50 focus:outline-none"
              />
              {query && (
                <button
                  type="button"
                  onClick={() => updateParams({ q: undefined })}
                  aria-label={t("清空搜索")}
                  className="absolute right-2 text-muted-foreground hover:text-foreground"
                >
                  <X className="size-3.5" />
                </button>
              )}
            </label>
            <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">
              {visibleEntries.length}
            </span>
          </div>

          <div
            ref={listRef}
            data-testid="overview-list"
            className="scrollbar-thin min-h-0 flex-1 space-y-3 overflow-y-auto pr-0.5"
          >
            {!hasAnyEntries ? (
              <div
                data-testid="overview-empty"
                className="flex flex-col items-center justify-center gap-2 rounded-xl border border-dashed border-line px-4 py-10 text-center"
              >
                <CheckCircle2 className="size-5 text-emerald-500" />
                <p className="text-sm text-muted-foreground">
                  {t("当前没有需要你处理的异常或确认事项。")}
                </p>
                <div className="flex flex-wrap justify-center gap-2">
                  <button
                    type="button"
                    onClick={() => void triggerRefresh()}
                    disabled={refreshing}
                    data-testid="overview-refresh-empty"
                    className="rounded-lg border border-line bg-surface px-2.5 py-1 text-xs font-medium text-muted-foreground hover:text-foreground disabled:cursor-default disabled:opacity-70"
                  >
                    {refreshing ? t("正在刷新") : t("刷新")}
                  </button>
                </div>
              </div>
            ) : visibleEntries.length === 0 ? (
              <div
                data-testid="overview-empty"
                className="flex flex-col items-center justify-center gap-2 rounded-xl border border-dashed border-line px-4 py-10 text-center"
              >
                <p className="text-sm text-muted-foreground">
                  {t("这个分组暂时没有事项。")}
                </p>
                <div className="flex flex-wrap justify-center gap-2">
                  {groupCounts.routine > 0 && group !== "routine" && (
                    <button
                      type="button"
                      onClick={() => selectGroup("routine")}
                      className="rounded-lg border border-line bg-surface px-2.5 py-1 text-xs font-medium text-muted-foreground hover:text-foreground"
                    >
                      {t("看例行正常 ({{count}})", { count: groupCounts.routine })}
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() => selectGroup("all")}
                    className="rounded-lg border border-line bg-surface px-2.5 py-1 text-xs font-medium text-muted-foreground hover:text-foreground"
                  >
                    {t("看全部 ({{count}})", { count: groupCounts.all })}
                  </button>
                </div>
              </div>
            ) : (
              sectionRows.map((row, rowIndex) => {
                const blocks = row.map((section, index) => {
                  const spec = isOverviewComponent(section.component)
                    ? COMPONENT_REGISTRY[section.component]
                    : null;
                  if (!spec) return null;
                  return (
                    <SectionBlock
                      key={`${section.component}-${rowIndex}-${index}`}
                      component={section.component}
                      emphasis={section.emphasis}
                      width={section.width}
                      height={section.height}
                      title={section.title}
                      hint={section.hint}
                      body={section.body}
                      bullets={section.bullets}
                      metric={section.metric}
                      progress={section.progress}
                      intro={section.component === "summary" ? model.intro : ""}
                      aiSourced={section.aiSourced}
                      counts={model.counts}
                      summaryText={summaryText}
                      summarySource={data.summary_source}
                      generatedLabel={generatedLabel}
                      factsLabel={factsLabel}
                      entries={section.entries}
                      t={t}
                      assessment={section.component === "summary" ? model.assessment : null}
                      onOpenCard={openCard}
                      onOpenMessage={openMessage}
                      onOpenEvidence={openEvidence}
                    />
                  );
                });
                if (row.length === 2) {
                  return (
                    <div
                      key={`row-half-${rowIndex}`}
                      data-testid="overview-row-two-column"
                      className="grid grid-cols-1 gap-3 md:grid-cols-2"
                    >
                      {blocks}
                    </div>
                  );
                }
                return blocks;
              })
            )}
          </div>
        </div>

        {/* 宽屏第三列只放 AI 编排的辅助区块；筛选/搜索时收起，避免与条件无关的固定区块。 */}
        {!filtering && model.aside.length > 0 && (
          <aside
            data-testid="overview-aside"
            className="hidden min-h-0 space-y-3 overflow-y-auto xl:block"
          >
            {
              model.aside.map((section, index) => {
                const spec = isOverviewComponent(section.component)
                  ? COMPONENT_REGISTRY[section.component]
                  : null;
                if (!spec) return null;
                return (
                  <div
                    key={`rail-${section.component}-${index}`}
                    data-testid="overview-rail-block"
                  >
                    <SectionBlock
                      component={section.component}
                      emphasis={section.emphasis}
                      width="full"
                      height={section.height}
                      title={section.title}
                      hint={section.hint}
                      body={section.body}
                      bullets={section.bullets}
                      metric={section.metric}
                      progress={section.progress}
                      intro={section.component === "summary" ? model.intro : ""}
                      aiSourced={section.aiSourced}
                      counts={model.counts}
                      summaryText={summaryText}
                      summarySource={data.summary_source}
                      generatedLabel={generatedLabel}
                      factsLabel={factsLabel}
                      entries={section.entries}
                      t={t}
                      assessment={section.component === "summary" ? model.assessment : null}
                      onOpenCard={openCard}
                      onOpenMessage={openMessage}
                      onOpenEvidence={openEvidence}
                    />
                  </div>
                );
              })}
          </aside>
        )}
      </div>

      {/* 手机端底部对话输入栏：直接复用首页同一套输入组件，点按即在原位输入。
          单指在输入区上滑沿用同一套手势唤起现有快速切卡面板。
          右侧留出与全局聊天悬浮球等宽的槽位，避免悬浮球压住发送按钮。 */}
      {mountMobileComposer && (
        <div
          ref={composerDockRef}
          data-testid="overview-mobile-composer"
          data-no-swipe="true"
          className="shrink-0 border-t border-line/70 bg-surface px-3 pt-2 pr-20 pb-[calc(env(safe-area-inset-bottom,0px)+0.5rem)] md:hidden"
        >
          {/* 与 ChatHome 一致：切换项目时用 key 重新挂载，草稿与待发送状态不会错到别的项目。 */}
          <DiscussionStartComposer key={projectID} projectID={projectID} />
        </div>
      )}
    </main>
  );
}

type Translate = ReturnType<typeof useTranslation>["t"];

// 判断结论的展示口径：四种结论对应不同标题与色调，用户在首屏只看这一处就知道要不要出手。
const VERDICT_META: Record<
  WorkbenchAssessment["verdict"],
  { label: string; chip: string; icon: ComponentType<{ className?: string }> }
> = {
  action_needed: {
    label: "需要你出手",
    chip: "bg-rose-500/12 text-rose-700 dark:text-rose-300",
    icon: AlertCircle,
  },
  watch: {
    label: "值得你盯",
    chip: "bg-amber-500/12 text-amber-700 dark:text-amber-300",
    icon: AlertTriangle,
  },
  all_clear: {
    label: "暂时无事",
    chip: "bg-emerald-500/12 text-emerald-700 dark:text-emerald-300",
    icon: CheckCircle2,
  },
  insufficient_info: {
    label: "信息不足",
    chip: "bg-muted text-muted-foreground",
    icon: Gauge,
  },
};

function EvidenceChips({
  evidence,
  onOpenEvidence,
  t,
}: {
  evidence: WorkbenchEvidence[];
  onOpenEvidence: (evidence: WorkbenchEvidence) => void;
  t: Translate;
}) {
  return (
    <div data-testid="overview-evidence-row" className="flex flex-wrap gap-1.5">
      {evidence.map((item) => (
        <button
          key={item.key}
          type="button"
          data-testid="overview-evidence"
          data-evidence-key={item.key}
          data-evidence-status={item.status}
          data-evidence-waits-approval={item.waitsForApproval ? "true" : undefined}
          onClick={() => onOpenEvidence(item)}
          title={item.title}
          className="inline-flex max-w-full items-center gap-1 rounded-full border border-line/80 bg-surface px-2 py-0.5 text-[11px] text-muted-foreground transition hover:border-primary/40 hover:text-heading"
        >
          <span className="shrink-0 font-medium text-heading">
            {item.waitsForApproval ? t("等待放行") : overviewStatusMeta(item.status).label}
          </span>
          <span className="truncate">{item.title}</span>
        </button>
      ))}
    </div>
  );
}

type AssessmentEntryMode = "priority" | "handling" | "watch";

// 判断条目的统一排版：优先项带序号，处理中与值得关注不编号，
// 用文案（「已有负责人处理中」）而不是催促语气区分。
function AssessmentEntry({
  entry,
  index,
  mode,
  onOpenEvidence,
  t,
}: {
  entry: WorkbenchAssessmentEntry;
  index: number;
  mode: AssessmentEntryMode;
  onOpenEvidence: (evidence: WorkbenchEvidence) => void;
  t: Translate;
}) {
  return (
    <li
      data-testid={`overview-assessment-${mode}`}
      className="rounded-xl border border-line/70 bg-canvas/50 px-2.5 py-2"
    >
      <div className="flex items-start gap-1.5 md:gap-2">
        {mode === "priority" && (
          <span className="mt-0.5 inline-flex size-5 shrink-0 items-center justify-center rounded-full bg-primary/10 text-[11px] font-semibold text-primary">
            {index + 1}
          </span>
        )}
        <div className="min-w-0 flex-1 space-y-1">
          <p className="text-[13px] font-semibold text-heading">{entry.title}</p>
          {entry.owner && (
            <p
              data-testid="overview-assessment-owner"
              className="text-[12px] font-medium text-muted-foreground"
            >
              {entry.owner}
            </p>
          )}
          {entry.why && (
            <p className="text-[12px] text-muted-foreground">{entry.why}</p>
          )}
          {entry.impact && (
            <p className="text-[12px] text-amber-700 dark:text-amber-300">
              <span className="font-medium">
                {mode === "priority" ? t("拖延后果") : t("影响")}：
              </span>
              {entry.impact}
            </p>
          )}
          {entry.nextStep && (
            <p
              data-testid="overview-assessment-next-step"
              className="text-[12px] text-heading"
            >
              <span className="font-medium">
                {mode === "priority" ? t("下一步") : t("进展")}：
              </span>
              {entry.nextStep}
            </p>
          )}
          <EvidenceChips
            evidence={entry.evidence}
            onOpenEvidence={onOpenEvidence}
            t={t}
          />
        </div>
      </div>
    </li>
  );
}

/**
 * AI 判断卡片本体：结论标识行、三组条目与信息局限。
 *
 * 窄屏曾把星光图标固定在左、[AI 判断] 标识固定在右，两者贯穿整卡高度，
 * 长中文正文与每组内卡只能挤在中间一窄列。这里改为：
 * 窄屏下图标、结论徽标和标识收进顶部紧凑一行（放不下时自然换行），
 * 判断句独占下一整行，分组与内卡一律用满外卡可用宽度；
 * 宽屏仍保持图标在左、判断句与徽标同行、标识在右的原有排布。
 */
function AssessmentCard({
  assessment,
  onOpenEvidence,
  t,
}: {
  assessment: WorkbenchAssessment;
  onOpenEvidence: (evidence: WorkbenchEvidence) => void;
  t: Translate;
}) {
  const verdict = VERDICT_META[assessment.verdict] ?? VERDICT_META.insufficient_info;
  const VerdictIcon = verdict.icon;
  const groups: {
    testID: string;
    mode: AssessmentEntryMode;
    label: string;
    ordered: boolean;
    entries: WorkbenchAssessmentEntry[];
  }[] = [
    {
      testID: "overview-assessment-priorities",
      mode: "priority",
      label: t("先处理这些（按顺序）"),
      ordered: true,
      entries: assessment.priorities,
    },
    {
      testID: "overview-assessment-handling",
      mode: "handling",
      label: t("已有负责人处理中（说明状态，无需你接手）"),
      ordered: false,
      entries: assessment.handling,
    },
    {
      testID: "overview-assessment-watch",
      mode: "watch",
      label: t("值得关注"),
      ordered: false,
      entries: assessment.watch,
    },
  ];

  const renderGroup = (group: (typeof groups)[number]) => {
    if (group.entries.length === 0) return null;
    const items = group.entries.map((entry, index) => (
      <AssessmentEntry
        key={`${group.mode}-${index}-${entry.title}`}
        entry={entry}
        index={index}
        mode={group.mode}
        onOpenEvidence={onOpenEvidence}
        t={t}
      />
    ));
    return (
      <div key={group.testID} data-testid={group.testID} className="space-y-1.5">
        <p className="text-[11px] font-medium text-muted-foreground">
          {group.label}
        </p>
        {group.ordered ? (
          <ol className="space-y-1.5">{items}</ol>
        ) : (
          <ul className="space-y-1.5">{items}</ul>
        )}
      </div>
    );
  };

  return (
    <div data-testid="overview-assessment" data-verdict={assessment.verdict}>
      {/* 宽屏仍是「图标 | 结论与条目 | 判断标识」三栏；窄屏用 contents 把这两层拆开，
          让图标、徽标与标识收进顶部紧凑一行，判断句与分组内卡各占满外卡可用宽度。 */}
      <div className="flex flex-wrap items-start gap-x-2 gap-y-1.5 md:flex-nowrap md:gap-2.5">
        <Sparkles className="mt-0.5 size-4 shrink-0 text-primary max-md:mt-0" />
        <div className="contents md:block md:min-w-0 md:flex-1">
          <div className="contents md:flex md:items-center md:gap-2">
            <span
              data-testid="overview-assessment-verdict"
              className={`inline-flex shrink-0 items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-semibold max-md:order-2 ${verdict.chip}`}
            >
              <VerdictIcon className="size-3.5" />
              {t(verdict.label)}
            </span>
            <p
              data-testid="overview-summary"
              className="min-w-0 text-[15px] leading-relaxed font-medium text-heading max-md:order-4 max-md:basis-full md:flex-1"
            >
              {assessment.headline}
            </p>
          </div>
          <div className="mt-2 space-y-2 max-md:order-5 max-md:basis-full">
            {groups.map(renderGroup)}
            {assessment.limits && (
              <p
                data-testid="overview-assessment-limits"
                className="rounded-lg bg-muted/60 px-2.5 py-1.5 text-[12px] text-muted-foreground"
              >
                <span className="font-medium">{t("信息局限")}：</span>
                {assessment.limits}
              </p>
            )}
          </div>
        </div>
        <span className="shrink-0 rounded-full bg-primary/10 px-2 py-0.5 text-[10px] font-medium text-primary max-md:order-3 max-md:ml-auto">
          {t("AI 判断")}
        </span>
      </div>
    </div>
  );
}

function SectionBlock(props: {
  component: keyof typeof COMPONENT_REGISTRY;
  emphasis: string;
  width: OverviewWidth;
  height: OverviewHeight;
  title: string;
  hint: string;
  body: string;
  bullets: string[];
  metric: OverviewMetric | null;
  progress: OverviewProgress | null;
  intro: string;
  aiSourced: boolean;
  counts: OverviewCounts;
  summaryText: string;
  summarySource: "ai" | "program";
  generatedLabel: string;
  factsLabel: string;
  entries: WorkbenchEntry[];
  t: Translate;
  assessment: WorkbenchAssessment | null;
  onOpenCard: (entry: WorkbenchEntry) => void;
  onOpenMessage: (entry: WorkbenchEntry) => void;
  onOpenEvidence: (evidence: WorkbenchEvidence) => void;
}) {
  const {
    component,
    emphasis,
    width,
    height,
    title,
    hint,
    body,
    bullets,
    metric,
    progress,
    intro,
    aiSourced,
    counts,
    summaryText,
    summarySource,
    generatedLabel,
    factsLabel,
    entries,
    t,
    assessment,
    onOpenCard,
    onOpenMessage,
    onOpenEvidence,
  } = props;

  if (component === "summary") {
    return (
      <section
        data-testid="overview-section"
        data-component="summary"
        data-emphasis={emphasis}
        data-width={width}
        data-height={height}
        data-source={aiSourced ? "ai" : "program"}
        data-assessment-verdict={assessment ? assessment.verdict : "none"}
        className="rounded-2xl border border-line/80 bg-surface px-4 py-3.5 shadow-2xs max-md:px-3"
      >
        {assessment ? (
          <AssessmentCard
            assessment={assessment}
            onOpenEvidence={onOpenEvidence}
            t={t}
          />
        ) : (
          <div className="flex items-start gap-2.5">
            <Sparkles className="mt-0.5 size-4 shrink-0 text-primary" />
            <p
              data-testid="overview-summary"
              className="min-w-0 flex-1 text-[15px] leading-relaxed font-medium text-heading"
            >
              {summaryText}
            </p>
            <span
              className={`shrink-0 rounded-full px-2 py-0.5 text-[10px] font-medium ${
                summarySource === "ai"
                  ? "bg-primary/10 text-primary"
                  : "bg-muted text-muted-foreground"
              }`}
            >
              {summarySource === "ai" ? t("AI 结论") : t("程序事实")}
            </span>
          </div>
        )}
        {intro && (
          <div
            data-testid="overview-intro"
            className="mt-2 border-l-2 border-primary/25 pl-2.5 text-[13px] leading-relaxed text-muted-foreground"
          >
            <MarkdownView source={intro} />
          </div>
        )}
        <p className="mt-2 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-muted-foreground">
          {summarySource === "ai" && generatedLabel && (
            <span>{t("AI 编排于 {{time}}", { time: generatedLabel })}</span>
          )}
          {factsLabel && <span>{t("事实截至 {{time}}", { time: factsLabel })}</span>}
        </p>
      </section>
    );
  }

  if (component === "stat_strip") {
    return (
      <section
        data-testid="overview-section"
        data-component="stat_strip"
        data-emphasis={emphasis}
        data-width={width}
        data-height={height}
        data-source={aiSourced ? "ai" : "program"}
        className="rounded-2xl border border-line/70 bg-surface/70 px-3 py-2.5"
      >
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
          <span className="text-[11px] font-medium text-muted-foreground">{title}</span>
          {COUNT_CHIPS.map((chip) => {
            const value = countValue(counts, chip.key);
            return (
              <span
                key={chip.key}
                data-testid="overview-count"
                data-count={chip.key}
                className={`inline-flex items-baseline gap-1 text-[11px] ${
                  value > 0 ? chip.tone : "text-muted-foreground/70"
                }`}
              >
                <span className="font-semibold tabular-nums">{value}</span>
                <span>{t(chip.label)}</span>
              </span>
            );
          })}
        </div>
      </section>
    );
  }

  const shell = `flex min-w-0 flex-col overflow-hidden rounded-2xl border ${
    emphasis === "primary" || emphasis === "hero"
      ? "border-line bg-surface shadow-2xs"
      : "border-line/70 bg-surface/60"
  } ${height === "short" ? "px-3 py-2.5" : "px-3 py-3"}`;
  const source = aiSourced ? "ai" : "program";

  const header = (
    <div className="mb-2 flex min-w-0 items-center gap-2">
      <h2
        className={`min-w-0 truncate font-semibold text-heading ${
          emphasis === "primary" ? "text-sm" : "text-xs"
        }`}
      >
        {title}
      </h2>
      {hint && (
        <span className="min-w-0 truncate text-[11px] text-muted-foreground">{hint}</span>
      )}
      <span
        className={`ml-auto shrink-0 rounded-full px-1.5 py-px text-[10px] font-medium ${
          aiSourced ? "bg-primary/8 text-primary" : "bg-muted text-muted-foreground"
        }`}
      >
        {aiSourced ? t("AI 选排") : t("程序补全")}
      </span>
    </div>
  );

  const sectionProps = {
    "data-testid": "overview-section",
    "data-component": component,
    "data-emphasis": emphasis,
    "data-width": width,
    "data-height": height,
    "data-source": source,
  } as const;

  if (component === "text_block") {
    return (
      <section {...sectionProps} className={shell}>
        {header}
        <div
          data-testid="overview-text-body"
          className="min-w-0 text-[13px] leading-relaxed text-foreground/90"
        >
          <MarkdownView source={body} />
        </div>
      </section>
    );
  }

  if (component === "bullet_list") {
    return (
      <section {...sectionProps} className={shell}>
        {header}
        <ul
          data-testid="overview-bullets"
          className="flex list-disc flex-col gap-1.5 pl-4 text-[13px] leading-relaxed text-foreground/90 marker:text-primary/60"
        >
          {bullets.map((bullet, index) => (
            <li key={index} className="min-w-0 break-words">
              <MarkdownInlineView spans={parseMarkdownInline(bullet)} />
            </li>
          ))}
        </ul>
      </section>
    );
  }

  if (component === "metric_card") {
    const tone =
      metric?.tone === "critical"
        ? "text-rose-600 dark:text-rose-300"
        : metric?.tone === "warning"
          ? "text-amber-600 dark:text-amber-300"
          : metric?.tone === "ok"
            ? "text-emerald-600 dark:text-emerald-300"
            : metric?.tone === "info"
              ? "text-sky-600 dark:text-sky-300"
              : "text-heading";
    return (
      <section {...sectionProps} className={shell}>
        {header}
        <div data-testid="overview-metric" data-metric={metric?.key || ""} className="flex flex-col gap-0.5">
          <span
            className={`text-2xl leading-none font-semibold tabular-nums ${
              emphasis === "compact" ? "text-xl" : "text-2xl"
            } ${tone}`}
          >
            {metric ? metric.value : "—"}
          </span>
          {hint && <span className="text-[11px] text-muted-foreground">{hint}</span>}
        </div>
      </section>
    );
  }

  if (component === "progress_card") {
    const percent =
      typeof progress?.percent === "number"
        ? Math.max(0, Math.min(100, progress.percent))
        : null;
    return (
      <section {...sectionProps} className={shell}>
        {header}
        <div
          data-testid="overview-progress"
          data-progress={progress?.key || ""}
          data-kind={progress?.kind || ""}
          className="flex flex-col gap-1.5"
        >
          <div className="flex items-baseline gap-1.5">
            <span className="text-xl leading-none font-semibold tabular-nums text-heading">
              {progress?.value || "—"}
            </span>
            {progress?.total && (
              <span className="text-[11px] text-muted-foreground">/ {progress.total}</span>
            )}
          </div>
          {percent !== null && (
            <div
              role="progressbar"
              aria-valuenow={percent}
              aria-valuemin={0}
              aria-valuemax={100}
              className="h-1.5 w-full overflow-hidden rounded-full bg-muted"
            >
              <div
                className={`h-full rounded-full ${
                  percent >= 80
                    ? "bg-emerald-500"
                    : percent >= 50
                      ? "bg-amber-500"
                      : "bg-rose-500"
                }`}
                style={{ width: `${percent}%` }}
              />
            </div>
          )}
        </div>
      </section>
    );
  }

  const compact = emphasis === "compact";
  const grid =
    component === "timeline"
      ? "flex flex-col gap-1.5"
      : emphasis === "primary"
        ? "grid gap-2 sm:grid-cols-2"
        : "flex flex-col gap-1";

  return (
    <section {...sectionProps} className={shell}>
      {header}
      <div className={grid}>
        {entries.map((entry) => (
          <EntryCard
            key={entry.key}
            entry={entry}
            compact={compact}
            timeline={component === "timeline"}
            onOpenCard={onOpenCard}
            onOpenMessage={onOpenMessage}
            t={t}
          />
        ))}
      </div>
    </section>
  );
}

/** 受限 Markdown 的白名单渲染：只产出 React 元素与文本节点，绝不使用 innerHTML。 */
function MarkdownView({ source }: { source: string }) {
  const blocks = useMemo(() => parseMarkdown(source), [source]);
  if (blocks.length === 0) return null;
  return (
    <div data-testid="overview-markdown" className="flex min-w-0 flex-col gap-1.5">
      {blocks.map((block, index) => (
        <MarkdownBlockView key={index} block={block} />
      ))}
    </div>
  );
}

function MarkdownBlockView({ block }: { block: MarkdownBlock }) {
  if (block.type === "heading") {
    const cls =
      block.level === 1
        ? "text-sm font-semibold text-heading"
        : block.level === 2
          ? "text-[13px] font-semibold text-heading"
          : "text-xs font-semibold text-heading";
    return (
      <p className={cls}>
        <MarkdownInlineView spans={block.spans} />
      </p>
    );
  }
  if (block.type === "list") {
    const cls = "flex flex-col gap-1 pl-4 text-[13px] leading-relaxed";
    return block.ordered ? (
      <ol className={`list-decimal ${cls}`}>
        {block.items.map((item, index) => (
          <li key={index} className="min-w-0 break-words">
            <MarkdownInlineView spans={item} />
          </li>
        ))}
      </ol>
    ) : (
      <ul className={`list-disc ${cls}`}>
        {block.items.map((item, index) => (
          <li key={index} className="min-w-0 break-words">
            <MarkdownInlineView spans={item} />
          </li>
        ))}
      </ul>
    );
  }
  return (
    <p className="min-w-0 leading-relaxed break-words">
      <MarkdownInlineView spans={block.spans} />
    </p>
  );
}

function MarkdownInlineView({ spans }: { spans: MarkdownInline[] }) {
  return (
    <>
      {spans.map((span, index) => {
        if (span.type === "bold") {
          return (
            <strong key={index} className="font-semibold text-heading">
              <MarkdownInlineView spans={span.spans} />
            </strong>
          );
        }
        if (span.type === "code") {
          return (
            <code
              key={index}
              className="rounded bg-muted px-1 py-px font-mono text-[12px] text-foreground"
            >
              {span.text}
            </code>
          );
        }
        if (span.type === "link") {
          // href 已在解析层按站内白名单校验，这里只渲染站内路由链接。
          return (
            <Link
              key={index}
              to={span.href}
              data-testid="overview-inline-link"
              className="font-medium text-primary underline decoration-primary/40 underline-offset-2 hover:decoration-primary"
            >
              {span.label}
            </Link>
          );
        }
        return <span key={index}>{span.text}</span>;
      })}
    </>
  );
}

function EntryCard({
  entry,
  compact,
  timeline = false,
  onOpenCard,
  onOpenMessage,
  t,
}: {
  entry: WorkbenchEntry;
  compact: boolean;
  timeline?: boolean;
  onOpenCard: (entry: WorkbenchEntry) => void;
  onOpenMessage: (entry: WorkbenchEntry) => void;
  t: Translate;
}) {
  const meta = overviewStatusMeta(entry.status);
  const StatusIcon = STATUS_ICON[entry.status] || AlertCircle;
  const updated = formatOverviewUpdatedAt(entry.updatedAt, t);
  const checked = formatOverviewUpdatedAt(entry.checkinAt, t);
  const execution = attemptStatusLabel(entry.executionStatus);
  // 事项本身就是「打开卡片」入口：单击、轻触或键盘激活直接导航到卡片，
  // 不再先弹一层详情再点一次。没有卡片目标的事项保持纯展示，点了不乱跳。
  const openable = Boolean(entry.cardID && entry.cardKind);
  const messageAnchor = Boolean(openable && entry.messageEventID);
  const rowClass = `group flex min-w-0 items-start gap-2.5 rounded-xl border text-left transition ${
    compact ? "px-2.5 py-2" : "px-2.5 py-2.5 sm:px-3"
  } ${
    openable
      ? "border-line/70 bg-surface hover:border-primary/40 hover:bg-muted/50"
      : "border-line/50 bg-surface"
  }`;
  const rowProps = {
    "data-testid": "overview-entry",
    "data-key": entry.key,
    "data-status": entry.status,
    "data-bucket": entry.bucket,
    "data-timeline": timeline ? "true" : undefined,
    "data-component": entry.component,
    "data-openable": openable ? "true" : undefined,
  };
  const content = (
    <>
      <span
        className={`mt-0.5 grid size-6 shrink-0 place-items-center rounded-lg ${statusStyle(
          entry.status,
        )}`}
      >
        <StatusIcon className="size-3.5" />
      </span>
      <span className="min-w-0 flex-1">
        <span className="block truncate text-sm font-medium text-heading">
          {entry.title}
        </span>
        {entry.detail && !compact && (
          <span className="mt-1 block text-[11px] leading-relaxed text-muted-foreground">
            {entry.detail}
          </span>
        )}
        <span className="mt-1 flex flex-wrap items-center gap-x-1.5 gap-y-1 text-[11px] text-muted-foreground">
          <span
            className={`rounded-full px-1.5 py-px text-[10px] font-medium ${statusStyle(
              entry.status,
            )}`}
          >
            {t(meta.label)}
          </span>
          {entry.cardKind && (
            <span>{t(overviewKindKey(entry.cardKind))}</span>
          )}
          {checked && (
            <>
              <span className="opacity-40">·</span>
              <span>{t("巡检于 {{time}}", { time: checked })}</span>
            </>
          )}
          {updated && !checked && (
            <>
              <span className="opacity-40">·</span>
              <span>{updated}</span>
            </>
          )}
          {entry.waitsForApproval ? (
            // 同一张卡挂着待人工放行时，执行是停在放行前：这里不能再用转圈的「运行中」，
            // 否则页面一边说等你放行、一边说正在跑。
            <span
              data-testid="overview-entry-waits-approval"
              className="inline-flex items-center gap-1 rounded-full bg-amber-500/10 px-1.5 py-px text-[10px] font-medium text-amber-700 dark:text-amber-300"
            >
              <PauseCircle className="size-2.5" />
              {t("等待放行")}
            </span>
          ) : (
            execution && (
              <span className="inline-flex items-center gap-1 rounded-full bg-indigo-500/10 px-1.5 py-px text-[10px] font-medium text-indigo-600 dark:text-indigo-300">
                <LoaderCircle className="size-2.5 animate-spin" />
                {t(execution)}
              </span>
            )
          )}
          {entry.aiRefined && (
            <span className="rounded-full bg-primary/8 px-1.5 py-px text-[10px] font-medium text-primary">
              {t("AI 调整文案")}
            </span>
          )}
        </span>
      </span>
      <ChevronRight className="mt-1 size-4 shrink-0 text-muted-foreground/50 transition group-hover:translate-x-0.5 group-hover:text-foreground" />
    </>
  );

  if (!openable) {
    return (
      <div {...rowProps} className={rowClass}>
        {content}
      </div>
    );
  }

  const cardButton = (
    <button
      type="button"
      {...rowProps}
      onClick={() => onOpenCard(entry)}
      className={`${rowClass} ${messageAnchor ? "flex-1" : ""}`}
    >
      {content}
    </button>
  );
  if (!messageAnchor) return cardButton;

  // 「回到原消息」是独立操作：单独成键，且不冒泡进整行的卡片导航。
  return (
    <div className="flex min-w-0 items-stretch gap-1">
      {cardButton}
      <button
        type="button"
        data-testid="overview-entry-message"
        data-key={entry.key}
        aria-label={t("回到原消息")}
        onClick={(event) => {
          event.stopPropagation();
          onOpenMessage(entry);
        }}
        className="shrink-0 rounded-xl border border-line/70 bg-surface px-2 text-muted-foreground transition hover:border-primary/40 hover:text-foreground"
      >
        <MessageCircle className="size-3.5" />
      </button>
    </div>
  );
}
