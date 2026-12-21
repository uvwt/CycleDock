package overview

// 受控组件目录：首页工作台只能由后端注册表里的固定组件渲染，模型不能输出任意
// HTML/CSS/JS、链接或新组件。前端 registry 与这里的 ID 一一对应。
const (
	ComponentSummary       = "summary"
	ComponentStatStrip     = "stat_strip"
	ComponentAttentionList = "attention_list"
	ComponentCheckinBoard  = "checkin_board"
	ComponentRunningList   = "running_list"
	ComponentRoutineList   = "routine_list"
	ComponentTextBlock     = "text_block"
	ComponentBulletList    = "bullet_list"
	ComponentTimeline      = "timeline"
	ComponentMetricCard    = "metric_card"
	ComponentProgressCard  = "progress_card"
)

// 强调级别是大小语义（与宽高正交），仍是有限枚举而不是任意样式。
const (
	EmphasisHero      = "hero"
	EmphasisPrimary   = "primary"
	EmphasisSecondary = "secondary"
	EmphasisCompact   = "compact"
)

// 布局摆放：跨整行 / 半栏（两栏并排由相邻半栏区块组成），高低档位。
// 前端在窄屏会把半栏降为整行，不输出任意 CSS。
const (
	WidthFull = "full"
	WidthHalf = "half"

	HeightShort  = "short"
	HeightNormal = "normal"
	HeightTall   = "tall"
)

// 条目类组件可引用的真实条目种类；timeline 接受任意来源的真实条目。
const (
	ItemKindAny = "any"
)

// 允许模型引用的可用动作：只描述“打开哪里”，不接受任意 URL、请求方法或参数。
const (
	ActionOpenCard    = "open_card"
	ActionOpenMessage = "open_message"
)

// 布局与文本上限：限制单次模型输出与前端渲染的规模，避免成本与渲染无界。
// 前端 web/src/features/overview/overview-workbench.ts 里的同名常量必须与这里保持一致；
// maxSectionItems 是“每块条目上限”的唯一定义：后端拼接程序区块时按它截断，
// 前端渲染同样只取前 maxSectionItems 条，双方都把它当截断而不是非法内容。
const (
	// maxSections 从 10 放宽到 12（2026-12-22）。
	// 体积依据（可复核）：agent 包 TestStreamingLayoutLimitTrimsExcessSectionsAndPersists
	// 在同规模输入上给出 14 块 ≈ 5823 字节（约 416 字节/块），生产三次 layout_limit 的输出
	// 是 4398 / 5481 / 5824 字节、finish_reason=stop，换算即约 10.6 / 13.2 / 14 块——旧上限
	// 10 正好卡在这个区间的下沿，模型只是多排了两三块就被整份判废。
	// 渲染依据：前端主区是可滚动列表、半宽块按两列栅格成行（无区块数量上限），12 块正好
	// 6 整行，桌面与窄屏都不会破版（见 web/e2e/overview-layout-caps-proof.mjs 的同版截图）。
	// 放宽后仍由确定性裁剪 + 一次有界重试兜底，校验规则一条没松。
	maxSections = 12
	// maxAsideSections 是右栏（宽屏未选中事项时显示）允许的辅助区块数量上限。
	// 保持 2：前端 overview-workbench.ts 的 MAX_RAIL_SECTIONS 写死 2 并 slice(0, 2)，
	// 放宽后端只会让第三块被前端静默丢掉；且右栏是 330px 的窄列，堆三块会顶到首屏之外。
	maxAsideSections     = 2
	maxSectionItems      = 8
	maxSectionTitleRunes = 80
	maxSectionHintRunes  = 160
	maxIntroRunes        = 200
	maxTextBlockRunes    = 400
	maxBullets           = 6
	maxBulletRunes       = 240
	maxMarkdownLinks     = 6
)

