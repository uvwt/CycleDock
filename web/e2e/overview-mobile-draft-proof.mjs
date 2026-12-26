/*
手机工作台底部输入栏的草稿隔离验收（同版手机 390×844 + 桌面 1440×900 截图）。

对应 e2e/mock-server.mjs 的两个项目夹具（demo-project / demo-project-b），
覆盖主聊天审查提出的合入阻断项：概览页复用 DiscussionStartComposer 时缺 key={projectID}，
在 /overview/:projectID 之间原地切换、概览缓存命中不经过 loading 卸载时会互相覆盖草稿。

覆盖断言：
① 手机端底部输入栏仍在原位，点按即可输入（复用首页同一套输入组件）。
② 桌面端不再挂载这份隐藏输入栏（md:hidden 不再产生草稿写副作用），且不写草稿键。
③ A 输入草稿后切到 B：B 的输入框与草稿都是空的，A 的草稿不被覆盖、也不串到 B。
④ 切回 A：输入框恢复 A 自己的草稿。
⑤ 空草稿项目切走再切回仍为空，不会拿到别的项目内容。
⑥ 预置的待发送草稿（pendingCardID）跨项目切换不丢失，输入框保持只读。
⑦ 在输入区上滑沿用现有手势唤起快速切卡面板，且不改变草稿、不误发消息。

用法（需先 npm run build 并让 mock-server 服务 dist）：
  npm run build && node e2e/mock-server.mjs &
  node e2e/overview-mobile-draft-proof.mjs   # CHROME=、PROOF_BASE= 可覆盖
截图写入 web/browser-proof/。
*/
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { setTimeout as sleep } from "node:timers/promises";

const REPO_WEB = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const BASE = process.env.PROOF_BASE || "http://127.0.0.1:4188";
const OUT = join(REPO_WEB, "browser-proof");
const STORAGE_KEY = "cycledock.new-discussion.drafts.v2";
mkdirSync(OUT, { recursive: true });

function resolveChrome() {
  if (process.env.CHROME) return process.env.CHROME;
  const roots = [join(process.env.HOME || "", ".cache/ms-playwright"), "/ms-playwright"];
  for (const root of roots) {
    if (!existsSync(root)) continue;
    for (const dir of readdirSync(root).filter((d) => d.startsWith("chromium-")).sort().reverse()) {
      const bin = join(root, dir, "chrome-linux64/chrome");
      if (existsSync(bin)) return bin;
    }
  }
  throw new Error("找不到 Chromium，可用 CHROME=/path/to/chrome 指定");
}

const CHROME = resolveChrome();
const USER_DIR = "/tmp/chr-draft-proof-" + Date.now();
const chrome = spawn(
  CHROME,
  [
    "--headless=new",
    "--no-sandbox",
    "--disable-gpu",
    "--hide-scrollbars",
    "--remote-debugging-port=9336",
    `--user-data-dir=${USER_DIR}`,
    "about:blank",
  ],
  { stdio: "ignore" },
);

