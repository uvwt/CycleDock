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
  assert.equal(row.schedule.timezone, "Asia/Shanghai");
  assert.equal(row.nextTriggerAt, makeSchedule().next_trigger_at);

  assert.equal(
    // 行内文案沿用编辑器既有格式（「每周」+「周三」）
    describeScheduleRule(makeSchedule({ frequency: "weekly", day_of_week: 3 })),
    "每周周三 19:00",
  );
  assert.equal(
    describeScheduleRule(
      makeSchedule({ frequency: "monthly", day_of_month: 1 }),
    ),
    "每月 1 日 19:00",
  );
  assert.equal(
    describeScheduleRule(
      makeSchedule({ frequency: "interval", interval_minutes: 30 }),
    ),
    "每 30 分钟",
  );
});

const normal = makeSchedule({ id: "on-19" });
const legacy = makeSchedule({
  id: "legacy-off",
  enabled: false,
  hour: 11,
  last_attempt_status: "failed",
  next_trigger_at: new Date(2026, 11, 29, 11).toISOString(),
});

test("混合列表只保留启用项，删除后重新读取旧停用项等同空列表", () => {
  const rows = describeScheduleRows([legacy, normal], { now: NOW });
  assert.deepEqual(
    rows.map((row) => row.schedule),
    [normal],
  );
  assert.deepEqual(describeScheduleRows([legacy]), []);
  assert.equal(legacy.enabled, false);
});

test("整卡暂停或归档时保留正常日程，恢复后再次显示下次时间", () => {
  const schedules = [normal, legacy, makeSchedule({ id: "other", hour: 20 })];
  for (const ongoingState of ["paused", "archived"]) {
    const rows = describeScheduleRows(schedules, { ongoingState, now: NOW });
    assert.deepEqual(
      rows.map((row) => row.schedule.id),
      ["on-19", "other"],
    );
    assert.ok(rows.every((row) => row.nextTriggerAt === null));
    assert.equal(scheduleCardStateNotice(ongoingState), ongoingState);
  }
  assert.equal(scheduleCardStateNotice("active"), null);
  assert.equal(
    describeScheduleRows(schedules, { now: NOW })[0].nextTriggerAt,
    normal.next_trigger_at,
  );
});

test("空列表与非法、过期的下次时间都不会渲染出误导时间", () => {
  assert.deepEqual(
    describeScheduleRows([], { ongoingState: "paused", now: NOW }),
    [],
  );

  const [stale, invalid, blank] = describeScheduleRows(
    [
      makeSchedule({
        id: "stale",
        next_trigger_at: new Date(2026, 11, 28, 12, 0, 0).toISOString(),
      }),
      makeSchedule({ id: "invalid", next_trigger_at: "not-a-date" }),
      makeSchedule({ id: "blank", next_trigger_at: "   " }),
    ],
    { ongoingState: "active", now: NOW },
  );
  assert.equal(stale.nextTriggerAt, null);
  assert.equal(invalid.nextTriggerAt, null);
  assert.equal(blank.nextTriggerAt, null);
});

test("整卡暂停保留正常规则，全停用与空列表的摘要一致", () => {
  const paused = summarizePlanSchedules([normal, legacy], {
    ongoingState: "paused",
    now: NOW,
  });
  assert.equal(paused.rulesText, "每天 19:00");
  assert.equal(paused.statusHint, "已暂停");
  assert.equal(paused.nextTriggerText, null);
  assert.equal(paused.hasFailedAttempt, false);
  for (const ongoingState of ["active", "paused", "archived"]) {
    const options = { ongoingState, now: NOW };
    assert.deepEqual(
      summarizePlanSchedules([legacy], options),
      summarizePlanSchedules([], options),
    );
  }
});

test("过期的下次时间不能遮住另一条有效规则的下次时间", () => {
  const stale = makeSchedule({
    id: "stale",
    hour: 9,
    next_trigger_at: NOW.toISOString(),
  });
  const summary = summarizePlanSchedules([legacy, stale, normal], { now: NOW });
  assert.equal(summary.nextTriggerText, "下次 今天 19:00");
});