// 单数字卡与进度卡只能引用后端算好的指标键，数值永远由后端从事实计算。
var metricKeys = []string{
	"critical",
	"warning",
	"pending_approvals",
	"review",
	"new_replies",
	"running",
	"checkin_total",
	"checkin_alerts",
	"routine_healthy",
	"attention_total",
}

var progressKeys = []string{
	"checkin_healthy",
	"running_elapsed",
}

func isMetricKey(key string) bool   { return containsString(metricKeys, key) }
func isProgressKey(key string) bool { return containsString(progressKeys, key) }

// ComponentSpec 描述一个受控组件及模型可引用的边界。
type ComponentSpec struct {
	ID            string   `json:"id"`
	ItemKind      string   `json:"item_kind"`
	AIEnabled     bool     `json:"ai_selectable"`
	Emphases      []string `json:"emphases"`
	Widths        []string `json:"widths"`
	Heights       []string `json:"heights"`
	Actions       []string `json:"actions"`
	MaxSections   int      `json:"max_sections"`
	MaxItems      int      `json:"max_items"`
	RequiresItems bool     `json:"requires_items"`
	Markdown      bool     `json:"markdown,omitempty"`
	Description   string   `json:"description"`
}

var standardWidths = []string{WidthFull, WidthHalf}
var standardHeights = []string{HeightShort, HeightNormal, HeightTall}

