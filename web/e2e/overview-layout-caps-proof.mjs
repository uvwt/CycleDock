/*
 * 放宽布局上限后的版式取证：主区 12 块 / 右栏 2 块，桌面与窄屏同版截图。
 * 数据来自 e2e/mock-server.mjs 的「wide」夹具（合成的，不是真实上游数据）。

用法：
  node e2e/mock-server.mjs &        # 默认 http://127.0.0.1:4188
  node e2e/overview-layout-caps-proof.mjs
截图写入 web/browser-proof/，同时打印一份可核实的版式快照。

判定口径：
  - 主区块数必须是 12（放宽后的上限），右栏 2 块；
  - 桌面不得出现横向溢出（scrollWidth 超出 clientWidth），窄屏同理；
  - 桌面按两列成行，窄屏退化为单列（不靠挤压隐藏内容）。
*/
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { tmpdir } from "node:os";
import { setTimeout as sleep } from "node:timers/promises";

const REPO_WEB = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const BASE = process.env.PROOF_BASE || "http://127.0.0.1:4188";
const OUT = join(REPO_WEB, "browser-proof");
mkdirSync(OUT, { recursive: true });

// 浏览器解析顺序：显式 CHROME → 常见 Chrome/Chromium → Windows 上的 Edge。
// 本机没有 playwright 缓存时也能跑，避免为了截图去装额外依赖。
function resolveChrome() {
  const candidates = [
    process.env.CHROME,
    "C:/Program Files/Google/Chrome/Application/chrome.exe",
    "C:/Program Files (x86)/Google/Chrome/Application/chrome.exe",
    "C:/Program Files/Microsoft/Edge/Application/msedge.exe",
    "C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe",
    "/usr/bin/chromium",
    "/usr/bin/google-chrome",
  ].filter(Boolean);
  for (const candidate of candidates) {
    if (existsSync(candidate)) return candidate;
  }
  throw new Error("找不到 Chromium/Edge，可用 CHROME=/path/to/browser 指定");
}
const CHROME = resolveChrome();
const USER_DIR = join(tmpdir(), "chr-overview-caps-" + Date.now());
// 用独立空闲端口：本机 9333 被日常浏览器占用，连上去会导航用户的真实标签页。
const CDP_PORT = process.env.PROOF_CDP_PORT || "9418";

const chrome = spawn(
  CHROME,
  [
    "--headless=new", "--no-sandbox", "--disable-gpu", "--hide-scrollbars",
    `--remote-debugging-port=${CDP_PORT}`, `--user-data-dir=${USER_DIR}`, "about:blank",
  ],
  { stdio: "ignore" },
);

let version;
for (let i = 0; i < 60; i++) {
  try {
    version = await (await fetch(`http://127.0.0.1:${CDP_PORT}/json/version`)).json();
    break;
  } catch {
    await sleep(250);
  }
}
if (!version) throw new Error("chrome not ready");
const ws = new WebSocket(version.webSocketDebuggerUrl);
await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });
let seq = 0;
const pending = new Map();
ws.onmessage = (ev) => {
  const msg = JSON.parse(ev.data);
  if (msg.id && pending.has(msg.id)) { pending.get(msg.id)(msg); pending.delete(msg.id); }
};
const send = (method, params = {}, sessionId) => new Promise((resolve, reject) => {
  const id = ++seq;
  pending.set(id, (m) => (m.error ? reject(new Error(`${method}: ${JSON.stringify(m.error)}`)) : resolve(m.result)));
  ws.send(JSON.stringify({ id, method, params, sessionId }));
});

// 有些 Edge/Chromium 构建不支持浏览器级的 Target.createTarget；直接复用启动参数里
// 那个 about:blank 页面目标即可（语义等价，且不依赖该命令）。
const pages = await (await fetch(`http://127.0.0.1:${CDP_PORT}/json/list`)).json();
const page = pages.find((t) => t.type === "page" && t.webSocketDebuggerUrl);
if (!page) throw new Error("找不到可用的 page target");
const { sessionId } = await send("Target.attachToTarget", { targetId: page.id, flatten: true });
await send("Page.enable", {}, sessionId);
await send("Runtime.enable", {}, sessionId);

