import test, { after } from "node:test";
import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup as renderStatic } from "react-dom/server";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true },
  appType: "custom",
});
after(() => server.close());

// 先加载词表初始化 i18n（默认中文），断言用户可见文案而不是 key。
await server.ssrLoadModule("/src/shared/preferences.ts");
const { CardHeaderMarkers } = await server.ssrLoadModule(
  "/src/features/cards/CardHeaderMarkers.tsx",
);

function renderMarkers(props = {}) {
  return renderStatic(
    createElement(CardHeaderMarkers, {
      completedSteps: 0,
      totalSteps: 0,
      armedWatcherCount: 0,
      toolWhitelistCount: 0,
      whitelistTestId: "desktop-header-whitelist-badge",
      ...props,
    }),
  );
}

test("没有进度、等待项与白名单时标题旁不渲染任何标记", () => {
  const html = renderMarkers();
  assert.doesNotMatch(html, /tabular-nums/);
  assert.doesNotMatch(html, /aria-label/);
  assert.doesNotMatch(html, /data-testid/);
});

test("执行进度只在存在步骤时显示已完成/总数", () => {
  assert.match(renderMarkers({ completedSteps: 1, totalSteps: 3 }), />1\/3</);
  assert.match(renderMarkers({ completedSteps: 0, totalSteps: 2 }), />0\/2</);
  // 没有步骤时即使已完成数非零也不显示，避免出现 2/0 这类无意义标记
  assert.doesNotMatch(renderMarkers({ completedSteps: 2 }), /2\/0/);
});

test("挂起等待与定时唤醒标记保留数量与可访问名称", () => {
  const single = renderMarkers({ armedWatcherCount: 1 });
  assert.match(single, /aria-label="有 1 个挂起等待项"/);
  assert.match(single, />1<\//);

  const multiple = renderMarkers({ armedWatcherCount: 4 });
  assert.match(multiple, /aria-label="有 4 个挂起等待项"/);
  assert.match(multiple, />4<\//);
});

test("临时工具白名单标记保留数量、测试标识与可访问名称", () => {
  const html = renderMarkers({ toolWhitelistCount: 2 });
  assert.match(html, /data-testid="desktop-header-whitelist-badge"/);
  assert.match(html, /aria-label="本卡片已临时放行 2 项工具白名单"/);
  assert.match(html, />2<\//);
});

test("进度、等待项与白名单可以同时出现且保持进度在前的原有顺序", () => {
  const html = renderMarkers({
    completedSteps: 2,
    totalSteps: 5,
    armedWatcherCount: 3,
    toolWhitelistCount: 1,
  });
  const progress = html.indexOf("2/5");
  const watchers = html.indexOf("有 3 个挂起等待项");
  const whitelist = html.indexOf("本卡片已临时放行 1 项工具白名单");
  assert.ok(
    progress >= 0 && watchers > progress && whitelist > watchers,
    `标记顺序不符合预期: ${html}`,
  );
});
