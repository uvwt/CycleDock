import type {
  Card,
  CardKind,
  OverviewItemStatus,
  OverviewItemUrgency,
  ProjectOverview,
} from "../../shared/api/types";

/** 工作台分组：全部 + 概要事实状态 + 例行正常（折叠区）。 */
export type WorkbenchGroupId = "all" | OverviewItemStatus | "routine";

export const WORKBENCH_ITEM_GROUPS: OverviewItemStatus[] = [
  "critical",
  "pending",
  "review",
  "warning",
  "new_reply",
];

export type WorkbenchEntry = {
  key: string;
  group: Exclude<WorkbenchGroupId, "all">;
  title: string;
  nextStep: string;
  cardID: string;
  cardKind: CardKind;
  messageEventID: string;
  aiRefined: boolean;
  urgency: OverviewItemUrgency | "";
  updatedAt: string;
  attemptStatus: string;
  attemptStartedAt: string;
  pendingApprovals: number;
  health: string;
  note: string;
};

function entryFromCard(card: Card | undefined) {
  return {
    updatedAt: card?.updated_at || "",
    attemptStatus: card?.current_attempt_status || "",
    attemptStartedAt: card?.current_attempt_started_at || "",
    pendingApprovals: card?.pending_tool_approval_count || 0,
    health: card?.health || "",
  };
}

/**
 * 把程序核实的概要事实与卡片列表（真实执行状态）合并成工作台条目。
 * 分组以概要事实为准：已在事实里的卡片不再重复进入例行区，避免同一件事算两遍；
 * 运行中/待审批等状态只作为随行元数据展示，不伪造数量。
 */
export function buildWorkbenchEntries(
  overview: ProjectOverview | undefined,
  cards: Card[] | undefined,
): WorkbenchEntry[] {
  if (!overview) return [];
  const cardsByID = new Map<string, Card>();
  for (const card of cards || []) cardsByID.set(card.id, card);

  const entries: WorkbenchEntry[] = [];
  const claimed = new Set<string>();
  for (const item of overview.items) {
    const card = cardsByID.get(item.card_id);
    if (item.card_id) claimed.add(item.card_id);
    entries.push({
      key: item.key,
      group: item.status,
      title: item.title.trim() || card?.title?.trim() || "未命名事项",
      nextStep: item.next_step.trim(),
      cardID: item.card_id,
      cardKind: item.card_kind,
      messageEventID: item.message_event_id || "",
      aiRefined: item.ai_refined,
      urgency: item.urgency,
      note: "",
      ...entryFromCard(card),
    });
  }

  const notesByCard = new Map<string, { cardKind: CardKind; title: string; note: string }>();
  for (const note of overview.routine.notes) {
    if (!note.card_id || notesByCard.has(note.card_id)) continue;
    notesByCard.set(note.card_id, {
      cardKind: note.card_kind,
      title: note.title,
      note: note.note,
    });
  }

  const routineByCard = new Map<string, WorkbenchEntry>();
  for (const healthy of overview.routine.healthy_ongoings) {
    if (!healthy.card_id || claimed.has(healthy.card_id) || routineByCard.has(healthy.card_id)) {
      continue;
    }
    const card = cardsByID.get(healthy.card_id);
    const note = notesByCard.get(healthy.card_id);
    routineByCard.set(healthy.card_id, {
      key: `routine:${healthy.card_id}`,
      group: "routine",
      title: healthy.title.trim() || card?.title?.trim() || "未命名定时任务",
      nextStep: "",
      cardID: healthy.card_id,
      cardKind: "ongoing",
      messageEventID: "",
      aiRefined: false,
      urgency: "",
      note: note?.note || "",
      ...entryFromCard(card),
    });
  }
  for (const [cardID, note] of notesByCard) {
    if (claimed.has(cardID) || routineByCard.has(cardID)) continue;
    const card = cardsByID.get(cardID);
    routineByCard.set(cardID, {
      key: `routine:${cardID}`,
      group: "routine",
      title: note.title.trim() || card?.title?.trim() || "未命名卡片",
      nextStep: "",
      cardID,
      cardKind: note.cardKind,
      messageEventID: "",
      aiRefined: true,
      urgency: "",
      note: note.note,
      ...entryFromCard(card),
    });
  }
  for (const entry of routineByCard.values()) entries.push(entry);
  return entries;
}

export function workbenchGroupCounts(
  entries: WorkbenchEntry[],
): Record<WorkbenchGroupId, number> {
  const counts: Record<WorkbenchGroupId, number> = {
    all: 0,
    critical: 0,
    pending: 0,
    review: 0,
    warning: 0,
    new_reply: 0,
    routine: 0,
  };
  for (const entry of entries) {
    if (entry.group !== "routine") counts.all += 1;
    counts[entry.group] += 1;
  }
  return counts;
}

export function filterWorkbenchEntries(
  entries: WorkbenchEntry[],
  group: WorkbenchGroupId,
  query: string,
): WorkbenchEntry[] {
  const keyword = query.trim().toLowerCase();
  return entries.filter((entry) => {
    // “需要我处理”= 所有非例行的概要事实；例行正常单独成组，互不重复计数。
    if (group === "all") {
      if (entry.group === "routine") return false;
    } else if (entry.group !== group) {
      return false;
    }
    if (!keyword) return true;
    return `${entry.title} ${entry.nextStep} ${entry.note}`
      .toLowerCase()
      .includes(keyword);
  });
}

/** 真实执行状态文案：只认 current_attempt_status，不把 working 当成运行中。 */
export function attemptStatusLabel(status: string): string {
  if (status === "running") return "运行中";
  if (status === "queued") return "排队中";
  return "";
}
