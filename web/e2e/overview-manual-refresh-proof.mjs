/*
工作台「刷新」按钮的浏览器校验与同版截图，对应 e2e/mock-server.mjs 夹具（不是真实上游数据）。

覆盖：只读打开/浏览器刷新零触发、主动点击触发一次生成、生成期间显示「正在刷新」并禁用按钮、
生成结束后自动更新并解除忙态、连点不重复触发、无模型与生成失败的明确反馈、桌面与窄屏同版截图。
零依赖：直接驱动本机 Chromium（CDP），不需要安装 playwright。

用法：
  node e2e/mock-server.mjs &            # 默认 http://127.0.0.1:4188
  node e2e/overview-manual-refresh-proof.mjs    # CHROME=/path/to/chrome、PROOF_BASE 可覆盖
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
const USER_DIR = "/tmp/chr-overview-refresh-proof-" + Date.now();

const chrome = spawn(CHROME, [
  "--headless=new", "--no-sandbox", "--disable-gpu", "--hide-scrollbars",
  "--remote-debugging-port=9334", `--user-data-dir=${USER_DIR}`, "about:blank",
], { stdio: "ignore" });

let version;
for (let i = 0; i < 60; i++) {
  try { version = await (await fetch("http://127.0.0.1:9334/json/version")).json(); break; } catch { await sleep(250); }
}
if (!version) throw new Error("chrome not ready");
// Node ≥22 自带全局 WebSocket；更老的本地环境退回 ws（CI 用 Node 24，不依赖它）。
const WebSocketImpl =
  typeof WebSocket !== "undefined" ? WebSocket : (await import("ws")).WebSocket;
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
    if (await evaluate(expr)) return true;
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
const clickRefresh = () =>
  evaluate(`(() => {
    const btn = document.querySelector('[data-testid="overview-refresh"]');
    if (!btn) return false;
    btn.click();
    return true;
  })()`);
const busyVisible = `!!document.querySelector('[data-testid="overview-refreshing"]')`;
// 按钮可点：忙态没被解除前不能点，避免把「点了没反应」误当成功能失败。
const buttonEnabled = `(() => {
  const b = document.querySelector('[data-testid="overview-refresh"]');
  return !!b && !b.disabled;
})()`;
const failureText = `(() => {
  const el = document.querySelector('[data-testid="overview-refresh-failure"]');
  return el ? el.textContent.trim() : "";
})()`;

const results = [];
function check(label, ok, detail = "") {
  results.push({ label, ok, detail });
  console.log(`${ok ? "ok" : "FAIL"}  ${label}${detail ? " :: " + detail : ""}`);
}

/** 以夹具事实为准等待这次生成真正结束，避免页面的轮询空档被当成「已完成」。 */
async function waitFixture(predicate, timeout = 15000) {
  const start = Date.now();
  while (Date.now() - start < timeout) {
    const state = await refreshState();
    if (predicate(state)) return state;
    await sleep(120);
  }
  throw new Error("timeout waiting fixture state");
}

/** 点击刷新并等待落定：受理成功时先看到在途，结束后页面必须解除忙态并按需要更新概要。 */
async function clickAndSettle({ expectBusy = true, success = true } = {}) {
  await waitFor(buttonEnabled, 12000);
  const before = await refreshState();
  await clickRefresh();
  let disabled = null;
  let flag = null;
  if (expectBusy) {
    await waitFor(busyVisible, 8000);
    disabled = await evaluate(`document.querySelector('[data-testid="overview-refresh"]').disabled`);
    flag = await evaluate(`document.querySelector('[data-testid="overview-refresh"]').dataset.refreshing`);
  }
  const after = await waitFixture((state) =>
    success ? !state.in_flight && state.generation > before.generation : !state.in_flight,
  );
  await waitFor(`!${busyVisible}`, 12000);
  if (success) {
    await waitFor(`document.body.innerText.includes("已完成 ${after.generation} 次生成")`, 12000);
  } else {
    await waitFor(`!!document.querySelector('[data-testid="overview-refresh-failure"]')`, 12000);
  }
  const text = await evaluate(failureText);
  return { before, after, disabled, flag, text };
}

