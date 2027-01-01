import type { Card, CardKind } from "../api/types.ts";
import type { RecentChatFocus } from "./quick-switcher-recent";
import type { SwitcherTab } from "./quick-switcher-tabs";

// 卡片状态点：answering 绿色呼吸点、approval 橙色点、critical 红色点、warning 琥珀黄点、unread 蓝点。
// 同一张卡片同时满足多种状态时，按 实时运行 > 等待人工确认 > 巡检异常 > 巡检需留意 > 未读 优先展示。
export type CardVisualStatus =
  | "answering"
  | "approval"
  | "critical"
  | "warning"
  | "unread"
  | "idle";

// 焦点卡片的入选原因，按用户需要关注的紧急程度从高到低排列：
// 1. approval: 工具调用被安全守卫挂起，Agent 停在原地，只有人能放行或拒绝（穿透静音）
// 2. critical: 定时任务最新巡检为异常且未确认/未归档（穿透静音）
// 3. warning: 定时任务最新巡检为需留意且未确认/未归档（穿透静音）
// 4. answering: Agent 正在运行或排队执行中
// 5. unread: 有尚未阅读的新回复
// 6. review: Todo 已由 Agent 推进到待人工验收
// 7. pinned: 用户主动置顶的静默常驻卡片（未归档，穿透静音，紧接动态焦点之下保持常驻入口）
// 8. working: 其余处于进行中但暂无更高动态事件的 Todo
export type CardFocusReason =
  | "approval"
  | "critical"
  | "warning"
  | "answering"
  | "unread"
  | "review"
  | "pinned"
  | "working";

export type FocusSectionKey = "attention" | "pinned" | "working";

export interface FocusCardSection {
  key: FocusSectionKey;
  cards: Card[];
}

export interface FocusSummary {
  cards: Card[];
  approvalCount: number;
  criticalCount: number;
  warningCount: number;
  answeringCount: number;
  unreadCount: number;
  reviewCount: number;
  workingCount: number;
  pinnedCount: number;
  highestVisualStatus: CardVisualStatus;
}

type FocusCardFields = Pick<
  Card,
  | "kind"
  | "discussion_state"
  | "ongoing_state"
  | "health"
  | "current_attempt_status"
  | "current_attempt_turn_source"
  | "marked_unread"
  | "unread"
  | "unread_human_reply_event_id"
  | "unread_human_reply_sequence"
  | "pending_tool_approval_count"
  | "notifications_muted"
  | "pinned_at"
  | "checkin_disabled"
>;

export interface MutedHumanReplyFocus {
  eventID: string;
  sequence: number;
  readThroughSequence: number;
}

export interface CardFocusMessage {
  eventID: string;
  sequence: number;
  readThroughSequence?: number;
}

function isArchived(
  card: Pick<Card, "kind" | "discussion_state" | "ongoing_state">,
): boolean {
  return (
    (card.kind === "discussion" && card.discussion_state === "archived") ||
    (card.kind === "ongoing" && card.ongoing_state === "archived")
  );
}

// 挂起审批时 Attempt 已经结束，current_attempt_status 为空；
// 只能依赖后端列表摘要统计的未处理审批数量判断“等待人工确认”。
function hasPendingApproval(card: FocusCardFields): boolean {
  return (card.pending_tool_approval_count ?? 0) > 0 && !isArchived(card);
}

// 定时任务巡检报出异常（critical）或需留意（warning）且未归档时，需持续在焦点中提示；
// 人工点击「已确认」（health 变为 acknowledged）或下次巡检恢复 healthy 后自动退出。
function getOngoingAlertReason(
  card: FocusCardFields,
): "critical" | "warning" | null {
  if (card.kind !== "ongoing" || isArchived(card)) {
    return null;
  }
  // 关闭健康巡检后不再产生巡检结论：残留的旧 health 不能继续当现状提示异常/需留意。
  if (card.checkin_disabled === true) {
    return null;
  }
  if (card.health === "critical") return "critical";
  if (card.health === "warning") return "warning";
  return null;
}

// 免打扰卡的运行焦点只认当前 Attempt 的真实 running 且其 Turn 来源是人类操作
// （用户发消息或手动「立即执行」）；排队中、仅 Working/Active 或自动/系统/触发器启动都不算。
function hasMutedHumanRunning(card: FocusCardFields): boolean {
  return (
    card.current_attempt_status === "running" &&
    card.current_attempt_turn_source === "human"
  );
}

