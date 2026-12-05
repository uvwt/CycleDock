import * as React from "react";
import { cn } from "@/shared/lib/utils";

/** 键盘方向键每次调整的高度（px）。 */
const keyboardStep = 32;

type Props = {
  /** 目标编辑框，用于读取当前高度和 CSS 上下限。 */
  targetRef: React.RefObject<HTMLTextAreaElement | null>;
  /** 高度变化回调；只上报高度，宽度由编辑框自身保证不变。 */
  onResize: (height: number) => void;
};

/**
 * 全局指令编辑框的高度调整手柄。
 *
 * 原生 textarea 的拖拽手柄只有右下角约 16px 见方，而且会被右下角固定浮层（未开启通知时的
 * 引导卡、各类 toast）盖住，那时鼠标按下命中的是浮层，编辑框完全拖不动。这里补一个常驻手柄：
 * 位置在编辑框下方、焦点可见、支持鼠标拖动和方向键，只改高度不改宽度。
 *
 * 上下限直接读编辑框自己的 computed min-height / max-height，不在 JS 里另写一套数值，
 * 避免和 min-h / max-h 这些样式类漂移。
 */
export function InstructionsResizeHandle({ targetRef, onResize }: Props) {
  const [dragging, setDragging] = React.useState(false);
  const dragRef = React.useRef<{ startY: number; startHeight: number; min: number; max: number } | null>(null);

  function measure() {
    const editor = targetRef.current;
    if (!editor) return null;
    const styles = window.getComputedStyle(editor);
    return {
      height: editor.offsetHeight,
      min: Number.parseFloat(styles.minHeight) || 0,
      max: Number.parseFloat(styles.maxHeight) || Number.POSITIVE_INFINITY,
    };
  }

  function resizeTo(next: number, min: number, max: number) {
    onResize(Math.round(Math.min(Math.max(next, min), max)));
  }

  function handlePointerDown(event: React.PointerEvent<HTMLDivElement>) {
    const current = measure();
    if (!current || event.button !== 0) return;
    event.preventDefault();
    event.currentTarget.setPointerCapture(event.pointerId);
    dragRef.current = { startY: event.clientY, startHeight: current.height, min: current.min, max: current.max };
    setDragging(true);
  }

  function handlePointerMove(event: React.PointerEvent<HTMLDivElement>) {
    const drag = dragRef.current;
    if (!drag) return;
    resizeTo(drag.startHeight + (event.clientY - drag.startY), drag.min, drag.max);
  }

  function handlePointerEnd(event: React.PointerEvent<HTMLDivElement>) {
    if (!dragRef.current) return;
    event.currentTarget.releasePointerCapture(event.pointerId);
    dragRef.current = null;
    setDragging(false);
  }

  function handleKeyDown(event: React.KeyboardEvent<HTMLDivElement>) {
    const current = measure();
    if (!current) return;
    const { height, min, max } = current;
    let next: number;
    switch (event.key) {
      case "ArrowUp":
        next = height - keyboardStep;
        break;
      case "ArrowDown":
        next = height + keyboardStep;
        break;
      case "PageUp":
        next = height - keyboardStep * 2;
        break;
      case "PageDown":
        next = height + keyboardStep * 2;
        break;
      case "Home":
        next = min;
        break;
      case "End":
        next = max;
        break;
      default:
        return;
    }
    resizeTo(next, min, max);
    // 方向键默认会滚动主内容区，调高度时必须吃掉事件。
    event.preventDefault();
  }

  return (
    <div className="hidden items-center gap-2 md:flex">
      <div
        role="separator"
        aria-orientation="horizontal"
        aria-label="调整全局指令编辑框高度"
        tabIndex={0}
        className={cn(
          "group flex h-6 w-16 cursor-row-resize touch-none select-none items-center justify-center rounded-md border border-line bg-surface transition-colors hover:border-ring focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:outline-none",
          dragging && "border-ring",
        )}
        onPointerDown={handlePointerDown}
        onPointerMove={handlePointerMove}
        onPointerUp={handlePointerEnd}
        onPointerCancel={handlePointerEnd}
        onKeyDown={handleKeyDown}
      >
        <span className="h-0.5 w-8 rounded-full bg-line transition-colors group-hover:bg-muted-foreground/70" />
      </div>
      <span className="text-xs text-muted-foreground">拖动或聚焦后按 ↑ ↓ 调整高度</span>
    </div>
  );
}
