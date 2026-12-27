import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { createServer } from "vite";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const webRoot = path.resolve(__dirname, "..");

const vite = await createServer({
  root: webRoot,
  server: { middlewareMode: true, hmr: false },
  appType: "custom",
  logLevel: "error",
});

test.after(async () => {
  await vite.close();
});

const { HOME_PATH, homePath, resetPathForPathname } = await vite.ssrLoadModule(
  "/src/app/home-route.ts",
);

// 首页口径：默认落地、未知路径回落、通知深链回落与点击回首页都必须是新建会话，
// 概要是显式 `/overview` 分区，不能被任何默认路径重新变成首页。
test("默认首页是新建会话", () => {
  assert.equal(HOME_PATH, "/chat");
  assert.equal(homePath(""), "/chat");
  assert.equal(homePath("demo-project"), "/chat?project=demo-project");
  assert.equal(homePath("a b/c"), "/chat?project=a%20b%2Fc");
});

test("点击回首页：聊天区与未知路径回到新建会话", () => {
  assert.equal(resetPathForPathname("/", ""), "/chat");
  assert.equal(resetPathForPathname("/chat", ""), "/chat");
  assert.equal(
    resetPathForPathname("/chat/demo-project", "demo-project"),
    "/chat?project=demo-project",
  );
  assert.equal(
    resetPathForPathname("/chat/demo-project/discussion-1", "demo-project"),
    "/chat?project=demo-project",
  );
});

test("点击回首页：概要是独立显式分区，其余分区保持原有重置目标", () => {
  assert.equal(resetPathForPathname("/overview", ""), "/overview");
  assert.equal(
    resetPathForPathname("/overview/demo-project", "demo-project"),
    "/overview/demo-project",
  );
  assert.equal(
    resetPathForPathname("/board", "demo-project"),
    "/board/demo-project",
  );
  assert.equal(
    resetPathForPathname("/cards/demo-project/todo-1", "demo-project"),
    "/board/demo-project",
  );
  assert.equal(
    resetPathForPathname("/plans", "demo-project"),
    "/plans/demo-project",
  );
  assert.equal(
    resetPathForPathname("/activity", "demo-project"),
    "/activity/demo-project",
  );
  assert.equal(
    resetPathForPathname("/nexusdock", "demo-project"),
    "/nexusdock",
  );
  assert.equal(
    resetPathForPathname("/settings/general", "demo-project"),
    "/settings/general",
  );
});

// 根路由与首屏预加载是 JSX/副作用代码，纯单测断言不了实际跳转，
// 这里只守住它们继续读同一份常量（真实跳转由 e2e/smoke.py 的浏览器用例覆盖）。
test("根路由与首屏预加载仍指向新建会话常量", () => {
  const appSource = readFileSync(path.join(webRoot, "src/app/App.tsx"), "utf8");
  assert.match(appSource, /return <Navigate to=\{HOME_PATH\} replace \/>;/);
  assert.doesNotMatch(appSource, /<Navigate to="\/overview"/);

  const preloadSource = readFileSync(
    path.join(webRoot, "src/app/route-preload.ts"),
    "utf8",
  );
  const preloadBody = preloadSource.split(
    "export function preloadRouteForPathname",
  )[1];
  assert.match(
    preloadBody,
    /if \(pathname === "\/" \|\| pathname === "\/chat" \|\| pathname === "\/chat\/"\) \{\n    void loadChatHome\(\);/,
  );
});
