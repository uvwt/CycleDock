import test, { after } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true, hmr: false },
  appType: "custom",
});
after(() => server.close());

const { i18n } = await server.ssrLoadModule("/src/shared/preferences.ts");
const { todoCompletionNotificationsEnabled } = await server.ssrLoadModule(
  "/src/shared/lib/useNotificationPreferences.ts",
);
const { api } = await server.ssrLoadModule("/src/shared/api/client.ts");

test("待验收/完成通知默认关闭，显式开关与旧数据都按优先级解析", () => {
  // 新卡片没有 todo_notification_mode、工作区也没开启：默认静默。
  assert.equal(todoCompletionNotificationsEnabled(undefined, false), false);
  assert.equal(todoCompletionNotificationsEnabled("default", false), false);
  // 单卡显式开启优先于工作区默认。
  assert.equal(todoCompletionNotificationsEnabled("on", false), true);
  // 单卡显式关闭优先于工作区开启。
  assert.equal(todoCompletionNotificationsEnabled("off", true), false);
  // 跟随默认时以工作区设置为准；旧卡片缺字段（undefined）不会被误判成开启。
  assert.equal(todoCompletionNotificationsEnabled("default", true), true);
  assert.equal(todoCompletionNotificationsEnabled(undefined, true), true);
});

test("新增通知设置文案都有英文翻译，不会在英文界面回落成中文 key", () => {
  const keys = [
    "待办完成/待验收通知",
    "默认开启",
    "默认关闭",
    "待办完成或进入待验收默认不发通知，减少重复提醒；失败、超时、连续失败熔断和待人工确认的工具审批始终保留。定时任务巡检、聊天回复与站内状态不受影响。单张待办卡可在卡片详情或菜单里单独覆盖此默认。",
    "已开启待验收/完成通知",
    "已关闭待验收/完成通知",
    "通知设置保存失败",
    "待验收/完成通知",
    "已开启：待办完成或进入待验收时通知",
    "默认关闭；失败、超时、熔断和工具审批仍会通知",
    "为什么没收到完成通知？为减少重复打扰，完成/待验收默认静默；可在此卡或「设置 → 通知」开启，聊天回复与定时巡检不受影响。",
    "关闭待验收/完成通知",
    "开启待验收/完成通知",
  ];
  for (const key of keys) {
    assert.equal(i18n.t(key, { lng: "zh" }), key, `中文应显示原文: ${key}`);
    assert.notEqual(i18n.t(key, { lng: "en" }), key, `缺少英文翻译: ${key}`);
  }
  // 默认关闭的说明必须讲清“为什么没通知”和“紧急仍保留”，不能只写一句开关名。
  const enHint = i18n.t(
    "为什么没收到完成通知？为减少重复打扰，完成/待验收默认静默；可在此卡或「设置 → 通知」开启，聊天回复与定时巡检不受影响。",
    { lng: "en" },
  );
  assert.match(enHint, /Settings → Notifications/);
  assert.match(enHint, /check-ins/);
});

test("通知偏好接口按工作区默认与卡片覆盖发送正确的请求体", async () => {
  const calls = [];
  const originalFetch = globalThis.fetch;
  globalThis.fetch = async (input, init = {}) => {
    calls.push({ url: String(input), method: init.method, body: init.body });
    const body = String(input).endsWith("/notifications/preferences")
      ? { todo_completion_notifications_enabled: true }
      : { id: "card-1", project_id: "proj-1", todo_notification_mode: "on" };
    return new Response(JSON.stringify(body), {
      status: 200,
      headers: { "content-type": "application/json" },
    });
  };
  try {
    await api.setNotificationPreferences(true);
    await api.setCardTodoNotificationMode("card-1", "on");
  } finally {
    globalThis.fetch = originalFetch;
  }

  assert.equal(calls.length, 2);
  assert.match(calls[0].url, /\/notifications\/preferences$/);
  assert.equal(calls[0].method, "PUT");
  assert.deepEqual(JSON.parse(calls[0].body), {
    todo_completion_notifications_enabled: true,
  });
  // 卡片级覆盖复用既有的静音通知端点，只带 todo_notification_mode，避免拆出第二套接口。
  assert.match(calls[1].url, /\/cards\/card-1\/notifications$/);
  assert.equal(calls[1].method, "POST");
  assert.deepEqual(JSON.parse(calls[1].body), { todo_notification_mode: "on" });
});

