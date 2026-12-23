package overview

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/store"
)

const (
	// 每条消息输送给模型的正文上限（rune），避免把可见会话全文塞进提示。
	messageRunesLimit = 280
	// 布局版本：后端渲染契约版本，便于以后演进时识别旧快照。
	LayoutVersion = 1

	LayoutSourceAI      = "ai"
	LayoutSourceProgram = "program"

	SummarySourceAI      = "ai"
	SummarySourceProgram = "program"
)

// ViewItem 是返回给前端的单条概要事项（仅需处理类事实与新回复）。
type ViewItem struct {
	Kind           string `json:"kind"` // attention | checkin | running | routine
	Key            string `json:"key"`
	Category       string `json:"category"`
	Status         string `json:"status"`
	Urgency        string `json:"urgency"`
	Title          string `json:"title"`
	NextStep       string `json:"next_step"`
	AIRefined      bool   `json:"ai_refined"`
	CardID         string `json:"card_id"`
	CardKind       string `json:"card_kind"`
	MessageEventID string `json:"message_event_id,omitempty"`
	// 巡检/运行类事项的真实状态随之下发，前端不自行推断进度或健康度。
	WaitsForApproval   bool       `json:"waits_for_approval,omitempty"`
	ExecutionStatus    string     `json:"execution_status,omitempty"`
	ExecutionStartedAt *time.Time `json:"execution_started_at,omitempty"`
	CheckinAt          *time.Time `json:"checkin_at,omitempty"`
	CheckinDisabled    bool       `json:"checkin_disabled,omitempty"`
}

// RoutineHealthyItem 是例行正常巡检卡。
type RoutineHealthyItem struct {
	CardID string `json:"card_id"`
	Title  string `json:"title"`
}

// RoutineNoteView 是例行区里的次要进展条目。
type RoutineNoteView struct {
	CardID   string `json:"card_id"`
	CardKind string `json:"card_kind"`
	Title    string `json:"title"`
	Note     string `json:"note"`
}

// RoutineView 汇总不需要首屏突出的例行信息。
type RoutineView struct {
	HealthyOngoings []RoutineHealthyItem `json:"healthy_ongoings"`
	Notes           []RoutineNoteView    `json:"notes"`
}

// WaitsApprovalDetail 是「执行停在待放行」时唯一允许的进展说明：它只描述已核实的状态，
// 不暗示操作已经执行，也不再使用「正在执行」这种会与同卡的待放行提示打架的说法。
const WaitsApprovalDetail = "执行停在等待放行的工具调用上，放行后才会继续。"

// SectionItem 是某个受控组件里解析后的真实条目：状态、时间、来源与可用动作全部由后端按当前数据填入。
type SectionItem struct {
	Key                string     `json:"key"`
	Kind               string     `json:"kind"` // attention | checkin | running | routine
	Category           string     `json:"category,omitempty"`
	Status             string     `json:"status"`
	Urgency            string     `json:"urgency,omitempty"`
	Title              string     `json:"title"`
	Detail             string     `json:"detail,omitempty"`
	CardID             string     `json:"card_id,omitempty"`
	CardKind           string     `json:"card_kind,omitempty"`
	MessageEventID     string     `json:"message_event_id,omitempty"`
	UpdatedAt          *time.Time `json:"updated_at,omitempty"`
	ExecutionStatus    string     `json:"execution_status,omitempty"`
	ExecutionStartedAt *time.Time `json:"execution_started_at,omitempty"`
	// WaitsForApproval 表示这条事项的执行停在等待人工放行：前端据此显示「等待放行」，
	// 而不是把它当成正在推进的进度。
	WaitsForApproval bool       `json:"waits_for_approval,omitempty"`
	CheckinAt        *time.Time `json:"checkin_at,omitempty"`
	CheckinDisabled  bool       `json:"checkin_disabled,omitempty"`
	AIRefined        bool       `json:"ai_refined,omitempty"`
	Actions          []string   `json:"actions"`
}

// ViewMetric 是后端从实时事实算出的单数字卡：模型只挑指标键和标题，数值不可由模型给出。
type ViewMetric struct {
	Key   string `json:"key"`
	Value int    `json:"value"`
	Tone  string `json:"tone"` // critical | warning | info | neutral | ok
}

// ViewProgress 是后端算出的进度/计时卡：ratio 带百分比，elapsed 给出已持续时长。
type ViewProgress struct {
	Key     string `json:"key"`
	Kind    string `json:"kind"` // ratio | elapsed
	Percent *int   `json:"percent,omitempty"`
	Value   string `json:"value"`
	Total   string `json:"total,omitempty"`
}

// ViewSection 是渲染后的一个受控组件区块；Items 是当前实时解析的条目。
// Width/Height 是受控摆放枚举（full|half、short|normal|tall），Emphasis 保留为大小语义。
type ViewSection struct {
	Component string        `json:"component"`
	Emphasis  string        `json:"emphasis"`
	Width     string        `json:"width,omitempty"`
	Height    string        `json:"height,omitempty"`
	Title     string        `json:"title"`
	Hint      string        `json:"hint,omitempty"`
	Body      string        `json:"body,omitempty"`
	Bullets   []string      `json:"bullets,omitempty"`
	Metric    *ViewMetric   `json:"metric,omitempty"`
	Progress  *ViewProgress `json:"progress,omitempty"`
	AISourced bool          `json:"ai_sourced"`
	Items     []SectionItem `json:"items"`
}

// LayoutView 是首页工作台的布局方案。
type LayoutView struct {
	Version  int           `json:"version"`
	Source   string        `json:"source"` // ai | program
	Intro    string        `json:"intro,omitempty"`
	Sections []ViewSection `json:"sections"`
	// Aside 是宽屏右栏区块：只在未选中事项时显示，点选事项后前端让位给详情；
	// 为空时右栏整列收起，不再留空框。宽度由前端栅格固定，模型不能指定。
	Aside []ViewSection `json:"aside,omitempty"`
}

// ViewCounts 是程序实时计算的事实计数，不接受模型改写。
type ViewCounts struct {
	Critical         int `json:"critical"`
	Warning          int `json:"warning"`
	PendingApprovals int `json:"pending_approvals"`
	Review           int `json:"review"`
	NewReplies       int `json:"new_replies"`
	Running          int `json:"running"`
	CheckinTotal     int `json:"checkin_total"`
	CheckinAlerts    int `json:"checkin_alerts"`
	RoutineHealthy   int `json:"routine_healthy"`
	AttentionTotal   int `json:"attention_total"`
}

