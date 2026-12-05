import { useEffect, useRef, useState } from "react";
import { Dialog, DialogContent, DialogTitle } from "@/shared/ui/dialog";
import { Button } from "@/shared/ui/components";

type Props = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  value: string;
  onChange: (value: string) => void;
};

type ViewportMetrics = { height: number; offsetTop: number };

/**
 * 手机端全屏文本编辑器。
 *
 * 手机上把长文本塞进三分之一屏的小框里改很不舒服，所以提供一个只针对当前文本框的全屏面板。
 *
 * 两条关键约束：
 * 1. 输入直接写回调用方的草稿状态（不在这里另存一份），所以无论点「完成」、按 Esc 还是点遮罩退出，
 *    草稿都不会丢；正式生效仍然只由页面上原来的保存按钮触发。
 * 2. 软键盘会改变 visualViewport 而不是布局视口，固定定位的浮层会被键盘盖住。这里监听
 *    visualViewport，把面板高度和顶部偏移都跟着可视视口走，保证输入区和「完成」按钮始终可达。
 */
export function FullScreenTextEditor({ open, onOpenChange, title, value, onChange }: Props) {
  const editorRef = useRef<HTMLTextAreaElement | null>(null);
  const [viewport, setViewport] = useState<ViewportMetrics | null>(null);

  useEffect(() => {
    if (!open) {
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
  }, [open]);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        aria-describedby={undefined}
        showCloseButton={false}
        // 全屏面板：清掉 Dialog 默认的居中、圆角、最大宽度与内边距，改成占满可视视口。
        className="top-0 left-0 flex h-[100dvh] max-h-none w-full max-w-none translate-x-0 translate-y-0 flex-col gap-0 rounded-none border-0 p-0 sm:max-w-none sm:p-0"
        style={viewport ? { height: `${viewport.height}px`, top: `${viewport.offsetTop}px` } : undefined}
        onOpenAutoFocus={(event) => {
          // 默认焦点会落在关闭按钮上，这里直接给输入区，打开即可开始输入。
          event.preventDefault();
          editorRef.current?.focus();
        }}
      >
        <div className="flex shrink-0 items-center justify-between gap-3 border-b border-line px-4 py-3">
          <DialogTitle className="truncate text-[15px]">{title}</DialogTitle>
          <Button variant="primary" onClick={() => onOpenChange(false)}>
            完成
          </Button>
        </div>
        <textarea
          ref={editorRef}
          data-testid="instructions-fullscreen-editor"
          className="min-h-0 w-full min-w-0 flex-1 resize-none border-0 bg-transparent px-4 py-3 text-base outline-none placeholder:text-muted-foreground [overflow-wrap:anywhere] break-words"
          value={value}
          onChange={(event) => onChange(event.target.value)}
          placeholder="例如：始终使用中文回复、给出代码时优先使用 diff 格式、遇到高风险操作必须先向我确认…"
        />
      </DialogContent>
    </Dialog>
  );
}
