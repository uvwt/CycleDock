/*
首页概要「跨卡判断」的浏览器校验与同版截图（桌面 1440×900 + 窄屏 390×844）。
对应 e2e/mock-server.mjs 的 assessment 夹具（合成数据，不是真实上游数据）。

覆盖：判断块四类条目（优先/已在处理/值得留意）、证据可点跳原卡、精选正文不再逐类铺巡检与例行、
「其余事项（可追溯）」区块保留未进正文的真实事项、窄屏无横向溢出。
零依赖：直接驱动本机 Chromium（CDP），不需要安装 playwright。

用法：
  npm run build && node e2e/mock-server.mjs &
  node e2e/overview-assessment-proof.mjs      # CHROME=/path/to/chrome、PROOF_BASE 可覆盖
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
const USER_DIR = "/tmp/chr-overview-proof-" + Date.now();

const chrome = spawn(CHROME, [
  "--headless=new", "--no-sandbox", "--disable-gpu", "--hide-scrollbars",
  "--remote-debugging-port=9333", `--user-data-dir=${USER_DIR}`, "about:blank",
], { stdio: "ignore" });

let version;
for (let i = 0; i < 60; i++) {
  try { version = await (await fetch("http://127.0.0.1:9333/json/version")).json(); break; } catch { await sleep(250); }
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

const { targetId } = await send("Target.createTarget", { url: "about:blank" });
const { sessionId } = await send("Target.attachToTarget", { targetId, flatten: true });
await send("Page.enable", {}, sessionId);
await send("Runtime.enable", {}, sessionId);

async function evaluate(expression) {
  const r = await send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, sessionId);
  if (r.exceptionDetails) throw new Error("eval: " + JSON.stringify(r.exceptionDetails.exception?.description || r.exceptionDetails.text));
  return r.result.value;
}
async function waitFor(expr, timeout = 10000) {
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
// 窄屏验收要真触摸事件：开启触摸模拟并按 CDP 派发单指上滑（与真机同一套 touchend 判定）。
async function swipeUp({ x, y }) {
  await send("Emulation.setTouchEmulationEnabled", { enabled: true, maxTouchPoints: 5 }, sessionId);
  await send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y }] }, sessionId);
  for (let step = 1; step <= 6; step++) {
    await send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: [{ x, y: y - step * 8 }] }, sessionId);
    await sleep(20);
  }
  await send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] }, sessionId);
}

async function shot(name) {
  const { data } = await send("Page.captureScreenshot", { format: "png", captureBeyondViewport: false }, sessionId);
  writeFileSync(`${OUT}/${name}`, Buffer.from(data, "base64"));
  return name;
}

const results = [];
const assert = (cond, label) => { results.push({ ok: !!cond, label }); if (!cond) console.log("FAIL " + label); };

const readAssessment = `(() => {
  const txt = (el) => (el ? el.textContent.replace(/\\s+/g, " ").trim() : "");
  const q = (s, root = document) => Array.from(root.querySelectorAll(s));
  const root = document.querySelector('[data-testid="overview-assessment"]');
  const list = document.querySelector('[data-testid="overview-list"]') || document;
  const entryText = (el) => ({
    title: txt(el.querySelector("p")),
    text: txt(el),
    owner: txt(el.querySelector('[data-testid="overview-assessment-owner"]')),
    next: txt(el.querySelector('[data-testid="overview-assessment-next-step"]')),
    evidence: q('[data-testid="overview-evidence"]', el).map((b) => ({
      key: b.dataset.evidenceKey, status: b.dataset.evidenceStatus, title: b.getAttribute("title"), text: txt(b),
      waits: b.dataset.evidenceWaitsApproval === "true",
    })),
  });
  return {
    url: location.pathname + location.search,
    verdict: root?.dataset.verdict || "",
    verdictLabel: txt(document.querySelector('[data-testid="overview-assessment-verdict"]')),
    headline: txt(document.querySelector('[data-testid="overview-summary"]')),
    priorities: q('li[data-testid="overview-assessment-priority"]').map(entryText),
    handling: q('li[data-testid="overview-assessment-handling"]').map(entryText),
    watch: q('li[data-testid="overview-assessment-watch"]').map(entryText),
    limits: txt(document.querySelector('[data-testid="overview-assessment-limits"]')),
    sections: q('[data-testid="overview-section"]', list).map((el) => ({
      component: el.dataset.component, title: txt(el.querySelector("h2")),
      entries: q('[data-testid="overview-entry"]', el).map((e) => ({
        key: e.dataset.key, text: txt(e),
        waits: !!e.querySelector('[data-testid="overview-entry-waits-approval"]'),
      })),
    })),
    overflowX: document.documentElement.scrollWidth - document.documentElement.clientWidth,
  };
})()`;

await setMode("assessment");
await setViewport(1440, 900);
await open("/overview/demo-project");
const desktop = await evaluate(readAssessment);
console.log("desktop: " + JSON.stringify(desktop));
assert(desktop.verdict === "action_needed", "desktop verdict=action_needed");
assert(desktop.headline.includes("先确认磁盘告警"), "desktop headline shows the action first");
assert(desktop.priorities.length === 1 && desktop.priorities[0].evidence.length === 2, "desktop one merged priority with 2 evidence links");
assert(desktop.priorities[0].text.includes("为什么") || desktop.priorities[0].text.includes("存储节点磁盘巡检报异常"), "desktop priority explains why: " + desktop.priorities[0].text);
assert(desktop.priorities[0].next.includes("先确认磁盘告警"), "desktop priority gives a concrete next step: " + desktop.priorities[0].next);
assert(desktop.handling.length === 1 && desktop.handling[0].owner.length > 0, "desktop owned item states who is on it instead of urging the user");
assert(desktop.watch.length === 1, "desktop watch item is listed separately from priorities");
assert(
  !desktop.sections.some((s) => s.component === "checkin_board" || s.component === "routine_list"),
  "desktop body no longer lays out every routine/checkin block",
);
// ① 已归入判断的事项不再作为相同待办在正文重复出现，但独立待办一条都不能少。
const coveredKeys = [
  "ongoing_alert:critical:ongoing-1", // 磁盘告警：判断里那件事的因
  "pending_approval:pending:todo-1",  // 清理脚本放行：同一件事的果
  "running_attempt:running:todo-4",   // 已有负责人处理中的后台任务
  "message:discussion-1",             // 值得留意的新回复
];
const bodyKeys = desktop.sections.flatMap((s) => s.entries.map((e) => e.key));
console.log("bodyKeys: " + JSON.stringify(bodyKeys));
for (const key of coveredKeys) {
  assert(!bodyKeys.includes(key), "judged item is not repeated as a todo in the body: " + key);
}
const primary = desktop.sections.find((s) => s.component === "attention_list");
const trace = desktop.sections.find((s) => s.component === "timeline");
assert(
  !!primary && primary.entries.length === 1 && primary.entries[0].key === "ongoing_alert:warning:ongoing-5",
  "independent urgent alert survives dedup in 先处理: " + JSON.stringify(primary?.entries.map((e) => e.key)),
);
assert(
  !!trace && trace.entries.length === 2 &&
    trace.entries.some((e) => e.key === "review_waiting:review:todo-2") &&
    trace.entries.some((e) => e.key === "pending_approval:pending:todo-6"),
  "traceable block keeps only the independent leftovers: " + JSON.stringify(trace?.entries.map((e) => e.key)),
);

// ② 任务在跑 ≠ 动作已执行：停在等放行的条目与证据都要标明「等待放行」，不能写成自主运行。
const approvalEvidence = desktop.priorities[0].evidence.find((e) => e.key === "pending_approval:pending:todo-1");
assert(!!approvalEvidence && approvalEvidence.waits, "approval evidence is marked as waiting for release");
assert(
  !!approvalEvidence && approvalEvidence.text.includes("等待放行") && !approvalEvidence.text.includes("运行中"),
  "approval evidence reads 等待放行, not 运行中: " + approvalEvidence?.text,
);
const pendingEntry = trace?.entries.find((e) => e.key === "pending_approval:pending:todo-6");
assert(!!pendingEntry && pendingEntry.waits && !pendingEntry.text.includes("运行中"), "pending entry shows 等待放行: " + pendingEntry?.text);
const judgementText = JSON.stringify([desktop.headline, desktop.priorities, desktop.handling, desktop.watch]);
assert(!judgementText.includes("自主运行"), "judgement never claims the blocked card is running on its own");
assert(desktop.overflowX <= 0, "desktop has no horizontal overflow: " + desktop.overflowX);
await shot("overview-assessment-desktop-1440.png");

// 证据可点：点第一张证据进入原卡，而不是无法追溯的纯文本。
await evaluate(`(() => { document.querySelector('[data-testid="overview-evidence"]')?.click(); })()`);
await sleep(400);
const afterClick = await evaluate(`location.pathname + location.search`);
console.log("navigated: " + afterClick);
assert(afterClick.startsWith("/plans/demo-project/ongoing-1"), "clicking evidence opens the source card: " + afterClick);
await open("/overview/demo-project");

await setViewport(390, 844);
await sleep(200);
await open("/overview/demo-project");
const narrow = await evaluate(readAssessment);
console.log("narrow: " + JSON.stringify(narrow));
assert(narrow.verdict === "action_needed", "narrow verdict still shown");
assert(narrow.priorities.length === 1 && narrow.handling.length === 1, "narrow keeps the same judgement entries");
assert(
  JSON.stringify(narrow.sections.map((s) => s.entries.map((e) => e.key))) ===
    JSON.stringify(desktop.sections.map((s) => s.entries.map((e) => e.key))),
  "narrow renders the same deduped body as desktop (same fixture version)",
);
assert(narrow.overflowX <= 0, "narrow has no horizontal overflow: " + narrow.overflowX);
await shot("overview-assessment-narrow-390.png");

// ③ 窄屏判断卡宽度：图标与「AI 判断」标识不再贯穿整卡高度，正文与内卡必须用满外卡可用宽度。
const narrowLayout = await evaluate(`(() => {
  const root = document.querySelector('[data-testid="overview-assessment"]');
  const card = root.closest("section");
  const cs = getComputedStyle(card);
  const inner = card.clientWidth - parseFloat(cs.paddingLeft) - parseFloat(cs.paddingRight);
  const width = (el) => (el ? +el.getBoundingClientRect().width.toFixed(1) : 0);
  return {
    inner: +inner.toFixed(1),
    headline: width(document.querySelector('[data-testid="overview-summary"]')),
    entry: width(document.querySelector('li[data-testid="overview-assessment-priority"]')),
    entryText: width(document.querySelector('li[data-testid="overview-assessment-priority"] > div > div > p')),
  };
})()`);
console.log("narrowLayout: " + JSON.stringify(narrowLayout));
assert(narrowLayout.headline >= narrowLayout.inner - 1, "窄屏判断句用满外卡宽度");
assert(narrowLayout.entry >= narrowLayout.inner - 1, "窄屏内卡用满外卡宽度");
assert(narrowLayout.entryText >= narrowLayout.inner * 0.75, "窄屏序号不过度挤压正文");

// ④ 底部输入栏与上滑切卡：复用现有输入组件与现有面板，不新开按钮或第二套手势。
const dock = await evaluate(`(() => {
  const r = (el) => { if (!el) return null; const b = el.getBoundingClientRect(); return { x: +b.x.toFixed(1), y: +b.y.toFixed(1), w: +b.width.toFixed(1), right: +b.right.toFixed(1) }; };
  const composer = document.querySelector('[data-testid="overview-mobile-composer"]');
  const form = composer && composer.querySelector("form");
  const bubble = Array.from(document.querySelectorAll("img[src='/cycledock-logo.png']"))
    .map((el) => el.closest("button"))
    .find((el) => el && el.getBoundingClientRect().width > 40);
  return { composer: r(composer), form: r(form), bubble: r(bubble) };
})()`);
console.log("dock: " + JSON.stringify(dock));
assert(!!dock.form, "手机工作台有底部对话输入栏: " + JSON.stringify(dock));
assert(dock.form.right < dock.bubble.x, "输入栏不被聊天悬浮球压住");

const composerFocused = await evaluate(`(() => {
  const textarea = document.querySelector('[data-testid="overview-mobile-composer"] textarea');
  textarea.focus();
  return document.activeElement === textarea;
})()`);
assert(composerFocused, "点按底部输入区即可输入");

const dialogOpen = `Array.from(document.querySelectorAll('[role="dialog"]'))
  .some((el) => el.getBoundingClientRect().height > 200 && el.textContent.includes("快速切换"))`;

await swipeUp({ x: Math.round(dock.form.x + dock.form.w / 2), y: Math.round(dock.form.y + 24) });
await sleep(400);
assert(await evaluate(dialogOpen), "输入区上滑唤起现有快速切卡面板");
await send("Input.dispatchKeyEvent", { type: "keyDown", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 }, sessionId);
await send("Input.dispatchKeyEvent", { type: "keyUp", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 }, sessionId);
await sleep(300);
assert(!(await evaluate(dialogOpen)), "快速切卡面板可正常关闭");

const listPoint = await evaluate(`(() => {
  const b = document.querySelector('[data-testid="overview-list"]').getBoundingClientRect();
  return { x: Math.round(b.x + b.width / 2), y: Math.round(b.y + b.height / 2) };
})()`);
await swipeUp(listPoint);
await sleep(350);
const afterScrollSwipe = await evaluate(`(() => ({
  opened: Array.from(document.querySelectorAll('[role="dialog"]'))
    .some((el) => el.getBoundingClientRect().height > 200),
  scrollTop: document.querySelector('[data-testid="overview-list"]').scrollTop,
}))()`);
assert(!afterScrollSwipe.opened, "正文上滑滚动不误触切卡面板: " + JSON.stringify(afterScrollSwipe));
assert(afterScrollSwipe.scrollTop > 0, "正文可以正常滚动");
await shot("overview-assessment-narrow-390-scrolled.png");

const failed = results.filter((r) => !r.ok);
console.log(`checks: ${results.length}, failed: ${failed.length}`);
for (const f of failed) console.log("FAILED: " + f.label);
ws.close();
chrome.kill();
process.exit(failed.length ? 1 : 0);