let version;
for (let i = 0; i < 80; i++) {
  try {
    version = await (await fetch("http://127.0.0.1:9336/json/version")).json();
    break;
  } catch {
    await sleep(200);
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
const sentMessageRequests = [];
ws.onmessage = (ev) => {
  const msg = JSON.parse(ev.data);
  if (msg.method === "Network.requestWillBeSent") {
    const url = msg.params?.request?.url || "";
    if (msg.params?.request?.method === "POST" && /\/messages$/.test(url)) {
      sentMessageRequests.push(url);
    }
  }
  if (msg.id && pending.has(msg.id)) {
    pending.get(msg.id)(msg);
    pending.delete(msg.id);
  }
};
const send = (method, params = {}, sessionId) =>
  new Promise((resolve, reject) => {
    const id = ++seq;
    pending.set(id, (m) =>
      m.error ? reject(new Error(`${method}: ${JSON.stringify(m.error)}`)) : resolve(m.result),
    );
    ws.send(JSON.stringify({ id, method, params, sessionId }));
  });

const { targetId } = await send("Target.createTarget", { url: "about:blank" });
const { sessionId } = await send("Target.attachToTarget", { targetId, flatten: true });
await send("Page.enable", {}, sessionId);
await send("Runtime.enable", {}, sessionId);
await send("Network.enable", {}, sessionId);

async function evaluate(expression) {
  const r = await send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, sessionId);
  if (r.exceptionDetails) {
    throw new Error("eval: " + (r.exceptionDetails.exception?.description || r.exceptionDetails.text));
  }
  return r.result.value;
}

async function waitFor(expr, timeout = 15000) {
  const start = Date.now();
  while (Date.now() - start < timeout) {
    if (await evaluate(expr)) return true;
    await sleep(150);
  }
  throw new Error("timeout waiting: " + expr);
}

async function setViewport(width, height) {
  await send(
    "Emulation.setDeviceMetricsOverride",
    { width, height, deviceScaleFactor: 1, mobile: width < 500 },
    sessionId,
  );
}

async function clickAt(expr) {
  const pt = await evaluate(
    `(() => { const el = ${expr}; if (!el) return null; const r = el.getBoundingClientRect(); if (r.height <= 0) return null; return { x: r.x + r.width / 2, y: r.y + r.height / 2 }; })()`,
  );
  if (!pt) throw new Error("element not clickable: " + expr);
  for (const type of ["mousePressed", "mouseReleased"]) {
    await send(
      "Input.dispatchMouseEvent",
      { type, x: pt.x, y: pt.y, button: "left", buttons: type === "mousePressed" ? 1 : 0, clickCount: 1 },
      sessionId,
    );
    await sleep(60);
  }
}

async function open(path) {
  await send("Page.navigate", { url: BASE + path }, sessionId);
  await sleep(250);
  await waitFor(`document.readyState === "complete"`);
  await waitFor(`!!document.querySelector('[data-testid="overview-workbench"]')`);
  await sleep(400);
  await evaluate(`(() => {
    const btn = Array.from(document.querySelectorAll("button")).find((b) => (b.textContent || "").trim() === "暂不开启");
    if (btn) btn.click();
  })()`);
  await sleep(150);
}

async function shot(name) {
  const { data } = await send("Page.captureScreenshot", { format: "png", captureBeyondViewport: false }, sessionId);
  writeFileSync(`${OUT}/${name}`, Buffer.from(data, "base64"));
}

async function swipeUp({ x, y }) {
  await send("Emulation.setTouchEmulationEnabled", { enabled: true, maxTouchPoints: 5 }, sessionId);
  await send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y }] }, sessionId);
  for (let step = 1; step <= 6; step++) {
    await send(
      "Input.dispatchTouchEvent",
      { type: "touchMove", touchPoints: [{ x, y: y - step * 8 }] },
      sessionId,
    );
    await sleep(20);
  }
  await send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] }, sessionId);
}

const results = [];
const assert = (cond, label) => {
  results.push({ ok: !!cond, label });
  if (!cond) console.log("FAIL " + label);
  else console.log("PASS " + label);
};

const composerValue = `(document.querySelector('[data-testid="overview-mobile-composer"] textarea')?.value ?? "NO_COMPOSER")`;
const draftsRaw = `(localStorage.getItem(${JSON.stringify(STORAGE_KEY)}) || "{}")`;
const drafts = `JSON.parse(${draftsRaw})`;

async function openDrawer() {
  if (await evaluate(`!!document.querySelector('[role="dialog"]')`)) return;
  await clickAt(
    `Array.from(document.querySelectorAll('button')).find((b) => (b.getAttribute('aria-label') || '') === '打开侧栏')`,
  );
  await waitFor(`!!document.querySelector('[role="dialog"]')`);
  await sleep(600);
}

async function switchTo(toName) {
  await openDrawer();
  await clickAt(`Array.from(document.querySelectorAll('[role="dialog"] button[aria-haspopup="menu"]'))[0]`);
  await waitFor(`!!document.querySelector('[role="menu"]')`);
  await clickAt(
    `Array.from(document.querySelectorAll('[role="menuitem"]')).find((el) => (el.textContent || '').trim() === '${toName}')`,
  );
  await sleep(900);
  await send("Input.dispatchKeyEvent", { type: "keyDown", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 }, sessionId);
  await send("Input.dispatchKeyEvent", { type: "keyUp", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 }, sessionId);
  await sleep(400);
}

