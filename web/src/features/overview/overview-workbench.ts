import type {
  OverviewActionID,
  OverviewAssessment,
  OverviewAssessmentEntry,
  OverviewComponentID,
  OverviewCounts,
  OverviewEvidence,
  OverviewEmphasis,
  OverviewHeight,
  OverviewMetric,
  OverviewProgress,
  OverviewResolvedStatus,
  OverviewSection,
  OverviewSectionItem,
  OverviewWidth,
  ProjectOverview,
  ProjectOverviewCatalogItem,
} from "../../shared/api/types";

/**
 * 受控组件注册表（与后端 internal/overview/catalog.go 一一对应）。
 * 首页只渲染注册表里的组件；模型/历史快照里出现未知组件或未知强调级别时直接忽略，
 * 绝不按字符串动态渲染 HTML 或样式。
 */
export type EntryKind = OverviewSectionItem["kind"];
/** "any" 表示时间线这类可以引用任意真实来源条目的组件（对应后端 item_kind=any）。 */
export type ComponentItemKind = EntryKind | "any";

export type ComponentSpec = {
  title: string;
  itemKind: ComponentItemKind | null;
  emphases: OverviewEmphasis[];
  widths: OverviewWidth[];
  heights: OverviewHeight[];
  actions: OverviewActionID[];
  /** 正文是否为受限 Markdown（仅文本块与要点列表）。 */
  markdown?: boolean;
};

const FULL_HALF_WIDTHS: OverviewWidth[] = ["full", "half"];
const ALL_HEIGHTS: OverviewHeight[] = ["short", "normal", "tall"];
const SHORT_NORMAL_HEIGHTS: OverviewHeight[] = ["short", "normal"];

export const COMPONENT_REGISTRY: Record<OverviewComponentID, ComponentSpec> = {
  summary: {
    title: "概要",
    itemKind: null,
    emphases: ["hero"],
    widths: ["full"],
    heights: ["normal"],
    actions: [],
  },
  stat_strip: {
    title: "实时计数",
    itemKind: null,
    emphases: ["primary", "secondary", "compact"],
    widths: FULL_HALF_WIDTHS,
    heights: SHORT_NORMAL_HEIGHTS,
    actions: [],
  },
  attention_list: {
    title: "需要处理",
    itemKind: "attention",
    emphases: ["primary", "secondary", "compact"],
    widths: FULL_HALF_WIDTHS,
    heights: ALL_HEIGHTS,
    actions: ["open_card", "open_message"],
  },
  checkin_board: {
    title: "巡检状态",
    itemKind: "checkin",
    emphases: ["primary", "secondary", "compact"],
    widths: FULL_HALF_WIDTHS,
    heights: ALL_HEIGHTS,
    actions: ["open_card"],
  },
  running_list: {
    title: "正在运行",
    itemKind: "running",
    emphases: ["primary", "secondary", "compact"],
    widths: FULL_HALF_WIDTHS,
    heights: ALL_HEIGHTS,
    actions: ["open_card"],
  },
  routine_list: {
    title: "例行正常",
    itemKind: "routine",
    emphases: ["secondary", "compact"],
    widths: FULL_HALF_WIDTHS,
    heights: ALL_HEIGHTS,
    actions: ["open_card"],
  },
  text_block: {
    title: "说明",
    itemKind: null,
    emphases: ["primary", "secondary", "compact"],
    widths: FULL_HALF_WIDTHS,
    heights: ALL_HEIGHTS,
    actions: [],
    markdown: true,
  },
  bullet_list: {
    title: "要点",
    itemKind: null,
    emphases: ["primary", "secondary", "compact"],
    widths: FULL_HALF_WIDTHS,
    heights: ALL_HEIGHTS,
    actions: [],
    markdown: true,
  },
  timeline: {
    title: "近期动态",
    itemKind: "any",
    emphases: ["primary", "secondary", "compact"],
    widths: FULL_HALF_WIDTHS,
    heights: ALL_HEIGHTS,
    actions: ["open_card", "open_message"],
  },
  metric_card: {
    title: "关键数字",
    itemKind: null,
    emphases: ["primary", "secondary", "compact"],
    widths: FULL_HALF_WIDTHS,
    heights: SHORT_NORMAL_HEIGHTS,
    actions: [],
  },
  progress_card: {
    title: "进度",
    itemKind: null,
    emphases: ["primary", "secondary", "compact"],
    widths: FULL_HALF_WIDTHS,
    heights: SHORT_NORMAL_HEIGHTS,
    actions: [],
  },
};

