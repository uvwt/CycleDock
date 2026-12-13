import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Check, ChevronDown, Gauge } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { api } from "../../shared/api/client";
import { cn } from "../../shared/lib/utils";
import { patchCachedCard } from "../../shared/lib/card-cache";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "../../shared/ui/dropdown-menu";

/** 档位显示名：默认给「默认」，其余按标准档位直接显示。 */
const levelLabels: Record<string, string> = {
  low: "低",
  medium: "中",
  high: "高",
  xhigh: "极高",
  max: "最高",
};

export interface ReasoningMenuProps {
  className?: string;
  /** 当前会话对应的 Card；有值时选择按该卡会话持久保存。 */
  cardID?: string;
  projectID?: string;
  /** 该卡已保存的会话级覆盖；空字符串或 undefined 表示跟随路由默认。 */
  selectedEffort?: string;
  /** 当前生效模型可用档位；空数组表示该模型没有档位证据，此时不渲染选择器。 */
  levels?: string[];
  /** 路由默认强度，仅用于「默认」选项的说明文案。 */
  routeDefaultEffort?: string;
}

/**
 * 输入框旁的思考强度选择器。
 *
 * 语义要点（与后端一致）：
 * - 选择按 Card 会话持久保存，连续发送、刷新、切换卡片再回来都保留；
 * - 选「默认」清除会话覆盖、重新跟随当前路由默认；
 * - 只列当前模型可用档位，选择器本身不改全局路由配置。
 */
export function ReasoningMenu({
  className,
  cardID,
  projectID,
  selectedEffort,
  levels,
  routeDefaultEffort,
}: ReasoningMenuProps) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [open, setOpen] = useState(false);

  const available = levels ?? [];
  const current = (selectedEffort ?? "").trim();
  const currentLabel = current
    ? levelLabels[current] ?? current
    : t("默认");

  const mutation = useMutation({
    mutationFn: (effort: string) => {
      if (!cardID) return Promise.resolve(null);
      return api.setCardReasoningEffort(cardID, effort);
    },
    onMutate: (effort: string) => {
      const previous = current;
      if (cardID) {
        patchCachedCard(queryClient, cardID, projectID, {
          preferred_reasoning_effort: effort,
        });
      }
      return { previous };
    },
    onSuccess: (result) => {
      if (!cardID || !result) return;
      patchCachedCard(queryClient, cardID, projectID, {
        preferred_reasoning_effort: result.preferred_reasoning_effort,
        ...(result.reasoning_levels
          ? { reasoning_levels: result.reasoning_levels }
          : {}),
      });
    },
    onError: (error, _effort, context) => {
      if (cardID) {
        patchCachedCard(queryClient, cardID, projectID, {
          preferred_reasoning_effort: context?.previous ?? "",
        });
      }
      toast.error(
        error instanceof Error ? error.message : t("更新思考强度失败"),
      );
    },
  });

  // 没有档位证据的模型不显示控件，避免给出“能选但不生效”的假选项。
  if (available.length === 0) return null;

  return (
    <DropdownMenu open={open} onOpenChange={setOpen}>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          aria-label={t("选择思考强度")}
          title={
            current
              ? t("当前思考强度：{{level}}（仅这张卡生效，直到你改回默认）", {
                  level: currentLabel,
                })
              : routeDefaultEffort
                ? t("跟随路由默认（{{level}}）", {
                    level: levelLabels[routeDefaultEffort] ?? routeDefaultEffort,
                  })
                : t("跟随路由默认")
          }
          className={cn(
            "group inline-flex h-7 items-center gap-1.5 rounded-lg border border-line/60 bg-surface/70 px-2 text-xs text-muted-foreground transition hover:border-line hover:bg-surface hover:text-foreground active:scale-95 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring data-[state=open]:border-line data-[state=open]:bg-surface data-[state=open]:text-foreground",
            className,
          )}
        >
          <Gauge
            className={cn(
              "size-3 shrink-0",
              current ? "text-primary" : "text-muted-foreground group-hover:text-foreground",
            )}
          />
          <span className="max-w-[88px] truncate font-medium">
            {t("思考：{{level}}", { level: currentLabel })}
          </span>
          <ChevronDown className="size-3 shrink-0 text-faint transition-transform duration-200 group-data-[state=open]:rotate-180" />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align="start"
        className="min-w-[200px] max-w-[calc(100vw-2rem)]"
      >
        <DropdownMenuLabel className="text-xs text-muted-foreground">
          {t("这张卡一直沿用，直到你改回默认")}
        </DropdownMenuLabel>
        <DropdownMenuSeparator />
        <DropdownMenuItem
          onSelect={() => mutation.mutate("")}
          className="gap-2"
        >
          <Check
            className={cn(
              "size-3.5 shrink-0",
              current === "" ? "text-primary" : "opacity-0",
            )}
          />
          <span className="min-w-0 flex-1 truncate">
            {t("默认")}
            {routeDefaultEffort ? (
              <span className="ml-1 text-xs text-muted-foreground">
                ({levelLabels[routeDefaultEffort] ?? routeDefaultEffort})
              </span>
            ) : null}
          </span>
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        {available.map((level) => {
          const active = level === current;
          return (
            <DropdownMenuItem
              key={level}
              onSelect={() => mutation.mutate(level)}
              className="gap-2"
            >
              <Check
                className={cn(
                  "size-3.5 shrink-0",
                  active ? "text-primary" : "opacity-0",
                )}
              />
              <span className="min-w-0 flex-1 truncate">
                {levelLabels[level] ?? level}
                <span className="ml-1 text-xs text-muted-foreground">{level}</span>
              </span>
            </DropdownMenuItem>
          );
        })}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
