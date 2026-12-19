import test from "node:test";
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { createServer } from "vite";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const webRoot = path.resolve(__dirname, "..");

const vite = await createServer({
  root: webRoot,
  server: { middlewareMode: true, hmr: false },
  appType: "custom",
  logLevel: "error",
});

test.after(async () => {
  await vite.close();
});

const { i18n } = await vite.ssrLoadModule("/src/shared/preferences.ts");
const { QUICK_SWITCHER_TAB_ORDER } = await vite.ssrLoadModule(
  "/src/shared/lib/quick-switcher-tabs.ts",
);
const {
  canSwitchQuickSwitcherTabByArrow,
  collectVisibleSwitcherCards,
  isDesktopQuickSwitcherViewport,
  isImeComposingEvent,
  stepCircularIndex,
  stepSwitcherTab,
} = await vite.ssrLoadModule("/src/shared/lib/quick-switcher-keyboard.ts");

function makeCard(id, overrides = {}) {
  return {
    id,
    project_id: "proj-1",
    kind: "todo",
    title: `卡片 ${id}`,
    description: "",
    todo_state: "todo",
    unread: false,
    marked_unread: false,
    notifications_muted: false,
    created_at: "2026-11-29T08:00:00Z",
    updated_at: "2026-11-29T08:00:00Z",
    ...overrides,
  };
}

test("collectVisibleSwitcherCards 严格按可见渲染顺序收集卡片并排除折叠分组", () => {
  const c1 = makeCard("c1");
  const c2 = makeCard("c2");
  const c3 = makeCard("c3");
  const c4 = makeCard("c4");

  // 1. 焦点 Tab 多分组
  const focusVisible = collectVisibleSwitcherCards({
    activeTab: "focus",
    hasSearch: false,
    currentList: [c4, c1, c3, c2],
    showFocusSectionHeaders: true,
    focusSections: [
      { key: "attention", cards: [c1, c2] },
      { key: "pinned", cards: [c3] },
      { key: "working", cards: [c4] },
    ],
    discussionSections: null,
    discussionMutedExpanded: false,
    ongoingGroups: [],
    ongoingExpandedGroups: [],
  });
  assert.deepEqual(
    focusVisible.map((c) => c.id),
    ["c1", "c2", "c3", "c4"],
  );

  // 2. 讨论 Tab：免打扰折叠时跳过 muted，展开后纳入 pinned -> muted -> regular
  const discussionSections = {
    pinned: [c1],
    muted: [c2],
    regular: [c3, c4],
  };
  const discCollapsed = collectVisibleSwitcherCards({
    activeTab: "discussion",
    hasSearch: false,
    currentList: [c1, c2, c3, c4],
    showFocusSectionHeaders: false,
    focusSections: [],
    discussionSections,
    discussionMutedExpanded: false,
    ongoingGroups: [],
    ongoingExpandedGroups: [],
  });
  assert.deepEqual(
    discCollapsed.map((c) => c.id),
    ["c1", "c3", "c4"],
  );

  const discExpanded = collectVisibleSwitcherCards({
    activeTab: "discussion",
    hasSearch: false,
    currentList: [c1, c2, c3, c4],
    showFocusSectionHeaders: false,
    focusSections: [],
    discussionSections,
    discussionMutedExpanded: true,
    ongoingGroups: [],
    ongoingExpandedGroups: [],
  });
  assert.deepEqual(
    discExpanded.map((c) => c.id),
    ["c1", "c2", "c3", "c4"],
  );

  // 3. 定时任务 Tab：默认跳过折叠中的 muted 与 inactive 分组
  const ongoingGroups = [
    { key: "attention", cards: [c1] },
    { key: "active", cards: [c2] },
    { key: "muted", cards: [c3] },
    { key: "inactive", cards: [c4] },
  ];
  const ongoingCollapsed = collectVisibleSwitcherCards({
    activeTab: "ongoing",
    hasSearch: false,
    currentList: [c1, c2, c3, c4],
    showFocusSectionHeaders: false,
    focusSections: [],
    discussionSections: null,
    discussionMutedExpanded: false,
    ongoingGroups,
    ongoingExpandedGroups: [],
  });
  assert.deepEqual(
    ongoingCollapsed.map((c) => c.id),
    ["c1", "c2"],
  );

  const ongoingPartialExpanded = collectVisibleSwitcherCards({
    activeTab: "ongoing",
    hasSearch: false,
    currentList: [c1, c2, c3, c4],
    showFocusSectionHeaders: false,
    focusSections: [],
    discussionSections: null,
    discussionMutedExpanded: false,
    ongoingGroups,
    ongoingExpandedGroups: ["inactive"],
  });
  assert.deepEqual(
    ongoingPartialExpanded.map((c) => c.id),
    ["c1", "c2", "c4"],
  );

  // 4. 空列表返回空数组
  const emptyVisible = collectVisibleSwitcherCards({
    activeTab: "todo",
    hasSearch: false,
    currentList: [],
    showFocusSectionHeaders: false,
    focusSections: [],
    discussionSections: null,
    discussionMutedExpanded: false,
    ongoingGroups: [],
    ongoingExpandedGroups: [],
  });
  assert.deepEqual(emptyVisible, []);
});