// View 是首页概要接口的完整响应。
type View struct {
	ProjectID     string      `json:"project_id"`
	State         string      `json:"state"`
	ErrorCode     string      `json:"error_code,omitempty"`
	Summary       string      `json:"summary"`
	SummarySource string      `json:"summary_source"` // ai | program
	GeneratedAt   *time.Time  `json:"generated_at,omitempty"`
	FactsAsOf     time.Time   `json:"facts_as_of"`
	Refreshing    bool        `json:"refreshing"`
	Layout        LayoutView  `json:"layout"`
	Counts        ViewCounts  `json:"counts"`
	Items         []ViewItem  `json:"items"`
	// Catalog 是按真实身份去重后的完整事项目录：正文可以按判断覆盖去重展示，
	// 但计数、分组、关键词检索和原卡入口都必须按这份目录计算，否则被判断引用过的
	// 事项会在侧栏里凭空消失。
	Catalog       []ViewItem  `json:"catalog"`
	Routine       RoutineView `json:"routine"`
	// Assessment 是跨卡局势判断；旧快照或程序回退时为空，前端退回旧的摘要展示。
	Assessment *ViewAssessment `json:"assessment,omitempty"`
}

// ViewAssessment 是返回给前端的跨卡判断：先回答用户要不要出手、先处理什么，再说明局势。
// 证据由后端按当前真实条目重新解析，模型只提供文字与 item_id 引用。
type ViewAssessment struct {
	Verdict    string                `json:"verdict"`
	Headline   string                `json:"headline"`
	Priorities []ViewAssessmentEntry `json:"priorities,omitempty"`
	Handling   []ViewAssessmentEntry `json:"handling,omitempty"`
	Watch      []ViewAssessmentEntry `json:"watch,omitempty"`
	Limits     string                `json:"limits,omitempty"`
}

// ViewAssessmentEntry 是判断里的一条；Evidence 始终是当前真实存在的条目。
type ViewAssessmentEntry struct {
	Title    string         `json:"title"`
	Why      string         `json:"why,omitempty"`
	Impact   string         `json:"impact,omitempty"`
	NextStep string         `json:"next_step,omitempty"`
	Owner    string         `json:"owner,omitempty"`
	Evidence []ViewEvidence `json:"evidence"`
}

// ViewEvidence 是一条可追溯的原卡入口：标题、状态与归属卡片全部来自当前事实，不是模型文本。
type ViewEvidence struct {
	Key            string `json:"key"`
	Title          string `json:"title"`
	Kind           string `json:"kind"` // attention | checkin | running | routine
	Category       string `json:"category,omitempty"`
	Status         string `json:"status"`
	CardID         string `json:"card_id,omitempty"`
	CardKind       string `json:"card_kind,omitempty"`
	MessageEventID string `json:"message_event_id,omitempty"`
	// WaitsForApproval 让证据胶囊也能说明「这条停在等你放行」，
	// 判断文案与证据不会一边说等放行、一边说正在推进。
	WaitsForApproval bool `json:"waits_for_approval,omitempty"`
}

type attentionEntry struct {
	item  SectionItem
	rank  int
	order int
}

// Render 把持久化的 AI 编排与当前程序事实合并成可信视图：
//   - 只有快照指纹与当前事实完全一致（state=ready）时才使用 AI 摘要与 AI 布局；
//     否则摘要、计数、布局、状态时间全部来自程序实时解析，避免旧文案与现状冲突。
//   - AI 布局里的条目 ID 逐个按当前真实数据重新解析；已消失/越权/已处理的条目被丢弃，
//     模型没有提及但仍需要用户处理的事实由程序补到布局末尾，漏报不会让事实消失。
func Render(source store.ProjectOverviewSource, snapshot store.ProjectOverviewSnapshot, modelReady bool, now time.Time) View {
	facts := BuildFacts(source)
	runningFacts := BuildRunningFacts(source)
	fingerprint := FingerprintSource(source)
	state := Evaluate(snapshot, fingerprint, modelReady, now)
	aiOK := state.State == StateReady

	set := buildCandidateSet(source, facts)
	sectionItems, catalog, routine := buildRenderContent(source, facts, set, snapshot, aiOK)
	resolver := buildMarkdownResolver(source)

	view := View{
		ProjectID:  source.ProjectID.String(),
		State:      state.State,
		ErrorCode:  state.ErrorCode,
		FactsAsOf:  now.UTC(),
		Refreshing: state.Refreshing,
		Layout:     LayoutView{Version: LayoutVersion},
		Counts:     computeCounts(source, facts, sectionItems, set),
		Items:      make([]ViewItem, 0, len(catalog)),
		Catalog:    make([]ViewItem, 0, len(catalog)),
		Routine:    routine,
	}
	// 事项目录与「待处理清单」共用同一份投影：目录按真实身份（key）去重且顺序稳定，
	// 首页的计数、分组与关键词检索都按它算，正文区块只负责展示（允许按判断覆盖去重）。
	// items 仍是待处理事项的对外口径（告警/待批准/待验收/新回复），语义与顺序不变。
	for _, item := range catalog {
		viewItem := toViewItem(item)
		view.Catalog = append(view.Catalog, viewItem)
		if item.Kind == "attention" {
			view.Items = append(view.Items, viewItem)
		}
	}

	if aiOK {
		if !snapshot.GeneratedAt.IsZero() {
			generatedAt := snapshot.GeneratedAt.UTC()
			view.GeneratedAt = &generatedAt
		}
		view.Summary = snapshot.Summary
		view.SummarySource = SummarySourceAI
	} else {
		view.Summary = programSummary(view.Counts)
		view.SummarySource = SummarySourceProgram
	}

	aiSections := make([]ViewSection, 0)
	// covered 是判断里已展示的事项键；没有判断时为空，旧的程序布局与旧快照口径完全不变。
	var covered map[string]bool
	doc := DecodeStoredLayout(snapshot.LayoutJSON)
	if aiOK {
		if intro, err := sanitizeMarkdown("intro", doc.Intro, maxIntroRunes, resolver); err == nil {
			view.Layout.Intro = intro
		}
		// 判断里的证据按当前真实条目重新解析：已消失的引用直接丢掉，不展示无法核实的结论。
		view.Assessment = resolveAssessment(doc.Assessment, sectionItems)
		// 判断里已经讲清楚的事项不再作为同一条待办重复列出：正文与右栏都把它们当作已展示跳过。
		covered = assessmentCoverage(view.Assessment)
		aiSections = resolveAISections(
			doc.Sections,
			sectionItems,
			resolver,
			buildMetricViews(view.Counts),
			buildProgressViews(source, set, sectionItems, now),
			covered,
		)
	}
	placed := make(map[string]bool)
	layoutSections := []ViewSection{{
		Component: ComponentSummary,
		Emphasis:  EmphasisHero,
		Width:     WidthFull,
		Height:    HeightNormal,
		Title:     "概要",
		AISourced: aiOK,
		Items:     make([]SectionItem, 0),
	}}
	if len(aiSections) > 0 {
		view.Layout.Source = LayoutSourceAI
		for _, section := range aiSections {
			layoutSections = append(layoutSections, section)
			for _, item := range section.Items {
				placed[item.Key] = true
			}
			if section.Component == ComponentStatStrip {
				placed[ComponentStatStrip] = true
			}
		}
	} else {
		view.Layout.Source = LayoutSourceProgram
	}
	if aiOK && view.Assessment != nil {
		// 有判断时正文走精选：分析覆盖全部事实，正文只保留 AI 选中的区块；
		// 没进正文的待处理事实与运行态集中进一个紧凑的可追溯区块，不再按类别逐块补齐。
		layoutSections = append(layoutSections, supplementSections(facts, runningFacts, sectionItems, placed, covered)...)
	} else {
		// 程序回退或旧快照（没有判断）：保持确定性完整程序布局，已存概要的显示口径不变。
		layoutSections = append(layoutSections, programSections(facts, runningFacts, sectionItems, placed)...)
	}
	view.Layout.Sections = layoutSections
	if aiOK {
		// 右栏只放主区没有的辅助区块：整页已出现（含已归入判断）的条目不再重复渲染，
		// 避免同一事项出现两处。
		asideSkip := make(map[string]bool, len(placed)+len(covered))
		for key := range placed {
			asideSkip[key] = true
		}
		for key := range covered {
			asideSkip[key] = true
		}
		view.Layout.Aside = resolveAISections(
			doc.Aside,
			sectionItems,
			resolver,
			buildMetricViews(view.Counts),
			buildProgressViews(source, set, sectionItems, now),
			asideSkip,
		)
	}
	return view
}

