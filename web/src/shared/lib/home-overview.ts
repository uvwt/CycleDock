import type {
  CardKind,
  OverviewCounts,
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
  stale: "刷新失败，显示已核实的事项",
  failed: "概要生成失败，先显示已核实的事项",
  no_model: "未配置模型，仅显示已核实的事项",
} as const;

export type OverviewNoticeTone = "muted" | "warn";
export type OverviewNotice = {
  key: string;
  spin: boolean;
  tone: OverviewNoticeTone;
};

export type OverviewTone =
  | "critical"
  | "warning"
  | "acknowledged"
  | "pending"
  | "review"
  | "reply"
  | "running"
  | "healthy"
  | "muted";

/**
 * 后端解析出的状态对应的短标签与语义色。
 * 只认后端给的有效状态：关闭巡检（disabled）不会显示旧巡检结论，
 * 已确认的异常（acknowledged）不会被当成仍待处理的异常。
 */
export function overviewStatusMeta(status: string): {
  label: string;
  tone: OverviewTone;
} {
  switch (status) {
    case "critical":
      return { label: "巡检异常", tone: "critical" };
    case "warning":
      return { label: "需要留意", tone: "warning" };
    case "acknowledged":
      return { label: "已确认", tone: "acknowledged" };
    case "pending":
      return { label: "待确认", tone: "pending" };
    case "review":
      return { label: "待验收", tone: "review" };
    case "new_reply":
      return { label: "新回复", tone: "reply" };
    case "running":
      return { label: "运行中", tone: "running" };
    case "queued":
      return { label: "排队中", tone: "running" };
    case "healthy":
      return { label: "巡检正常", tone: "healthy" };
    case "disabled":
      return { label: "巡检已关闭", tone: "muted" };
    case "unknown":
      return { label: "巡检状态未知", tone: "muted" };
    case "note":
      return { label: "进展", tone: "healthy" };
    default:
      return { label: "需查看", tone: "muted" };
  }
}

/** 真实执行状态文案：只认后端给出的当前 Attempt 状态，不把 working 当成运行中。 */
export function attemptStatusLabel(status: string): string {
  if (status === "running") return "运行中";
  if (status === "queued") return "排队中";
  return "";
}
/**
 * 工作台刷新的忙态只看服务端租约。
 * `refreshing` 只表示「按规则应该生成一次」（含过期与失败退避），不能当作真实在途，
 * 否则退避期或事实过期时页面会永远显示「正在刷新」。
 */
export function overviewRefreshBusy(data: ProjectOverview): boolean {
  return Boolean(data.refresh?.in_flight);
}

/**
 * 最近一次生成尝试失败时的提示：只说明原因大类，并说明核实事项仍然保留、可以再刷新。
 * 任何情况下都不回显原始错误文本、模型输出或模型路由细节。
 */
export function overviewRefreshFailureNotice(
  data: ProjectOverview,
  t: OverviewTranslate,
): string {
  const attempt = data.refresh?.last_attempt;
  if (!attempt || attempt.status !== "failed") return "";
  return t(
    "上次 AI 概要生成失败（{{reason}}）。核实事项仍按程序结果保留，你可以再刷新一次。",
    { reason: overviewRefreshErrorLabel(attempt.error_code, t) },
  );
}

export function overviewRefreshErrorLabel(
  code: string | undefined,
  t: OverviewTranslate,
): string {
  switch (code) {
    case "model_error":
      return t("模型服务返回失败");
    case "timeout":
      return t("生成超时");
    case "invalid_output":
      return t("模型输出不合规");
    case "input_error":
      return t("事实输入构造失败");
    case "storage_error":
      return t("快照保存失败");
    default:
      return t("未知原因");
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
  data: Pick<ProjectOverview, "state" | "refreshing">,
): OverviewNotice | null {
  switch (data.state) {
    case "generating":
      return { key: OVERVIEW_STATE_NOTICE.generating, spin: false, tone: "muted" };
    case "outdated":
      if (data.refreshing) {
        return { key: OVERVIEW_STATE_NOTICE.outdated, spin: true, tone: "muted" };
      }
      return { key: OVERVIEW_STATE_NOTICE.stale, spin: false, tone: "warn" };
    case "failed":
      return { key: OVERVIEW_STATE_NOTICE.failed, spin: false, tone: "warn" };
    case "no_model":
      return { key: OVERVIEW_STATE_NOTICE.no_model, spin: false, tone: "muted" };
    default:
      return null;
  }
}

const EMPTY_COUNTS: OverviewCounts = {
  critical: 0,
  warning: 0,
  pending_approvals: 0,
  review: 0,
  new_replies: 0,
  running: 0,
  checkin_total: 0,
  checkin_alerts: 0,
  routine_healthy: 0,
  attention_total: 0,
};

/** 没有可信摘要时的回退句：只用程序计数陈述，不说“一切正常”。 */
export function overviewFallbackSummary(
  counts: Partial<OverviewCounts> | undefined,
  t: OverviewTranslate,
): string {
  const merged = { ...EMPTY_COUNTS, ...(counts || {}) };
  const parts: string[] = [];
  if (merged.critical > 0) {
    parts.push(t("{{count}} 项巡检异常待处理", { count: merged.critical }));
  }
  if (merged.warning > 0) {
    parts.push(t("{{count}} 项巡检需留意", { count: merged.warning }));
  }
  if (merged.pending_approvals > 0) {
    parts.push(t("{{count}} 个工具审批待确认", { count: merged.pending_approvals }));
  }
  if (merged.review > 0) {
    parts.push(t("{{count}} 项任务待验收", { count: merged.review }));
  }
  if (merged.new_replies > 0) {
    parts.push(t("{{count}} 个会话有新回复", { count: merged.new_replies }));
  }
  if (parts.length === 0) {
    if (merged.running > 0) {
      return t("{{count}} 项任务正在运行，当前没有需要你处理的异常或确认事项。", {
        count: merged.running,
      });
    }
    return t("当前没有需要你处理的异常或确认事项。");
  }
  let text = `${parts.join("，")}。`;
  if (merged.running > 0) {
    text += t("另有 {{count}} 项任务正在运行。", { count: merged.running });
  }
  return text;
}

/** 当前应展示的一句结论：可信 AI/程序摘要优先，缺失时按实时计数补一句。 */
export function overviewSummaryText(
  data: ProjectOverview,
  t: OverviewTranslate,
): string {
  const summary = (data.summary || "").trim();
  if (summary) return summary;
  return overviewFallbackSummary(data.counts, t);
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
  return data.routine.healthy_ongoings.length + data.routine.notes.length;
}

function cardBasePath(
  projectID: string,
  cardID: string,
  kind: CardKind,
): string {
  if (kind === "discussion") return `/chat/${projectID}/${cardID}`;
  if (kind === "ongoing") return `/plans/${projectID}/${cardID}`;
  return `/cards/${projectID}/${cardID}`;
}

/** 卡片入口路径：讨论走聊天页，定时任务走计划页，待办走卡片页（与 CardPage 规范化路径一致）。 */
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
