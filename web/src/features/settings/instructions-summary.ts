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

/** 全局指令未设置时，首屏入口显示这句提示而不是空白。 */
export const emptyInstructionsHint = "尚未设置，编辑后在所有项目和对话中默认生效。";

/**
 * 全局指令的一行预览：取第一段非空文本并截断。
 *
 * 首屏入口只占一行，预览超长会把入口撑高，所以这里主动截断而不是交给 CSS。
 */
export function instructionsPreview(value: string, maxLength = 60): string {
  const firstLine =
    value
      .split(/\r?\n/)
      .map((line) => line.trim())
      .find((line) => line.length > 0) ?? "";
  if (!firstLine) return emptyInstructionsHint;
  return firstLine.length > maxLength
    ? `${firstLine.slice(0, maxLength)}…`
    : firstLine;
}
