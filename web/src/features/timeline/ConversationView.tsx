import {
  type Ref,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";
import { Link } from "react-router-dom";
import {
  ArrowDown,
  ArrowUp,
  Bot,
  Check,
  Clock,
  Copy,
  MoreHorizontal,
  Pencil,
  Play,
  Quote,
  Reply,
  ClipboardCheck,
  AlertCircle,
  CornerDownRight,
  CornerUpLeft,
  Loader2,
  MessageSquareText,
  ChevronDown,
  ChevronUp,
} from "lucide-react";
import { toast } from "sonner";
import { useTranslation } from "react-i18next";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "../../shared/ui/dropdown-menu";
import type {
  Attempt,
  Card,
  CardKind,
  CommentQuote,
  PendingTurn,
  TimelineEvent,
} from "../../shared/api/types";
import type { LiveReply } from "../../shared/realtime/cardStreamState";
import type { LiveAttempt } from "../../shared/realtime/useCardStream";
import { getCardClaim } from "../../shared/lib/card-claim";
import {
  ChatBubble,
  ChatBubbleAction,
  ChatBubbleActionWrapper,
  ChatBubbleMessage,
  ChatBubbleTimestamp,
  ChatMessageList,
  QuoteMarkIcon,
} from "../../shared/ui/chat";
import { TurnOriginSuffix } from "./TurnOriginLine";
import { CheckinTimelineItem } from "./CheckinTimelineItem";
import {
  AttemptMetadata,
  ExecutionStatus,
  OperatingDevice,
  RunDuration,
  StandaloneExecution,
} from "./ExecutionStatus";
import { BubbleRetryMenu } from "./BubbleRetryMenu";
import { RichText } from "./RichText";
import {
  computeLatestVisibleMessageSequence,
  resolveUnreadDividerPlacement,
  shouldShowUnreadPill,
} from "./unreadDivider";
import {
  countUnseenBelow,
  latestJumpCopy,
  resolveScrollAffordances,
} from "./latestJump";
import {
  computeRevealThrough,
  selectPendingReplies,
} from "./streamHandoff";
import { ToolApprovalCard } from "./ToolApprovalCard";
import {
  MessageAttachmentGrid,
  MessageImageGallery,
} from "./AttachmentGallery";
import { usePacedTimeline } from "./usePacedTimeline";
import {
  canRenderInlineQuote,
  computeQuotePopoverPosition,
  computeSelectionPopoverPosition,
  formatQuotePreview,
  normalizeQuoteText,
  resolveSelectionQuote,
  type PopoverPlacement,
} from "./selectionQuote";
import { cn } from "../../shared/lib/utils";
import {
  TWO_HOURS_MS,
  buildTimelineItems,
  turnOriginRows,
  groupExecutionAttempts,
  orderTimelineEvents,
  type ExecutionAttempt,
} from "./execution";

const FIVE_MINUTES_MS = 5 * 60 * 1000;
const systemTypes = new Set([
  "status_change",
  "progress",
  "checkin",
  "checkin_ack",
  "confirm",
  "reject",
]);
const labels: Record<string, string> = {
  status_change: "状态变化",
  progress: "阶段进度",
  checkin: "巡检",
  checkin_ack: "巡检已确认",
  confirm: "提交验收",
  reject: "驳回",
};

/** 状态机状态键名到界面中文名与语义圆点样式的映射 */
const statusInfoMap: Record<string, { label: string; dot: string }> = {
  // TodoState
  todo: { label: "待办", dot: "bg-slate-400 dark:bg-slate-500" },
  working: { label: "进行中", dot: "bg-sky-500" },
  review: { label: "待审核", dot: "bg-amber-500" },
  done: { label: "已完成", dot: "bg-emerald-500" },
  // OngoingState
  active: { label: "运行中", dot: "bg-emerald-500" },
  paused: { label: "已暂停", dot: "bg-amber-500" },
  archived: { label: "已归档", dot: "bg-slate-400 dark:bg-slate-500" },
  // DiscussionState & 通用别名
  open: { label: "进行中", dot: "bg-sky-500" },
  closed: { label: "已关闭", dot: "bg-slate-400 dark:bg-slate-500" },
  resolved: { label: "已完成", dot: "bg-emerald-500" },
  healthy: { label: "正常", dot: "bg-emerald-500" },
  warning: { label: "需留意", dot: "bg-amber-500" },
  critical: { label: "异常", dot: "bg-rose-500" },
  acknowledged: { label: "已确认", dot: "bg-slate-400 dark:bg-slate-500" },
  // 中文别名容错
  待办: { label: "待办", dot: "bg-slate-400 dark:bg-slate-500" },
  进行中: { label: "进行中", dot: "bg-sky-500" },
  待审核: { label: "待审核", dot: "bg-amber-500" },
  已完成: { label: "已完成", dot: "bg-emerald-500" },
  运行中: { label: "运行中", dot: "bg-emerald-500" },
  已暂停: { label: "已暂停", dot: "bg-amber-500" },
  已归档: { label: "已归档", dot: "bg-slate-400 dark:bg-slate-500" },
  已关闭: { label: "已关闭", dot: "bg-slate-400 dark:bg-slate-500" },
  正常: { label: "正常", dot: "bg-emerald-500" },
  需留意: { label: "需留意", dot: "bg-amber-500" },
  异常: { label: "异常", dot: "bg-rose-500" },
  已确认: { label: "已确认", dot: "bg-slate-400 dark:bg-slate-500" },
};

/** 解析形如 "review -> working" 或 "待审核 → 进行中" 的状态流转字串 */
function parseStatusTransition(content?: string) {
  if (!content) return null;
  const parts = content.split(/\s*->\s*|\s*→\s*/);
  if (parts.length === 2 && parts[0] && parts[1]) {
    return {
      from: parts[0].trim(),
      to: parts[1].trim(),
    };
  }
  return null;
}

/** 获取状态对应的展示名（遵循 i18n）与语义圆点色 */
function getStatusDisplay(
  raw: string,
  t: (key: string) => string,
): { label: string; dot: string } {
  const trimmed = raw.trim();
  const lower = trimmed.toLowerCase();
  const meta = statusInfoMap[lower] || statusInfoMap[trimmed];
  if (meta) {
    return {
      label: t(meta.label),
      dot: meta.dot,
    };
  }
  return {
    label: t(trimmed),
    dot: "bg-muted-foreground/40",
  };
}

/**
 * 待验收与驳回系统卡片事件的视觉样式配置。
 * 巡检事件已独立由 CheckinTimelineItem 以更轻量的可折叠形态呈现，与正式气泡区分轻重。
 */
function getSystemCardStyle(type: string) {
  if (type === "confirm") {
    return {
      container:
        "border-amber-500/30 bg-amber-500/[0.04] dark:border-amber-500/25 dark:bg-amber-500/[0.08]",
      iconWrap:
        "bg-amber-500/15 text-amber-600 dark:bg-amber-500/25 dark:text-amber-400",
      title: "text-amber-700 dark:text-amber-300",
      icon: <ClipboardCheck className="size-3" />,
    };
  }
  if (type === "reject") {
    return {
      container:
        "border-red-500/30 bg-red-500/[0.04] dark:border-red-500/25 dark:bg-red-500/[0.08]",
      iconWrap:
        "bg-red-500/15 text-red-600 dark:bg-red-500/25 dark:text-red-400",
      title: "text-red-700 dark:text-red-300",
      icon: <AlertCircle className="size-3" />,
    };
  }
  return null;
}

function formatEventContent(event: TimelineEvent): string {
  const message = event.type === "message" ? event.message : undefined;
  if (message?.type === "choice" && message.widget) {
    // 选项由独立按钮渲染，这里只拼开场说明与问题；否则复制、引用和正文会混入一份伪造的编号列表。
    const parts: string[] = [];
    if (message.content?.trim()) parts.push(message.content.trim());
    if (message.widget.question?.trim()) parts.push(message.widget.question.trim());
    return parts.join("\n\n");
  }
  return message?.content || event.content || "";
}

/** 气泡上的发送者。内置 Agent 的来源名是 Cycle Agent，界面统一写成 Cycle。 */
function senderLabel(actorKind: string, actorName?: string) {
  if (actorKind === "human") return actorName || "";
  if (!actorName || actorName === "Cycle Agent") return "Cycle";
  return actorName;
}

type AgentCommentKind = "delegate" | "external" | null;

/**
 * 区分非人类 comment 的语义来源：
 * - 携带 source_card_id 才表示来自其他卡片的跨卡片委派（cycledock_send_card_message）；
 * - 其余为外部 MCP 客户端或 Agent 直接发表到当前卡片的评论（add_comment / create_turn）。
 */
function resolveAgentCommentKind(event: TimelineEvent): AgentCommentKind {
  if (event.actor_kind === "human" || event.type !== "comment") {
    return null;
  }
  return event.source_card_id?.trim() ? "delegate" : "external";
}

export type QuotedMessage = {
  id: string;
  sender: string;
  text: string;
};

/** 选择气泡的一次作答：题目由消息与 Attempt 锁定，value 是服务端认可的选项值。 */
export type ChoiceSelection = {
  value: string;
  label: string;
  attemptID: string;
  messageID: string;
};

const MAX_QUOTE_JUMP_HISTORY_PAGES = 10;
/** 「最近聊过」定位本人发言的回溯页数上限：定时任务会堆很多非本人消息，需要比引用跳转更大的预算。 */
const MAX_RECENT_CHAT_ANCHOR_PAGES = 60;
/** 「最近聊过」定位时给卡片详情里 has_more_before 留的到位时间；到点仍找不到才判为找不到。 */
const FOCUS_MESSAGE_SETTLE_MS = 500;

type ExecutionActions = {
  retryingAttemptID?: string;
  regeneratingEventID?: string;
  onRetryAttempt: (
    attemptID: string,
    preferredModelRouteID?: string | null,
  ) => void;
  onRegenerateMessage?: (
    eventID: string,
    preferredModelRouteID: string | null,
  ) => Promise<void>;
  onOpenTrace?: (attemptID: string) => void;
  onReply?: (quote: QuotedMessage) => void;
  onJumpToEvent?: (eventID: string) => void;
  onEditMessage?: (eventID: string, content: string) => Promise<void>;
  /** 选择气泡作答：以选项 value 走 Human /reply，服务端据此创建继承当前 Session 的新 Turn。 */
  onChooseOption?: (choice: ChoiceSelection) => void;
  /** 正在提交的选择气泡消息 ID；提交过程中禁用全部选项，避免重复作答。 */
  choosingMessageID?: string;
  canApproveReview?: boolean;
  approvingReview?: boolean;
  onApproveReview?: () => void;
  canAcknowledgeCheckin?: boolean;
  acknowledgingCheckin?: boolean;
  onAcknowledgeCheckin?: () => void;
  canStartCard?: boolean;
  startingCard?: boolean;
  onStartCard?: () => void;
};

/**
 * 气泡内极简轻引用组件：
 * - 去框、去粗左竖线、去独立发送者行，以开双引号图标 + 截断主题色摘要呈现；
 * - 桌面端 Hover 时呈现浅底高亮，并通过 Portal 在视口安全区域弹出完整引用全文浮层，点击直接平滑回跳；
 * - 移动端/触屏或无可跳转目标时，轻点切换弹出完整浮层，浮层内附「查看原消息」快捷跳转按钮。
 */
function MessageQuoteBlock({
  quote,
  onJump,
  inline = false,
}: {
  quote: CommentQuote;
  onJump?: (eventID: string) => void;
  inline?: boolean;
}) {
  const { t } = useTranslation();
  const fullText = quote.text.trim();
  const preview = formatQuotePreview(fullText, 120);
  const sender = quote.sender.trim() || "Cycle";
  const interactive = Boolean(quote.event_id && onJump);

  const [popoverMode, setPopoverMode] = useState<"closed" | "hover" | "pinned">(
    "closed",
  );
  const [popoverPos, setPopoverPos] = useState<PopoverPlacement | null>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const popoverRef = useRef<HTMLDivElement>(null);
  const closeTimerRef = useRef<number | null>(null);
  const lastPointerTypeRef = useRef<string>("");
  const isOpen = popoverMode !== "closed";

  const clearCloseTimer = useCallback(() => {
    if (closeTimerRef.current !== null) {
      window.clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
  }, []);

  const closePopover = () => {
    clearCloseTimer();
    setPopoverMode("closed");
    setPopoverPos(null);
  };

  const scheduleHoverClose = () => {
    clearCloseTimer();
    closeTimerRef.current = window.setTimeout(() => {
      closeTimerRef.current = null;
      setPopoverMode((prev) => {
        if (prev !== "hover") return prev;
        setPopoverPos(null);
        return "closed";
      });
    }, 140);
  };

  const updatePopoverPosition = useCallback(() => {
    const trigger = triggerRef.current;
    const popover = popoverRef.current;
    if (!trigger || !popover || typeof window === "undefined") return;
    const triggerRect = trigger.getBoundingClientRect();
    const popoverRect = popover.getBoundingClientRect();
    const viewportWidth =
      document.documentElement.clientWidth || window.innerWidth;
    const viewportHeight =
      document.documentElement.clientHeight || window.innerHeight;
    setPopoverPos(
      computeQuotePopoverPosition(
        {
          top: triggerRect.top,
          left: triggerRect.left,
          width: triggerRect.width,
          height: triggerRect.height,
        },
        { width: viewportWidth, height: viewportHeight },
        {
          width: popoverRect.width || 280,
          height: popoverRect.height || 88,
        },
      ),
    );
  }, []);

  useLayoutEffect(() => {
    if (!isOpen) return;
    updatePopoverPosition();
  }, [isOpen, fullText, updatePopoverPosition]);

  useEffect(() => {
    return () => {
      clearCloseTimer();
    };
  }, [clearCloseTimer]);

  useEffect(() => {
    if (!isOpen) return;

    function dismiss() {
      clearCloseTimer();
      setPopoverMode("closed");
      setPopoverPos(null);
    }

    function handlePointerDownOutside(event: PointerEvent) {
      const target = event.target as Node | null;
      if (!target) return;
      if (
        triggerRef.current?.contains(target) ||
        popoverRef.current?.contains(target)
      ) {
        return;
      }
      dismiss();
    }

    function handleKeyDown(event: KeyboardEvent) {
      if (event.key === "Escape") {
        dismiss();
      }
    }

    function handleScroll(event: Event) {
      // 仅忽略浮层内部超长文本自身的滚动，外部时间线或窗口滚动时收起浮层避免悬空漂移。
      const target = event.target as Node | null;
      if (target && popoverRef.current?.contains(target)) return;
      dismiss();
    }

    document.addEventListener("pointerdown", handlePointerDownOutside, true);
    window.addEventListener("keydown", handleKeyDown);
    window.addEventListener("scroll", handleScroll, true);
    window.addEventListener("resize", updatePopoverPosition);
    return () => {
      document.removeEventListener(
        "pointerdown",
        handlePointerDownOutside,
        true,
      );
      window.removeEventListener("keydown", handleKeyDown);
      window.removeEventListener("scroll", handleScroll, true);
      window.removeEventListener("resize", updatePopoverPosition);
    };
  }, [isOpen, clearCloseTimer, updatePopoverPosition]);

  if (!preview) return null;

  const triggerButton = (
    <button
      ref={triggerRef}
      type="button"
      data-quote-ignore="true"
      data-testid="message-quote-block"
      data-quote-layout={inline ? "inline" : "stacked"}
      data-quote-target-event-id={quote.event_id || undefined}
      aria-expanded={isOpen}
      aria-label={
        interactive
          ? t("引用自 {{sender}}，点击查看原消息", { sender })
          : t("引用自 {{sender}}，点击查看完整引用", { sender })
      }
      onPointerDown={(event) => {
        lastPointerTypeRef.current = event.pointerType;
      }}
      onPointerEnter={(event) => {
        if (event.pointerType === "touch" || event.pointerType === "pen") {
          return;
        }
        clearCloseTimer();
        setPopoverMode((prev) => (prev === "pinned" ? "pinned" : "hover"));
      }}
      onPointerLeave={(event) => {
        if (event.pointerType === "touch" || event.pointerType === "pen") {
          return;
        }
        scheduleHoverClose();
      }}
      onFocus={(event) => {
        if (event.currentTarget.matches?.(":focus-visible")) {
          clearCloseTimer();
          setPopoverMode((prev) => (prev === "pinned" ? "pinned" : "hover"));
        }
      }}
      onBlur={(event) => {
        const next = event.relatedTarget as Node | null;
        if (popoverRef.current?.contains(next)) return;
        if (popoverMode === "hover") {
          closePopover();
        }
      }}
      onClick={(event) => {
        event.stopPropagation();
        clearCloseTimer();
        const pointerType = lastPointerTypeRef.current;
        lastPointerTypeRef.current = "";
        const isTouchLike =
          pointerType === "touch" ||
          pointerType === "pen" ||
          (typeof window !== "undefined" &&
            window.matchMedia?.("(hover: none), (pointer: coarse)").matches);
        if (!interactive || isTouchLike) {
          if (popoverMode === "pinned") {
            closePopover();
          } else {
            setPopoverMode("pinned");
          }
          return;
        }
        closePopover();
        onJump?.(quote.event_id);
      }}
      className={cn(
        "inline-flex cursor-pointer items-center gap-1 rounded-md px-1.5 py-0.5 -ml-1.5 text-left text-[13px] leading-[1.35] font-normal text-primary transition-colors duration-150 hover:bg-slate-900/[0.06] focus-visible:bg-slate-900/[0.06] dark:text-sky-300 dark:hover:bg-white/[0.09] dark:focus-visible:bg-white/[0.09]",
        inline
          ? "mr-1.5 max-w-[min(14rem,52vw)] align-[0.05em] sm:max-w-[16.5rem]"
          : "max-w-full",
        isOpen && "bg-slate-900/[0.06] dark:bg-white/[0.09]",
      )}
    >
      <QuoteMarkIcon className="size-2.5 shrink-0 text-primary/75 dark:text-sky-300/85" />
      <span className="min-w-0 truncate">{preview}</span>
    </button>
  );

  const popover =
    isOpen &&
    typeof document !== "undefined" &&
    createPortal(
      <div
        ref={popoverRef}
        role="dialog"
        aria-label={sender}
        data-quote-ignore="true"
        data-testid="message-quote-popover"
        data-placement={popoverPos?.placement ?? "top"}
        style={
          popoverPos
            ? {
                position: "fixed",
                top: `${popoverPos.top}px`,
                left: `${popoverPos.left}px`,
              }
            : {
                position: "fixed",
                top: "-9999px",
                left: "-9999px",
                visibility: "hidden",
              }
        }
        onClick={(event) => event.stopPropagation()}
        onPointerEnter={(event) => {
          if (event.pointerType === "mouse") {
            clearCloseTimer();
          }
        }}
        onPointerLeave={(event) => {
          if (event.pointerType === "mouse") {
            scheduleHoverClose();
          }
        }}
        className="z-[60] w-max max-w-[min(22rem,calc(100vw-24px))] rounded-xl border border-line/85 bg-surface/98 px-3 py-2.5 text-left text-foreground shadow-lg shadow-slate-900/10 backdrop-blur-md animate-in fade-in-0 duration-100 dark:border-line-strong/75 dark:bg-surface/98 dark:shadow-black/45"
      >
        <div className="mb-1.5 flex items-center justify-between gap-3">
          <span className="inline-flex min-w-0 items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
            <QuoteMarkIcon className="size-2.5 shrink-0 text-primary/75 dark:text-sky-300/80" />
            <span className="truncate">{sender}</span>
          </span>
          {interactive && (
            <button
              type="button"
              data-testid="message-quote-jump-button"
              onClick={(event) => {
                event.stopPropagation();
                closePopover();
                onJump?.(quote.event_id);
              }}
              className="inline-flex shrink-0 cursor-pointer items-center gap-0.5 rounded px-1.5 py-0.5 text-[11px] font-medium text-primary transition hover:bg-primary/10 dark:text-sky-300 dark:hover:bg-sky-400/15"
            >
              <span>{t("查看原消息")}</span>
              <CornerUpLeft className="size-3" />
            </button>
          )}
        </div>
        <div className="scrollbar-thin max-h-56 overflow-y-auto pr-1 whitespace-pre-wrap break-words text-[13px] leading-relaxed text-foreground">
          {fullText}
        </div>
      </div>,
      document.body,
    );

  if (inline) {
    return (
      <>
        {triggerButton}
        {popover}
      </>
    );
  }

  return (
    <div data-quote-ignore="true" className="mb-1.5 flex max-w-full">
      {triggerButton}
      {popover}
    </div>
  );
}

function TimeSeparator({ value }: { value: string }) {
  const { i18n } = useTranslation();
  const time = new Date(value);
  return (
    <div
      role="separator"
      data-time-separator
      className="flex items-center justify-center py-2 text-[11px]"
    >
      <span className="rounded-md border border-line/60 bg-surface px-3 py-1 font-medium text-muted-foreground shadow-xs">
        {time.toLocaleString(i18n.language === "en" ? "en-US" : "zh-CN", {
          month: "short",
          day: "numeric",
          hour: "2-digit",
          minute: "2-digit",
        })}
      </span>
    </div>
  );
}

function UnreadMessageDivider({
  count,
  compact = false,
  hasTimeSeparatorAbove = false,
  dividerRef,
}: {
  count: number;
  compact?: boolean;
  hasTimeSeparatorAbove?: boolean;
  dividerRef?: Ref<HTMLDivElement>;
}) {
  const { t } = useTranslation();
  const label =
    count === 1
      ? t("1 条未读消息")
      : count > 1
        ? t("{{count}} 条未读消息", { count })
        : t("以下为未读消息");
  return (
    <div
      ref={dividerRef}
      role="separator"
      data-unread-divider
      data-unread-count={count}
      data-testid="unread-message-divider"
      aria-label={label}
      className={`flex items-center gap-3 select-none ${
        hasTimeSeparatorAbove
          ? "pt-1 pb-2.5"
          : compact
            ? "py-2"
            : "py-2.5"
      }`}
    >
      <span
        aria-hidden="true"
        className="h-px flex-1 bg-gradient-to-r from-transparent via-primary/35 to-primary/55 dark:via-sky-400/35 dark:to-sky-400/55"
      />
      <span className="inline-flex shrink-0 items-center gap-1.5 rounded-full border border-primary/25 bg-primary/8 px-3 py-0.5 text-[11px] font-medium tracking-wide text-primary shadow-2xs dark:border-sky-400/30 dark:bg-sky-400/12 dark:text-sky-300">
        <span
          aria-hidden="true"
          className="size-1.5 rounded-full bg-primary dark:bg-sky-400"
        />
        <span>{label}</span>
      </span>
      <span
        aria-hidden="true"
        className="h-px flex-1 bg-gradient-to-l from-transparent via-primary/35 to-primary/55 dark:via-sky-400/35 dark:to-sky-400/55"
      />
    </div>
  );
}

function EventRow({
  event,
  cardID,
  cardKind,
  cardPreferredRouteID,
  attempts,
  headerAttempts,
  toolApprovalAttempt,
  showSender,
  origin,
  preview,
  previewStatus,
  replyModel,
  live,
  isLatest = false,
  willTruncateFollowing = false,
  cardRunning = false,
  lastHumanSequence = 0,
  compact = false,
  ...actions
}: {
  event: TimelineEvent;
  cardID?: string;
  cardKind?: CardKind;
  cardPreferredRouteID?: string | null;
  attempts: ExecutionAttempt[];
  headerAttempts: Attempt[];
  toolApprovalAttempt?: Attempt;
  showSender: boolean;
  /** 本轮触发来源；同一 Turn 只在首个气泡的署名行加一次浅色后缀。 */
  origin?: NonNullable<Attempt["origin"]>;
  preview?: LiveReply;
  previewStatus?: string;
  replyModel?: string;
  live: LiveAttempt | null;
  isLatest?: boolean;
  willTruncateFollowing?: boolean;
  cardRunning?: boolean;
  /** 时间线上最后一条人类消息的序号，用于判断选择气泡是否仍未被回答。 */
  lastHumanSequence?: number;
  compact?: boolean;
} & ExecutionActions) {
  const { t } = useTranslation();
  const [copied, setCopied] = useState(false);
  const [showTime, setShowTime] = useState(false);
  const [touchActive, setTouchActive] = useState(false);
  const [editing, setEditing] = useState(false);
  const [editDraft, setEditDraft] = useState("");
  const [submittingEdit, setSubmittingEdit] = useState(false);
  const bubbleRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!touchActive) return;
    function handleOutsidePointerDown(event: PointerEvent) {
      const target = event.target as HTMLElement | null;
      if (!target) return;
      if (bubbleRef.current?.contains(target)) return;
      if (
        target.closest(
          "[data-radix-popper-content-wrapper], [role='menu'], [role='dialog']",
        )
      ) {
        return;
      }
      setTouchActive(false);
    }
    document.addEventListener("pointerdown", handleOutsidePointerDown);
    return () => {
      document.removeEventListener("pointerdown", handleOutsidePointerDown);
    };
  }, [touchActive]);

  const system = systemTypes.has(event.type);
  const human = event.actor_kind === "human";
  const commentKind = resolveAgentCommentKind(event);
  const sourceCardID = event.source_card_id?.trim() || "";
  const message = event.type === "message" ? event.message : undefined;
  const commentAttachments =
    event.type === "comment" ? event.message?.attachments : undefined;
  // 选择气泡的选项渲染成按钮：点击即以 value 走 Human /reply，由服务端校验后创建继承当前 Session 的新 Turn。
  // 只有「本题之后还没有人类新消息」且卡片没在运行时保持可点；历史问题保留按钮但置灰，避免误以为可以重新作答。
  const choiceOptions =
    message?.type === "choice" ? message.widget?.options ?? [] : [];
  const choiceOpen =
    Boolean(actions.onChooseOption) &&
    choiceOptions.length > 0 &&
    !cardRunning &&
    event.sequence > lastHumanSequence &&
    Boolean(event.attempt_id);
  if (event.type === "tool_approval") {
    return (
      <div id={"event-" + event.id} data-sequence={event.sequence}>
        <ToolApprovalCard
          cardID={cardID}
          approval={event.tool_approval}
          fallbackContent={event.content}
          senderName={senderLabel(event.actor_kind, event.actor_name) || "Cycle"}
          completedAttempt={toolApprovalAttempt}
          onOpenTrace={actions.onOpenTrace}
        />
        {attempts.length > 0 && (
          <div className="mt-3">
            <ExecutionStatus attempts={attempts} live={live} {...actions} />
          </div>
        )}
      </div>
    );
  }
  if (system) {
    if (event.type === "checkin") {
      return (
        <>
          <CheckinTimelineItem
            event={event}
            canAcknowledge={actions.canAcknowledgeCheckin}
            acknowledging={actions.acknowledgingCheckin}
            onAcknowledge={actions.onAcknowledgeCheckin}
          />
          {attempts.length > 0 && (
            <div className="mt-3">
              <ExecutionStatus attempts={attempts} live={live} {...actions} />
            </div>
          )}
        </>
      );
    }
    const cardStyle = getSystemCardStyle(event.type);
    if (cardStyle) {
      const isConfirm = event.type === "confirm";
      const showApproveAction = Boolean(
        isConfirm && actions.canApproveReview && actions.onApproveReview,
      );
      return (
        <>
          <ChatBubble
            id={"event-" + event.id}
            data-sequence={event.sequence}
            data-message-group-start={showSender}
            variant="received"
            className="w-fit max-w-[94%] sm:max-w-[85%]"
          >
            <div className="flex min-w-0 flex-col items-start">
              {showSender && (
                <div className="mb-1.5 flex min-w-0 flex-nowrap items-center gap-x-1 text-xs text-muted-foreground">
                  <span className="shrink-0 font-semibold text-foreground/80">
                    {senderLabel(event.actor_kind, event.actor_name) || "Cycle"}
                  </span>
                  {origin && <TurnOriginSuffix origin={origin} />}
                </div>
              )}

              <ChatBubbleMessage
                variant="received"
                className={`w-fit max-w-full rounded-2xl border px-4 py-3 shadow-xs transition-colors ${cardStyle.container}`}
              >
                <div className="mb-2 flex items-center gap-2 border-b border-line/60 pb-2">
                  <span
                    className={`grid size-5 shrink-0 place-items-center rounded-full ${cardStyle.iconWrap}`}
                  >
                    {cardStyle.icon}
                  </span>
                  <span
                    className={`text-xs font-semibold tracking-wide ${cardStyle.title}`}
                  >
                    {t(labels[event.type] || event.type)}
                  </span>
                  {event.created_at && (
                    <span className="ml-auto pl-3 text-[11px] text-faint">
                      {new Date(event.created_at).toLocaleTimeString([], {
                        hour: "2-digit",
                        minute: "2-digit",
                      })}
                    </span>
                  )}
                </div>

                {event.content && <RichText content={event.content} />}

                {showApproveAction && (
                  <div className="mt-3 flex items-center justify-end border-t border-line/60 pt-2.5">
                    <button
                      type="button"
                      disabled={actions.approvingReview}
                      onClick={actions.onApproveReview}
                      className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg bg-emerald-600 px-3 py-1.5 text-xs font-medium text-white shadow-2xs transition hover:bg-emerald-500 active:scale-95 disabled:cursor-not-allowed disabled:opacity-50"
                    >
                      <Check className="size-3.5" />
                      <span>{t("通过验收")}</span>
                    </button>
                  </div>
                )}
              </ChatBubbleMessage>
            </div>
          </ChatBubble>
          {attempts.length > 0 && (
            <div className="mt-3">
              <ExecutionStatus attempts={attempts} live={live} {...actions} />
            </div>
          )}
        </>
      );
    }
    if (event.type === "status_change" || event.type === "checkin_ack") {
      const transition = parseStatusTransition(event.content);
      const fromMeta = transition ? getStatusDisplay(transition.from, t) : null;
      const toMeta = transition ? getStatusDisplay(transition.to, t) : null;
      return (
        <>
          <div
            id={"event-" + event.id}
            className="flex justify-center py-0.5 text-xs select-none"
            data-sequence={event.sequence}
            data-status-change
            title={
              event.created_at
                ? `${event.actor_name ? senderLabel(event.actor_kind, event.actor_name) + " · " : ""}${new Date(event.created_at).toLocaleString()}`
                : undefined
            }
          >
            <span className="inline-flex max-w-[90%] items-center gap-1.5 rounded-full border border-line/50 bg-muted/20 dark:bg-muted/10 px-2.5 py-0.5 text-[11px] text-muted-foreground transition-colors hover:bg-muted/30">
              <span className="text-muted-foreground/60 font-normal">
                {t(labels[event.type] || "状态变化")}
              </span>
              <span className="text-muted-foreground/30 font-normal">·</span>
              {fromMeta && toMeta ? (
                <>
                  <span className="inline-flex items-center gap-1 font-medium text-foreground/80">
                    <span
                      className={cn(
                        "size-1.5 rounded-full shrink-0",
                        fromMeta.dot,
                      )}
                    />
                    <span>{fromMeta.label}</span>
                  </span>
                  <span className="text-muted-foreground/40 text-[10px] select-none">
                    →
                  </span>
                  <span className="inline-flex items-center gap-1 font-medium text-foreground/80">
                    <span
                      className={cn(
                        "size-1.5 rounded-full shrink-0",
                        toMeta.dot,
                      )}
                    />
                    <span>{toMeta.label}</span>
                  </span>
                </>
              ) : (
                <span className="font-medium text-foreground/80">
                  {event.content}
                </span>
              )}
            </span>
          </div>
          {attempts.length > 0 && (
            <div className="mt-3">
              <ExecutionStatus attempts={attempts} live={live} {...actions} />
            </div>
          )}
        </>
      );
    }
    return (
      <>
        <div
          id={"event-" + event.id}
          className="flex justify-center py-1.5"
          data-sequence={event.sequence}
        >
          <span className="inline-flex max-w-[90%] items-center justify-center gap-1.5 rounded-md border border-line/60 bg-surface px-3 py-1 text-center text-xs text-muted-foreground">
            <span>
              {t(labels[event.type] || event.type)} · {event.content}
            </span>
          </span>
        </div>
        {attempts.length > 0 && (
          <div className="mt-3">
            <ExecutionStatus attempts={attempts} live={live} {...actions} />
          </div>
        )}
      </>
    );
  }

  const formattedTime = event.created_at
    ? new Date(event.created_at).toLocaleTimeString([], {
        hour: "2-digit",
        minute: "2-digit",
      })
    : "";

  const fullTime = event.created_at
    ? new Date(event.created_at).toLocaleString([], {
        year: "numeric",
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
        second: "2-digit",
      })
    : "";

  const hasMetadata = Boolean(
    headerAttempts.length > 0 ||
      (preview &&
        !live?.finished &&
        event.attempt_id === live?.attemptID) ||
      (preview?.failed &&
        !["cancelled", "superseded"].includes(previewStatus || "")),
  );

  const hasActiveAttempt =
    headerAttempts.some((attempt) => attempt.status === "running") ||
    Boolean(
      preview &&
        !live?.finished &&
        event.attempt_id === live?.attemptID,
    );

  const activeDeviceName =
    isLatest &&
    !live?.finished &&
    live?.deviceName &&
    (event.attempt_id === live?.attemptID ||
      headerAttempts.some((attempt) => attempt.id === live?.attemptID))
      ? live.deviceName
      : undefined;

  const rawText = formatEventContent(event);
  const messageQuote = event.message?.quote;
  const displaySender =
    senderLabel(event.actor_kind, event.actor_name) ||
    (human ? t("你") : "Cycle");

  async function handleCopy() {
    if (!rawText) return;
    try {
      await navigator.clipboard.writeText(rawText);
      setCopied(true);
      toast.success(t("已复制到剪贴板"));
      setTimeout(() => setCopied(false), 2000);
    } catch {
      toast.error(t("复制失败"));
    }
  }

  function handleReply() {
    const normalized = normalizeQuoteText(rawText);
    if (!normalized || !actions.onReply) return;
    actions.onReply({
      id: event.id,
      sender: displaySender,
      text: normalized,
    });
  }

  const canEdit = Boolean(
    human && event.type === "comment" && actions.onEditMessage,
  );

  // 支持对已落库的 AI 回复气泡（含 finding/result）以及人类消息气泡触发重试/换模型重跑；
  // 排除尚未落库或正在流式输出的预览气泡（无 persisted eventID），以及非对话消息（如跨卡片委派与外部评论 comment）。
  const isStreamingPreview = Boolean(preview && !preview.eventID);
  const canRegenerate = Boolean(
    actions.onRegenerateMessage &&
      !isStreamingPreview &&
      !hasActiveAttempt &&
      (human
        ? event.type === "comment"
        : event.type === "message" ||
          event.type === "finding" ||
          event.type === "result"),
  );
  const isRegeneratingThis = actions.regeneratingEventID === event.id;
  const regenerateDisabled = Boolean(
    (actions.regeneratingEventID && !isRegeneratingThis) ||
      (cardRunning && !isRegeneratingThis),
  );

  function handleStartEdit() {
    if (!canEdit) return;
    setEditDraft(rawText);
    setEditing(true);
    setTouchActive(false);
  }

  async function handleSubmitEdit() {
    const trimmed = editDraft.trim();
    if (!trimmed || !actions.onEditMessage || submittingEdit) return;
    setSubmittingEdit(true);
    try {
      await actions.onEditMessage(event.id, trimmed);
      setEditing(false);
    } catch (error) {
      toast.error(error instanceof Error ? error.message : t("编辑失败"));
    } finally {
      setSubmittingEdit(false);
    }
  }

  if (editing) {
    return (
      <div
        id={"event-" + event.id}
        data-sequence={event.sequence}
        className={`ml-auto w-full ${compact ? "max-w-[92%]" : "max-w-[94%] sm:max-w-xl"}`}
      >
        <div className="rounded-2xl border border-primary/40 bg-surface p-3 shadow-xs">
          <textarea
            value={editDraft}
            onChange={(e) => setEditDraft(e.target.value)}
            disabled={submittingEdit}
            autoFocus
            rows={Math.min(8, Math.max(2, editDraft.split("\n").length))}
            onKeyDown={(e) => {
              if (e.key === "Escape" && !submittingEdit) {
                e.preventDefault();
                setEditing(false);
              } else if (
                e.key === "Enter" &&
                (e.metaKey || e.ctrlKey) &&
                !submittingEdit
              ) {
                e.preventDefault();
                void handleSubmitEdit();
              }
            }}
            className="w-full resize-none bg-transparent text-sm leading-relaxed text-foreground outline-none placeholder:text-faint"
            placeholder={t("输入修改后的消息内容...")}
          />
          <div className="mt-2.5 flex items-center justify-between gap-2 border-t border-line/60 pt-2">
            <span className="text-[11px] text-faint">
              {t("修改后将清除后续记录并重新回答")}
            </span>
            <div className="flex items-center gap-1.5">
              <button
                type="button"
                disabled={submittingEdit}
                onClick={() => setEditing(false)}
                className="rounded-lg px-2.5 py-1 text-xs font-medium text-muted-foreground transition hover:bg-muted hover:text-foreground disabled:opacity-50"
              >
                {t("取消")}
              </button>
              <button
                type="button"
                disabled={submittingEdit || !editDraft.trim()}
                onClick={() => void handleSubmitEdit()}
                className="inline-flex items-center gap-1.5 rounded-lg bg-primary px-3 py-1 text-xs font-medium text-primary-foreground shadow-2xs transition hover:bg-primary/90 disabled:opacity-50"
              >
                {submittingEdit && (
                  <Loader2 className="size-3 animate-spin" />
                )}
                <span>{t("重新发送")}</span>
              </button>
            </div>
          </div>
        </div>
      </div>
    );
  }

  return (
    <>
      <ChatBubble
        ref={bubbleRef}
        id={"event-" + event.id}
        data-event-id={event.id}
        data-sequence={event.sequence}
        data-message-group-start={showSender}
        variant={human ? "sent" : "received"}
        className={`w-fit ${compact ? "max-w-[88%]" : "max-w-[92%] sm:max-w-[85%]"} ${human ? "ml-auto" : ""}`}
      >
        <div
          className={`flex min-w-0 flex-col ${human ? "items-end" : "items-start"}`}
        >
          {showSender && !human && (
            <div className="mb-1.5 flex min-w-0 flex-nowrap items-center gap-x-1 text-xs text-muted-foreground">
              <span className="shrink-0 font-semibold text-foreground/80">
                {senderLabel(event.actor_kind, event.actor_name)}
              </span>
              {origin && <TurnOriginSuffix origin={origin} />}
              {commentKind === "delegate" && sourceCardID && (
                <Link
                  to={`/cards/${sourceCardID}`}
                  className="inline-flex max-w-full min-w-0 items-center gap-1 rounded-full border border-indigo-200/80 bg-indigo-50/80 px-2 py-0.5 text-[11px] font-medium text-indigo-700 transition hover:bg-indigo-100 hover:text-indigo-800 dark:border-indigo-800/80 dark:bg-indigo-950/50 dark:text-indigo-300 dark:hover:bg-indigo-900/60 dark:hover:text-indigo-200"
                  title={t("查看来源会话: {{title}}", {
                    title: event.source_card_title || t("未命名卡片"),
                  })}
                >
                  <CornerDownRight className="h-3 w-3 shrink-0" />
                  <span className="truncate">
                    {t("跨卡片委派")}: 「{event.source_card_title || t("来源卡片")}」
                  </span>
                </Link>
              )}
              {commentKind === "external" && (
                <span className="inline-flex max-w-full items-center gap-1 rounded-full border border-teal-200/90 bg-teal-50/85 px-2 py-0.5 text-[11px] font-medium text-teal-700 dark:border-teal-700/70 dark:bg-teal-950/55 dark:text-teal-300">
                  <MessageSquareText className="h-3 w-3 shrink-0" />
                  <span>{t("外部评论")}</span>
                </span>
              )}
              {hasMetadata && (
                <div
                  className={`inline-flex items-center gap-x-2 transition-opacity duration-150 ${
                    hasActiveAttempt || touchActive
                      ? "opacity-100"
                      : "opacity-0 group-hover:opacity-100 group-focus-within:opacity-100"
                  }`}
                >
                  <span className="select-none text-[10px] text-muted-foreground/40">
                    •
                  </span>
                  <div className="inline-flex items-center gap-1.5 text-[11px] font-normal text-faint">
                    {preview &&
                      !live?.finished &&
                      event.attempt_id === live?.attemptID &&
                      !headerAttempts.length && (
                        <RunDuration startedAt={live?.startedAt} active />
                      )}
                    {preview?.failed &&
                      !["cancelled", "superseded"].includes(
                        previewStatus || "",
                      ) && (
                        <span className="text-[11px] font-normal text-faint">
                          {t("消息未发送")}
                        </span>
                      )}
                    {headerAttempts.map((attempt) => (
                      <AttemptMetadata
                        key={attempt.id}
                        attempt={attempt}
                        cardKind={cardKind}
                        cardPreferredRouteID={cardPreferredRouteID}
                        {...actions}
                      />
                    ))}
                  </div>
                </div>
              )}
            </div>
          )}

          <div className="flex flex-wrap items-end gap-2.5 max-w-full">
            <ChatBubbleMessage
              variant={human ? "sent" : "received"}
              onClick={(e) => {
                const target = e.target as HTMLElement;
                if (
                  target.closest(
                    "a, button, input, textarea, [role='menuitem']",
                  )
                ) {
                  return;
                }
                if (
                  typeof window !== "undefined" &&
                  window.getSelection()?.toString().trim()
                ) {
                  return;
                }
                setTouchActive((prev) => !prev);
              }}
              className={`w-fit max-w-full ${
                commentKind === "delegate"
                  ? "border border-indigo-200/70 bg-indigo-50/40 text-foreground dark:border-indigo-800/60 dark:bg-indigo-950/20"
                  : commentKind === "external"
                    ? "border border-teal-200/80 bg-teal-50/45 text-foreground dark:border-teal-800/70 dark:bg-teal-950/25"
                    : ""
              }`}
            >
            {messageQuote &&
            canRenderInlineQuote(rawText, {
              hasPrefix:
                event.type === "finding" || event.type === "result",
              hasAttachments: Boolean(
                (commentAttachments && commentAttachments.length > 0) ||
                  (message?.type === "attachment" && message.url),
              ),
              hasImages: Boolean(message?.images && message.images.length > 0),
            }) ? (
              <div className="min-w-0 text-[15px] leading-[1.62] break-words">
                <MessageQuoteBlock
                  quote={messageQuote}
                  onJump={actions.onJumpToEvent}
                  inline
                />
                <span
                  data-quote-message-body="true"
                  data-quote-event-id={
                    !isStreamingPreview ? event.id : undefined
                  }
                  data-quote-sender={displaySender}
                >
                  <RichText content={rawText} inline />
                </span>
              </div>
            ) : (
              <>
                {messageQuote && (
                  <MessageQuoteBlock
                    quote={messageQuote}
                    onJump={actions.onJumpToEvent}
                  />
                )}
                {(event.type === "finding" || event.type === "result") && (
                  <p
                    data-quote-ignore="true"
                    className={`mb-1 text-xs font-semibold ${event.type === "finding" ? "text-sky-700 dark:text-sky-400" : "text-emerald-700 dark:text-emerald-400"}`}
                  >
                    {t(event.type === "finding" ? "发现" : "结果")}
                  </p>
                )}
                {rawText && (
                  <div
                    data-quote-message-body="true"
                    data-quote-event-id={
                      !isStreamingPreview ? event.id : undefined
                    }
                    data-quote-sender={displaySender}
                  >
                    <RichText content={rawText} />
                  </div>
                )}
              </>
            )}
            {choiceOptions.length > 0 && (
              <div
                data-quote-ignore="true"
                data-choice-options="true"
                className="mt-2.5 flex flex-col gap-1.5"
              >
                {choiceOptions.map((option) => (
                  <button
                    key={option.value}
                    type="button"
                    data-choice-option={option.value}
                    disabled={!choiceOpen || Boolean(actions.choosingMessageID)}
                    onClick={() => {
                      if (!choiceOpen || !event.attempt_id) return;
                      actions.onChooseOption?.({
                        value: option.value,
                        label: option.label || option.value,
                        attemptID: event.attempt_id,
                        messageID: event.id,
                      });
                    }}
                    className="rounded-xl border border-primary/30 bg-surface px-3 py-2 text-left text-sm text-foreground transition hover:border-primary/60 hover:bg-primary/5 disabled:cursor-default disabled:opacity-55"
                  >
                    {option.label || option.value}
                  </button>
                ))}
              </div>
            )}
            {commentAttachments && commentAttachments.length > 0 && (
              <div data-quote-ignore="true">
                <MessageAttachmentGrid attachments={commentAttachments} />
              </div>
            )}
            {message?.type === "attachment" && message.url && (
              <a
                data-quote-ignore="true"
                href={message.url}
                target="_blank"
                rel="noopener noreferrer"
                className="mt-2 block break-all text-sm text-sky-700 underline underline-offset-2 dark:text-sky-400"
              >
                {message.alt || message.url}
              </a>
            )}
            {message?.images && message.images.length > 0 && (
              <MessageImageGallery
                images={message.images}
                alt={message.alt}
                hasContentAbove={Boolean(
                  messageQuote ||
                    event.type === "finding" ||
                    event.type === "result" ||
                    rawText ||
                    (commentAttachments && commentAttachments.length > 0) ||
                    (message?.type === "attachment" && message.url),
                )}
              />
            )}
            {showTime && formattedTime && (
              <div data-quote-ignore="true">
                <ChatBubbleTimestamp
                  timestamp={formattedTime}
                  status={human ? "read" : undefined}
                />
              </div>
            )}
          </ChatBubbleMessage>
          {activeDeviceName && (
            <div className="self-end pb-1 shrink-0">
              <OperatingDevice name={activeDeviceName} />
            </div>
          )}
        </div>
      </div>

        {rawText && (
          <ChatBubbleActionWrapper
            className={
              compact
                ? `${touchActive ? "pointer-events-auto opacity-100" : "pointer-events-none"} absolute -bottom-3 z-10 pb-0 group-hover:pointer-events-auto group-focus-within:pointer-events-auto group-focus-within:opacity-100 has-[[data-state=open]]:pointer-events-auto has-[[data-state=open]]:opacity-100 ${human ? "right-1" : "left-1"}`
                : `${touchActive ? "opacity-100 max-sm:pointer-events-auto" : "max-sm:pointer-events-none"} max-sm:absolute max-sm:-bottom-3 max-sm:z-10 max-sm:pb-0 max-sm:group-hover:pointer-events-auto max-sm:group-focus-within:pointer-events-auto group-focus-within:opacity-100 max-sm:has-[[data-state=open]]:pointer-events-auto has-[[data-state=open]]:opacity-100 ${human ? "max-sm:right-1" : "max-sm:left-1"}`
            }
          >
            <ChatBubbleAction
              icon={
                copied ? (
                  <Check className="size-3.5 text-primary" />
                ) : (
                  <Copy className="size-3.5" />
                )
              }
              title={copied ? t("已复制") : t("复制全文")}
              aria-label={t("复制全文")}
              onClick={handleCopy}
            />
            {canEdit && (
              <ChatBubbleAction
                icon={<Pencil className="size-3.5" />}
                title={t("编辑并重新回答")}
                aria-label={t("编辑并重新回答")}
                onClick={handleStartEdit}
              />
            )}
            {canRegenerate && actions.onRegenerateMessage && (
              <BubbleRetryMenu
                replyModel={replyModel}
                cardKind={cardKind}
                cardPreferredRouteID={cardPreferredRouteID}
                align={human ? "end" : "start"}
                willTruncateFollowing={willTruncateFollowing}
                loading={isRegeneratingThis}
                disabled={regenerateDisabled}
                onOpenChange={(open) => {
                  if (open) setTouchActive(true);
                }}
                onConfirmRetry={async (preferredModelRouteID) => {
                  try {
                    await actions.onRegenerateMessage?.(
                      event.id,
                      preferredModelRouteID,
                    );
                    setTouchActive(false);
                  } catch (error) {
                    toast.error(
                      error instanceof Error
                        ? error.message
                        : t("重新回答失败"),
                    );
                  }
                }}
                renderTrigger={({ onClick, disabled, title, icon }) => (
                  <ChatBubbleAction
                    data-bubble-retry-trigger
                    icon={icon}
                    disabled={disabled}
                    title={
                      cardRunning && !isRegeneratingThis
                        ? t("当前正在生成回答，请稍候重试")
                        : title
                    }
                    aria-label={title}
                    onClick={onClick}
                    className="disabled:cursor-not-allowed disabled:opacity-45"
                  />
                )}
              />
            )}
            {actions.onReply && (
              <ChatBubbleAction
                icon={<Reply className="size-3.5" />}
                title={t("引用回复")}
                aria-label={t("引用回复")}
                onClick={handleReply}
              />
            )}
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <ChatBubbleAction
                  icon={<MoreHorizontal className="size-3.5" />}
                  title={t("具体时间与更多")}
                  aria-label={t("具体时间与更多")}
                />
              </DropdownMenuTrigger>
              <DropdownMenuContent
                align={human ? "end" : "start"}
                className="w-auto min-w-[170px] p-1.5 shadow-md"
              >
                {!human && replyModel && (
                  <div className="flex items-center gap-2 px-2.5 py-1.5 text-xs text-muted-foreground select-none">
                    <Bot className="size-3.5 text-primary shrink-0" />
                    <div className="flex flex-col">
                      <span className="text-[10px] text-faint">
                        {t("回复模型")}
                      </span>
                      <span className="font-semibold text-foreground text-xs break-all">
                        {replyModel}
                      </span>
                    </div>
                  </div>
                )}
                <div className="flex items-center gap-2 px-2.5 py-1.5 text-xs text-muted-foreground select-none">
                  <Clock className="size-3.5 text-primary shrink-0" />
                  <div className="flex flex-col">
                    <span className="text-[10px] text-faint">
                      {t("具体时间")}
                    </span>
                    <span className="font-semibold text-foreground text-xs">
                      {fullTime || formattedTime}
                    </span>
                  </div>
                </div>
                <DropdownMenuSeparator className="my-1" />
                <DropdownMenuItem
                  onClick={() => setShowTime((v) => !v)}
                  className="text-xs cursor-pointer flex items-center gap-2"
                >
                  <Clock className="size-3.5 text-muted-foreground" />
                  <span>
                    {showTime ? t("隐藏气泡时间") : t("在气泡中显示时间")}
                  </span>
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </ChatBubbleActionWrapper>
        )}
      </ChatBubble>
      {attempts.length > 0 && (
        <div className="mt-3">
          <ExecutionStatus
            attempts={attempts}
            live={live}
            cardKind={cardKind}
            cardPreferredRouteID={cardPreferredRouteID}
            {...actions}
          />
        </div>
      )}
    </>
  );
}