const ENTRY_ITEM_KINDS: ComponentItemKind[] = ["attention", "checkin", "running", "routine", "any"];

/** 该组件是否渲染真实条目列表（文本/数字/进度/计数组件不带条目）。 */
export function componentListsEntries(spec: ComponentSpec): boolean {
  return spec.itemKind !== null && ENTRY_ITEM_KINDS.includes(spec.itemKind);
}

export const MAX_WORKBENCH_BULLETS = 6;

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
  /** 执行停在等待人工放行：页面显示「等待放行」而不是运行中的进度。 */
  waitsForApproval: boolean;
};

export type WorkbenchSection = {
  component: OverviewComponentID;
  emphasis: OverviewEmphasis;
  width: OverviewWidth;
  height: OverviewHeight;
  title: string;
  hint: string;
  body: string;
  bullets: string[];
  metric: OverviewMetric | null;
  progress: OverviewProgress | null;
  aiSourced: boolean;
  entries: WorkbenchEntry[];
};

/** 判断里的证据：只保留可跳转的真实卡片/消息字段，点击时按原卡入口导航。 */
export type WorkbenchEvidence = {
  key: string;
  title: string;
  status: string;
  cardID: string;
  cardKind: OverviewSectionItem["card_kind"];
  messageEventID: string;
  /** 这条证据停在等待人工放行：证据胶囊与判断文案要说同一个阶段。 */
  waitsForApproval: boolean;
};

export type WorkbenchAssessmentEntry = {
  title: string;
  why: string;
  impact: string;
  nextStep: string;
  owner: string;
  evidence: WorkbenchEvidence[];
};

/** 跨卡判断的前端形态：只收后端已校验过的闭集枚举与证据，其余一律忽略。 */
export type WorkbenchAssessment = {
  verdict: "action_needed" | "watch" | "all_clear" | "insufficient_info";
  headline: string;
  priorities: WorkbenchAssessmentEntry[];
  handling: WorkbenchAssessmentEntry[];
  watch: WorkbenchAssessmentEntry[];
  limits: string;
};

