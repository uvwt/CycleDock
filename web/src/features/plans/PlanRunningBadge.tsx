import { useTranslation } from "react-i18next";
import {
  EXTERNAL_CLAIM_BADGE_CLASS,
  formatClaimSummary,
  getCardClaim,
  type CardClaimFields,
} from "../../shared/lib/card-claim";

/**
 * 定时列表里的「正在执行」运行标识（与总览行既有的绿色标识同色，外部认领用青色区分）。
 *
 * 调用方必须先确认当前确实 running（见 isPlanActivelyRunning）：排队、启用计划、
 * 上一次执行结果都不算运行中。运行中与上次巡检「需留意」并存时，这个标识排在最前
 * 作主显，巡检提示降为次要提示；运行结束后标识消失，按最新巡检结果恢复展示。
 */
export function PlanRunningBadge({
  card,
  size = "sm",
  className = "",
}: {
  card: CardClaimFields;
  size?: "xs" | "sm";
  className?: string;
}) {
  const { t } = useTranslation();
  const claim = getCardClaim(card);
  const sizeClass = size === "xs" ? "px-1.5 py-0.5 text-[10px]" : "px-2 py-0.5 text-[11px]";

  return (
    <span
      data-testid="plan-running-badge"
      data-running="true"
      title={claim ? formatClaimSummary(claim, t) : undefined}
      className={`shrink-0 whitespace-nowrap rounded-full font-medium ${sizeClass} ${
        claim?.external
          ? EXTERNAL_CLAIM_BADGE_CLASS
          : "bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
      } ${className}`}
    >
      {t("正在执行")}
    </span>
  );
}
