/**
 * 输入框选择器与发送侧共用的「本句话带哪个档位」规则。
 *
 * 选择器的保存是异步的：慢网下「选完立刻发送」会读到上一个已落库的值，
 * 于是这一条消息用的还是旧档位。让发言显式带上当前选择，后端按它入队，
 * 界面显示和实际请求就不会再错位。
 *
 * - 返回空字符串表示「跟随路由默认」，这是一次显式清空，而不是没带；
 * - 只有当前模型确实列得出的档位才继续携带，否则交回后端按卡片已存值处理，
 *   避免模型换到不支持该档位的路由后整条消息被拒；
 * - 返回 undefined 表示本次不携带，交给后端按已有会话覆盖处理。
 */
export function carriedReasoningEffort(
  selection: string | undefined,
  levels: string[] | undefined,
): string | undefined {
  const current = (selection ?? "").trim();
  if (current === "") return "";
  return levels?.includes(current) ? current : undefined;
}
