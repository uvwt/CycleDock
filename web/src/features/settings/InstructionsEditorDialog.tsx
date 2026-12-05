import { useEffect, useRef, useState } from "react";
import { Dialog, DialogContent, DialogTitle } from "@/shared/ui/dialog";
import { Button } from "@/shared/ui/components";
import { InstructionsResizeHandle } from "./InstructionsResizeHandle";

type Props = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  /** 这一节原来挂在页面上的说明，收口到面板里，避免首屏再多一段文字。 */
  description?: string;
  value: string;
  onChange: (value: string) => void;
  /** 面板内的保存入口：编辑流程里就能落库，不必再回页面找保存按钮。 */
  onSave: () => void;
  saving?: boolean;
  /** 保存失败时的提示，显示在面板底部且不关闭面板，避免改动被吞掉。 */
  error?: string | null;
};

type ViewportMetrics = { height: number; offsetTop: number };

/** 与样式里的 md: 断点保持一致，用来决定面板走窄屏全屏形态还是桌面大面板形态。 */
const desktopQuery = "(min-width: 768px)";

function useDesktopLayout() {
  const [desktop, setDesktop] = useState(() =>
    typeof window === "undefined" ? false : window.matchMedia(desktopQuery).matches,
  );
  useEffect(() => {
    const query = window.matchMedia(desktopQuery);
    const sync = () => setDesktop(query.matches);
    sync();
    query.addEventListener("change", sync);
    return () => query.removeEventListener("change", sync);
  }, []);
  return desktop;
}

/**
 * 全局指令的编辑面板，桌面与窄屏共用同一个实例、同一份草稿。
 *
 * 两条关键约束：
 * 1. 输入直接写回调用方的草稿状态（不在这里另存一份），所以无论点「完成」、按 Esc 还是点遮罩退出，
 *    草稿都不会丢；正式生效只由「保存」触发，保存按钮就放在面板顶部，不用回页面找。
 * 2. 两种形态：窄屏占满可视视口并跟随 visualViewport（软键盘会改变可视视口而不是布局视口，
 *    固定定位的浮层会被键盘盖住）；桌面居中大面板，编辑器保留常驻调高手柄。
 */
export function InstructionsEditorDialog({
  open,
  onOpenChange,
  title,
  description,
  value,
  onChange,
  onSave,
  saving = false,
  error = null,
}: Props) {
  const editorRef = useRef<HTMLTextAreaElement | null>(null);
  const desktop = useDesktopLayout();
  // 桌面面板里编辑器的高度：null 表示沿用样式给的默认高度，用户拖动手柄后才写入像素。
  const [editorHeight, setEditorHeight] = useState<number | null>(null);
  const [viewport, setViewport] = useState<ViewportMetrics | null>(null);

  // 只有窄屏需要跟着 visualViewport 走：桌面没有软键盘，跟着可视视口反而会让面板抖动。
  useEffect(() => {
    if (!open || desktop) {
      setViewport(null);
      return;
    }
    const visual = window.visualViewport;
    if (!visual) return;
    const sync = () => setViewport({ height: visual.height, offsetTop: visual.offsetTop });
    sync();
    visual.addEventListener("resize", sync);
    visual.addEventListener("scroll", sync);
    return () => {
      visual.removeEventListener("resize", sync);
      visual.removeEventListener("scroll", sync);
    };
  }, [open, desktop]);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        aria-describedby={undefined}
        showCloseButton={false}
        // 窄屏：清掉 Dialog 默认的居中、圆角、最大宽度与内边距，改成占满可视视口；
        // 桌面：恢复成居中大面板，高度交给内容，编辑器自己可调。
        className="top-0 left-0 flex h-[100dvh] max-h-none w-full max-w-none translate-x-0 translate-y-0 flex-col gap-0 rounded-none border-0 p-0 sm:max-w-none sm:p-0 md:top-1/2 md:left-1/2 md:h-auto md:max-h-[90dvh] md:w-[min(52rem,calc(100%-3rem))] md:max-w-[52rem] md:translate-x-[-50%] md:translate-y-[-50%] md:rounded-xl md:border md:p-0"
        style={
          !desktop && viewport
            ? { height: `${viewport.height}px`, top: `${viewport.offsetTop}px` }
            : undefined
        }
        onOpenAutoFocus={(event) => {
          // 默认焦点会落在关闭按钮上，这里直接给输入区，打开即可开始输入。
          event.preventDefault();
          editorRef.current?.focus();
        }}
      >
        <div className="flex shrink-0 items-center justify-between gap-2 border-b border-line px-4 py-3">
          <DialogTitle className="truncate text-[15px]">{title}</DialogTitle>
          <div className="flex shrink-0 items-center gap-2">
            <Button
              variant="primary"
              data-testid="instructions-editor-save"
              onClick={onSave}
              disabled={saving}
            >
              {saving ? "保存中…" : "保存"}
            </Button>
            <Button variant="secondary" onClick={() => onOpenChange(false)}>
              完成
            </Button>
          </div>
        </div>
        <div className="flex min-h-0 flex-1 flex-col md:p-4">
          {description && (
            <p className="shrink-0 px-4 pb-2 text-xs leading-relaxed text-muted-foreground md:px-0 md:pb-3">
              {description}
            </p>
          )}
          <textarea
            ref={editorRef}
            data-testid="instructions-editor"
            className="min-h-0 w-full min-w-0 flex-1 resize-none border-0 bg-transparent px-4 py-3 text-base outline-none placeholder:text-muted-foreground [overflow-wrap:anywhere] break-words md:h-[45dvh] md:max-h-[calc(90dvh-9rem)] md:min-h-[220px] md:flex-none md:resize-y md:rounded-lg md:border md:border-line md:bg-surface md:px-3 md:py-2 md:text-sm"
            style={desktop && editorHeight !== null ? { height: `${editorHeight}px` } : undefined}
            value={value}
            onChange={(event) => onChange(event.target.value)}
            placeholder="例如：始终使用中文回复、给出代码时优先使用 diff 格式、遇到高风险操作必须先向我确认…"
          />
          <div className="md:mt-2">
            <InstructionsResizeHandle targetRef={editorRef} onResize={setEditorHeight} />
          </div>
          {error && (
            <p
              role="alert"
              data-testid="instructions-editor-error"
              className="shrink-0 px-4 pt-2 text-xs leading-relaxed text-danger [overflow-wrap:anywhere] md:px-0"
            >
              {error}
            </p>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
