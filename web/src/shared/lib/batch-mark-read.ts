/**
 * 批量标已读的纯逻辑：去重快照、按后端单批上限分片、顺序执行并如实汇总结果。
 *
 * 后端 `POST /api/v1/projects/{projectID}/cards/read` 单次最多接受 200 张卡片
 * （超过会整批拒绝）。共享的批量已读入口原先逐卡发请求，能处理任意数量；
 * 改走单次接口后必须由前端分批，否则超过上限的分组会整批失败。
 *
 * 这里刻意不依赖 React / Query，方便逻辑测试直接覆盖 200/201 边界、
 * 中途失败与重试；真正的缓存回滚与重新同步留在 `useCardReadState` 里做。
 */

/** 与后端 `maxBulkMarkReadCards` 保持一致的单批上限。 */
export const BATCH_MARK_READ_LIMIT = 200;

export interface BatchMarkReadChunkResponse {
  updated_count: number;
  updated_card_ids?: readonly string[];
}

export interface BatchMarkReadOutcome {
  /** empty=没有候选；success=全部分片都被服务端接受；partial=前几片成功、后续失败或未发送；failed=第一片就失败。 */
  status: "empty" | "success" | "partial" | "failed";
  /** 去重后的快照总数。 */
  totalCount: number;
  /** 服务端各成功分片返回的 updated_count 之和（真正发生变化的卡片数）。 */
  updatedCount: number;
  /** 失败分片里的卡片数（该片请求报错，服务端是否已提交以重新同步为准）。 */
  failedCount: number;
  /** 因前面失败而从未发送的分片里的卡片数。 */
  pendingCount: number;
  /** 已被服务端接受的分片里的卡片 ID（按快照顺序）。 */
  succeededIDs: string[];
  /** 请求报错的那个分片里的卡片 ID。 */
  failedIDs: string[];
  /** 还没轮到、没有发送的分片里的卡片 ID。 */
  pendingIDs: string[];
  /** 实际发出的请求数。 */
  requestCount: number;
}

/**
 * 对调用方传入的卡片 ID 做去重快照：去掉空值与重复项，保持原有顺序。
 * 快照之后不再读取外部列表，避免分批过程中列表变化导致重复或遗漏。
 */
export function normalizeBatchMarkReadIDs(cardIDs: readonly string[]): string[] {
  const seen = new Set<string>();
  const snapshot: string[] = [];
  for (const raw of cardIDs) {
    if (typeof raw !== "string") continue;
    const id = raw.trim();
    if (!id || seen.has(id)) continue;
    seen.add(id);
    snapshot.push(id);
  }
  return snapshot;
}

/**
 * 把候选 ID 切成不超过上限的分片；不超过上限时只返回一片，调用方仍只发一次请求。
 */
export function planBatchMarkReadChunks(
  cardIDs: readonly string[],
  limit: number = BATCH_MARK_READ_LIMIT,
): string[][] {
  const snapshot = normalizeBatchMarkReadIDs(cardIDs);
  const size = Math.max(1, Math.floor(limit));
  const chunks: string[][] = [];
  for (let index = 0; index < snapshot.length; index += size) {
    chunks.push(snapshot.slice(index, index + size));
  }
  return chunks;
}

function readUpdatedCount(result: BatchMarkReadChunkResponse | undefined): number {
  const count = result?.updated_count;
  if (typeof count !== "number" || !Number.isFinite(count) || count < 0) return 0;
  return Math.floor(count);
}

/**
 * 按快照顺序逐片执行，任何一片失败就停下：不再向后续分片发请求，
 * 已成功的分片保留在 succeededIDs 中供调用方保留已读状态，失败片与未发送片分别标出，
 * 让界面能准确展示「成功 / 失败 / 未处理」三类数量，并重新同步服务端状态。
 */
export async function runBatchMarkRead(
  cardIDs: readonly string[],
  markChunk: (chunkIDs: readonly string[]) => Promise<BatchMarkReadChunkResponse>,
): Promise<BatchMarkReadOutcome> {
  const chunks = planBatchMarkReadChunks(cardIDs);
  const totalCount = chunks.reduce((sum, chunk) => sum + chunk.length, 0);
  const outcome: BatchMarkReadOutcome = {
    status: totalCount === 0 ? "empty" : "success",
    totalCount,
    updatedCount: 0,
    failedCount: 0,
    pendingCount: 0,
    succeededIDs: [],
    failedIDs: [],
    pendingIDs: [],
    requestCount: 0,
  };
  if (totalCount === 0) return outcome;

  for (let index = 0; index < chunks.length; index += 1) {
    const chunk = chunks[index];
    outcome.requestCount += 1;
    try {
      const result = await markChunk(chunk);
      outcome.updatedCount += readUpdatedCount(result);
      outcome.succeededIDs.push(...chunk);
    } catch {
      outcome.failedIDs.push(...chunk);
      for (const rest of chunks.slice(index + 1)) {
        outcome.pendingIDs.push(...rest);
      }
      outcome.failedCount = outcome.failedIDs.length;
      outcome.pendingCount = outcome.pendingIDs.length;
      outcome.status = index === 0 ? "failed" : "partial";
      return outcome;
    }
  }
  return outcome;
}
