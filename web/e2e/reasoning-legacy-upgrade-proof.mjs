// 存量 builtin 快照升级后的浏览器校验与截图（对 e2e/mock-server.mjs 的 legacy-builtin 夹具）。
//
// 夹具里那条路由模拟「数据库存着旧内置档位表推断的快照、升级后的读取路径统一过滤」的回显：
// 档位为空、来源为空、路由默认档位仍是用户当时选的 high。界面应显示未知并保留手填入口，
// 不再出现旧表的 xhigh/max。桌面与窄屏用同一份构建、同一份夹具。
//
// 本机没有 Playwright，所以这里用无依赖的 CDP 驱动（Node 20 + --experimental-websocket）：
// 直接连 Chromium 的页面调试目标做断言、滚动与截图。
//
// 用法：MOCK_ROUTE_VARIANT=legacy-builtin node e2e/mock-server.mjs &
//      node --experimental-websocket e2e/reasoning-legacy-upgrade-proof.mjs http://127.0.0.1:4188
import { spawn } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

const BASE = process.argv[2] || "http://127.0.0.1:4188";
const OUT = resolve(import.meta.dirname, "..", "browser-proof");
const CHROMIUM = process.env.PROOF_CHROMIUM || "chromium";
const LEGACY_MODEL = "gpt-6.3-astra";
const RETIRED_LEVELS = ["xhigh", "很高", "最高"];

const sleep = (ms) => new Promise((done) => setTimeout(done, ms));

const profile = mkdtempSync(join(tmpdir(), "legacy-upgrade-proof-"));
const chromium = spawn(
  CHROMIUM,
  [
    "--headless=new",
    "--no-sandbox",
    "--hide-scrollbars",
    "--disable-dev-shm-usage",
    "--remote-debugging-port=9222",
    `--user-data-dir=${profile}`,
    "about:blank",
  ],
  { stdio: "ignore" },
);

let nextId = 1;

async function debugPort() {
  for (let attempt = 0; attempt < 80; attempt += 1) {
    try {
      const response = await fetch("http://127.0.0.1:9222/json/version");
      if (response.ok) return (await response.json()).webSocketDebuggerUrl;
    } catch {
      /* 端口还没起来 */
    }
    await sleep(250);
  }
  throw new Error("Chromium 调试端口未就绪");
}

async function openPage(viewport) {
  const target = await (
    await fetch(`http://127.0.0.1:9222/json/new?${encodeURIComponent("about:blank")}`, {
      method: "PUT",
    })
  ).json();
  const socket = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise((done, fail) => {
    socket.addEventListener("open", done, { once: true });
    socket.addEventListener("error", fail, { once: true });
  });
  const requests = new Map();
  const waiters = [];
  socket.addEventListener("message", (event) => {
    const payload = JSON.parse(event.data);
    if (payload.id && requests.has(payload.id)) {
      const { res, rej } = requests.get(payload.id);
      requests.delete(payload.id);
      if (payload.error) rej(new Error(payload.error.message));
      else res(payload.result);
      return;
    }
    for (const waiter of [...waiters]) {
      if (waiter.method === payload.method) {
        waiters.splice(waiters.indexOf(waiter), 1);
        waiter.res(payload.params);
      }
    }
  });
  const send = (method, params = {}) => {
    const id = nextId++;
    socket.send(JSON.stringify({ id, method, params }));
    return new Promise((res, rej) => requests.set(id, { res, rej }));
  };
  const waitFor = (method, timeoutMs = 15000) =>
    new Promise((res, rej) => {
      const timer = setTimeout(() => rej(new Error(`${method} 等待超时`)), timeoutMs);
      waiters.push({
        method,
        res: (params) => {
          clearTimeout(timer);
          res(params);
        },
      });
    });
  const evaluate = async (expression) => {
    const { result, exceptionDetails } = await send("Runtime.evaluate", {
      expression,
      returnByValue: true,
      awaitPromise: true,
    });
    if (exceptionDetails) throw new Error(exceptionDetails.text || "evaluate 失败");
    return result.value;
  };
  await send("Page.enable");
  await send("Runtime.enable");
  await send("Emulation.setDeviceMetricsOverride", {
    width: viewport.width,
    height: viewport.height,
    deviceScaleFactor: 1,
    mobile: viewport.width < 600,
  });
  return {
    socket,
    send,
    waitFor,
    evaluate,
    async goto(url) {
      const loaded = waitFor("Page.loadEventFired");
      await send("Page.navigate", { url });
      await loaded;
      await send("Page.bringToFront");
      await sleep(1500);
    },
    async shot(name) {
      const { data } = await send("Page.captureScreenshot", {
        format: "png",
        captureBeyondViewport: false,
      });
      writeFileSync(join(OUT, name), Buffer.from(data, "base64"));
      return join(OUT, name);
    },
    async scrollTo(selector) {
      await evaluate(`(() => {
        const el = document.querySelector(${JSON.stringify(selector)});
        if (el) el.scrollIntoView({ block: "center", inline: "nearest" });
        return Boolean(el);
      })()`);
      await sleep(400);
    },
  };
}

