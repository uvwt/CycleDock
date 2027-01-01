// 手动视觉/交互回归证据：验证免打扰卡在首页焦点、快速切换和人工回复定位中的表现。
// 用法：node e2e/quick-switch-focus-proof.mjs（需先 npm run build；脚本自行启动隔离 mock）。
import assert from "node:assert/strict";
import { once } from "node:events";
import { spawn } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { setTimeout as sleep } from "node:timers/promises";

const WEB = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const CHROME =
  process.env.CHROME ||
  `${process.env.HOME}/.cache/ms-playwright/chromium-1260/chrome-linux64/chrome`;
const OUT = resolve(WEB, process.env.PROOF_OUT || "browser-proof");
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

async function runEntry(name, width, height, mobile, tab, browserContextId) {
  const { targetId } = await send("Target.createTarget", { url: "about:blank", browserContextId });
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
  if (tab === "focus") await shot(`muted-quick-switch-focus-${name}-home.png`);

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
  const readDetail = `fetch('/api/v1/cards/muted-human-unread').then((r) => r.json())`;
  const initial = await evaluate(readDetail);
  assert.equal(initial.card.last_read_message_sequence, 2);
  assert.equal(initial.card.unread_human_reply_event_id, "evt-proof-human-reply");
  assert.equal(initial.card.unread_human_reply_sequence, 5);
  assert.equal(initial.card.latest_message_sequence, 8);
  assert.equal(initial.card.unread, true);
  const row = `document.querySelector('[data-switcher-card-row="muted-human-unread"]')`;
  await evaluate(`document.querySelector('[data-switcher-tab="${tab}"]').click()`);
  await waitFor(`!!document.querySelector('[data-switcher-tab="${tab}"][data-state="active"]')`);
  await waitFor(`!!${row}`);
  if (tab === "recent") await waitFor(`${row}?.innerText.includes('人工追问')`);
  if (tab === "focus") await shot(`muted-quick-switch-focus-${name}-switcher.png`);
  await evaluate(`${row}.click()`);
  await waitFor(`location.pathname.endsWith('/muted-human-unread')`);
  await waitFor(`!!document.querySelector('[data-event-id="evt-proof-auto-run"]')`);

  // 短会话中两条消息可能同时可见，必须断言滚动后实际高亮的 DOM 节点。
  async function checkLanding() {
    await waitFor(`!!document.querySelector('.quote-jump-highlight')`, 4000);
    await sleep(600);
    const target = await evaluate(`(() => {
      const el = document.querySelector('.quote-jump-highlight');
      const rect = el.getBoundingClientRect();
      return {
        id: el.dataset.eventId,
        text: el.innerText,
        visible: rect.top >= 0 && rect.bottom <= innerHeight && rect.height > 0 &&
          el.contains(document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2)),
      };
    })()`);
    const recent = tab === "recent";
    assert.equal(target.id, recent ? "evt-proof-human-request" : "evt-proof-human-reply", `${name} ${tab} 实际落点 ${target.id}`);
    assert.ok(target.text.includes(recent ? "人工追问" : "磁盘还剩 18%"));
    assert.ok(target.visible, `${name} ${tab} 落点不可见`);
    return target;
  }
  if (tab === "working") {
    await sleep(800);
    assert.equal(await evaluate(`!!history.state?.usr?.focusMessage || !!document.querySelector('.quote-jump-highlight')`), false);
    assert.equal((await evaluate(readDetail)).card.last_read_message_sequence, 8);
    return { tab, direct: true };
  }
  const located = await checkLanding();
  if (tab === "recent") {
    await shot(`muted-quick-switch-focus-${name}-recent.png`);
    assert.equal((await evaluate(readDetail)).card.last_read_message_sequence, 8);
    return { tab, located };
  }
  await shot(`muted-quick-switch-focus-${name}-located.png`);

  // 服务端标已读只应推进到人工回复序号 5，后续自动消息仍未读且仍存在。
  const detail = await evaluate(readDetail);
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
  const reloadLocated = await checkLanding();
  assert.equal((await evaluate(readDetail)).card.last_read_message_sequence, 5);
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

  await evaluate(`window.dispatchEvent(new CustomEvent('cycledock:open-quick-switcher'))`);
  await waitFor(`!!document.querySelector('[data-switcher-tab="focus"][data-state="active"]')`);
  await waitFor(`!!document.querySelector('[data-switcher-card-row="muted-human-running"]')`);
  assert.equal(await evaluate(`!!${row}`), false, "仅余自动未读时应退出快速切换焦点");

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
  return result;
}

async function runViewport(name, width, height, mobile) {
  const results = {};
  // 每次点击使用相同初始数据的新服务和新浏览器上下文，不继承上次的已读游标或缓存。
  for (const tab of ["recent", "focus", "working"]) {
    const { browserContextId } = await send("Target.createBrowserContext");
    const mock = await startMock();
    try {
      results[tab] = await runEntry(name, width, height, mobile, tab, browserContextId);
      console.error(name, tab, results[tab].located?.id ?? "direct");
    } finally {
      if (mock.exitCode === null && mock.signalCode === null) {
        mock.kill();
        await once(mock, "exit");
      }
      await send("Target.disposeBrowserContext", { browserContextId });
    }
  }
  return results;
}

try {
  const desktop = await runViewport("desktop", 1440, 1000, false);
  const narrow = await runViewport("narrow", 390, 844, true);
  console.log(JSON.stringify({ desktop, narrow }, null, 2));
} finally {
  ws.close();
  chrome.kill("SIGKILL");
}
