import type {
  OverviewActionID,
  OverviewComponentID,
  OverviewCounts,
  OverviewEmphasis,
  OverviewResolvedStatus,
  OverviewSection,
  OverviewSectionItem,
  ProjectOverview,
} from "../../shared/api/types";

/**
 * 受控组件注册表（与后端 internal/overview/catalog.go 一一对应）。
 * 首页只渲染注册表里的组件；模型/历史快照里出现未知组件或未知强调级别时直接忽略，
 * 绝不按字符串动态渲染 HTML 或样式。
 */
export type ComponentSpec = {
  title: string;
  itemKind: OverviewSectionItem["kind"] | null;
  emphases: OverviewEmphasis[];
  actions: OverviewActionID[];
};

export const COMPONENT_REGISTRY: Record<OverviewComponentID, ComponentSpec> = {
  summary: {
    title: "概要",
    itemKind: null,
    emphases: ["hero"],
    actions: [],
  },
  stat_strip: {
    title: "实时计数",
    itemKind: null,
    emphases: ["primary", "secondary", "compact"],
    actions: [],
  },
  attention_list: {
    title: "需要处理",
    itemKind: "attention",
    emphases: ["primary", "secondary", "compact"],
    actions: ["open_card", "open_message"],
  },
  checkin_board: {
    title: "巡检状态",
    itemKind: "checkin",
    emphases: ["primary", "secondary", "compact"],
    actions: ["open_card"],
  },
  running_list: {
    title: "正在运行",
    itemKind: "running",
    emphases: ["primary", "secondary", "compact"],
    actions: ["open_card"],
  },
  routine_list: {
    title: "例行正常",
    itemKind: "routine",
    emphases: ["secondary", "compact"],
    actions: ["open_card"],
  },
};

export function isOverviewComponent(value: string): value is OverviewComponentID {
  return Object.prototype.hasOwnProperty.call(COMPONENT_REGISTRY, value);
}

/** 筛选桶：由后端解析出的条目类型与真实状态推导，不来自前端猜测。 */
export type WorkbenchBucket =
  | "critical"
  | "warning"
  | "pending"
  | "review"
  | "new_reply"
  | "checkin"
  | "running"
  | "routine";

export type WorkbenchGroupId = "all" | WorkbenchBucket;

export const ATTENTION_BUCKETS: WorkbenchBucket[] = [
  "critical",
  "warning",
  "pending",
  "review",
  "new_reply",
];

export const WORKBENCH_BUCKETS: WorkbenchBucket[] = [
  ...ATTENTION_BUCKETS,
  "checkin",
  "running",
  "routine",
];

export const WORKBENCH_GROUP_ORDER: WorkbenchGroupId[] = [
  "all",
  ...WORKBENCH_BUCKETS,
];

export const WORKBENCH_BUCKET_LABEL: Record<WorkbenchGroupId, string> = {
  all: "全部",
  critical: "异常",
  warning: "需留意",
  pending: "待确认",
  review: "待验收",
  new_reply: "新回复",
  checkin: "巡检",
  running: "运行中",
  routine: "例行正常",
};

export type WorkbenchEntry = {
  key: string;
  component: OverviewComponentID;
  emphasis: OverviewEmphasis;
  sectionIndex: number;
  sectionTitle: string;
  kind: OverviewSectionItem["kind"];
  status: string;
  bucket: WorkbenchBucket;
  title: string;
  detail: string;
  cardID: string;
  cardKind: OverviewSectionItem["card_kind"];
  messageEventID: string;
  actions: OverviewActionID[];
  aiRefined: boolean;
  updatedAt: string;
  checkinAt: string;
  checkinDisabled: boolean;
  executionStatus: string;
  executionStartedAt: string;
};

export type WorkbenchSection = {
  component: OverviewComponentID;
  emphasis: OverviewEmphasis;
  title: string;
  hint: string;
  aiSourced: boolean;
  entries: WorkbenchEntry[];
};

export type WorkbenchModel = {
  source: "ai" | "program";
  sections: WorkbenchSection[];
  entries: WorkbenchEntry[];
  counts: OverviewCounts;
  /** 布局被丢弃/补全过时为 true，界面标注“布局已按规则校正”。 */
  degraded: boolean;
};

const EMPTY_COUNTS: OverviewCounts = {
  critical: 0,
  warning: 0,
  pending_approvals: 0,
  review: 0,
  new_replies: 0,
  running: 0,
  checkin_total: 0,
  checkin_alerts: 0,
  routine_healthy: 0,
  attention_total: 0,
};

const MAX_SECTION_ITEMS = 8;

function bucketFor(item: OverviewSectionItem): WorkbenchBucket {
  if (item.kind === "checkin") return "checkin";
  if (item.kind === "running") return "running";
  if (item.kind === "routine") return "routine";
  switch (item.status) {
    case "critical":
      return "critical";
    case "warning":
      return "warning";
    case "pending":
      return "pending";
    case "review":
      return "review";
    default:
      return "new_reply";
  }
}

