import { useCallback, useRef, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { toast } from "sonner";
import { useTranslation } from "react-i18next";
import { keys, queryClient } from "../../app/query";
import { api } from "../api/client";
import type { Card, CardDetail } from "../api/types";
import {
  normalizeBatchMarkReadIDs,
  runBatchMarkRead,
  type BatchMarkReadOutcome,
} from "./batch-mark-read";
import { patchCachedCard } from "./card-cache";
import { activeCardAutoReadSuppression } from "./card-read-state";

export interface BatchMarkReadResult {
  /** 汇总状态；skipped 表示本次调用没有真正执行（无候选或上一次请求仍在进行）。 */
  status: BatchMarkReadOutcome["status"] | "skipped";
  /** 服务端确认更新的卡片数（各成功分片 updated_count 之和）。 */
  updatedCount: number;
  /** 请求失败的那一片卡片数；以重新同步后的服务端状态为准。 */
  failedCount: number;
  /** 因前面失败而没有发送的分片卡片数。 */
  pendingCount: number;
}

function computeMaxMessageSequence(detail?: CardDetail): number {
  if (!detail?.timeline?.length) return 0;
  return detail.timeline.reduce((max, event) => {
    if (event.type !== "message" && event.type !== "comment") return max;
    return Math.max(max, event.sequence || 0);
  }, 0);
}

/**
 * 统一卡片「标为未读 / 标为已读」状态切换（覆盖主聊天、讨论、Todo 与 Ongoing）。
 * 当操作对象是当前正在打开查看的卡片且切换为「未读」时，自动登记自动已读抑制基线，
 * 防止 CardPage 的自动已读 Effect 在下一毫秒立刻把手动未读清回已读。
 */
export function useCardReadState(card?: Card | null) {
  const { t } = useTranslation();

  return useMutation({
    mutationFn: ({
      id,
      unread,
    }: {
      id: string;
      unread: boolean;
      projectID?: string;
      isActive?: boolean;
    }) => (unread ? api.markCardUnread(id) : api.markCardRead(id)),
    onMutate: async ({ id, unread, projectID, isActive }) => {
      const targetProjectID = projectID || card?.project_id;
      const detail = queryClient.getQueryData<CardDetail>(keys.card(id));
      const cachedCards = targetProjectID
        ? queryClient.getQueryData<Card[]>(keys.cards(targetProjectID))
        : undefined;
      const targetCard =
        cachedCards?.find((item) => item.id === id) || detail?.card || card;

      const baselineSeq = Math.max(
        targetCard?.latest_message_sequence ?? 0,
        computeMaxMessageSequence(detail),
      );

      if (unread) {
        if (isActive) {
          activeCardAutoReadSuppression.markSuppressed(id, baselineSeq);
        }
      } else {
        activeCardAutoReadSuppression.clearSuppressed(id);
      }

      await Promise.all([
        queryClient.cancelQueries({ queryKey: keys.card(id) }),
        ...(targetProjectID
          ? [
              queryClient.cancelQueries({
                queryKey: keys.cards(targetProjectID),
              }),
              queryClient.cancelQueries({
                queryKey: keys.mainDiscussion(targetProjectID),
              }),
            ]
          : []),
      ]);

      const prevUnread = targetCard?.unread;
      const prevMarkedUnread = targetCard?.marked_unread;
      const prevLastReadSeq = targetCard?.last_read_message_sequence;

      patchCachedCard(queryClient, id, targetProjectID, {
        unread,
        marked_unread: unread,
        ...(unread
          ? {}
          : {
              last_read_message_sequence: Math.max(
                prevLastReadSeq ?? 0,
                baselineSeq,
              ),
            }),
      });

      return {
        targetProjectID,
        prevUnread,
        prevMarkedUnread,
        prevLastReadSeq,
      };
    },
    onSuccess: (result, variables, context) => {
      const targetProjectID = context?.targetProjectID || variables.projectID;
      patchCachedCard(queryClient, variables.id, targetProjectID, {
        last_read_message_sequence: result.last_read_message_sequence,
        unread: result.unread,
        marked_unread: result.marked_unread,
      });
      toast.success(
        result.marked_unread ? t("已标为未读") : t("已标为已读"),
      );
      if (targetProjectID) {
        void queryClient.invalidateQueries({
          queryKey: keys.cards(targetProjectID),
        });
        void queryClient.invalidateQueries({
          queryKey: keys.mainDiscussion(targetProjectID),
        });
      }
    },
    onError: (error, variables, context) => {
      if (variables.unread) {
        activeCardAutoReadSuppression.clearSuppressed(variables.id);
      }
      patchCachedCard(queryClient, variables.id, context?.targetProjectID, {
        unread: context?.prevUnread,
        marked_unread: context?.prevMarkedUnread,
        last_read_message_sequence: context?.prevLastReadSeq,
      });
      toast.error(
        error instanceof Error ? error.message : t("未读状态更新失败"),
      );
    },
  });
}

/**
 * 批量把多张卡片一次性标为已读（分组「全部已读」与快速切卡面板的「一键已读」共用）。
 *
 * 去重后的 ID 快照按后端单批上限（200）分片、按顺序发送：
 * - 不超过上限时只发一次请求，和单批接口的语义一致；
 * - 超过上限时自动拆成多批，避免整批被后端拒绝（原先逐卡发请求能处理任意数量）；
 * - 某批失败就停止后续批次：已成功的批次保留已读状态，只回滚失败批次与未发送批次的乐观更新；
 *   随后重新拉取列表，以后端状态为准，再按「已标为已读 / 失败 / 未处理」三类数量如实提示。
 *
 * 全程只改读状态：不动卡片生命周期、选择状态和置顶。
 */
export function useBatchMarkCardsRead(projectID: string) {
  const { t } = useTranslation();
  const [isPending, setIsPending] = useState(false);
  // 同步的在途标记：连点两下时第二次调用在 React 重新渲染前就能被挡住，避免重复分批。
  const inFlightRef = useRef(false);

  const resyncProject = useCallback(
    () =>
      Promise.allSettled([
        queryClient.invalidateQueries({ queryKey: keys.cards(projectID) }),
        queryClient.invalidateQueries({
          queryKey: keys.mainDiscussion(projectID),
        }),
      ]),
    [projectID],
  );

  const rollbackCards = useCallback(
    (
      ids: readonly string[],
      prevByID: Map<
        string,
        {
          unread?: boolean;
          marked_unread?: boolean;
          last_read_message_sequence?: number;
        }
      >,
    ) => {
      for (const id of ids) {
        const prev = prevByID.get(id);
        if (!prev) continue;
        patchCachedCard(queryClient, id, projectID, {
          unread: prev.unread,
          marked_unread: prev.marked_unread,
          last_read_message_sequence: prev.last_read_message_sequence,
        });
      }
    },
    [projectID],
  );

  const markBatchRead = useCallback(
    async (cardIDs: readonly string[]): Promise<BatchMarkReadResult> => {
      const uniqueIDs = normalizeBatchMarkReadIDs(cardIDs);
      if (!projectID || uniqueIDs.length === 0 || inFlightRef.current) {
        return {
          status: "skipped",
          updatedCount: 0,
          failedCount: 0,
          pendingCount: 0,
        };
      }

      inFlightRef.current = true;
      setIsPending(true);
      const cachedCards = queryClient.getQueryData<Card[]>(keys.cards(projectID));
      const prevByID = new Map<
        string,
        {
          unread?: boolean;
          marked_unread?: boolean;
          last_read_message_sequence?: number;
        }
      >();
      let outcome: BatchMarkReadOutcome | undefined;

      try {
        await Promise.all([
          ...uniqueIDs.map((id) =>
            queryClient.cancelQueries({ queryKey: keys.card(id) }),
          ),
          queryClient.cancelQueries({ queryKey: keys.cards(projectID) }),
          queryClient.cancelQueries({
            queryKey: keys.mainDiscussion(projectID),
          }),
        ]);

        for (const id of uniqueIDs) {
          const detail = queryClient.getQueryData<CardDetail>(keys.card(id));
          const targetCard =
            cachedCards?.find((item) => item.id === id) || detail?.card;
          const baselineSeq = Math.max(
            targetCard?.latest_message_sequence ?? 0,
            computeMaxMessageSequence(detail),
          );
          activeCardAutoReadSuppression.clearSuppressed(id);
          prevByID.set(id, {
            unread: targetCard?.unread,
            marked_unread: targetCard?.marked_unread,
            last_read_message_sequence: targetCard?.last_read_message_sequence,
          });

          patchCachedCard(queryClient, id, projectID, {
            unread: false,
            marked_unread: false,
            last_read_message_sequence: Math.max(
              targetCard?.last_read_message_sequence ?? 0,
              baselineSeq,
            ),
          });
        }

        outcome = await runBatchMarkRead(uniqueIDs, (chunkIDs) =>
          api.markCardsRead(projectID, chunkIDs),
        );

        if (outcome.status === "failed" || outcome.status === "partial") {
          // 只回滚失败分片与未发送分片；已成功分片保持已读，不回退成未读。
          rollbackCards([...outcome.failedIDs, ...outcome.pendingIDs], prevByID);
        }

        // 成功与失败都重新同步：失败分片可能已在服务端提交，最终状态以服务端为准。
        await resyncProject();

        if (outcome.status === "success") {
          if (outcome.updatedCount === 0) {
            toast.info(t("当前列表没有需要标为已读的卡片"));
          } else {
            toast.success(
              t("已标为已读 ({{count}})", { count: outcome.updatedCount }),
            );
          }
        } else {
          toast.error(
            outcome.pendingCount > 0
              ? t(
                  "已标为已读 {{done}} 张，{{failed}} 张失败，{{pending}} 张未处理",
                  {
                    done: outcome.updatedCount,
                    failed: outcome.failedCount,
                    pending: outcome.pendingCount,
                  },
                )
              : t("已标为已读 {{done}} 张，{{failed}} 张失败", {
                  done: outcome.updatedCount,
                  failed: outcome.failedCount,
                }),
          );
        }

        return {
          status: outcome.status,
          updatedCount: outcome.updatedCount,
          failedCount: outcome.failedCount,
          pendingCount: outcome.pendingCount,
        };
      } catch {
        // 正常路径不会走到这里（分片请求的报错已由 runBatchMarkRead 收口）。
        // 兜底时也只回滚未被服务端接受的分片，并重新同步，避免留下乐观更新的假已读。
        const rollbackIDs = outcome
          ? [...outcome.failedIDs, ...outcome.pendingIDs]
          : uniqueIDs;
        rollbackCards(rollbackIDs, prevByID);
        await resyncProject();
        toast.error(t("批量标为已读失败"));
        return {
          status: "failed",
          updatedCount: outcome?.updatedCount ?? 0,
          failedCount: outcome?.failedCount ?? rollbackIDs.length,
          pendingCount: outcome?.pendingCount ?? 0,
        };
      } finally {
        inFlightRef.current = false;
        setIsPending(false);
      }
    },
    [projectID, resyncProject, rollbackCards, t],
  );

  return { markBatchRead, isPending };
}
