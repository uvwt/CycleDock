import test, { after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true },
  appType: "custom",
});
after(() => server.close());

const { buildDeviceUsageRecords, summarizeDeviceUsage } = await server.ssrLoadModule(
  "/src/features/cards/deviceUsageRecords.ts",
);

const at = (minutes) =>
  new Date(Date.UTC(2026, 11, 12, 4, 0, 0) - minutes * 60_000).toISOString();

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

test("同一目的下连续的回执归并成一行，并保留这句目的", () => {
  const records = buildDeviceUsageRecords([
    row(30, { purpose: "先确认备份脚本卡在哪一步", duration_ms: 1_000 }),
    row(31, { purpose: "先确认备份脚本卡在哪一步", duration_ms: 2_000, attempt_number: 2 }),
  ]);
  assert.equal(records.length, 1);
  assert.equal(records[0].runs, 2);
  assert.equal(records[0].purpose, "先确认备份脚本卡在哪一步");
  assert.equal(records[0].key, "turn-1\u0000node_macmini");
});

test("换目的后另起一行，同一轮次同一设备出现多个阶段", () => {
  const records = buildDeviceUsageRecords([
    row(30, { purpose: "改用增量同步后重跑备份", duration_ms: 2_000 }),
    row(32, { purpose: "先确认备份脚本卡在哪一步", duration_ms: 1_000 }),
    row(33, { purpose: "先确认备份脚本卡在哪一步", duration_ms: 1_000 }),
  ]);
  assert.equal(records.length, 2);
  // 最新的阶段排在前面
  assert.equal(records[0].purpose, "改用增量同步后重跑备份");
  assert.equal(records[0].runs, 1);
  assert.equal(records[1].purpose, "先确认备份脚本卡在哪一步");
  assert.equal(records[1].runs, 2);
  assert.notEqual(records[0].key, records[1].key);
});

test("没写目的时只显示动作，不事后猜目的，旧记录缺字段也不报错", () => {
  const legacy = buildDeviceUsageRecords([row(30), row(31, { duration_ms: 1_000 })]);
  assert.equal(legacy.length, 1);
  assert.equal(legacy[0].purpose, "");
  assert.equal(legacy[0].runs, 2);

  const blank = buildDeviceUsageRecords([row(30, { purpose: "   \n  " })]);
  assert.equal(blank[0].purpose, "");

  const mixed = buildDeviceUsageRecords([
    row(30, { purpose: "确认服务是否已启动" }),
    row(31),
  ]);
  assert.equal(mixed.length, 2);
  assert.deepEqual(
    mixed.map((record) => record.purpose).sort(),
    ["", "确认服务是否已启动"],
  );
});

test("目的里的换行与多余空白折叠成一句话", () => {
  const records = buildDeviceUsageRecords([row(30, { purpose: " 先看日志\n再\t重启服务 " })]);
  assert.equal(records[0].purpose, "先看日志 再 重启服务");
});

test("不同轮次的同目的记录互不合并，阶段各自计入折叠摘要", () => {
  const records = buildDeviceUsageRecords([
    row(10, { turn_id: "turn-a", purpose: "确认服务是否已启动" }),
    row(20, { turn_id: "turn-b", purpose: "确认服务是否已启动" }),
    row(30, { turn_id: "turn-c" }),
  ]);
  assert.equal(records.length, 3);
  const summary = summarizeDeviceUsage(records);
  assert.equal(summary.count, 3);

  const phased = buildDeviceUsageRecords([
    row(10, { purpose: "阶段一" }),
    row(20, { purpose: "阶段二" }),
  ]);
  assert.equal(phased.length, 2);
  assert.equal(summarizeDeviceUsage(phased).count, 2);
});
