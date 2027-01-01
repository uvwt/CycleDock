import type { DeviceTarget } from "../../shared/api/types";

// 新建讨论草稿按项目 ID 分键存放；任何写回只落在调用方自己的项目键上。
export const COMPOSER_DRAFT_STORAGE_KEY = "cycledock.new-discussion.drafts.v2";

export type SavedDraft = {
  content: string;
  attachmentIDs?: string[];
  deviceTarget?: DeviceTarget | null;
  preferredModelRouteID?: string;
  pendingCardID?: string;
  idempotencyKey?: string;
};

type DraftStorage = Pick<Storage, "getItem" | "setItem">;

function defaultStorage(): DraftStorage | undefined {
  try {
    return typeof window === "undefined" ? undefined : window.localStorage;
  } catch {
    // 隐私模式等场景下访问 localStorage 会抛错，当作不可用处理。
    return undefined;
  }
}

function readDraftMap(storage?: DraftStorage): Record<string, SavedDraft> {
  try {
    const raw = storage?.getItem(COMPOSER_DRAFT_STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as Record<string, SavedDraft>;
    return parsed && typeof parsed === "object" ? parsed : {};
  } catch {
    return {};
  }
}

export function readComposerDraft(
  projectID: string,
  storage: DraftStorage | undefined = defaultStorage(),
): SavedDraft {
  if (!projectID) return { content: "" };
  return readDraftMap(storage)[projectID] || { content: "" };
}

/**
 * 空草稿（既无正文也无待发送卡片）只删除本项目的键，不留空壳；
 * 待发送草稿即使正文为空也必须保留，避免切页后丢失在途创建。
 */
export function writeComposerDraft(
  projectID: string,
  draft?: SavedDraft,
  storage: DraftStorage | undefined = defaultStorage(),
): void {
  if (!projectID) return;
  try {
    const drafts = readDraftMap(storage);
    if (draft?.content || draft?.pendingCardID) {
      drafts[projectID] = draft;
    } else {
      delete drafts[projectID];
    }
    storage?.setItem(COMPOSER_DRAFT_STORAGE_KEY, JSON.stringify(drafts));
  } catch {
    // Storage 不可用时仍保留当前组件内存状态，不阻断创建讨论。
  }
}

/**
 * 组件实例只认首次挂载的项目。概览页在 /overview/:projectID 间原地导航时，
 * 调用方用 key={projectID} 强制重新挂载；万一没有重新挂载，这里返回 null，
 * 宁可这一轮不写草稿，也不要把 A 的内容写进 B 的草稿槽。
 */
export function draftWriteProjectID(
  mountedProjectID: string,
  currentProjectID: string,
): string | null {
  return mountedProjectID === currentProjectID ? currentProjectID : null;
}