// 免打扰卡的未读焦点只认人工 Turn 产生、且仍在当前阅读游标之后的 Agent 回复。
// 自动定时、系统触发轮次的回复以及普通整卡未读都不能让免打扰卡因此进入焦点。
function hasMutedUnreadHumanReply(card: FocusCardFields): boolean {
  return (
    Boolean(card.unread_human_reply_event_id) &&
    (card.unread_human_reply_sequence ?? 0) > 0
  );
}

// 点击免打扰卡的人工回复未读焦点时，定位到那条人工轮次回复，并把已读上限锁定到同一序号。
export function buildMutedHumanReplyFocus(
  card: FocusCardFields,
): MutedHumanReplyFocus | null {
  if (!card.notifications_muted || !hasMutedUnreadHumanReply(card)) return null;
  const sequence = card.unread_human_reply_sequence ?? 0;
  const eventID = card.unread_human_reply_event_id ?? "";
  if (!eventID || sequence <= 0) return null;
  return { eventID, sequence, readThroughSequence: sequence };
}

// 定位意图由入口决定。同一张卡既有本人发言又有人工未读时，两种定位不能互相兜底。
export function resolveQuickSwitcherFocusMessage(
  tab: SwitcherTab,
  card: FocusCardFields & Pick<Card, "todo_state">,
  recentFocus: RecentChatFocus | null,
  isActive: boolean = false,
  activeAttemptStatus?: string,
): CardFocusMessage | undefined {
  if (tab === "recent") return recentFocus ?? undefined;
  if (tab !== "focus") return undefined;
  if (getCardFocusReason(card, isActive, activeAttemptStatus) !== "unread") {
    return undefined;
  }
  return buildMutedHumanReplyFocus(card) ?? undefined;
}

export function getCardVisualStatus(
  card: FocusCardFields,
  isActive: boolean = false,
  activeAttemptStatus?: string,
): CardVisualStatus {
  if (
    (isActive &&
      (activeAttemptStatus === "running" ||
        activeAttemptStatus === "queued")) ||
    card.current_attempt_status === "running" ||
    card.current_attempt_status === "queued"
  ) {
    return "answering";
  }

  // 等待确认是需要人处理的阻塞状态，正在查看该卡片时也不能被抑制。
  if (hasPendingApproval(card)) {
    return "approval";
  }

  // 定时任务的未确认巡检异常/需留意同理：只有显式确认或恢复正常后才消退。
  const ongoingAlert = getOngoingAlertReason(card);
  if (ongoingAlert) {
    return ongoingAlert;
  }

  // unread 由后端基于 message sequence + Human Source read cursor + marked_unread 计算；
  // 普通新消息在正在查看当前卡片时抑制蓝点，但若用户显式手动「标为未读」（marked_unread === true），
  // 即使当前仍停留在该卡片会话中，也必须保留未读蓝点与未读提示。
  if (card.marked_unread || (!isActive && card.unread)) {
    return "unread";
  }

  return "idle";
}

export function getCardFocusReason(
  card: FocusCardFields & Pick<Card, "todo_state">,
  isActive: boolean = false,
  activeAttemptStatus?: string,
): CardFocusReason | null {
  // 即使后台又有新 Turn 在运行或卡片已静音，挂起的安全守卫审批仍需人处理，所以优先豁免。
  if (hasPendingApproval(card)) {
    return "approval";
  }

  // 定时任务巡检异常/需留意同样穿透静音，避免免打扰巡检卡真出问题时被静默漏看。
  const ongoingAlert = getOngoingAlertReason(card);
  if (ongoingAlert) {
    return ongoingAlert;
  }

  // 已开启静音（关闭消息推送）的卡片视为免打扰，除待人工审批与定时巡检异常/需留意豁免外，
  // 仅保留真实 running 的人工轮次（answering）和人工轮次的未读 Agent 回复（unread）；
  // 自动/系统/定时运行与普通未读都不穿透静音。若卡片未归档且被置顶，仍保留 pinned 入口。
  if (card.notifications_muted) {
    if (hasMutedHumanRunning(card)) {
      return "answering";
    }
    if (isArchived(card)) {
      return null;
    }
    if (hasMutedUnreadHumanReply(card)) {
      return "unread";
    }
    return card.pinned_at ? "pinned" : null;
  }

  // 已归档的讨论或定时任务不再进入日常焦点流，除非其仍有正在运行的 Attempt
  const visual = getCardVisualStatus(card, isActive, activeAttemptStatus);
  if (visual === "answering") {
    return "answering";
  }
  if (isArchived(card)) {
    return null;
  }

  if (visual === "unread") {
    return "unread";
  }
  if (card.kind === "todo" && card.todo_state === "review") {
    return "review";
  }
  if (card.kind === "todo" && card.todo_state === "working") {
    return "working";
  }
  // 用户主动置顶的未归档卡片固定进入焦点列表，方便跨类型快速访问。
  if (card.pinned_at) {
    return "pinned";
  }
  return null;
}

