import { Radar, ShieldCheck } from "lucide-react";
import { useTranslation } from "react-i18next";

type Props = {
  /** 本次执行的任务步骤进度；totalSteps 为 0 表示当前没有可展示的进度。 */
  completedSteps: number;
  totalSteps: number;
  /** 仍处于 armed 的挂起等待项数量（外部事件等待与定时唤醒合计）。 */
  armedWatcherCount: number;
  /** 本卡当前生效的临时工具白名单条数。 */
  toolWhitelistCount: number;
  /** 白名单标记的测试标识：移动端与桌面端各一个，便于按端断言。 */
  whitelistTestId: string;
};

/**
 * 卡片标题旁的状态标记：执行进度、挂起等待/定时唤醒、临时工具白名单。
 *
 * 这三类标记原先挂在右上角「任务详情」按钮内部。该按钮移除后统一移到标题旁，
 * 显示条件、数量与可访问名称都保持原语义，所以集中在一处渲染：
 * 移动端标题胶囊和桌面端标题胶囊共用，避免两端各写一遍后逐渐走样。
 */
export function CardHeaderMarkers({
  completedSteps,
  totalSteps,
  armedWatcherCount,
  toolWhitelistCount,
  whitelistTestId,
}: Props) {
  const { t } = useTranslation();

  return (
    <>
      {totalSteps > 0 && (
        <span className="shrink-0 tabular-nums text-[11px] opacity-80">
          {completedSteps}/{totalSteps}
        </span>
      )}
      {armedWatcherCount > 0 && (
        <span
          aria-label={t("有 {{count}} 个挂起等待项", {
            count: armedWatcherCount,
          })}
          className="inline-flex shrink-0 items-center gap-0.5 rounded-full bg-amber-500/15 px-1.5 py-0.5 text-[10px] font-medium text-amber-700 dark:text-amber-300"
        >
          <Radar className="size-2.5" />
          <span className="tabular-nums">{armedWatcherCount}</span>
        </span>
      )}
      {toolWhitelistCount > 0 && (
        <span
          data-testid={whitelistTestId}
          aria-label={t("本卡片已临时放行 {{count}} 项工具白名单", {
            count: toolWhitelistCount,
          })}
          className="inline-flex shrink-0 items-center gap-0.5 rounded-full bg-emerald-500/15 px-1.5 py-0.5 text-[10px] font-medium text-emerald-700 dark:text-emerald-300"
        >
          <ShieldCheck className="size-2.5" />
          <span className="tabular-nums">{toolWhitelistCount}</span>
        </span>
      )}
    </>
  );
}
