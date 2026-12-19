// 回归证据脚本（手动跑，不进 CI 清单）：手机端详情抽屉里反复触发父级重渲染，
// 断言「已派生卡片」区块始终只有一份，并截图留证。
// 用法：MOCK_PORT=4199 node e2e/mock-server.mjs &
//       BASE=http://127.0.0.1:4199 node e2e/mobile-sheet-derived-cards-proof.mjs
// 截图写入 web/browser-proof/。
import { spawn } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { setTimeout as sleep } from "node:timers/promises";

const WEB = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const CHROME =
  process.env.CHROME ||
  `${process.env.HOME}/.cache/ms-playwright/chromium-1260/chrome-linux64/chrome`;
const BASE = process.env.BASE || "http://127.0.0.1:4188";
const OUT = resolve(WEB, "browser-proof");
const DEBUG_PORT = Number(process.env.CDP_PORT || 9336);
const CARD = process.env.CARD || "discussion-1";
const TOGGLES = Number(process.env.TOGGLES || 4);
mkdirSync(OUT, { recursive: true });
const USER_DIR = `${process.env.HOME}/tmp/chr-derived-proof-${Date.now()}`;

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
for (let i = 0; i < 80; i++) {
  try {
    version = await (
      await fetch(`http://127.0.0.1:${DEBUG_PORT}/json/version`)
    ).json();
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
      m.error
        ? reject(new Error(`${method}: ${JSON.stringify(m.error)}`))
        : resolveCall(m.result),
    );
    ws.send(JSON.stringify({ id, method, params, sessionId }));
  });

const { targetId } = await send("Target.createTarget", { url: "about:blank" });
const { sessionId } = await send("Target.attachToTarget", {
  targetId,
  flatten: true,
});
await send("Page.enable", {}, sessionId);
await send("Runtime.enable", {}, sessionId);
await send(
  "Emulation.setDeviceMetricsOverride",
  { width: 390, height: 844, deviceScaleFactor: 2, mobile: true },
  sessionId,
);

async function evaluate(expression) {
  const r = await send(
    "Runtime.evaluate",
    { expression, returnByValue: true, awaitPromise: true },
    sessionId,
  );
  if (r.exceptionDetails)
    throw new Error(
      "eval: " +
        JSON.stringify(
          r.exceptionDetails.exception?.description || r.exceptionDetails.text,
        ),
    );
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
async function shot(name) {
  const { data } = await send(
    "Page.captureScreenshot",
    { format: "png", captureBeyondViewport: false },
    sessionId,
  );
  writeFileSync(`${OUT}/${name}`, Buffer.from(data, "base64"));
}

// 只数最内层的「已派生卡片」标题 span，避免把包裹 span 也计入。
const MEASURE = `(() => {
  const sheet = document.querySelector('[data-slot="sheet-content"]');
  if (!sheet) return null;
  const titles = [...sheet.querySelectorAll('span')].filter(
    (s) => (s.textContent || '').trim() === '已派生卡片',
  );
  const inner = titles.filter(
    (s) => ![...s.children].some((c) => (c.textContent || '').trim() === '已派生卡片'),
  );
  return {
    sheetCount: document.querySelectorAll('[data-slot="sheet-content"]').length,
    derivedBlocks: inner.length,
  };
})()`;

await send("Page.navigate", { url: `${BASE}/chat/demo-project/${CARD}` }, sessionId);
await waitFor('document.readyState === "complete"');
await waitFor("!!document.querySelector('nav')");
await sleep(1000);
const opened = await evaluate(`(() => {
  const btn = [...document.querySelectorAll('[data-testid="card-header-title-button"]')].find(
    (b) => b.offsetWidth > 0,
  );
  if (!btn) return false;
  btn.click();
  return true;
})()`);
if (!opened) throw new Error("detail drawer trigger not found");
await sleep(1000);
await waitFor('!!document.querySelector(\'[data-slot="sheet-content"]\')');

const samples = [];
samples.push({ step: "open", ...(await evaluate(MEASURE)) });
await shot("derived-dedupe-open.png");

// 反复切「推送通知」开关：每次都触发 mutation + query invalidate → 父级重渲染，
// 正是曾经把条件区块旧 DOM 残留下来、越叠越多的触发条件。
for (let i = 1; i <= TOGGLES; i += 1) {
  const clicked = await evaluate(`(() => {
    const sheet = document.querySelector('[data-slot="sheet-content"]');
    const toggle = sheet && sheet.querySelector('button[role="switch"]');
    if (!toggle) return false;
    toggle.click();
    return true;
  })()`);
  if (!clicked) throw new Error("notification toggle not found");
  await sleep(700);
  samples.push({ step: `toggle-${i}`, ...(await evaluate(MEASURE)) });
}
await shot("derived-dedupe-after-toggles.png");

const duplicated = samples.filter(
  (s) => s.sheetCount !== 1 || s.derivedBlocks !== 1,
);
console.log(JSON.stringify({ samples, duplicated: duplicated.length }, null, 1));
ws.close();
chrome.kill("SIGKILL");
if (duplicated.length > 0) {
  throw new Error(
    `「已派生卡片」区块出现重复：${JSON.stringify(duplicated)}`,
  );
}