// ---------- 桌面 1280x860 ----------
await setViewport(1280, 860);
await fixtureMode("refresh");
await fixtureRefresh({ reset: true, error: "" });
await open("/overview/demo-project");

const initial = await refreshState();
check("打开页面只读，不触发任何生成", initial.count === 0 && initial.generation === 0, JSON.stringify(initial));
check(
  "初始状态不显示「正在刷新」",
  (await evaluate(busyVisible)) === false &&
    (await evaluate(`document.querySelector('[data-testid="overview-refresh"]').dataset.refreshing`)) === "false",
);
check("初始概要来自夹具第 0 次生成", (await evaluate(`document.body.innerText.includes("已完成 0 次生成")`)));

// 浏览器刷新（重新加载页面）仍是只读 GET。
await reload();
const afterReload = await refreshState();
check("浏览器刷新页面不触发生成", afterReload.count === 0 && afterReload.generation === 0, JSON.stringify(afterReload));

const first = await clickAndSettle();
check(
  "主动点击触发了一次生成",
  first.after.count - first.before.count === 1 && first.after.generation - first.before.generation === 1,
  JSON.stringify(first.after),
);
check("生成期间按钮禁用并标记刷新中", first.disabled === true && first.flag === "true");
check("生成结束后解除忙态", (await evaluate(busyVisible)) === false);
check("生成结束后页面自动更新到新概要", await evaluate(`document.body.innerText.includes("已完成 1 次生成")`));
await shot("overview-manual-refresh-desktop.png");

// 连点：按钮在途期间禁用，多次点击不得追加生成。
await waitFor(buttonEnabled, 12000);
const beforeRapid = await refreshState();
for (let i = 0; i < 6; i++) {
  await clickRefresh();
  await sleep(60);
}
await waitFor(busyVisible, 8000);
const afterRapid = await waitFixture((state) => !state.in_flight && state.generation > beforeRapid.generation);
await waitFor(`!${busyVisible}`, 12000);
check(
  "连点 6 次只生成一次",
  afterRapid.count - beforeRapid.count === 1 && afterRapid.generation - beforeRapid.generation === 1,
  JSON.stringify(afterRapid),
);

// 无模型：明确反馈，允许再点。
await fixtureRefresh({ reset: true, error: "no_model" });
const noModel = await clickAndSettle({ expectBusy: false, success: false });
check("无模型时给出明确反馈", noModel.text.includes("没有可用的模型"), noModel.text);
await shot("overview-manual-refresh-no-model-desktop.png");

// 生成失败：结束忙态 + 说明原因 + 保留核实事项。
await fixtureRefresh({ reset: true, error: "failed" });
const failedRun = await clickAndSettle({ success: false });
check("生成失败也结束忙态", (await evaluate(busyVisible)) === false);
check(
  "失败反馈说明原因并保留核实事项",
  failedRun.text.includes("模型服务返回失败") && failedRun.text.includes("核实事项仍按程序结果保留"),
  failedRun.text,
);
await shot("overview-manual-refresh-failed-desktop.png");

// ---------- 窄屏 390x844 ----------
await setViewport(390, 844);
await fixtureRefresh({ reset: true, error: "" });
await reload();
const narrowBefore = await refreshState();
check("窄屏打开页面同样零触发", narrowBefore.count === 0 && narrowBefore.generation === 0);
const narrowRun = await clickAndSettle();
check(
  "窄屏主动点击也生成一次",
  narrowRun.after.generation - narrowRun.before.generation === 1,
  JSON.stringify(narrowRun.after),
);
check(
  "窄屏生成结束后解除忙态并更新",
  (await evaluate(busyVisible)) === false &&
    (await evaluate(`document.body.innerText.includes("已完成 ${narrowRun.after.generation} 次生成")`)),
);
await shot("overview-manual-refresh-narrow.png");

const failed = results.filter((r) => !r.ok);
console.log(`checks: ${results.length}, failed: ${failed.length}`);
for (const f of failed) console.log("FAILED: " + f.label + " :: " + f.detail);
ws.close();
chrome.kill();
process.exit(failed.length ? 1 : 0);