/**
 * 计算卡片在焦点列表与首页焦点中的视觉状态点。
 * 与普通分类列表不同，焦点视图必须与焦点入选原因保持一致：
 * 已静音卡片在触发硬豁免（待确认审批、巡检异常、巡检需留意）时亮起对应状态点，
 * 另外仅对真实 running 的人工轮次亮运行绿点、对人工轮次未读回复亮未读蓝点；
 * 当其因静音降级为纯置顶（pinned）时返回 idle，避免自动/普通未读造成视觉冲突。
 */
export function getFocusCardVisualStatus(
  card: FocusCardFields,
  isActive: boolean = false,
  activeAttemptStatus?: string,
): CardVisualStatus {
  if (card.notifications_muted) {
    if (hasPendingApproval(card)) {
      return "approval";
    }
    const alert = getOngoingAlertReason(card);
    if (alert) return alert;
    if (hasMutedHumanRunning(card)) {
      return "answering";
    }
    if (!isArchived(card) && hasMutedUnreadHumanReply(card)) {
      return "unread";
    }
    return "idle";
  }
  return getCardVisualStatus(card, isActive, activeAttemptStatus);
}

export function getFocusSectionKey(reason: CardFocusReason): FocusSectionKey {
  if (reason === "pinned") return "pinned";
  if (reason === "working") return "working";
  return "attention";
}

/**
 * 将已按 buildFocusSummary 排序的焦点卡片按语义切分为轻分组：
 * - attention: 动态焦点（待确认 / 巡检异常 / 需留意 / 运行中 / 未读 / 待验收）
 * - pinned: 纯置顶常驻卡片
 * - working: 其余进行中任务
 * 保持输入顺序不变，仅返回非空分组；调用方可据此在多分组时渲染紧凑分隔标题。
 */
export function groupFocusCards(
  cards: Card[],
  activeCardID?: string,
  activeAttemptStatus?: string,
): FocusCardSection[] {
  const buckets: Record<FocusSectionKey, Card[]> = {
    attention: [],
    pinned: [],
    working: [],
  };

  for (const card of cards) {
    const isActive = Boolean(activeCardID && card.id === activeCardID);
    const reason = getCardFocusReason(card, isActive, activeAttemptStatus);
    if (!reason) continue;
    buckets[getFocusSectionKey(reason)].push(card);
  }

  const order: FocusSectionKey[] = ["attention", "pinned", "working"];
  const sections: FocusCardSection[] = [];
  for (const key of order) {
    if (buckets[key].length > 0) {
      sections.push({ key, cards: buckets[key] });
    }
  }
  return sections;
}

const focusReasonPriority: Record<CardFocusReason, number> = {
  approval: 0,
  critical: 1,
  warning: 2,
  answering: 3,
  unread: 4,
  review: 5,
  pinned: 6,
  working: 7,
};

/**
 * 聚合跨类型（讨论 / 任务 / 定时）的焦点卡片与统计计数。
 * 统一服务首页焦点面板、⌘K/底部上滑快速切换抽屉以及角标计数，避免各视图各自维护平行筛选规则。
 */