// toViewItem 把目录条目投影成对外事项：状态、时间与卡片入口全部来自当前事实，
// 前端按它渲染正文、分组结果与搜索命中，不自行推断状态。
func toViewItem(item SectionItem) ViewItem {
	return ViewItem{
		Kind:               item.Kind,
		Key:                item.Key,
		Category:           item.Category,
		Status:             item.Status,
		Urgency:            item.Urgency,
		Title:              item.Title,
		NextStep:           item.Detail,
		AIRefined:          item.AIRefined,
		CardID:             item.CardID,
		CardKind:           item.CardKind,
		MessageEventID:     item.MessageEventID,
		WaitsForApproval:   item.WaitsForApproval,
		ExecutionStatus:    item.ExecutionStatus,
		ExecutionStartedAt: item.ExecutionStartedAt,
		CheckinAt:          item.CheckinAt,
		CheckinDisabled:    item.CheckinDisabled,
	}
}

// buildRenderContent 按当前真实数据构建所有可解析条目（键 → SectionItem）、
// 完整事项目录与例行视图。目录与正文展示无关：正文可以按判断覆盖去重，
// 目录必须保留每一条真实事项，前端才能按它算计数、分组与搜索。
func buildRenderContent(
	source store.ProjectOverviewSource,
	facts []Fact,
	set candidateSet,
	snapshot store.ProjectOverviewSnapshot,
	aiOK bool,
) (map[string]SectionItem, []SectionItem, RoutineView) {
	items := make(map[string]SectionItem)
	// catalogKeys 记录目录里的条目顺序：正文按判断覆盖去重不影响这份顺序与完整性。
	catalogKeys := make([]string, 0, len(facts)+len(set.messageByID))
	routine := RoutineView{HealthyOngoings: make([]RoutineHealthyItem, 0), Notes: make([]RoutineNoteView, 0)}

	storedItems := make(map[string]StoredItem)
	if aiOK {
		for _, stored := range DecodeStoredItems(snapshot.ItemsJSON) {
			if stored.FactKey != "" {
				if _, exists := storedItems[stored.FactKey]; !exists {
					storedItems[stored.FactKey] = stored
				}
			} else if strings.TrimSpace(stored.CardID) != "" {
				key := idPrefixMessage + strings.TrimSpace(stored.CardID)
				if _, exists := storedItems[key]; !exists {
					storedItems[key] = stored
				}
			}
		}
	}

	attention := make([]attentionEntry, 0, len(facts))
	for _, fact := range facts {
		card := set.cards[fact.CardID.String()]
		item := SectionItem{
			Key:      fact.Key,
			Kind:     "attention",
			Category: fact.Category,
			Status:   fact.Status,
			Urgency:  fact.Urgency,
			Title:    fallbackTitle(card.Title, "未命名卡片"),
			Detail:   DefaultNextStep(fact.Status),
			CardID:   fact.CardID.String(),
			CardKind: fact.CardKind,
			Actions:  append([]string(nil), ActionOpenCard),
		}
		if !card.UpdatedAt.IsZero() {
			updated := card.UpdatedAt.UTC()
			item.UpdatedAt = &updated
		}
		if fact.WaitsApproval {
			item.WaitsForApproval = true
			if fact.Type == "running_attempt" {
				item.Detail = WaitsApprovalDetail
			}
		}
		if card.CurrentAttemptStatus == StatusRunning || card.CurrentAttemptStatus == StatusQueued {
			// 真实执行状态随条目展示，只来自当前 Attempt，不从卡片状态推断。
			item.ExecutionStatus = card.CurrentAttemptStatus
			if !card.CurrentAttemptStartedAt.IsZero() {
				started := card.CurrentAttemptStartedAt.UTC()
				item.ExecutionStartedAt = &started
			}
		}
		if stored, ok := storedItems[fact.Key]; ok {
			if title := strings.TrimSpace(stored.Title); title != "" {
				item.Title = title
			}
			if next := strings.TrimSpace(stored.NextStep); next != "" {
				item.Detail = next
			}
			item.AIRefined = true
		}
		items[fact.Key] = item
		attention = append(attention, attentionEntry{item: item, rank: fact.Rank})
	}

	messageKeys := make([]string, 0, len(set.messageByID))
	for key := range set.messageByID {
		messageKeys = append(messageKeys, key)
	}
	sort.Slice(messageKeys, func(i, j int) bool {
		left, right := set.messageByID[messageKeys[i]], set.messageByID[messageKeys[j]]
		if !left.UpdatedAt.Equal(right.UpdatedAt) {
			return left.UpdatedAt.After(right.UpdatedAt)
		}
		return messageKeys[i] < messageKeys[j]
	})
	for index, key := range messageKeys {
		card := set.messageByID[key]
		item := SectionItem{
			Key:      key,
			Kind:     "attention",
			Category: CategoryMessage,
			Status:   StatusNewReply,
			Urgency:  UrgencyNormal,
			Title:    fallbackTitle(card.Title, "未命名卡片"),
			Detail:   DefaultNextStep(StatusNewReply),
			CardID:   card.ID.String(),
			CardKind: card.Kind,
			Actions:  append([]string(nil), ActionOpenCard),
		}
		if !card.UpdatedAt.IsZero() {
			updated := card.UpdatedAt.UTC()
			item.UpdatedAt = &updated
		}
		if len(card.Messages) > 0 {
			item.MessageEventID = card.Messages[0].EventID.String()
			item.Actions = []string{ActionOpenCard, ActionOpenMessage}
		}
		if stored, ok := storedItems[key]; ok && strings.TrimSpace(stored.CardID) == card.ID.String() {
			if title := strings.TrimSpace(stored.Title); title != "" {
				item.Title = title
			}
			if next := strings.TrimSpace(stored.NextStep); next != "" {
				item.Detail = next
			}
			item.AIRefined = true
		}
		items[key] = item
		attention = append(attention, attentionEntry{item: item, rank: 4, order: index})
	}

	checkinCards := make([]store.OverviewCard, 0, len(set.checkinByID))
	for _, card := range set.checkinByID {
		checkinCards = append(checkinCards, card)
	}
	sort.Slice(checkinCards, func(i, j int) bool {
		left, right := checkinDisplayRank(CheckinStatus(checkinCards[i])), checkinDisplayRank(CheckinStatus(checkinCards[j]))
		if left != right {
			return left < right
		}
		if !checkinCards[i].LastCheckinAt.Equal(checkinCards[j].LastCheckinAt) {
			return checkinCards[i].LastCheckinAt.After(checkinCards[j].LastCheckinAt)
		}
		return checkinCards[i].ID.String() < checkinCards[j].ID.String()
	})
	for _, card := range checkinCards {
		status := CheckinStatus(card)
		item := SectionItem{
			Key:             idPrefixCheckin + card.ID.String(),
			Kind:            "checkin",
			Status:          status,
			Title:           fallbackTitle(card.Title, "未命名定时任务"),
			CardID:          card.ID.String(),
			CardKind:        "ongoing",
			CheckinDisabled: status == "disabled",
			Actions:         []string{ActionOpenCard},
		}
		if !card.UpdatedAt.IsZero() {
			updated := card.UpdatedAt.UTC()
			item.UpdatedAt = &updated
		}
		// 关闭巡检与从未巡检不暴露任何旧巡检时间/健康度。
		if status != "disabled" && status != "unknown" && !card.LastCheckinAt.IsZero() {
			checked := card.LastCheckinAt.UTC()
			item.CheckinAt = &checked
		}
		items[item.Key] = item
		catalogKeys = append(catalogKeys, item.Key)
	}

	for _, fact := range BuildRunningFacts(source) {
		card := set.cards[fact.CardID.String()]
		item := SectionItem{
			Key:             fact.Key,
			Kind:            "running",
			Category:        CategoryActivity,
			Status:          fact.Status,
			Urgency:         UrgencyLow,
			Title:           fallbackTitle(fact.CardTitle, "未命名卡片"),
			Detail:          DefaultNextStep(fact.Status),
			CardID:          fact.CardID.String(),
			CardKind:        fact.CardKind,
			ExecutionStatus: card.CurrentAttemptStatus,
			Actions:         []string{ActionOpenCard},
		}
		if fact.WaitsApproval {
			item.WaitsForApproval = true
			item.Detail = WaitsApprovalDetail
		}
		if !card.CurrentAttemptStartedAt.IsZero() {
			started := card.CurrentAttemptStartedAt.UTC()
			item.ExecutionStartedAt = &started
			item.UpdatedAt = &started
		}
		items[fact.Key] = item
		catalogKeys = append(catalogKeys, fact.Key)
	}

	healthyCards := make([]store.OverviewCard, 0, len(set.routineHealthyByID))
	for _, card := range set.routineHealthyByID {
		healthyCards = append(healthyCards, card)
	}
	sort.Slice(healthyCards, func(i, j int) bool {
		if healthyCards[i].Title != healthyCards[j].Title {
			return healthyCards[i].Title < healthyCards[j].Title
		}
		return healthyCards[i].ID.String() < healthyCards[j].ID.String()
	})
	for _, card := range healthyCards {
		title := fallbackTitle(card.Title, "未命名定时任务")
		routine.HealthyOngoings = append(routine.HealthyOngoings, RoutineHealthyItem{CardID: card.ID.String(), Title: title})
		key := idPrefixRoutine + card.ID.String()
		item := SectionItem{
			Key:      key,
			Kind:     "routine",
			Status:   "healthy",
			Title:    title,
			CardID:   card.ID.String(),
			CardKind: "ongoing",
			Actions:  []string{ActionOpenCard},
		}
		if !card.LastCheckinAt.IsZero() {
			checked := card.LastCheckinAt.UTC()
			item.CheckinAt = &checked
		}
		if !card.UpdatedAt.IsZero() {
			updated := card.UpdatedAt.UTC()
			item.UpdatedAt = &updated
		}
		items[key] = item
		catalogKeys = append(catalogKeys, key)
	}

	if aiOK {
		for _, note := range DecodeStoredRoutine(snapshot.RoutineJSON) {
			if len(routine.Notes) >= maxRoutineNotes {
				break
			}
			text := strings.Join(strings.Fields(note.Note), " ")
			if text == "" {
				continue
			}
			cardID, err := uuid.Parse(strings.TrimSpace(note.CardID))
			if err != nil {
				continue
			}
			card, ok := set.cards[cardID.String()]
			if !ok || IsTerminal(card) {
				continue
			}
			if _, isFact := set.attentionByID[cardFactKey(facts, cardID)]; isFact {
				// 已进入待处理事实的卡片不再作为“次要进展”展示，避免结论冲突。
				continue
			}
			key := idPrefixRoutine + card.ID.String()
			if _, exists := items[key]; exists {
				if dupNote(&routine, cardID.String()) {
					continue
				}
				routine.Notes = append(routine.Notes, RoutineNoteView{
					CardID:   cardID.String(),
					CardKind: card.Kind,
					Title:    fallbackTitle(card.Title, "未命名卡片"),
					Note:     text,
				})
				item := items[key]
				item.Detail = text
				items[key] = item
				continue
			}
			title := fallbackTitle(card.Title, "未命名卡片")
			routine.Notes = append(routine.Notes, RoutineNoteView{
				CardID:   cardID.String(),
				CardKind: card.Kind,
				Title:    title,
				Note:     text,
			})
			item := SectionItem{
				Key:       key,
				Kind:      "routine",
				Category:  CategoryActivity,
				Status:    "note",
				Title:     title,
				Detail:    text,
				CardID:    card.ID.String(),
				CardKind:  card.Kind,
				AIRefined: true,
				Actions:   []string{ActionOpenCard},
			}
			if !card.UpdatedAt.IsZero() {
				updated := card.UpdatedAt.UTC()
				item.UpdatedAt = &updated
			}
			items[key] = item
			catalogKeys = append(catalogKeys, key)
		}
	}
	sort.SliceStable(attention, func(i, j int) bool {
		if attention[i].rank != attention[j].rank {
			return attention[i].rank < attention[j].rank
		}
		left, right := attention[i].item.UpdatedAt, attention[j].item.UpdatedAt
		if left != nil && right != nil && !left.Equal(*right) {
			return left.Before(*right)
		}
		if (left == nil) != (right == nil) {
			return left != nil
		}
		if attention[i].order != attention[j].order {
			return attention[i].order < attention[j].order
		}
		return attention[i].item.Key < attention[j].item.Key
	})
	// 目录按真实身份（key）去重：先输出排序好的待处理事项，再补巡检/运行/例行事项。
	// 巡检、运行与例行不能因为正文被判断覆盖就从目录里消失，它们仍要能被计数与检索。
	catalog := make([]SectionItem, 0, len(items))
	seenKeys := make(map[string]bool, len(items))
	appendCatalog := func(key string) {
		item, ok := items[key]
		if !ok || seenKeys[key] {
			return
		}
		seenKeys[key] = true
		catalog = append(catalog, item)
	}
	for _, entry := range attention {
		appendCatalog(entry.item.Key)
	}
	for _, key := range catalogKeys {
		appendCatalog(key)
	}
	return items, catalog, routine
}

