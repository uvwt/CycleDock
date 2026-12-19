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
  const kind = kindLabels[origin.kind ?? ""];
  const outcome = outcomes[origin.kind ?? ""];
  const Icon = origin.source === "schedule" ? Timer : CornerDownRight;
  return (
    <div data-turn-origin={origin.kind || origin.source} data-quote-ignore="true" className="mb-1.5 min-w-0 text-xs text-muted-foreground">
      <div className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5">
        <button
          type="button"
          className="inline-flex min-h-7 items-center gap-1 rounded-md bg-muted/60 px-1.5 font-medium transition-colors hover:bg-muted hover:text-foreground"
          aria-expanded={open}
          aria-controls={detailsID}
          onClick={() => setOpen(!open)}
        >
          <Icon className="size-3.5 text-primary" />
          {t(label)}{kind && ` · ${t(kind)}`}
          <ChevronRight className={`size-3.5 transition-transform ${open ? "rotate-90" : ""}`} />
        </button>
        {origin.card_id && (
          <Link
            to={`/cards/${encodeURIComponent(origin.card_id)}`}
            onClick={onNavigate}
            title={origin.card_title}
            className="max-w-full min-w-0 truncate py-1 font-medium text-primary underline-offset-2 hover:underline"
          >
            {origin.card_title || t("查看任务")}
          </Link>
        )}
        {outcome && <span>· {t(outcome)}</span>}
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
