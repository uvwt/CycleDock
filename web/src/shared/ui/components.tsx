import { LoaderCircle, AlertCircle } from "lucide-react";
import type { ComponentProps, ReactNode } from "react";
import { cn } from "../lib/utils";
import { Button as UIButton } from "./button";
import { Label } from "./label";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "./dialog";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "./alert-dialog";
import {
  Sheet as UISheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
} from "./sheet";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "./dropdown-menu";
import {
  Tooltip as UITooltip,
  TooltipContent,
  TooltipTrigger,
} from "./tooltip";

export { Input as TextInput } from "./input";
export { Textarea as TextArea } from "./textarea";
export { NativeSelect as Select } from "./native-select";
export { Checkbox } from "./checkbox";
export { Switch } from "./switch";
export { Badge } from "./badge";
export { Skeleton } from "./skeleton";
export {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
  TooltipProvider,
} from "./tooltip";

export function HintTooltip({
  content,
  children,
  side = "top",
}: {
  content: ReactNode;
  children: React.ReactElement;
  side?: "top" | "right" | "bottom" | "left";
}) {
  if (!content) return children;
  return (
    <UITooltip>
      <TooltipTrigger asChild>{children}</TooltipTrigger>
      <TooltipContent side={side}>{content}</TooltipContent>
    </UITooltip>
  );
}

// 页面保留现有业务命名，底层样式和交互统一由 shadcn/ui 组件负责。
const buttonVariants = {
  primary: "default",
  secondary: "outline",
  ghost: "ghost",
  danger: "destructive",
} as const;

export function Button({
  variant = "secondary",
  size = "sm",
  type = "button",
  className,
  ...props
}: Omit<ComponentProps<typeof UIButton>, "variant"> & {
  variant?: keyof typeof buttonVariants;
}) {
  return (
    <UIButton
      {...props}
      type={type}
      size={size}
      variant={buttonVariants[variant]}
      className={cn("text-[13px]", className)}
    />
  );
}

export function Field({
  label,
  children,
  hint,
  error,
}: {
  label: string;
  children: ReactNode;
  hint?: string;
  error?: string;
}) {
  return (
    <Label className="block w-full min-w-0 space-y-1.5 font-normal leading-5 select-auto">
      <span className="block truncate text-xs font-semibold text-secondary-foreground" title={label}>
        {label}
      </span>
      {children}
      {error && (
        <span role="alert" className="block text-xs text-danger break-words [overflow-wrap:anywhere]">
          {error}
        </span>
      )}
      {hint && (
        <span className="block text-xs text-muted-foreground break-words [overflow-wrap:anywhere]">{hint}</span>
      )}
    </Label>
  );
}

export function Spinner({ text = "加载中…" }: { text?: string }) {
  return (
    <span
      role="status"
      className="inline-flex items-center gap-2 text-sm text-muted-foreground"
    >
      <LoaderCircle className="size-4 animate-spin" />
      {text}
    </span>
  );
}

export function ErrorView({
  error,
  onRetry,
}: {
  error: unknown;
  onRetry?: () => void;
}) {
  return (
    <div
      role="alert"
      className="rounded-xl border border-danger-line bg-danger-muted p-4 text-sm text-danger"
    >
      <AlertCircle className="mb-2 size-5" />
      {error instanceof Error ? error.message : "操作未成功，请稍后重试"}
      {onRetry && (
        <div className="mt-3">
          <Button onClick={onRetry}>重试</Button>
        </div>
      )}
    </div>
  );
}

export function Sheet({
  open,
  onOpenChange,
  title,
  children,
  side = "right",
  className,
  padded = true,
  bodyClassName,
  showCloseButton = true,
  onOpenAutoFocus,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title?: string;
  children: ReactNode;
  side?: "left" | "right";
  className?: string;
  padded?: boolean;
  bodyClassName?: string;
  showCloseButton?: boolean;
  onOpenAutoFocus?: (event: Event) => void;
}) {
  return (
    <UISheet open={open} onOpenChange={onOpenChange}>
      <SheetContent
        side={side}
        showCloseButton={showCloseButton}
        aria-describedby={undefined}
        onOpenAutoFocus={(event) => {
          if (onOpenAutoFocus) {
            onOpenAutoFocus(event);
          } else {
            // 抽屉弹出时默认阻止自动抢焦，避免首个元素误触发 Tooltip 或在移动端意外唤起软键盘
            event.preventDefault();
          }
        }}
        className={cn(
          "w-[min(82vw,320px)] gap-0 sm:max-w-none",
          className,
        )}
      >
        {title && showCloseButton ? (
          <SheetHeader className="shrink-0 justify-center border-b border-divider bg-surface px-5 pt-[calc(env(safe-area-inset-top,0px)+0.875rem)] pb-3.5 pr-12">
            <SheetTitle>{title}</SheetTitle>
          </SheetHeader>
        ) : (
          <SheetTitle className="sr-only">{title || "详情"}</SheetTitle>
        )}
        <div
          className={cn(
            padded
              ? "scrollbar-thin min-h-0 flex-1 overflow-y-auto p-5 pb-[max(1.25rem,env(safe-area-inset-bottom))]"
              : "min-h-0 flex-1 flex flex-col overflow-hidden",
            !title && padded && "pt-[calc(env(safe-area-inset-top,0px)+1.25rem)] pr-12",
            bodyClassName,
          )}
        >
          {children}
        </div>
      </SheetContent>
    </UISheet>
  );
}