func cardFactKey(facts []Fact, cardID uuid.UUID) string {
	for _, fact := range facts {
		if fact.CardID == cardID {
			return fact.Key
		}
	}
	return ""
}

func dupNote(routine *RoutineView, cardID string) bool {
	for _, note := range routine.Notes {
		if note.CardID == cardID {
			return true
		}
	}
	return false
}

func fallbackTitle(title, fallback string) string {
	if strings.TrimSpace(title) == "" {
		return fallback
	}
	return title
}

func checkinDisplayRank(status string) int {
	switch status {
	case "critical":
		return 0
	case "warning":
		return 1
	case "acknowledged":
		return 2
	case "unknown":
		return 3
	case "disabled":
		return 4
	default:
		return 5
	}
}

// computeCounts 由程序实时统计事实数量，不接受模型数字。
func computeCounts(source store.ProjectOverviewSource, facts []Fact, items map[string]SectionItem, set candidateSet) ViewCounts {
	counts := ViewCounts{AttentionTotal: len(facts) + len(set.messageByID)}
	for _, fact := range facts {
		switch fact.Category {
		case CategoryAlert:
			if fact.Status == StatusCritical {
				counts.Critical++
			} else if fact.Status == StatusWarning {
				counts.Warning++
			}
		case CategoryApproval:
			counts.PendingApprovals++
		case CategoryReview:
			counts.Review++
		}
	}
	counts.NewReplies = len(set.messageByID)
	counts.Running = len(BuildRunningFacts(source))
	counts.RoutineHealthy = len(set.routineHealthyByID)
	for key := range set.checkinByID {
		counts.CheckinTotal++
		if item, ok := items[key]; ok && (item.Status == "critical" || item.Status == "warning") {
			counts.CheckinAlerts++
		}
	}
	return counts
}