export type WorkbenchModel = {
  source: "ai" | "program";
  intro: string;
  sections: WorkbenchSection[];
  /** 宽屏右栏辅助区块：只在未选中事项时显示，为空时整列收起。 */
  aside: WorkbenchSection[];
  entries: WorkbenchEntry[];
  /** 跨卡判断；旧快照或回退布局时为空，页面按旧的摘要口径展示。 */
  assessment: WorkbenchAssessment | null;
  counts: OverviewCounts;
  /**
   * 布局里有真正非法的内容（未知组件、越界枚举、缺必需组件、重复条目等），
   * 已被按受控组件规则校正或丢弃。只有它为 true 才提示“布局中有无效内容”。
   * 超过条目上限的截断不算非法，不计入这里。
   */
  corrected: boolean;
  /**
   * 后端 AI 编排不可用或过期，本次直接使用确定性的程序布局（正常回退，不是错误）。
   * 状态行已经显示“程序默认布局”，因此不额外提示。
   */
  fallback: boolean;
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

// 每块最多渲染的条目数。必须与后端 internal/overview/catalog.go 的 maxSectionItems 一致：
// 后端拼接程序区块时按同一上限截断，前端只取前 N 条；超量属于“截断”而不是“布局无效”。
export const MAX_SECTION_ITEMS = 8;
/** 右栏最多两个辅助区块（与后端 maxAsideSections 保持一致），超出部分直接丢弃。 */
const MAX_RAIL_SECTIONS = 2;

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

/**
 * 判断里已经引用过的待办：正文/右栏不再作为同一条待办重复列出（同键，或同卡同一种动作）。
 * 只看证据本身，不猜因果——证据没覆盖的独立事项一条都不动。
 */
type AssessmentCoverage = { keys: Set<string>; cardActions: Set<string> };

function bucketForStatus(status: string): WorkbenchBucket | "" {
  switch (status) {
    case "critical":
    case "warning":
    case "pending":
    case "review":
    case "running":
    case "new_reply":
      return status;
    default:
      return "";
  }
}

function assessmentCoverage(assessment: WorkbenchAssessment | null): AssessmentCoverage {
  const keys = new Set<string>();
  const cardActions = new Set<string>();
  if (!assessment) return { keys, cardActions };
  for (const entry of [...assessment.priorities, ...assessment.handling, ...assessment.watch]) {
    for (const ev of entry.evidence) {
      keys.add(ev.key);
      const bucket = bucketForStatus(ev.status);
      if (ev.cardID && bucket) cardActions.add(`${ev.cardID}#${bucket}`);
    }
  }
  return { keys, cardActions };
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
  if (!spec.itemKind) return null;
  if (spec.itemKind !== "any" && item.kind !== spec.itemKind) return null;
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
    waitsForApproval: item.waits_for_approval === true,
    executionStartedAt: cleanText(item.execution_started_at),
  };
}

/** 目录条目按真实来源映射到受控组件：结果里的事项仍按来源渲染，不混成一种样式。 */
const COMPONENT_FOR_ENTRY_KIND: Record<EntryKind, OverviewComponentID> = {
  attention: "attention_list",
  checkin: "checkin_board",
  running: "running_list",
  routine: "routine_list",
};

function isEntryKind(value: string): value is EntryKind {
  return Object.prototype.hasOwnProperty.call(COMPONENT_FOR_ENTRY_KIND, value);
}

/**
 * 把后端下发的完整事项目录解析成工作台条目。
 * 目录与正文展示无关：后端已按真实身份（key）去重，这里只做受控校验——
 * 未知类型、缺状态、没有原卡入口的一律丢弃，避免把不可见事项、假状态或空壳
 * 塞进计数与搜索结果。
 */
function buildCatalogEntries(items: ProjectOverviewCatalogItem[]): WorkbenchEntry[] {
  const entries: WorkbenchEntry[] = [];
  const seenKeys = new Set<string>();
  for (const raw of items) {
    if (!raw || typeof raw !== "object") continue;
    const kind = cleanText(raw.kind);
    if (!isEntryKind(kind)) continue;
    const cardID = cleanText(raw.card_id);
    // 事项必须能回到原卡：缺卡片归属或卡片类型的条目会让「结果和原卡跳转」对不上，直接不进目录。
    if (!cardID || !cleanText(raw.card_kind)) continue;
    const component = COMPONENT_FOR_ENTRY_KIND[kind];
    const spec = COMPONENT_REGISTRY[component];
    const messageEventID = cleanText(raw.message_event_id);
    const item: OverviewSectionItem = {
      key: cleanText(raw.key),
      kind,
      status: cleanText(raw.status),
      title: cleanText(raw.title),
      detail: cleanText(raw.next_step),
      card_id: cardID,
      card_kind: raw.card_kind,
      message_event_id: messageEventID || undefined,
      ai_refined: raw.ai_refined === true,
      actions:
        messageEventID && kind === "attention"
          ? ["open_card", "open_message"]
          : ["open_card"],
      checkin_at: cleanText(raw.checkin_at),
      checkin_disabled: raw.checkin_disabled === true,
      execution_status: cleanText(raw.execution_status),
      execution_started_at: cleanText(raw.execution_started_at),
      waits_for_approval: raw.waits_for_approval === true,
    };
    const entry = toEntry(item, component, spec, {
      index: 0,
      title: spec.title,
      emphasis: "primary",
    });
    if (!entry || seenKeys.has(entry.key)) continue;
    seenKeys.add(entry.key);
    entries.push(entry);
  }
  return entries;
}

