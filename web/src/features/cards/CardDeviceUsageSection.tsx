import { useInfiniteQuery } from "@tanstack/react-query";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { api } from "../../shared/api/client";
import { cn } from "../../shared/lib/utils";
import {
  buildDeviceUsageRecords,
  deviceUsageDevices,
  groupDeviceUsageRecords,
  summarizeDeviceUsage,
  type DeviceUsageGroup,
  type DeviceUsageStatus,
} from "./deviceUsageRecords";

const statusClass: Record<DeviceUsageStatus, string> = {
  succeeded:
    "border-emerald-500/25 bg-emerald-500/10 text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/15 dark:text-emerald-300",
  failed:
    "border-rose-500/30 bg-rose-500/10 text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/15 dark:text-rose-300",
  running:
    "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:border-amber-500/30 dark:bg-amber-500/15 dark:text-amber-300",
};

const statusLabel: Record<DeviceUsageStatus, string> = {
  succeeded: "成功",
  failed: "失败",
  running: "执行中",
};

function pad(value: number) {
  return String(value).padStart(2, "0");
}

function clock(ts: number) {
  const date = new Date(ts);
  return `${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

function startOfDay(ts: number) {
  const date = new Date(ts);
  date.setHours(0, 0, 0, 0);
  return date.getTime();
}

function shortDate(ts: number, language: string) {
  const date = new Date(ts);
  if (language.startsWith("zh")) {
    return `${date.getMonth() + 1}月${date.getDate()}日`;
  }
  return new Intl.DateTimeFormat(language, {
    month: "short",
    day: "numeric",
  }).format(date);
}

type Translator = (key: string, options?: Record<string, unknown>) => string;

/** 相对时间优先，跨天才给日期。 */
function relativeTime(ts: number, language: string, t: Translator) {
  const now = Date.now();
  const days = Math.round((startOfDay(now) - startOfDay(ts)) / 86_400_000);
  if (days <= 0) {
    return t("今天 {{time}}", { time: clock(ts) });
  }
  if (days === 1) {
    return t("昨天 {{time}}", { time: clock(ts) });
  }
  const year = new Date(ts).getFullYear();
  const sameYear = year === new Date(now).getFullYear();
  const day = language.startsWith("zh")
    ? sameYear
      ? shortDate(ts, language)
      : `${year}年${shortDate(ts, language)}`
    : sameYear
      ? shortDate(ts, language)
      : `${shortDate(ts, language)}, ${year}`;
  return `${day} ${clock(ts)}`;
}

/** 点开后才显示的绝对时间，精确到秒。 */
function absoluteTime(ts: number, language: string) {
  return new Intl.DateTimeFormat(language, {
    dateStyle: "long",
    timeStyle: "medium",
  }).format(new Date(ts));
}

function durationText(durationMS: number, t: Translator) {
  if (durationMS < 1_000) {
    return t("不到 1 秒");
  }
  const totalSeconds = Math.round(durationMS / 1_000);
  if (totalSeconds < 60) {
    return t("{{seconds}} 秒", { seconds: totalSeconds });
  }
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  if (minutes < 60) {
    return seconds === 0
      ? t("{{minutes}} 分", { minutes })
      : t("{{minutes}} 分 {{seconds}} 秒", { minutes, seconds });
  }
  const hours = Math.floor(minutes / 60);
  const restMinutes = minutes % 60;
  return restMinutes === 0
    ? t("{{hours}} 小时", { hours })
    : t("{{hours}} 小时 {{minutes}} 分", { hours, minutes: restMinutes });
}

/** 折叠标题右侧的一句话结论：最近发生了什么、什么时候。 */
function summaryHeadline(
  summary: { status: DeviceUsageStatus; count: number },
  t: Translator,
) {
  if (summary.status === "running") {
    return t("正在执行");
  }
  if (summary.count === 1) {
    return t(summary.status === "failed" ? "最近一次失败" : "最近一次成功");
  }
  return t(summary.status === "failed" ? "最近 {{count}} 次失败" : "最近 {{count}} 次成功", {
    count: summary.count,
  });
}

/**
 * 记录列表：同一台设备的记录归到一个设备组，设备名只在组头出现一次；
 * 组内每条只保留目的、状态、相对时间、耗时与重试/失败原因，时间仍可点开看绝对时间。
 */
export function DeviceUsageRecords({ groups }: { groups: DeviceUsageGroup[] }) {
  const { t, i18n } = useTranslation();
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const multipleDevices = groups.length > 1;
  return (
    <div className="min-w-0 space-y-3" data-testid="device-usage-list">
      {groups.map((group) => (
        <section
          key={group.deviceNodeID}
          data-testid="device-usage-group"
          data-device-node={group.deviceNodeID}
          className="min-w-0 space-y-2"
        >
          <div
            className={cn(
              "flex min-w-0 items-baseline justify-between gap-2",
              multipleDevices && "border-b border-line/60 pb-1",
            )}
          >
            <strong
              data-testid="device-usage-group-name"
              className={cn(
                "min-w-0 truncate font-medium text-foreground",
                multipleDevices ? "text-sm" : "text-xs",
              )}
            >
              {group.deviceName}
            </strong>
            <span className="shrink-0 tabular-nums text-[11px] text-muted-foreground">
              {t("{{count}} 条记录", { count: group.records.length })}
            </span>
          </div>
          <ol className="space-y-2">
            {group.records.map((record) => {
              const statusBadge = (
                <span
                  data-status={record.status}
                  className={cn(
                    "inline-flex shrink-0 items-center rounded-full border px-2 py-0.5 text-[11px] font-medium leading-none",
                    statusClass[record.status],
                  )}
                >
                  {t(statusLabel[record.status])}
                </span>
              );
              return (
              <li
                key={record.key}
                data-testid="device-usage-record"
                className="min-w-0 space-y-1 rounded-md border border-line/60 p-2 text-xs [overflow-wrap:anywhere]"
              >
                {record.purpose ? (
                  <div className="flex min-w-0 items-start justify-between gap-2">
                    <div
                      data-testid="device-usage-purpose"
                      className="min-w-0 flex-1 text-xs leading-relaxed text-foreground"
                    >
                      {record.purpose}
                    </div>
                    {statusBadge}
                  </div>
                ) : null}
                <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-muted-foreground">
                  {record.startTime !== null && (
                    <button
                      type="button"
                      data-testid="device-usage-time"
                      className="cursor-pointer underline-offset-2 hover:underline"
                      title={absoluteTime(record.startTime, i18n.language)}
                      aria-expanded={Boolean(expanded[record.key])}
                      onClick={() =>
                        setExpanded((current) => ({
                          ...current,
                          [record.key]: !current[record.key],
                        }))
                      }
                    >
                      {relativeTime(record.startTime, i18n.language, t)}
                    </button>
                  )}
                  {record.durationMS !== null && (
                    <span className="tabular-nums">
                      {t("耗时 {{duration}}", {
                        duration: durationText(record.durationMS, t),
                      })}
                    </span>
                  )}
                  {/* 没写目的时状态徽标并到这一行，不单独占一行空白。 */}
                  {record.purpose ? null : <span className="ml-auto">{statusBadge}</span>}
                </div>
                {record.startTime !== null && expanded[record.key] && (
                  <div className="text-muted-foreground">
                    {absoluteTime(record.startTime, i18n.language)}
                  </div>
                )}
                {record.retries > 0 && (
                  <div className="text-muted-foreground">
                    {record.retries === 1
                      ? t("重试后成功")
                      : t("重试 {{count}} 次后成功", { count: record.retries })}
                  </div>
                )}
                {record.status === "failed" && (
                  <div
                    data-testid="device-usage-reason"
                    className="truncate text-rose-700 dark:text-rose-300"
                  >
                    {record.reason ?? t("没有可显示的失败原因")}
                  </div>
                )}
              </li>
              );
            })}
          </ol>
        </section>
      ))}
    </div>
  );
}

export function CardDeviceUsageSection({ cardID }: { cardID: string }) {
  const { t, i18n } = useTranslation();
  const [open, setOpen] = useState(false);
  const [deviceID, setDeviceID] = useState("");
  const query = useInfiniteQuery({
    queryKey: ["card-device-usage", cardID],
    initialPageParam: "",
    queryFn: ({ pageParam }) => api.cardDeviceUsage(cardID, pageParam),
    getNextPageParam: (last) => last.next_cursor,
  });
  const rows = query.data?.pages.flatMap((page) => page.items) ?? [];
  const records = useMemo(() => buildDeviceUsageRecords(rows), [rows]);
  const devices = useMemo(() => deviceUsageDevices(records), [records]);
  const summary = useMemo(() => summarizeDeviceUsage(records), [records]);
  const groups = useMemo(
    () =>
      groupDeviceUsageRecords(
        deviceID
          ? records.filter((record) => record.deviceNodeID === deviceID)
          : records,
      ),
    [records, deviceID],
  );

  const summaryText = summary
    ? [
        summaryHeadline(summary, t),
        summary.at === null ? null : relativeTime(summary.at, i18n.language, t),
      ].filter(Boolean).join(" · ")
    : t("暂无执行记录");

  return (
    <details
      data-testid="card-device-usage"
      className="min-w-0 space-y-2 border-t border-line/60 pt-2"
      open={open}
      onToggle={(event) => setOpen(event.currentTarget.open)}
    >
      <summary className="flex cursor-pointer items-baseline justify-between gap-2">
        <span className="shrink-0 text-xs font-medium text-foreground">
          {t("设备执行记录")}
        </span>
        <span
          data-testid="device-usage-summary"
          className="min-w-0 truncate text-right text-xs text-muted-foreground"
        >
          {summaryText}
        </span>
      </summary>

      {open && devices.length > 1 && (
        <select
          aria-label={t("按设备筛选")}
          value={deviceID}
          onChange={(event) => setDeviceID(event.target.value)}
          className="max-w-full rounded border border-line bg-surface px-2 py-1 text-xs"
        >
          <option value="">{t("全部设备")}</option>
          {devices.map((device) => (
            <option key={device.deviceNodeID} value={device.deviceNodeID}>
              {device.deviceName}
            </option>
          ))}
        </select>
      )}
      {open && query.isPending && (
        <p role="status" className="text-xs text-muted-foreground">
          {t("加载中…")}
        </p>
      )}
      {query.isError && (
        <p role="alert" className="text-xs">
          {t("执行记录加载失败")}{" "}
          <button
            type="button"
            className="underline"
            onClick={() =>
              void (query.isFetchNextPageError
                ? query.fetchNextPage()
                : query.refetch())
            }
          >
            {t("重试")}
          </button>
        </p>
      )}
      {query.isSuccess && records.length === 0 && (
        <p className="text-xs text-muted-foreground">{t("暂无执行记录")}</p>
      )}
      {groups.length > 0 && <DeviceUsageRecords groups={groups} />}
      {open && query.hasNextPage && (
        <button
          type="button"
          className="text-xs underline"
          disabled={query.isFetching}
          onClick={() => void query.fetchNextPage()}
        >
          {t(query.isFetchingNextPage ? "加载中…" : "加载更早的记录")}
        </button>
      )}
    </details>
  );
}
