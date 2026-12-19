import test, { after } from "node:test";
import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup as renderStatic } from "react-dom/server";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true },
  appType: "custom",
});
after(() => server.close());

const { buildDeviceUsageRecords, groupDeviceUsageRecords } = await server.ssrLoadModule(
  "/src/features/cards/deviceUsageRecords.ts",
);
// 组件里的文案走 i18n；先加载偏好模块把中文实例初始化好。
const { i18n } = await server.ssrLoadModule("/src/shared/preferences.ts");
await i18n.changeLanguage("zh");
const { DeviceUsageRecords } = await server.ssrLoadModule(
  "/src/features/cards/CardDeviceUsageSection.tsx",
);

const at = (minutes) =>
  new Date(Date.UTC(2026, 11, 12, 4, 0, 0) - minutes * 60_000).toISOString();

function row(minutes, fields = {}) {
  return {
    device_name: "MacMini",
    device_node_id: "node_macmini",
    observed_at: at(minutes),
    status: "succeeded",
    duration_ms: 1_000,
    attempt_status: "completed",
    attempt_number: 1,
    turn_id: `turn-${minutes}`,
    ...fields,
  };
}

const count = (markup, pattern) => (markup.match(pattern) ?? []).length;

/** 同一台设备 12 条记录：验收要求「设备名只出现一次」的最小场景。 */
function manyRows() {
  return Array.from({ length: 12 }, (_, index) =>
    row(6 + index * 5, {
      device_name: "Leslie",
      device_node_id: "node_leslie",
      status: index === 7 ? "failed" : "succeeded",
      duration_ms: 800 + index * 120,
      purpose: ["确认服务是否已启动", "先看日志再重启服务", "核对备份目录权限"][index % 3],
      error_summary: index === 7 ? "端口 8080 上没有进程在监听" : undefined,
      turn_id: `turn-many-${index + 1}`,
    }),
  );
}

test("同一台设备的记录全量归为一组，组内保持原有顺序", () => {
  const records = buildDeviceUsageRecords([row(10), row(20), row(30)]);
  const groups = groupDeviceUsageRecords(records);
  assert.equal(groups.length, 1);
  assert.equal(groups[0].deviceNodeID, "node_macmini");
  assert.equal(groups[0].deviceName, "MacMini");
  assert.deepEqual(
    groups[0].records.map((record) => record.key),
    records.map((record) => record.key),
  );
  assert.equal(groups[0].latestEndTime, records[0].endTime);
  assert.equal(groups[0].latestStatus, "succeeded");
});

test("多设备交错记录按设备聚在一处，组间按组内最新记录倒序", () => {
  const records = buildDeviceUsageRecords([
    row(10, { device_name: "TianYi", device_node_id: "node_tianyi", turn_id: "turn-a" }),
    row(20, { turn_id: "turn-b" }),
    row(30, { device_name: "TianYi", device_node_id: "node_tianyi", turn_id: "turn-c" }),
    row(50, { turn_id: "turn-d" }),
  ]);
  const groups = groupDeviceUsageRecords(records);
  assert.equal(groups.length, 2);
  // 最新一条记录在 TianYi 上，所以 TianYi 组排前面；组内仍是各自最新在前。
  assert.deepEqual(
    groups.map((group) => group.deviceNodeID),
    ["node_tianyi", "node_macmini"],
  );
  // 同一设备不按「连续相同」切分：中间夹了别的设备也归在同一组。
  assert.equal(groups[0].records.length, 2);
  assert.equal(groups[1].records.length, 2);
  assert.equal(groups[0].records[0].key, "turn-a\u0000node_tianyi");
});

test("按设备筛选后只剩一台设备时仍然只有一组", () => {
  const records = buildDeviceUsageRecords([
    row(10, { device_name: "TianYi", device_node_id: "node_tianyi", turn_id: "turn-a" }),
    row(20, { turn_id: "turn-b" }),
    row(30, { device_name: "TianYi", device_node_id: "node_tianyi", turn_id: "turn-c" }),
  ]);
  const groups = groupDeviceUsageRecords(
    records.filter((record) => record.deviceNodeID === "node_tianyi"),
  );
  assert.equal(groups.length, 1);
  assert.equal(groups[0].deviceName, "TianYi");
  assert.equal(groups[0].records.length, 2);
});

test("单设备 12 条记录：设备名只在组头出现一次，每条仍有目的、状态、时间与耗时", () => {
  const records = buildDeviceUsageRecords(manyRows());
  const groups = groupDeviceUsageRecords(records);
  assert.equal(records.length, 12);
  assert.equal(groups.length, 1);

  const markup = renderStatic(createElement(DeviceUsageRecords, { groups }));
  assert.equal(markup.split("Leslie").length - 1, 1, "设备名应只在组头出现一次");
  assert.equal(count(markup, /data-testid="device-usage-group"/g), 1);
  assert.equal(count(markup, /data-testid="device-usage-list"/g), 1);
  assert.equal(count(markup, /data-testid="device-usage-group-name"/g), 1);
  assert.equal(count(markup, /data-testid="device-usage-record"/g), 12);
  // 每条记录仍能点开绝对时间、仍显示耗时。
  assert.equal(count(markup, /data-testid="device-usage-time"/g), 12);
  assert.equal(count(markup, /data-testid="device-usage-purpose"/g), 12);
  assert.equal(count(markup, /耗时/g), 12);
  assert.equal(count(markup, /data-status="succeeded"/g), 11);
  assert.equal(count(markup, /data-status="failed"/g), 1);
  assert.equal(count(markup, /data-testid="device-usage-reason"/g), 1);
  assert.match(markup, /12 条记录/);
  assert.doesNotMatch(markup, /轮次|次执行|收到回执/);
});

test("多设备分组渲染：每台设备名各出现一次，组内条数正确", () => {
  const records = buildDeviceUsageRecords([
    row(10, { purpose: "先确认备份脚本卡在哪一步", turn_id: "turn-a" }),
    row(12, { purpose: "先确认备份脚本卡在哪一步", turn_id: "turn-a", duration_ms: 1_500 }),
    row(20, {
      device_name: "TianYi",
      device_node_id: "node_tianyi",
      turn_id: "turn-b",
    }),
    row(40, { turn_id: "turn-c" }),
  ]);
  const groups = groupDeviceUsageRecords(records);
  const markup = renderStatic(createElement(DeviceUsageRecords, { groups }));

  assert.equal(markup.split("MacMini").length - 1, 1);
  assert.equal(markup.split("TianYi").length - 1, 1);
  assert.equal(count(markup, /data-testid="device-usage-group"/g), 2);
  assert.equal(count(markup, /data-testid="device-usage-record"/g), 3);
  // 三组记录里只有两条写了目的：目的归并规则不变。
  assert.equal(count(markup, /data-testid="device-usage-purpose"/g), 1);
  assert.equal(count(markup, /条记录/g), 2);
  // 组间顺序：TianYi 的最新记录（20 分钟前）晚于 MacMini（10 分钟前）→ MacMini 组在前。
  assert.ok(markup.indexOf("MacMini") < markup.indexOf("TianYi"), markup);
  assert.match(markup, /aria-expanded="false"/);
});