test("设置页只保留一个通知开关，Workspace 级待办开关已彻底移除", () => {
  const settings = readFileSync(
    fileURLToPath(new URL("../src/features/settings/NotificationSettings.tsx", import.meta.url)),
    "utf8",
  );
  // 只剩「浏览器通知」一个 role=switch。
  assert.equal(
    (settings.match(/role="switch"/g) ?? []).length,
    1,
    "通知设置页应只有一个开关",
  );
  assert.equal(settings.includes('aria-label={t("浏览器通知")}'), true);
  // Workspace 级待办开关不许改名、不许藏进折叠区、不许留旧 testid。
  assert.equal(settings.includes("workspace-todo-notification-switch"), false);
  assert.equal(settings.includes('t("待办完成/待验收通知")'), false);
  assert.equal(settings.includes("useNotificationPreferencesMutation"), false);
  assert.equal(settings.includes("todo_completion_notifications_enabled"), false);
  // 唯一开关下方必须讲清「哪些一定会推」和「完成/待验收怎么按卡开启」。
  const hintIndex = settings.indexOf('data-testid="notification-always-on-hint"');
  assert.notEqual(hintIndex, -1, "需要保留开关下方的统一说明");
  const hint = settings.slice(hintIndex);
  assert.match(hint, /失败、超时、连续失败熔断和待人工确认的工具审批一定会推送/);
  assert.match(hint, /待办完成与待验收默认不发通知/);
  assert.match(hint, /在卡片详情或菜单里单独开启/);
});

test("卡片级完成/待验收说明可独立读懂，不再依赖设置页总开关", () => {
  const card = readFileSync(
    fileURLToPath(new URL("../src/features/cards/CardHeaderInfoCard.tsx", import.meta.url)),
    "utf8",
  );
  const cardHint =
    "待办完成或进入待验收默认不发通知；在本卡开启后，完成或进入待验收会提醒一次。失败、超时、熔断和工具审批不受此开关影响。";
  const cardStatus = "默认不发；失败、超时、熔断和工具审批仍会通知";
  const settingsHint =
    "失败、超时、连续失败熔断和待人工确认的工具审批一定会推送，不受这里的开关影响。待办完成与待验收默认不发通知；想收某张卡的提醒，在卡片详情或菜单里单独开启。定时巡检、聊天回复与站内状态不受影响。";
  assert.equal(card.includes(cardHint), true, "卡片需要自洽的完成/待验收说明");
  assert.equal(card.includes(cardStatus), true, "卡片关态文案要写明「默认不发」");
  // 旧文案把用户指回设置页总开关，该总开关已删除，不能再出现。
  assert.equal(card.includes("「设置 → 通知」"), false);
  assert.equal(card.includes("默认关闭；失败、超时、熔断和工具审批仍会通知"), false);

  for (const key of [cardHint, cardStatus, settingsHint]) {
    assert.equal(i18n.t(key, { lng: "zh" }), key, `中文应显示原文: ${key}`);
    const en = i18n.t(key, { lng: "en" });
    assert.notEqual(en, key, `缺少英文翻译: ${key}`);
  }
  // 英文说明要同样讲清「一定会推」与「按卡开启」，不能退化成一句开关名。
  const enSettings = i18n.t(settingsHint, { lng: "en" });
  assert.match(enSettings, /always delivered/);
  assert.match(enSettings, /off by default/);
  assert.match(enSettings, /card's details or menu/);
  const enCard = i18n.t(cardHint, { lng: "en" });
  assert.match(enCard, /off by default/);
  assert.match(enCard, /unaffected by this switch/);
});