async function typeIntoComposer(text) {
  await clickAt(`document.querySelector('[data-testid="overview-mobile-composer"] textarea')`);
  await evaluate(`document.querySelector('[data-testid="overview-mobile-composer"] textarea').focus()`);
  await sleep(120);
  await evaluate(
    `document.execCommand('insertText', false, ${JSON.stringify(text)})`,
  );
  await sleep(300);
}

// ① 桌面：隐藏输入栏根本不挂载，也不产生草稿写副作用
await setViewport(1440, 900);
await open("/overview/demo-project");
await evaluate(`localStorage.removeItem(${JSON.stringify(STORAGE_KEY)})`);
await sleep(200);
await open("/overview/demo-project");
const desktopComposer = await evaluate(
  `JSON.stringify({ dock: !!document.querySelector('[data-testid="overview-mobile-composer"]'), drafts: ${draftsRaw} })`,
);
const desktop = JSON.parse(desktopComposer);
assert(!desktop.dock, "桌面端不再挂载手机输入栏（隐藏组件不产生草稿副作用）");
assert(desktop.drafts === "{}", "桌面端不写草稿键: " + desktop.drafts);
await shot("overview-draft-desktop-1440.png");

// ② 手机：输入栏仍在原位，点按可输入
await setViewport(390, 844);
await open("/overview/demo-project");
await evaluate(`localStorage.removeItem(${JSON.stringify(STORAGE_KEY)})`);
await open("/overview/demo-project");
const dock = JSON.parse(
  await evaluate(`(() => {
    const el = document.querySelector('[data-testid="overview-mobile-composer"]');
    const ta = el?.querySelector("textarea");
    const r = el?.getBoundingClientRect();
    return JSON.stringify({ found: !!el, textarea: !!ta, placeholder: ta?.placeholder || "", height: r?.height || 0, fromBottom: r ? Math.round(window.innerHeight - r.bottom) : -1 });
  })()`),
);
assert(dock.found && dock.textarea, "手机端底部输入栏挂载且可输入");
assert(dock.height > 0, "手机端输入栏可见高度 > 0");
await shot("overview-draft-mobile-390.png");

// 预热两个项目的概览缓存，让后续切换命中缓存、不经过 loading 卸载
await switchTo("产品发布");
await waitFor(`location.pathname.endsWith('demo-project-b')`);
await sleep(800);
await switchTo("NexusDock 运维");
await waitFor(`location.pathname.endsWith('demo-project')`);
await sleep(800);

// ③ 在 A 输入草稿后切到 B（B 原本没有草稿）
await typeIntoComposer("A项目草稿-unique-777");
const afterTypingA = await evaluate(`JSON.stringify({ value: ${composerValue}, drafts: ${drafts} })`);
assert(JSON.parse(afterTypingA).value === "A项目草稿-unique-777", "A 项目输入框写入本地草稿");
assert(JSON.parse(afterTypingA).drafts["demo-project"]?.content === "A项目草稿-unique-777", "A 草稿只落在 demo-project 键");
await shot("overview-draft-mobile-390-typing-a.png");

await switchTo("产品发布");
await sleep(1000);
const atB = JSON.parse(
  await evaluate(`JSON.stringify({ url: location.pathname, value: ${composerValue}, drafts: ${drafts} })`),
);
assert(atB.url.endsWith("demo-project-b"), "已原地导航到 B 项目工作台");
assert(atB.value === "", "切到 B 后输入框为空，不带 A 的正文: " + atB.value);
assert(!atB.drafts["demo-project-b"], "B 的草稿槽没有被 A 的内容写入: " + JSON.stringify(atB.drafts["demo-project-b"]));
assert(atB.drafts["demo-project"]?.content === "A项目草稿-unique-777", "A 的草稿在切走后仍然保留");

