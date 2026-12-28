// 「定时详情 → 执行计划 → 定时触发」单条日程交互的浏览器校验与截图。
//
// 同一份构建（web/dist）与同一份隔离 fixture（e2e/mock-server.mjs）分别跑桌面 1280 与窄屏 390，
// 覆盖：行内只剩编辑/删除、编辑旧停用规则不自动启用、新增、取消删除、确认删除与历史保留提示、
// 整卡暂停和空列表。只打 mock-server 的隔离场景，不触碰任何真实卡片、线上日程或调度。
//
// 本机没有 Playwright，沿用仓库里的无依赖 CDP 驱动（bun 提供全局 WebSocket）：
//   npm run build && bun e2e/schedule-row-actions-proof.mjs
import { spawn } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

const WEB_DIR = resolve(import.meta.dirname, "..");
const OUT = resolve(WEB_DIR, "browser-proof");
const CHROMIUM = process.env.PROOF_CHROMIUM || "/usr/bin/chromium";
const DEBUG_PORT = 9333;
const DELETE_TOAST = "日程已移除，历史执行记录保留在时间线中";

const sleep = (ms) => new Promise((done) => setTimeout(done, ms));

const mocks = [];
const checks = [];
const check = (name, passed, detail = "") => checks.push({ name, passed, detail });

async function startMock(port, variant) {
  const child = spawn("node", ["e2e/mock-server.mjs"], {
    cwd: WEB_DIR,
    env: {
      ...process.env,
      MOCK_PORT: String(port),
      MOCK_SCHEDULE_VARIANT: variant,
    },
    stdio: "ignore",
  });
  mocks.push(child);
  for (let attempt = 0; attempt < 80; attempt += 1) {
    try {
      const response = await fetch(`http://127.0.0.1:${port}/`);
      if (response.ok) return `http://127.0.0.1:${port}`;
    } catch {
      /* 端口还没起来 */
    }
    await sleep(250);
  }
  throw new Error(`mock-server(${variant}) 未就绪`);
}

const profile = mkdtempSync(join(tmpdir(), "schedule-row-proof-"));
const chromium = spawn(
  CHROMIUM,
  [
    "--headless=new",
    "--no-sandbox",
    "--hide-scrollbars",
    "--disable-dev-shm-usage",
    `--remote-debugging-port=${DEBUG_PORT}`,
    `--user-data-dir=${profile}`,
    "about:blank",
  ],
  { stdio: "ignore" },
);

let nextId = 1;

