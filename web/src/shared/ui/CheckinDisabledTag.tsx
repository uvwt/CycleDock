import { HeartOff } from "lucide-react";
import { useTranslation } from "react-i18next";

/**
 * 定时任务关闭健康巡检时的展示标签。
 *
 * 只有卡片明确带 checkin_disabled === true 才渲染：字段缺失来自未迁移的旧数据，
 * 不能当成关闭，否则会把仍在巡检的任务误标。标签把「巡检已关闭」直接写出来，
 * 用中性灰和 HeartOff 图标，不靠颜色或悬浮提示辨认，也不与暂停、异常、待首次巡检混用。
 */
export function CheckinDisabledTag({
  disabled,
  size = "sm",
  className = "",
}: {
  disabled?: boolean;
  size?: "xs" | "sm";
  className?: string;
}) {
  const { t } = useTranslation();
  if (disabled !== true) return null;

  const sizeClass =
    size === "xs"
      ? "gap-1 px-1.5 py-0.5 text-[10px]"
      : "gap-1 px-2 py-0.5 text-[11px]";
  const iconClass = size === "xs" ? "size-2.5" : "size-3";

  return (
    <span
      data-testid="checkin-disabled-tag"
      className={`inline-flex shrink-0 items-center whitespace-nowrap rounded-full bg-muted font-medium leading-none text-muted-foreground ${sizeClass} ${className}`}
    >
      <HeartOff aria-hidden className={`${iconClass} shrink-0`} />
      <span>{t("巡检已关闭")}</span>
    </span>
  );
}
