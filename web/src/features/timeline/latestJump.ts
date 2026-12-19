/**
 * 底部跳转入口的可见性：同一时刻只给一个，不再让两个入口同屏叠在右下角。
 *
 * - 离开底部（用户在翻看历史）时只显示居中的纯图标向下箭头：哪怕上方有未读、
 *   下方又来了新消息，也保持这一个入口，不消失、不被未读浮标替换。
 * - 贴底时箭头隐藏；此时若上方仍有未读锚点，再单独显示「查看未读 N 条消息」，
 *   保留原有未读回看能力。
 */
export function resolveScrollAffordances(params: {
  nearBottom: boolean;
  unreadPillVisible: boolean;
}): { showLatestJump: boolean; showUnreadPill: boolean } {
  return {
    showLatestJump: !params.nearBottom,
    showUnreadPill: params.nearBottom && params.unreadPillVisible,
  };
}
