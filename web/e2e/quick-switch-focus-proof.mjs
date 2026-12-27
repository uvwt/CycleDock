// 手动视觉/交互回归证据：验证免打扰卡在首页焦点、快速切换和人工回复定位中的表现。
// 用法：node e2e/quick-switch-focus-proof.mjs（需先 npm run build；脚本自行启动隔离 mock）。
import { spawn } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { setTimeout as sleep } from "node:timers/promises";

const WEB = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const CHROME =
  process.env.CHROME ||
  `${process.env.HOME}/.cache/ms-playwright/chromium-1260/chrome-linux64/chrome`;
const OUT = resolve(WEB, "browser-proof");
mkdirSync(OUT, { recursive: true });

const PORT = Number(process.env.MOCK_PORT || 4198);
const BASE = `http://127.0.0.1:${PORT}`;
const DEBUG_PORT = Number(process.env.CDP_PORT || 9358);
const USER_DIR = `${process.env.HOME}/tmp/chr-muted-focus-proof-${Date.now()}`;

async function startMock() {
  const child = spawn(process.execPath, [resolve(WEB, "e2e/mock-server.mjs")], {
    cwd: WEB,
    env: { ...process.env, MOCK_PORT: String(PORT), MUTED_FOCUS_PROOF: "1" },
    stdio: "ignore",
  });
  for (let i = 0; i < 80; i += 1) {
    try {
      const res = await fetch(`${BASE}/api/v1/me`);
      if (res.ok) return child;
    } catch {}
    await sleep(150);
  }
  child.kill("SIGKILL");
  throw new Error("mock server not ready");
}

const chrome = spawn(
  CHROME,
  [
    "--headless=new",
    "--no-sandbox",
    "--hide-scrollbars",
    `--remote-debugging-port=${DEBUG_PORT}`,
    `--user-data-dir=${USER_DIR}`,
    "about:blank",
  ],
  { stdio: "ignore" },
);

let version;
for (let i = 0; i < 80; i += 1) {
  try {
    version = await (await fetch(`http://127.0.0.1:${DEBUG_PORT}/json/version`)).json();
    break;
  } catch {
    await sleep(250);
  }
}
if (!version) throw new Error("chrome not ready");
const ws = new WebSocket(version.webSocketDebuggerUrl);
await new Promise((res, rej) => {
  ws.onopen = res;
  ws.onerror = rej;
});
let seq = 0;
const pending = new Map();
ws.onmessage = (event) => {
  const msg = JSON.parse(event.data);
  if (msg.id && pending.has(msg.id)) {
    pending.get(msg.id)(msg);
    pending.delete(msg.id);
  }
};
const send = (method, params = {}, sessionId) =>
  new Promise((resolveCall, reject) => {
    const id = ++seq;
    pending.set(id, (m) =>
      m.error ? reject(new Error(`${method}: ${JSON.stringify(m.error)}`)) : resolveCall(m.result),
    );
    ws.send(JSON.stringify({ id, method, params, sessionId }));
  });

