// 首页口径：CycleDock 默认落在新建会话输入界面（`/chat` 的 ChatHome），
// 概要不是默认首页，只通过显式 `/overview`（及 `/overview/:projectID`）手动进入。
// 这样默认首页、未知路径、通知深链回落和「点击回首页」共用同一份判断，
// 不会出现某一处仍把概要当默认落地的情况。

export const HOME_PATH = "/chat";

/** 首页带上当前项目，避免新建会话落到别的项目；不带任何具体 Card。 */
export function homePath(projectID: string): string {
  return projectID
    ? `${HOME_PATH}?project=${encodeURIComponent(projectID)}`
    : HOME_PATH;
}

/**
 * 点击 logo 时的分区重置目标：概要是独立显式分区，留在概要；
 * 其余分区仍重置到自己的列表页，聊天区（含会话详情）回到新建会话首页。
 */
export function resetPathForPathname(
  pathname: string,
  projectID: string,
): string {
  if (pathname.startsWith("/overview")) {
    return projectID
      ? `/overview/${encodeURIComponent(projectID)}`
      : "/overview";
  }
  if (pathname.startsWith("/board") || pathname.startsWith("/cards/")) {
    return projectID ? `/board/${encodeURIComponent(projectID)}` : "/board";
  }
  if (pathname.startsWith("/plans")) {
    return projectID ? `/plans/${encodeURIComponent(projectID)}` : "/plans";
  }
  if (pathname.startsWith("/activity")) {
    return projectID
      ? `/activity/${encodeURIComponent(projectID)}`
      : "/activity";
  }
  if (pathname.startsWith("/nexusdock")) {
    return "/nexusdock";
  }
  if (pathname.startsWith("/settings")) {
    return "/settings/general";
  }
  return homePath(projectID);
}