function ConversationEmptyCardDescription({ description }: { description?: string }) {
  const { t } = useTranslation();
  const [expanded, setExpanded] = useState(false);
  const trimmed = description?.trim();

  if (!trimmed) {
    return (
      <div className="px-5 py-4 sm:px-6 sm:py-5">
        <p className="text-xs text-faint">
          {t("暂无卡片详细描述")}
        </p>
      </div>
    );
  }

  const isLong = trimmed.length > 240 || trimmed.split("\n").length > 4;

  return (
    <div className="px-5 py-4 sm:px-6 sm:py-5 space-y-2">
      <div
        className={`relative overflow-hidden transition-all ${
          !expanded && isLong ? "max-h-28" : "max-h-[50vh] overflow-y-auto pr-1 scrollbar-thin"
        }`}
      >
        <RichText
          content={trimmed}
          className="text-sm leading-relaxed text-secondary-foreground"
        />
        {!expanded && isLong && (
          <div className="pointer-events-none absolute inset-x-0 bottom-0 h-10 bg-gradient-to-t from-surface to-transparent" />
        )}
      </div>
      {isLong && (
        <div className="flex justify-end pt-1">
          <button
            type="button"
            onClick={() => setExpanded((prev) => !prev)}
            className="inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs font-medium text-muted-foreground hover:text-foreground hover:bg-muted/50 transition cursor-pointer"
          >
            <span>{expanded ? t("收起描述") : t("展开全部描述")}</span>
            {expanded ? <ChevronUp className="size-3.5" /> : <ChevronDown className="size-3.5" />}
          </button>
        </div>
      )}
    </div>
  );
}