async function evaluate(expression) {
  const r = await send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, sessionId);
  if (r.exceptionDetails) throw new Error("eval: " + JSON.stringify(r.exceptionDetails.exception?.description || r.exceptionDetails.text));
  return r.result.value;
}
async function waitFor(expr, timeout = 15000) {
  const start = Date.now();
  while (Date.now() - start < timeout) {
    if (await evaluate(expr)) return true;
    await sleep(120);
  }
  throw new Error("timeout waiting: " + expr);
}
async function setViewport(width, height) {
  await send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: width < 500 }, sessionId);
}
async function setMode(mode) {
  const r = await fetch(`${BASE}/api/v1/__fixture/overview-mode`, {
    method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ mode }),
  });
  if (!r.ok) throw new Error("fixture mode failed " + r.status);
}
async function open(path) {
  await send("Page.navigate", { url: BASE + path }, sessionId);
  await sleep(250);
  await waitFor(`document.readyState === "complete"`);
  await waitFor(`!!document.querySelector('[data-testid="overview-workbench"]')`);
  try {
    await waitFor(`document.querySelectorAll('[data-testid="overview-section"]').length >= 10`);
  } catch (err) {
    // 断言失败时把现场打出来：页面路径、状态、区块数、可见文本，避免只看到一句 timeout。
    const diag = await evaluate(`(() => {
      const wb = document.querySelector('[data-testid="overview-workbench"]');
      return JSON.stringify({
        path: location.pathname,
        state: wb ? wb.dataset.state : null,
        layoutSource: wb ? wb.dataset.layoutSource : null,
        sections: document.querySelectorAll('[data-testid="overview-section"]').length,
        list: !!document.querySelector('[data-testid="overview-list"]'),
        text: (document.body.innerText || "").replace(/\\s+/g, " ").slice(0, 300),
      });
    })()`);
    console.error("open diagnostics:", diag);
    throw err;
  }
  await sleep(350);
  await dismissPrompt();
}
async function dismissPrompt() {
  await evaluate(`(() => {
    const btn = Array.from(document.querySelectorAll('button')).find((b) => (b.textContent || "").trim() === "暂不开启");
    if (btn) btn.click();
  })()`);
  await sleep(150);
}
async function shot(name) {
  const { data } = await send("Page.captureScreenshot", { format: "png", captureBeyondViewport: false }, sessionId);
  writeFileSync(`${OUT}/${name}`, Buffer.from(data, "base64"));
  return name;
}

const snapshot = `(() => {
  const list = document.querySelector('[data-testid="overview-list"]');
  const inList = (s) => Array.from((list || document).querySelectorAll(s));
  const aside = document.querySelector('[data-testid="overview-aside"]');
  const sections = inList('[data-testid="overview-section"]');
  // 两列成行是 md 以上才生效的 CSS 栅格：元素一直在 DOM 里，必须看计算样式才知道真的并排了。
  const row = inList('[data-testid="overview-row-two-column"]')[0];
  const rowTracks = row ? getComputedStyle(row).gridTemplateColumns.split(" ").filter(Boolean).length : 0;
  return {
    sections: sections.length,
    components: sections.map((el) => el.dataset.component),
    asideSections: aside ? aside.querySelectorAll('[data-testid="overview-section"]').length : 0,
    twoColumnRows: inList('[data-testid="overview-row-two-column"]').length,
    rowTracks,
    overflowX: document.documentElement.scrollWidth - document.documentElement.clientWidth,
    listScrollable: list ? list.scrollHeight > list.clientHeight : null,
    viewport: { w: document.documentElement.clientWidth, h: document.documentElement.clientHeight },
  };
})()`;

function assertShape(label, snap) {
  // 报错要带整份快照：只报一个数字看不出是哪几块没渲染。
  const detail = JSON.stringify(snap);
  if (snap.sections !== 12) throw new Error(`${label}: 主区块数 ${snap.sections} != 12 | ${detail}`);
  if (snap.asideSections !== 2) throw new Error(`${label}: 右栏块数 ${snap.asideSections} != 2 | ${detail}`);
  // 放宽后的组件重复上限是 attention_list 4 块，夹具正好用满，必须四块都真的渲染出来。
  const attention = snap.components.filter((c) => c === "attention_list").length;
  if (attention !== 4) throw new Error(`${label}: attention_list 块数 ${attention} != 4 | ${detail}`);
  if (snap.overflowX > 0) throw new Error(`${label}: 横向溢出 ${snap.overflowX}px | ${detail}`);
}

await setMode("wide");

const results = [];
await setViewport(1280, 860);
await open("/overview/demo-project");
const desktop = await evaluate(snapshot);
assertShape("desktop", desktop);
if (desktop.twoColumnRows < 1 || desktop.rowTracks !== 2) {
  throw new Error(`desktop: 半宽块应并排成两列 | ${JSON.stringify(desktop)}`);
}
results.push({ viewport: "desktop 1280x860", shot: await shot("overview-layout-caps-desktop.png"), snap: desktop });

await setViewport(390, 844);
await open("/overview/demo-project");
const narrow = await evaluate(snapshot);
assertShape("narrow", narrow);
// 窄屏同一份布局必须降为单列：行容器存在，但栅格只有 1 列。
if (narrow.twoColumnRows > 0 && narrow.rowTracks !== 1) {
  throw new Error(`narrow: 半宽块应降为单列 | ${JSON.stringify(narrow)}`);
}
results.push({ viewport: "narrow 390x844", shot: await shot("overview-layout-caps-narrow.png"), snap: narrow });

console.log(JSON.stringify({ fixture_mode: "wide", results }, null, 2));
// 收尾：不留 headless 浏览器和悬空句柄，避免命令一直挂住。
ws.close();
chrome.kill();
process.exit(0);
