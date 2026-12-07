import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { keys, queryClient } from "../../app/query";
import { api } from "../../shared/api/client";
import type { Card } from "../../shared/api/types";

const MAX_LENGTH = 500;

/**
 * 巡检判定条件：Ongoing 卡上独立保存的一句自然语言判定尺度。
 *
 * 主要由 Agent 按任务目标与已明确口径拟写，用户只做查看和按需修正，
 * 因此这里只有一个文本框，不提供信号/阈值/等级表单。
 * 编辑权限沿用卡片本身的文本编辑边界：远程通道托管的卡只读。
 */
export function CheckinCriteriaEditor({ card }: { card: Card }) {
  const saved = (card.checkin_criteria ?? "").trim();
  const [draft, setDraft] = useState<string | null>(null);
  const readOnly = Boolean(card.managed_by_remote_channel_id);
  const save = useMutation({
    mutationFn: (criteria: string | null) => api.updateCardCheckinCriteria(card.id, criteria),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: keys.card(card.id) });
      setDraft(null);
    },
  });

  const value = draft ?? saved;
  const dirty = draft !== null && draft.trim() !== saved;

  return (
    <section
      className="min-w-0 space-y-1.5"
      aria-label="巡检判定条件"
      data-testid="checkin-criteria"
    >
      <div className="flex items-center justify-between gap-2 text-[11px] font-medium text-muted-foreground">
        <span>巡检判定条件</span>
        {readOnly ? (
          <span className="text-[11px] font-normal">由远程通道托管，只读</span>
        ) : draft === null ? (
          <button
            type="button"
            className="text-[11px] font-normal text-muted-foreground hover:text-foreground"
            onClick={() => {
              save.reset();
              setDraft(saved);
            }}
          >
            {saved ? "修改" : "补充"}
          </button>
        ) : null}
      </div>
      {draft === null ? (
        saved ? (
          <p className="whitespace-pre-wrap break-words rounded-lg border border-line/40 bg-canvas/60 p-2.5 text-xs leading-relaxed text-secondary-foreground">
            {saved}
          </p>
        ) : (
          <p className="text-xs text-muted-foreground">
            未配置 · 沿用现有巡检行为。
          </p>
        )
      ) : (
        <form
          className="space-y-2"
          onSubmit={(event) => {
            event.preventDefault();
            save.mutate(draft.trim() === "" ? null : draft.trim());
          }}
        >
          <textarea
            className="w-full min-w-0 resize-y rounded-lg border border-line bg-canvas px-2.5 py-2 text-xs leading-relaxed"
            rows={3}
            maxLength={MAX_LENGTH}
            value={value}
            placeholder="例如：能获取到信息就算健康，没发现好价不算异常。"
            onChange={(event) => setDraft(event.target.value)}
            disabled={save.isPending}
          />
          <p className="text-[11px] text-muted-foreground">
            这里写健康和异常的判断尺度，卡片描述写查什么。留空保存等于清除配置。
          </p>
          {save.isError ? (
            <p className="text-[11px] text-danger" role="alert">
              保存失败，请稍后重试。
            </p>
          ) : null}
          <div className="flex items-center gap-2">
            <button
              type="submit"
              disabled={save.isPending || !dirty}
              className="rounded-md border border-line px-2.5 py-1 text-xs font-medium disabled:opacity-50"
            >
              {save.isPending ? "保存中…" : "保存"}
            </button>
            <button
              type="button"
              disabled={save.isPending}
              className="text-xs text-muted-foreground hover:text-foreground"
              onClick={() => {
                save.reset();
                setDraft(null);
              }}
            >
              取消
            </button>
            <span className="ml-auto text-[11px] tabular-nums text-muted-foreground">
              {value.length}/{MAX_LENGTH}
            </span>
          </div>
        </form>
      )}
    </section>
  );
}
