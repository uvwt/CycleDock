// 思考强度下拉只按该模型自己的能力显示：有证据才出现档位，没有证据就提示不支持。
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

await server.ssrLoadModule("/src/shared/preferences.ts");
const { default: SettingsPage } = await server.ssrLoadModule(
  "/src/features/settings/SettingsPage.tsx",
);
const { keys: queryKeys } = await server.ssrLoadModule("/src/app/query.ts");

const CPA_LEVELS = ["low", "medium", "high", "xhigh", "max"];

function route(overrides) {
  return {
    id: overrides.id,
    enabled: true,
    provider_type: "openai_compatible",
    credential_id: "",
    api_credential_id: "00000000-0000-4000-8000-000000000201",
    api_credential_name: "cpa.example.com",
    provider_base_url: "https://cpa.example.com/v1",
    api_key_env: "CYCLEDOCK_MODEL_API_KEY",
    api_key_configured: true,
    ...overrides,
  };
}

function renderSettings(routes) {
  const queryClient = new QueryClient();
  queryClient.setQueryData(queryKeys.me, {
    email: "owner@example.com",
    role: "owner",
    workspace: { id: "ws-1", name: "Demo" },
  });
  queryClient.setQueryData(queryKeys.auth, []);
  queryClient.setQueryData(queryKeys.agent, {
    configured: true,
    builtin_agent_enabled: true,
    builtin_agent_runtime_enabled: true,
    routes,
    system_instructions: "",
  });
  return renderStatic(
    createElement(
      MemoryRouter,
      { initialEntries: ["/settings/models"] },
      createElement(
        QueryClientProvider,
        { client: queryClient },
        createElement(SettingsPage, { role: "owner" }),
      ),
    ),
  );
}

test("已确认能力的模型显示思考强度下拉，档位来自能力声明而不是固定一组值", () => {
  const html = renderSettings([
    route({
      id: "route-cpa",
      model: "gpt-6.3-astra",
      reasoning_levels: CPA_LEVELS,
      reasoning_levels_source: "builtin",
      reasoning_effort: "high",
    }),
  ]);

  assert.match(html, /aria-label="思考强度"/);
  assert.match(html, /data-testid="reasoning-effort-select"/);
  // 默认项一定存在，未选择档位时不会悄悄下发 medium
  assert.match(html, /<option value="">跟随模型默认<\/option>/);
  for (const label of ["低", "中", "高", "很高", "最高"]) {
    assert.match(html, new RegExp(`<option[^>]*>${label}</option>`));
  }
  // 只出现这套能力声明的档位，没有把别的提供方档位拼进来
  assert.doesNotMatch(html, /data-testid="reasoning-effort-unsupported"/);
});

test("能力声明不同时只显示该模型自己的档位", () => {
  const html = renderSettings([
    route({
      id: "route-few",
      model: "gpt-x",
      reasoning_levels: ["low", "high"],
      reasoning_levels_source: "provider",
    }),
  ]);

  assert.match(html, /data-testid="reasoning-effort-select"/);
  assert.match(html, /<option[^>]*>低<\/option>/);
  assert.match(html, /<option[^>]*>高<\/option>/);
  // 未声明的档位不外推
  assert.doesNotMatch(html, /<option[^>]*>很高<\/option>/);
  assert.doesNotMatch(html, /<option[^>]*>最高<\/option>/);
});

test("没有能力证据的模型不下发档位控件，明确提示不支持并保留手填模型名", () => {
  const html = renderSettings([
    route({ id: "route-plain", model: "example-model" }),
  ]);

  assert.doesNotMatch(html, /data-testid="reasoning-effort-select"/);
  assert.match(html, /data-testid="reasoning-effort-unsupported"/);
  assert.match(html, /档位:不支持/);
});

test("多路由各看各的能力，档位不串到相邻路由", () => {
  const html = renderSettings([
    route({
      id: "route-cpa",
      model: "gpt-6.3-astra",
      reasoning_levels: CPA_LEVELS,
      reasoning_levels_source: "builtin",
      reasoning_effort: "high",
    }),
    route({
      id: "route-plain",
      model: "example-model",
      api_credential_id: "00000000-0000-4000-8000-000000000202",
      api_credential_name: "other.example.com",
      provider_base_url: "https://other.example.com/v1",
    }),
  ]);

  const selects = html.match(/data-testid="reasoning-effort-select"/g) || [];
  const unsupported =
    html.match(/data-testid="reasoning-effort-unsupported"/g) || [];
  assert.equal(selects.length, 1);
  assert.equal(unsupported.length, 1);
});
