import {
  formatClaimSummary,
  getCardClaim,
  type CardClaimFields,
} from "../../shared/lib/card-claim";

type Translate = (key: string) => string;

/**
 * 定时卡「正在执行」的唯一说明（含外部认领来源与开始时间）。
 *
 * 运行标识已收敛为行首状态点，不再单独渲染右侧徽标，说明统一落在该点的
 * title/aria-label 上，悬停与读屏仍能读到「正在执行」。调用方必须先确认
 * 当前确实 running（见 isPlanActivelyRunning）：排队、启用计划、上一次执行
 * 结果都不算运行中。
 */
export function formatPlanRunningLabel(
  card: CardClaimFields,
  t: Translate,
): string {
  const runningLabel = t("正在执行");
  const claim = getCardClaim(card);
  return claim ? `${runningLabel} · ${formatClaimSummary(claim, t)}` : runningLabel;
}
