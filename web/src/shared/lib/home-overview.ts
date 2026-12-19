import type {
  CardKind,
  OverviewItemStatus,
  ProjectOverview,
} from "../api/types.ts";

export type OverviewTranslate = (
  key: string,
  options?: Record<string, unknown>,
) => string;

// 概要状态提示：生成中、过期、失败/无模型都要明说，避免让缺数据看起来像“一切正常”。
export const OVERVIEW_STATE_NOTICE = {
  generating: "正在整理你的项目近况…",
  outdated: "有新变化，正在刷新…",
  stale: "刷新失败，显示上次概要",
  failed: "概要生成失败，先显示已核实的事项",
  no_model: "未配置模型，仅显示已核实的事项",
} as const;

export type OverviewNoticeTone = "muted" | "warn";

export type OverviewNotice = {
  key: string;
  spin: boolean;
  tone: OverviewNoticeTone;
};

export type OverviewItemTone =
  | "critical"
  | "warning"
  | "pending"
  | "review"
  | "reply"
  | "muted";

/** 事项状态对应的短标签文案键与配色语义（图标与类名由组件层决定）。 */
export function overviewItemStatus(status: OverviewItemStatus): {
  labelKey: string;
  tone: OverviewItemTone;
} {
  switch (status) {
    case "critical":
      return { labelKey: "异常", tone: "critical" };
    case "warning":
      return { labelKey: "需留意", tone: "warning" };
    case "pending":
      return { labelKey: "待确认", tone: "pending" };
    case "review":
      return { labelKey: "待验收", tone: "review" };
    case "new_reply":
      return { labelKey: "新回复", tone: "reply" };
    default:
      return { labelKey: "需查看", tone: "muted" };
  }
}

export function overviewKindKey(kind: CardKind): string {
  if (kind === "discussion") return "讨论";
  if (kind === "todo") return "待办";
  if (kind === "ongoing") return "定时任务";
  return "卡片";
}

/** 概要状态提示；ready 时保持安静，不额外占据首屏。 */
export function overviewStateNotice(
  data: ProjectOverview,
): OverviewNotice | null {
  switch (data.state) {
    case "generating":
      return {
        key: OVERVIEW_STATE_NOTICE.generating,
        spin: false,
        tone: "muted",
      };
    case "outdated":
      if (data.refreshing) {
        return {
          key: OVERVIEW_STATE_NOTICE.outdated,
          spin: true,
          tone: "muted",
        };
      }
      return {
        key: OVERVIEW_STATE_NOTICE.stale,
        spin: false,
        tone: "warn",
      };
    case "failed":
      return {
        key: OVERVIEW_STATE_NOTICE.failed,
        spin: false,
        tone: "warn",
      };
    case "no_model":
      return {
        key: OVERVIEW_STATE_NOTICE.no_model,
        spin: false,
        tone: "muted",
      };
    default:
      return null;
  }
}

/** 没有可信 AI 摘要时的回退句：只陈述程序核实到的数量，不说“一切正常”。 */
export function overviewFallbackSummary(
  data: ProjectOverview,
  t: OverviewTranslate,
): string {
  const count = data.items.length;
  if (count === 0) return t("暂未发现需要你处理的事项。");
  const urgent = data.items.filter(
    (item) => item.urgency === "critical" || item.urgency === "high",
  ).length;
  if (urgent > 0) {
    return t("有 {{count}} 项待处理，其中 {{urgent}} 项较紧急。", {
      count,
      urgent,
    });
  }
  return t("有 {{count}} 项待处理，按紧急程度排列。", { count });
}

/** 当前应展示的一句结论：可信 AI 摘要优先，否则退回程序核实的数量描述。 */
export function overviewSummaryText(
  data: ProjectOverview,
  t: OverviewTranslate,
): string {
  const aiSummary =
    data.summary_source === "ai" ? data.summary.trim() : "";
  return aiSummary || overviewFallbackSummary(data, t);
}

/** 相对更新时间：只保留到分钟/小时，超过一天给具体日期时间。 */
export function formatOverviewUpdatedAt(
  iso: string | undefined,
  t: OverviewTranslate,
  now: number = Date.now(),
): string {
  if (!iso) return "";
  const ts = new Date(iso).getTime();
  if (!Number.isFinite(ts)) return "";
  const minutes = Math.floor(Math.max(0, now - ts) / 60_000);
  if (minutes < 1) return t("刚刚");
  if (minutes < 60) return t("{{count}} 分钟前", { count: minutes });
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return t("{{count}} 小时前", { count: hours });
  return new Intl.DateTimeFormat(undefined, {
    month: "numeric",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  }).format(new Date(ts));
}

export function overviewRoutineCount(data: ProjectOverview): number {
  return (
    data.routine.healthy_ongoings.length + data.routine.notes.length
  );
}

function cardBasePath(
  projectID: string,
  cardID: string,
  kind: CardKind,
): string {
  if (kind === "discussion") return `/chat/${projectID}/${cardID}`;
  if (kind === "todo") return `/plans/${projectID}/${cardID}`;
  return `/cards/${projectID}/${cardID}`;
}

/** 卡片入口路径：讨论走聊天页，待办走计划页，定时任务走卡片页。 */
export function overviewCardPath(
  projectID: string,
  cardID: string,
  kind: CardKind,
): string {
  return cardBasePath(projectID, cardID, kind);
}

/** 来源消息入口：卡片路径 + event 查询参数，由卡片页定位并高亮原消息。 */
export function overviewMessagePath(
  projectID: string,
  cardID: string,
  kind: CardKind,
  eventID: string,
): string {
  return `${cardBasePath(projectID, cardID, kind)}?event=${encodeURIComponent(eventID)}`;
}
