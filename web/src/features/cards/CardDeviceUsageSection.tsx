import { useInfiniteQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api } from "../../shared/api/client";
import type { Schedule } from "../../shared/api/types";

const sourceLabel = { human: "手动轮次", schedule: "定时轮次", system: "系统轮次", trigger: "触发器轮次" } as const;

export function CardDeviceUsageSection({cardID, schedules = []}: {cardID: string; schedules?: Schedule[]}) {
  const { t, i18n } = useTranslation();
  const [open, setOpen] = useState(false);
  const [scheduleID, setScheduleID] = useState("");
  const query = useInfiniteQuery({
    queryKey: ["card-device-usage", cardID, scheduleID],
    initialPageParam: "",
    enabled: open,
    queryFn: ({pageParam}) => api.cardDeviceUsage(cardID, pageParam, scheduleID),
    getNextPageParam: (last) => last.next_cursor,
  });
  const rows = query.data?.pages.flatMap((page) => page.items) ?? [];
  const time = new Intl.DateTimeFormat(i18n.language, {dateStyle: "medium", timeStyle: "medium"});
  return (
    <details data-testid="card-device-usage" className="min-w-0 space-y-2 border-t border-line/60 pt-2"
      open={open}
      onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary className="cursor-pointer text-xs font-medium text-foreground">{t("设备使用时间线")}</summary>
      <p className="text-xs text-muted-foreground">{t("仅显示已确认的设备执行；时间为收到回执的时间。")}</p>
      {schedules.length > 0 && (
        <select aria-label={t("按排程筛选")} value={scheduleID} onChange={(event) => setScheduleID(event.target.value)} className="max-w-full rounded border border-line bg-surface px-2 py-1 text-xs">
          <option value="">{t("全部来源")}</option>
          {schedules.map((schedule, index) => <option key={schedule.id} value={schedule.id}>{t("排程 {{number}}", {number: index + 1})}</option>)}
        </select>
      )}
      {open && query.isPending && <p role="status" className="text-xs text-muted-foreground">{t("加载中…")}</p>}
      {query.isError && <p role="alert" className="text-xs">{t("设备使用记录加载失败")} <button type="button" className="underline" onClick={() => void (query.isFetchNextPageError ? query.fetchNextPage() : query.refetch())}>{t("重试")}</button></p>}
      {query.isSuccess && rows.length === 0 && <p className="text-xs text-muted-foreground">{t("暂无可用的设备使用记录")}</p>}
      {rows.length > 0 && <ol className="space-y-2" data-testid="device-usage-list">
        {rows.map((row, index) => {
          const scheduleIndex = schedules.findIndex((schedule) => schedule.id === row.schedule_id);
          return <li key={index} className="min-w-0 space-y-1 rounded-md border border-line/60 p-2 text-xs [overflow-wrap:anywhere]">
            <div className="flex flex-wrap items-baseline justify-between gap-x-2 gap-y-1">
              <strong>{row.device_name || row.device_node_id}</strong>
              <span>{t(row.status === "succeeded" ? "设备执行成功" : "设备执行失败")}</span>
            </div>
            <time className="block text-muted-foreground" dateTime={row.observed_at}>{time.format(new Date(row.observed_at))}</time>
            <div className="text-muted-foreground">
              {t(sourceLabel[row.source])} · {t("第 {{turn}} 轮 / 第 {{attempt}} 次执行", {turn: row.turn_number, attempt: row.attempt_number})}
              {scheduleIndex >= 0 && ` · ${t("排程 {{number}}", {number: scheduleIndex + 1})}`}
            </div>
            {row.scheduled_for && <div className="text-muted-foreground">{t("计划触发时间")} · <time dateTime={row.scheduled_for}>{time.format(new Date(row.scheduled_for))}</time></div>}
          </li>;
        })}
      </ol>}
      {query.hasNextPage && <button type="button" className="text-xs underline" disabled={query.isFetching} onClick={() => void query.fetchNextPage()}>{t(query.isFetchingNextPage ? "加载中…" : "加载更早的记录")}</button>}
    </details>
  );
}
