import test, { after } from "node:test";
import assert from "node:assert/strict";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true, hmr: false },
  appType: "custom",
});
after(() => server.close());

const {
  overviewRefreshBusy,
  overviewRefreshErrorLabel,
  overviewRefreshFailureNotice,
} = await server.ssrLoadModule("/src/shared/lib/home-overview.ts");
const client = await server.ssrLoadModule("/src/shared/api/client.ts");

// 与 i18next 一致：插值 {{name}}，未给参数时原样保留占位符。
const t = (key, options = {}) =>
  key.replace(/\{\{(\w+)\}\}/g, (match, name) =>
    options && name in options ? String(options[name]) : match,
  );

// 与后端 ProjectOverview 形状一致的最小底座。
const overview = (extra = {}) => ({
  project_id: "p1",
  state: "ready",
  summary: "概要",
  summary_source: "ai",
  refreshing: false,
  layout: { version: 1, source: "ai", sections: [] },
  counts: {},
  items: [],
  routine: { healthy_ongoings: [], notes: [] },
  ...extra,
});

test("忙态只认服务端在途事实，不把 refreshing 当成正在生成", () => {
  // 退避期 / 事实过期的 refreshing 只表示「按规则应该生成一次」；
  // 把它当在途会让页面在失败退避期永远显示「正在刷新」。
  assert.equal(overviewRefreshBusy(overview({ refreshing: true })), false);
  assert.equal(
    overviewRefreshBusy(overview({ refreshing: true, refresh: { in_flight: false } })),
    false,
  );
  // 只有真实租约才算在途。
  assert.equal(overviewRefreshBusy(overview({ refresh: { in_flight: true } })), true);
  // 还没拿到概要时不能凭空显示在途。
  assert.equal(overviewRefreshBusy(overview({})), false);
});

test("失败原因只给出错误码对应的说明，不回显原始错误文本", () => {
  assert.equal(overviewRefreshErrorLabel("model_error", t), "模型服务返回失败");
  assert.equal(overviewRefreshErrorLabel("timeout", t), "生成超时");
  assert.equal(overviewRefreshErrorLabel("invalid_output", t), "模型输出不合规");
  assert.equal(overviewRefreshErrorLabel("input_error", t), "事实输入构造失败");
  assert.equal(overviewRefreshErrorLabel("storage_error", t), "快照保存失败");
  // 未知错误码也只给大类，绝不把原始文本透给用户。
  assert.equal(overviewRefreshErrorLabel("upstream exploded at /model", t), "未知原因");
});

test("失败提示说明原因、保留核实事项并允许再次刷新", () => {
  const notice = overviewRefreshFailureNotice(
    overview({
      refresh: {
        in_flight: false,
        last_attempt: {
          status: "failed",
          error_code: "model_error",
          finished_at: "2026-01-01T00:00:00Z",
        },
      },
    }),
    t,
  );
  assert.match(notice, /模型服务返回失败/);
  assert.match(notice, /核实事项仍按程序结果保留/);
  assert.match(notice, /再刷新一次/);

  // 成功或还没有尝试记录时保持安静，不额外占首屏。
  assert.equal(
    overviewRefreshFailureNotice(
      overview({
        refresh: {
          in_flight: false,
          last_attempt: { status: "success", finished_at: "2026-01-01T00:00:00Z" },
        },
      }),
      t,
    ),
    "",
  );
  assert.equal(overviewRefreshFailureNotice(overview({}), t), "");
});

test("工作台刷新是显式 POST，只读概要仍是 GET", async (t2) => {
  const calls = [];
  t2.mock.method(globalThis, "fetch", async (url, init = {}) => {
    calls.push({ url: String(url), method: init.method ?? "GET" });
    return new Response(JSON.stringify({ status: "started", project_id: "p1" }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  });
  await client.api.refreshProjectOverview("p1");
  assert.match(calls.at(-1).url, /\/projects\/p1\/overview\/refresh$/);
  assert.equal(calls.at(-1).method, "POST");
  // 只读入口保持 GET：打开页面、轮询、浏览器刷新都不会因此触发生成。
  await client.api.projectOverview("p1");
  assert.match(calls.at(-1).url, /\/projects\/p1\/overview$/);
  assert.equal(calls.at(-1).method, "GET");
});

test("没有可用模型时保留错误码，供页面给出明确反馈", async (t2) => {
  t2.mock.method(globalThis, "fetch", async () =>
    new Response(
      JSON.stringify({
        error: { code: "overview_no_model", message: "当前工作区没有可用的模型路由" },
      }),
      { status: 409, headers: { "Content-Type": "application/json" } },
    ),
  );
  await assert.rejects(client.api.refreshProjectOverview("p1"), (error) => {
    assert.ok(error instanceof client.APIError);
    assert.equal(error.code, "overview_no_model");
    assert.equal(error.status, 409);
    return true;
  });
});