/** 分组结果对应的受控组件：分组的真实来源决定区块样式。 */
const COMPONENT_FOR_BUCKET: Record<WorkbenchBucket, OverviewComponentID> = {
  critical: "attention_list",
  warning: "attention_list",
  pending: "attention_list",
  review: "attention_list",
  new_reply: "attention_list",
  checkin: "checkin_board",
  running: "running_list",
  routine: "routine_list",
};

/**
 * 分组/搜索结果区块：按分组顺序把命中的真实事项分组列出。
 * 这里刻意不做判断覆盖去重——默认正文的精选只是「不逐卡重复」的展示选择，
 * 不能连带把独立事项藏起来；每条结果都保留原卡入口与真实状态。
 */
export function buildResultSections(entries: WorkbenchEntry[]): WorkbenchSection[] {
  const sections: WorkbenchSection[] = [];
  for (const bucket of WORKBENCH_BUCKETS) {
    const bucketEntries = entries.filter((entry) => entry.bucket === bucket);
    if (bucketEntries.length === 0) continue;
    sections.push({
      component: COMPONENT_FOR_BUCKET[bucket],
      emphasis: "primary",
      width: "full",
      height: "normal",
      title: WORKBENCH_BUCKET_LABEL[bucket],
      hint: "",
      body: "",
      bullets: [],
      metric: null,
      progress: null,
      aiSourced: false,
      entries: bucketEntries,
    });
  }
  return sections;
}

/**
 * 解析后端返回的布局，得到受控组件区块与条目。
 * - 只渲染注册表认识的组件与强调级别；未知/越界的条目直接丢弃，并记为“已校正”。
 * - 超出每块条目上限的部分只截断，不算非法内容（与后端 maxSectionItems 同口径）。
 * - 布局里没有任何条目区块时，按后端真实的 items/routine 生成确定性的程序布局；
 *   如果后端本来就是程序布局（AI 不可用/过期），这只是正常回退，不算校正。
 * - 右栏 aside 与主区共用同一套校验与去重，但瑕疵只丢弃该区块，不把整页标为已校正。
 */
