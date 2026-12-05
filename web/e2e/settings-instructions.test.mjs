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

const { builtinAgentSummary, instructionsEntryHint } =
  await server.ssrLoadModule("/src/features/settings/instructions-summary.ts");
const { i18n } = await server.ssrLoadModule("/src/shared/preferences.ts");
const { default: SettingsPage } = await server.ssrLoadModule(
  "/src/features/settings/SettingsPage.tsx",
);
const { keys: queryKeys } = await server.ssrLoadModule("/src/app/query.ts");

const queryClient = new QueryClient();

function renderModelsSettings() {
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

test("内置 Agent 首屏说明跟着开关状态走，四个分支都指向「谁来认领」", () => {
  assert.equal(
    builtinAgentSummary({
      workspaceEnabled: true,
      runtimeEnabled: true,
      hasEnabledRoute: true,
    }),
    "开启后自动处理任务；关闭后由外部 MCP 客户端认领。",
  );
  assert.match(
    builtinAgentSummary({
      workspaceEnabled: false,
      runtimeEnabled: true,
      hasEnabledRoute: true,
    }),
    /外部 MCP 客户端认领/,
  );
  assert.match(
    builtinAgentSummary({
      workspaceEnabled: true,
      runtimeEnabled: false,
      hasEnabledRoute: true,
    }),
    /当前部署已关闭/,
  );
  assert.match(
    builtinAgentSummary({
      workspaceEnabled: true,
      runtimeEnabled: true,
      hasEnabledRoute: false,
    }),
    /还没有启用的模型路由/,
  );
});

test("全局指令入口是固定用途说明，不随内容变化，中英文都走 i18n", () => {
  // 固定一句，不含任何已保存指令、草稿或首行预览的占位
  assert.equal(
    instructionsEntryHint,
    "为内置 Cycle Agent 设置通用指令，例如回复风格和工作偏好。",
  );

  // 中文用原文 key 兜底（zh 资源为空），英文由 en 字典映射
  assert.equal(i18n.t(instructionsEntryHint, { lng: "zh" }), instructionsEntryHint);
  assert.equal(
    i18n.t(instructionsEntryHint, { lng: "en" }),
    "Set general instructions for the built-in Cycle Agent, such as reply style and work preferences.",
  );
});

test("模型服务首屏有全局指令入口，内置 Agent 压成一行标题加状态开关", () => {
  try {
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
      routes: [
        {
          id: "route-1",
          enabled: true,
          provider_type: "openai_compatible",
          credential_id: "",
          provider_base_url: "",
          model: "gpt-x",
          api_key_env: "",
        },
      ],
      system_instructions: "始终用中文回复。\n给出代码时优先用 diff。",
    });

    const html = renderModelsSettings();

    // 全页只有一处全局指令入口：顶部固定用途说明 + 编辑按钮
    assert.equal((html.match(/data-testid="instructions-quick-entry"/g) || []).length, 1);
    assert.equal((html.match(/data-testid="instructions-quick-edit"/g) || []).length, 1);
    assert.match(html, /为内置 Cycle Agent 设置通用指令，例如回复风格和工作偏好。/);
    // 已保存指令不再出现在首屏任何位置（面板关闭时不渲染）
    assert.doesNotMatch(html, /始终用中文回复/);
    // 旧的页底编辑区、它自己的保存按钮和「全屏编辑」按钮都已移除
    assert.doesNotMatch(html, /保存全局指令/);
    assert.doesNotMatch(html, /全屏编辑/);
    assert.doesNotMatch(html, /始终使用中文回复、给出代码时优先使用 diff 格式/);
    // 面板关闭时不渲染第二份编辑区，说明文字也随面板一起收着
    assert.equal((html.match(/<textarea/g) || []).length, 0);
    assert.doesNotMatch(html, /在所有项目和对话中都会默认生效/);

    // 内置 Agent：只剩标题、一行简述和状态开关，可展开的「详情」区块与其说明整段移除
    assert.equal((html.match(/内置 Cycle Agent<\/h2>/g) || []).length, 1);
    assert.doesNotMatch(html, /启动内置 Cycle Agent<\/p>/);
    assert.doesNotMatch(html, /控制是否启动内置 Cycle Agent 自动认领并执行工作区任务/);
    assert.match(html, /开启后自动处理任务；关闭后由外部 MCP 客户端认领。/);
    // 认领范围与关闭后的影响不再单独展开说明，开关本身没有改动
    assert.doesNotMatch(html, /<details/);
    assert.doesNotMatch(html, /开启后，内置 Cycle Agent 会自动认领新消息、定时任务与监控触发/);
    assert.doesNotMatch(html, /关闭后不会认领待处理 Turn，也不会生成内置主动对话或讨论摘要/);
    assert.match(html, /aria-label="启动内置 Cycle Agent"/);
  } finally {
    queryClient.removeQueries({ queryKey: queryKeys.agent });
    queryClient.removeQueries({ queryKey: queryKeys.auth });
    queryClient.removeQueries({ queryKey: queryKeys.me });
  }
});

test("运行环境关闭内置 Agent 时，首屏说明写明部署已关闭且开关禁用", () => {
  try {
    queryClient.setQueryData(queryKeys.me, {
      email: "owner@example.com",
      role: "owner",
      workspace: { id: "ws-1", name: "Demo" },
    });
    queryClient.setQueryData(queryKeys.auth, []);
    queryClient.setQueryData(queryKeys.agent, {
      configured: true,
      builtin_agent_enabled: true,
      builtin_agent_runtime_enabled: false,
      routes: [],
      system_instructions: "",
    });

    const html = renderModelsSettings();

    assert.match(html, /当前部署已关闭，待处理 Turn 仅由外部 MCP 客户端认领。/);
    // 指令为空时入口仍是同一句用途说明
    assert.match(html, /为内置 Cycle Agent 设置通用指令，例如回复风格和工作偏好。/);
    assert.match(html, /部署已禁用/);
    assert.match(html, /data-disabled|disabled=""/);
    // 部署级关闭原本只在「详情」里提示环境变量，该区块移除后不再出现
    assert.doesNotMatch(html, /<details/);
    assert.doesNotMatch(html, /CYCLEDOCK_BUILTIN_AGENT_ENABLED=false/);
  } finally {
    queryClient.removeQueries({ queryKey: queryKeys.agent });
    queryClient.removeQueries({ queryKey: queryKeys.auth });
    queryClient.removeQueries({ queryKey: queryKeys.me });
  }
});
