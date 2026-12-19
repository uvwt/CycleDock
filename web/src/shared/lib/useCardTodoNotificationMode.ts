import { useMutation } from "@tanstack/react-query";
import { toast } from "sonner";
import { useTranslation } from "react-i18next";
import { keys, queryClient } from "../../app/query";
import { api } from "../api/client";
import type { Card } from "../api/types";
import { patchCachedCard } from "./card-cache";

export function useCardTodoNotificationMode(card?: Card | null) {
  const { t } = useTranslation();
  return useMutation({
    mutationFn: ({
      id,
      mode,
    }: {
      id: string;
      mode: "default" | "on" | "off";
      projectID?: string;
    }) => api.setCardTodoNotificationMode(id, mode),
    onMutate: async ({ id, mode, projectID }) => {
      const targetProjectID = projectID || card?.project_id;
      await Promise.all([
        queryClient.cancelQueries({ queryKey: keys.card(id) }),
        ...(targetProjectID
          ? [queryClient.cancelQueries({ queryKey: keys.cards(targetProjectID) })]
          : []),
      ]);
      const prevMode = card?.todo_notification_mode ?? "default";
      patchCachedCard(queryClient, id, targetProjectID, {
        todo_notification_mode: mode,
      });
      return { prevMode, targetProjectID };
    },
    onSuccess: (updated) => {
      patchCachedCard(queryClient, updated.id, updated.project_id, updated);
      toast.success(
        updated.todo_notification_mode === "on"
          ? t("已开启本卡待验收/完成通知")
          : t("已关闭本卡待验收/完成通知"),
      );
      void Promise.all([
        queryClient.invalidateQueries({ queryKey: keys.card(updated.id) }),
        queryClient.invalidateQueries({ queryKey: keys.cards(updated.project_id) }),
      ]);
    },
    onError: (error, variables, context) => {
      patchCachedCard(queryClient, variables.id, context?.targetProjectID, {
        todo_notification_mode: context?.prevMode,
      });
      toast.error(error instanceof Error ? error.message : t("通知设置保存失败"));
    },
  });
}