export function Menu({
  trigger,
  children,
  align = "end",
  side = "bottom",
}: {
  trigger: ReactNode;
  children: ReactNode;
  align?: "start" | "center" | "end";
  side?: "top" | "right" | "bottom" | "left";
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>{trigger}</DropdownMenuTrigger>
      <DropdownMenuContent
        align={align}
        side={side}
        sideOffset={6}
        collisionPadding={12}
      >
        {children}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

export function MenuItem({
  children,
  onSelect,
  disabled = false,
  danger = false,
}: {
  children: ReactNode;
  onSelect?: () => void;
  disabled?: boolean;
  danger?: boolean;
}) {
  return (
    <DropdownMenuItem
      disabled={disabled}
      onSelect={onSelect}
      variant={danger ? "destructive" : "default"}
    >
      {children}
    </DropdownMenuItem>
  );
}

export const MenuSeparator = DropdownMenuSeparator;

export function Modal({
  open,
  onOpenChange,
  title,
  description,
  preventOutsideClose = false,
  children,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description?: string;
  preventOutsideClose?: boolean;
  children: ReactNode;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        {...(!description ? { "aria-describedby": undefined } : {})}
        onPointerDownOutside={
          preventOutsideClose ? (e) => e.preventDefault() : undefined
        }
        onInteractOutside={
          preventOutsideClose ? (e) => e.preventDefault() : undefined
        }
        className="max-h-[85dvh] overflow-y-auto overflow-x-hidden sm:max-w-[520px]"
      >
        <DialogHeader className="pr-6 text-left">
          <DialogTitle>{title}</DialogTitle>
          {description && <DialogDescription>{description}</DialogDescription>}
        </DialogHeader>
        <div className="min-w-0">{children}</div>
      </DialogContent>
    </Dialog>
  );
}

export function ConfirmDialog({
  open,
  onOpenChange,
  title,
  description,
  confirmLabel,
  pending = false,
  onConfirm,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  description: string;
  confirmLabel: string;
  pending?: boolean;
  onConfirm: () => void;
}) {
  return (
    <AlertDialog
      open={open}
      onOpenChange={(next) => {
        if (!pending) onOpenChange(next);
      }}
    >
      <AlertDialogContent
        aria-busy={pending}
        onEscapeKeyDown={(event) => {
          if (pending) event.preventDefault();
        }}
      >
        <AlertDialogHeader>
          <AlertDialogTitle>{title}</AlertDialogTitle>
          <AlertDialogDescription>{description}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={pending}>取消</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={pending}
            onClick={(event) => {
              // 异步删除由调用方在成功后关闭；失败时保留确认框与错误提示。
              event.preventDefault();
              if (!pending) onConfirm();
            }}
          >
            {confirmLabel}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

export function Section({
  title,
  description,
  descriptionBold = false,
  action,
  children,
}: {
  title: string;
  description?: string;
  /**
   * 把标题下的说明也加粗。
   *
   * 默认保持常规字重，让说明稳定停在次要层级；只有明确要求「标题和说明都加粗」的分区
   * （例如模型服务页顶部的全局指令入口）才打开，避免顺手改掉整页已有的分区观感。
   */
  descriptionBold?: boolean;
  /** 标题右侧的操作入口，例如「全屏编辑」这类只作用于本节的操作。 */
  action?: ReactNode;
  /** 正文；只有标题和开关、没有正文的分区不传，也不留标题下方的空白。 */
  children?: ReactNode;
}) {
  return (
    <section className="min-w-0 rounded-xl border border-line bg-surface p-4 sm:p-5">
      <div
        className={cn(
          "flex items-start justify-between gap-3",
          children && "mb-5",
        )}
      >
        <div className="min-w-0">
          <h2 className="text-[15px] font-semibold text-heading">{title}</h2>
          {description && (
            <p
              className={cn(
                "mt-1 text-[13px] leading-5 text-muted-foreground",
                descriptionBold && "font-semibold",
              )}
            >
              {description}
            </p>
          )}
        </div>
        {action && <div className="shrink-0">{action}</div>}
      </div>
      {children}
    </section>
  );
}
