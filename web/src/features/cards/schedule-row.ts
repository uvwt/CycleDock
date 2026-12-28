import type { OngoingState, Schedule } from "../../shared/api/types";

/**
 * 「定时触发」区块里每条日程的展示模型。
 *
 * 单条日程已不再提供暂停/启用，界面上只保留编辑和删除；但旧数据里仍可能有
 * enabled=false 的停用规则，整卡暂停期间数据库里的 next_trigger_at 也不会刷新。
 * 这里统一决定「这条日程还会不会触发、要不要展示下次时间」，避免界面残留
 * 单条“已暂停”措辞或过期下次时间，也避免把整卡暂停误判成单条规则停用。
 */
export type ScheduleRowView = {
  id: string;
  /** 规则自身的周期描述，例如「每天 19:00」。 */
  ruleText: string;
  timezone: string;
  /** 真正会触发时的下次触发时间；整卡暂停/归档、旧停用规则或时间已过期时为 null。 */
  nextTriggerAt: string | null;
  /** 旧数据里单条停用的规则：仍展示并允许删除，但不再有恢复入口。 */
  disabled: boolean;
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
  return schedules.map((schedule) => ({
    id: schedule.id,
    ruleText: describeScheduleRule(schedule),
    timezone: schedule.timezone,
    // 整卡暂停/归档时日程照常保留但不会触发，数据库里的下次时间也不会刷新；
    // 旧停用规则同理。展示过期时间会误导用户，所以只在真正会触发时给出。
    nextTriggerAt:
      cardRunning && schedule.enabled
        ? upcomingTriggerAt(schedule.next_trigger_at, now)
        : null,
    disabled: !schedule.enabled,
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
