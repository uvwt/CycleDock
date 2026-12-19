import type { TurnOrigin } from "../../shared/api/types";

const machineSources = new Set(["trigger", "system"]);

// 「本轮触发」是否有可说的事实：机器触发的来源标签本身不算信息，
// 没有类别、摘要和关联任务时就整块不渲染，避免只留一个时间戳的空壳。
export function hasTurnOriginDetail(origin: TurnOrigin): boolean {
  // 人类发言与定时执行的来源标签就是这条事实本身，不算空壳。
  if (!machineSources.has(origin.source)) return true;
  return !!origin.kind || !!origin.content || !!origin.card_id;
}
