import type { OngoingState, Schedule } from "../../shared/api/types";

/** 行和操作入口共用同一条有效规则，避免刷新后仍能操作已失效的目标。 */
export type ScheduleRowView = {
  schedule: Schedule;
  ruleText: string;
  nextTriggerAt: string | null;
};

/** 整卡暂停/归档提示只属于整张卡的状态，和单条规则的停用分开表达。 */
export function scheduleCardStateNotice(
  ongoingState?: OngoingState,
): "paused" | "archived" | null {
  return ongoingState === "paused" || ongoingState === "archived"
    ? ongoingState
    : null;
}

export function describeScheduleRows(
  schedules: readonly Schedule[],
  options: { ongoingState?: OngoingState; now?: Date } = {},
): ScheduleRowView[] {
  const { ongoingState = "active", now = new Date() } = options;
  const cardRunning = ongoingState === "active";
  // 单条停用不进入视图；整卡暂停只影响触发时间，不改变规则本身。
  return schedules
    .filter((schedule) => schedule.enabled)
    .map((schedule) => ({
      schedule,
      ruleText: describeScheduleRule(schedule),
      nextTriggerAt: cardRunning
        ? upcomingTriggerAt(schedule.next_trigger_at, now)
        : null,
    }));
}

function upcomingTriggerAt(value: string, now: Date): string | null {
  if (!value || !value.trim()) return null;
  const ms = new Date(value).getTime();
  if (Number.isNaN(ms) || ms <= now.getTime()) return null;
  return value;
}

export function describeScheduleRule(schedule: Schedule): string {
  if (schedule.frequency === "interval") {
    return `每 ${schedule.interval_minutes ?? 5} 分钟`;
  }
  const clock = `${String(schedule.hour).padStart(2, "0")}:${String(
    schedule.minute,
  ).padStart(2, "0")}`;
  if (schedule.frequency === "weekly") {
    const weekdays = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"];
    return `每周${weekdays[schedule.day_of_week ?? 0]} ${clock}`;
  }
  if (schedule.frequency === "monthly") {
    return `每月 ${schedule.day_of_month ?? 1} 日 ${clock}`;
  }
  return `每天 ${clock}`;
}