export function buildFocusSummary(
  cards: Card[],
  activeCardID?: string,
  activeAttemptStatus?: string,
): FocusSummary {
  const focusCards: { card: Card; reason: CardFocusReason }[] = [];
  const counts: Record<CardFocusReason, number> = {
    approval: 0,
    critical: 0,
    warning: 0,
    answering: 0,
    unread: 0,
    review: 0,
    working: 0,
    pinned: 0,
  };

  for (const card of cards) {
    const isActive = Boolean(activeCardID && card.id === activeCardID);
    const reason = getCardFocusReason(card, isActive, activeAttemptStatus);
    if (!reason) continue;

    focusCards.push({ card, reason });
    counts[reason]++;
  }

  // 焦点排序规则（避免静默置顶霸屏遮挡待处理动态）：
  // 1. 先按紧急度分层：approval > critical > warning > answering > unread > review > pinned > working
  // 2. 同紧急度内，已置顶（pinned_at 非空）优先于未置顶
  // 3. 纯 pinned 层按 pinned_at 倒序排列（相同时按 updated_at 倒序兜底），保持常驻入口位置稳定
  // 4. 其余动态层按 updated_at 倒序排列（相同时按 pinned_at 倒序兜底）
  focusCards.sort((a, b) => {
    const priDiff =
      focusReasonPriority[a.reason] - focusReasonPriority[b.reason];
    if (priDiff !== 0) return priDiff;

    const aPinned = Boolean(a.card.pinned_at);
    const bPinned = Boolean(b.card.pinned_at);
    if (aPinned !== bPinned) return aPinned ? -1 : 1;

    if (a.reason === "pinned") {
      const pinDiff = (b.card.pinned_at || "").localeCompare(
        a.card.pinned_at || "",
      );
      if (pinDiff !== 0) return pinDiff;
      return b.card.updated_at.localeCompare(a.card.updated_at);
    }

    const updatedDiff = b.card.updated_at.localeCompare(a.card.updated_at);
    if (updatedDiff !== 0) return updatedDiff;
    return (b.card.pinned_at || "").localeCompare(a.card.pinned_at || "");
  });

  const highestVisualStatus: CardVisualStatus =
    counts.answering > 0
      ? "answering"
      : counts.approval > 0
        ? "approval"
        : counts.critical > 0
          ? "critical"
          : counts.warning > 0
            ? "warning"
            : counts.unread > 0
              ? "unread"
              : "idle";

  return {
    cards: focusCards.map((item) => item.card),
    approvalCount: counts.approval,
    criticalCount: counts.critical,
    warningCount: counts.warning,
    answeringCount: counts.answering,
    unreadCount: counts.unread,
    reviewCount: counts.review,
    workingCount: counts.working,
    pinnedCount: counts.pinned,
    highestVisualStatus,
  };
}

/**
 * 计算某个一级导航分类（讨论 / 任务 / 定时）下的最高视觉状态，用于在导航图标右上角展示呼吸绿点、待确认橙点、异常红点、需留意黄点或未读蓝点。
 * 与焦点规则保持一致：已静音卡片忽略运行中（绿点）与未读（蓝点），仅在存在待人工确认审批或定时巡检异常/需留意时触发对应角标。
 */
export function getKindVisualStatus(
  cards: Card[],
  kind: CardKind,
  activeCardID?: string,
  activeAttemptStatus?: string,
): CardVisualStatus {
  let hasApproval = false;
  let hasCritical = false;
  let hasWarning = false;
  let hasUnread = false;
  for (const card of cards) {
    if (card.kind !== kind) continue;
    if (card.notifications_muted) {
      // 静音卡片同时在运行新 Turn 时，getCardVisualStatus 会返回 answering；
      // 这里直接检查硬豁免项（待审批、巡检异常/需留意），避免被运行态吞掉。
      if (hasPendingApproval(card)) hasApproval = true;
      const alert = getOngoingAlertReason(card);
      if (alert === "critical") hasCritical = true;
      else if (alert === "warning") hasWarning = true;
      continue;
    }
    const isActive = Boolean(activeCardID && card.id === activeCardID);
    const status = getCardVisualStatus(card, isActive, activeAttemptStatus);
    if (status === "answering") return "answering";
    if (status === "approval") hasApproval = true;
    else if (status === "critical") hasCritical = true;
    else if (status === "warning") hasWarning = true;
    else if (!isArchived(card) && status === "unread") hasUnread = true;
  }
  if (hasApproval) return "approval";
  if (hasCritical) return "critical";
  if (hasWarning) return "warning";
  return hasUnread ? "unread" : "idle";
}