var componentCatalog = []ComponentSpec{
	{
		ID:          ComponentSummary,
		ItemKind:    "summary",
		AIEnabled:   false,
		Emphases:    []string{EmphasisHero},
		Widths:      []string{WidthFull},
		Heights:     []string{HeightNormal},
		MaxSections: 1,
		Description: "AI 结论与新鲜度，后端固定置顶。",
	},
	{
		ID:          ComponentStatStrip,
		ItemKind:    "stats",
		AIEnabled:   true,
		Emphases:    []string{EmphasisPrimary, EmphasisSecondary, EmphasisCompact},
		Widths:      []string{WidthFull, WidthHalf},
		Heights:     []string{HeightShort, HeightNormal},
		MaxSections: 1,
		Description: "程序核实的事实计数条（不引用条目，数量由后端计算）。",
	},
	{
		ID:            ComponentAttentionList,
		ItemKind:      "attention",
		AIEnabled:     true,
		Emphases:      []string{EmphasisPrimary, EmphasisSecondary, EmphasisCompact},
		Widths:        standardWidths,
		Heights:       standardHeights,
		Actions:       []string{ActionOpenCard, ActionOpenMessage},
		// 保持 3（2026-12-22 评估过 3→4，未放开）：前端能承载 4 块（已用 12 块夹具截图验证），
		// 但生产日志里没有「哪个组件重复超限」的频率证据——老日志只有 parse_kind=layout_limit。
		// 这次只放宽有体积证据的主区块数；等 parse_limit_component 落出数据再决定这一条。
		MaxSections:   3,
		MaxItems:      maxSectionItems,
		RequiresItems: true,
		Description:   "需要用户处理或查看的真实条目列表，可多次使用不同条目子集与标题。",
	},
	{
		ID:            ComponentCheckinBoard,
		ItemKind:      "checkin",
		AIEnabled:     true,
		Emphases:      []string{EmphasisPrimary, EmphasisSecondary, EmphasisCompact},
		Widths:        standardWidths,
		Heights:       standardHeights,
		Actions:       []string{ActionOpenCard},
		MaxSections:   1,
		MaxItems:      maxSectionItems,
		RequiresItems: true,
		Description:   "定时巡检健康看板：只展示后端解析的真实巡检状态、确认与关闭状态。",
	},
	{
		ID:            ComponentRunningList,
		ItemKind:      "running",
		AIEnabled:     true,
		Emphases:      []string{EmphasisPrimary, EmphasisSecondary, EmphasisCompact},
		Widths:        standardWidths,
		Heights:       standardHeights,
		Actions:       []string{ActionOpenCard},
		MaxSections:   1,
		MaxItems:      maxSectionItems,
		RequiresItems: true,
		Description:   "当前真实排队/运行中的执行，来自运行态而不是卡片状态推断。",
	},
	{
		ID:            ComponentRoutineList,
		ItemKind:      "routine",
		AIEnabled:     true,
		Emphases:      []string{EmphasisSecondary, EmphasisCompact},
		Widths:        standardWidths,
		Heights:       standardHeights,
		Actions:       []string{ActionOpenCard},
		MaxSections:   1,
		MaxItems:      maxSectionItems,
		RequiresItems: true,
		Description:   "例行正常的巡检与次要进展，默认放在次要位置。",
	},
	{
		ID:          ComponentTextBlock,
		ItemKind:    "text",
		AIEnabled:   true,
		Emphases:    []string{EmphasisPrimary, EmphasisSecondary, EmphasisCompact},
		Widths:      standardWidths,
		Heights:     standardHeights,
		MaxSections: 2,
		Markdown:    true,
		Description: "自由文本块：模型写一段受限 Markdown 说明（标题/列表/加粗/行内代码/站内链接），不引用条目。",
	},
	{
		ID:          ComponentBulletList,
		ItemKind:    "bullets",
		AIEnabled:   true,
		Emphases:    []string{EmphasisPrimary, EmphasisSecondary, EmphasisCompact},
		Widths:      standardWidths,
		Heights:     standardHeights,
		MaxSections: 2,
		MaxItems:    maxBullets,
		Markdown:    true,
		Description: "要点列表：模型写少量短要点（每点支持行内 Markdown），不引用条目。",
	},
	{
		ID:            ComponentTimeline,
		ItemKind:      ItemKindAny,
		AIEnabled:     true,
		Emphases:      []string{EmphasisPrimary, EmphasisSecondary, EmphasisCompact},
		Widths:        standardWidths,
		Heights:       standardHeights,
		Actions:       []string{ActionOpenCard, ActionOpenMessage},
		MaxSections:   2,
		MaxItems:      maxSectionItems,
		RequiresItems: true,
		Description:   "时间线 / 近期动态：按真实更新时间倒序展示引用到的任意来源条目（事实、新回复、巡检、运行中、例行）。",
	},
	{
		ID:          ComponentMetricCard,
		ItemKind:    "metric",
		AIEnabled:   true,
		Emphases:    []string{EmphasisPrimary, EmphasisSecondary, EmphasisCompact},
		Widths:      standardWidths,
		Heights:     []string{HeightShort, HeightNormal},
		MaxSections: 3,
		Description: "单个数字卡：模型只写标题与选指标键（critical/warning/pending_approvals/review/new_replies/running/checkin_total/checkin_alerts/routine_healthy/attention_total），数值由后端计算。",
	},
	{
		ID:          ComponentProgressCard,
		ItemKind:    "progress",
		AIEnabled:   true,
		Emphases:    []string{EmphasisPrimary, EmphasisSecondary, EmphasisCompact},
		Widths:      standardWidths,
		Heights:     []string{HeightShort, HeightNormal},
		MaxSections: 2,
		Description: "进度或计时卡：模型只写标题与选指标键（checkin_healthy 巡检健康占比 / running_elapsed 运行中任务已运行时长），数值由后端计算。",
	},
}

// ComponentCatalog 返回全部受控组件（含后端固定的 summary）。
func ComponentCatalog() []ComponentSpec {
	out := make([]ComponentSpec, len(componentCatalog))
	copy(out, componentCatalog)
	return out
}

// SelectableComponents 返回允许模型在 sections 里引用的组件。
func SelectableComponents() []ComponentSpec {
	out := make([]ComponentSpec, 0, len(componentCatalog))
	for _, spec := range componentCatalog {
		if spec.AIEnabled {
			out = append(out, spec)
		}
	}
	return out
}

func componentSpec(id string) (ComponentSpec, bool) {
	for _, spec := range componentCatalog {
		if spec.ID == id {
			return spec, true
		}
	}
	return ComponentSpec{}, false
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
