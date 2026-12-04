import { useQuery } from "@tanstack/react-query";
import { api } from "../../shared/api/client";
import type { AgentStatus } from "../../shared/api/types";
import { keys } from "../../app/query";

// 工作区/部署级或当前卡片关闭内置 Cycle Agent 后，用户仍应能向卡片发送消息以排队等待外部 MCP 客户端认领。
export function canSendWithAgentStatus(
  data?: AgentStatus,
  cardBuiltInEnabled?: boolean,
): boolean {
  if (cardBuiltInEnabled === false) return true;
  if (!data) return false;
  return data.model_configured === true || data.builtin_agent_enabled === false;
}

export function useAgentStatus() {
  return useQuery({
    queryKey: keys.agentStatus,
    queryFn: api.agentStatus,
    // 仅在启用内置 Agent 且尚未配置模型时轮询等待配置完成；关闭内置 Agent 或模型已就绪后停止轮询。
    refetchInterval: (query) =>
      canSendWithAgentStatus(query.state.data) ? false : 5000,
  });
}