export function resolveWorkbench(data: ProjectOverview | undefined): WorkbenchModel {
  const counts = { ...EMPTY_COUNTS, ...((data && data.counts) || {}) };
  if (!data) {
    return {
      source: "program",
      intro: "",
      sections: [],
      aside: [],
      entries: [],
      assessment: null,
      counts,
      corrected: false,
      fallback: false,
    };
  }
  const rawSections = Array.isArray(data.layout?.sections)
    ? data.layout.sections
    : [];
  // 后端可选地返回空 layout：sections 不是数组才算契约损坏，缺 layout 视为无布局。
  let corrected = Boolean(data.layout) && !Array.isArray(data.layout?.sections);
  // 后端明确给出程序布局（aiOK=false / 快照过期）时属于正常回退，不提示无效内容。
  const fallback = !(data.layout && data.layout.source === "ai");
  let layoutSource: "ai" | "program" =
    data.layout && data.layout.source === "ai" ? "ai" : "program";

  const sections: WorkbenchSection[] = [];
  const entries: WorkbenchEntry[] = [];
  const seenKeys = new Set<string>();
  const intro = cleanText(data.layout?.intro);
  // 判断先算出来：它既是首屏的观念核心，也决定了正文里哪些事项已经讲过（不再重复列出）。
  // normalizeAssessment 已经隐含「不可展示的判断返回 null」（action_needed 无优先项、缺 limits 等），
  // 所以没有可用判断时 coverage 为空，正文口径与旧行为完全一致。
  const assessment =
    data.layout?.source === "ai" ? normalizeAssessment(data.assessment) : null;
  const coverage = assessmentCoverage(assessment);

  // buildSection 校验并收敛单个受控区块（主区与右栏共用）：
  // 组件必须在注册表里、强调/宽高必须是受控枚举、正文走受限 Markdown、条目必须是真实且未用过的。
  // rail=true 表示右栏：宽度由栅格固定，瑕疵直接丢弃，不把整页标记为“已校正”。
  const buildSection = (
    raw: OverviewSection,
    index: number,
    aiSourced: boolean,
    rail: boolean,
  ): { section: WorkbenchSection; coveredDropped: number } | null => {
    const softFail = () => {
      if (!rail) corrected = true;
    };
    const fail = (): null => {
      softFail();
      return null;
    };
    if (!raw || typeof raw !== "object") return fail();
    const component = cleanText(raw.component);
    if (!isOverviewComponent(component)) return fail();
    const spec = COMPONENT_REGISTRY[component];
    const chosenEmphasis = raw.emphasis;
    if (!spec.emphases.includes(chosenEmphasis)) return fail();
    const title = cleanText(raw.title) || spec.title;
    const hint = cleanText(raw.hint);
    // 宽高是受控枚举：省略或越界时回落到 full/normal（并标记已校正），绝不透传任意样式。
    let width: OverviewWidth = "full";
    if (raw.width === undefined || raw.width === null || cleanText(raw.width) === "") {
      width = "full";
    } else if (spec.widths.includes(raw.width as OverviewWidth)) {
      width = raw.width as OverviewWidth;
    } else {
      softFail();
    }
    if (rail) width = "full";
    let height: OverviewHeight = "normal";
    if (raw.height === undefined || raw.height === null || cleanText(raw.height) === "") {
      height = "normal";
    } else if (spec.heights.includes(raw.height as OverviewHeight)) {
      height = raw.height as OverviewHeight;
    } else {
      softFail();
    }
    const body = spec.markdown ? cleanText(raw.body) : "";
    const bullets: string[] = [];
    if (spec.markdown && Array.isArray(raw.bullets)) {
      // 超出上限只截断（防御性收敛），不算“布局无效”。
      for (const bullet of raw.bullets.slice(0, MAX_WORKBENCH_BULLETS)) {
        const text = cleanText(bullet);
        if (text) bullets.push(text);
      }
    }
    const metric: OverviewMetric | null =
      raw.metric && typeof raw.metric === "object" && cleanText(raw.metric.key)
        ? {
            key: cleanText(raw.metric.key),
            value: Number.isFinite(raw.metric.value) ? Number(raw.metric.value) : 0,
            tone: cleanText(raw.metric.tone) || "neutral",
          }
        : null;
    const progress: OverviewProgress | null =
      raw.progress && typeof raw.progress === "object" && cleanText(raw.progress.key)
        ? {
            key: cleanText(raw.progress.key),
            kind: cleanText(raw.progress.kind) || "ratio",
            percent:
              typeof raw.progress.percent === "number" && Number.isFinite(raw.progress.percent)
                ? Math.max(0, Math.min(100, raw.progress.percent))
                : undefined,
            value: cleanText(raw.progress.value),
            total: cleanText(raw.progress.total),
          }
        : null;
    if (component === "text_block" && !body) return fail();
    if (component === "bullet_list" && bullets.length === 0) return fail();
    if (component === "metric_card" && !metric) return fail();
    if (component === "progress_card" && !progress) return fail();
    const sectionEntries: WorkbenchEntry[] = [];
    let coveredDropped = 0;
    if (componentListsEntries(spec)) {
      const items = Array.isArray(raw.items) ? raw.items : [];
      // 每块只渲染前 MAX_SECTION_ITEMS 条（与后端 maxSectionItems 同口径），超量是截断不是非法。
      for (const item of items.slice(0, MAX_SECTION_ITEMS)) {
        const entry = toEntry(item, component, spec, {
          index,
          title,
          emphasis: chosenEmphasis,
        });
        if (!entry) {
          softFail();
          continue;
        }
        if (seenKeys.has(entry.key)) {
          softFail();
          continue;
        }
        // 判断里已经用证据讲清楚的事项，不再作为相同待办在正文重复出现（可经证据胶囊回到原卡）。
        if (
          coverage.keys.has(entry.key) ||
          (entry.cardID !== "" && coverage.cardActions.has(`${entry.cardID}#${entry.bucket}`))
        ) {
          coveredDropped += 1;
          continue;
        }
        seenKeys.add(entry.key);
        sectionEntries.push(entry);
      }
      // 右栏不渲染没有任何可解析条目的列表块，避免留一个空壳。
      if (rail && sectionEntries.length === 0) return null;
    }
    return {
      section: {
        component,
        emphasis: chosenEmphasis,
        width,
        height,
        title,
        hint,
        body,
        bullets,
        metric,
        progress,
        aiSourced,
        entries: sectionEntries,
      },
      coveredDropped,
    };
  };

  rawSections.forEach((raw, index) => {
    const built = buildSection(raw, index, Boolean(raw && (raw as OverviewSection).ai_sourced), false);
    if (!built) return;
    // 整块条目全被判断覆盖掉时不再留一个空壳区块（原本就空的区块保持原样，不算校正）。
    if (built.coveredDropped > 0 && built.section.entries.length === 0) return;
    sections.push(built.section);
    entries.push(...built.section.entries);
  });

  // 右栏区块：只在未选中事项时显示；和主区共用 seenKeys，已出现在主区的条目不再重复。
  const aside: WorkbenchSection[] = [];
  const rawAside = Array.isArray(data.layout?.aside)
    ? data.layout.aside.slice(0, MAX_RAIL_SECTIONS)
    : [];
  rawAside.forEach((raw) => {
    const built = buildSection(raw, sections.length, true, true);
    if (built) aside.push(built.section);
  });

  // 即使所有事项都已归入判断、正文一个条目区块都不剩，也不能退回逐卡程序布局——
  // 那样会既盖掉判断，又把已经讲清楚的事项重新列一遍。
  const hasItemSection = sections.some((section) =>
    componentListsEntries(COMPONENT_REGISTRY[section.component]),
  );
  const hasStatStrip = sections.some((section) => section.component === "stat_strip");
  if (!hasItemSection && assessment) {
    // 有判断时的正文本来就是精选：没有条目区块是正常结果，只补上必需的计数条。
    if (!hasStatStrip) sections.push(programStatStrip());
  } else if (!hasItemSection) {
    // 布局里没有任何条目区块：按真实的 items 与 routine 生成确定性的程序布局。
    layoutSource = "program";
    // 只有“本该是 AI 布局却连一个条目区块都没有”才算非法；后端自己给的程序布局属于正常回退。
    if (!fallback) corrected = corrected || rawSections.length > 0;
    appendProgramSections(sections, entries, seenKeys, data);
    if (!hasStatStrip && !sections.some((s) => s.component === "stat_strip")) {
      sections.push(programStatStrip());
    }
    // 程序布局不是 AI 编排，右栏 AI 区块一并收起。
    aside.length = 0;
  } else if (!hasStatStrip) {
    // 缺必需的实时计数条属于非法布局，按规则补上。
    sections.push(programStatStrip());
    corrected = true;
  }

  // 计数、分组与搜索按「完整事项目录」算：正文允许按判断覆盖去重，但被判断引用过的事项
  // 仍然是独立存在的真实事项，必须在侧栏数得到、搜得着、点得开。
  // 旧接口没有目录字段时退回正文条目，口径与升级前一致，不会凭空多出或漏掉事项。
  const catalogEntries = Array.isArray(data.catalog)
    ? buildCatalogEntries(data.catalog)
    : null;

  return {
    source: layoutSource,
    intro,
    sections,
    aside,
    entries: catalogEntries ?? entries,
    assessment,
    counts,
    corrected,
    fallback,
  };
}