// ④ 切回 A：恢复 A 自己的草稿
await switchTo("NexusDock 运维");
await sleep(1000);
const backToA = JSON.parse(await evaluate(`JSON.stringify({ url: location.pathname, value: ${composerValue} })`));
assert(backToA.url.endsWith("demo-project"), "切回 A 项目工作台");
assert(backToA.value === "A项目草稿-unique-777", "切回 A 恢复自己的草稿: " + backToA.value);
await shot("overview-draft-mobile-390-back-to-a.png");

// ⑤ 空草稿项目切走再切回仍为空
await switchTo("产品发布");
await sleep(1000);
await switchTo("NexusDock 运维");
await sleep(1000);
await switchTo("产品发布");
await sleep(1000);
const emptyB = JSON.parse(await evaluate(`JSON.stringify({ value: ${composerValue}, drafts: ${drafts} })`));
assert(emptyB.value === "", "空草稿项目来回切换后仍为空: " + emptyB.value);
assert(!emptyB.drafts["demo-project-b"], "空草稿项目不产生草稿条目");

// ⑥ 上滑沿用现有手势唤起快速切卡面板，且不改草稿、不误发
await typeIntoComposer("上滑手势检查-888");
const beforeSwipe = JSON.parse(await evaluate(`JSON.stringify({ value: ${composerValue}, drafts: ${draftsRaw} })`));
const dockRect = await evaluate(`(() => {
  const form = document.querySelector('[data-testid="overview-mobile-composer"] form');
  if (!form) return null;
  const r = form.getBoundingClientRect();
  return { x: Math.round(r.x + r.width / 2), y: Math.round(r.y + 24) };
})()`);
await swipeUp(dockRect);
await sleep(700);
const panelOpen = await evaluate(
  `Array.from(document.querySelectorAll('[role="dialog"], [data-state="open"]')).some((el) => el.getBoundingClientRect().height > 200 && el.textContent.includes("快速切换"))`,
);
assert(panelOpen, "输入区上滑唤起现有快速切卡面板（无新增按钮）");
const afterSwipe = JSON.parse(await evaluate(`JSON.stringify({ value: ${composerValue}, drafts: ${draftsRaw} })`));
assert(afterSwipe.value === beforeSwipe.value, "上滑切卡不改动草稿正文");
assert(afterSwipe.drafts === beforeSwipe.drafts, "上滑切卡不改动已存草稿");
assert(sentMessageRequests.length === 0, "上滑切卡没有触发任何消息发送请求: " + JSON.stringify(sentMessageRequests));
await shot("overview-draft-mobile-390-swipe-switcher.png");
// 关闭面板，避免影响后续交互
await evaluate(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
await send("Input.dispatchKeyEvent", { type: "keyDown", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 }, sessionId);
await send("Input.dispatchKeyEvent", { type: "keyUp", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 }, sessionId);
await sleep(400);

// ⑦ 待发送草稿跨项目切换不丢失，且输入框保持只读
await evaluate(`localStorage.setItem(${JSON.stringify(STORAGE_KEY)}, JSON.stringify({
  "demo-project-b": { content: "待发送正文-999", pendingCardID: "card-pending-1", idempotencyKey: "idem-1" },
}))`);
await send("Page.navigate", { url: BASE + "/overview/demo-project-b" }, sessionId);
await sleep(250);
await waitFor(`!!document.querySelector('[data-testid="overview-workbench"]')`);
await sleep(600);
const pendingState = JSON.parse(
  await evaluate(`(() => {
    const ta = document.querySelector('[data-testid="overview-mobile-composer"] textarea');
    const drafts = ${drafts};
    return JSON.stringify({ value: ta?.value || "", readOnly: !!ta?.readOnly, drafts });
  })()`),
);
assert(pendingState.value === "待发送正文-999", "待发送草稿在 B 打开时回填: " + pendingState.value);
assert(pendingState.readOnly, "待发送状态下输入框只读，避免二次发送");
assert(pendingState.drafts["demo-project-b"]?.pendingCardID === "card-pending-1", "待发送 Card 绑定关系保留");
await shot("overview-draft-mobile-390-pending.png");

const failed = results.filter((r) => !r.ok);
console.log(`\n${results.length - failed.length}/${results.length} 断言通过`);
ws.close();
chrome.kill("SIGKILL");
if (failed.length > 0) process.exitCode = 1;
