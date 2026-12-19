import { CornerDownRight, IdCard, Timer } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import type { TurnOrigin } from "../../shared/api/types";
import { hasTurnOriginDetail } from "./turnOriginDetail";

const sourceLabels: Record<string, string> = {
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

// 署名行后缀：一个短标签（类别优先，识别不了时退回来源类别）＋确有结构化关联时的卡片入口。
// 关联卡片只认后端按写入方固定格式算出的 card_id（已做同工作区校验，卡片失效时整块不出现），
// 前端不解析气泡正文、也不解析外部 webhook 文本去猜目标卡。
// 390 窄屏下姓名 + 后缀必须单行读完：标签过长时可截断，卡片入口本身不参与挤压。
export function TurnOriginSuffix({ origin }: { origin: TurnOrigin }) {
  const { t } = useTranslation();
  const source = sourceLabels[origin.source];
  // 人类发言不标来源，避免把用户自己的消息当系统触发。
  if (!source || origin.source === "human") return null;
  const short = kindLabels[origin.kind ?? ""] ?? source;
  const cardID = origin.card_id;
  return (
    <span
      data-turn-origin={origin.kind || origin.source}
      className="inline-flex min-w-0 items-center whitespace-nowrap text-[11px] font-normal text-muted-foreground/70"
    >
      <span aria-hidden="true" className="select-none pl-0.5">
        ·
      </span>
      <span className="min-w-0 truncate">{t(short)}</span>
      {cardID && (
        // 小入口只做站内跳转：点开的是关联子卡，不展开触发原文、不碰验收或完成。
        // 拦截冒泡，避免同期出现的描述展开、重试菜单等可点区域被一起触发。
        <Link
          to={`/cards/${encodeURIComponent(cardID)}`}
          data-turn-origin-card={cardID}
          aria-label={
            origin.card_title
              ? t("查看卡片: {{title}}", { title: origin.card_title })
              : t("查看卡片")
          }
          title={origin.card_title || undefined}
          onClick={(event) => event.stopPropagation()}
          className="-my-0.5 ml-1 inline-flex shrink-0 items-center gap-0.5 rounded-full border border-line/70 bg-muted/40 px-1.5 py-1 font-medium text-primary transition-colors hover:bg-muted/70 focus-visible:ring-2 focus-visible:ring-primary/40 focus-visible:outline-none"
        >
          <IdCard className="size-3 shrink-0" aria-hidden="true" />
          <span className="whitespace-nowrap">{t("查看卡片")}</span>
        </Link>
      )}
    </span>
  );
}

// 链路追踪的「本轮触发」明细：时间、来源类别、关联卡片与已裁剪的触发事实，
// 默认就是展开可见，不再提供二级折叠，也不把原文塞回聊天气泡。
export function TurnOriginDetail({
  origin,
  onNavigate,
}: {
  origin: TurnOrigin;
  onNavigate?: () => void;
}) {
  const { t } = useTranslation();
  const label = sourceLabels[origin.source];
  if (!label || !hasTurnOriginDetail(origin)) return null;
  const kind = kindLabels[origin.kind ?? ""];
  const contentLabel = origin.summary ? "触发摘要" : origin.filtered ? "触发原文（已过滤）" : "触发原文";
  const Icon = origin.source === "schedule" ? Timer : CornerDownRight;
  return (
    <div
      data-turn-origin={origin.kind || origin.source}
      data-quote-ignore="true"
      className="min-w-0 rounded-xl border border-line bg-muted/25 p-3 text-xs text-muted-foreground"
    >
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span className="inline-flex items-center gap-1 rounded-md bg-muted/60 px-1.5 py-0.5 font-medium text-foreground/90">
          <Icon className="size-3.5 shrink-0 text-primary" />
          {t(label)}
          {kind && ` · ${t(kind)}`}
        </span>
        <time dateTime={origin.created_at} className="text-[11px]">
          {new Date(origin.created_at).toLocaleString()}
        </time>
      </div>
      {origin.card_id && (
        <div className="mt-1.5 flex min-w-0 items-center gap-1 text-[11px]">
          <span className="shrink-0">{t("关联任务")}</span>
          <Link
            to={`/cards/${encodeURIComponent(origin.card_id)}`}
            onClick={onNavigate}
            title={origin.card_title}
            className="min-w-0 truncate font-medium text-primary underline-offset-2 hover:underline"
          >
            {origin.card_title || t("查看任务")}
          </Link>
        </div>
      )}
      {origin.content && (
        <>
          <div className="mt-2 text-[11px]">
            {t(contentLabel)}
          </div>
          <pre
            tabIndex={0}
            className="mt-1 max-h-48 overflow-y-auto overscroll-contain font-sans leading-relaxed whitespace-pre-wrap text-foreground/90 [overflow-wrap:anywhere]"
          >
            {origin.content}
          </pre>
        </>
      )}
    </div>
  );
}
