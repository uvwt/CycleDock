import { useForm, useWatch } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import {
  scheduleFormDefaults,
  scheduleFormInput,
  scheduleFormSchema,
  type ScheduleFormValues,
} from "./schedule-form";
import {
  describeScheduleRows,
  scheduleCardStateNotice,
} from "./schedule-row";
import { useMemo, useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { useNavigate } from "react-router-dom";
import {
  CalendarClock,
  CalendarPlus,
  Check,
  Link2,
  Pencil,
  Save,
  Trash2,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { api } from "../../shared/api/client";
import type {
  Card,
  CardDetail,
  OngoingState,
  Schedule,
  ScheduleInput,
} from "../../shared/api/types";
import {
  Button,
  ConfirmDialog,
  Field,
  HintTooltip,
  Section,
  Select,
  TextInput,
} from "../../shared/ui/components";
import { RichText } from "../timeline/RichText";
import { OngoingHealthBadge } from "../../shared/ui/OngoingHealthBadge";
import { CardDeviceUsageSection } from "./CardDeviceUsageSection";

export function TaskDetailsPanel({
  detail,
  projectCards,
  onChange,
}: {
  detail: CardDetail;
  projectCards: Card[];
  onChange: () => Promise<void>;
}) {
  const navigate = useNavigate();
  const card = detail.card;
  const source = useMemo(
    () =>
      card.source_discussion_id
        ? projectCards.find((item) => item.id === card.source_discussion_id)
        : undefined,
    [card.source_discussion_id, projectCards],
  );

  return (
    <div className="max-h-[68vh] space-y-4 overflow-y-auto pr-1">
      <Section title="任务目标">
        {card.description?.trim() ? (
          <RichText
            content={card.description.trim()}
            className="text-sm leading-6 text-secondary-foreground"
          />
        ) : (
          <p className="text-sm leading-6 text-faint">暂无描述</p>
        )}
        {source && (
          <button
            type="button"
            onClick={() => navigate(`/chat/${source.project_id}/${source.id}`)}
            className="mt-3 inline-flex max-w-full items-center gap-1.5 text-left text-xs text-muted-foreground hover:text-sky-700 hover:underline"
          >
            <Link2 className="size-3.5 shrink-0 text-faint" />
            <span className="shrink-0 text-faint">来源 ·</span>
            <span className="truncate">{source.title}</span>
          </button>
        )}
      </Section>

      <CardDeviceUsageSection key={card.id} cardID={card.id} />

      {card.kind === "ongoing" && (
        <>
          <Section title="定时任务">
            {!card.checkin_disabled && (
              <div className="flex items-center justify-between gap-2 text-sm text-secondary-foreground">
                <div className="flex items-center gap-2">
                  <span>健康状态：</span>
                  <OngoingHealthBadge health={detail.health} />
                </div>
                {(detail.health === "warning" || detail.health === "critical") && (
                  <button
                    type="button"
                    onClick={async () => {
                      try {
                        await api.acknowledgeCheckin(card.id);
                        await onChange();
                        toast.success("已标记为已确认");
                      } catch (err) {
                        toast.error(
                          err instanceof Error ? err.message : "状态更新失败",
                        );
                      }
                    }}
                    className="inline-flex h-6 shrink-0 cursor-pointer items-center gap-1 rounded-md bg-emerald-600 px-2 text-xs font-medium text-white shadow-2xs transition hover:bg-emerald-500 active:scale-95"
                  >
                    <Check className="size-3" />
                    <span>已确认</span>
                  </button>
                )}
              </div>
            )}
            {!card.checkin_disabled && detail.last_checkin && (
              <p className="mt-2 text-xs leading-5 text-faint">
                最近巡检：{detail.last_checkin.content || "已记录"}
              </p>
            )}
          </Section>

          <ScheduleEditor
            cardID={card.id}
            schedules={detail.schedules}
            ongoingState={card.ongoing_state}
            onChange={onChange}
          />
        </>
      )}
    </div>
  );
}

export function ScheduleEditor({
  cardID,
  schedules,
  ongoingState,
  onChange,
}: {
  cardID: string;
  schedules: Schedule[];
  ongoingState?: OngoingState;
  onChange: () => Promise<void>;
}) {
  const [editingID, setEditingID] = useState<string | "new" | null>(null);
  const [deleteID, setDeleteID] = useState<string | null>(null);
  const editing = schedules.find((schedule) => schedule.id === editingID);
  const deleteTarget = schedules.find((schedule) => schedule.id === deleteID);
  // 单条日程只保留编辑和删除：暂停/恢复统一由整卡状态控制，
  // 旧数据里单条停用的规则仍列出来（标注「已停用」），方便继续编辑或删除。
  const rows = describeScheduleRows(schedules, { ongoingState });
  const cardStateNotice = scheduleCardStateNotice(ongoingState);

  const save = useMutation({
    mutationFn: (input: ScheduleInput) =>
      editing
        ? api.updateSchedule(cardID, editing.id, input)
        : api.createSchedule(cardID, input),
    onSuccess: async () => {
      await onChange();
      setEditingID(null);
      toast.success(editing ? "日程已更新" : "日程已添加");
    },
    // 保存失败时保留表单，用户修正后可以直接重试。
    onError: showError,
  });

  const remove = useMutation({
    mutationFn: (id: string) => api.deleteSchedule(cardID, id),
    onSuccess: async () => {
      await onChange();
      setEditingID(null);
      setDeleteID(null);
      toast.success("日程已移除，历史执行记录保留在时间线中");
    },
    // 删除失败时保留确认框与错误提示，用户可以直接重试。
    onError: showError,
  });

  return (
    <Section
      title="定时触发"
      description="日程只负责创建新的 Turn，不会绕过当前执行和排队规则；移除已有执行记录的日程仅停止后续触发并隐藏规则，历史记录仍保留在时间线中。"
    >
      {cardStateNotice && (
        <p
          data-testid="schedule-card-state"
          className="mb-2 rounded-lg bg-muted/60 px-3 py-2 text-xs leading-5 text-muted-foreground"
        >
          {cardStateNotice === "paused"
            ? "整张定时任务已暂停：日程照常保留，恢复后按规则继续触发。"
            : "整张定时任务已归档：日程照常保留，但不会触发。"}
        </p>
      )}
      <div className="space-y-2">
        {rows.length ? (
          rows.map((row) => (
            <div
              key={row.id}
              data-testid="schedule-row"
              className="rounded-xl bg-canvas p-3 text-sm"
            >
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div className="min-w-0">
                  <p className="font-semibold text-foreground">{row.ruleText}</p>
                  <p className="mt-1 text-xs leading-5 text-muted-foreground">
                    {row.nextTriggerAt
                      ? `下次 ${new Date(row.nextTriggerAt).toLocaleString()} · `
                      : ""}
                    {row.timezone}
                    {row.disabled ? " · 已停用" : ""}
                  </p>
                </div>
                <div className="flex shrink-0 gap-1">
                  <Button
                    variant="ghost"
                    disabled={save.isPending}
                    onClick={() => {
                      setEditingID(row.id);
                    }}
                  >
                    <Pencil className="size-3.5" />
                    编辑
                  </Button>
                  <HintTooltip content="删除日程">
                    <Button
                      variant="danger"
                      aria-label="删除日程"
                      disabled={remove.isPending}
                      onClick={() => {
                        setDeleteID(row.id);
                      }}
                    >
                      <Trash2 className="size-4" />
                    </Button>
                  </HintTooltip>
                </div>
              </div>
            </div>
          ))
        ) : (
          <p className="text-sm text-faint">暂无定时日程</p>
        )}
      </div>

      {editingID ? (
        <ScheduleForm
          key={editingID}
          schedule={editing}
          pending={save.isPending}
          onSave={(input) => save.mutate(input)}
          onCancel={() => setEditingID(null)}
        />
      ) : (
        <Button
          className="mt-4"
          onClick={() => {
            setEditingID("new");
          }}
        >
          <CalendarPlus className="size-4" />
          新增日程
        </Button>
      )}

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteID(null);
        }}
        title="删除这条日程？"
        description="移除后这条日程不再触发，已产生的执行记录仍保留在时间线中，其他日程不受影响。"
        confirmLabel="确认删除"
        pending={remove.isPending}
        onConfirm={() => {
          if (deleteTarget) remove.mutate(deleteTarget.id);
        }}
      />
    </Section>
  );
}