function cleanText(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

function isResolvedStatus(value: unknown): value is OverviewResolvedStatus {
  return typeof value === "string" && value.length > 0;
}

/** 把后端解析好的条目收敛为受控前端结构：动作只能是注册表允许的子集，缺字段一律丢弃。 */
function toEntry(
  item: OverviewSectionItem,
  component: OverviewComponentID,
  spec: ComponentSpec,
  section: { index: number; title: string; emphasis: OverviewEmphasis },
): WorkbenchEntry | null {
  if (!item || typeof item !== "object") return null;
  const key = cleanText(item.key);
  if (!key) return null;
  if (!spec.itemKind || item.kind !== spec.itemKind) return null;
  if (!isResolvedStatus(item.status)) return null;
  const allowed = new Set<OverviewActionID>(spec.actions);
  const requested = Array.isArray(item.actions) ? item.actions : [];
  let actions = requested.filter(
    (action): action is OverviewActionID =>
      (action === "open_card" || action === "open_message") && allowed.has(action),
  );
  const cardID = cleanText(item.card_id);
  const messageEventID = cleanText(item.message_event_id);
  if (actions.length === 0) {
    actions = [];
    if (cardID && allowed.has("open_card")) actions.push("open_card");
    if (messageEventID && allowed.has("open_message")) actions.push("open_message");
  }
  actions = actions.filter((action) => {
    if (action === "open_card") return Boolean(cardID);
    if (action === "open_message") return Boolean(messageEventID);
    return false;
  });
  const title = cleanText(item.title) || "未命名事项";
  return {
    key,
    component,
    emphasis: section.emphasis,
    sectionIndex: section.index,
    sectionTitle: section.title,
    kind: item.kind,
    status: item.status,
    bucket: bucketFor(item),
    title,
    detail: cleanText(item.detail),
    cardID,
    cardKind: item.card_kind,
    messageEventID,
    actions,
    aiRefined: Boolean(item.ai_refined),
    updatedAt: cleanText(item.updated_at),
    checkinAt: cleanText(item.checkin_at),
    checkinDisabled: Boolean(item.checkin_disabled),
    executionStatus: cleanText(item.execution_status),
    executionStartedAt: cleanText(item.execution_started_at),
  };
}

/**
 * 解析后端返回的布局，得到受控组件区块与条目。
 * - 只渲染注册表认识的组件与强调级别；未知/越界的条目直接丢弃。
 * - 布局为空或全部非法时，按后端真实的 items/routine 生成确定性的程序布局（降级）。
 */
export function resolveWorkbench(data: ProjectOverview | undefined): WorkbenchModel {
  const counts = { ...EMPTY_COUNTS, ...((data && data.counts) || {}) };
  if (!data) {
    return { source: "program", sections: [], entries: [], counts, degraded: false };
  }
  const rawSections = Array.isArray(data.layout?.sections)
    ? data.layout.sections
    : [];
  let dropped = !Array.isArray(data.layout?.sections);
  let layoutSource: "ai" | "program" =
    data.layout && data.layout.source === "ai" ? "ai" : "program";

  const sections: WorkbenchSection[] = [];
  const entries: WorkbenchEntry[] = [];
  const seenKeys = new Set<string>();

  const pushSection = (raw: OverviewSection, index: number, aiSourced: boolean) => {
    if (!raw || typeof raw !== "object") {
      dropped = true;
      return;
    }
    const component = cleanText(raw.component);
    if (!isOverviewComponent(component)) {
      dropped = true;
      return;
    }
    const spec = COMPONENT_REGISTRY[component];
    const chosenEmphasis = raw.emphasis;
    if (!spec.emphases.includes(chosenEmphasis)) {
      dropped = true;
      return;
    }
    const title = cleanText(raw.title) || spec.title;
    const hint = cleanText(raw.hint);
    const sectionEntries: WorkbenchEntry[] = [];
    if (spec.itemKind) {
      const items = Array.isArray(raw.items) ? raw.items : [];
      if (items.length > MAX_SECTION_ITEMS) dropped = true;
      for (const item of items.slice(0, MAX_SECTION_ITEMS)) {
        const entry = toEntry(item, component, spec, {
          index,
          title,
          emphasis: chosenEmphasis,
        });
        if (!entry) {
          dropped = true;
          continue;
        }
        if (seenKeys.has(entry.key)) {
          dropped = true;
          continue;
        }
        seenKeys.add(entry.key);
        sectionEntries.push(entry);
      }
    }
    sections.push({
      component,
      emphasis: chosenEmphasis,
      title,
      hint,
      aiSourced,
      entries: sectionEntries,
    });
    entries.push(...sectionEntries);
  };

  rawSections.forEach((raw, index) =>
    pushSection(raw, index, Boolean(raw && (raw as OverviewSection).ai_sourced)),
  );

  const hasItemSection = sections.some(
    (section) => COMPONENT_REGISTRY[section.component].itemKind !== null,
  );
  const hasStatStrip = sections.some((section) => section.component === "stat_strip");
  if (!hasItemSection) {
    // 后端布局非法/为空：按真实的 items 与 routine 生成确定性的程序布局。
    layoutSource = "program";
    dropped = dropped || rawSections.length > 0;
    appendProgramSections(sections, entries, seenKeys, data);
    if (!hasStatStrip && !sections.some((s) => s.component === "stat_strip")) {
      sections.push({
        component: "stat_strip",
        emphasis: "compact",
        title: COMPONENT_REGISTRY.stat_strip.title,
        hint: "",
        aiSourced: false,
        entries: [],
      });
    }
  } else if (!hasStatStrip) {
    sections.push({
      component: "stat_strip",
      emphasis: "compact",
      title: COMPONENT_REGISTRY.stat_strip.title,
      hint: "",
      aiSourced: false,
      entries: [],
    });
    dropped = true;
  }

  return {
    source: layoutSource,
    sections,
    entries,
    counts,
    degraded: dropped,
  };
}

function appendProgramSections(
  sections: WorkbenchSection[],
  entries: WorkbenchEntry[],
  seenKeys: Set<string>,
  data: ProjectOverview,
) {
  const add = (
    component: OverviewComponentID,
    emphasis: OverviewEmphasis,
    title: string,
    items: OverviewSectionItem[],
  ) => {
    const spec = COMPONENT_REGISTRY[component];
    const sectionEntries: WorkbenchEntry[] = [];
    for (const item of items.slice(0, MAX_SECTION_ITEMS)) {
      const entry = toEntry(item, component, spec, {
        index: sections.length,
        title,
        emphasis,
      });
      if (!entry || seenKeys.has(entry.key)) continue;
      seenKeys.add(entry.key);
      sectionEntries.push(entry);
    }
    if (sectionEntries.length === 0) return;
    sections.push({
      component,
      emphasis,
      title,
      hint: "",
      aiSourced: false,
      entries: sectionEntries,
    });
    entries.push(...sectionEntries);
  };

  const attention: OverviewSectionItem[] = (Array.isArray(data.items) ? data.items : [])
    .filter((item) => item && typeof item === "object" && cleanText(item.key))
    .map((item) => ({
      key: item.key,
      kind: "attention" as const,
      category: item.category,
      status: item.status,
      urgency: item.urgency,
      title: item.title,
      detail: item.next_step,
      card_id: item.card_id,
      card_kind: item.card_kind,
      message_event_id: item.message_event_id,
      ai_refined: item.ai_refined,
      actions: item.message_event_id
        ? (["open_card", "open_message"] as OverviewActionID[])
        : (["open_card"] as OverviewActionID[]),
    }));
  add("attention_list", "primary", "需要处理的异常", attention);

  const routineItems: OverviewSectionItem[] = [];
  const routine = data.routine || { healthy_ongoings: [], notes: [] };
  for (const healthy of routine.healthy_ongoings || []) {
    if (!healthy?.card_id) continue;
    routineItems.push({
      key: `routine:${healthy.card_id}`,
      kind: "routine",
      status: "healthy",
      title: healthy.title || "未命名定时任务",
      card_id: healthy.card_id,
      card_kind: "ongoing",
      actions: ["open_card"],
    });
  }
  for (const note of routine.notes || []) {
    if (!note?.card_id) continue;
    routineItems.push({
      key: `routine:${note.card_id}`,
      kind: "routine",
      status: "note",
      title: note.title || "未命名卡片",
      detail: note.note,
      card_id: note.card_id,
      card_kind: note.card_kind,
      ai_refined: true,
      actions: ["open_card"],
    });
  }
  add("routine_list", "secondary", "例行正常", routineItems);
}

export function workbenchGroupCounts(
  entries: WorkbenchEntry[],
): Record<WorkbenchGroupId, number> {
  const counts: Record<WorkbenchGroupId, number> = {
    all: 0,
    critical: 0,
    warning: 0,
    pending: 0,
    review: 0,
    new_reply: 0,
    checkin: 0,
    running: 0,
    routine: 0,
  };
  for (const entry of entries) {
    // 默认分组「全部」按 AI 编排的布局展示全部事实；其余分组各自独立统计，互不重复。
    counts.all += 1;
    counts[entry.bucket] += 1;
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
    // 「全部」展示 AI 编排布局里的所有事实；其余分组按真实桶筛选，互不重复。
    if (group !== "all" && entry.bucket !== group) return false;
    if (!keyword) return true;
    return `${entry.title} ${entry.detail}`.toLowerCase().includes(keyword);
  });
}

/** 筛选某分组后仍应显示的受控区块（保留区块本身的结构与顺序）。 */
export function filterWorkbenchSections(
  sections: WorkbenchSection[],
  visibleEntries: WorkbenchEntry[],
): WorkbenchSection[] {
  const visibleKeys = new Set(visibleEntries.map((entry) => entry.key));
  const out: WorkbenchSection[] = [];
  for (const section of sections) {
    const spec = COMPONENT_REGISTRY[section.component];
    if (!spec.itemKind) {
      out.push(section);
      continue;
    }
    const entries = section.entries.filter((entry) => visibleKeys.has(entry.key));
    if (entries.length === 0) continue;
    out.push({ ...section, entries });
  }
  return out;
}