test("stepCircularIndex 与 stepSwitcherTab 支持首尾循环与空列表边界", () => {
  assert.equal(stepCircularIndex(0, 0, 1), -1);
  assert.equal(stepCircularIndex(-1, 3, 1), 0);
  assert.equal(stepCircularIndex(-1, 3, -1), 2);
  assert.equal(stepCircularIndex(0, 3, 1), 1);
  assert.equal(stepCircularIndex(2, 3, 1), 0);
  assert.equal(stepCircularIndex(0, 3, -1), 2);

  // 「最近聊过」插在「焦点」后面，右方向键先到它再进讨论。
  assert.equal(stepSwitcherTab(QUICK_SWITCHER_TAB_ORDER, "focus", 1), "recent");
  assert.equal(stepSwitcherTab(QUICK_SWITCHER_TAB_ORDER, "recent", 1), "discussion");
  assert.equal(stepSwitcherTab(QUICK_SWITCHER_TAB_ORDER, "focus", -1), "done");
  assert.equal(stepSwitcherTab(QUICK_SWITCHER_TAB_ORDER, "done", 1), "focus");
  assert.equal(stepSwitcherTab(["focus", "todo"], "todo", 1), "focus");
});

test("isImeComposingEvent、canSwitchQuickSwitcherTabByArrow 与桌面视口判断符合预期", () => {
  assert.equal(isImeComposingEvent({ isComposing: true, keyCode: 13 }), true);
  assert.equal(
    isImeComposingEvent({ nativeEvent: { isComposing: true }, keyCode: 13 }),
    true,
  );
  assert.equal(isImeComposingEvent({ isComposing: false, keyCode: 229 }), true);
  assert.equal(
    isImeComposingEvent({ nativeEvent: { isComposing: false, keyCode: 229 } }),
    true,
  );
  assert.equal(
    isImeComposingEvent({
      isComposing: false,
      keyCode: 13,
      nativeEvent: { isComposing: false, keyCode: 13 },
    }),
    false,
  );

  assert.equal(canSwitchQuickSwitcherTabByArrow(""), true);
  assert.equal(canSwitchQuickSwitcherTabByArrow(" "), false);
  assert.equal(canSwitchQuickSwitcherTabByArrow("部署"), false);

  assert.equal(isDesktopQuickSwitcherViewport(undefined), false);
  assert.equal(
    isDesktopQuickSwitcherViewport({
      innerWidth: 390,
      matchMedia: () => ({ matches: false }),
    }),
    false,
  );
  assert.equal(
    isDesktopQuickSwitcherViewport({
      innerWidth: 1280,
      matchMedia: () => ({ matches: true }),
    }),
    true,
  );
  assert.equal(
    isDesktopQuickSwitcherViewport({
      innerWidth: 768,
      matchMedia: undefined,
    }),
    true,
  );
});

test("桌面端底部快捷键提示文案具备中英文翻译", async () => {
  await i18n.changeLanguage("zh");
  assert.equal(i18n.t("选择"), "选择");
  assert.equal(i18n.t("切换分组"), "切换分组");
  assert.equal(i18n.t("打开"), "打开");
  assert.equal(i18n.t("关闭"), "关闭");

  await i18n.changeLanguage("en");
  assert.equal(i18n.t("选择"), "Select");
  assert.equal(i18n.t("切换分组"), "Switch tab");
  assert.equal(i18n.t("打开"), "Open");
  assert.equal(i18n.t("关闭"), "Close");

  await i18n.changeLanguage("zh");
});
