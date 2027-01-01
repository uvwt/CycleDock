import test, { after } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true, hmr: false },
  appType: "custom",
  logLevel: "error",
});
after(() => server.close());

const {
  COMPOSER_DRAFT_STORAGE_KEY,
  draftWriteProjectID,
  readComposerDraft,
  writeComposerDraft,
} = await server.ssrLoadModule("/src/features/chat/composer-draft.ts");

const { NARROW_VIEWPORT_MEDIA_QUERY, isNarrowViewport } = await server.ssrLoadModule(
  "/src/shared/lib/useNarrowViewport.ts",
);

// 用可控的假存储代表 localStorage，避免测试依赖浏览器环境。
function memoryStorage(raw) {
  let value = raw ?? null;
  return {
    getItem: (key) => (key === COMPOSER_DRAFT_STORAGE_KEY ? value : null),
    setItem: (key, next) => {
      if (key === COMPOSER_DRAFT_STORAGE_KEY) value = next;
    },
    raw: () => value,
  };
}

test("草稿按项目独立存放：A 的正文不会出现在 B", () => {
  const storage = memoryStorage();
  writeComposerDraft("proj-a", { content: "A 的草稿" }, storage);
  writeComposerDraft("proj-b", { content: "B 的草稿" }, storage);

  assert.equal(readComposerDraft("proj-a", storage).content, "A 的草稿");
  assert.equal(readComposerDraft("proj-b", storage).content, "B 的草稿");
  assert.deepEqual(readComposerDraft("proj-c", storage), { content: "" });
  assert.deepEqual(JSON.parse(storage.raw()), {
    "proj-a": { content: "A 的草稿" },
    "proj-b": { content: "B 的草稿" },
  });
});

test("切回项目读到自己的草稿，不被别的项目覆盖", () => {
  const storage = memoryStorage();
  writeComposerDraft("proj-a", { content: "第一轮 A" }, storage);
  writeComposerDraft("proj-b", { content: "第一轮 B" }, storage);
  // 模拟在 B 里继续编辑，再切回 A
  writeComposerDraft("proj-b", { content: "第二轮 B" }, storage);

  assert.equal(readComposerDraft("proj-a", storage).content, "第一轮 A");
  assert.equal(readComposerDraft("proj-b", storage).content, "第二轮 B");
});

test("空草稿只清掉自己的键，其它项目不受影响", () => {
  const storage = memoryStorage();
  writeComposerDraft("proj-a", { content: "A 的草稿" }, storage);
  writeComposerDraft("proj-b", { content: "B 的草稿" }, storage);

  // 组件把正文清空（发送完成或用户全删）后写回，只清掉本项目键。
  writeComposerDraft("proj-b", { content: "" }, storage);

  assert.deepEqual(readComposerDraft("proj-b", storage), { content: "" });
  assert.equal(readComposerDraft("proj-a", storage).content, "A 的草稿");
  assert.deepEqual(Object.keys(JSON.parse(storage.raw())), ["proj-a"]);
});

test("待发送草稿即使正文为空也保留，切页不会丢在途创建", () => {
  const storage = memoryStorage();
  const pendingDraft = {
    content: "",
    pendingCardID: "card-1",
    idempotencyKey: "idem-1",
  };
  writeComposerDraft("proj-a", pendingDraft, storage);

  assert.deepEqual(readComposerDraft("proj-a", storage), pendingDraft);
  // 待发送期间输入的其它内容不会被空正文覆盖掉 pendingCardID
  writeComposerDraft("proj-a", { content: "补充正文" }, storage);
  assert.equal(readComposerDraft("proj-a", storage).pendingCardID, undefined);
});

test("组件复用同一实例换了项目时不再写回草稿，避免把 A 写进 B", () => {
  assert.equal(draftWriteProjectID("proj-a", "proj-b"), null);
  assert.equal(draftWriteProjectID("proj-b", "proj-b"), "proj-b");
});

test("手机输入栏只在小屏挂载（与 md 断点 768px 一致）", () => {
  assert.equal(NARROW_VIEWPORT_MEDIA_QUERY, "(max-width: 767px)");
  const viewport = (matches) => ({ matchMedia: () => ({ matches }) });
  assert.equal(isNarrowViewport(undefined), false);
  assert.equal(isNarrowViewport(viewport(false)), false);
  assert.equal(isNarrowViewport(viewport(true)), true);
  // 没有 matchMedia 时按 innerWidth 兜底，边界与 md 断点一致
  assert.equal(isNarrowViewport({ innerWidth: 1440 }), false);
  assert.equal(isNarrowViewport({ innerWidth: 768 }), false);
  assert.equal(isNarrowViewport({ innerWidth: 767 }), true);
});

test("概览页手机输入栏带项目级 key 且只在窄屏挂载（阻断项结构回归）", () => {
  const source = readFileSync(
    new URL("../src/features/overview/OverviewPage.tsx", import.meta.url),
    "utf8",
  );
  assert.match(source, /mountMobileComposer\s*&&/);
  assert.match(source, /<DiscussionStartComposer\s+key=\{projectID\}\s+projectID=\{projectID\}\s*\/>/);
});
