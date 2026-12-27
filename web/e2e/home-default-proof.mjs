// 首页默认落地的浏览器度量与截图，使用已缓存的 Chromium + 原生 CDP，不引入新依赖。
// 校验三件事：根路径直接进新建会话、概要保持显式入口且能返回、已有会话直达不被冲回首页。
// 用法：MOCK_PORT=4199 node e2e/mock-server.mjs &
//       BASE=http://127.0.0.1:4199 node e2e/home-default-proof.mjs
//       （Node 20 上运行需额外加 --experimental-websocket。）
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
mkdirSync(OUT, { recursive: true });
const USER_DIR = `/tmp/chr-home-proof-${Date.now()}`;

const chrome = spawn(
  CHROME,
  [
    "--headless=new",
    "--no-sandbox",
    "--disable-gpu",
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
const errors = [];
const requestedUrls = new Set();
ws.onmessage = (event) => {
  const msg = JSON.parse(event.data);
  if (msg.id && pending.has(msg.id)) {
    pending.get(msg.id)(msg);
    pending.delete(msg.id);
  }
  if (msg.method === "Network.requestWillBeSent") {
    requestedUrls.add(msg.params.request.url);
  }
  if (msg.method === "Runtime.exceptionThrown") {
    errors.push(
      msg.params.exceptionDetails.exception?.description ||
        msg.params.exceptionDetails.text,
    );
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
await send("Network.enable", {}, sessionId);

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
async function waitFor(expression, timeout = 20000) {
  const start = Date.now();
  while (Date.now() - start < timeout) {
    if (await evaluate(expression)) return true;
    await sleep(150);
  }
  throw new Error("timeout waiting: " + expression);
}
async function setViewport(width, height) {
  await send(
    "Emulation.setDeviceMetricsOverride",
    { width, height, deviceScaleFactor: 1, mobile: width < 768 },
    sessionId,
  );
}
async function open(path) {
  requestedUrls.clear();
  await send("Page.navigate", { url: BASE + path }, sessionId);
  await sleep(300);
  await waitFor('document.readyState === "complete"');
  await waitFor("!!document.querySelector('nav')");
  await sleep(500);
}
async function shot(name) {
  const { data } = await send(
    "Page.captureScreenshot",
    { format: "png", captureBeyondViewport: false },
    sessionId,
  );
  writeFileSync(`${OUT}/${name}`, Buffer.from(data, "base64"));
}
const HEADING = `Array.from(document.querySelectorAll('h1')).some((h) => h.textContent.includes('今天想推进什么'))`;
const STATE = `({
  pathname: location.pathname,
  search: location.search,
  heading: ${HEADING},
  overviewWorkbench: document.querySelectorAll('[data-testid="overview-workbench"]').length,
  composer: !!document.querySelector('textarea[aria-label="发送消息，开始讨论…"]'),
  docOverflow: document.documentElement.scrollWidth - window.innerWidth,
})`;

function expect(condition, message) {
  if (!condition) throw new Error("断言失败：" + message);
}

const result = {};

// 桌面：根路径默认落新建会话，且整个首屏过程不加载概要分包。
await setViewport(1280, 860);
await open("/");
await waitFor(HEADING);
const desktop = await evaluate(STATE);
expect(
  desktop.pathname === "/chat",
  `根路径应落到 /chat，实际 ${desktop.pathname}`,
);
expect(desktop.overviewWorkbench === 0, "根路径首屏不应渲染概要工作台");
expect(desktop.composer, "根路径应直接呈现新建会话输入框");
expect(
  [...requestedUrls].every((url) => !/OverviewPage-/.test(url)),
  `根路径首屏不应请求概要分包，实际请求 ${[...requestedUrls].join(", ")}`,
);
const landingLoadedOverview = [...requestedUrls].some((url) =>
  /OverviewPage-/.test(url),
);
await shot("home-default-desktop.png");

// 手动进入概要：显式入口仍可用，浏览器后退回到新建会话。
const enteredOverview = await evaluate(`(() => {
  const link = Array.from(document.querySelectorAll('aside a')).find(
    (a) => (a.getAttribute('aria-label') || '') === '工作台',
  );
  if (!link) return false;
  link.click();
  return true;
})()`);
expect(enteredOverview, "桌面侧栏应保留「工作台」概要入口");
await waitFor('location.pathname.startsWith("/overview")');
await waitFor('!!document.querySelector(`[data-testid="overview-workbench"]`)');
const overviewState = await evaluate(STATE);
await shot("home-default-overview-desktop.png");
await evaluate("history.back()");
await waitFor('location.pathname === "/chat"');
await waitFor(HEADING);
result.desktop = {
  landing: `${desktop.pathname}${desktop.search}`,
  overviewEntry: `${overviewState.pathname}${overviewState.search}`,
  backToHome: await evaluate("location.pathname"),
  landingLoadedOverview,
};

// 已有会话直达链接不被冲回首页。
await open("/chat/demo-project/discussion-1");
await waitFor('location.pathname === "/chat/demo-project/discussion-1"');
result.deepLink = await evaluate("location.pathname");

// 点 logo 回首页（原先会兜底回概要）现在落在新建会话。
const logoClicked = await evaluate(`(() => {
  const button = Array.from(document.querySelectorAll('aside button')).find(
    (b) => (b.getAttribute('aria-label') || '') === 'CycleDock',
  );
  if (!button) return false;
  button.click();
  return true;
})()`);
expect(logoClicked, "桌面侧栏应保留 logo 作为回首页入口");
await waitFor('location.pathname === "/chat"');
await waitFor(HEADING);
result.logoHome = await evaluate(STATE);

// 手机窄屏：同样的默认落地与概要入口。
await setViewport(390, 844);
await open("/");
await waitFor(HEADING);
const narrow = await evaluate(STATE);
expect(
  narrow.pathname === "/chat",
  `窄屏根路径应落到 /chat，实际 ${narrow.pathname}`,
);
expect(narrow.overviewWorkbench === 0, "窄屏根路径首屏不应渲染概要工作台");
expect(
  narrow.docOverflow <= 0,
  `窄屏首页不应横向溢出，实际 ${narrow.docOverflow}px`,
);
await shot("home-default-narrow.png");

const drawerOpened = await evaluate(`(() => {
  const button = Array.from(document.querySelectorAll('button')).find(
    (b) => (b.getAttribute('aria-label') || '') === '打开讨论列表',
  );
  if (!button) return false;
  button.click();
  return true;
})()`);
expect(drawerOpened, "窄屏首页应能打开讨论列表以进入其它分区");
await sleep(700);
const narrowOverviewEntry = await evaluate(`(() => {
  const nav = Array.from(document.querySelectorAll('nav[aria-label="工作区导航"]')).find(
    (n) => n.getBoundingClientRect().width > 0,
  );
  if (!nav) return false;
  const link = Array.from(nav.querySelectorAll('a')).find(
    (a) => (a.getAttribute('aria-label') || '') === '工作台',
  );
  if (!link) return false;
  link.click();
  return true;
})()`);
expect(narrowOverviewEntry, "窄屏底部导航应保留「工作台」概要入口");
await waitFor('location.pathname.startsWith("/overview")');
await waitFor('!!document.querySelector(`[data-testid="overview-workbench"]`)');
const narrowOverviewPath = await evaluate("location.pathname");
await shot("home-default-overview-narrow.png");
await evaluate("history.back()");
await waitFor('location.pathname === "/chat"');
result.narrow = {
  landing: `${narrow.pathname}${narrow.search}`,
  overviewEntry: narrowOverviewPath,
  docOverflow: narrow.docOverflow,
};

expect(errors.length === 0, `浏览器出现 JS 错误：${errors.join(" | ")}`);
console.log(JSON.stringify({ ok: true, ...result }, null, 2));

ws.close();
chrome.kill();