async function runViewport(name, width, height, mobile) {
  const mock = await startMock();
  const { targetId } = await send("Target.createTarget", { url: "about:blank" });
  const { sessionId } = await send("Target.attachToTarget", { targetId, flatten: true });
  await send("Page.enable", {}, sessionId);
  await send("Runtime.enable", {}, sessionId);
  await send("Network.enable", {}, sessionId);
  await send(
    "Emulation.setDeviceMetricsOverride",
    { width, height, deviceScaleFactor: mobile ? 2 : 1, mobile },
    sessionId,
  );

  async function evaluate(expression) {
    const r = await send(
      "Runtime.evaluate",
      { expression, returnByValue: true, awaitPromise: true },
      sessionId,
    );
    if (r.exceptionDetails) {
      throw new Error(
        "eval: " + JSON.stringify(r.exceptionDetails.exception?.description || r.exceptionDetails.text),
      );
    }
    return r.result.value;
  }
  async function waitFor(expression, timeout = 25000) {
    const start = Date.now();
    while (Date.now() - start < timeout) {
      if (await evaluate(expression)) return true;
      await sleep(150);
    }
    throw new Error("timeout waiting: " + expression);
  }
  async function shot(file) {
    const { data } = await send(
      "Page.captureScreenshot",
      { format: "png", captureBeyondViewport: false },
      sessionId,
    );
    writeFileSync(`${OUT}/${file}`, Buffer.from(data, "base64"));
  }
  async function navigateHome() {
    await send("Page.navigate", { url: `${BASE}/` }, sessionId);
    await waitFor('document.readyState === "complete"');
    await waitFor('!!document.querySelector(\'[aria-label="当前焦点"]\')', 30000);
    await sleep(800);
  }
  const FOCUS_TEXT = `(() => {
    const el = document.querySelector('[aria-label="当前焦点"]');
    return el ? el.innerText : '';
  })()`;

  await navigateHome();
  const initialFocusText = await evaluate(FOCUS_TEXT);
  const included = [
    "免打扰 · 待审批",
    "免打扰 · 人工运行中",
    "非免打扰 · 人工排队",
    ...(mobile ? [] : ["免打扰 · 人工回复未读", "免打扰 · 置顶常驻"]),
  ];
  const excluded = [
    "免打扰 · 人工排队中",
    "免打扰 · 定时运行中",
    "免打扰 · 仅 Working",
    "免打扰 · 自动未读",
  ];
  for (const title of included) {
    if (!initialFocusText.includes(title)) throw new Error(`${name} 焦点缺少「${title}」: ${initialFocusText}`);
  }
  for (const title of excluded) {
    if (initialFocusText.includes(title)) throw new Error(`${name} 焦点不应包含「${title}」: ${initialFocusText}`);
  }
  for (const chip of ["1 待确认", "2 运行中", "1 未读", "1 置顶"]) {
    if (!initialFocusText.includes(chip)) throw new Error(`${name} 焦点统计缺少「${chip}」: ${initialFocusText}`);
  }
  await shot(`muted-quick-switch-focus-${name}-home.png`);

  // 打开快速切换弹窗。
  const opened = await evaluate(`(() => {
    const btns = [...document.querySelectorAll('button[aria-label="快速切换卡片 (⌘K)"]')].filter(
      (b) => b.offsetWidth > 0 && b.offsetHeight > 0,
    );
    if (btns.length > 0) { btns[0].click(); return 'button'; }
    window.dispatchEvent(new CustomEvent('cycledock:open-quick-switcher'));
    return 'event';
  })()`);
  await waitFor('!!document.querySelector(\'[data-switcher-tab="focus"]\')');
  await sleep(500);
  const switcherState = await evaluate(`(() => {
    const rows = [...document.querySelectorAll('[data-switcher-card-row]')].map((el) => el.getAttribute('data-switcher-card-row'));
    const modalText = (document.querySelector('[role="dialog"]') || document.body).innerText;
    return { rows, hasUnread: modalText.includes('免打扰 · 人工回复未读'), hasRunning: modalText.includes('免打扰 · 人工运行中') };
  })()`);
  for (const id of ["muted-approval", "muted-human-running", "muted-human-unread", "muted-pinned", "normal-human-queued"]) {
    if (!switcherState.rows.includes(id)) throw new Error(`${name} 快速切换焦点缺少 ${id}: ${JSON.stringify(switcherState)}`);
  }
  for (const id of ["muted-human-queued", "muted-auto-running", "muted-working-only", "muted-auto-unread"]) {
    if (switcherState.rows.includes(id)) throw new Error(`${name} 快速切换焦点不应包含 ${id}: ${JSON.stringify(switcherState)}`);
  }
  await shot(`muted-quick-switch-focus-${name}-switcher.png`);

  // 点击人工回复未读卡，应跳到对应人工轮次回复（而非最新自动报告）。
  const clicked = await evaluate(`(() => {
    const row = document.querySelector('[data-switcher-card-row="muted-human-unread"]');
    if (!row) return false;
    row.click();
    return true;
  })()`);
  if (!clicked) throw new Error(`${name} 未找到人工未读卡行`);
  await waitFor(`location.pathname.endsWith('/muted-human-unread')`);
  await waitFor(`!!document.querySelector('[data-event-id="evt-proof-human-reply"]')`);
  await sleep(1800);
  const located = await evaluate(`(() => {
    const el = document.querySelector('[data-event-id="evt-proof-human-reply"]');
    const rect = el.getBoundingClientRect();
    const auto = document.querySelector('[data-event-id="evt-proof-auto-new"]');
    return {
      path: location.pathname,
      text: el.innerText,
      visible: rect.top >= 0 && rect.bottom <= window.innerHeight,
      top: Math.round(rect.top),
      autoExists: !!auto,
      bodyHasAuto: document.body.innerText.includes('系统触发的后续新消息'),
    };
  })()`);
  if (!located.visible) throw new Error(`${name} 人工回复未滚动到可视区域: ${JSON.stringify(located)}`);
  if (!located.text.includes("磁盘还剩 18%")) throw new Error(`${name} 定位事件不是人工回复: ${JSON.stringify(located)}`);
  if (!located.autoExists) throw new Error(`${name} 后续自动消息不存在: ${JSON.stringify(located)}`);
  await shot(`muted-quick-switch-focus-${name}-located.png`);

  // 服务端标已读只应推进到人工回复序号 5，后续自动消息仍未读且仍存在。
  const detail = await evaluate(`fetch('/api/v1/cards/muted-human-unread').then((r) => r.json())`);
  const card = detail.card || detail;
  if (card.last_read_message_sequence !== 5) throw new Error(`${name} 已读游标应停在 5，实际 ${card.last_read_message_sequence}`);
  if (card.unread !== true) throw new Error(`${name} 后续自动消息应保持 unread=true: ${JSON.stringify(card)}`);
  if (card.unread_human_reply_event_id || card.unread_human_reply_sequence) {
    throw new Error(`${name} 人工回复读完后不应保留人工未读定位: ${JSON.stringify(card)}`);
  }
  if ((detail.timeline || []).length !== 8) throw new Error(`${name} 后续消息数量异常`);

  // 刷新当前会话页后仍应定位到同一条人工回复。
  await send("Page.reload", { ignoreCache: true }, sessionId);
  await waitFor('document.readyState === "complete"');
  await waitFor(`!!document.querySelector('[data-event-id="evt-proof-human-reply"]')`);
  await sleep(1800);
  const reloadLocated = await evaluate(`(() => {
    const el = document.querySelector('[data-event-id="evt-proof-human-reply"]');
    const rect = el.getBoundingClientRect();
    return { path: location.pathname, visible: rect.top >= 0 && rect.bottom <= window.innerHeight, text: el.innerText };
  })()`);
  if (!reloadLocated.visible || !reloadLocated.text.includes("磁盘还剩 18%")) {
    throw new Error(`${name} 刷新后未重新定位人工回复: ${JSON.stringify(reloadLocated)}`);
  }
  await shot(`muted-quick-switch-focus-${name}-reload-located.png`);

  // 刷新回首页：应从服务端状态得出人工回复已读，仅剩自动未读时不再占焦点。
  await navigateHome();
  const afterReadFocusText = await evaluate(FOCUS_TEXT);
  if (!mobile && afterReadFocusText.includes("免打扰 · 人工回复未读")) {
    throw new Error(`${name} 读完后人工回复卡仍占焦点: ${afterReadFocusText}`);
  }
  if (afterReadFocusText.includes("1 未读")) {
    throw new Error(`${name} 读完后未读统计未清除: ${afterReadFocusText}`);
  }
  if (!afterReadFocusText.includes("全部 (4)")) {
    throw new Error(`${name} 读完后焦点总数应为 4: ${afterReadFocusText}`);
  }
  if (afterReadFocusText.includes("免打扰 · 自动未读")) {
    throw new Error(`${name} 自动未读不应占焦点: ${afterReadFocusText}`);
  }
  await shot(`muted-quick-switch-focus-${name}-after-read.png`);

  const result = {
    name,
    viewport: { width, height, mobile },
    opened,
    initialFocusText,
    afterReadFocusText,
    switcherState,
    located,
    reloadLocated,
    cardAfterRead: {
      last_read_message_sequence: card.last_read_message_sequence,
      unread: card.unread,
      latest_message_sequence: card.latest_message_sequence,
      timelineCount: detail.timeline?.length,
    },
  };
  await send("Page.close", {}, sessionId).catch(() => {});
  mock.kill("SIGKILL");
  await sleep(300);
  return result;
}

try {
  const desktop = await runViewport("desktop", 1440, 1000, false);
  const narrow = await runViewport("narrow", 390, 844, true);
  console.log(JSON.stringify({ desktop, narrow }, null, 2));
} finally {
  ws.close();
  chrome.kill("SIGKILL");
}