// programSummary 是程序实时生成的中性事实摘要：只在 AI 结论不可用/过期时使用，不含任何猜测。
func programSummary(counts ViewCounts) string {
	parts := make([]string, 0, 4)
	if counts.Critical > 0 {
		parts = append(parts, fmt.Sprintf("%d 项巡检异常待处理", counts.Critical))
	}
	if counts.Warning > 0 {
		parts = append(parts, fmt.Sprintf("%d 项巡检需留意", counts.Warning))
	}
	if counts.PendingApprovals > 0 {
		parts = append(parts, fmt.Sprintf("%d 个工具审批待确认", counts.PendingApprovals))
	}
	if counts.Review > 0 {
		parts = append(parts, fmt.Sprintf("%d 项任务待验收", counts.Review))
	}
	if counts.NewReplies > 0 {
		parts = append(parts, fmt.Sprintf("%d 个会话有新回复", counts.NewReplies))
	}
	if len(parts) == 0 {
		if counts.Running > 0 {
			return fmt.Sprintf("%d 项任务正在运行，当前没有需要你处理的异常或确认事项。", counts.Running)
		}
		return "当前没有需要你处理的异常或确认事项。"
	}
	text := strings.Join(parts, "，") + "。"
	if counts.Running > 0 {
		text += fmt.Sprintf("另有 %d 项任务正在运行。", counts.Running)
	}
	return text
}

// buildMetricViews 把程序实时计算的计数转换成单数字卡候选值；模型只能引用其中的键。
func buildMetricViews(counts ViewCounts) map[string]ViewMetric {
	values := map[string]int{
		"critical":          counts.Critical,
		"warning":           counts.Warning,
		"pending_approvals": counts.PendingApprovals,
		"review":            counts.Review,
		"new_replies":       counts.NewReplies,
		"running":           counts.Running,
		"checkin_total":     counts.CheckinTotal,
		"checkin_alerts":    counts.CheckinAlerts,
		"routine_healthy":   counts.RoutineHealthy,
		"attention_total":   counts.AttentionTotal,
	}
	out := make(map[string]ViewMetric, len(values))
	for _, key := range metricKeys {
		value, ok := values[key]
		if !ok {
			continue
		}
		out[key] = ViewMetric{Key: key, Value: value, Tone: metricTone(key, value)}
	}
	return out
}

