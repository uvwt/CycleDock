import { useMutation, useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { useTranslation } from "react-i18next";
import { keys, queryClient } from "../../app/query";
import { api } from "../api/client";
import type { Card } from "../api/types";

export function useNotificationPreferences() {
  return useQuery({
    queryKey: keys.notificationPreferences,
    queryFn: api.notificationPreferences,
  });
}

export function useNotificationPreferencesMutation() {
  const { t } = useTranslation();
  return useMutation({
    mutationFn: (enabled: boolean) => api.setNotificationPreferences(enabled),
    onSuccess: (preferences) => {
      queryClient.setQueryData(keys.notificationPreferences, preferences);
      toast.success(
        preferences.todo_completion_notifications_enabled
          ? t("已开启待验收/完成通知")
          : t("已关闭待验收/完成通知"),
      );
      // 工作区默认变化会影响所有跟随默认的待办卡，刷新卡片缓存让开关与说明同步。
      void queryClient.invalidateQueries({ queryKey: ["cards"] });
      void queryClient.invalidateQueries({ queryKey: ["card"] });
    },
    onError: (error) => {
      toast.error(error instanceof Error ? error.message : t("通知设置保存失败"));
    },
  });
}

export function todoCompletionNotificationsEnabled(
  mode: Card["todo_notification_mode"],
  workspaceDefault: boolean,
): boolean {
  if (mode === "on") return true;
  if (mode === "off") return false;
  return workspaceDefault;
}