const ASSESSMENT_VERDICTS: Array<WorkbenchAssessment["verdict"]> = [
  "action_needed",
  "watch",
  "all_clear",
  "insufficient_info",
];

function normalizeEvidence(raw: unknown): WorkbenchEvidence | null {
  if (!raw || typeof raw !== "object") return null;
  const value = raw as Partial<OverviewEvidence>;
  const key = cleanText(value.key);
  const cardID = cleanText(value.card_id);
  // 没有卡片归属的证据无法追溯原卡入口，直接丢弃。
  if (!key || !cardID) return null;
  return {
    key,
    title: cleanText(value.title),
    status: cleanText(value.status),
    cardID,
    cardKind: (value.card_kind || "") as OverviewSectionItem["card_kind"],
    messageEventID: cleanText(value.message_event_id),
    waitsForApproval: value.waits_for_approval === true,
  };
}

function normalizeAssessmentEntries(raw: unknown): WorkbenchAssessmentEntry[] {
  if (!Array.isArray(raw)) return [];
  const entries: WorkbenchAssessmentEntry[] = [];
  for (const item of raw) {
    if (!item || typeof item !== "object") continue;
    const value = item as Partial<OverviewAssessmentEntry>;
    const title = cleanText(value.title);
    const evidence = Array.isArray(value.evidence)
      ? value.evidence.map(normalizeEvidence).filter((entry): entry is WorkbenchEvidence => entry !== null)
      : [];
    // 只剩文字没有可核实证据的条目不展示，避免出现无法追溯的判断。
    if (!title || evidence.length === 0) continue;
    entries.push({
      title,
      why: cleanText(value.why),
      impact: cleanText(value.impact),
      nextStep: cleanText(value.next_step),
      owner: cleanText(value.owner),
      evidence,
    });
  }
  return entries;
}