async function debugPort() {
  for (let attempt = 0; attempt < 80; attempt += 1) {
    try {
      const response = await fetch(`http://127.0.0.1:${DEBUG_PORT}/json/version`);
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
    await fetch(
      `http://127.0.0.1:${DEBUG_PORT}/json/new?${encodeURIComponent("about:blank")}`,
      { method: "PUT" },
    )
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
    if (exceptionDetails) {
      throw new Error(
        exceptionDetails.exception?.description || exceptionDetails.text || "evaluate 失败",
      );
    }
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
  };
}

// 页面内查找「定时触发」区块：桌面执行计划和窄屏定时详情共用同一份编辑器。
const SECTION = `[...document.querySelectorAll("section")].find((el) => el.querySelector("h2")?.textContent.trim() === "定时触发")`;

async function openScheduleSection(page, label) {
  // 先婉拒通知权限提示，避免它盖住截图里的定时触发区块
  await page.evaluate(`(() => {
    const dismiss = [...document.querySelectorAll("button")].find(
      (b) => b.innerText.trim() === "暂不开启",
    );
    if (dismiss) dismiss.click();
    return Boolean(dismiss);
  })()`);
  await sleep(400);
  await page.evaluate(`(() => {
    const button = document.querySelector('main [data-testid="card-header-title-button"]');
    if (!button) throw new Error("未找到卡片标题入口");
    button.click();
    return true;
  })()`);
  for (let attempt = 0; attempt < 40; attempt += 1) {
    await sleep(250);
    const ready = await page.evaluate(`(() => {
      const section = ${SECTION};
      return Boolean(section && section.querySelector('[data-testid="schedule-row"], form, button'));
    })()`);
    if (ready) break;
  }
  await sleep(300);
  await page.evaluate(`(() => {
    const section = ${SECTION};
    if (!section) throw new Error("定时触发区块未渲染");
    section.scrollIntoView({ block: "center", inline: "nearest" });
    return true;
  })()`);
  await sleep(400);
  check(`${label}: 已打开定时触发区块`, true);
}

async function sectionState(page) {
  return page.evaluate(`(() => {
    const section = ${SECTION};
    if (!section) return null;
    const rows = [...section.querySelectorAll('[data-testid="schedule-row"]')].map((row) => ({
      text: row.innerText,
      buttons: [...row.querySelectorAll("button")].map((b) => (b.getAttribute("aria-label") || b.innerText).trim()),
    }));
    const form = section.querySelector("form");
    return {
      rows,
      text: section.innerText,
      buttons: [...section.querySelectorAll("button")].map((b) => (b.getAttribute("aria-label") || b.innerText).trim()),
      cardState: section.querySelector('[data-testid="schedule-card-state"]')?.innerText.trim() ?? null,
      formText: form ? form.innerText : null,
      formSwitches: form
        ? [...form.querySelectorAll('[role="switch"], input[type="checkbox"]')].length
        : 0,
    };
  })()`);
}

async function clickInSection(page, label, index = 0) {
  const clicked = await page.evaluate(`(() => {
    const section = ${SECTION};
    if (!section) return "no-section";
    const buttons = [...section.querySelectorAll("button")].filter(
      (b) => (b.getAttribute("aria-label") || b.innerText).trim() === ${JSON.stringify(label)},
    );
    const target = buttons[${index}];
    if (!target) return "missing";
    target.click();
    return "ok";
  })()`);
  if (clicked !== "ok") throw new Error(`点击「${label}」失败: ${clicked}`);
  await sleep(500);
}

async function clickRowDelete(page, rowKeyword) {
  const clicked = await page.evaluate(`(() => {
    const section = ${SECTION};
    const row = [...section.querySelectorAll('[data-testid="schedule-row"]')].find((item) =>
      item.innerText.includes(${JSON.stringify(rowKeyword)}),
    );
    if (!row) return "missing";
    const button = [...row.querySelectorAll("button")].find(
      (b) => (b.getAttribute("aria-label") || b.innerText).trim() === "删除日程",
    );
    if (!button) return "no-delete";
    button.click();
    return "ok";
  })()`);
  if (clicked !== "ok") throw new Error(`点击「${rowKeyword}」行的删除失败: ${clicked}`);
  for (let attempt = 0; attempt < 20; attempt += 1) {
    await sleep(200);
    const open = await page.evaluate(`Boolean(document.querySelector('[role="alertdialog"]'))`);
    if (open) return dialogState(page);
  }
  throw new Error("删除确认框未出现");
}

async function dialogState(page) {
  return page.evaluate(`(() => {
    const dialog = document.querySelector('[role="alertdialog"]');
    if (!dialog) return null;
    return {
      text: dialog.innerText,
      buttons: [...dialog.querySelectorAll("button")].map((b) => b.innerText.trim()),
    };
  })()`);
}

async function clickDialogButton(page, label) {
  const clicked = await page.evaluate(`(() => {
    const dialog = document.querySelector('[role="alertdialog"]');
    if (!dialog) return "no-dialog";
    const button = [...dialog.querySelectorAll("button")].find(
      (b) => b.innerText.trim() === ${JSON.stringify(label)},
    );
    if (!button) return "missing";
    button.click();
    return "ok";
  })()`);
  if (clicked !== "ok") throw new Error(`点击确认框按钮「${label}」失败: ${clicked}`);
  await sleep(600);
}

async function waitGone(page, selector) {
  for (let attempt = 0; attempt < 30; attempt += 1) {
    await sleep(200);
    const gone = await page.evaluate(`!document.querySelector(${JSON.stringify(selector)})`);
    if (gone) return true;
  }
  return false;
}

async function waitSectionText(page, keyword) {
  for (let attempt = 0; attempt < 40; attempt += 1) {
    await sleep(250);
    const found = await page.evaluate(
      `Boolean(${SECTION}?.innerText.includes(${JSON.stringify(keyword)}))`,
    );
    if (found) return true;
  }
  return false;
}

async function fetchSchedules(page) {
  return page.evaluate(`(async () => {
    const response = await fetch("/api/v1/cards/ongoing-1");
    const payload = await response.json();
    return payload.schedules.map((item) => ({
      id: item.id,
      enabled: item.enabled,
      hour: item.hour,
      minute: item.minute,
      timezone: item.timezone,
    }));
  })()`);
}

// 表单控件：频率/时间/时区都通过 Field 的 label 关联，直接按 label 文本找控件再走原生 setter。
const FORM_INPUT = (labelText, selector) => `(() => {
  const section = ${SECTION};
  const form = section.querySelector("form");
  const label = [...form.querySelectorAll("label")].find((item) =>
    item.textContent.includes(${JSON.stringify(labelText)}),
  );
  const input = label ? label.querySelector(${JSON.stringify(selector)}) : null;
  if (!input) throw new Error("找不到表单项 " + ${JSON.stringify(labelText)});
  return input;
})()`;

async function setFormValue(page, labelText, selector, value) {
  await page.evaluate(`(() => {
    const input = ${FORM_INPUT(labelText, selector)};
    const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(input), "value").set;
    setter.call(input, ${JSON.stringify(value)});
    input.dispatchEvent(new Event("input", { bubbles: true }));
    input.dispatchEvent(new Event("change", { bubbles: true }));
    return input.value;
  })()`);
  await sleep(200);
}

async function clickFormButton(page, label) {
  const clicked = await page.evaluate(`(() => {
    const form = ${SECTION}.querySelector("form");
    const button = [...form.querySelectorAll("button")].find(
      (b) => b.innerText.trim() === ${JSON.stringify(label)},
    );
    if (!button) return "missing";
    button.click();
    return "ok";
  })()`);
  if (clicked !== "ok") throw new Error(`点击表单按钮「${label}」失败: ${clicked}`);
  await sleep(600);
}

function assertRowActions(label, state) {
  const rowActions = state.rows.map((row) => row.buttons.join("|"));
  const allEditDelete = rowActions.every((actions) => actions === "编辑|删除日程");
  check(`${label}: 单条日程只有编辑和删除`, allEditDelete, rowActions.join(" ; "));
  const sectionToggles = state.buttons.filter(
    (text) => text === "暂停" || text === "启用" || text === "恢复",
  );
  check(`${label}: 区块内没有单条暂停/启用/恢复入口`, sectionToggles.length === 0, sectionToggles.join(","));
  // 整卡暂停提示本身会写「已暂停」，所以这里只看单条日程行里有没有残留
  const pausedRows = state.rows.filter((row) => row.text.includes("已暂停"));
  check(
    `${label}: 单条日程行不残留已暂停字样`,
    pausedRows.length === 0,
    pausedRows.map((row) => row.text.replace(/\n/g, " / ")).join(" ; "),
  );
}

async function desktopLegacyOffScenario() {
  const base = await startMock(4311, "legacy-off");
  const page = await openPage({ width: 1280, height: 860 });
  await page.goto(`${base}/cards/demo-project/ongoing-1`);
  await openScheduleSection(page, "桌面-旧停用");

  let state = await sectionState(page);
  check("桌面: 两条日程都展示", state.rows.length === 2, `${state.rows.length}`);
  const [enabledRow, legacyRow] = state.rows;
  check(
    "桌面: 启用日程给出下次时间与时区",
    enabledRow.text.includes("每天 19:00") &&
      enabledRow.text.includes("下次") &&
      enabledRow.text.includes("Asia/Shanghai") &&
      !enabledRow.text.includes("已停用") &&
      !enabledRow.text.includes("已暂停"),
    enabledRow.text.replace(/\n/g, " / "),
  );
  check(
    "桌面: 旧停用日程标已停用且不显示过期下次时间",
    legacyRow.text.includes("每天 11:00") &&
      legacyRow.text.includes("已停用") &&
      legacyRow.text.includes("Asia/Shanghai") &&
      !legacyRow.text.includes("下次") &&
      !legacyRow.text.includes("已暂停"),
    legacyRow.text.replace(/\n/g, " / "),
  );
  assertRowActions("桌面", state);
  check("桌面: 无整卡暂提示（卡片运行中）", state.cardState === null, String(state.cardState));
  await page.shot("schedule-row-desktop-list.png");

  // 编辑启用日程：表单里没有任何恢复/启用开关
  await clickInSection(page, "编辑", 0);
  state = await sectionState(page);
  check(
    "桌面: 编辑表单不再有恢复/启用开关",
    state.formText?.includes("编辑日程") &&
      state.formSwitches === 0 &&
      !state.formText.includes("恢复") &&
      !state.formText.includes("启用"),
    `switches=${state.formSwitches}`,
  );
  await setFormValue(page, "时间", 'input[type="time"]', "20:30");
  await page.evaluate(`(() => {
    const form = ${SECTION}.querySelector("form");
    form.scrollIntoView({ block: "center", inline: "nearest" });
    return true;
  })()`);
  await sleep(300);
  await page.shot("schedule-row-desktop-edit-form.png");
  await clickFormButton(page, "保存");
  check("桌面: 编辑保存后行内更新为每天 20:30", await waitSectionText(page, "每天 20:30"));
  let schedules = await fetchSchedules(page);
  const edited = schedules.find((item) => item.id === "schedule-demo");
  check(
    "桌面: 编辑请求保持启用状态只改规则",
    edited?.enabled === true && edited?.hour === 20 && edited?.minute === 30,
    JSON.stringify(edited),
  );

  // 编辑旧停用规则：保存沿用停用状态，不悄悄启用
  await clickInSection(page, "编辑", 1);
  state = await sectionState(page);
  check(
    "桌面: 编辑旧停用规则时同样没有恢复开关",
    state.formText?.includes("编辑日程") &&
      state.formSwitches === 0 &&
      !state.formText.includes("恢复") &&
      !state.formText.includes("启用"),
    `switches=${state.formSwitches}`,
  );
  await page.shot("schedule-row-desktop-edit-legacy.png");
  await setFormValue(page, "时间", 'input[type="time"]', "11:15");
  await clickFormButton(page, "保存");
  check("桌面: 旧停用规则编辑后仍展示为已停用", await waitSectionText(page, "每天 11:15"));
  schedules = await fetchSchedules(page);
  const legacyAfterEdit = schedules.find((item) => item.id === "schedule-legacy-off");
  check(
    "桌面: 编辑旧停用规则不会自动启用",
    legacyAfterEdit?.enabled === false && legacyAfterEdit?.hour === 11 && legacyAfterEdit?.minute === 15,
    JSON.stringify(legacyAfterEdit),
  );
  state = await sectionState(page);
  const legacyEditedRow = state.rows.find((row) => row.text.includes("每天 11:15"));
  check(
    "桌面: 编辑后的旧停用行仍无下次时间",
    legacyEditedRow?.text.includes("已停用") && !legacyEditedRow.text.includes("下次"),
    legacyEditedRow?.text.replace(/\n/g, " / "),
  );

  // 新增日程
  await clickInSection(page, "新增日程", 0);
  await setFormValue(page, "时间", 'input[type="time"]', "08:45");
  await clickFormButton(page, "保存");
  check("桌面: 新增日程出现在列表", await waitSectionText(page, "每天 08:45"));
  schedules = await fetchSchedules(page);
  check("桌面: 新增日程默认启用", schedules.length === 3 && schedules.some((item) => item.enabled && item.hour === 8 && item.minute === 45), JSON.stringify(schedules));

  // 取消删除：不发请求，其他日程不变
  const dialog = await clickRowDelete(page, "每天 08:45");
  check(
    "桌面: 删除确认框说明历史记录保留",
    dialog?.text.includes("删除这条日程？") &&
      dialog?.text.includes("已产生的执行记录仍保留在时间线中") &&
      dialog?.buttons.join("|") === "取消|确认删除",
    dialog?.text.replace(/\n/g, " / "),
  );
  await page.shot("schedule-row-desktop-delete-confirm.png");
  await clickDialogButton(page, "取消");
  check("桌面: 取消后确认框关闭", await waitGone(page, '[role="alertdialog"]'));
  schedules = await fetchSchedules(page);
  check("桌面: 取消删除不会改动任何日程", schedules.length === 3, JSON.stringify(schedules.map((item) => item.id)));

  // 确认删除：只移除目标日程，提示历史记录保留
  await clickRowDelete(page, "每天 08:45");
  await clickDialogButton(page, "确认删除");
  const toastShown = await (async () => {
    for (let attempt = 0; attempt < 30; attempt += 1) {
      await sleep(200);
      const shown = await page.evaluate(`document.body.innerText.includes(${JSON.stringify(DELETE_TOAST)})`);
      if (shown) return true;
    }
    return false;
  })();
  check("桌面: 确认删除后提示历史执行记录保留", toastShown);
  check("桌面: 删除后确认框关闭", await waitGone(page, '[role="alertdialog"]'));
  await sleep(400);
  state = await sectionState(page);
  schedules = await fetchSchedules(page);
  check(
    "桌面: 确认删除只移除目标日程，其他日程不受影响",
    state.rows.length === 2 &&
      state.rows.some((row) => row.text.includes("每天 20:30")) &&
      state.rows.some((row) => row.text.includes("每天 11:15")) &&
      schedules.length === 2 &&
      schedules.every((item) => item.id !== "schedule-legacy-off" || item.enabled === false) &&
      schedules.some((item) => item.id === "schedule-demo") &&
      schedules.some((item) => item.id === "schedule-legacy-off"),
    JSON.stringify(schedules.map((item) => item.id)),
  );
  await page.shot("schedule-row-desktop-after-delete.png");
  page.socket.close();
}

async function assertPausedScenario(page, label) {
  await openScheduleSection(page, label);
  const state = await sectionState(page);
  const normalRow = state.rows.find((row) => row.text.includes("每天 19:00"));
  const legacyRow = state.rows.find((row) => row.text.includes("每天 11:00"));
  check(
    `${label}: 整卡暂停不丢正常日程`,
    state.rows.length === 2 && Boolean(normalRow) && Boolean(legacyRow),
    `${state.rows.length}`,
  );
  check(
    `${label}: 正常日程不算单条停用、不显示过期下次时间`,
    Boolean(normalRow) &&
      normalRow.text.includes("Asia/Shanghai") &&
      !normalRow.text.includes("下次") &&
      !normalRow.text.includes("已停用") &&
      !normalRow.text.includes("已暂停"),
    normalRow?.text.replace(/\n/g, " / "),
  );
  check(
    `${label}: 旧停用规则仍与整卡暂停区分`,
    Boolean(legacyRow) &&
      legacyRow.text.includes("已停用") &&
      !legacyRow.text.includes("下次") &&
      !legacyRow.text.includes("已暂停"),
    legacyRow?.text.replace(/\n/g, " / "),
  );
  check(
    `${label}: 区块顶部给出整卡暂停提示`,
    state.cardState?.includes("整张定时任务已暂停") && state.cardState?.includes("恢复后按规则继续触发"),
    String(state.cardState),
  );
  assertRowActions(label, state);
  await page.evaluate(`(() => {
    const section = ${SECTION};
    section.scrollIntoView({ block: "center", inline: "nearest" });
    return true;
  })()`);
  await sleep(300);
  return state;
}

async function pausedScenario() {
  const base = await startMock(4312, "paused");
  const desktop = await openPage({ width: 1280, height: 860 });
  await desktop.goto(`${base}/cards/demo-project/ongoing-1`);
  await assertPausedScenario(desktop, "桌面-整卡暂停");
  await desktop.shot("schedule-row-desktop-paused.png");
  desktop.socket.close();

  const narrow = await openPage({ width: 390, height: 884 });
  await narrow.goto(`${base}/cards/demo-project/ongoing-1`);
  await assertPausedScenario(narrow, "窄屏-整卡暂停");
  await narrow.shot("schedule-row-narrow-paused.png");
  narrow.socket.close();
}

async function narrowLegacyOffScenario() {
  const base = await startMock(4313, "legacy-off");
  const narrow = await openPage({ width: 390, height: 884 });
  await narrow.goto(`${base}/cards/demo-project/ongoing-1`);
  await openScheduleSection(narrow, "窄屏-旧停用");

  let state = await sectionState(narrow);
  check("窄屏: 两条日程都展示", state.rows.length === 2, `${state.rows.length}`);
  check(
    "窄屏: 启用日程给出下次时间与时区",
    state.rows.some(
      (row) =>
        row.text.includes("每天 19:00") &&
        row.text.includes("下次") &&
        row.text.includes("Asia/Shanghai") &&
        !row.text.includes("已停用"),
    ),
    state.rows.map((row) => row.text.replace(/\n/g, " / ")).join(" ; "),
  );
  check(
    "窄屏: 旧停用日程标已停用且无下次时间",
    state.rows.some(
      (row) =>
        row.text.includes("每天 11:00") &&
        row.text.includes("已停用") &&
        !row.text.includes("下次") &&
        !row.text.includes("已暂停"),
    ),
    state.rows.map((row) => row.text.replace(/\n/g, " / ")).join(" ; "),
  );
  assertRowActions("窄屏", state);
  await narrow.shot("schedule-row-narrow-list.png");

  await clickInSection(narrow, "编辑", 0);
  state = await sectionState(narrow);
  check(
    "窄屏: 编辑表单同样没有恢复/启用开关",
    state.formText?.includes("编辑日程") &&
      state.formSwitches === 0 &&
      !state.formText.includes("恢复") &&
      !state.formText.includes("启用"),
    `switches=${state.formSwitches}`,
  );
  await narrow.evaluate(`(() => {
    ${SECTION}.querySelector("form").scrollIntoView({ block: "center", inline: "nearest" });
    return true;
  })()`);
  await sleep(300);
  await narrow.shot("schedule-row-narrow-edit-form.png");
  await clickFormButton(narrow, "取消");

  const dialog = await clickRowDelete(narrow, "每天 19:00");
  check(
    "窄屏: 删除确认框正常弹出",
    dialog?.buttons.join("|") === "取消|确认删除" && dialog?.text.includes("删除这条日程？"),
    dialog?.text.replace(/\n/g, " / "),
  );
  await narrow.shot("schedule-row-narrow-delete-confirm.png");
  await clickDialogButton(narrow, "取消");
  check("窄屏: 取消删除后日程不变", (await fetchSchedules(narrow)).length === 2);
  narrow.socket.close();
}

async function emptyScenario() {
  const base = await startMock(4314, "empty");
  const desktop = await openPage({ width: 1280, height: 860 });
  await desktop.goto(`${base}/cards/demo-project/ongoing-1`);
  await openScheduleSection(desktop, "桌面-空列表");
  const state = await sectionState(desktop);
  check(
    "桌面: 空日程列表给出空状态与新增入口",
    state.rows.length === 0 &&
      state.text.includes("暂无定时日程") &&
      state.buttons.includes("新增日程") &&
      state.cardState === null,
    `rows=${state.rows.length}`,
  );
  await desktop.shot("schedule-row-desktop-empty.png");
  desktop.socket.close();
}

async function run() {
  await debugPort();
  await desktopLegacyOffScenario();
  await pausedScenario();
  await narrowLegacyOffScenario();
  await emptyScenario();
}

try {
  await run();
} finally {
  chromium.kill("SIGKILL");
  for (const child of mocks) child.kill("SIGKILL");
  try {
    rmSync(profile, { recursive: true, force: true });
  } catch {
    /* 清理失败不影响结论 */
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
