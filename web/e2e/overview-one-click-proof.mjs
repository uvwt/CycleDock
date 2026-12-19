/*
工作台「一次点击直达卡片」的浏览器校验与同版截图，对应 e2e/mock-server.mjs 夹具（不是真实上游数据）。

覆盖：工作台已无中间详情侧栏/窄屏预览层；有卡片目标的整条事项单击、轻触、键盘回车一次直达对应卡片；
返回工作台正常且筛选/搜索保留；独立的「回到原消息」键不冒泡进整行导航；无卡片目标的事点了不乱跳；
不同布局与筛选/搜索结果一致；刷新按钮功能不回退。零依赖：直接驱动本机 Chromium（CDP）。

用法：
  node e2e/mock-server.mjs &                     # 默认 http://127.0.0.1:4188
  node e2e/overview-one-click-proof.mjs          # CHROME=/path/to/chrome、PROOF_BASE 可覆盖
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
const USER_DIR = "/tmp/chr-overview-one-click-proof-" + Date.now();

const chrome = spawn(CHROME, [
  "--headless=new", "--no-sandbox", "--disable-gpu", "--hide-scrollbars",
  "--remote-debugging-port=9335", `--user-data-dir=${USER_DIR}`, "about:blank",
], { stdio: "ignore" });

let version;
for (let i = 0; i < 60; i++) {
  try { version = await (await fetch("http://127.0.0.1:9335/json/version")).json(); break; } catch { await sleep(250); }
}
if (!version) throw new Error("chrome not ready");
const WebSocketImpl = typeof WebSocket !== "undefined" ? WebSocket : (await import("ws")).WebSocket;
const ws = new WebSocketImpl(version.webSocketDebuggerUrl);
await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });
let seq = 0;
const pending = new Map();
ws.onmessage = (ev) => {
  const msg = JSON.parse(ev.data);
  if (msg.id && pending.has(msg.id)) { pending.get(msg.id)(msg); pending.delete(msg.id); }
};
const send = (method, params = {}, sessionId) => new Promise((resolve_, reject) => {
  const id = ++seq;
  pending.set(id, (m) => (m.error ? reject(new Error(`${method}: ${JSON.stringify(m.error)}`)) : resolve_(m.result)));
  ws.send(JSON.stringify({ id, method, params, sessionId }));
});

const { targetId } = await send("Target.createTarget", { url: "about:blank" });
const { sessionId } = await send("Target.attachToTarget", { targetId, flatten: true });
await send("Page.enable", {}, sessionId);
await send("Runtime.enable", {}, sessionId);

async function evaluate(expression) {
  const r = await send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, sessionId);
  if (r.exceptionDetails) throw new Error("eval: " + JSON.stringify(r.exceptionDetails.exception?.description || r.exceptionDetails.text));
  return r.result.value;
}
async function waitFor(expr, timeout = 12000) {
  const start = Date.now();
  while (Date.now() - start < timeout) {
    // 导航瞬间求值会拿到 "Inspected target navigated or closed"，当作本轮未满足继续等。
    try {
      if (await evaluate(expr)) return true;
    } catch {
      /* navigating */
    }
    await sleep(120);
  }
  throw new Error("timeout waiting: " + expr);
}
async function setViewport(width, height) {
  await send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: width < 500 }, sessionId);
}
async function fixtureMode(mode) {
  const r = await fetch(`${BASE}/api/v1/__fixture/overview-mode`, {
    method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify({ mode }),
  });
  if (!r.ok) throw new Error("fixture mode failed " + r.status);
}
async function fixtureRefresh(payload) {
  const r = await fetch(`${BASE}/api/v1/__fixture/overview-refresh`, {
    method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(payload),
  });
  if (!r.ok) throw new Error("fixture refresh failed " + r.status);
  return r.json();
}
async function refreshState() {
  const r = await fetch(`${BASE}/api/v1/__fixture/overview-refresh`);
  if (!r.ok) throw new Error("fixture refresh state failed " + r.status);
  return r.json();
}
async function open(path) {
  await send("Page.navigate", { url: BASE + path }, sessionId);
  await sleep(250);
  await waitFor(`document.readyState === "complete"`);
  await waitFor(`!!document.querySelector('[data-testid="overview-workbench"]')`);
  await sleep(350);
  await dismissPrompt();
}
async function reload() {
  await send("Page.reload", {}, sessionId);
  await sleep(250);
  await waitFor(`document.readyState === "complete"`);
  await waitFor(`!!document.querySelector('[data-testid="overview-workbench"]')`);
  await sleep(350);
}
async function goBack() {
  await evaluate("history.back()");
  await sleep(300);
  await waitFor(`document.readyState === "complete"`);
  await waitFor(`!!document.querySelector('[data-testid="overview-workbench"]')`, 15000);
  await sleep(350);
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

const currentPath = () => evaluate("location.pathname + location.search");
const clickKey = (key) =>
  evaluate(`(() => {
    const el = document.querySelector('[data-testid="overview-entry"][data-key="${key}"]');
    if (!el) return false;
    el.click();
    return true;
  })()`);
const clickMessageAnchor = (key) =>
  evaluate(`(() => {
    const el = document.querySelector('[data-testid="overview-entry-message"][data-key="${key}"]');
    if (!el) return false;
    el.click();
    return true;
  })()`);
const entryCount = `document.querySelectorAll('[data-testid="overview-entry"]').length`;
const previewLayers = `document.querySelectorAll('[data-testid="overview-preview"], [data-testid="overview-preview-panel"], [data-testid="overview-preview-sheet"]').length`;
const asideVisible = `!!document.querySelector('[data-testid="overview-aside"]')`;
const scrollWidth = `document.documentElement.scrollWidth`;
const busyVisible = `!!document.querySelector('[data-testid="overview-refreshing"]')`;

const results = [];
function check(label, ok, detail = "") {
  results.push({ label, ok, detail });
  console.log(`${ok ? "ok" : "FAIL"}  ${label}${detail ? " :: " + detail : ""}`);
}

// ---------- 桌面 1280×860 ----------
await setViewport(1280, 860);
await fixtureMode("mixed");
await open("/overview/demo-project");

check("工作台已没有中间详情层", (await evaluate(previewLayers)) === 0);
check("全部事项都能直接打开卡片", (await evaluate(entryCount)) === 7 &&
  (await evaluate(`document.querySelectorAll('[data-testid="overview-entry"][data-openable="true"]').length`)) === 7);
await shot("overview-one-click-desktop-workbench.png");

check("整行单击一次直达卡片", await clickKey("ongoing_alert:critical:ongoing-1"));
await sleep(500);
let path = await currentPath();
check("落到正确卡片：巡检 ongoing-1", path.startsWith("/plans/demo-project/ongoing-1"), path);
await shot("overview-one-click-desktop-card.png");
await goBack();
check("返回工作台正常", (await currentPath()).startsWith("/overview/demo-project") &&
  (await evaluate(entryCount)) === 7, await currentPath());

// 键盘激活同一语义：焦点在条上，回车直接进卡片。
check("键盘焦点落在待确认那一行", await evaluate(`(() => {
  const el = document.querySelector('[data-testid="overview-entry"][data-key="pending_approval:pending:todo-1"]');
  if (!el) return false;
  el.focus();
  return document.activeElement === el;
})()`));
await send("Input.dispatchKeyEvent", { type: "rawKeyDown", key: "Enter", code: "Enter", windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13 }, sessionId);
await send("Input.dispatchKeyEvent", { type: "char", key: "Enter", code: "Enter", text: "\r", unmodifiedText: "\r", windowsVirtualKeyCode: 13 }, sessionId);
await send("Input.dispatchKeyEvent", { type: "keyUp", key: "Enter", code: "Enter", windowsVirtualKeyCode: 13, nativeVirtualKeyCode: 13 }, sessionId);
await sleep(600);
path = await currentPath();
check("键盘激活直达卡片：待确认 todo-1", path.startsWith("/cards/demo-project/todo-1"), path);
await goBack();
check("键盘返回工作台正常", (await evaluate(entryCount)) === 7);

// 分组筛选结果一致。
await evaluate(`document.querySelector('[data-testid="overview-group"][data-group="critical"]').click()`);
await sleep(400);
check("分组筛选后仍只有异常一条", (await evaluate(entryCount)) === 1);
await clickKey("ongoing_alert:critical:ongoing-1");
await sleep(500);
path = await currentPath();
check("分组内同样一次点击直达", path.startsWith("/plans/demo-project/ongoing-1"), path);
await goBack();
check("返回后分组筛选保留", (await currentPath()).includes("group=critical") && (await evaluate(entryCount)) === 1, await currentPath());
await evaluate(`document.querySelector('[data-testid="overview-group"][data-group="all"]').click()`);
await sleep(400);

// 搜索结果一致。
await evaluate(`(() => { const el = document.querySelector('[data-testid="overview-search"]'); el.focus(); el.select(); })()`);
await send("Input.insertText", { text: "清理脚本" }, sessionId);
await sleep(600);
check("搜索命中一条待确认", (await evaluate(entryCount)) === 1);
await clickKey("pending_approval:pending:todo-1");
await sleep(500);
path = await currentPath();
check("搜索结果一次点击直达", path.startsWith("/cards/demo-project/todo-1"), path);
await goBack();
check("返回后搜索词保留", (await currentPath()).includes("q=") && (await evaluate(entryCount)) === 1, await currentPath());
await evaluate(`(() => { const el = document.querySelector('[data-testid="overview-search"]'); el.focus(); el.select(); })()`);
await send("Input.dispatchKeyEvent", { type: "keyDown", key: "Backspace", code: "Backspace", windowsVirtualKeyCode: 8 }, sessionId);
await send("Input.dispatchKeyEvent", { type: "keyUp", key: "Backspace", code: "Backspace", windowsVirtualKeyCode: 8 }, sessionId);
await sleep(500);

// 独立操作不冒泡：整行点击进卡片，消息键单独带 event 锚点。
await clickKey("message:discussion-1");
await sleep(500);
path = await currentPath();
check("整行点击进卡片、不跳消息锚点", path.startsWith("/chat/demo-project/discussion-1") && !path.includes("event="), path);
await goBack();
check("独立消息键存在", await clickMessageAnchor("message:discussion-1"));
await sleep(500);
path = await currentPath();
check("消息键单独定位原消息", path.startsWith("/chat/demo-project/discussion-1") && path.includes("event=event-2"), path);
await goBack();
check("从消息返回工作台正常", (await currentPath()).startsWith("/overview/demo-project") && (await evaluate(entryCount)) === 7);

// AI 辅助区块仍在右侧，没有被误删。
await evaluate(`(() => { const el = document.querySelector('[data-testid="overview-group"][data-group="all"]'); if (el) el.click(); })()`);
await sleep(300);
await open("/overview/demo-project");
check("右侧 AI 辅助区块保留", (await evaluate(asideVisible)) === true);
// 无卡片目标：点它不乱跳。
await fixtureMode("no_target");
await open("/overview/demo-project");
const noTargetPath = await currentPath();
check("无卡片目标行不是按钮", (await evaluate(`(() => {
  const el = document.querySelector('[data-testid="overview-entry"][data-key="note:program-1"]');
  return el ? el.tagName : "";
})()`)) === "DIV");
await clickKey("note:program-1");
await sleep(400);
check("点无卡片目标保持良好的只读位置", (await currentPath()) === noTargetPath, await currentPath());

// 刷新功能不回退：主动点刷新仍是一次生成，结束后解除忙态。
await fixtureMode("refresh");
await fixtureRefresh({ reset: true, error: "" });
await open("/overview/demo-project");
const initialRefresh = await refreshState();
check("打开页面不触发生成", initialRefresh.count === 0 && initialRefresh.generation === 0, JSON.stringify(initialRefresh));
const refreshBefore = await refreshState();
await evaluate(`document.querySelector('[data-testid="overview-refresh"]').click()`);
await waitFor(busyVisible, 8000);
let refreshAfter = refreshBefore;
for (let i = 0; i < 150; i++) {
  refreshAfter = await refreshState();
  if (!refreshAfter.in_flight && refreshAfter.generation > refreshBefore.generation) break;
  await sleep(120);
}
check(
  "手动刷新仍然只生成一次",
  refreshAfter.generation === refreshBefore.generation + 1,
  JSON.stringify(refreshAfter),
);
await waitFor(`!${busyVisible}`, 15000);
check("刷新结束后解除忙态", (await evaluate(busyVisible)) === false);
check(
  "刷新后页面按新概要用更新",
  await evaluate(`document.body.innerText.includes("已完成 ${refreshAfter.generation} 次生成")`),
);

// ---------- 窄屏 390x844 ----------
await setViewport(390, 844);
await fixtureMode("mixed");
await open("/overview/demo-project");
check("窄屏同样没有预览弹层", (await evaluate(previewLayers)) === 0);
check("窄屏无横向溢出", (await evaluate(scrollWidth)) <= 390, String(await evaluate(scrollWidth)));
await shot("overview-one-click-narrow-workbench.png");
check("窄屏轻触一次直达卡片", await clickKey("ongoing_alert:critical:ongoing-1"));
await sleep(500);
path = await currentPath();
check("窄屏落到正确卡片", path.startsWith("/plans/demo-project/ongoing-1"), path);
await shot("overview-one-click-narrow-card.png");
await goBack();
check("窄屏返回工作台正常", (await currentPath()).startsWith("/overview/demo-project") && (await evaluate(entryCount)) === 7);

const failed = results.filter((r) => !r.ok);
console.log(`checks: ${results.length}, failed: ${failed.length}`);
for (const f of failed) console.log("FAILED: " + f.label + " :: " + f.detail);
ws.close();
chrome.kill();
process.exit(failed.length ? 1 : 0);
