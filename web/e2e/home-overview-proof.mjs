/*
工作台（/overview/:projectID）的浏览器校验与同版截图，对应 e2e/mock-server.mjs 夹具（不是真实上游数据）。

覆盖：AI 编排布局在各场景下的区块顺序/条目（混排、单异常、多异常、需留意/已确认/巡检已关闭、全正常，
生成中、过期、失败、无模型、非法布局降级）、分组/搜索/预览/跳转交互、桌面与窄屏同版截图。
零依赖：直接驱动本机 Chromium（CDP），不需要安装 playwright。

用法：
  node e2e/mock-server.mjs &                      # 默认 http://127.0.0.1:4188
  node e2e/home-overview-proof.mjs                # CHROME=/path/to/chrome、PROOF_BASE 可覆盖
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
async function shot(name) {
  const { data } = await send("Page.captureScreenshot", { format: "png", captureBeyondViewport: false }, sessionId);
  writeFileSync(`${OUT}/${name}`, Buffer.from(data, "base64"));
  return name;
}

const snapshot = `(() => {
  const q = (s, root = document) => Array.from(root.querySelectorAll(s));
  // 主区查询：只看中间列表，右栏 AI 辅助区块不计入主区结构与条目
  const qMain = (s) => Array.from((document.querySelector('[data-testid="overview-list"]') || document).querySelectorAll(s));
  const txt = (el) => (el ? el.textContent.replace(/\\s+/g, " ").trim() : "");
  const main = document.querySelector('[data-testid="overview-workbench"]');
  const overflowX = document.documentElement.scrollWidth - document.documentElement.clientWidth;
  return {
    url: location.pathname + location.search,
    state: main?.dataset.state,
    layoutSource: main?.dataset.layoutSource,
    degraded: main?.dataset.degraded,
    fallback: main?.dataset.layoutFallback,
    summary: txt(document.querySelector('[data-testid="overview-summary"]')),
    updated: txt(document.querySelector('[data-testid="overview-updated"]')),
    notice: txt(document.querySelector('[data-testid="overview-status"]')),
    degradedNote: txt(document.querySelector('[data-testid="overview-degraded"]')),
    sections: qMain('[data-testid="overview-section"]').map((el) => ({
      component: el.dataset.component,
      width: el.dataset.width,
      height: el.dataset.height,
      title: txt(el.querySelector('h2, [data-testid="overview-section-title"]')),
      entries: el.querySelectorAll('[data-testid="overview-entry"]').length || 0,
    })),
    entries: qMain('[data-testid="overview-entry"]').map((el) => ({
      key: el.dataset.key, component: el.dataset.component, bucket: el.dataset.bucket, status: el.dataset.status,
      text: txt(el).slice(0, 120),
    })),
    groups: q('[data-testid="overview-group"]').map((el) => ({ group: el.dataset.group, text: txt(el) })),
    counts: q('[data-testid="overview-count"]').map((el) => txt(el)),
    navLinks: q('nav a, [role="navigation"] a, a[href]').map((a) => a.getAttribute('href')).filter(Boolean).slice(0, 40),
    chatInput: !!document.querySelector('textarea, [contenteditable="true"]'),
    // 事项详情层已移除：右栏只放 AI 辅助区块，没有中间预览面板。
    asideOpen: !!document.querySelector('[data-testid="overview-aside"]'),
    previewLayers: document.querySelectorAll('[data-testid="overview-preview"], [data-testid="overview-preview-panel"], [data-testid="overview-preview-sheet"]').length,
    // 右栏 AI 辅助区块：未选中事项时显示，选中后让位给详情
    rail: q('[data-testid="overview-rail-block"]').map((el) => ({
      component: el.querySelector('[data-testid="overview-section"]')?.dataset.component || "",
      text: txt(el).slice(0, 160),
    })),
    empty: txt(document.querySelector('[data-testid="overview-empty"]')),
    intro: txt(document.querySelector('[data-testid="overview-intro"]')),
    markdown: (() => {
      const root = document.querySelector('[data-component="text_block"] [data-testid="overview-markdown"]');
      if (!root) return null;
      return {
        text: txt(root),
        strong: root.querySelectorAll('strong').length,
        code: root.querySelectorAll('code').length,
        listItems: root.querySelectorAll('li').length,
        links: Array.from(root.querySelectorAll('a[href]')).map((a) => a.getAttribute('href')),
        elements: root.querySelectorAll('img, script, iframe, object, embed, style').length,
      };
    })(),
    bullets: qMain('[data-testid="overview-bullets"] li').map((el) => txt(el)),
    metrics: qMain('[data-testid="overview-metric"]').map((el) => ({ key: el.dataset.metric, text: txt(el) })),
    progresses: qMain('[data-testid="overview-progress"]').map((el) => ({
      key: el.dataset.progress, kind: el.dataset.kind, text: txt(el),
      bar: el.querySelector('[role="progressbar"]')?.getAttribute('aria-valuenow') || '',
    })),
    twoColumnRows: qMain('[data-testid="overview-row-two-column"]').map((row) =>
      Array.from(row.children).map((c) => {
        const r = c.getBoundingClientRect();
        return { component: c.dataset.component, left: Math.round(r.left), top: Math.round(r.top), width: Math.round(r.width) };
      }),
    ),
    injectedNodes: q('[data-testid="overview-workbench"] img, [data-testid="overview-workbench"] script, [data-testid="overview-workbench"] iframe').length,
    xss: typeof window.__xss === "undefined" ? null : String(window.__xss),
    overflowX,
  };
})()`;

const results = [];
const assert = (cond, label) => { results.push({ ok: !!cond, label }); if (!cond) console.log("FAIL " + label); };

const scenarios = {
  mixed: {
    state: "ready", source: "ai", degraded: "false",
    sections: [
      "summary", "metric_card", "progress_card", "attention_list", "text_block",
      "bullet_list", "checkin_board", "timeline", "stat_strip", "routine_list",
    ],
  },
  clear: { state: "ready", source: "ai", degraded: "false", sections: ["summary", "checkin_board", "routine_list", "stat_strip"], entries: 3 },
  single: { state: "ready", source: "ai", degraded: "false", sections: ["summary", "attention_list", "checkin_board", "stat_strip", "routine_list"], entries: 4 },
  warning: { state: "ready", source: "ai", degraded: "false", sections: ["summary", "attention_list", "checkin_board", "stat_strip"], entries: 4 },
  multi: { state: "ready", source: "ai", degraded: "false", sections: ["summary", "attention_list", "running_list", "checkin_board", "stat_strip"], entries: 9 },
  focus: { state: "ready", source: "ai", degraded: "false", sections: ["summary", "attention_list", "checkin_board", "stat_strip"] },
  columns: { state: "ready", source: "ai", degraded: "false", sections: ["summary", "attention_list", "checkin_board", "timeline", "stat_strip"] },
  dashboard: { state: "ready", source: "ai", degraded: "false", sections: ["summary", "stat_strip", "metric_card", "progress_card", "attention_list"] },
  generating: { state: "generating", source: "program", degraded: "false" },
  outdated: { state: "outdated", source: "program", degraded: "false" },
  failed: { state: "failed", source: "program", degraded: "false" },
  no_model: { state: "no_model", source: "program", degraded: "false" },
  // 已有上一版 AI 概览：编排与摘要沿用上一版（source=ai），状态只表达事实是否过期。
  retain_refreshing: { state: "outdated", source: "ai", degraded: "false" },
  retain_failed: { state: "outdated", source: "ai", degraded: "false" },
  retain_no_model: { state: "no_model", source: "ai", degraded: "false" },
  invalid: { state: "ready", source: "ai", degraded: "true" },
  program_many: {
    state: "ready", source: "program", degraded: "false", fallback: "true",
    sections: ["summary", "attention_list", "checkin_board", "stat_strip", "routine_list"], entries: 24,
  },
  legacy: {
    state: "ready", source: "ai", degraded: "false",
    sections: ["summary", "attention_list", "checkin_board", "stat_strip", "routine_list"],
  },
};

const snaps = {};
for (const [mode, exp] of Object.entries(scenarios)) {
  await setMode(mode);
  await setViewport(1280, 860);
  await open("/overview/demo-project");
  const s = await evaluate(snapshot);
  snaps[mode] = s;
  if (exp.state) assert(s.state === exp.state, `${mode}: state=${s.state}`);
  if (exp.source) assert(s.layoutSource === exp.source, `${mode}: layoutSource=${s.layoutSource}`);
  if (exp.degraded) assert(s.degraded === exp.degraded, `${mode}: degraded=${s.degraded}`);
  if (exp.fallback) assert(s.fallback === exp.fallback, `${mode}: fallback=${s.fallback}`);
  if (exp.sections) {
    assert(JSON.stringify(s.sections.map((x) => x.component)) === JSON.stringify(exp.sections), `${mode}: sections=${s.sections.map((x) => x.component).join(",")}`);
  }
  if (exp.entries !== undefined) assert(s.entries.length === exp.entries, `${mode}: entries=${s.entries.length}`);
  assert(s.chatInput === false, `${mode}: no chat input in workbench`);
  assert(s.overflowX <= 1, `${mode}: no horizontal overflow (${s.overflowX})`);
  await shot(`workbench-${mode}-desktop.png`);
  if (mode === "mixed") {
    // 列表是内部滚动容器：滚到底再拍一张，覆盖首屏之下的时间线与例行正常区块。
    await evaluate(`(() => { const el = document.querySelector('[data-testid="overview-list"]'); if (el) el.scrollTop = el.scrollHeight; })()`);
    await sleep(250);
    await shot(`workbench-${mode}-desktop-lower.png`);
    await evaluate(`(() => { const el = document.querySelector('[data-testid="overview-list"]'); if (el) el.scrollTop = 0; })()`);
    await sleep(150);
  }
}

// --- 内容断言 ---
const mixed = snaps.mixed;
assert(mixed.summary === "磁盘告警和一条待审批卡着发布，先处理这两件。", "mixed summary from AI: " + mixed.summary);
assert(mixed.entries.length === 7, "mixed entries=7: " + mixed.entries.length);
assert(mixed.entries[0].status === "critical" && mixed.entries[0].component === "attention_list", "mixed first entry critical in attention_list");
assert(mixed.entries.some((e) => e.key === "pending_approval:pending:todo-1" && e.text.includes("运行中")), "pending approval keeps running badge");
assert(mixed.entries.some((e) => e.key === "message:discussion-1" && e.text.includes("新回复")), "discussion new reply entry");
assert(mixed.entries.some((e) => e.status === "healthy"), "healthy checkin/routine entries exist");
assert(mixed.groups.find((g) => g.group === "checkin")?.text.endsWith("2"), "group checkin count=2: " + JSON.stringify(mixed.groups));
// 放宽后的编排自由度：导语、受限 Markdown、数字卡、进度卡、要点列表、时间线与两栏并排
assert(mixed.intro.includes("今天先处理 2 件") && mixed.intro !== mixed.summary, "intro rendered below summary: " + mixed.intro);
assert(mixed.markdown && mixed.markdown.strong >= 1 && mixed.markdown.code >= 1 && mixed.markdown.listItems >= 3, "text_block renders restricted markdown: " + JSON.stringify(mixed.markdown));
assert(mixed.markdown.links.includes("/chat/demo-project/discussion-1"), "in-site markdown link kept: " + JSON.stringify(mixed.markdown.links));
assert(mixed.markdown.elements === 0 && mixed.injectedNodes === 0, "no html/img/script node from markdown: " + JSON.stringify(mixed.markdown) + " nodes=" + mixed.injectedNodes);
assert(mixed.xss === null, "no injected handler executed: " + mixed.xss);
assert(mixed.metrics.length === 1 && mixed.metrics[0].key === "critical" && mixed.metrics[0].text.startsWith("1"), "metric_card shows backend-computed number: " + JSON.stringify(mixed.metrics));
assert(mixed.progresses.length === 1 && mixed.progresses[0].bar === "50" && mixed.progresses[0].text.includes("1"), "progress_card shows backend percent: " + JSON.stringify(mixed.progresses));
assert(mixed.bullets.length === 3 && mixed.bullets.some((b) => b.includes("清理脚本")), "bullet_list renders bullets: " + JSON.stringify(mixed.bullets));
assert(mixed.entries.filter((e) => e.component === "timeline").length === 2, "timeline lists cited entries: " + JSON.stringify(mixed.entries.filter((e) => e.component === "timeline").map((e) => e.key)));
{
  const row = mixed.twoColumnRows[0] || [];
  assert(mixed.twoColumnRows.length === 2, "two half-width rows grouped into 2 columns: " + JSON.stringify(mixed.twoColumnRows.map((r) => r.map((x) => x.component))));
  assert(row.length === 2 && row[0].top === row[1].top && row[0].left < row[1].left && Math.abs(row[0].width - row[1].width) <= 2, "desktop half sections sit side by side: " + JSON.stringify(row));
  const wideRow = mixed.twoColumnRows[1] || [];
  assert(wideRow.length === 2 && wideRow[0].top === wideRow[1].top && wideRow[0].left < wideRow[1].left, "text_block + bullet_list side by side: " + JSON.stringify(wideRow));
}
assert(mixed.groups.find((g) => g.group === "routine")?.text.endsWith("2"), "group routine count=2: " + JSON.stringify(mixed.groups.find((g) => g.group === "routine")));
assert(mixed.groups.find((g) => g.group === "all")?.text.endsWith("7"), "group all count=7: " + JSON.stringify(mixed.groups.find((g) => g.group === "all")));

const clear = snaps.clear;
assert(clear.summary === "巡检都正常，现在没有需要你处理的异常或确认事项。", "clear summary");
assert(clear.entries.length === 3, "clear entries=3");
assert(clear.entries.every((e) => e.status === "healthy"), "clear all healthy");
assert(clear.notice === "", "clear no status notice");

const warning = snaps.warning;
assert(warning.summary === "证书快到期需要留意；另一项异常你已确认，无需重复处理。", "warning summary");
assert(warning.entries.find((e) => e.key === "ongoing_alert:warning:ongoing-3")?.text.includes("需要留意"), "warning alert labeled 需要留意");
assert(warning.entries.find((e) => e.key === "checkin:ongoing-4")?.text.includes("已确认"), "acknowledged checkin labeled 已确认");
const disabled = warning.entries.find((e) => e.key === "checkin:ongoing-5");
assert(disabled && disabled.text.includes("巡检已关闭"), "disabled checkin labeled 巡检已关闭: " + JSON.stringify(disabled));
assert(!disabled.text.includes("巡检于"), "disabled checkin shows no stale checkin time: " + disabled.text);
assert(warning.entries.filter((e) => e.status === "critical").length === 0, "warning mode has no critical");

const multi = snaps.multi;
assert(multi.summary === "两项巡检异常、一项待留意、一项待确认和一项待验收，先处理异常与放行。", "multi summary");
assert(multi.entries.length === 9, "multi entries=9: " + multi.entries.length);
assert(multi.entries.filter((e) => e.component === "attention_list" && e.status === "critical").length === 2, "multi two attention critical: " + JSON.stringify(multi.entries.map(e=>[e.component,e.status])));
assert(multi.entries.filter((e) => e.status === "review").length === 1, "multi one review");

// 没有任何 AI 概览时：摘要给一句诚实的等待/失败提示，绝不拿计数拼段落。
const AGGREGATED = /项巡检异常|项巡检需留意|工具审批待确认|项任务待验收|会话有新回复|项任务正在运行/;
assert(snaps.generating.notice.includes("正在整理你的项目近况"), "generating notice: " + snaps.generating.notice);
assert(snaps.generating.summary.includes("正在生成第一版 AI 概览"), "generating first-time hint: " + snaps.generating.summary);
assert(!AGGREGATED.test(snaps.generating.summary), "generating must not aggregate counts: " + snaps.generating.summary);
assert(snaps.outdated.notice.includes("有新变化，正在刷新"), "outdated refreshing notice: " + snaps.outdated.notice);
assert(snaps.outdated.summary.includes("等待刷新 AI 概览"), "outdated first-time hint: " + snaps.outdated.summary);
assert(!AGGREGATED.test(snaps.outdated.summary), "outdated must not aggregate counts: " + snaps.outdated.summary);
assert(snaps.failed.notice.includes("概要生成失败"), "failed notice: " + snaps.failed.notice);
assert(snaps.failed.summary.includes("还没有生成成功"), "failed first-time hint: " + snaps.failed.summary);
assert(!AGGREGATED.test(snaps.failed.summary), "failed must not aggregate counts: " + snaps.failed.summary);
assert(snaps.failed.entries.length === 7, "failed still lists real items: " + snaps.failed.entries.length);
assert(snaps.no_model.notice.includes("未配置模型"), "no_model notice: " + snaps.no_model.notice);
assert(snaps.no_model.summary.includes("没有可用的模型配置"), "no_model first-time hint: " + snaps.no_model.summary);
assert(snaps.no_model.entries.length === 7, "no_model still lists real items: " + snaps.no_model.entries.length);

// 已有上一版 AI 概览：事实变化、刷新中、刷新失败、没有模型都继续展示上一版，
// 只把状态与真实生成时间标清楚；新出现的异常必须仍然可见。
for (const [mode, expectedNotice] of Object.entries({
  retain_refreshing: "有新变化，正在刷新",
  retain_failed: "上次刷新失败，仍显示上次 AI 概览",
  retain_no_model: "未配置模型，无法刷新，仍显示上次 AI 概览",
})) {
  const s = snaps[mode];
  assert(s, `retention snapshot missing: ${mode}`);
  assert(s.layoutSource === "ai", `${mode}: layout must stay AI (${s.layoutSource})`);
  assert(s.summary.includes("上一版 AI 判断"), `${mode}: previous AI summary must stay: ${s.summary}`);
  assert(!AGGREGATED.test(s.summary), `${mode}: must not aggregate counts: ${s.summary}`);
  assert(s.notice.includes(expectedNotice), `${mode}: notice=${s.notice}`);
  assert(s.updated.includes("上一版生成于"), `${mode}: update label must be previous version: ${s.updated}`);
  const keys = s.entries.map((e) => e.key);
  assert(keys.includes("ongoing_alert:critical:new"), `${mode}: new alert must stay visible: ${keys.join(",")}`);
  assert(
    s.groups.find((g) => g.group === "critical")?.text.includes("2"),
    `${mode}: critical group must count the new alert: ${JSON.stringify(s.groups)}`,
  );
  assert(s.chatInput === false, `${mode}: no chat input in workbench`);
  assert(s.overflowX <= 1, `${mode}: no horizontal overflow (${s.overflowX})`);
}
// 重新打开（reload）后仍然是上一版，不靠单次页面内存。
await setMode("retain_failed");
await setViewport(1280, 860);
await open("/overview/demo-project");
await send("Page.reload", {}, sessionId);
await waitFor(`!!document.querySelector('[data-testid="overview-workbench"]')`);
await sleep(350);
const reopened = await evaluate(snapshot);
assert(reopened.layoutSource === "ai", "reload: layout must stay AI");
assert(reopened.summary.includes("上一版 AI 判断"), "reload: previous summary must stay");
assert(reopened.updated.includes("上一版生成于"), "reload: label must be previous version");
// 新结果生成成功并保存后才整体替换：切到新的 AI 结果后摘要换成新文案。
await setMode("mixed");
await send("Page.reload", {}, sessionId);
await waitFor(`!!document.querySelector('[data-testid="overview-workbench"]')`);
await sleep(350);
const replaced = await evaluate(snapshot);
assert(replaced.layoutSource === "ai", "replacement: layout stays AI");
assert(replaced.summary.includes("磁盘告警和一条待审批卡着发布"), "replacement: new AI summary: " + replaced.summary);
assert(replaced.updated.includes("更新于"), "replacement: update label must be current: " + replaced.updated);
await setMode("retain_refreshing");
await setViewport(375, 812);
await open("/overview/demo-project");
const mobileRetain = await evaluate(snapshot);
assert(mobileRetain.summary.includes("上一版 AI 判断"), "mobile: previous summary must stay");
assert(mobileRetain.overflowX <= 1, "mobile: no horizontal overflow");
await shot("workbench-retain-refreshing-mobile.png");
await setViewport(1280, 860);

// 旧快照降级：上一轮存下的布局（无 width/height）仍由新前端正常渲染，不弹降级提示、不丢区块。
const legacy = snaps.legacy;
assert(legacy.degradedNote === "", "legacy snapshot shows no degraded note: " + legacy.degradedNote);
assert(legacy.sections.every((x) => x.width === "full" && x.height === "normal"), "legacy sections default to full/normal: " + JSON.stringify(legacy.sections.map((x) => [x.component, x.width, x.height])));
assert(legacy.twoColumnRows.length === 0, "legacy snapshot stays single column: " + legacy.twoColumnRows.length);
assert(legacy.entries.length >= 3, "legacy keeps its entries: " + legacy.entries.length);
assert(legacy.entries.some((e) => e.key === "ongoing_alert:critical:ongoing-1" && e.status === "critical"), "legacy keeps backend truth status");
assert(legacy.markdown === null, "legacy has no markdown block: " + JSON.stringify(legacy.markdown));

const invalid = snaps.invalid;
assert(invalid.degradedNote.includes("无效内容"), "invalid shows degraded note");
assert(!invalid.sections.some((x) => x.component === "html_panel"), "unknown component dropped");
assert(invalid.sections.some((x) => x.component === "attention_list"), "valid section kept");
assert(invalid.entries.every((e) => e.component !== "routine_list"), "illegal emphasis section dropped");
assert(invalid.entries.some((e) => e.key === "pending_approval:pending:evil" && !e.text.includes("run_shell")), "bad action not rendered");
// 注入文本：HTML/脚本/外链/协议链接都只留纯文字，只有站内链接保留为可点链接
assert(invalid.markdown && invalid.markdown.elements === 0 && invalid.injectedNodes === 0, "injected html/img/script stayed out of DOM: " + JSON.stringify(invalid.markdown) + " nodes=" + invalid.injectedNodes);
assert(invalid.markdown.text.includes("<img src=x onerror="), "html payload shown as plain text: " + invalid.markdown.text.slice(0, 160));
assert(invalid.markdown.text.includes("外链") && invalid.markdown.text.includes("脚本"), "external/js links degraded to labels: " + invalid.markdown.text);
assert(JSON.stringify(invalid.markdown.links) === JSON.stringify(["/chat/demo-project/discussion-1"]), "only in-site link stays clickable: " + JSON.stringify(invalid.markdown.links));
assert(invalid.xss === null, "injected handler never executed: " + invalid.xss);
// 校正提示只说“已按受控组件规则校正”，不再把回退程序布局混进同一句。
assert(!invalid.degradedNote.includes("回退到程序布局"), "invalid note drops fallback wording: " + invalid.degradedNote);

// 超量条目（修复前的后端照原样下发 11/10/9 条）只截断展示：不弹“无效内容”，也不把程序布局当错误。
const many = snaps.program_many;
assert(many.degradedNote === "", "program_many shows no invalid-content note: " + many.degradedNote);
assert(many.fallback === "true", "program_many is a program-layout fallback");
assert(many.entries.length === 24, "program_many renders 8 entries per section: " + many.entries.length);
for (const component of ["attention_list", "checkin_board", "routine_list"]) {
  const count = many.entries.filter((e) => e.component === component).length;
  assert(count === 8, `program_many caps ${component} at 8: ` + count);
}
// AI 不可用/过期回退程序布局时同样没有任何“无效内容”提示。
for (const mode of ["generating", "outdated", "failed", "no_model"]) {
  assert(snaps[mode].degradedNote === "", `${mode}: no invalid-content note: ` + snaps[mode].degradedNote);
  assert(snaps[mode].fallback === "true", `${mode}: program layout marked as fallback`);
}

// 不同编排场景的布局确实不同（同一构建、不同事实）
assert(JSON.stringify(snaps.mixed.sections.map((s) => s.component)) !== JSON.stringify(snaps.clear.sections.map((s) => s.component)), "mixed vs clear layout differs");
assert(JSON.stringify(snaps.single.sections.map((s) => s.component)) !== JSON.stringify(snaps.multi.sections.map((s) => s.component)), "single vs multi layout differs");
assert(JSON.stringify(snaps.mixed.sections.map((s) => s.component)) !== JSON.stringify(snaps.multi.sections.map((s) => s.component)), "mixed vs multi layout differs");

// 版式主题：同一套受控组件能排出结构明显不同的布局（重点突出 / 双栏并排 / 数字看板）
assert(JSON.stringify(snaps.focus.sections.map((s) => s.component)) !== JSON.stringify(snaps.dashboard.sections.map((s) => s.component)), "focus vs dashboard layout differs");
assert(JSON.stringify(snaps.columns.sections.map((s) => s.component)) !== JSON.stringify(snaps.mixed.sections.map((s) => s.component)), "columns vs mixed layout differs");
assert(snaps.columns.twoColumnRows.length > 0, "columns theme keeps two half sections side by side: " + JSON.stringify(snaps.columns.twoColumnRows));

// 右栏：有 AI 辅助区块时被利用，没有内容时整列收起（不再留虚线空框 + 提示语）
assert(snaps.mixed.rail.length === 2 && snaps.mixed.asideOpen, "mixed: right column filled with AI blocks: " + JSON.stringify(snaps.mixed.rail.map((r) => r.component)));
assert(snaps.focus.rail.length === 2 && snaps.focus.rail[0].text.includes("告警"), "focus: right column shows reading order: " + JSON.stringify(snaps.focus.rail));
assert(snaps.columns.rail.length === 1 && snaps.columns.rail[0].component === "attention_list", "columns: rail shows risk radar list");
assert(snaps.dashboard.rail.length === 2 && snaps.dashboard.rail[0].component === "checkin_board", "dashboard: rail shows checkin board");
for (const mode of ["clear", "generating", "outdated", "failed", "no_model", "invalid", "legacy"]) {
  assert(snaps[mode].rail.length === 0 && snaps[mode].asideOpen === false, `${mode}: right column collapses without AI blocks`);
}

// --- 交互 ---
await setMode("mixed");
await setViewport(1280, 860);
await open("/overview/demo-project");
let pv = await evaluate(snapshot);
assert(pv.previewLayers === 0, "workbench has no intermediate preview layer: " + pv.previewLayers);
// 一次点击直达卡片：不再先弹详情、再点「打开卡片」。
await evaluate(`document.querySelector('[data-key="pending_approval:pending:todo-1"]').click()`);
await sleep(400);
const cardURL = await evaluate(`location.pathname + location.search`);
assert(cardURL.startsWith("/cards/demo-project/todo-1"), "one click on todo entry opens card page: " + cardURL);
assert(pv.rail.length === 2, "AI aside stays in place while entries are actionable: " + JSON.stringify(pv.rail.map((r) => r.component)));

await open("/overview/demo-project");
await evaluate(`document.querySelector('[data-key="message:discussion-1"]').click()`);
await sleep(400);
const rowUrl = await evaluate(`location.pathname + location.search`);
assert(rowUrl.startsWith("/chat/demo-project/discussion-1") && !rowUrl.includes("event="), "row click opens card page without jumping to message: " + rowUrl);

await open("/overview/demo-project");
await evaluate(`document.querySelector('[data-testid="overview-entry-message"][data-key="message:discussion-1"]').click()`);
await sleep(400);
const msgUrl = await evaluate(`location.pathname + location.search`);
assert(msgUrl.startsWith("/chat/demo-project/discussion-1") && msgUrl.includes("event=event-2"), "independent message button navigates with event anchor: " + msgUrl);

await open("/overview/demo-project");
await evaluate(`document.querySelector('[data-testid="overview-group"][data-group="checkin"]').click()`);
await sleep(300);
let filtered = await evaluate(snapshot);
assert(filtered.entries.length === 2 && filtered.entries.every((e) => e.status === "healthy" || e.status === "critical"), "group filter checkin shows 2 checkin entries: " + JSON.stringify(filtered.entries.map(e=>e.key)));
await evaluate(`document.querySelector('[data-testid="overview-group"][data-group="all"]').click()`);
await evaluate(`document.querySelector('[data-testid="overview-search"]').focus()`);
// 聚焦后稍等一拍再输入，避免偶发把搜索词打到尚未聚焦的输入框里。
await sleep(150);
await send("Input.insertText", { text: "清理脚本" }, sessionId);
await sleep(500);
filtered = await evaluate(snapshot);
assert(filtered.entries.length === 1 && filtered.entries[0].key.includes("todo-1"), "search filters to pending approval: " + JSON.stringify(filtered.entries.map(e=>e.key)));
await shot("workbench-search-desktop.png");
await evaluate(`(() => { const el = document.querySelector('[data-testid="overview-search"]'); el.focus(); el.select(); })()`);
await send("Input.dispatchKeyEvent", { type: "keyDown", key: "Backspace", code: "Backspace", windowsVirtualKeyCode: 8 }, sessionId);
await send("Input.dispatchKeyEvent", { type: "keyUp", key: "Backspace", code: "Backspace", windowsVirtualKeyCode: 8 }, sessionId);
await sleep(300);
await dismissPrompt();
await evaluate(`document.querySelector('[data-testid="overview-group"][data-group="review"]').click()`);
await sleep(300);
filtered = await evaluate(snapshot);
assert(filtered.entries.length === 0 && filtered.empty !== "", "empty group shows explicit empty state: " + filtered.empty);

// 刷新保持同版：切 page reload 两次，布局顺序一致
await open("/overview/demo-project");
const orderA = (await evaluate(snapshot)).sections.map((s) => s.component);
await open("/overview/demo-project");
const orderB = (await evaluate(snapshot)).sections.map((s) => s.component);
assert(JSON.stringify(orderA) === JSON.stringify(orderB), "reload keeps identical layout order");

// --- 窄屏截图（同一构建） ---
for (const mode of ["mixed", "focus", "clear", "warning", "multi", "generating", "failed", "retain_refreshing", "retain_failed", "invalid", "legacy", "program_many"]) {
  await setMode(mode);
  await setViewport(390, 844);
  await open("/overview/demo-project");
  const s = await evaluate(snapshot);
  assert(s.overflowX <= 1, `narrow ${mode}: no horizontal overflow (${s.overflowX})`);
  // #187 起窄屏底部保留对话输入栏（桌面端不显示），这里确认它没被这次改动动到。
  assert(s.chatInput === true, `narrow ${mode}: mobile composer must stay`);
  await shot(`workbench-${mode}-narrow.png`);
  if (mode === "mixed") {
    await evaluate(`(() => { const el = document.querySelector('[data-testid="overview-list"]'); if (el) el.scrollTop = el.scrollHeight; })()`);
    await sleep(250);
    await shot(`workbench-${mode}-narrow-lower.png`);
    await evaluate(`(() => { const el = document.querySelector('[data-testid="overview-list"]'); if (el) el.scrollTop = 0; })()`);
    await sleep(150);
    const narrowRow = s.twoColumnRows[0] || [];
    assert(
      narrowRow.length === 2 && narrowRow[0].left === narrowRow[1].left && narrowRow[0].top < narrowRow[1].top,
      "narrow collapses two-column row into one column: " + JSON.stringify(narrowRow),
    );
    assert((await evaluate(snapshot)).previewLayers === 0, "narrow workbench has no preview sheet layer");
    await evaluate(`document.querySelector('[data-key="pending_approval:pending:todo-1"]').click()`);
    await sleep(400);
    const narrowUrl = await evaluate(`location.pathname + location.search`);
    assert(narrowUrl.startsWith("/cards/demo-project/todo-1"), "narrow one click opens card page: " + narrowUrl);
  }
}

// 聊天页未被打扰：主聊天路由仍可用且有输入框/最近聊过
await setMode("mixed");
await setViewport(1280, 860);
await send("Page.navigate", { url: BASE + "/chat?project=demo-project" }, sessionId);
await sleep(400);
await waitFor(`document.readyState === "complete"`);
await waitFor(`!!document.querySelector('textarea, [contenteditable="true"]')`);
const chat = await evaluate(`(() => ({ url: location.pathname + location.search, workbench: !!document.querySelector('[data-testid="overview-workbench"]'), chatInput: !!document.querySelector('textarea, [contenteditable="true"]'), text: document.body.innerText.slice(0, 400) }))()`);
assert(chat.workbench === false, "chat route has no embedded workbench");
assert(chat.chatInput === true, "chat route keeps its own input: " + JSON.stringify(chat.text).slice(0, 200));
await shot("workbench-chat-route-desktop.png");

// 导航入口（桌面侧栏 / 手机底栏）指向 /overview
const navDesktop = await evaluate(`Array.from(document.querySelectorAll('a[href]')).map(a => a.getAttribute('href')).filter(h => h.includes('overview'))`);
assert(navDesktop.length > 0, "desktop nav has overview link: " + JSON.stringify(navDesktop));
await setViewport(390, 844);
await sleep(300);
const navNarrow = await evaluate(`Array.from(document.querySelectorAll('a[href]')).map(a => a.getAttribute('href')).filter(h => h.includes('overview'))`);
assert(navNarrow.length > 0, "narrow nav has overview link: " + JSON.stringify(navNarrow));

// 越权动作与脚本不落 DOM
const badUrl = await evaluate(`document.documentElement.outerHTML.includes('run_shell') || /<script>alert/.test(document.documentElement.outerHTML)`);
assert(badUrl === false, "no injected command/script in DOM");

const failed = results.filter((r) => !r.ok);
console.log(`checks: ${results.length}, failed: ${failed.length}`);
for (const f of failed) console.log("FAILED: " + f.label);
console.log(
  "snapshots: " +
    JSON.stringify(
      Object.fromEntries(
        Object.entries(snaps).map(([k, v]) => [
          k,
          { state: v.state, source: v.layoutSource, sections: v.sections.map((s) => s.component), entries: v.entries.length },
        ]),
      ),
    ),
);
ws.close();
chrome.kill();
process.exit(failed.length ? 1 : 0);