export function ConversationView({
  card,
  events,
  live,
  cardKind,
  pendingTurns,
  currentAttempt,
  attemptHistory,
  bottomSpacerClass = "h-28 shrink-0 sm:h-32",
  bottomInsetPx,
  compact = false,
  hasMoreBefore = false,
  loadingMoreBefore = false,
  onLoadMoreBefore,
  onSelectionQuoteChange,
  unreadDividerAfterSequence = null,
  onNearBottomChange,
  focusMessage = null,
  initialJumpEventID,
  ...actions
}: {
  card?: Card;
  events: TimelineEvent[];
  live: LiveAttempt | null;
  cardKind: CardKind;
  pendingTurns: PendingTurn[];
  currentAttempt: Attempt | null;
  attemptHistory: Attempt[];
  bottomSpacerClass?: string;
  bottomInsetPx?: number;
  compact?: boolean;
  hasMoreBefore?: boolean;
  loadingMoreBefore?: boolean;
  onLoadMoreBefore?: () => Promise<boolean> | void;
  /** 移动端触屏选区变化回调；桌面端使用选区浮钮，不通过此回调展示底部动作条。 */
  onSelectionQuoteChange?: (quote: QuotedMessage | null) => void;
  /** 本次会话锁定的未读消息水位线；大于该序号的首条可见消息上方渲染未读分隔符。 */
  unreadDividerAfterSequence?: number | null;
  /** 向外同步消息列表是否接近底部，供翻看历史时判断新到消息是否触发未读分隔符。 */
  onNearBottomChange?: (nearBottom: boolean) => void;
  /** 「最近聊过」点选带来的定位请求：回到本人那条发言并把视图居中，而不是停在最新消息。 */
  focusMessage?: { eventID: string; nonce: string } | null;
  /** 首页概要深链带来的来源消息 ID：会话首次出现消息后定位并高亮一次。 */
  initialJumpEventID?: string;
} & ExecutionActions) {
  const { t } = useTranslation();
  const bottom = useRef<HTMLDivElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const unreadDividerElRef = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  const [showLatest, setShowLatest] = useState(false);
  // 用户离开底部那一刻已看到的最新消息序号；下方新到条数由它推导，回到底部即清空。
  // 口径与未读分隔符一致（只算 comment / message），不会把上方历史未读算成下方新消息。
  const [belowBaseline, setBelowBaseline] = useState<number | null>(null);
  // 平滑回到最新途中：不要把还没有到底的中间状态又当成「用户在看历史」。
  const jumpingToLatestRef = useRef(false);
  const jumpFallbackTimerRef = useRef<number | null>(null);
  // 记录本次会话里已经被用户「看过」的未读水位线：点浮标跳转或自己滚到未读起点时写入。
  // 与水位线值比较而不是布尔标记，新一段未读到来自动重新出现浮标，也免去切卡时的显式重置。
  const [seenUnreadAnchor, setSeenUnreadAnchor] = useState<number | null>(null);
  const [desktopSelectionPopover, setDesktopSelectionPopover] = useState<{
    quote: QuotedMessage;
    top: number;
    left: number;
    placement: "top" | "bottom";
  } | null>(null);
  const highlightTimerRef = useRef<number | null>(null);
  const highlightedElRef = useRef<HTMLElement | null>(null);
  const jumpRequestRef = useRef(0);
  const onReplyRef = useRef(actions.onReply);
  const onSelectionQuoteChangeRef = useRef(onSelectionQuoteChange);
  const onLoadMoreBeforeRef = useRef(onLoadMoreBefore);
  const onNearBottomChangeRef = useRef(onNearBottomChange);
  const hasMoreBeforeRef = useRef(hasMoreBefore);
  useEffect(() => {
    onReplyRef.current = actions.onReply;
    onSelectionQuoteChangeRef.current = onSelectionQuoteChange;
    onLoadMoreBeforeRef.current = onLoadMoreBefore;
    onNearBottomChangeRef.current = onNearBottomChange;
    hasMoreBeforeRef.current = hasMoreBefore;
  });

  const executions = useMemo(
    () => [...attemptHistory, ...(currentAttempt ? [currentAttempt] : [])],
    [attemptHistory, currentAttempt],
  );

  // 只有已经被领取的输入进入对话，排队输入由输入框上方的列表承载。
  // 传入 executions 以便按业务轮次交错呈现一问一答，而非按入队时的物理 sequence 扎堆。
  const orderedEvents = useMemo(() => {
    const pendingEventIDs = new Set(
      pendingTurns.map((turn) => turn.source_event_id),
    );
    return orderTimelineEvents(events, executions).filter(
      (event) => !pendingEventIDs.has(event.id),
    );
  }, [events, pendingTurns, executions]);
  // 上一轮的输出即便还没进入 REST 执行历史也先保留：正文只要还没出现在已放出的时间线上，
  // 就要继续显示原气泡；正式事件上屏后再由 selectPendingReplies 过滤掉，避免跨轮空窗。
  const liveOutputs = [...(live?.previous || []), ...(live ? [live] : [])];
  // 预览转正式消息后仍保留原 key；SSE 重连或下一轮开始也不能重建已显示的气泡。
  const [previewKeys, setPreviewKeys] = useState(
    () => new Map<string, string>(),
  );
  // 已落库的回复 id 绑定来自当前与上一轮输出：新一轮接替时旧气泡的原位身份不能丢。
  const newBindings = liveOutputs
    .flatMap((output) => output.replies)
    .filter((reply) => reply.eventID && !previewKeys.has(reply.eventID));
  if (newBindings.length > 0) {
    const nextKeys = new Map(previewKeys);
    for (const reply of newBindings) nextKeys.set(reply.eventID!, reply.id);
    setPreviewKeys(nextKeys);
  }
  const revealThrough = computeRevealThrough(
    orderedEvents,
    previewKeys,
    liveOutputs,
  );
  const { visibleEvents: sortedEvents, historyThrough, historyIDs } =
    usePacedTimeline(orderedEvents, revealThrough);
  const outputs = liveOutputs.filter(
    (output) =>
      executions.some((attempt) => attempt.id === output.attemptID) ||
      selectPendingReplies(output.replies, sortedEvents).length > 0,
  );
  // 临时流式气泡只在「正式消息已经出现在屏幕上」之后才撤掉：
  // 若按全量事件撤除，正式消息还要按节奏逐条放出，两者之间就会出现空窗。
  const pendingReplies = selectPendingReplies(live?.replies || [], sortedEvents);
  const rows = sortedEvents.map((event) => {
    const preview = event.message?.preview
      ? outputs
          .find((output) => output.attemptID === event.attempt_id)
          ?.replies.find((reply) => reply.id === event.message?.preview_id)
      : undefined;
    // REST 快照承载身份和刷新恢复，SSE 在同一气泡上补齐最新正文。
    return {
      event:
        preview &&
        event.message &&
        preview.text.startsWith(event.message.content || event.content)
          ? {
              ...event,
              content: preview.text,
              message: { ...event.message, content: preview.text },
            }
          : event,
      preview,
      key: event.message?.preview_id || previewKeys.get(event.id) || event.id,
    };
  });
  // 旧预览留在原执行的位置；新一轮的正文和运行气泡仍显示在时间线末尾。
  for (const output of outputs) {
    const sender = orderedEvents.findLast(
      (event) =>
        event.attempt_id === output.attemptID && event.actor_kind !== "human",
    );
    const execution = executions.find(
      (attempt) => attempt.id === output.attemptID,
    );
    const replies = selectPendingReplies(output.replies, sortedEvents);
    const historical =
      output.attemptID !== live?.attemptID ||
      ["cancelled", "superseded"].includes(execution?.status || "");
    const anchor = rows.findLastIndex(
      ({ event }) =>
        event.attempt_id === output.attemptID ||
        event.id === execution?.source_event_id,
    );
    const insertAt = historical && anchor >= 0 ? anchor + 1 : rows.length;
    rows.splice(
      insertAt,
      0,
      ...replies.map((preview, index) => ({
        key: preview.id,
        preview,
        event: {
          id: preview.eventID || preview.id,
          sequence: (rows[insertAt - 1]?.event.sequence || 0) + index + 1,
          attempt_id: output.attemptID,
          type: "message" as const,
          actor_kind: sender?.actor_kind || "cycle_agent",
          actor_name: sender?.actor_name || "Cycle",
          content: preview.text,
          created_at: output.startedAt || execution?.started_at || "",
        },
      })),
    );
  }
  const displayEvents = rows.map((row) => row.event);
  const displayLive = live ? { ...live, replies: pendingReplies } : null;
  // 实时层已确认本轮结束回复落库时，先按已回复处理，避免数据库 running 再渲染执行中占位。
  const effectiveAttempt =
    live?.replied && currentAttempt?.status === "running"
      ? null
      : currentAttempt;
  const { byEvent, standalone, statusByReply, statusByToolApproval, running } =
    groupExecutionAttempts(orderedEvents, effectiveAttempt, attemptHistory);
  const timelineItems = buildTimelineItems(rows, standalone, executions);
  const unreadDividerPlacement = resolveUnreadDividerPlacement(
    timelineItems,
    unreadDividerAfterSequence,
    hasMoreBefore,
  );
  // 右侧「查看未读 N 条消息」浮标：只在本次会话还没把用户带到未读起点时出现。
  const unreadPillCount = unreadDividerPlacement?.unreadCount ?? 0;
  const showUnreadPill = shouldShowUnreadPill({
    unreadCount: unreadPillCount,
    anchorSequence: unreadDividerAfterSequence,
    seenAnchorSequence: seenUnreadAnchor,
  });
  const unreadPillLabel = t("查看未读 {{count}} 条消息", {
    count: unreadPillCount,
  });
  const latestMessageSequence = computeLatestVisibleMessageSequence(displayEvents);
  const unseenBelowCount =
    showLatest && belowBaseline !== null
      ? countUnseenBelow(displayEvents, belowBaseline)
      : 0;
  const { showLatestJump, showUnreadPill: showUnreadPillEntry } =
    resolveScrollAffordances({
      nearBottom: !showLatest,
      unreadPillVisible: showUnreadPill,
    });
  const latestJumpLabelText = (() => {
    const copy = latestJumpCopy(unseenBelowCount);
    return t(copy.key, { count: copy.count });
  })();

  const originRows = turnOriginRows(timelineItems, executions);
  const groupStarts = new Set<string>();
  const statusByHeader = new Map<string, Attempt[]>();
  let headerID = "";
  let previousEvent: TimelineEvent | undefined;
  for (const item of timelineItems) {
    if (item.kind === "standalone") {
      // 独立系统执行块会打断前后消息的同组连续展示，避免隔着系统提示仍隐藏发送者名称。
      previousEvent = undefined;
      headerID = "";
      continue;
    }
    const event = item.row.event;
    const startsUnreadSection =
      unreadDividerPlacement?.targetItemKey === item.key;
    const interval = previousEvent
      ? Date.parse(event.created_at) - Date.parse(previousEvent.created_at)
      : NaN;
    // 执行信息归到消息组首，避免在连续回复中重复展示发送者；
    // 未读消息分隔符之后的首条未读消息视为新组起点，避免隔着分隔符隐藏发送者头像与名称；
    // 跨卡片委派、外部评论与普通回复（以及不同来源卡片的委派）不能跨语义合并，避免来源标签被隐藏或归属错位。
    const continuesGroup =
      !startsUnreadSection &&
      !originRows.has(event.id) &&
      !!previousEvent &&
      !systemTypes.has(previousEvent.type) &&
      !systemTypes.has(event.type) &&
      (!(
        previewKeys.has(event.id) ||
        (live && event.attempt_id === live.attemptID)
      ) ||
        previousEvent.attempt_id === event.attempt_id) &&
      previousEvent.actor_kind === event.actor_kind &&
      senderLabel(previousEvent.actor_kind, previousEvent.actor_name) ===
        senderLabel(event.actor_kind, event.actor_name) &&
      resolveAgentCommentKind(previousEvent) ===
        resolveAgentCommentKind(event) &&
      (previousEvent.source_card_id?.trim() || "") ===
        (event.source_card_id?.trim() || "") &&
      interval >= 0 &&
      interval <= FIVE_MINUTES_MS;
    if (!continuesGroup) {
      headerID = event.id;
      groupStarts.add(headerID);
    }
    const execution = statusByReply.get(event.id);
    if (execution) {
      const attempts = statusByHeader.get(headerID) || [];
      attempts.push(execution);
      statusByHeader.set(headerID, attempts);
    }
    previousEvent = event;
  }
  const lastTimelineItem = timelineItems.at(-1);
  const lastEvent =
    lastTimelineItem?.kind === "event"
      ? lastTimelineItem.row.event
      : undefined;
  const latestConfirmID = displayEvents.findLast(
    (event) => event.type === "confirm",
  )?.id;
  const latestCheckinID = displayEvents.findLast(
    (event) => event.type === "checkin",
  )?.id;
  // 选择气泡只在「本题之后还没有人类新消息」时可点：人类一旦回复就会产生继承 Session 的新 Turn，
  // 服务端 /reply 也只接受尚未被回答的已完成 Attempt，这里提前收敛界面上的可点范围。
  const lastHumanSequence =
    displayEvents.findLast((event) => event.actor_kind === "human")?.sequence ??
    0;
  const currentClaim = getCardClaim(card);
  const runningSenderName = currentClaim?.external
    ? currentClaim.runnerName || t("外部认领")
    : "Cycle";
  // 运行圆点是当前 Attempt 的下一条气泡。紧挨着本轮同一执行方回复时不再重复头像和名称。
  // 必须是同一 Attempt：新的一轮即使发送者相同，也要重新带发送者头。
  const runningContinues = Boolean(
    running &&
      lastEvent &&
      !systemTypes.has(lastEvent.type) &&
      lastEvent.actor_kind !== "human" &&
      lastEvent.attempt_id === running.value.id &&
      senderLabel(lastEvent.actor_kind, lastEvent.actor_name) ===
        runningSenderName,
  );

  // 当运行状态紧接着本轮气泡时，将正在执行的时长挂载到当前组首气泡，气泡下方圆点不重复展示孤立时间
  if (runningContinues && running && headerID) {
    const attempts = statusByHeader.get(headerID) || [];
    if (!attempts.some((a) => a.id === running.value.id)) {
      const runningAttempt: Attempt = {
        ...running.value,
        started_at: running.value.started_at || live?.startedAt,
      };
      statusByHeader.set(headerID, [...attempts, runningAttempt]);
    }
  }

  const scrollToBottom = (smooth = false) => {
    const element = list.current;
    if (!element) return;
    if (smooth) {
      element.scrollTo({ top: element.scrollHeight, behavior: "smooth" });
    } else {
      element.scrollTop = element.scrollHeight;
    }
  };

  // 未读区间入口（分隔符）是否已经落在可视区域内：用来判断用户是否已经自己滚到了未读起点。
  const isUnreadStartVisible = () => {
    const element = list.current;
    const dividerEl = unreadDividerElRef.current;
    if (!element || !dividerEl) return false;
    const containerRect = element.getBoundingClientRect();
    const dividerRect = dividerEl.getBoundingClientRect();
    return (
      dividerRect.top >= containerRect.top &&
      dividerRect.bottom <= containerRect.bottom
    );
  };

  // 仅在真实新内容到达或底部避让高度变化（而非用户滚动触发的组件重渲染）时，若处于吸底状态则跟随最新内容滚动
  const contentSignature = [
    sortedEvents.length,
    standalone.map((item) => `${item.value.id}:${item.value.status}`).join(","),
    live?.attemptID,
    live?.stage,
    live?.replies?.map((r) => r.text.length).join(","),
    pendingTurns.length,
    currentAttempt?.id,
    currentAttempt?.status,
    attemptHistory.length,
    bottomInsetPx ?? "",
  ].join(":");

  useEffect(() => {
    if (stick.current) {
      scrollToBottom(false);
      const raf = requestAnimationFrame(() => scrollToBottom(false));
      return () => cancelAnimationFrame(raf);
    }
  }, [contentSignature]);

  // 移动端软键盘弹起/收起或容器高度改变时，若原本吸底则自动贴齐底部
  useEffect(() => {
    const element = list.current;
    if (!element || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() => {
      if (stick.current) {
        scrollToBottom(false);
      }
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  // 打开会话一律停在最新消息（底部），不再自动跳到上次已读位置：
  // 未读区间入口交给右侧「查看未读 N 条消息」浮标，由用户决定什么时候回看。
  // 例外：未读起点本来就落在可视范围内（未读消息不足一屏）时浮标没有带路价值，直接按已看过处理。
  useEffect(() => {
    if (!showUnreadPill) return;
    const raf = window.requestAnimationFrame(() => {
      if (isUnreadStartVisible()) {
        setSeenUnreadAnchor(unreadDividerAfterSequence ?? null);
      }
    });
    return () => window.cancelAnimationFrame(raf);
  }, [showUnreadPill, unreadDividerAfterSequence]);

  // 首次挂载或会话切换时，等待富文本和字体渲染稳定后再次对齐底部，防止末尾消息被遮挡
  useEffect(() => {
    scrollToBottom(false);
    const timer = window.setTimeout(() => {
      if (stick.current) {
        scrollToBottom(false);
      }
    }, 60);
    return () => window.clearTimeout(timer);
  }, []);

  // 记录向上加载历史前后的滚动位置偏移，精准维持用户视口不跳动
  const prevScrollHeightRef = useRef<number | null>(null);

  useLayoutEffect(() => {
    if (prevScrollHeightRef.current !== null && list.current) {
      const diff = list.current.scrollHeight - prevScrollHeightRef.current;
      if (diff > 0) {
        list.current.scrollTop += diff;
      }
      prevScrollHeightRef.current = null;
    }
  }, [sortedEvents.length, standalone.length]);

  function handleLoadMoreBefore() {
    if (!hasMoreBefore || loadingMoreBefore || !onLoadMoreBefore) return;
    if (list.current) {
      prevScrollHeightRef.current = list.current.scrollHeight;
    }
    void onLoadMoreBefore();
  }

  /**
   * 判定当前交互是否属于触屏/移动端模式：
   * 优先参考 pointer: coarse / hover: none 媒体查询，避免在触屏设备上弹出浮钮与原生复制菜单打架。
   */
  const isTouchSelectionMode = useCallback(() => {
    if (typeof window === "undefined") return false;
    if (window.matchMedia?.("(pointer: coarse), (hover: none)").matches) {
      return true;
    }
    return window.innerWidth < 640 && navigator.maxTouchPoints > 0;
  }, []);

  const clearSelectionQuoteUI = useCallback(() => {
    setDesktopSelectionPopover(null);
    onSelectionQuoteChangeRef.current?.(null);
  }, []);

  const syncSelectionQuote = useCallback(() => {
    if (!onReplyRef.current || !list.current || typeof window === "undefined") {
      clearSelectionQuoteUI();
      return;
    }
    const selection = window.getSelection();
    if (!selection || selection.isCollapsed || selection.rangeCount === 0) {
      clearSelectionQuoteUI();
      return;
    }
    const range = selection.getRangeAt(0);
    const candidate = resolveSelectionQuote(
      {
        startContainer: range.startContainer,
        endContainer: range.endContainer,
        text: selection.toString(),
      },
      list.current,
    );
    if (!candidate) {
      clearSelectionQuoteUI();
      return;
    }

    const quote: QuotedMessage = {
      id: candidate.eventId,
      sender: candidate.sender,
      text: candidate.text,
    };

    if (isTouchSelectionMode()) {
      setDesktopSelectionPopover(null);
      onSelectionQuoteChangeRef.current?.(quote);
      return;
    }

    const rect = range.getBoundingClientRect();
    const fallbackRect =
      rect.width === 0 && rect.height === 0
        ? range.getClientRects()[0]
        : rect;
    if (!fallbackRect || (fallbackRect.width === 0 && fallbackRect.height === 0)) {
      clearSelectionQuoteUI();
      return;
    }

    const pos = computeSelectionPopoverPosition(
      {
        top: fallbackRect.top,
        left: fallbackRect.left,
        width: fallbackRect.width,
        height: fallbackRect.height,
      },
      { width: window.innerWidth, height: window.innerHeight },
    );
    onSelectionQuoteChangeRef.current?.(null);
    setDesktopSelectionPopover({
      quote,
      top: pos.top,
      left: pos.left,
      placement: pos.placement,
    });
  }, [clearSelectionQuoteUI, isTouchSelectionMode]);

  useEffect(() => {
    if (typeof document === "undefined") return;
    let rafId: number | null = null;
    const scheduleSync = () => {
      if (rafId !== null) window.cancelAnimationFrame(rafId);
      rafId = window.requestAnimationFrame(() => {
        rafId = null;
        syncSelectionQuote();
      });
    };
    const handlePointerUp = () => {
      scheduleSync();
    };
    const handleKeyUp = () => {
      scheduleSync();
    };
    const handleResize = () => {
      scheduleSync();
    };

    document.addEventListener("selectionchange", scheduleSync);
    document.addEventListener("mouseup", handlePointerUp);
    document.addEventListener("keyup", handleKeyUp);
    window.addEventListener("resize", handleResize);
    return () => {
      if (rafId !== null) window.cancelAnimationFrame(rafId);
      document.removeEventListener("selectionchange", scheduleSync);
      document.removeEventListener("mouseup", handlePointerUp);
      document.removeEventListener("keyup", handleKeyUp);
      window.removeEventListener("resize", handleResize);
      onSelectionQuoteChangeRef.current?.(null);
    };
  }, [syncSelectionQuote]);

  useEffect(() => {
    return () => {
      if (highlightTimerRef.current !== null) {
        window.clearTimeout(highlightTimerRef.current);
      }
    };
  }, []);

  const flashTargetMessage = useCallback((target: HTMLElement) => {
    if (highlightedElRef.current) {
      highlightedElRef.current.classList.remove("quote-jump-highlight");
    }
    if (highlightTimerRef.current !== null) {
      window.clearTimeout(highlightTimerRef.current);
    }
    target.classList.remove("quote-jump-highlight");
    // 强制重排以支持连续多次点击同一引用时重新触发闪烁动画。
    void target.offsetWidth;
    target.classList.add("quote-jump-highlight");
    highlightedElRef.current = target;
    highlightTimerRef.current = window.setTimeout(() => {
      target.classList.remove("quote-jump-highlight");
      if (highlightedElRef.current === target) {
        highlightedElRef.current = null;
      }
      highlightTimerRef.current = null;
    }, 1700);
  }, []);

  const findEventElement = useCallback((eventID: string): HTMLElement | null => {
    const container = list.current;
    if (!container || !eventID) return null;
    const byId = document.getElementById(`event-${eventID}`);
    if (byId && container.contains(byId)) return byId;
    const candidates = container.querySelectorAll<HTMLElement>("[data-event-id]");
    for (const el of candidates) {
      if (el.getAttribute("data-event-id") === eventID) return el;
    }
    return null;
  }, []);

  const waitNextFrame = () =>
    new Promise<void>((resolve) => {
      window.requestAnimationFrame(() => {
        window.requestAnimationFrame(() => resolve());
      });
    });

  const handleJumpToEvent = useCallback(
    async (
      eventID: string,
      maxHistoryPages = MAX_QUOTE_JUMP_HISTORY_PAGES,
    ) => {
      if (!eventID) return;
      const requestID = ++jumpRequestRef.current;

      const focusTarget = (el: HTMLElement) => {
        stick.current = false;
        el.scrollIntoView({ behavior: "smooth", block: "center" });
        flashTargetMessage(el);
      };

      const existing = findEventElement(eventID);
      if (existing) {
        focusTarget(existing);
        return;
      }

      if (!onLoadMoreBeforeRef.current || !hasMoreBeforeRef.current) {
        toast.info(t("未找到原消息，可能已被删除或超出当前会话记录"));
        return;
      }

      for (let page = 0; page < maxHistoryPages; page++) {
        if (jumpRequestRef.current !== requestID) return;
        if (!hasMoreBeforeRef.current || !onLoadMoreBeforeRef.current) break;
        if (list.current) {
          prevScrollHeightRef.current = list.current.scrollHeight;
        }
        const loaded = await onLoadMoreBeforeRef.current();
        if (jumpRequestRef.current !== requestID) return;
        await waitNextFrame();
        const found = findEventElement(eventID);
        if (found) {
          focusTarget(found);
          return;
        }
        if (loaded === false) {
          break;
        }
      }

      if (jumpRequestRef.current === requestID) {
        toast.info(t("未找到原消息，可能位于更早的历史记录或已被移除"));
      }
    },
    [findEventElement, flashTargetMessage, t],
  );

  // 「最近聊过」点选进来：先把吸底状态让出来，再定位本人那条发言。
  // 复用引用跳转的查找逻辑，因此即使消息还没被加载进首屏也能往回翻页找回，
  // 也不受「打开会话一律停在最新消息」的吸底逻辑覆盖。
  const focusMessageEventID = focusMessage?.eventID ?? "";
  const focusMessageNonce = focusMessage?.nonce ?? "";
  const handledFocusNonceRef = useRef("");
  useEffect(() => {
    if (!focusMessageEventID || events.length === 0) return;
    const requestKey = `${focusMessageNonce}:${focusMessageEventID}`;
    if (handledFocusNonceRef.current === requestKey) return;

    // 打开会话时消息可能已经渲染，但「还能不能再往前翻页」取决于卡片详情里的
    // has_more_before，它比首屏消息晚一拍到位；这个间隙里先别放弃，
    // 否则会把「历史还在路上」误报成「消息不存在」。
    const jump = () => {
      if (handledFocusNonceRef.current === requestKey) return;
      handledFocusNonceRef.current = requestKey;
      stick.current = false;
      void handleJumpToEvent(focusMessageEventID, MAX_RECENT_CHAT_ANCHOR_PAGES);
    };

    if (findEventElement(focusMessageEventID) || hasMoreBeforeRef.current) {
      jump();
      return;
    }

    const timer = window.setTimeout(() => {
      if (handledFocusNonceRef.current === requestKey) return;
      if (findEventElement(focusMessageEventID) || hasMoreBeforeRef.current) {
        jump();
        return;
      }
      handledFocusNonceRef.current = requestKey;
      toast.info(t("未找到原消息，可能已被删除或超出当前会话记录"));
    }, FOCUS_MESSAGE_SETTLE_MS);
    return () => window.clearTimeout(timer);
  }, [
    focusMessageEventID,
    focusMessageNonce,
    events.length,
    handleJumpToEvent,
    t,
  ]);
  const initialJumpHandledRef = useRef(false);
  useEffect(() => {
    if (initialJumpHandledRef.current) return;
    const target = initialJumpEventID?.trim();
    if (!target || events.length === 0) return;
    initialJumpHandledRef.current = true;
    void handleJumpToEvent(target);
  }, [events.length, handleJumpToEvent, initialJumpEventID]);

  // 右侧未读浮标：跳到第一条未读消息并闪烁一次，同时把这段未读记为已看过。
  const handleJumpToFirstUnread = () => {
    const placement = unreadDividerPlacement;
    if (!placement) return;
    setSeenUnreadAnchor(unreadDividerAfterSequence ?? null);
    void handleJumpToEvent(placement.targetEventID);
  };

  const clearJumpFallback = () => {
    if (jumpFallbackTimerRef.current !== null) {
      window.clearTimeout(jumpFallbackTimerRef.current);
      jumpFallbackTimerRef.current = null;
    }
  };

  // 真正落到时间线最底部的一条：贴底后恢复吸底跟随，并取消「回到最新消息」。
  const finishJumpToLatest = () => {
    clearJumpFallback();
    const element = list.current;
    if (element) {
      element.scrollTop = element.scrollHeight;
    }
    jumpingToLatestRef.current = false;
    stick.current = true;
    setBelowBaseline(null);
    setShowLatest(false);
    onNearBottomChangeRef.current?.(true);
  };

  // 右下角「回到最新消息」：一次点击落到最新一条并恢复底部跟随，而不是跳到第一条未读。
  const handleJumpToLatest = () => {
    const element = list.current;
    if (!element) return;
    jumpingToLatestRef.current = true;
    stick.current = true;
    setBelowBaseline(null);
    setShowLatest(false);
    onNearBottomChangeRef.current?.(true);
    element.scrollTo({ top: element.scrollHeight, behavior: "smooth" });
    if ("onscrollend" in element) {
      element.addEventListener("scrollend", finishJumpToLatest, { once: true });
    }
    // 兜底：个别浏览器不发 scrollend 时也要真正贴底并恢复跟随。
    clearJumpFallback();
    jumpFallbackTimerRef.current = window.setTimeout(() => {
      jumpFallbackTimerRef.current = null;
      if (jumpingToLatestRef.current) {
        finishJumpToLatest();
      }
    }, 800);
  };

  useEffect(() => {
    return () => {
      if (jumpFallbackTimerRef.current !== null) {
        window.clearTimeout(jumpFallbackTimerRef.current);
      }
    };
  }, []);

  function onScroll() {
    const element = list.current;
    if (!element) return;
    if (desktopSelectionPopover) {
      setDesktopSelectionPopover(null);
    }
    const distanceToBottom =
      element.scrollHeight - element.scrollTop - element.clientHeight;
    const nearBottom = distanceToBottom < 100;
    // 平滑滚回最新途中还没到底：不把中间态当成「用户在看历史」，否则按钮会闪一下又冒出来。
    if (jumpingToLatestRef.current && !nearBottom) {
      return;
    }
    if (element.scrollTop < 60 && hasMoreBefore && !loadingMoreBefore && onLoadMoreBefore) {
      handleLoadMoreBefore();
    }
    stick.current = nearBottom;
    onNearBottomChangeRef.current?.(nearBottom);
    // 用户自己滚到未读起点时同样算看过，浮标立即消失。
    if (showUnreadPill && isUnreadStartVisible()) {
      setSeenUnreadAnchor(unreadDividerAfterSequence ?? null);
    }
    if (nearBottom) {
      // 回到底部：取消向下提示，并把「下方新消息」基准清掉。
      setBelowBaseline(null);
    } else if (belowBaseline === null) {
      // 刚离开底部：此刻的最新消息序号就是用户已经看到的位置。
      setBelowBaseline(latestMessageSequence);
    }
    setShowLatest((prev) => {
      const next = !nearBottom;
      return prev !== next ? next : prev;
    });
  }

  // 右下角入口统一避让输入区，并抬高一个聊天入口浮球的高度：右下角固定的聊天入口是拖拽浮球，
  // 与输入区上沿同一水平带，不避开就会把按钮压掉半截。
  // 「查看未读 N 条消息」与「回到最新消息」共用同一条右边缘竖向排布，各自占一行，不会互相重叠。
  const floatingStackStyle =
    bottomInsetPx !== undefined
      ? {
          bottom: `${(bottomInsetPx <= 24 ? 16 : Math.max(88, bottomInsetPx + 8)) + 56}px`,
        }
      : undefined;
  const floatingStackClass =
    bottomInsetPx !== undefined ? "" : compact ? "bottom-20" : "bottom-24";

  return (
    <div className="relative z-0 flex min-h-0 w-full flex-1 flex-col">
      <ChatMessageList
        ref={list}
        onScroll={onScroll}
        aria-label={t("统一消息时间线")}
        className={
          compact ? "px-3 pt-11 pb-2 sm:px-3.5 sm:pt-11" : undefined
        }
      >
        {hasMoreBefore && (
          <div className="flex justify-center py-2">
            <button
              type="button"
              disabled={loadingMoreBefore}
              onClick={handleLoadMoreBefore}
              className="inline-flex items-center gap-1.5 rounded-full border border-line bg-surface/80 px-3 py-1 text-xs text-muted-foreground transition hover:bg-muted hover:text-foreground disabled:opacity-50"
            >
              {loadingMoreBefore ? (
                <>
                  <Loader2 className="size-3 animate-spin" />
                  <span>{t("加载历史消息中...")}</span>
                </>
              ) : (
                <span>{t("查看更早的历史消息")}</span>
              )}
            </button>
          </div>
        )}
        {!sortedEvents.length &&
          !live &&
          !standalone.length &&
          !running &&
          !pendingTurns.length && (
            <div className="py-10 px-4 sm:py-14 sm:px-6">
              <div className="mx-auto max-w-2xl">
                {card?.title ? (
                  <div className="overflow-hidden rounded-2xl border border-line/80 bg-surface/90 shadow-xs backdrop-blur-xs">
                    <div className="border-b border-line/50 bg-muted/25 px-5 py-4 sm:px-6">
                      <div className="mb-2 flex flex-wrap items-center gap-2">
                        <span className="inline-flex items-center rounded-md border border-line/70 bg-surface px-2 py-0.5 text-[11px] font-medium text-muted-foreground">
                          {cardKind === "todo"
                            ? t("待办")
                            : cardKind === "ongoing"
                              ? t("定时任务")
                              : t("讨论")}
                        </span>
                        {card.kind === "todo" && card.todo_state && (
                          <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
                            <span
                              className={`inline-block size-1.5 rounded-full ${
                                card.todo_state === "todo"
                                  ? "bg-slate-400"
                                  : card.todo_state === "working"
                                    ? "bg-sky-500"
                                    : card.todo_state === "review"
                                      ? "bg-amber-500"
                                      : "bg-emerald-500"
                              }`}
                            />
                            <span>
                              {card.todo_state === "todo"
                                ? t("待办")
                                : card.todo_state === "working"
                                  ? t("进行中")
                                  : card.todo_state === "review"
                                    ? t("待验收")
                                    : t("已完成")}
                            </span>
                          </span>
                        )}
                        {card.kind === "ongoing" && card.ongoing_state && (
                          <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
                            <span
                              className={`inline-block size-1.5 rounded-full ${
                                card.ongoing_state === "active"
                                  ? "bg-emerald-500"
                                  : card.ongoing_state === "paused"
                                    ? "bg-amber-500"
                                    : "bg-slate-400"
                              }`}
                            />
                            <span>
                              {card.ongoing_state === "active"
                                ? t("运行中")
                                : card.ongoing_state === "paused"
                                  ? t("已暂停")
                                  : t("已归档")}
                            </span>
                          </span>
                        )}
                      </div>
                      <h2 className="text-lg font-semibold leading-snug tracking-tight text-heading break-words sm:text-xl">
                        {card.title}
                      </h2>
                    </div>

                    <ConversationEmptyCardDescription description={card.description} />

                    {card.attachments && card.attachments.length > 0 && (
                      <div
                        className="border-t border-line/50 px-5 py-4 sm:px-6"
                        data-testid="card-attachments-empty-section"
                      >
                        <div className="text-[11px] font-medium text-muted-foreground">
                          {t("附带附件（{{count}}）", {
                            count: card.attachments.length,
                          })}
                        </div>
                        <MessageAttachmentGrid attachments={card.attachments} />
                      </div>
                    )}

                    <div className="flex flex-col gap-3 border-t border-line/50 bg-muted/15 px-5 py-3.5 text-xs text-muted-foreground sm:flex-row sm:items-center sm:justify-between sm:px-6">
                      <div className="flex items-center gap-2 min-w-0">
                        <Bot className="size-4 shrink-0 text-faint" />
                        <span>
                          {actions.canStartCard
                            ? cardKind === "ongoing"
                              ? t("当前定时任务尚未开始执行，点击即可立即启动首轮执行，或直接发送补充说明。")
                              : t("当前待办尚未开始执行，点击即可由 Cycle 开始处理，或直接发送补充说明。")
                            : t("你的消息、Agent 结果和任务状态都会出现在这里。")}
                        </span>
                      </div>
                      {actions.canStartCard && actions.onStartCard && (
                        <button
                          type="button"
                          disabled={actions.startingCard}
                          onClick={actions.onStartCard}
                          className="inline-flex h-8 shrink-0 items-center justify-center gap-1.5 rounded-lg bg-primary px-3.5 text-xs font-medium text-primary-foreground shadow-xs transition hover:bg-primary/90 disabled:pointer-events-none disabled:opacity-60"
                        >
                          {actions.startingCard ? (
                            <Loader2 className="size-3.5 animate-spin" />
                          ) : (
                            <Play className="size-3.5 fill-current" />
                          )}
                          <span>
                            {actions.startingCard
                              ? t("正在启动...")
                              : t("开始执行")}
                          </span>
                        </button>
                      )}
                    </div>
                  </div>
                ) : (
                  <div className="text-center">
                    <div className="mx-auto mb-4 grid size-14 place-items-center rounded-2xl bg-muted text-faint">
                      <Bot className="size-7" />
                    </div>
                    <h2 className="text-base font-semibold text-heading">
                      {cardKind === "discussion"
                        ? t("从第一句话开始")
                        : t("开始协作")}
                    </h2>
                    <p className="mt-1.5 text-xs text-muted-foreground">
                      {actions.canStartCard
                        ? cardKind === "ongoing"
                          ? t("当前定时任务尚未开始执行，点击即可立即启动首轮执行，或直接发送补充说明。")
                          : t("当前待办尚未开始执行，点击即可由 Cycle 开始处理，或直接发送补充说明。")
                        : t("你的消息、Agent 结果和任务状态都会出现在这里。")}
                    </p>
                    {actions.canStartCard && actions.onStartCard && (
                      <div className="mt-4 flex justify-center">
                        <button
                          type="button"
                          disabled={actions.startingCard}
                          onClick={actions.onStartCard}
                          className="inline-flex h-9 items-center justify-center gap-1.5 rounded-lg bg-primary px-4 text-xs font-medium text-primary-foreground shadow-xs transition hover:bg-primary/90 disabled:pointer-events-none disabled:opacity-60"
                        >
                          {actions.startingCard ? (
                            <Loader2 className="size-3.5 animate-spin" />
                          ) : (
                            <Play className="size-3.5 fill-current" />
                          )}
                          <span>
                            {actions.startingCard
                              ? t("正在启动...")
                              : t("开始执行")}
                          </span>
                        </button>
                      </div>
                    )}
                  </div>
                )}
              </div>
            </div>
          )}

        {timelineItems.map((item, index) => {
          const previousItem = timelineItems[index - 1];
          const prevEndTime =
            previousItem?.kind === "event"
              ? previousItem.displayTime
              : previousItem?.kind === "standalone"
                ? previousItem.lastTime
                : null;
          const currentStartTime =
            item.kind === "event" ? item.displayTime : item.firstTime;
          const showTime =
            prevEndTime !== null &&
            currentStartTime !== null &&
            currentStartTime - prevEndTime > TWO_HOURS_MS;

          if (item.kind === "standalone") {
            return (
              <div key={item.key} className={index === 0 ? "" : "mt-3"}>
                {showTime && <TimeSeparator value={item.displayTimestamp} />}
                <StandaloneExecution
                  attempts={item.attempts}
                  live={displayLive}
                  cardKind={cardKind}
                  cardPreferredRouteID={card?.preferred_model_route_id}
                  {...actions}
                />
              </div>
            );
          }

          const { event, preview, key } = item.row;
          const showUnreadDivider =
            unreadDividerPlacement?.targetItemKey === item.key;
          const previousEventRow =
            previousItem?.kind === "event" ? previousItem.row.event : undefined;
          const continuesGroup = !groupStarts.has(event.id);
          const isConsecutiveStatusChange =
            previousEventRow?.type === "status_change" &&
            event.type === "status_change";
          const matchedAttempt = executions.find(
            (attempt) => attempt.id === event.attempt_id,
          );
          const origin = originRows.get(event.id);
          const rowHeaderAttempts = statusByHeader.get(event.id) || [];
          const replyModel =
            event.message?.model ||
            matchedAttempt?.model ||
            rowHeaderAttempts.find((attempt) => attempt.model)?.model;
          // 若当前气泡之后还存在后续对话轮次（另一轮人类消息、不同 attempt 的回复、或排队中的新 Turn），
          // 重新生成时会截断后续历史，因此需要弹出轻量二次确认。
          const hasFollowingDialogue =
            pendingTurns.length > 0 ||
            timelineItems.slice(index + 1).some((later) => {
              if (later.kind !== "event") return true;
              const laterEvent = later.row.event;
              if (systemTypes.has(laterEvent.type)) return false;
              // 同一 AI 回复轮次拆分成多个气泡（同一 attempt_id）时，点击其中任一气泡视作重跑最新这一轮，不弹确认
              if (
                event.actor_kind !== "human" &&
                event.attempt_id &&
                laterEvent.attempt_id === event.attempt_id
              ) {
                return false;
              }
              // 点击最新一条人类消息且后面仅有它自己的那轮回复（无更后的人类消息）也不需要打断确认
              if (
                event.actor_kind === "human" &&
                laterEvent.actor_kind !== "human"
              ) {
                const laterHuman = timelineItems
                  .slice(index + 1)
                  .some(
                    (afterItem) =>
                      afterItem.kind === "event" &&
                      afterItem.row.event.actor_kind === "human",
                  );
                return laterHuman;
              }
              return true;
            });
          return (
            <div
              key={key}
              className={`${!preview && !previewKeys.has(event.id) && (historyIDs ? !historyIDs.has(event.id) : event.sequence > historyThrough) ? "message-enter" : ""} ${index === 0 ? "" : isConsecutiveStatusChange ? "mt-0.5" : continuesGroup ? "mt-2.5" : "mt-4"}`}
            >
              {showTime && <TimeSeparator value={item.displayTimestamp} />}
              {showUnreadDivider && unreadDividerPlacement && (
                <UnreadMessageDivider
                  count={unreadDividerPlacement.unreadCount}
                  compact={compact}
                  hasTimeSeparatorAbove={showTime}
                  dividerRef={unreadDividerElRef}
                />
              )}
              <EventRow
                event={event}
                cardID={card?.id}
                cardKind={cardKind}
                cardPreferredRouteID={card?.preferred_model_route_id}
                preview={preview}
                previewStatus={matchedAttempt?.status}
                replyModel={replyModel}
                showSender={!continuesGroup}
                origin={origin}
                attempts={byEvent.get(event.id) || []}
                headerAttempts={rowHeaderAttempts}
                toolApprovalAttempt={statusByToolApproval.get(event.id)}
                live={displayLive}
                isLatest={!running && index === timelineItems.length - 1}
                willTruncateFollowing={hasFollowingDialogue}
                cardRunning={Boolean(running)}
                lastHumanSequence={lastHumanSequence}
                compact={compact}
                {...actions}
                onJumpToEvent={(targetEventID) => {
                  void handleJumpToEvent(targetEventID);
                }}
                canApproveReview={
                  Boolean(actions.canApproveReview) &&
                  event.id === latestConfirmID
                }
                canAcknowledgeCheckin={
                  Boolean(actions.canAcknowledgeCheckin) &&
                  event.id === latestCheckinID
                }
              />
            </div>
          );
        })}
        {running && (
          <div className={runningContinues ? "mt-1.5" : "mt-3"}>
            <ExecutionStatus
              attempts={[running]}
              live={displayLive}
              claim={currentClaim}
              showSender={!runningContinues}
              cardKind={cardKind}
              cardPreferredRouteID={card?.preferred_model_route_id}
              {...actions}
            />
          </div>
        )}
        <div
          ref={bottom}
          className={
            bottomInsetPx !== undefined ? "shrink-0" : bottomSpacerClass
          }
          style={
            bottomInsetPx !== undefined
              ? { height: `${Math.max(16, bottomInsetPx)}px` }
              : undefined
          }
        />
      </ChatMessageList>

      {(showUnreadPillEntry || showLatestJump) && (
        <div
          style={floatingStackStyle}
          data-testid="scroll-jump-stack"
          className={`pointer-events-none absolute right-0 z-10 flex flex-col items-end gap-2 px-3 ${floatingStackClass}`}
        >
          {showUnreadPillEntry && (
            <button
              type="button"
              data-testid="unread-jump-fab"
              title={unreadPillLabel}
              aria-label={unreadPillLabel}
              onClick={handleJumpToFirstUnread}
              className="pointer-events-auto inline-flex max-w-full items-center gap-1.5 rounded-full border border-primary/30 bg-surface px-3 py-1.5 text-xs font-medium text-primary shadow-md backdrop-blur-sm transition hover:bg-primary/10 active:scale-95 dark:border-sky-400/40 dark:text-sky-300"
            >
              <ArrowUp className="size-3.5 shrink-0" />
              <span className="truncate">{unreadPillLabel}</span>
            </button>
          )}
          {showLatestJump && (
            <button
              type="button"
              data-testid="latest-jump-fab"
              data-jump-direction="down"
              title={latestJumpLabelText}
              aria-label={latestJumpLabelText}
              onClick={handleJumpToLatest}
              className="pointer-events-auto inline-flex max-w-full items-center gap-1.5 rounded-full border border-primary/30 bg-surface px-3 py-1.5 text-xs font-medium text-primary shadow-md backdrop-blur-sm transition hover:bg-primary/10 active:scale-95 dark:border-sky-400/40 dark:text-sky-300"
            >
              <ArrowDown className="size-3.5 shrink-0" />
              <span className="truncate">{latestJumpLabelText}</span>
            </button>
          )}
        </div>
      )}

      {desktopSelectionPopover &&
        typeof document !== "undefined" &&
        createPortal(
          <div
            data-testid="desktop-selection-quote-popover"
            data-placement={desktopSelectionPopover.placement}
            style={{
              position: "fixed",
              top: `${desktopSelectionPopover.top}px`,
              left: `${desktopSelectionPopover.left}px`,
              transform: "translateX(-50%)",
            }}
            className="z-50"
          >
            <button
              type="button"
              onMouseDown={(event) => {
                // 拦截 mousedown，避免点击瞬间浏览器先清空选区导致浮钮卸载、无法触发引用。
                event.preventDefault();
              }}
              onClick={() => {
                const selectedQuote = desktopSelectionPopover.quote;
                onReplyRef.current?.(selectedQuote);
                window.getSelection()?.removeAllRanges();
                setDesktopSelectionPopover(null);
              }}
              className="inline-flex cursor-pointer items-center gap-1.5 rounded-full border border-line-strong/80 bg-surface px-3 py-1.5 text-xs font-medium text-foreground shadow-md backdrop-blur-sm transition hover:border-primary/60 hover:text-primary active:scale-95"
            >
              <Quote className="size-3.5 text-primary" />
              <span>{t("引用")}</span>
            </button>
          </div>,
          document.body,
        )}
    </div>
  );
}
