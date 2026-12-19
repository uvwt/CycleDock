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
)

// 强调级别决定前端网格里的位置与大小，是有限枚举而不是任意样式。
const (
	EmphasisHero      = "hero"
	EmphasisPrimary   = "primary"
	EmphasisSecondary = "secondary"
	EmphasisCompact   = "compact"
)

// 允许模型引用的可用动作：只描述“打开哪里”，不接受任意 URL、请求方法或参数。
const (
	ActionOpenCard    = "open_card"
	ActionOpenMessage = "open_message"
)

// 布局上限：限制单次模型输出与前端渲染的规模，避免成本与渲染无界。
const (
	maxSections          = 6
	maxSectionItems      = 8
	maxSectionTitleRunes = 40
	maxSectionHintRunes  = 60
)

// ComponentSpec 描述一个受控组件及模型可引用的边界。
type ComponentSpec struct {
	ID            string   `json:"id"`
	ItemKind      string   `json:"item_kind"`
	AIEnabled     bool     `json:"ai_selectable"`
	Emphases      []string `json:"emphases"`
	Actions       []string `json:"actions"`
	MaxSections   int      `json:"max_sections"`
	MaxItems      int      `json:"max_items"`
	RequiresItems bool     `json:"requires_items"`
	Description   string   `json:"description"`
}

var componentCatalog = []ComponentSpec{
	{
		ID:          ComponentSummary,
		ItemKind:    "summary",
		AIEnabled:   false,
		Emphases:    []string{EmphasisHero},
		MaxSections: 1,
		Description: "AI 结论与新鲜度，后端固定置顶。",
	},
	{
		ID:          ComponentStatStrip,
		ItemKind:    "stats",
		AIEnabled:   true,
		Emphases:    []string{EmphasisPrimary, EmphasisSecondary, EmphasisCompact},
		MaxSections: 1,
		Description: "程序核实的事实计数条（不引用条目，数量由后端计算）。",
	},
	{
		ID:            ComponentAttentionList,
		ItemKind:      "attention",
		AIEnabled:     true,
		Emphases:      []string{EmphasisPrimary, EmphasisSecondary, EmphasisCompact},
		Actions:       []string{ActionOpenCard, ActionOpenMessage},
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
		Actions:       []string{ActionOpenCard},
		MaxSections:   1,
		MaxItems:      maxSectionItems,
		RequiresItems: true,
		Description:   "例行正常的巡检与次要进展，默认放在次要位置。",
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
