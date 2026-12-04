// 输入框模型选择必须只反映目标会话自己的覆盖：切到别的讨论后，
// 不能把上一个讨论刚选过的模型显示出来，也不能因为服务端「字段缺失」而沿用别人的选择。
import test, { after } from "node:test";
import assert from "node:assert/strict";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createElement } from "react";
import { renderToStaticMarkup as renderStatic } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true },
  appType: "custom",
});
after(() => server.close());

// 初始化 i18next，保证 SSR 里的 t() 与真实浏览器使用同一份文案。
await server.ssrLoadModule("/src/shared/preferences.ts");

const { ModelMenu } = await server.ssrLoadModule(
  "/src/features/models/ModelMenu.tsx",
);
const { TooltipProvider } = await server.ssrLoadModule(
  "/src/shared/ui/tooltip.tsx",
);
const { keys } = await server.ssrLoadModule("/src/app/query.ts");

const ROUTE_MODEL_A = "model-a";
const ROUTE_MODEL_B = "model-b";
const ROUTE_ID_A = "00000000-0000-4000-8000-00000000000a";
const ROUTE_ID_B = "00000000-0000-4000-8000-00000000000b";

function renderMenus(menus) {
  const queryClient = new QueryClient();
  queryClient.setQueryData(keys.me, {
    role: "owner",
    workspace: { id: "ws-1", name: "演示空间" },
  });
  queryClient.setQueryData(keys.agent, {
    configured: true,
    system_instructions: "",
    routes: [
      {
        id: ROUTE_ID_A,
        enabled: true,
        provider_type: "openai_compatible",
        model: ROUTE_MODEL_A,
      },
      {
        id: ROUTE_ID_B,
        enabled: true,
        provider_type: "openai_compatible",
        model: ROUTE_MODEL_B,
      },
    ],
  });
  return renderStatic(
    createElement(
      MemoryRouter,
      null,
      createElement(
        QueryClientProvider,
        { client: queryClient },
        createElement(TooltipProvider, null, ...menus),
      ),
    ),
  );
}

// 读出每个模型菜单触发按钮上显示的当前选择。
function triggerLabels(markup) {
  const labels = [];
  let cursor = markup.indexOf('aria-label="选择模型"');
  while (cursor !== -1) {
    // 跳过触发按钮自身的属性，只取按钮内显示的文字。
    const tagEnd = markup.indexOf(">", cursor) + 1;
    const end = markup.indexOf("</button>", tagEnd);
    labels.push(
      markup
        .slice(tagEnd, end)
        .replace(/<[^>]*>/g, "")
        .replace(/\s+/g, " ")
        .trim(),
    );
    cursor = markup.indexOf('aria-label="选择模型"', end);
  }
  return labels;
}

test("模型菜单只显示传入的会话选择，无覆盖时回到默认状态", () => {
  const [followDefault, pinned] = triggerLabels(
    renderMenus([
      createElement(ModelMenu, {
        key: "card-b",
        cardID: "card-b",
        selectedRouteId: null,
      }),
      createElement(ModelMenu, {
        key: "card-a",
        cardID: "card-a",
        selectedRouteId: ROUTE_ID_A,
      }),
    ]),
  );

  assert.equal(followDefault, "默认模型");
  assert.equal(pinned, ROUTE_MODEL_A);
});

test("同一页面里两个会话互不沿用对方的模型选择", () => {
  // card-b 从未设置过模型：服务端不会返回 preferred_model_route_id 字段。
  // 旧实现会在这里回落到「上一次别的会话选过的模型」，必须始终显示默认状态。
  const markup = renderMenus([
    createElement(ModelMenu, {
      key: "card-a",
      cardID: "card-a",
      selectedRouteId: ROUTE_ID_A,
    }),
    createElement(ModelMenu, {
      key: "card-b",
      cardID: "card-b",
      selectedRouteId: undefined,
    }),
  ]);

  assert.deepEqual(triggerLabels(markup), [ROUTE_MODEL_A, "默认模型"]);
});

test("切换会话后不会把上一个会话的选择带进第二个会话", () => {
  const [first, second] = triggerLabels(
    renderMenus([
      createElement(ModelMenu, {
        key: "card-a",
        cardID: "card-a",
        selectedRouteId: ROUTE_ID_B,
      }),
      createElement(ModelMenu, {
        key: "card-b",
        cardID: "card-b",
        selectedRouteId: null,
      }),
    ]),
  );

  assert.equal(first, ROUTE_MODEL_B);
  assert.equal(second, "默认模型");
});
