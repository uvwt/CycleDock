import { Clock, Sparkles } from "lucide-react";
import { useTranslation } from "react-i18next";
import {
  buildClaimTooltip,
  formatClaimClockTime,
  formatClaimElapsed,
  useClaimTimeTick,
  type CardClaimInfo,
} from "../lib/card-claim";
import { cn } from "../lib/utils";

/**
 * 统一的已认领状态标识：
 * - card: 用于看板任务卡底部元信息行，完整展示认领者胶囊与认领时间/持续时长
 * - pill: 用于卡片页顶栏、定时任务行、首页焦点与快速切换中的紧凑单行胶囊
 */
export function CardClaimBadge({
  claim,
  nowMs,
  variant = "pill",
  showRunner = true,
  className = "",
}: {
  claim: CardClaimInfo;
  nowMs?: number;
  variant?: "card" | "pill";
  showRunner?: boolean;
  className?: string;
}) {
  const { t } = useTranslation();
  const fallbackNowMs = useClaimTimeTick(claim.claimed && nowMs === undefined);
  if (!claim.claimed) return null;

  const effectiveNow = nowMs ?? fallbackNowMs;
  const clockTime = formatClaimClockTime(claim.claimedAt, effectiveNow);
  const elapsed = formatClaimElapsed(claim.claimedAt, effectiveNow, t);
  const tooltip = buildClaimTooltip(claim, effectiveNow, t);
  const actorLabel =
    showRunner && claim.runnerName
      ? t("{{name}} 已认领", { name: claim.runnerName })
      : t("已认领");

  if (variant === "card") {
    return (
      <div
        data-claimed-meta="true"
        title={tooltip}
        className={cn(
          "mt-2 flex flex-wrap items-center justify-between gap-x-2 gap-y-1 border-t border-emerald-500/15 pt-1.5 text-[11px] leading-tight dark:border-emerald-400/15",
          className,
        )}
      >
        <span className="inline-flex min-w-0 max-w-full items-center gap-1.5 rounded-full border border-emerald-500/25 bg-emerald-500/10 px-2 py-0.5 font-medium text-emerald-700 dark:border-emerald-400/25 dark:bg-emerald-500/15 dark:text-emerald-300">
          <span className="relative flex size-1.5 shrink-0">
            <span className="absolute inline-flex size-full animate-ping rounded-full bg-emerald-400 opacity-75" />
            <span className="relative inline-flex size-1.5 rounded-full bg-emerald-500" />
          </span>
          <span className="truncate">{actorLabel}</span>
        </span>
        {clockTime && (
          <span
            data-claimed-time="true"
            className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap font-normal tabular-nums text-emerald-700/85 dark:text-emerald-300/85"
          >
            <Clock className="size-3 shrink-0 opacity-80" />
            <span>{t("认领于 {{time}}", { time: clockTime })}</span>
            {elapsed && (
              <span className="text-emerald-700/65 dark:text-emerald-300/65">
                · {elapsed}
              </span>
            )}
          </span>
        )}
      </div>
    );
  }

  return (
    <span
      data-claimed-badge="true"
      title={tooltip}
      className={cn(
        "inline-flex max-w-full shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[10.5px] font-medium text-emerald-700 dark:border-emerald-400/25 dark:bg-emerald-500/15 dark:text-emerald-300",
        className,
      )}
    >
      <span className="relative flex size-1.5 shrink-0">
        <span className="absolute inline-flex size-full animate-ping rounded-full bg-emerald-400 opacity-75" />
        <span className="relative inline-flex size-1.5 rounded-full bg-emerald-500" />
      </span>
      <span className="truncate max-w-[9rem]">{actorLabel}</span>
      {clockTime && (
        <>
          <span aria-hidden="true" className="opacity-45">
            ·
          </span>
          <span data-claimed-time="true" className="tabular-nums opacity-90">
            {clockTime}
          </span>
        </>
      )}
    </span>
  );
}

/** 卡片详情页左上角使用的紧凑悬浮认领胶囊，点击可展开任务详情查看完整认领信息。 */
export function CardHeaderClaimPill({
  claim,
  nowMs,
  onClick,
}: {
  claim: CardClaimInfo;
  nowMs?: number;
  onClick?: () => void;
}) {
  const { t } = useTranslation();
  const fallbackNowMs = useClaimTimeTick(claim.claimed && nowMs === undefined);
  if (!claim.claimed) return null;

  const effectiveNow = nowMs ?? fallbackNowMs;
  const clockTime = formatClaimClockTime(claim.claimedAt, effectiveNow);
  const tooltip = buildClaimTooltip(claim, effectiveNow, t);
  const actorLabel = claim.runnerName
    ? t("{{name}} 已认领", { name: claim.runnerName })
    : t("已认领");

  return (
    <button
      type="button"
      data-testid="card-claimed-pill"
      onClick={onClick}
      title={tooltip}
      className="claimed-card-surface inline-flex h-8 max-w-[16rem] shrink-0 items-center gap-1.5 rounded-lg border border-emerald-500/35 bg-emerald-500/[0.08] px-2.5 text-xs font-medium text-emerald-700 shadow-xs backdrop-blur-xs transition hover:bg-emerald-500/[0.14] dark:border-emerald-400/30 dark:bg-emerald-500/[0.12] dark:text-emerald-300 dark:hover:bg-emerald-500/[0.18]"
    >
      <Sparkles className="size-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" />
      <span className="truncate">{actorLabel}</span>
      {clockTime && (
        <span
          data-claimed-time="true"
          className="shrink-0 tabular-nums text-[11px] font-normal text-emerald-700/80 dark:text-emerald-300/80"
        >
          {clockTime}
        </span>
      )}
    </button>
  );
}
