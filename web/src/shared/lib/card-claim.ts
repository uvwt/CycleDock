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

/** 本地时间 YYYY-MM-DD HH:mm；时间无效时返回空串。 */
export function formatClaimTime(iso?: string): string {
  const date = new Date(iso ?? "");
  if (Number.isNaN(date.getTime())) return "";
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())} ${pad2(date.getHours())}:${pad2(date.getMinutes())}`;
}

/** 认领来源：外部客户端带上客户端名，内置 Cycle 不重复展示 “Cycle Agent”。 */
export function formatClaimSource(claim: CardClaim, t: Translate): string {
  if (!claim.external) return t("内置 Cycle");
  return claim.runnerName
    ? `${t("外部认领")} · ${claim.runnerName}`
    : t("外部认领");
}

/** 状态点悬停提示与详情页副文本共用，例如「外部认领 · Claude Code · 2026-12-02 19:20」。 */
export function formatClaimSummary(claim: CardClaim, t: Translate): string {
  const source = formatClaimSource(claim, t);
  const time = formatClaimTime(claim.startedAt);
  return time ? `${source} · ${time}` : source;
}
