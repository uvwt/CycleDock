import { Suspense, lazy, useEffect, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import {
  Bell,
  BellOff,
  CheckCircle2,
  FileText,
  Mail,
  MailOpen,
  MoreHorizontal,
  Pencil,
  Pin,
  PinOff,
  Save,
  Trash2,
} from "lucide-react";
import { toast } from "sonner";
import { api } from "../../shared/api/client";
import type { Card, CardDetail } from "../../shared/api/types";
import { keys, queryClient } from "../../app/query";
import {
  patchCachedCard,
  removeCachedCard,
} from "../../shared/lib/card-cache";
import { useCardNotificationMute } from "../../shared/lib/useCardNotificationMute";
import { useCardTodoNotificationMode } from "../../shared/lib/useCardTodoNotificationMode";
import {
  todoCompletionNotificationsEnabled,
  useNotificationPreferences,
} from "../../shared/lib/useNotificationPreferences";
import { isCardUnread } from "../../shared/lib/card-read-state";
import { useCardReadState } from "../../shared/lib/useCardReadState";
import { isReviewTodoCard } from "../../shared/lib/review-acceptance";
import { useCompleteReviewCard } from "../../shared/lib/useCompleteReviewCard";
import {
  Button,
  ConfirmDialog,
  Field,
  Menu,
  MenuItem,
  MenuSeparator,
  Modal,
  Spinner,
  TextArea,
  TextInput,
} from "../../shared/ui/components";

const TaskDetailsPanel = lazy(() =>
  import("./TaskDetailsPanel").then((m) => ({ default: m.TaskDetailsPanel })),
);
import {
  Sheet as UISheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
} from "../../shared/ui/sheet";
import { useTranslation } from "react-i18next";

export function CardActions({
  card,
  taskDetails,
  onDeleted,
  menuSide = "bottom",
  preserve = false,
  variant = "inline",
  isActive = false,
}: {
  card: Card;
  taskDetails?: { detail: CardDetail; projectCards: Card[] };
  onDeleted: () => void;
  menuSide?: "bottom" | "right";
  // 主聊天跟着项目走，不能从讨论列表里归档或删除。
  preserve?: boolean;
  variant?: "inline" | "toolbar";
  // 当前卡片是否正在主视图打开（用于在当前打开卡片上标为未读时抑制自动回弹为已读）
  isActive?: boolean;
}) {
  const { t } = useTranslation();
  const [detailsOpen, setDetailsOpen] = useState(false);
  const [editOpen, setEditOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [isMobile, setIsMobile] = useState(false);
  const [title, setTitle] = useState(card.title);
  const [description, setDescription] = useState(card.description);

  useEffect(() => {
    if (typeof window === "undefined" || !window.matchMedia) return;
    const media = window.matchMedia("(max-width: 767px)");
    setIsMobile(media.matches);
    const handler = (e: MediaQueryListEvent) => setIsMobile(e.matches);
    media.addEventListener("change", handler);
    return () => media.removeEventListener("change", handler);
  }, []);

  const sync = async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: keys.card(card.id) }),
      queryClient.invalidateQueries({ queryKey: keys.cards(card.project_id) }),
      queryClient.invalidateQueries({
        queryKey: keys.schedules(card.project_id),
      }),
    ]);
  };

  const update = useMutation({
    mutationFn: () => api.updateCard(card.id, title.trim(), description.trim()),
    onSuccess: (updated) => {
      patchCachedCard(queryClient, card.id, card.project_id, updated);
      setEditOpen(false);
      toast.success("已保存");
      void sync();
    },
    onError: showError,
  });

  const togglePin = useMutation({
    mutationFn: (pinned: boolean) => api.pinCard(card.id, pinned),
    onMutate: async (pinned: boolean) => {
      await queryClient.cancelQueries({
        queryKey: keys.cards(card.project_id),
      });
      const prevPinnedAt = card.pinned_at;
      patchCachedCard(queryClient, card.id, card.project_id, {
        pinned_at: pinned ? new Date().toISOString() : undefined,
      });
      return { prevPinnedAt };
    },
    onSuccess: (updated) => {
      patchCachedCard(queryClient, card.id, card.project_id, updated);
      toast.success(updated.pinned_at ? "已置顶" : "已取消置顶");
      void sync();
    },
    onError: (error, _pinned, context) => {
      patchCachedCard(queryClient, card.id, card.project_id, {
        pinned_at: context?.prevPinnedAt,
      });
      showError(error);
    },
  });

  const toggleMute = useCardNotificationMute(card);
  const notificationPrefs = useNotificationPreferences();
  const todoNotificationToggle = useCardTodoNotificationMode(card);
  const todoNotificationEnabled = todoCompletionNotificationsEnabled(
    card.todo_notification_mode,
    notificationPrefs.data?.todo_completion_notifications_enabled ?? false,
  );
  const toggleReadState = useCardReadState(card);
  const completeReview = useCompleteReviewCard();
  const canCompleteReview = !preserve && isReviewTodoCard(card);
  const effectiveIsActive = isActive || variant === "toolbar";
  const unread = isCardUnread(card, effectiveIsActive);

  const remove = useMutation({
    mutationFn: () => api.deleteCard(card.id),
    onSuccess: () => {
      removeCachedCard(queryClient, card);
      void queryClient.invalidateQueries({
        queryKey: keys.cards(card.project_id),
      });
      const cardTypeLabel =
        card.kind === "discussion"
          ? "讨论"
          : card.kind === "ongoing"
            ? "定时任务"
            : "任务";
      toast.success(`${cardTypeLabel}已删除`);
      onDeleted();
    },
    onError: showError,
  });

  function openEditor() {
    setTitle(card.title);
    setDescription(card.description);
    setEditOpen(true);
  }

  const triggerButton =
    variant === "toolbar" ? (
      <button
        type="button"
        title="更多操作"
        aria-label="更多操作"
        onClick={isMobile ? () => setDrawerOpen(true) : undefined}
        className="inline-flex size-8 shrink-0 items-center justify-center rounded-lg border border-line bg-surface text-muted-foreground shadow-sm transition hover:bg-muted hover:text-foreground data-[state=open]:bg-muted data-[state=open]:text-foreground"
      >
        <MoreHorizontal className="size-4" />
      </button>
    ) : (
      <Button
        variant="ghost"
        size="icon-xs"
        title="更多操作"
        aria-label="更多操作"
        onClick={isMobile ? () => setDrawerOpen(true) : undefined}
        className="text-faint hover:text-foreground data-[state=open]:bg-muted data-[state=open]:text-foreground"
      >
        <MoreHorizontal className="size-4" />
      </Button>
    );

  const isChannelManaged = Boolean(card.managed_by_remote_channel_id);
  const canEditText = !preserve && !isChannelManaged;

  const cardKindLabel =
    card.kind === "discussion"
      ? t("讨论")
      : card.kind === "ongoing"
        ? t("定时任务")
        : t("任务");

  return (
    <>
      {isMobile ? (
        <>
          {triggerButton}
          <UISheet open={drawerOpen} onOpenChange={setDrawerOpen}>
            <SheetContent
              side="bottom"
              onOpenAutoFocus={(e) => e.preventDefault()}
              className="max-h-[85vh] rounded-t-2xl border-line/70 bg-surface/98 p-0 pb-safe backdrop-blur-md"
            >
              <div className="mx-auto mt-2.5 h-1.5 w-12 rounded-full bg-muted-foreground/20" />
              <SheetHeader className="border-b border-line/60 px-4 py-3">
                <SheetTitle className="text-left text-sm font-medium text-muted-foreground">
                  {card.title || cardKindLabel}
                </SheetTitle>
              </SheetHeader>
              <div className="flex flex-col gap-1 p-2">
                {canCompleteReview && (
                  <>
                    <button
                      type="button"
                      disabled={completeReview.isPending}
                      onClick={() => {
                        setDrawerOpen(false);
                        completeReview.mutate({
                          id: card.id,
                          projectID: card.project_id,
                        });
                      }}
                      className="flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-left text-sm font-medium text-emerald-600 transition active:bg-emerald-500/10 disabled:opacity-50 dark:text-emerald-400"
                    >
                      <CheckCircle2 className="size-4 text-emerald-600 dark:text-emerald-400" />
                      <span>{t("验收完成")}</span>
                    </button>
                    <div className="my-1 h-px bg-line/60" />
                  </>
                )}

                {taskDetails && card.kind !== "discussion" && (
                  <button
                    type="button"
                    onClick={() => {
                      setDrawerOpen(false);
                      setDetailsOpen(true);
                    }}
                    className="flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-left text-sm text-foreground transition active:bg-muted/80"
                  >
                    <FileText className="size-4 text-muted-foreground" />
                    <span>{t("任务详情")}</span>
                  </button>
                )}

                <button
                  type="button"
                  disabled={toggleReadState.isPending}
                  onClick={() => {
                    setDrawerOpen(false);
                    toggleReadState.mutate({
                      id: card.id,
                      unread: !unread,
                      projectID: card.project_id,
                      isActive: effectiveIsActive,
                    });
                  }}
                  className="flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-left text-sm text-foreground transition active:bg-muted/80 disabled:opacity-50"
                >
                  {unread ? (
                    <>
                      <MailOpen className="size-4 text-muted-foreground" />
                      <span>{t("标为已读")}</span>
                    </>
                  ) : (
                    <>
                      <Mail className="size-4 text-muted-foreground" />
                      <span>{t("标为未读")}</span>
                    </>
                  )}
                </button>

                {canEditText && (
                  <button
                    type="button"
                    onClick={() => {
                      setDrawerOpen(false);
                      openEditor();
                    }}
                    className="flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-left text-sm text-foreground transition active:bg-muted/80"
                  >
                    <Pencil className="size-4 text-muted-foreground" />
                    <span>{t("编辑信息")}</span>
                  </button>
                )}

                {/* 主讨论始终置顶，不提供切换置顶操作 */}
                {!preserve && (
                  <button
                    type="button"
                    disabled={togglePin.isPending}
                    onClick={() => {
                      setDrawerOpen(false);
                      togglePin.mutate(!card.pinned_at);
                    }}
                    className="flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-left text-sm text-foreground transition active:bg-muted/80 disabled:opacity-50"
                  >
                    {card.pinned_at ? (
                      <>
                        <PinOff className="size-4 text-muted-foreground" />
                        <span>{t("取消置顶")}</span>
                      </>
                    ) : (
                      <>
                        <Pin className="size-4 text-muted-foreground" />
                        <span>
                          {card.kind === "discussion"
                            ? t("置顶讨论")
                            : card.kind === "ongoing"
                              ? t("置顶定时任务")
                              : t("置顶任务")}
                        </span>
                      </>
                    )}
                  </button>
                )}

                <button
                  type="button"
                  disabled={toggleMute.isPending}
                  onClick={() => {
                    setDrawerOpen(false);
                    toggleMute.mutate({
                      id: card.id,
                      muted: !card.notifications_muted,
                      projectID: card.project_id,
                    });
                  }}
                  className="flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-left text-sm text-foreground transition active:bg-muted/80 disabled:opacity-50"
                >
                  {card.notifications_muted ? (
                    <>
                      <Bell className="size-4 text-muted-foreground" />
                      <span>{t("取消静音")}</span>
                    </>
                  ) : (
                    <>
                      <BellOff className="size-4 text-muted-foreground" />
                      <span>{t("静音通知")}</span>
                    </>
                  )}
                </button>

                {card.kind === "todo" && (
                  <button
                    type="button"
                    data-testid="card-menu-todo-notification"
                    disabled={todoNotificationToggle.isPending}
                    onClick={() => {
                      setDrawerOpen(false);
                      todoNotificationToggle.mutate({
                        id: card.id,
                        mode: todoNotificationEnabled ? "off" : "on",
                        projectID: card.project_id,
                      });
                    }}
                    className="flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-left text-sm text-foreground transition active:bg-muted/80 disabled:opacity-50"
                  >
                    {todoNotificationEnabled ? (
                      <BellOff className="size-4 text-muted-foreground" />
                    ) : (
                      <Bell className="size-4 text-muted-foreground" />
                    )}
                    <span>
                      {todoNotificationEnabled
                        ? t("关闭待验收/完成通知")
                        : t("开启待验收/完成通知")}
                    </span>
                  </button>
                )}

                {!preserve && (
                  <>
                    <div className="my-1 h-px bg-line/60" />
                    <button
                      type="button"
                      disabled={remove.isPending}
                      onClick={() => {
                        setDrawerOpen(false);
                        setDeleteOpen(true);
                      }}
                      className="flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-left text-sm font-medium text-danger transition active:bg-danger/10 disabled:opacity-50"
                    >
                      <Trash2 className="size-4" />
                      <span>
                        {card.kind === "discussion"
                          ? t("删除讨论")
                          : card.kind === "ongoing"
                            ? t("删除定时任务")
                            : t("删除任务")}
                      </span>
                    </button>
                  </>
                )}
              </div>
            </SheetContent>
          </UISheet>
        </>
      ) : (
        <Menu
          side={menuSide}
          align={menuSide === "right" ? "start" : "end"}
          trigger={triggerButton}
        >
          {canCompleteReview && (
            <>
              <MenuItem
                disabled={completeReview.isPending}
                onSelect={() =>
                  completeReview.mutate({
                    id: card.id,
                    projectID: card.project_id,
                  })
                }
              >
                <CheckCircle2 className="size-4 text-emerald-600 dark:text-emerald-400" />
                <span className="font-medium text-emerald-600 dark:text-emerald-400">
                  {t("验收完成")}
                </span>
              </MenuItem>
              <MenuSeparator />
            </>
          )}

          {taskDetails && card.kind !== "discussion" && (
            <MenuItem onSelect={() => setDetailsOpen(true)}>
              <FileText className="size-4" />
              {t("任务详情")}
            </MenuItem>
          )}

          <MenuItem
            disabled={toggleReadState.isPending}
            onSelect={() =>
              toggleReadState.mutate({
                id: card.id,
                unread: !unread,
                projectID: card.project_id,
                isActive: effectiveIsActive,
              })
            }
          >
            {unread ? (
              <>
                <MailOpen className="size-4" />
                {t("标为已读")}
              </>
            ) : (
              <>
                <Mail className="size-4" />
                {t("标为未读")}
              </>
            )}
          </MenuItem>

          {canEditText && (
            <MenuItem onSelect={openEditor}>
              <Pencil className="size-4" />
              {t("编辑信息")}
            </MenuItem>
          )}

          {/* 主讨论始终置顶，不提供切换置顶操作 */}
          {!preserve && (
            <MenuItem
              disabled={togglePin.isPending}
              onSelect={() => togglePin.mutate(!card.pinned_at)}
            >
              {card.pinned_at ? (
                <>
                  <PinOff className="size-4" />
                  {t("取消置顶")}
                </>
              ) : (
                <>
                  <Pin className="size-4" />
                  {card.kind === "discussion"
                    ? t("置顶讨论")
                    : card.kind === "ongoing"
                      ? t("置顶定时任务")
                      : t("置顶任务")}
                </>
              )}
            </MenuItem>
          )}

          <MenuItem
            disabled={toggleMute.isPending}
            onSelect={() =>
              toggleMute.mutate({
                id: card.id,
                muted: !card.notifications_muted,
                projectID: card.project_id,
              })
            }
          >
            {card.notifications_muted ? (
              <>
                <Bell className="size-4" />
                {t("取消静音")}
              </>
            ) : (
              <>
                <BellOff className="size-4" />
                {t("静音通知")}
              </>
            )}
          </MenuItem>

          {!preserve && (
            <>
              <MenuSeparator />
              <MenuItem
                danger
                disabled={remove.isPending}
                onSelect={() => setDeleteOpen(true)}
              >
                <Trash2 className="size-4" />
                {card.kind === "discussion"
                  ? t("删除讨论")
                  : card.kind === "ongoing"
                    ? t("删除定时任务")
                    : t("删除任务")}
              </MenuItem>
            </>
          )}
        </Menu>
      )}

      {taskDetails && card.kind !== "discussion" && (
        <Modal
          open={detailsOpen}
          onOpenChange={setDetailsOpen}
          preventOutsideClose
          title="任务详情"
          description="查看任务目标、来源关系，以及定时任务的健康状态和定时日程。"
        >
          {detailsOpen && (
            <Suspense
              fallback={
                <div className="grid py-8 place-items-center">
                  <Spinner />
                </div>
              }
            >
              <TaskDetailsPanel
                detail={taskDetails.detail}
                projectCards={taskDetails.projectCards}
                onChange={sync}
              />
            </Suspense>
          )}
        </Modal>
      )}

      <Modal
        open={editOpen}
        onOpenChange={setEditOpen}
        title={card.kind === "discussion" ? "编辑讨论信息" : "编辑任务信息"}
        description="标题和描述会作为后续 Agent 执行时的长期上下文。"
      >
        <div className="space-y-4">
          <Field label="标题">
            <TextInput
              autoFocus
              value={title}
              onChange={(event) => setTitle(event.target.value)}
              placeholder={card.kind === "discussion" ? "讨论标题" : "任务标题"}
            />
          </Field>
          <Field label="描述">
            <TextArea
              value={description}
              onChange={(event) => setDescription(event.target.value)}
              rows={5}
              placeholder="目标、范围与必要背景"
            />
          </Field>
          <div className="flex justify-end gap-2 pt-1">
            <Button
              disabled={update.isPending}
              onClick={() => setEditOpen(false)}
            >
              取消
            </Button>
            <Button
              variant="primary"
              disabled={!title.trim() || update.isPending}
              onClick={() => update.mutate()}
            >
              <Save className="size-4" />
              保存
            </Button>
          </div>
        </div>
      </Modal>

      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={setDeleteOpen}
        title={
          card.kind === "discussion"
            ? "删除这个讨论？"
            : card.kind === "ongoing"
              ? "删除这个定时任务？"
              : "删除这个任务？"
        }
        description={
          card.kind === "discussion"
            ? "已生成的 Todo / Ongoing 不会被删除，但这个讨论及其会话内容将不再保留。"
            : card.kind === "ongoing"
              ? "该定时任务的会话、健康打卡记录与周期规则等所有数据都将被彻底清除。"
              : "该任务的会话、执行记录与确认状态等所有数据都将被彻底清除。"
        }
        confirmLabel={
          card.kind === "discussion"
            ? "删除讨论"
            : card.kind === "ongoing"
              ? "删除定时任务"
              : "删除任务"
        }
        pending={remove.isPending}
        onConfirm={() => remove.mutate()}
      />
    </>
  );
}

function showError(error: unknown) {
  toast.error(error instanceof Error ? error.message : "操作失败");
}
