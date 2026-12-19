import { useId, useState } from "react";
import { ChevronRight, CornerDownRight, Timer } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import type { TurnOrigin } from "../../shared/api/types";

const sourceLabels = {
  human: "用户发言",
  schedule: "定时执行",
  trigger: "事件触发",
  system: "系统触发",
};
const kindLabels: Record<string, string> = {
  review: "子任务回调",
  failed: "子任务回调",
  expired: "子任务回调",
  followup: "后续跟进核查",
  notice: "后续跟进待人工确认",
  webhook: "Webhook",
  wakeup: "延时自唤醒",
  timeout: "等待事件超时",
};
// 窄屏不再放「系统触发 · 子任务回调」两层标签，压成一个来源类别；状态照常保留。
const narrowKindLabels: Record<string, string> = {
  review: "系统回调",
  failed: "系统回调",
  expired: "系统回调",
  followup: "后续跟进核查",
  notice: "后续跟进待人工确认",
  webhook: "Webhook",
  wakeup: "延时自唤醒",
  timeout: "等待事件超时",
};
const outcomes: Record<string, string> = {
  review: "待验收",
  failed: "执行失败",
  expired: "执行超时",
};

export function TurnOriginLine({ origin, onNavigate }: {
  origin: TurnOrigin;
  onNavigate?: () => void;
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const detailsID = useId();
  const label = sourceLabels[origin.source];
  if (!label) return null;
  const kindKey = origin.kind ?? "";
  const kind = kindLabels[kindKey];
  const outcome = outcomes[kindKey];
  const Icon = origin.source === "schedule" ? Timer : CornerDownRight;
  // 窄屏只保留最有用的一段：类别（识别不了时退回来源）+ 结果合并进 chip，
  // 任务标题单行截断；桌面仍展示「来源 · 类别 … 标题 · 结果」。
  const narrowLabel = narrowKindLabels[kindKey] ?? kind ?? label;
  return (
    <div data-turn-origin={origin.kind || origin.source} data-quote-ignore="true" className="mb-1.5 min-w-0 max-w-full text-xs text-muted-foreground">
      <div className="flex min-w-0 max-w-[11.5rem] flex-nowrap items-center gap-1 sm:max-w-none sm:flex-wrap sm:gap-x-1.5 sm:gap-y-0.5">
        <button
          type="button"
          className="inline-flex min-h-7 shrink-0 items-center gap-1 rounded-md bg-muted/60 px-1 font-medium transition-colors hover:bg-muted hover:text-foreground sm:px-1.5"
          aria-expanded={open}
          aria-controls={detailsID}
          onClick={() => setOpen(!open)}
        >
          <Icon className="hidden size-3.5 shrink-0 text-primary sm:block" />
          <span className="truncate text-[11px] sm:hidden">
            {t(narrowLabel)}
            {outcome && <span className="font-normal">·{t(outcome)}</span>}
          </span>
          <span className="hidden sm:inline">
            {t(label)}{kind && ` · ${t(kind)}`}
          </span>
          <ChevronRight className={`size-2.5 shrink-0 transition-transform sm:size-3.5 ${open ? "rotate-90" : ""}`} />
        </button>
        {origin.card_id && (
          <Link
            to={`/cards/${encodeURIComponent(origin.card_id)}`}
            onClick={onNavigate}
            title={origin.card_title}
            className="min-w-0 shrink truncate py-1 text-[11px] font-medium text-primary underline-offset-2 hover:underline sm:text-xs"
          >
            {origin.card_title || t("查看任务")}
          </Link>
        )}
        {outcome && <span className="hidden sm:inline">· {t(outcome)}</span>}
      </div>
      <div id={detailsID} hidden={!open} className="mt-1 rounded-lg border border-line bg-muted/25 p-2.5">
        <div className="flex flex-wrap items-center justify-between gap-1 text-[11px]">
          {origin.content && <span>{t(origin.filtered ? "触发原文（已过滤）" : "触发原文")}</span>}
          <time dateTime={origin.created_at}>{new Date(origin.created_at).toLocaleString()}</time>
        </div>
        {open && origin.content && (
          <pre tabIndex={0} className="mt-1.5 max-h-48 overflow-y-auto overscroll-contain font-sans leading-relaxed whitespace-pre-wrap text-foreground/90 [overflow-wrap:anywhere]">
            {origin.content}
          </pre>
        )}
      </div>
    </div>
  );
}
