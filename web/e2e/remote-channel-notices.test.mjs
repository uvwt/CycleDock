import test, { after } from "node:test";
import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup as renderStatic } from "react-dom/server";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true, hmr: false },
  appType: "custom",
});
after(() => server.close());

const { describeUndeliveredNotice, describeUndeliveredNoticeScope } =
  await server.ssrLoadModule("/src/features/settings/remoteChannelNotices.ts");
const { RemoteChannelUndeliveredNotices } = await server.ssrLoadModule(
  "/src/features/settings/RemoteChannelUndeliveredNotices.tsx",
);

const RETRY_AT = "2026-12-18T11:30:00.000Z";

function notice(overrides = {}) {
  return {
    id: "notice-1",
    status: "waiting",
    reason: "quota_exhausted",
    label: "2 条通知合并（主聊天消息 2）",
    item_count: 2,
    important: false,
    attempts: 1,
    next_retry_at: RETRY_AT,
    first_failed_at: "2026-12-18T10:40:00.000Z",
    last_failed_at: "2026-12-18T10:45:00.000Z",
    ...overrides,
  };
}

test("额度用尽的等待记录说清会自动补发，并给出下次重试时间", () => {
  const meta = describeUndeliveredNotice(notice());
  assert.equal(meta.statusLabel, "等待重试");
  assert.equal(meta.tone, "text-warning");
  assert.match(meta.detail, /额度已用尽.*自动补发/);
  assert.match(meta.detail, /预计 .+ 后重试/);
});

test("平台限流的等待记录不会被说成已发送", () => {
  const meta = describeUndeliveredNotice(
    notice({ reason: "platform_throttled", next_retry_at: undefined }),
  );
  assert.equal(meta.statusLabel, "等待重试");
  assert.match(meta.detail, /限流冷却中/);
  assert.match(meta.detail, /稍后自动重试/);
  assert.doesNotMatch(meta.detail, /已送达|发送成功/);
});

test("达到死信阈值的记录标为最终未送达并写明尝试次数", () => {
  const meta = describeUndeliveredNotice(
    notice({
      status: "undelivered",
      reason: "platform_throttled",
      attempts: 5,
      next_retry_at: undefined,
    }),
  );
  assert.equal(meta.statusLabel, "最终未送达");
  assert.equal(meta.tone, "text-danger");
  assert.match(meta.detail, /微信平台多次拒绝发送/);
  assert.match(meta.detail, /已尝试 5 次后停止重试/);
  assert.doesNotMatch(meta.detail, /预计|自动重试/);
});

test("最终未送达且只有一次尝试时也不承诺重试", () => {
  const meta = describeUndeliveredNotice(
    notice({
      status: "undelivered",
      reason: "quota_exhausted",
      attempts: 1,
      next_retry_at: undefined,
    }),
  );
  assert.equal(meta.statusLabel, "最终未送达");
  assert.match(meta.detail, /额度一直未恢复/);
  assert.match(meta.detail, /多次尝试后停止重试/);
});

test("简述区分合并条数与是否包含重要提醒", () => {
  assert.equal(
    describeUndeliveredNoticeScope(notice({ item_count: 3, important: true })),
    "3 条通知 · 含重要提醒",
  );
  assert.equal(
    describeUndeliveredNoticeScope(notice({ item_count: 1, important: false })),
    "1 条通知",
  );
});

test("通道界面同时展示等待重试与最终未送达，不误报成功", () => {
  const html = renderStatic(
    createElement(RemoteChannelUndeliveredNotices, {
      notices: [
        notice({ id: "n-waiting" }),
        notice({
          id: "n-final",
          status: "undelivered",
          reason: "platform_throttled",
          label: "1 条通知：2 条通知合并（待验收 1、主聊天消息 1）",
          item_count: 2,
          important: true,
          attempts: 5,
          next_retry_at: undefined,
        }),
      ],
    }),
  );
  assert.match(html, /未送达通知 2 条/);
  assert.match(html, /data-notice-status="waiting"/);
  assert.match(html, /data-notice-status="undelivered"/);
  assert.match(html, /等待重试/);
  assert.match(html, /最终未送达/);
  assert.match(html, /含重要提醒/);
  assert.match(html, /主聊天消息 2/);
  assert.doesNotMatch(html, /已送达|发送成功/);
});

test("没有未送达记录时不渲染任何提醒块", () => {
  assert.equal(
    renderStatic(
      createElement(RemoteChannelUndeliveredNotices, { notices: [] }),
    ),
    "",
  );
  assert.equal(
    renderStatic(createElement(RemoteChannelUndeliveredNotices, {})),
    "",
  );
});
