import test, { after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true, hmr: false },
  appType: "custom",
});
after(() => server.close());

await server.ssrLoadModule("/src/shared/preferences.ts");
const { describeScheduleRows, describeScheduleRule, scheduleCardStateNotice } =
  await server.ssrLoadModule("/src/features/cards/schedule-row.ts");
const { summarizePlanSchedules } = await server.ssrLoadModule(
  "/src/features/plans/schedule-summary.ts",
);

const NOW = new Date(2026, 11, 28, 13, 0, 0);

function makeSchedule(overrides = {}) {
  return {
    id: "sched-1",
    enabled: true,
    frequency: "daily",
    hour: 19,
    minute: 0,
    timezone: "Asia/Shanghai",
    next_trigger_at: new Date(2026, 11, 28, 19, 0, 0).toISOString(),
    ...overrides,
  };
}

test("启用的日程给出规则文案、时区和下次触发时间", () => {
  const [row] = describeScheduleRows([makeSchedule()], {
    ongoingState: "active",
    now: NOW,
  });
  assert.equal(row.ruleText, "每天 19:00");
  assert.equal(row.timezone, "Asia/Shanghai");
  assert.equal(row.disabled, false);
  assert.equal(row.nextTriggerAt, makeSchedule().next_trigger_at);

  assert.equal(
    // 行内文案沿用编辑器既有格式（「每周」+「周三」）
    describeScheduleRule(makeSchedule({ frequency: "weekly", day_of_week: 3 })),
    "每周周三 19:00",
  );
  assert.equal(
    describeScheduleRule(makeSchedule({ frequency: "monthly", day_of_month: 1 })),
    "每月 1 日 19:00",
  );
  assert.equal(
    describeScheduleRule(makeSchedule({ frequency: "interval", interval_minutes: 30 })),
    "每 30 分钟",
  );
});

test("旧数据里单条停用的规则保留展示并标为已停用，不再显示下次时间", () => {
  const [row] = describeScheduleRows(
    [
      makeSchedule({
        id: "legacy-off",
        enabled: false,
        hour: 11,
        next_trigger_at: new Date(2026, 11, 28, 11, 0, 0).toISOString(),
      }),
    ],
    { ongoingState: "active", now: NOW },
  );
  assert.equal(row.ruleText, "每天 11:00");
  assert.equal(row.disabled, true);
  // 停用规则不会触发，展示它的下次时间会变成过期误导信息
  assert.equal(row.nextTriggerAt, null);
});

test("整卡暂停或归档时正常日程全部保留，不算单条停用，也不显示会过期的下次时间", () => {
  const schedules = [
    makeSchedule({ id: "on-19", hour: 19 }),
    makeSchedule({ id: "legacy-off", enabled: false, hour: 11 }),
  ];

  const pausedRows = describeScheduleRows(schedules, {
    ongoingState: "paused",
    now: NOW,
  });
  // 仅因整卡暂停就丢掉正常日程是最需要避免的回归
  assert.equal(pausedRows.length, 2);
  assert.equal(pausedRows[0].disabled, false);
  assert.equal(pausedRows[1].disabled, true);
  assert.equal(pausedRows[0].nextTriggerAt, null);
  assert.equal(pausedRows[1].nextTriggerAt, null);
  assert.equal(scheduleCardStateNotice("paused"), "paused");

  const archivedRows = describeScheduleRows(schedules, {
    ongoingState: "archived",
    now: NOW,
  });
  assert.equal(archivedRows.length, 2);
  assert.equal(archivedRows[0].nextTriggerAt, null);
  assert.equal(scheduleCardStateNotice("archived"), "archived");

  assert.equal(scheduleCardStateNotice("active"), null);
  assert.equal(scheduleCardStateNotice(undefined), null);
});

test("空列表与非法、过期的下次时间都不会渲染出误导时间", () => {
  assert.deepEqual(
    describeScheduleRows([], { ongoingState: "paused", now: NOW }),
    [],
  );

  const [stale, invalid, blank] = describeScheduleRows(
    [
      makeSchedule({ id: "stale", next_trigger_at: new Date(2026, 11, 28, 12, 0, 0).toISOString() }),
      makeSchedule({ id: "invalid", next_trigger_at: "not-a-date" }),
      makeSchedule({ id: "blank", next_trigger_at: "   " }),
    ],
    { ongoingState: "active", now: NOW },
  );
  assert.equal(stale.nextTriggerAt, null);
  assert.equal(invalid.nextTriggerAt, null);
  assert.equal(blank.nextTriggerAt, null);
});

test("计划列表摘要仍区分整卡暂停与旧规则停用，整卡暂停不丢正常日程", () => {
  const normal = makeSchedule({ id: "on-19", hour: 19 });
  const legacyOff = makeSchedule({
    id: "legacy-off",
    enabled: false,
    hour: 11,
    last_attempt_status: "failed",
  });

  const paused = summarizePlanSchedules([normal, legacyOff], {
    ongoingState: "paused",
    now: NOW,
  });
  assert.equal(paused.rulesText, "每天 19:00");
  assert.equal(paused.statusHint, "已暂停");
  assert.equal(paused.nextTriggerText, null);

  const legacyOnly = summarizePlanSchedules([legacyOff], {
    ongoingState: "active",
    now: NOW,
  });
  assert.equal(legacyOnly.rulesText, "每天 11:00");
  assert.equal(legacyOnly.statusHint, "已停用");
  assert.equal(legacyOnly.nextTriggerText, null);
  // 旧停用规则的失败不计入提示
  assert.equal(legacyOnly.hasFailedAttempt, false);

  const empty = summarizePlanSchedules([], { ongoingState: "paused", now: NOW });
  assert.equal(empty.isEmpty, true);
  assert.equal(empty.rulesText, "");
  assert.equal(empty.nextTriggerText, null);
});