func metricTone(key string, value int) string {
	switch key {
	case "critical":
		if value > 0 {
			return "critical"
		}
		return "ok"
	case "warning", "pending_approvals", "review":
		if value > 0 {
			return "warning"
		}
		return "ok"
	case "running":
		if value > 0 {
			return "info"
		}
		return "neutral"
	default:
		return "neutral"
	}
}

// buildProgressViews 只用程序核实的真实数据计算进度/计时：没有对应事实时该卡不可用，绝不编造数字。
func buildProgressViews(source store.ProjectOverviewSource, set candidateSet, items map[string]SectionItem, now time.Time) map[string]ViewProgress {
	out := make(map[string]ViewProgress)
	healthy, total := 0, 0
	for key := range set.checkinByID {
		total++
		if item, ok := items[key]; ok && item.Status == "healthy" {
			healthy++
		}
	}
	if total > 0 {
		percent := int(math.Round(float64(healthy) * 100 / float64(total)))
		out["checkin_healthy"] = ViewProgress{
			Key:     "checkin_healthy",
			Kind:    "ratio",
			Percent: &percent,
			Value:   strconv.Itoa(healthy),
			Total:   strconv.Itoa(total),
		}
	}
	earliest := time.Time{}
	for _, fact := range BuildRunningFacts(source) {
		card := set.cards[fact.CardID.String()]
		started := card.CurrentAttemptStartedAt
		if !started.IsZero() && (earliest.IsZero() || started.Before(earliest)) {
			earliest = started
		}
	}
	if !earliest.IsZero() {
		elapsed := now.Sub(earliest)
		if elapsed < 0 {
			elapsed = 0
		}
		out["running_elapsed"] = ViewProgress{Key: "running_elapsed", Kind: "elapsed", Value: formatElapsed(elapsed)}
	}
	return out
}

func formatElapsed(d time.Duration) string {
	if d < time.Minute {
		return "刚刚开始"
	}
	hours := int(d / time.Hour)
	minutes := int((d % time.Hour) / time.Minute)
	if hours > 0 {
		return fmt.Sprintf("%d 小时 %d 分钟", hours, minutes)
	}
	return fmt.Sprintf("%d 分钟", minutes)
}

// resolveAISections 用当前数据解析 AI 保存的布局引用：
// 未知组件/强调级别（理论上不会存下）跳过；宽度/高度非法时退回整行/常规高度；
// 文本类组件重新按白名单清洗 Markdown 并丢弃解析不到真实卡片/消息的链接；
// 数字/进度卡只使用后端当前算出的值（指标不可用则跳过该卡）；
// 引用已不存在或已处理的条目被丢弃；组件的动作按“模型选择 ∩ 该条目真实可用动作”收敛。
func resolveAISections(
	layoutSections []LayoutSection,
	items map[string]SectionItem,
	resolver markdownResolver,
	metrics map[string]ViewMetric,
	progresses map[string]ViewProgress,
	// skip 是已经出现在整页其他位置的条目键（主区已渲染的），右栏不再重复。
	skip map[string]bool,
) []ViewSection {
	resolved := make([]ViewSection, 0, len(layoutSections))
	used := make(map[string]bool, len(skip))
	for key := range skip {
		used[key] = true
	}
	statStripPlaced := false
	for _, saved := range layoutSections {
		spec, ok := componentSpec(saved.Component)
		if !ok || !spec.AIEnabled {
			continue
		}
		if !containsString(spec.Emphases, saved.Emphasis) {
			continue
		}
		width := saved.Width
		if !containsString(spec.Widths, width) {
			width = WidthFull
		}
		height := saved.Height
		if !containsString(spec.Heights, height) {
			height = HeightNormal
		}
		title := fallbackTitle(strings.TrimSpace(saved.Title), spec.ID)
		hint, err := sanitizeMarkdown("section hint", saved.Hint, maxSectionHintRunes, resolver)
		if err != nil {
			hint = ""
		}
		section := ViewSection{
			Component: spec.ID,
			Emphasis:  saved.Emphasis,
			Width:     width,
			Height:    height,
			Title:     title,
			Hint:      strings.TrimSpace(hint),
			AISourced: true,
			Items:     make([]SectionItem, 0),
		}
		switch spec.ItemKind {
		case "stats":
			if statStripPlaced {
				continue
			}
			statStripPlaced = true
			resolved = append(resolved, section)
			continue
		case "text":
			body, bodyErr := sanitizeMarkdown("section body", saved.Body, maxTextBlockRunes, resolver)
			if bodyErr != nil || strings.TrimSpace(body) == "" {
				continue
			}
			section.Body = body
			resolved = append(resolved, section)
			continue
		case "bullets":
			for _, rawBullet := range saved.Bullets {
				if len(section.Bullets) >= maxBullets {
					break
				}
				bullet, bulletErr := sanitizeMarkdown("bullet", rawBullet, maxBulletRunes, resolver)
				if bulletErr != nil || strings.TrimSpace(bullet) == "" {
					continue
				}
				section.Bullets = append(section.Bullets, bullet)
			}
			if len(section.Bullets) == 0 {
				continue
			}
			resolved = append(resolved, section)
			continue
		case "metric":
			metric, exists := metrics[saved.Metric]
			if !exists {
				continue
			}
			value := metric
			section.Metric = &value
			resolved = append(resolved, section)
			continue
		case "progress":
			progress, exists := progresses[saved.Progress]
			if !exists {
				continue
			}
			value := progress
			section.Progress = &value
			resolved = append(resolved, section)
			continue
		}
		sectionItems := make([]SectionItem, 0, len(saved.ItemIDs))
		for _, id := range saved.ItemIDs {
			if used[id] {
				continue
			}
			item, exists := items[id]
			if !exists {
				continue
			}
			if spec.ItemKind != ItemKindAny && item.Kind != spec.ItemKind {
				continue
			}
			item.Actions = resolveActions(spec, saved.Actions, item)
			sectionItems = append(sectionItems, item)
			used[id] = true
		}
		if len(sectionItems) == 0 {
			continue
		}
		if spec.ID == ComponentTimeline {
			// 时间线按程序核实的真实更新时间倒序，模型只决定放哪些条目与标题。
			sort.SliceStable(sectionItems, func(i, j int) bool {
				left, right := sectionItems[i].UpdatedAt, sectionItems[j].UpdatedAt
				if left == nil || right == nil {
					return left != nil && right == nil
				}
				return left.After(*right)
			})
		}
		section.Items = sectionItems
		resolved = append(resolved, section)
	}
	return resolved
}

