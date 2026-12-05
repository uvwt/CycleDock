export type BuiltInAgentState = {
  /** 工作区开关本身是否开启。 */
  workspaceEnabled: boolean;
  /** 服务端环境变量是否允许内置 Agent 运行。 */
  runtimeEnabled: boolean;
  /** 是否已经启用至少一条模型路由。 */
  hasEnabledRoute: boolean;
};

/**
 * 内置 Cycle Agent 的一行说明。
 *
 * 设置页首屏只留这一句，认领范围、关闭后的影响、部署环境变量等细节收进可展开区，
 * 避免同一个开关既有一层标题又有一层小标题、配两段说明。
 */
export function builtinAgentSummary({
  workspaceEnabled,
  runtimeEnabled,
  hasEnabledRoute,
}: BuiltInAgentState): string {
  if (!runtimeEnabled) {
    return "当前部署已关闭，待处理 Turn 仅由外部 MCP 客户端认领。";
  }
  if (!workspaceEnabled) {
    return "待处理 Turn 由外部 MCP 客户端认领；开启后由内置 Agent 自动处理。";
  }
  if (!hasEnabledRoute) {
    return "已开启，但还没有启用的模型路由，暂时无法执行任务。";
  }
  return "开启后自动处理任务；关闭后由外部 MCP 客户端认领。";
}

/**
 * 设置页顶部「全局指令」入口的固定用途说明。
 *
 * 入口只说明这一项是干什么用的，不展示已保存指令、草稿或首行预览：空白和有内容都显示同一句，
 * 避免一处入口随内容变长、也避免把用户指令当作界面文案泄漏到首屏。
 * 这里放中文原文，作为 i18next 的 key（项目里 zh 资源为空、en 字典按中文 key 映射英文）。
 */
export const instructionsEntryHint =
  "为内置 Cycle Agent 设置通用指令，例如回复风格和工作偏好。";

