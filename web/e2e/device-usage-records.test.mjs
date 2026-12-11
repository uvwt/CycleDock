import test, { after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true },
  appType: "custom",
});
after(() => server.close());

const {
  buildDeviceUsageRecords,
  deviceUsageDevices,
  summarizeDeviceUsage,
} = await server.ssrLoadModule("/src/features/cards/deviceUsageRecords.ts");

const at = (minutes) => new Date(Date.UTC(2026, 11, 12, 4, 0, 0) - minutes * 60_000).toISOString();

function row(minutes, fields = {}) {
  return {
    device_name: "MacMini",
    device_node_id: "node_macmini",
    observed_at: at(minutes),
    status: "succeeded",
    duration_ms: 0,
    attempt_status: "completed",
    attempt_number: 1,
    turn_id: "turn-1",
    ...fields,
  };
}

test("同一轮次同一设备的多条执行合并为一条，取最早开始与整体结果", () => {
  const records = buildDeviceUsageRecords([
    row(30, { duration_ms: 1_000 }),
    row(31, { duration_ms: 2_000 }),
  ]);
  assert.equal(records.length, 1);
  assert.equal(records[0].runs, 2);
  assert.equal(records[0].status, "succeeded");
  assert.equal(records[0].retries, 0);
  // 最早那条的开始时间 = 回执时间 - 自身耗时
  assert.equal(records[0].startTime, Date.parse(at(31)) - 2_000);
  assert.equal(records[0].endTime, Date.parse(at(30)));
  assert.equal(records[0].durationMS, 60_000 + 2_000);
});

test("不同轮次的同设备执行不合并", () => {
  const records = buildDeviceUsageRecords([
    row(30, { turn_id: "turn-2" }),
    row(60, { turn_id: "turn-1" }),
  ]);
  assert.equal(records.length, 2);
  assert.equal(records[0].endTime > records[1].endTime, true);
});

test("失败后成功时用重试次数表达，不暴露执行编号", () => {
  const one = buildDeviceUsageRecords([
    row(31, { status: "failed", duration_ms: 500 }),
    row(30, { status: "succeeded", duration_ms: 500, attempt_number: 2 }),
  ]);
  assert.equal(one[0].status, "succeeded");
  assert.equal(one[0].retries, 1);

  const two = buildDeviceUsageRecords([
    row(32, { status: "failed" }),
    row(31, { status: "failed", attempt_number: 2 }),
    row(30, { status: "succeeded", attempt_number: 3 }),
  ]);
  assert.equal(two[0].retries, 2);
  const sameAttempt = buildDeviceUsageRecords([
    row(31, { status: "failed" }), row(30),
  ]);
  assert.equal(sameAttempt[0].retries, 0);
});

test("最后一条失败时整体失败，原因只取首行并截断", () => {
  const records = buildDeviceUsageRecords([
    row(30, {
      status: "failed",
      error_summary: "云端备份目录不可写\nat Stack.trace line 2",
    }),
  ]);
  assert.equal(records[0].status, "failed");
  assert.equal(records[0].reason, "云端备份目录不可写");

  const long = buildDeviceUsageRecords([
    row(30, { status: "failed", error_summary: "错".repeat(300) }),
  ]);
  assert.equal(long[0].reason.length, 121);
  assert.match(long[0].reason, /…$/);
});

test("拿不到真实耗时时不显示耗时", () => {
  const records = buildDeviceUsageRecords([row(30), row(31, { duration_ms: 500 })]);
  assert.equal(records[0].startTime, null);
  assert.equal(records[0].durationMS, null);
});

test("执行中的尝试标记为进行中", () => {
  const records = buildDeviceUsageRecords([row(30, { attempt_status: "running" })]);
  assert.equal(records[0].status, "running");
});

test("折叠摘要是最近连续同结果，最多 3 条", () => {
  const records = buildDeviceUsageRecords([
    row(10, { turn_id: "turn-a" }),
    row(20, { turn_id: "turn-b" }),
    row(30, { turn_id: "turn-c" }),
    row(40, { turn_id: "turn-d" }),
    row(50, { turn_id: "turn-e", status: "failed" }),
  ]);
  const summary = summarizeDeviceUsage(records);
  assert.equal(summary.status, "succeeded");
  assert.equal(summary.count, 3);
  assert.equal(summary.at, records[0].startTime);

  const mixed = buildDeviceUsageRecords([
    row(10, { turn_id: "turn-a", status: "failed" }),
    row(20, { turn_id: "turn-b" }),
  ]);
  assert.equal(summarizeDeviceUsage(mixed).count, 1);
  assert.equal(summarizeDeviceUsage([]), null);
});

test("设备筛选只列出真正出现过的设备", () => {
  const records = buildDeviceUsageRecords([
    row(10, { turn_id: "turn-a" }),
    row(20, { turn_id: "turn-b", device_name: "TianYi", device_node_id: "node_tianyi" }),
    row(30, { turn_id: "turn-c" }),
  ]);
  const devices = deviceUsageDevices(records);
  assert.deepEqual(
    devices.map((device) => device.deviceNodeID).sort(),
    ["node_macmini", "node_tianyi"],
  );
});