/**
 * 把后端返回的判断收敛成前端可展示的形态：verdict 只认四个闭集取值，
 * 证据必须带卡片归属；action_needed 却没有任何可展示的优先项时整块判断不成立。
 */
export function normalizeAssessment(raw: OverviewAssessment | undefined): WorkbenchAssessment | null {
  if (!raw || typeof raw !== "object") return null;
  const verdict = cleanText(raw.verdict) as WorkbenchAssessment["verdict"];
  const headline = cleanText(raw.headline);
  if (!ASSESSMENT_VERDICTS.includes(verdict) || !headline) return null;
  const priorities = normalizeAssessmentEntries(raw.priorities);
  if (verdict === "action_needed" && priorities.length === 0) return null;
  const limits = cleanText(raw.limits);
  // 信息不足却不说清局限在哪，等于丢给用户一句无从核对的话。
  if (verdict === "insufficient_info" && !limits) return null;
  return {
    verdict,
    headline,
    priorities: verdict === "action_needed" ? priorities : [],
    handling: normalizeAssessmentEntries(raw.handling),
    watch: normalizeAssessmentEntries(raw.watch),
    limits,
  };
}

function programStatStrip(): WorkbenchSection {
  return {
    component: "stat_strip",
    emphasis: "compact",
    width: "full",
    height: "short",
    title: COMPONENT_REGISTRY.stat_strip.title,
    hint: "",
    body: "",
    bullets: [],
    metric: null,
    progress: null,
    aiSourced: false,
    entries: [],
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
      width: "full",
      height: "normal",
      title,
      hint: "",
      body: "",
      bullets: [],
      metric: null,
      progress: null,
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