func availableItemActions(item SectionItem) []string {
	actions := make([]string, 0, 2)
	if item.CardID != "" {
		actions = append(actions, ActionOpenCard)
	}
	if item.MessageEventID != "" {
		actions = append(actions, ActionOpenMessage)
	}
	return actions
}

// resolveActions 收敛 AI 选择的动作：只保留组件允许且该条目真实可用的动作；为空时用组件默认集合。
func resolveActions(spec ComponentSpec, requested []string, item SectionItem) []string {
	allowed := make([]string, 0, len(spec.Actions))
	for _, candidate := range availableItemActions(item) {
		if containsString(spec.Actions, candidate) {
			allowed = append(allowed, candidate)
		}
	}
	if len(requested) == 0 {
		return allowed
	}
	out := make([]string, 0, len(requested))
	for _, action := range requested {
		if containsString(allowed, action) && !containsString(out, action) {
			out = append(out, action)
		}
	}
	if len(out) == 0 {
		return allowed
	}
	return out
}

// resolveAssessment 把持久化的判断解析成可展示视图：每条证据都必须命中当前真实条目，
// 命不中的引用被丢弃；证据全丢的条目不展示（只剩文字没有可核实依据）。
// action_needed 却拿不出任何一条可核实证据时整块判断不展示，退回旧的摘要口径。
func resolveAssessment(raw *Assessment, items map[string]SectionItem) *ViewAssessment {
	if raw == nil || strings.TrimSpace(raw.Headline) == "" {
		return nil
	}
	resolveEntries := func(entries []AssessmentEntry) []ViewAssessmentEntry {
		out := make([]ViewAssessmentEntry, 0, len(entries))
		for _, entry := range entries {
			evidence := make([]ViewEvidence, 0, len(entry.EvidenceIDs))
			for _, id := range entry.EvidenceIDs {
				item, ok := items[id]
				if !ok {
					continue
				}
				evidence = append(evidence, ViewEvidence{
					Key:              item.Key,
					Title:            item.Title,
					Kind:             item.Kind,
					Category:         item.Category,
					Status:           item.Status,
					CardID:           item.CardID,
					CardKind:         item.CardKind,
					MessageEventID:   item.MessageEventID,
					WaitsForApproval: item.WaitsForApproval,
				})
			}
			if len(evidence) == 0 {
				continue
			}
			out = append(out, ViewAssessmentEntry{
				Title:    entry.Title,
				Why:      entry.Why,
				Impact:   entry.Impact,
				NextStep: entry.NextStep,
				Owner:    entry.Owner,
				Evidence: evidence,
			})
		}
		return out
	}
	priorities := resolveEntries(raw.Priorities)
	if raw.Verdict == VerdictActionNeeded && len(priorities) == 0 {
		return nil
	}
	return &ViewAssessment{
		Verdict:    raw.Verdict,
		Headline:   raw.Headline,
		Priorities: priorities,
		Handling:   resolveEntries(raw.Handling),
		Watch:      resolveEntries(raw.Watch),
		Limits:     raw.Limits,
	}
}

// assessmentCoverage 返回判断里已经讲清楚的事项键：判断是整页的观念核心，同一件事再作为
// 一条待办出现在正文或可追溯区块里，就成了用户报告的「上面合成一件事、下面又拆开列一遍」。
// 把这些键当作「已展示」跳过，原卡入口仍留在判断的证据胶囊上，独立的事项一条都不动。
func assessmentCoverage(assessment *ViewAssessment) map[string]bool {
	if assessment == nil {
		return nil
	}
	covered := make(map[string]bool)
	for _, group := range [][]ViewAssessmentEntry{assessment.Priorities, assessment.Handling, assessment.Watch} {
		for _, entry := range group {
			for _, evidence := range entry.Evidence {
				if evidence.Key != "" {
					covered[evidence.Key] = true
				}
			}
		}
	}
	if len(covered) == 0 {
		return nil
	}
	return covered
}

// supplementSections 是「有判断」时的正文补全：正文由 AI 精选，这里只兜住两件事——
//  1. AI 没提到的待处理事实、新回复与运行中条目不能消失：合并进一个紧凑的
//     「其余事项（可追溯）」时间线区块，保留原卡入口；同一张卡只出现一次。
//  2. 实时计数条仍是必需组件（前端也按同一规则补），缺失时补一个紧凑计数条。
//
// 例行正常巡检与无害的巡检状态不在这里逐卡铺开：它们只体现在计数与例行区，
// 不再把每张健康卡摆到首屏。真正需要留意的巡检异常已经在 facts 里，会进上面的可追溯区块。
func supplementSections(facts []Fact, runningFacts []Fact, items map[string]SectionItem, placed map[string]bool, covered map[string]bool) []ViewSection {
	sections := make([]ViewSection, 0, 2)
	keys := make([]string, 0, len(facts)+len(runningFacts))
	for _, fact := range facts {
		if !placed[fact.Key] && !covered[fact.Key] {
			keys = append(keys, fact.Key)
		}
	}
	messageKeys := make([]string, 0)
	for key, item := range items {
		if item.Kind == "attention" && item.Category == CategoryMessage && !placed[key] && !covered[key] {
			messageKeys = append(messageKeys, key)
		}
	}
	sort.Slice(messageKeys, func(i, j int) bool {
		left, right := items[messageKeys[i]], items[messageKeys[j]]
		if left.UpdatedAt != nil && right.UpdatedAt != nil && !left.UpdatedAt.Equal(*right.UpdatedAt) {
			return left.UpdatedAt.After(*right.UpdatedAt)
		}
		return messageKeys[i] < messageKeys[j]
	})
	keys = append(keys, messageKeys...)
	for _, fact := range runningFacts {
		if !placed[fact.Key] && !covered[fact.Key] {
			keys = append(keys, fact.Key)
		}
	}

	spec, _ := componentSpec(ComponentTimeline)
	restItems := make([]SectionItem, 0, len(keys))
	seenCards := make(map[string]bool, len(keys))
	for _, key := range keys {
		item, ok := items[key]
		if !ok {
			continue
		}
		if item.CardID != "" {
			if seenCards[item.CardID] {
				continue
			}
			seenCards[item.CardID] = true
		}
		item.Actions = resolveActions(spec, nil, item)
		restItems = append(restItems, item)
	}
	if len(restItems) > 0 {
		if len(restItems) > maxSectionItems {
			restItems = restItems[:maxSectionItems]
		}
		sections = append(sections, ViewSection{
			Component: ComponentTimeline,
			Emphasis:  EmphasisCompact,
			Width:     WidthFull,
			Height:    HeightNormal,
			Title:     "其余事项（可追溯）",
			AISourced: false,
			Items:     restItems,
		})
	}
	if !placed[ComponentStatStrip] {
		sections = append(sections, ViewSection{
			Component: ComponentStatStrip,
			Emphasis:  EmphasisCompact,
			Width:     WidthFull,
			Height:    HeightShort,
			Title:     "实时计数",
			AISourced: false,
			Items:     make([]SectionItem, 0),
		})
		placed[ComponentStatStrip] = true
	}
	return sections
}