function ScheduleForm({
  schedule,
  pending,
  onSave,
  onCancel,
}: {
  schedule?: Schedule;
  pending: boolean;
  onSave: (input: ScheduleInput) => void;
  onCancel: () => void;
}) {
  const {
    register,
    control,
    handleSubmit,
    formState: { errors },
  } = useForm<ScheduleFormValues>({
    resolver: zodResolver(scheduleFormSchema),
    defaultValues: scheduleFormDefaults(schedule),
    // 频率切换后移除无关日期，避免隐藏字段阻止提交或泄漏到请求。
    shouldUnregister: true,
  });
  const frequency = useWatch({ control, name: "frequency" });

  return (
    <form
      noValidate
      onSubmit={handleSubmit((value) => {
        // 单条日程不再提供启用开关：新建记录默认启用，编辑旧停用规则时沿用原状态，
        // 避免一次保存把停用的旧规则悄悄启用。
        if (!pending)
          onSave(scheduleFormInput(value, schedule?.enabled ?? true));
      })}
      className="mt-4 space-y-3 rounded-xl border border-dashed border-line p-3"
    >
      <p className="flex items-center gap-2 text-sm font-semibold text-foreground">
        <CalendarClock className="size-4" />
        {schedule ? "编辑日程" : "新增日程"}
      </p>
      <fieldset disabled={pending} className="space-y-3">
        <Field label="频率" error={errors.frequency?.message}>
          <Select
            aria-label="频率"
            {...register("frequency")}
            aria-invalid={!!errors.frequency}
          >
            <option value="daily">每天</option>
            <option value="weekly">每周</option>
            <option value="monthly">每月</option>
            <option value="interval">按分钟间隔</option>
          </Select>
        </Field>
        {frequency === "weekly" && (
          <Field label="星期（0=周日）" error={errors.weekday?.message}>
            <TextInput
              type="number"
              min={0}
              max={6}
              {...register("weekday", { valueAsNumber: true })}
              aria-invalid={!!errors.weekday}
            />
          </Field>
        )}
        {frequency === "monthly" && (
          <Field label="日期（1–28）" error={errors.monthday?.message}>
            <TextInput
              type="number"
              min={1}
              max={28}
              {...register("monthday", { valueAsNumber: true })}
              aria-invalid={!!errors.monthday}
            />
          </Field>
        )}
        {frequency === "interval" ? (
          <Field
            label="间隔分钟（1–1440）"
            error={errors.interval_minutes?.message}
          >
            <TextInput
              type="number"
              min={1}
              max={1440}
              {...register("interval_minutes", { valueAsNumber: true })}
              aria-invalid={!!errors.interval_minutes}
            />
          </Field>
        ) : (
          <Field label="时间" error={errors.time?.message}>
            <TextInput
              type="time"
              {...register("time")}
              aria-invalid={!!errors.time}
            />
          </Field>
        )}
        <Field label="IANA 时区" error={errors.timezone?.message}>
          <TextInput
            {...register("timezone")}
            aria-invalid={!!errors.timezone}
          />
        </Field>
        <div className="flex flex-wrap gap-2">
          <Button type="submit" variant="primary" disabled={pending}>
            <Save className="size-4" />
            保存
          </Button>
          <Button disabled={pending} onClick={onCancel}>
            <X className="size-4" />
            取消
          </Button>
        </div>
      </fieldset>
    </form>
  );
}

function showError(error: unknown) {
  toast.error(error instanceof Error ? error.message : "操作失败");
}
