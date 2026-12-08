import test, { after } from "node:test";
import assert from "node:assert/strict";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createElement } from "react";
import { renderToStaticMarkup as renderStatic } from "react-dom/server";
import { readFileSync } from "node:fs";
import { createServer } from "vite";

const server = await createServer({
  server: { middlewareMode: true, hmr: false },
  appType: "custom",
});
after(() => server.close());

await server.ssrLoadModule("/src/shared/preferences.ts");
const { CheckinCriteriaEditor } = await server.ssrLoadModule(
  "/src/features/cards/CheckinCriteriaEditor.tsx",
);

const queryClient = new QueryClient();

function renderEditor(card) {
  return renderStatic(
    createElement(
      QueryClientProvider,
      { client: queryClient },
      createElement(CheckinCriteriaEditor, { card }),
    ),
  );
}

function ongoingCard(overrides = {}) {
  return {
    id: "ongoing-1",
    project_id: "project-1",
    kind: "ongoing",
    title: "每天检查服务器健康",
    description: "CPU、内存、容器运行状态",
    ongoing_state: "active",
    health: "healthy",
    created_at: "2026-11-22T08:00:00Z",
    updated_at: "2026-11-22T08:00:00Z",
    ...overrides,
  };
}

test("默认展示状态不渲染任何表单控件，修改时只有一个自然语言文本框", () => {
  const html = renderEditor(ongoingCard({ checkin_criteria: "能取到信息就算健康。" }));
  assert.match(html, /巡检判定条件/);
  // 默认是可查看的只读展示，不摆出表单。
  assert.equal((html.match(/<textarea/g) || []).length, 0);
  assert.doesNotMatch(html, /<input/);
  assert.doesNotMatch(html, /<select/);

  // 组件源码本身只声明一个文本框，没有任何信号/阈值/证据/等级结构。
  const source = readFileSync(
    new URL("../src/features/cards/CheckinCriteriaEditor.tsx", import.meta.url),
    "utf8",
  );
  assert.equal((source.match(/<textarea/g) || []).length, 1);
  assert.doesNotMatch(source, /<input/);
  assert.doesNotMatch(source, /<select/);

  // 去掉注释后再检查，避免把「不提供阈值表单」这类说明文字误判成表单字段。
  const markup = source.replace(/\/\*[\s\S]*?\*\//g, "").replace(/^\s*\/\/.*$/gm, "");
  for (const banned of ["阈值", "证据", "等级", "信号"]) {
    assert.doesNotMatch(markup, new RegExp(banned), `不应出现结构化字段 ${banned}`);
  }
});

test("已保存的判定条件直接回显，并可进入修改状态", () => {
  const html = renderEditor(
    ongoingCard({ checkin_criteria: "能取到信息就算健康，没发现好价不算异常。" }),
  );
  assert.match(html, /能取到信息就算健康，没发现好价不算异常。/);
  assert.match(html, /修改/);
});

test("未配置的旧卡显示未配置并沿用现有巡检行为", () => {
  const html = renderEditor(ongoingCard({ checkin_criteria: null }));
  assert.match(html, /未配置/);
  assert.match(html, /沿用现有巡检行为/);
});

test("远程通道托管的卡把判定条件降为只读", () => {
  const html = renderEditor(
    ongoingCard({
      checkin_criteria: "取不到数据才算异常。",
      managed_by_remote_channel_id: "channel-1",
      managed_by_remote_channel_name: "Telegram",
    }),
  );
  assert.match(html, /由远程通道托管，只读/);
  assert.doesNotMatch(html, /补充/);
});
