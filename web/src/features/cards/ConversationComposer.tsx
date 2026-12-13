import { useRef, useState } from "react";
import { ModelSetupNotice } from "../models/ModelSetupNotice";
import { canSendWithAgentStatus, useAgentStatus } from "../models/useAgentStatus";
import { ChatInput, ChatReplyBar } from "../../shared/ui/chat";
import { ArrowUp, LoaderCircle, Paperclip, Quote, Square } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { QuotedMessage } from "../timeline/ConversationView";
import { formatQuotePreview } from "../timeline/selectionQuote";
import { ModelMenu } from "../models/ModelMenu";
import { ReasoningMenu } from "../models/ReasoningMenu";
import { ComposerImageTray } from "../timeline/AttachmentGallery";
import {
  COMPOSER_FILE_ACCEPT,
  MAX_COMPOSER_IMAGES,
  type ComposerImageItem,
} from "./useComposerImages";

export function ConversationComposer({
  cardID,
  projectID,
  selectedRouteId,
  reasoningEffort,
  reasoningLevels,
  cardBuiltInAgentEnabled,
  comment,
  setComment,
  images,
  uploadingImages = false,
  onAddImages,
  onRemoveImage,
  replyTo,
  onCancelReply,
  selectionQuote,
  onApplySelectionQuote,
  inputRef,
  blocked,
  hasCurrent,
  sendPending,
  streamConnected,
  streamError,
  cancelPending,
  onSubmit,
  onCancel,
}: {
  cardID?: string;
  projectID?: string;
  /** 当前卡自己的模型覆盖；null 表示跟随默认路由。 */
  selectedRouteId: string | null;
  /** 该卡已保存的会话级思考强度覆盖；空字符串或 undefined 表示跟随路由默认。 */
  reasoningEffort?: string;
  /** 当前生效模型可用档位；为空时不渲染思考强度选择器。 */
  reasoningLevels?: string[];
  cardBuiltInAgentEnabled?: boolean;
  comment: string;
  setComment: (value: string) => void;
  images?: ComposerImageItem[];
  uploadingImages?: boolean;
  onAddImages?: (files: FileList | File[]) => void;
  onRemoveImage?: (localID: string) => void;
  replyTo?: QuotedMessage | null;
  onCancelReply?: () => void;
  /** 移动端触屏选区临时浮现的「引用所选」候选，无选区时为 null、零占位。 */
  selectionQuote?: QuotedMessage | null;
  onApplySelectionQuote?: (quote: QuotedMessage) => void;
  inputRef?: React.RefObject<HTMLTextAreaElement | null>;
  expanded?: boolean;
  setExpanded?: (value: boolean) => void;
  blocked: boolean;
  hasCurrent: boolean;
  sendPending: boolean;
  streamConnected: boolean;
  streamError?: string;
  cancelPending: boolean;
  onSubmit: () => void;
  onCancel: () => void;
}) {
  const { t } = useTranslation();
  const agentStatus = useAgentStatus();
  const canSend = canSendWithAgentStatus(
    agentStatus.data,
    cardBuiltInAgentEnabled,
  );
  const placeholder = blocked ? t("讨论已归档") : t("发送消息，继续推进任务…");
  const fileInputRef = useRef<HTMLInputElement>(null);
  const [dragOver, setDragOver] = useState(false);

  const imageList = images ?? [];
  const hasReadyImages = imageList.some(
    (item) => item.status === "ready" && Boolean(item.attachment),
  );
  const hasContent = Boolean(comment.trim()) || hasReadyImages;

  const sendDisabled =
    sendPending ||
    uploadingImages ||
    !hasContent ||
    blocked ||
    !canSend;
  const showStop = hasCurrent && !hasContent && !uploadingImages;
  const actionLabel = showStop ? t("中止") : t("发送");
  const canAttach =
    Boolean(onAddImages) &&
    !blocked &&
    imageList.length < MAX_COMPOSER_IMAGES;

  return (
    <div className="flex flex-col">
      {selectionQuote && onApplySelectionQuote && !blocked && (
        <div
          data-testid="mobile-selection-quote-bar"
          className="mb-1.5 flex items-center"
        >
          <button
            type="button"
            onPointerDown={(event) => {
              // 拦截指针按下，避免点击瞬间选区先清空导致按钮消失或触发失败。
              event.preventDefault();
            }}
            onClick={() => {
              onApplySelectionQuote(selectionQuote);
            }}
            className="flex w-full min-w-0 cursor-pointer items-center gap-2 rounded-xl border border-primary/25 bg-surface/95 px-3 py-1.5 text-left text-xs text-foreground shadow-sm backdrop-blur-sm transition hover:border-primary/50 hover:bg-muted/70 active:scale-[0.99]"
          >
            <Quote className="size-3.5 shrink-0 text-primary" />
            <span className="shrink-0 font-medium text-primary">
              {t("引用所选")}：
            </span>
            <span className="min-w-0 flex-1 truncate text-muted-foreground">
              “{formatQuotePreview(selectionQuote.text, 64)}”
            </span>
          </button>
        </div>
      )}
      <form
      onSubmit={(event) => {
        event.preventDefault();
        if (!sendDisabled && !cancelPending) onSubmit();
      }}
      onDragOver={(event) => {
        if (!onAddImages || blocked) return;
        if (Array.from(event.dataTransfer.types).includes("Files")) {
          event.preventDefault();
          if (!dragOver) setDragOver(true);
        }
      }}
      onDragLeave={(event) => {
        if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
          setDragOver(false);
        }
      }}
      onDrop={(event) => {
        setDragOver(false);
        if (!onAddImages || blocked) return;
        const files = Array.from(event.dataTransfer.files);
        if (files.length > 0) {
          event.preventDefault();
          onAddImages(files);
        }
      }}
      className={`relative flex flex-col rounded-2xl border bg-surface p-2 shadow-xs transition-[border-color,box-shadow] focus-within:border-primary/60 ${
        dragOver
          ? "border-primary ring-2 ring-primary/25"
          : "border-line"
      }`}
    >
      {replyTo && onCancelReply && (
        <ChatReplyBar
          sender={replyTo.sender}
          text={replyTo.text}
          onClose={onCancelReply}
        />
      )}

      <ModelSetupNotice cardBuiltInAgentEnabled={cardBuiltInAgentEnabled} />

      {imageList.length > 0 && onRemoveImage && (
        <ComposerImageTray items={imageList} onRemove={onRemoveImage} />
      )}

      {/* 文本输入区域：占满行宽自适应高度，并监听剪贴板图片粘贴 */}
      <div className="min-w-0 flex-1 px-1">
        <ChatInput
          ref={inputRef}
          value={comment}
          onChange={setComment}
          placeholder={placeholder}
          readOnly={blocked}
          onPaste={(event) => {
            if (!onAddImages || blocked) return;
            const pastedFiles: File[] = [];
            for (const item of Array.from(event.clipboardData.items)) {
              if (item.kind === "file") {
                const file = item.getAsFile();
                if (file) pastedFiles.push(file);
              }
            }
            if (pastedFiles.length > 0) {
              event.preventDefault();
              onAddImages(pastedFiles);
            }
          }}
        />
      </div>

      {/* 底部操作栏：左侧放置模型切换与选图按钮，右侧放置发送/中止操作 */}
      <div className="flex items-center justify-between gap-2 px-1 pt-1.5">
        <div className="flex items-center gap-1.5 min-w-0">
          <ModelMenu
            variant="composer"
            cardID={cardID}
            projectID={projectID}
            selectedRouteId={selectedRouteId}
          />
          <ReasoningMenu
            cardID={cardID}
            projectID={projectID}
            selectedEffort={reasoningEffort}
            levels={reasoningLevels}
          />
          {onAddImages && (
            <>
              <input
                ref={fileInputRef}
                type="file"
                accept={COMPOSER_FILE_ACCEPT}
                multiple
                className="hidden"
                data-testid="composer-image-input"
                onChange={(event) => {
                  const files = event.target.files;
                  if (files && files.length > 0) {
                    onAddImages(files);
                  }
                  event.target.value = "";
                }}
              />
              <button
                type="button"
                disabled={!canAttach}
                onClick={() => fileInputRef.current?.click()}
                title={t("添加图片或文本/代码文件（支持粘贴或拖拽）")}
                aria-label={t("添加附件")}
                data-testid="composer-image-button"
                className="inline-flex size-8 cursor-pointer items-center justify-center rounded-lg text-muted-foreground transition hover:bg-muted hover:text-foreground disabled:cursor-not-allowed disabled:opacity-40"
              >
                <Paperclip className="size-4" />
              </button>
            </>
          )}
        </div>

        <div className="flex shrink-0 items-center gap-1.5">
          {!streamConnected && (
            <span title={streamError} className="mr-1 text-[11px] text-faint">
              {t("正在连接…")}
            </span>
          )}
          <button
            type={showStop ? "button" : "submit"}
            title={actionLabel}
            aria-label={actionLabel}
            onClick={showStop ? onCancel : undefined}
            disabled={cancelPending || (!showStop && sendDisabled)}
            className={`inline-flex shrink-0 items-center justify-center gap-1.5 rounded-full shadow-sm transition active:scale-95 disabled:cursor-not-allowed disabled:opacity-35 ${
              showStop
                ? "size-8.5 bg-danger text-white hover:bg-danger/90"
                : "size-8.5 bg-action text-action-foreground hover:bg-action-hover"
            }`}
          >
            {cancelPending || uploadingImages ? (
              <LoaderCircle className="size-4 animate-spin" />
            ) : showStop ? (
              <Square className="size-3.5 fill-current" />
            ) : (
              <ArrowUp className="size-4" />
            )}
          </button>
        </div>
      </div>
      </form>
    </div>
  );
}
