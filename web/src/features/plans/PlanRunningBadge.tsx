import { useTranslation } from "react-i18next";
import {
  EXTERNAL_CLAIM_SOLID_CLASS,
  formatClaimSummary,
  getCardClaim,
  type CardClaimFields,
} from "../../shared/lib/card-claim";

/**
 * 定时列表里的「正在执行」运行标识：绿色小圆点，外部认领沿用青色点区分。
 *
 * 用户口径（2026-12-19）：正在执行不再占文字位置，只留「左边一个绿点」，
 * 把横向空间还给标题和真正的状态药丸；完整说明放在 title/aria-label
 * （含外部认领来源与开始时间），悬停与读屏仍能知道「正在执行」。
 *
 * 调用方必须先确认当前确实 running（见 isPlanActivelyRunning）：排队、启用计划、
 * 上一次执行结果都不算运行中。运行中与上次巡检「需留意」并存时，圆点排在最前
 * 作主显，「需留意」仍按其他卡的琥珀药丸展示，不再降级成无底色小字。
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
  const dotSizeClass = size === "xs" ? "size-1.5" : "size-2";
  const runningLabel = t("正在执行");
  const label = claim
    ? `${runningLabel} · ${formatClaimSummary(claim, t)}`
    : runningLabel;

  return (
    <span
      data-testid="plan-running-badge"
      data-running="true"
      role="img"
      aria-label={label}
      title={label}
      className={`inline-block shrink-0 rounded-full ${dotSizeClass} ${
        claim?.external ? EXTERNAL_CLAIM_SOLID_CLASS : "bg-emerald-500"
      } ${className}`}
    />
  );
}
