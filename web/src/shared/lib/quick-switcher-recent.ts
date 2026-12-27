import type { Card, RecentChat } from "../api/types";

/** 「最近」一行需要的定位信息：本人那条发言在 Timeline 里的事件 ID 与事件序号。 */
export type RecentChatFocus = {
  eventID: string;
  sequence: number;
  /** 只把已读游标推进到该人工回复序号，避免误清之后到达的自动消息。 */
  readThroughSequence?: number;
};

/**
 * 把接口返回的本人发言按卡片归并。
 * 服务端已经保证每个会话只有一条（本人最后一条可见消息），这里仍按时间取最新，
 * 避免缓存里出现同卡多条时由列表顺序决定预览。
 */
export function buildRecentChatMap(
  chats: RecentChat[] | undefined,
): Map<string, RecentChat> {
  const map = new Map<string, RecentChat>();
  for (const chat of chats || []) {
    const existing = map.get(chat.card_id);
    if (!existing || chat.occurred_at.localeCompare(existing.occurred_at) > 0) {
      map.set(chat.card_id, chat);
    }
  }
  return map;
}

/**
 * 在快速切换可见范围内排「最近」：
 * 只保留可见卡片中本人发过言的会话，按本人最后发言时间倒序，
 * 每个会话一行。排序与预览只认这条发言，不看卡片更新时间或最近访问。
 */
export function selectRecentChatCards(
  cards: Card[],
  chats: RecentChat[] | undefined,
): Card[] {
  const map = buildRecentChatMap(chats);
  const rows: { card: Card; occurredAt: string }[] = [];
  for (const card of cards) {
    const chat = map.get(card.id);
    if (chat) rows.push({ card, occurredAt: chat.occurred_at });
  }
  return rows
    .sort((a, b) => b.occurredAt.localeCompare(a.occurredAt))
    .map((row) => row.card);
}

/**
 * 点选「最近」要带回会话页的定位点。
 * 没有本人发言记录的卡片返回 null，此时按原有行为打开会话。
 */
export function buildRecentChatFocus(
  chat: RecentChat | undefined,
): RecentChatFocus | null {
  if (!chat) return null;
  return { eventID: chat.message_id, sequence: chat.sequence };
}
