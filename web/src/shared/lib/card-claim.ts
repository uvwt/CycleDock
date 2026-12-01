import { useEffect, useState } from "react";
import type { Card } from "../api/types.ts";

export type CardClaimFields = Pick<
  Card,
  | "current_attempt_status"
  | "current_attempt_started_at"
  | "current_attempt_runner_name"
  | "current_attempt_runner_kind"
>;

export type ActiveAttemptLike =
  | {
      status?: string;
      started_at?: string;
      runner_name?: string;
      runner_kind?: string;
      finished?: boolean;
      replied?: boolean;
    }
  | null
  | undefined;

export interface CardClaimInfo {
  claimed: boolean;
  runnerName: string;
  runnerKind: string;
  isExternal: boolean;
  claimedAt?: string;
}

type TranslateFn = (key: string, options?: Record<string, unknown>) => string;

const identityTranslate: TranslateFn = (key, options) => {
  if (!options) return key;
  return key.replace(/\{\{(\w+)\}\}/g, (_, name: string) =>
    String(options[name] ?? ""),
  );
};

/** 规范化认领者展示名：内置 Cycle Agent 与对话气泡一致统一简写为 Cycle，外部客户端保留原名。 */
export function formatClaimRunnerName(
  runnerName?: string,
  runnerKind?: string,
): string {
  const trimmed = (runnerName || "").trim();
  if (trimmed === "Cycle Agent") return "Cycle";
  if (trimmed) return trimmed;
  if (runnerKind === "cycle_agent") return "Cycle";
  return "";
}

/**
 * 统一解析卡片当前是否处于“已被认领执行中”状态，以及认领者与认领时间。
 * 只有 status === "running" 代表已有执行方正式认领并持有租约；queued 仅表示排队待领取。
 */
export function getCardClaimInfo(
  card: CardClaimFields | undefined,
  activeAttempt?: ActiveAttemptLike,
): CardClaimInfo {
  if (activeAttempt !== undefined) {
    if (
      !activeAttempt ||
      activeAttempt.finished ||
      activeAttempt.replied ||
      activeAttempt.status !== "running"
    ) {
      return {
        claimed: false,
        runnerName: "",
        runnerKind: "",
        isExternal: false,
      };
    }
    const runnerKind =
      activeAttempt.runner_kind || card?.current_attempt_runner_kind || "";
    const runnerName = formatClaimRunnerName(
      activeAttempt.runner_name || card?.current_attempt_runner_name,
      runnerKind,
    );
    const claimedAt =
      activeAttempt.started_at || card?.current_attempt_started_at || undefined;
    return {
      claimed: true,
      runnerName,
      runnerKind,
      isExternal: runnerKind === "oauth_client",
      claimedAt,
    };
  }

  if (!card || card.current_attempt_status !== "running") {
    return {
      claimed: false,
      runnerName: "",
      runnerKind: "",
      isExternal: false,
    };
  }

  const runnerKind = card.current_attempt_runner_kind || "";
  const runnerName = formatClaimRunnerName(
    card.current_attempt_runner_name,
    runnerKind,
  );
  return {
    claimed: true,
    runnerName,
    runnerKind,
    isExternal: runnerKind === "oauth_client",
    claimedAt: card.current_attempt_started_at || undefined,
  };
}

function pad2(value: number): string {
  return String(value).padStart(2, "0");
}

function parseIsoDate(iso?: string): Date | null {
  if (!iso) return null;
  const date = new Date(iso);
  return Number.isFinite(date.getTime()) ? date : null;
}

/** 紧凑认领时刻：当日仅展示 HH:mm，同年跨日展示 MM/DD HH:mm，跨年展示 YYYY/MM/DD HH:mm。 */
export function formatClaimClockTime(
  iso?: string,
  nowMs: number = Date.now(),
): string {
  const date = parseIsoDate(iso);
  if (!date) return "";
  const now = new Date(nowMs);
  const time = `${pad2(date.getHours())}:${pad2(date.getMinutes())}`;
  if (
    date.getFullYear() === now.getFullYear() &&
    date.getMonth() === now.getMonth() &&
    date.getDate() === now.getDate()
  ) {
    return time;
  }
  const monthDay = `${pad2(date.getMonth() + 1)}/${pad2(date.getDate())}`;
  if (date.getFullYear() === now.getFullYear()) {
    return `${monthDay} ${time}`;
  }
  return `${date.getFullYear()}/${monthDay} ${time}`;
}

