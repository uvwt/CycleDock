// 手机底栏（图标模式）的浏览器度量与截图，使用已缓存的 Chromium + 原生 CDP，不引入新依赖。
// 用法：MOCK_PORT=4199 node e2e/mock-server.mjs &
//       BASE=http://127.0.0.1:4199 node e2e/mobile-bottom-nav-proof.mjs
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
const DEBUG_PORT = Number(process.env.CDP_PORT || 9334);
mkdirSync(OUT, { recursive: true });
const USER_DIR = `/tmp/chr-nav-proof-${Date.now()}`;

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
ws.onmessage = (event) => {
  const msg = JSON.parse(event.data);
  if (msg.id && pending.has(msg.id)) {
    pending.get(msg.id)(msg);
    pending.delete(msg.id);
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
          r.exceptionDetails.exception?.description ||
            r.exceptionDetails.text,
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
  await send("Page.navigate", { url: BASE + path }, sessionId);
  await sleep(300);
  await waitFor('document.readyState === "complete"');
  await waitFor("!!document.querySelector('nav')");
  await sleep(500);
}
async function openDrawer() {
  const clicked = await evaluate(`(() => {
    const target = Array.from(document.querySelectorAll('button')).find(
      (b) => (b.getAttribute('aria-label') || '') === '打开侧栏',
    );
    if (!target) return false;
    target.click();
    return true;
  })()`);
  if (!clicked) throw new Error("mobile drawer button not found");
  await sleep(700);
}
async function shot(name) {
  const { data } = await send(
    "Page.captureScreenshot",
    { format: "png", captureBeyondViewport: false },
    sessionId,
  );
  writeFileSync(`${OUT}/${name}`, Buffer.from(data, "base64"));
}

// 每次都在页面内部重新取真实几何量，避免用截图肉眼替代断言。
const MEASURE = `(() => {
  const nav = document.querySelector('nav[aria-label="工作区导航"]');
  const desktopAside = document.querySelector('aside');
  const rect = nav ? nav.getBoundingClientRect() : null;
  const navVisible = !!(nav && rect && getComputedStyle(nav).display !== 'none' && rect.width > 0);
  const out = {
    viewport: window.innerWidth,
    navVisible,
    docOverflow: document.documentElement.scrollWidth - window.innerWidth,
    desktopAsideVisible: desktopAside
      ? getComputedStyle(desktopAside).display !== 'none' && desktopAside.getBoundingClientRect().width > 0
      : false,
  };
  if (!navVisible) return out;
  const style = getComputedStyle(nav);
  out.nav = {
    width: rect.width,
    right: rect.right,
    scrollWidth: nav.scrollWidth,
    clientWidth: nav.clientWidth,
    contentWidth:
      nav.clientWidth -
      parseFloat(style.paddingLeft) -
      parseFloat(style.paddingRight),
  };
  const links = Array.from(nav.querySelectorAll('a'));
  out.linkCount = links.length;
  out.links = links.map((a) => {
    const r = a.getBoundingClientRect();
    const cs = getComputedStyle(a);
    const icon = a.querySelector('svg');
    const ir = icon ? icon.getBoundingClientRect() : null;
    const dots = Array.from(a.querySelectorAll('[aria-label]:not(svg)')).map((d) => {
      const dr = d.getBoundingClientRect();
      return {
        w: Math.round(dr.width * 100) / 100,
        h: Math.round(dr.height * 100) / 100,
        insideLink:
          dr.left >= r.left - 0.5 && dr.right <= r.right + 0.5 &&
          dr.top >= r.top - 0.5 && dr.bottom <= r.bottom + 0.5,
        fromIconRight: ir ? Math.round((dr.right - ir.right) * 100) / 100 : null,
        fromIconTop: ir ? Math.round((dr.top - ir.top) * 100) / 100 : null,
      };
    });
    return {
      label: a.getAttribute('aria-label'),
      title: a.getAttribute('title'),
      text: (a.textContent || '').trim(),
      width: Math.round(r.width * 100) / 100,
      height: Math.round(r.height * 100) / 100,
      iconSize: ir ? [Math.round(ir.width), Math.round(ir.height)] : null,
      background: cs.backgroundColor,
      color: cs.color,
      dots,
    };
  });
  return out;
})()`;

const results = [];
function check(label, ok, detail) {
  results.push({ ok: !!ok, label, detail });
  if (!ok) console.log("FAIL:", label, JSON.stringify(detail));
}

async function verifyNarrow(width, height, shotName) {
  const tag = `${width}px`;
  await setViewport(width, height);
  await open("/board/demo-project");
  await openDrawer();
  await waitFor(`(() => {
    const n = document.querySelector('nav[aria-label="工作区导航"]');
    return !!(n && n.getBoundingClientRect().width > 0);
  })()`);
  await sleep(400);
  const m = await evaluate(MEASURE);
  check(`${tag} 底栏可见`, m.navVisible);
  check(`${tag} 五项齐全`, m.linkCount === 5, m.linkCount);
  check(`${tag} 无横向溢出`, m.docOverflow <= 0, m.docOverflow);
  check(`${tag} 底栏内部无横向滚动`, m.nav.scrollWidth <= m.nav.clientWidth + 1, m.nav);
  check(`${tag} 底栏未超出视口`, m.nav.right <= width + 0.5, m.nav.right);
  for (const [i, l] of m.links.entries()) {
    check(`${tag} 第 ${i + 1} 项触摸区 >= 44x44`, l.width >= 44 && l.height >= 44, [
      l.width,
      l.height,
    ]);
    check(`${tag} 第 ${i + 1} 项 aria-label`, !!l.label, l.label);
    check(`${tag} 第 ${i + 1} 项 title`, !!l.title, l.title);
    check(`${tag} 第 ${i + 1} 项无常显文字`, l.text === "", l.text);
    check(
      `${tag} 第 ${i + 1} 项图标 >= 18px`,
      !!l.iconSize && l.iconSize[0] >= 18 && l.iconSize[1] >= 18,
      l.iconSize,
    );
    for (const d of l.dots) {
      check(`${tag} 第 ${i + 1} 项状态点未溢出格子`, d.insideLink, d);
      check(`${tag} 第 ${i + 1} 项状态点贴合图标右上角`, d.fromIconRight <= 12 && d.fromIconTop >= -8, d);
    }
  }
  const backgrounds = m.links.map((l) => l.background);
  const activeIndex = backgrounds.findIndex((b) => b !== backgrounds[0]);
  check(`${tag} 选中项与非选中项底色可区分`, new Set(backgrounds).size === 2 && activeIndex > 0, backgrounds);
  if (activeIndex > 0) {
    check(
      `${tag} 选中项图标为主色`,
      m.links[activeIndex].color !== m.links[0].color,
      [m.links[activeIndex].color, m.links[0].color],
    );
  }
  results.push({ ok: true, label: `${tag} 明细`, detail: m });
  await shot(shotName);
  return m;
}

try {
  await setViewport(1280, 860);
  await open("/board/demo-project");
  await sleep(400);
  const desktop = await evaluate(MEASURE);
  check("1280px 底栏隐藏", !desktop.navVisible, desktop.navVisible);
  check("1280px 桌面侧栏可见", desktop.desktopAsideVisible, desktop.desktopAsideVisible);
  check("1280px 无横向溢出", desktop.docOverflow <= 0, desktop.docOverflow);
  await shot("mobile-bottom-nav-desktop.png");

  await verifyNarrow(390, 844, "mobile-bottom-nav-narrow.png");
  await verifyNarrow(360, 800, "mobile-bottom-nav-360.png");
  check("无浏览器 JS 报错", errors.length === 0, errors);
} finally {
  const failed = results.filter((r) => !r.ok);
  console.log(JSON.stringify({ failed: failed.length, total: results.length }, null, 0));
  try {
    for (const r of results) {
      if (r.label.endsWith("明细")) {
        console.log(
          r.label,
          JSON.stringify({
            viewport: r.detail.viewport,
            nav: r.detail.nav,
            links: r.detail.links,
          }),
        );
      }
    }
  } catch {}
  ws.close();
  chrome.kill("SIGKILL");
  if (failed.length) process.exitCode = 1;
}