// programSections 生成确定性的程序布局（AI 不可用时的完整回退，或补齐 AI 遗漏的事实）。
// 相同输入总是得到相同顺序，不引入随机性。
func programSections(facts []Fact, runningFacts []Fact, items map[string]SectionItem, placed map[string]bool) []ViewSection {
	sections := make([]ViewSection, 0, 8)
	alerts := make([]string, 0)
	confirm := make([]string, 0)
	replies := make([]string, 0)
	for _, fact := range facts {
		if placed[fact.Key] {
			continue
		}
		switch fact.Category {
		case CategoryAlert:
			alerts = append(alerts, fact.Key)
		case CategoryApproval, CategoryReview:
			confirm = append(confirm, fact.Key)
		}
	}
	messageKeys := make([]string, 0)
	for key, item := range items {
		if item.Kind == "attention" && item.Category == CategoryMessage && !placed[key] {
			messageKeys = append(messageKeys, key)
		}
	}
	sort.Slice(messageKeys, func(i, j int) bool {
		left, right := items[messageKeys[i]], items[messageKeys[j]]
		if left.UpdatedAt != nil && right.UpdatedAt != nil && !left.UpdatedAt.Equal(*right.UpdatedAt) {
			return left.UpdatedAt.After(*right.UpdatedAt)
		}
		return messageKeys[i] < messageKeys[j]
	})
	replies = append(replies, messageKeys...)

	appendSection := func(component, emphasis, title string, keys []string) {
		if len(keys) == 0 {
			return
		}
		spec, _ := componentSpec(component)
		sectionItems := make([]SectionItem, 0, len(keys))
		for _, key := range keys {
			item, ok := items[key]
			if !ok {
				continue
			}
			item.Actions = resolveActions(spec, nil, item)
			sectionItems = append(sectionItems, item)
		}
		if len(sectionItems) == 0 {
			return
		}
		// 与前端渲染共用同一个条目上限（maxSectionItems）：程序区块也按上限截断，
		// 否则正常项目只要某区块条目变多，前端就会把“超量”误判成“布局无效”。
		// 真实总量仍体现在计数卡与各区块的分组标题里。
		if len(sectionItems) > maxSectionItems {
			sectionItems = sectionItems[:maxSectionItems]
		}
		sections = append(sections, ViewSection{
			Component: component,
			Emphasis:  emphasis,
			Width:     WidthFull,
			Height:    HeightNormal,
			Title:     title,
			AISourced: false,
			Items:     sectionItems,
		})
	}
	appendSection(ComponentAttentionList, EmphasisPrimary, "需要处理的异常", alerts)
	appendSection(ComponentAttentionList, EmphasisPrimary, "等你确认或验收", confirm)
	appendSection(ComponentAttentionList, EmphasisSecondary, "有新回复的会话", replies)

	runningKeys := make([]string, 0, len(runningFacts))
	for _, fact := range runningFacts {
		if !placed[fact.Key] {
			runningKeys = append(runningKeys, fact.Key)
		}
	}
	appendSection(ComponentRunningList, EmphasisSecondary, "正在运行", runningKeys)

	checkinKeys := make([]string, 0)
	for key, item := range items {
		if item.Kind == "checkin" && !placed[key] {
			checkinKeys = append(checkinKeys, key)
		}
	}
	sort.Slice(checkinKeys, func(i, j int) bool {
		left, right := items[checkinKeys[i]], items[checkinKeys[j]]
		leftRank, rightRank := checkinDisplayRank(left.Status), checkinDisplayRank(right.Status)
		if leftRank != rightRank {
			return leftRank < rightRank
		}
		if left.CheckinAt != nil && right.CheckinAt != nil && !left.CheckinAt.Equal(*right.CheckinAt) {
			return left.CheckinAt.After(*right.CheckinAt)
		}
		return checkinKeys[i] < checkinKeys[j]
	})
	appendSection(ComponentCheckinBoard, EmphasisSecondary, "巡检状态", checkinKeys)

	if !placed[ComponentStatStrip] {
		sections = append(sections, ViewSection{
			Component: ComponentStatStrip,
			Emphasis:  EmphasisCompact,
			Width:     WidthFull,
			Height:    HeightShort,
			Title:     "实时计数",
			AISourced: false,
			Items:     make([]SectionItem, 0),
		})
		placed[ComponentStatStrip] = true
	}

	routineKeys := make([]string, 0)
	for key, item := range items {
		if item.Kind == "routine" && !placed[key] {
			routineKeys = append(routineKeys, key)
		}
	}
	sort.Slice(routineKeys, func(i, j int) bool {
		left, right := items[routineKeys[i]], items[routineKeys[j]]
		if left.Title != right.Title {
			return left.Title < right.Title
		}
		return routineKeys[i] < routineKeys[j]
	})
	appendSection(ComponentRoutineList, EmphasisSecondary, "例行正常", routineKeys)
	return sections
}

// DefaultNextStep 返回程序核实事实在没有 AI 改写时的默认下一步说明。
func DefaultNextStep(status string) string {
	switch status {
	case StatusCritical:
		return "最新巡检为异常，需要你确认或处理。"
	case StatusWarning:
		return "最新巡检需要留意，确认前会持续提示。"
	case StatusPending:
		return "有工具调用等待你放行或拒绝。"
	case StatusReview:
		return "任务已到待验收，确认后才会完成。"
	case StatusNewReply:
		return "有新消息，可能需要你回复。"
	case StatusRunning:
		return "正在执行，可以点开查看进度。"
	case StatusQueued:
		return "排队等待开始执行。"
	default:
		return ""
	}
}
