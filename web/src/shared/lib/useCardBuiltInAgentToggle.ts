import { useMutation } from "@tanstack/react-query";
import { toast } from "sonner";
import { useTranslation } from "react-i18next";
import { keys, queryClient } from "../../app/query";
import { api } from "../api/client";
import type { Card } from "../api/types";
import { patchCachedCard } from "./card-cache";

// 统一卡片级内置 Cycle Agent 开关切换（适用于主讨论、普通讨论、Todo 与 Ongoing）。
export function useCardBuiltInAgentToggle(card?: Card | null) {
  const { t } = useTranslation();

  return useMutation({
    mutationFn: ({
      id,
      enabled,
    }: {
      id: string;
      enabled: boolean;
      projectID?: string;
    }) => api.setCardBuiltInAgentEnabled(id, enabled),
    onMutate: async ({ id, enabled, projectID }) => {
      const targetProjectID = projectID || card?.project_id;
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
      const prevEnabled = card?.builtin_agent_enabled !== false;
      patchCachedCard(queryClient, id, targetProjectID, {
        builtin_agent_enabled: enabled,
      });
      return { prevEnabled, targetProjectID };
    },
    onSuccess: (updated) => {
      patchCachedCard(queryClient, updated.id, updated.project_id, updated);
      toast.success(
        updated.builtin_agent_enabled !== false
          ? t("已开启本卡内置 Cycle Agent")
          : t("已关闭本卡内置 Cycle Agent"),
      );
      void Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.card(updated.id) }),
        queryClient.invalidateQueries({
          queryKey: keys.cards(updated.project_id),
        }),
        ...(updated.kind === "discussion"
          ? [
              queryClient.invalidateQueries({
                queryKey: keys.mainDiscussion(updated.project_id),
              }),
            ]
          : []),
      ]);
    },
    onError: (error, variables, context) => {
      patchCachedCard(queryClient, variables.id, context?.targetProjectID, {
        builtin_agent_enabled: context?.prevEnabled,
      });
      toast.error(
        error instanceof Error ? error.message : t("内置 Agent 开关更新失败"),
      );
    },
  });
}
