import type { Card } from "../api/types.ts";

export type CardClaimFields = Pick<
  Card,
  | "current_attempt_status"
  | "current_attempt_started_at"
  | "current_attempt_runner_name"
  | "current_attempt_runner_kind"
>;

export interface CardClaim {
  /** 外部客户端（OAuth/MCP，如 Claude Code、Codex）认领；否则为内置 Cycle Agent。 */
  external: boolean;
  runnerName: string;
  startedAt?: string;
}

type Translate = (key: string) => string;

/**
 * 仅 running 表示已有执行方持有租约；queued 尚未被任何人认领，没有认领来源。
 * 后端只对已认领的 Attempt 返回 runner_kind，缺该字段时按未认领处理。
 */
export function getCardClaim(card?: CardClaimFields): CardClaim | null {
  if (
    card?.current_attempt_status !== "running" ||
    !card.current_attempt_runner_kind
  ) {
    return null;
  }
  return {
    external: card.current_attempt_runner_kind === "oauth_client",
    runnerName: card.current_attempt_runner_name || "",
    startedAt: card.current_attempt_started_at,
  };
}

function pad2(value: number): string {
  return String(value).padStart(2, "0");
}

type ClaimTimeStyle = "iso" | "zh";

/** 本地时间，24 小时制时分；时间无效时返回空串。 */
export function formatClaimTime(
  iso?: string,
  style: ClaimTimeStyle = "iso",
): string {
  const date = new Date(iso ?? "");
  if (Number.isNaN(date.getTime())) return "";
  const clock = `${pad2(date.getHours())}:${pad2(date.getMinutes())}`;
  if (style === "zh") {
    return `${date.getFullYear()}年${date.getMonth() + 1}月${date.getDate()}日 ${clock}`;
  }
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())} ${clock}`;
}

/** 认领来源：外部客户端带上客户端名，内置 Cycle 不重复展示 “Cycle Agent”。 */
export function formatClaimSource(claim: CardClaim, t: Translate): string {
  if (!claim.external) return t("内置 Cycle");
  return claim.runnerName
    ? `${t("外部认领")} · ${claim.runnerName}`
    : t("外部认领");
}

/**
 * 外部认领统一配色。
 *
 * 内置 Cycle 沿用 emerald（进行中的既有语义），外部认领单独用 cyan：
 * sky 已被「未读 / queued / 进行中」占用，cyan 与 emerald 绿、sky 蓝、
 * amber 待留意、orange 待确认、rose 异常都能拉开，亮暗色下都够对比度。
 * 所有视图只从这里取色，避免以后再出现颜色漂移。
 */
export const EXTERNAL_CLAIM_PING_CLASS = "bg-cyan-400";
/** 纯色实心点：详情页信息卡这类不带光晕的紧凑位置。 */
export const EXTERNAL_CLAIM_SOLID_CLASS = "bg-cyan-500";
export const EXTERNAL_CLAIM_DOT_CLASS =
  "bg-cyan-500 shadow-[0_0_6px_rgba(6,182,212,0.5)]";
export const EXTERNAL_CLAIM_TEXT_CLASS = "text-cyan-600 dark:text-cyan-400";
export const EXTERNAL_CLAIM_BADGE_CLASS =
  "bg-cyan-500/10 text-cyan-700 dark:text-cyan-300";

/** 认领来源与本地时间；默认保持看板、侧栏等入口的既有日期格式。 */
export function formatClaimSummary(
  claim: CardClaim,
  t: Translate,
  dateStyle?: ClaimTimeStyle,
): string {
  const source = formatClaimSource(claim, t);
  const time = formatClaimTime(claim.startedAt, dateStyle);
  return time ? `${source} · ${time}` : source;
}