/** 完整认领时间戳（本地时间 YYYY-MM-DD HH:mm:ss），用于悬停提示与任务详情面板。 */
export function formatClaimFullTime(iso?: string): string {
  const date = parseIsoDate(iso);
  if (!date) return "";
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())} ${pad2(date.getHours())}:${pad2(date.getMinutes())}:${pad2(date.getSeconds())}`;
}

/** 计算自认领至今的紧凑持续时长（刚刚 / 5m / 1h 20m / 1d 3h）。 */
export function formatClaimElapsed(
  iso?: string,
  nowMs: number = Date.now(),
  t: TranslateFn = identityTranslate,
): string {
  const date = parseIsoDate(iso);
  if (!date) return "";
  const diffSec = Math.max(0, Math.floor((nowMs - date.getTime()) / 1000));
  if (diffSec < 60) return t("刚刚");
  if (diffSec < 3600) {
    return `${Math.floor(diffSec / 60)}m`;
  }
  if (diffSec < 86400) {
    const hours = Math.floor(diffSec / 3600);
    const minutes = Math.floor((diffSec % 3600) / 60);
    return minutes > 0 ? `${hours}h ${minutes}m` : `${hours}h`;
  }
  const days = Math.floor(diffSec / 86400);
  const hours = Math.floor((diffSec % 86400) / 3600);
  return hours > 0 ? `${days}d ${hours}h` : `${days}d`;
}

/** 构造认领提示文案，悬停时展示完整认领者、精确认领时间与已持续时长。 */
export function buildClaimTooltip(
  claim: CardClaimInfo,
  nowMs: number = Date.now(),
  t: TranslateFn = identityTranslate,
): string {
  if (!claim.claimed) return "";
  const parts: string[] = [
    claim.runnerName
      ? t("{{name}} 已认领", { name: claim.runnerName })
      : t("已认领"),
  ];
  const fullTime = formatClaimFullTime(claim.claimedAt);
  if (fullTime) {
    parts.push(t("认领时间：{{time}}", { time: fullTime }));
  }
  const date = parseIsoDate(claim.claimedAt);
  if (date) {
    const diffSec = Math.max(0, Math.floor((nowMs - date.getTime()) / 1000));
    if (diffSec >= 60) {
      const elapsed = formatClaimElapsed(claim.claimedAt, nowMs, t);
      if (elapsed) {
        parts.push(t("已持续 {{duration}}", { duration: elapsed }));
      }
    }
  }
  return parts.join(" · ");
}

/** 构造侧边栏或列表项使用的紧凑副标题文本（如「Cycle · 21:45」或「已认领 · 21:45」）。 */
export function formatClaimCompactSubtitle(
  claim: CardClaimInfo,
  nowMs: number = Date.now(),
  t: TranslateFn = identityTranslate,
): string {
  if (!claim.claimed) return "";
  const clock = formatClaimClockTime(claim.claimedAt, nowMs);
  const actor = claim.runnerName || t("已认领");
  return clock ? `${actor} · ${clock}` : actor;
}

/** 仅当存在已认领卡片时按 30 秒刷新本地时钟，避免无认领卡片时产生空转定时器。 */
export function useClaimTimeTick(
  active: boolean,
  intervalMs: number = 30_000,
): number {
  const [nowMs, setNowMs] = useState(() => Date.now());
  useEffect(() => {
    if (!active) return;
    const timer = window.setInterval(() => setNowMs(Date.now()), intervalMs);
    return () => window.clearInterval(timer);
  }, [active, intervalMs]);
  return nowMs;
}
