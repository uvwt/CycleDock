/*
首页「分类计数 / 分组 / 检索」与判断引用事项一致性的浏览器校验与同版截图（桌面 1440×900 + 窄屏 390×844）。
对应 e2e/mock-server.mjs 的 assessment 夹具：正文按判断覆盖去重，但完整目录里保留全部真实事项
（含正文看不到的同卡巡检项与同卡另一处待放行动作）。

覆盖：侧栏分类计数不再为 0、异常分组可筛出磁盘告警、关键词「磁盘」按来源分组、
执行中与待放行是两条独立事项、回复保留原消息入口、点开落在正确来源、清空后回到去重默认视图。
零依赖：直接驱动本机 Chromium（CDP），不需要安装 playwright。

用法：
  npm run build && node e2e/mock-server.mjs &
  node e2e/overview-catalog-proof.mjs      # CHROME=/path/to/chrome、PROOF_BASE 可覆盖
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
const USER_DIR = "/tmp/chr-overview-catalog-" + Date.now();

const chrome = spawn(CHROME, [
  "--headless=new", "--no-sandbox", "--disable-gpu", "--hide-scrollbars",
  "--remote-debugging-port=9334", `--user-data-dir=${USER_DIR}`, "about:blank",
], { stdio: "ignore" });

let version;
for (let i = 0; i < 60; i++) {
  try { version = await (await fetch("http://127.0.0.1:9334/json/version")).json(); break; } catch { await sleep(250); }
}
if (!version) throw new Error("chrome not ready");
const ws = new WebSocket(version.webSocketDebuggerUrl);
await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });
let seq = 0;
const callbacks = new Map();
ws.onmessage = (ev) => {
  const msg = JSON.parse(ev.data);
  if (msg.id && callbacks.has(msg.id)) { callbacks.get(msg.id)(msg); callbacks.delete(msg.id); }
};
const send = (method, params = {}, sessionId) => new Promise((resolve, reject) => {
  const id = ++seq;
  callbacks.set(id, (m) => (m.error ? reject(new Error(`${method}: ${JSON.stringify(m.error)}`)) : resolve(m.result)));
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
async function dismissPrompt() {
  await evaluate(`(() => {
    const btn = Array.from(document.querySelectorAll('button')).find((b) => (b.textContent || "").trim() === "暂不开启");
    if (btn) btn.click();
  })()`);
  await sleep(150);
}
async function open(path) {
  await send("Page.navigate", { url: BASE + path }, sessionId);
  await sleep(250);
  await waitFor(`document.readyState === "complete"`);
  await waitFor(`!!document.querySelector('[data-testid="overview-workbench"]')`);
  await sleep(400);
  await dismissPrompt();
  await sleep(150);
}
async function shot(name) {
  const { data } = await send("Page.captureScreenshot", { format: "png", captureBeyondViewport: false }, sessionId);
  writeFileSync(`${OUT}/${name}`, Buffer.from(data, "base64"));
  return name;
}

const results = [];
const assert = (cond, label) => { results.push({ ok: !!cond, label }); if (!cond) console.log("FAIL " + label); };

const readWorkbench = `(() => {
  const txt = (el) => (el ? el.textContent.replace(/\\\\s+/g, " ").trim() : "");
  const q = (s, root = document) => Array.from(root.querySelectorAll(s));
  const groupRows = (testid) => q('[data-testid="' + testid + '"]').map((el) => {
    // 分组按钮里是两个 span：标签 + 计数。按「末位 span 是否全数字」判定，避开正则转义。
    const spans = q("span", el).map((s) => txt(s)).filter((s) => s.length > 0);
    const last = spans.length > 0 ? spans[spans.length - 1] : "";
    const isNumber = last.length > 0 && last.split("").every((ch) => ch >= "0" && ch <= "9");
    return {
      id: el.dataset.group,
      label: isNumber ? spans.slice(0, -1).join(" ") : spans.join(" "),
      count: isNumber ? Number(last) : null,
      current: el.getAttribute("aria-current") === "true",
      visible: el.getClientRects().length > 0,
    };
  });
  const list = document.querySelector('[data-testid="overview-list"]');
  return {
    url: location.pathname + location.search,
    verdict: document.querySelector('[data-testid="overview-assessment"]')?.dataset.verdict || "",
    headline: txt(document.querySelector('[data-testid="overview-summary"]')),
    groups: groupRows("overview-group"),
    chips: groupRows("overview-group-chip"),
    query: (document.querySelector('[data-testid="overview-search"]') || {}).value || "",
    empty: !!document.querySelector('[data-testid="overview-empty"]'),
    sections: q('[data-testid="overview-section"]', list || document).map((el) => ({
      component: el.dataset.component,
      title: txt(el.querySelector("h2")),
      entries: q('[data-testid="overview-entry"]', el).map((e) => ({
        key: e.dataset.key,
        bucket: e.dataset.bucket,
        status: e.dataset.status,
        openable: e.dataset.openable === "true",
        text: txt(e),
        waits: !!e.querySelector('[data-testid="overview-entry-waits-approval"]'),
      })),
    })),
    // 「回到原消息」是整行按钮的兄弟节点，单独收集 key。
    messageKeys: q('[data-testid="overview-entry-message"]').map((el) => el.dataset.key),
    overflowX: document.documentElement.scrollWidth - document.documentElement.clientWidth,
  };
})()`;

const bodyKeys = (snap) => snap.sections.flatMap((s) => s.entries.map((e) => e.key));
const entryKeys = (snap) => bodyKeys(snap);
const countOf = (snap, id) => (snap.groups.find((g) => g.id === id) || {}).count;
const chipCountOf = (snap, id) => (snap.chips.find((g) => g.id === id) || {}).count;
const findEntry = (snap, key) => snap.sections.flatMap((s) => s.entries).find((e) => e.key === key);
const clickGroup = async (id) => {
  await evaluate(`(() => {
    const rows = Array.from(document.querySelectorAll('[data-testid="overview-group"], [data-testid="overview-group-chip"]'));
    const hit = rows.find((el) => el.dataset.group === ${JSON.stringify(id)});
    if (hit) hit.click();
  })()`);
  await sleep(400);
};
const clickClearSearch = async () => {
  await evaluate(`(() => {
    const btn = document.querySelector('[aria-label="清空搜索"]');
    if (btn) btn.click();
  })()`);
  await sleep(400);
};

const JUDGED_KEYS = [
  "ongoing_alert:critical:ongoing-1", // 磁盘告警：判断里那件事的因
  "pending_approval:pending:todo-1",  // 清理脚本放行：同一件事的果
  "running_attempt:running:todo-4",   // 已有负责人处理的后台执行
  "message:discussion-1",             // 值得留意的新回复
];

await setMode("assessment");
await setViewport(1440, 900);
await open("/overview/demo-project");

const desktop = await evaluate(readWorkbench);
console.log("desktop: " + JSON.stringify(desktop));

// ① 回归本体：首屏显示了磁盘告警/日报运行/新回复，侧栏对应计数必须不是 0。
assert(desktop.verdict === "action_needed", "desktop keeps the action-needed verdict");
assert(desktop.headline.includes("先确认磁盘告警"), "desktop headline still states the action first");
assert(countOf(desktop, "critical") === 1, "sidebar 异常 count = 1（修复前为 0）: " + countOf(desktop, "critical"));
assert(countOf(desktop, "running") === 1, "sidebar 运行中 count = 1（修复前为 0）: " + countOf(desktop, "running"));
assert(countOf(desktop, "new_reply") === 1, "sidebar 新回复 count = 1（修复前为 0）: " + countOf(desktop, "new_reply"));
assert(countOf(desktop, "pending") === 3, "sidebar 待确认 count = 3（同卡另一处放行也独立计）: " + countOf(desktop, "pending"));
assert(countOf(desktop, "warning") === 1, "sidebar 需留意 count = 1");
assert(countOf(desktop, "review") === 1, "sidebar 待验收 count = 1");
assert(countOf(desktop, "checkin") === 1, "sidebar 巡检 count = 1（正文里没有这一项）");
assert(countOf(desktop, "all") === 9, "sidebar 全部 count = 9: " + countOf(desktop, "all"));
assert(desktop.groups.every((g) => g.visible), "desktop renders the sidebar group rows");
assert(desktop.chips.every((g) => !g.visible), "desktop layout hides the mobile chip row");
assert(desktop.groups.filter((g) => g.count > 0).length === 8, "8 non-empty groups (例行正常 0 不必显示)");

// ② 默认正文仍按判断覆盖去重，独立事项一条不少。
const desktopBody = bodyKeys(desktop);
console.log("desktopBody: " + JSON.stringify(desktopBody));
for (const key of JUDGED_KEYS) {
  assert(!desktopBody.includes(key), "deduped body omits judged item: " + key);
}
assert(desktopBody.includes("ongoing_alert:warning:ongoing-5"), "deduped body keeps the independent warning");
assert(desktopBody.includes("pending_approval:pending:todo-6"), "deduped body keeps the other pending approval");
assert(desktopBody.includes("review_waiting:review:todo-2"), "deduped body keeps the review item");
assert(desktop.overflowX <= 0, "desktop has no horizontal overflow: " + desktop.overflowX);
await shot("overview-catalog-desktop-1440.png");

// ③ 异常分组：磁盘告警要能筛出来，并且是一条可打开的独立事项。
await clickGroup("critical");
const critical = await evaluate(readWorkbench);
assert(critical.url.includes("group=critical"), "group selection is reflected in the url: " + critical.url);
assert(critical.sections.length === 1, "异常分组只列命中该组的事项");
assert(critical.sections[0].title === "异常", "异常分组标题为异常: " + critical.sections[0].title);
assert(JSON.stringify(entryKeys(critical)) === JSON.stringify(["ongoing_alert:critical:ongoing-1"]), "异常分组筛出磁盘告警: " + JSON.stringify(entryKeys(critical)));
const criticalEntry = findEntry(critical, "ongoing_alert:critical:ongoing-1");
assert(!!criticalEntry && criticalEntry.openable, "磁盘告警在异常分组里可打开原卡");
assert(!!criticalEntry && criticalEntry.bucket === "critical", "磁盘告警归入 critical 分组");
await shot("overview-catalog-desktop-异常分组.png");

// 点开这一条，必须落在原卡（而不是别的卡或空页）。
await evaluate(`(() => { document.querySelector('[data-testid="overview-entry"]')?.click(); })()`);
await sleep(500);
const opened = await evaluate(`location.pathname + location.search`);
console.log("opened: " + opened);
assert(opened.startsWith("/plans/demo-project/ongoing-1"), "点开异常分组的事项落在原卡: " + opened);
await open("/overview/demo-project");

// ④ 关键词检索：搜磁盘命中磁盘告警与磁盘扩容待验收，按来源分组，不拿固定摘要充数。
await evaluate(`(() => {
  const input = document.querySelector('[data-testid="overview-search"]');
  if (input) { input.focus(); }
})()`);
await send("Input.insertText", { text: "磁盘" }, sessionId);
await sleep(500);
const searched = await evaluate(readWorkbench);
console.log("searched: " + JSON.stringify(searched));
assert(searched.query === "磁盘", "搜索框已输入磁盘: " + searched.query);
assert(searched.url.includes("q=%E7%A3%81%E7%9B%98") || searched.url.includes("q=磁盘"), "搜索反映在 url: " + searched.url);
assert(searched.sections.map((s) => s.title).join(",") === "异常,待验收", "命中结果按真实来源分组: " + searched.sections.map((s) => s.title).join(","));
assert(JSON.stringify(entryKeys(searched)) === JSON.stringify(["ongoing_alert:critical:ongoing-1", "review_waiting:review:todo-2"]), "只列真实命中，不掺固定摘要: " + JSON.stringify(entryKeys(searched)));
assert(!searched.sections.some((s) => s.component === "summary" || s.component === "stat_strip"), "筛选时不显示与条件无关的固定摘要");
await shot("overview-catalog-desktop-搜磁盘.png");

// ⑤ 清空搜索：回到去重默认视图。
await clickClearSearch();
const cleared = await evaluate(readWorkbench);
assert(cleared.query === "", "清空后搜索框为空: " + cleared.query);
assert(!!cleared.url.startsWith("/overview/demo-project"), "清空后回到默认视图: " + cleared.url);
assert(JSON.stringify(entryKeys(cleared)) === JSON.stringify(desktopBody), "清空搜索恢复去重默认视图: " + JSON.stringify(entryKeys(cleared)));

// ⑥ 执行中 / 待放行 / 回复：同一张卡的不同动作各自独立，入口分别正确。
await clickGroup("running");
const running = await evaluate(readWorkbench);
const runningEntry = findEntry(running, "running_attempt:running:todo-4");
assert(!!runningEntry, "运行中分组列出仍在执行的日报任务");
assert(!!runningEntry && runningEntry.text.includes("运行中") && !runningEntry.waits, "执行中事项显示运行中，且不挂待放行: " + runningEntry?.text);

await clickGroup("pending");
const pending = await evaluate(readWorkbench);
const pendingSameCard = findEntry(pending, "pending_approval:pending:todo-4");
assert(!!pendingSameCard, "同卡另一处待放行也单独成条");
assert(!!pendingSameCard && pendingSameCard.waits && !pendingSameCard.text.includes("运行中"), "待放行事项显示等待放行而不是运行中: " + pendingSameCard?.text);
assert(JSON.stringify(entryKeys(pending).sort()) === JSON.stringify([
  "pending_approval:pending:todo-1",
  "pending_approval:pending:todo-4",
  "pending_approval:pending:todo-6",
]), "待确认分组列出三条互不相同的放行事项: " + JSON.stringify(entryKeys(pending)));

await clickGroup("new_reply");
const replies = await evaluate(readWorkbench);
const replyEntry = findEntry(replies, "message:discussion-1");
assert(!!replyEntry && replyEntry.openable, "回复事项能回到原卡");
assert(replies.messageKeys.includes("message:discussion-1"), "回复事项另有独立的回到原消息入口");
await shot("overview-catalog-desktop-新回复.png");
await evaluate(`(() => { document.querySelector('[data-testid="overview-entry-message"]')?.click(); })()`);
await sleep(500);
const messageOpened = await evaluate(`location.pathname + location.search`);
console.log("message opened: " + messageOpened);
assert(
  messageOpened.startsWith("/chat/demo-project/discussion-1") && messageOpened.includes("event=event-2"),
  "回原消息落在正确的讨论与消息: " + messageOpened,
);
await open("/overview/demo-project");

await clickGroup("checkin");
const checkin = await evaluate(readWorkbench);
const checkinEntry = findEntry(checkin, "checkin:ongoing-1");
assert(!!checkinEntry && checkinEntry.openable, "正文里没有的巡检项在巡检分组可见且可点: " + checkinEntry?.text);

// ⑦ 窄屏：同一份计数与同一套操作都成立，且无横向溢出。
await setViewport(390, 844);
await sleep(200);
await open("/overview/demo-project");
const narrow = await evaluate(readWorkbench);
console.log("narrow: " + JSON.stringify(narrow));
assert(narrow.verdict === "action_needed", "窄屏仍先给判断");
assert(chipCountOf(narrow, "critical") === 1 && chipCountOf(narrow, "running") === 1 && chipCountOf(narrow, "new_reply") === 1, "窄屏分组计数同样不为 0");
assert(chipCountOf(narrow, "pending") === 3, "窄屏待确认计数 = 3");
assert(narrow.groups.every((g) => !g.visible), "窄屏不渲染桌面侧栏");
assert(narrow.chips.every((g) => g.visible), "窄屏渲染分组芯片");
assert(JSON.stringify(entryKeys(narrow)) === JSON.stringify(desktopBody), "窄屏默认视图与桌面同版一致");
assert(narrow.overflowX <= 0, "narrow has no horizontal overflow: " + narrow.overflowX);
await shot("overview-catalog-narrow-390.png");

await clickGroup("critical");
const narrowCritical = await evaluate(readWorkbench);
assert(JSON.stringify(entryKeys(narrowCritical)) === JSON.stringify(["ongoing_alert:critical:ongoing-1"]), "窄屏点异常分组筛出磁盘告警: " + JSON.stringify(entryKeys(narrowCritical)));
assert(narrowCritical.overflowX <= 0, "窄屏筛选后仍无横向溢出: " + narrowCritical.overflowX);
await shot("overview-catalog-narrow-异常分组.png");

const failed = results.filter((r) => !r.ok);
console.log(`checks: ${results.length}, failed: ${failed.length}`);
for (const f of failed) console.log("FAILED: " + f.label);
ws.close();
chrome.kill();
process.exit(failed.length ? 1 : 0);