const checks = [];
const check = (name, passed, detail = "") => checks.push({ name, passed, detail });

async function assertUpgradedState(page, viewportName) {
  const pageText = await page.evaluate("document.body.innerText");
  const state = await page.evaluate(`(() => {
    const unknown = document.querySelector('[data-testid="reasoning-effort-unknown"]');
    return {
      unknownCount: document.querySelectorAll('[data-testid="reasoning-effort-unknown"]').length,
      unknownText: unknown ? unknown.innerText.trim() : "",
      selectCount: document.querySelectorAll('[data-testid="reasoning-effort-select"]').length,
      editCount: document.querySelectorAll('[data-testid="reasoning-levels-edit"]').length,
    };
  })()`);
  check(`${viewportName}: 存量路由已渲染`, pageText.includes(LEGACY_MODEL));
  check(
    `${viewportName}: 档位显示未知`,
    state.unknownCount === 1 && state.unknownText === "档位:未知",
    JSON.stringify(state),
  );
  check(`${viewportName}: 未知状态没有档位下拉`, state.selectCount === 0, `select=${state.selectCount}`);
  check(`${viewportName}: 手填入口仍在`, state.editCount === 1, `edit=${state.editCount}`);
  for (const retired of RETIRED_LEVELS) {
    const present = pageText.includes(retired);
    check(`${viewportName}: 不再展示旧表档位 ${retired}`, !present, present ? "页面仍带旧表档位" : "");
  }
}

async function run() {
  await debugPort();

  // 桌面：未知 + 手填，再手填一次确认档位下拉只来自手填。
  const desktop = await openPage({ width: 1280, height: 860 });
  await desktop.goto(`${BASE}/settings/models`);
  await assertUpgradedState(desktop, "桌面");
  await desktop.scrollTo('[data-testid="reasoning-effort-unknown"]');
  await desktop.shot("reasoning-effort-desktop-legacy-upgraded.png");

  await desktop.evaluate(
    `document.querySelector('[data-testid="reasoning-levels-edit"]').click()`,
  );
  await sleep(400);
  const filled = await desktop.evaluate(`(() => {
    const input = document.querySelector('[data-testid="reasoning-levels-manual"]');
    if (!input) return "missing";
    const proto = input.tagName === "TEXTAREA" ? window.HTMLTextAreaElement.prototype : window.HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(proto, "value").set.call(input, "low, medium, high");
    input.dispatchEvent(new Event("input", { bubbles: true }));
    return "filled";
  })()`);
  check("桌面: 手填可用", filled === "filled", filled);
  await sleep(600);
  const manualState = await desktop.evaluate(`(() => {
    const select = document.querySelector('[data-testid="reasoning-effort-select"]');
    const source = document.querySelector('[data-testid="reasoning-levels-source"]');
    return {
      options: select ? Array.from(select.options).map((option) => option.textContent.trim()) : [],
      source: source ? source.innerText.trim() : "",
    };
  })()`);
  check(
    "桌面: 手填后档位只来自手填",
    manualState.options.join(",") === "跟随模型默认,低,中,高" && manualState.source === "手填",
    JSON.stringify(manualState),
  );
  await desktop.scrollTo('[data-testid="reasoning-levels-source"]');
  await desktop.shot("reasoning-effort-desktop-legacy-manual.png");
  desktop.socket.close();

  // 窄屏：同一份构建、同一份夹具。
  const narrow = await openPage({ width: 420, height: 900 });
  await narrow.goto(`${BASE}/settings/models`);
  await assertUpgradedState(narrow, "窄屏");
  await narrow.scrollTo('[data-testid="reasoning-effort-unknown"]');
  await narrow.shot("reasoning-effort-narrow-legacy-upgraded.png");
  narrow.socket.close();
}

try {
  await run();
} finally {
  chromium.kill("SIGKILL");
  try {
    rmSync(profile, { recursive: true, force: true });
  } catch {
    /* 临时目录清理失败不影响结论 */
  }
}

const failed = checks.filter((entry) => !entry.passed);
for (const entry of checks) {
  console.log(`${entry.passed ? "PASS" : "FAIL"} ${entry.name}${entry.detail ? ` | ${entry.detail}` : ""}`);
}
if (failed.length) {
  console.error(`\n${failed.length} 项未通过`);
  process.exit(1);
}
console.log("\n全部通过");
