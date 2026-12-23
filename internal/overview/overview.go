// Package overview 实现首页「概要」的纯业务逻辑：从程序核实的卡片事实生成排序列表、
// 计算增量指纹、判断快照状态，并把模型输出与真实事实合并成可信视图。
// 该包不访问数据库也不调用模型，方便独立测试和双端复用。
package overview

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/store"
)

// 概要响应状态：前端据此展示生成中、过期、失败/无模型与可信基础信息回退。
const (
	StateReady      = "ready"
	StateOutdated   = "outdated"
	StateGenerating = "generating"
	StateFailed     = "failed"
	StateNoModel    = "no_model"
)

// 程序核实事实的分类与状态。
const (
	CategoryAlert    = "alert"
	CategoryApproval = "approval"
	CategoryReview   = "review"
	CategoryMessage  = "message"

	StatusCritical = "critical"
	StatusWarning  = "warning"
	StatusPending  = "pending"
	StatusReview   = "review"
	StatusNewReply = "new_reply"
	StatusRunning  = "running"
	StatusQueued   = "queued"

	CategoryActivity = "activity"

	UrgencyCritical = "critical"
	UrgencyHigh     = "high"
	UrgencyNormal   = "normal"
	UrgencyLow      = "low"
)

// RetryBackoff 是生成失败后的最小重试间隔，避免模型异常时反复空转。
const RetryBackoff = 10 * time.Minute

// MaxRetryBackoff 是连续失败后的退避上限，避免同一条失败路径长期高频重试。
const MaxRetryBackoff = 60 * time.Minute

// FailureBackoff 返回连续失败次数对应的退避间隔：从 RetryBackoff 起按次翻倍，封顶 MaxRetryBackoff。
// 退避只看失败次数与最近一次尝试时间，不再要求事实指纹与失败时一致：
// 活跃工作区里卡片进度会持续变化并改写指纹，用指纹相等作为条件会让退避在真实场景里永远不生效。
func FailureBackoff(failures int) time.Duration {
	backoff := RetryBackoff
	for attempt := 1; attempt < failures; attempt++ {
		backoff *= 2
		if backoff >= MaxRetryBackoff {
			return MaxRetryBackoff
		}
	}
	if backoff > MaxRetryBackoff {
		return MaxRetryBackoff
	}
	return backoff
}

const maxStoredItems = 12
const maxRoutineNotes = 6
const maxSummaryRunes = 160
const maxItemTitleRunes = 60
const maxNextStepRunes = 90

// Fact 是程序从真实状态核实出的、必须被用户看到的事实。
type Fact struct {
	Key       string
	Type      string
	Category  string
	Status    string
	Urgency   string
	Rank      int
	CardID    uuid.UUID
	CardKind  string
	CardTitle string
	Detail    string
	UpdatedAt time.Time
	// WaitsApproval 表示这条事实对应的执行停在等待人工放行的工具调用上。
	// 它是「卡在等你」而不是「正在推进」：判断与展示都不能把这种状态说成已执行或自主运行。
	WaitsApproval bool
}

// IsTerminal 判断卡片是否已归档/完成；这类卡片不再产生概要事项。
func IsTerminal(card store.OverviewCard) bool {
	switch card.Kind {
	case "discussion":
		return card.State == "archived"
	case "todo":
		return card.State == "done"
	case "ongoing":
		return card.State == "archived"
	default:
		return true
	}
}

// CardHealth 返回 Ongoing 卡片的有效健康度；关闭巡检或非定时卡返回空字符串。
func CardHealth(card store.OverviewCard) string {
	if card.Kind != "ongoing" || card.CheckinDisabled {
		return ""
	}
	switch card.Health {
	case "healthy", "warning", "critical":
		return card.Health
	default:
		return "unknown"
	}
}

func factKey(factType, status string, cardID uuid.UUID) string {
	return fmt.Sprintf("%s:%s:%s", factType, status, cardID.String())
}

// BuildFacts 只根据程序核实的真实状态生成事实：未确认的巡检异常、等待人工放行的工具审批、
// 以及推进到待验收的 Todo。AI 漏报不会让这些事实消失。
func BuildFacts(source store.ProjectOverviewSource) []Fact {
	facts := make([]Fact, 0)
	for _, card := range source.Cards {
		if IsTerminal(card) {
			continue
		}
		health := CardHealth(card)
		if (health == "critical" || health == "warning") && !card.CheckinAcked {
			// 最新巡检异常已人工确认后不再提示；下次巡检恢复健康或产生新异常时自然更新。
			status := health
			rank := 3
			urgency := UrgencyHigh
			detail := "最新巡检结果为需留意，尚未确认。"
			if status == StatusCritical {
				rank = 0
				urgency = UrgencyCritical
				detail = "最新巡检结果为异常，尚未确认。"
			}
			facts = append(facts, Fact{
				Key:       factKey("ongoing_alert", status, card.ID),
				Type:      "ongoing_alert",
				Category:  CategoryAlert,
				Status:    status,
				Urgency:   urgency,
				Rank:      rank,
				CardID:    card.ID,
				CardKind:  card.Kind,
				CardTitle: card.Title,
				Detail:    detail,
				UpdatedAt: card.UpdatedAt,
			})
		}
		if card.PendingApprovals > 0 {
			facts = append(facts, Fact{
				Key:           factKey("pending_approval", StatusPending, card.ID),
				Type:          "pending_approval",
				Category:      CategoryApproval,
				Status:        StatusPending,
				Urgency:       UrgencyHigh,
				Rank:          1,
				CardID:        card.ID,
				CardKind:      card.Kind,
				CardTitle:     card.Title,
				Detail:        fmt.Sprintf("有 %d 个工具调用等待人工放行或拒绝，执行停在放行前。", card.PendingApprovals),
				UpdatedAt:     card.UpdatedAt,
				WaitsApproval: true,
			})
		}
		if card.Kind == "todo" && card.State == "review" {
			facts = append(facts, Fact{
				Key:       factKey("review_waiting", StatusReview, card.ID),
				Type:      "review_waiting",
				Category:  CategoryReview,
				Status:    StatusReview,
				Urgency:   UrgencyNormal,
				Rank:      2,
				CardID:    card.ID,
				CardKind:  card.Kind,
				CardTitle: card.Title,
				Detail:    "任务已推进到待验收，需要人工确认后才完成。",
				UpdatedAt: card.UpdatedAt,
			})
		}
	}
	sort.SliceStable(facts, func(i, j int) bool {
		if facts[i].Rank != facts[j].Rank {
			return facts[i].Rank < facts[j].Rank
		}
		if !facts[i].UpdatedAt.Equal(facts[j].UpdatedAt) {
			return facts[i].UpdatedAt.Before(facts[j].UpdatedAt)
		}
		return facts[i].Key < facts[j].Key
	})
	return facts
}

// FingerprintSource 计算事实输入指纹：只在真实状态或可见消息发生变化时改变，
// 反复的正常巡检、心跳和不产生新消息的内部执行不应触发模型调用。
func FingerprintSource(source store.ProjectOverviewSource) string {
	cards := make([]store.OverviewCard, 0, len(source.Cards))
	for _, card := range source.Cards {
		if IsTerminal(card) {
			continue
		}
		cards = append(cards, card)
	}
	sort.Slice(cards, func(i, j int) bool {
		return cards[i].ID.String() < cards[j].ID.String()
	})
	hasher := sha256.New()
	fmt.Fprintf(hasher, "overview:v2|project:%s\n", source.ProjectID)
	for _, card := range cards {
		health := CardHealth(card)
		acked := 0
		if card.CheckinAcked {
			acked = 1
		}
		fmt.Fprintf(hasher, "card:%s|%s|%s|%s|%s|%d|%d|%d|%s\n",
			card.ID, card.Kind, card.State, card.Title, health, acked, card.PendingApprovals, card.LatestMessageSeq, card.CurrentAttemptStatus)
		for _, message := range card.Messages {
			fmt.Fprintf(hasher, "msg:%d|%s|%s\n", message.Sequence, message.AuthorKind, message.Content)
		}
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

// ModelReady 判断工作区当前是否有可调用的内置模型路由；没有时接口应回退到程序事实。
func ModelReady(settings store.AgentSettings) bool {
	if !settings.BuiltinAgentEnabled {
		return false
	}
	for _, route := range settings.Routes {
		if route.Enabled {
			return true
		}
	}
	return false
}

// StateResult 是快照状态的判定结果。Refreshing 为 true 表示需要（或正在进行）新的生成。
type StateResult struct {
	State      string
	Refreshing bool
	ErrorCode  string
}

// Evaluate 根据当前事实指纹、模型可用性与快照记录判断展示状态。
func Evaluate(snapshot store.ProjectOverviewSnapshot, fingerprint string, modelReady bool, now time.Time) StateResult {
	if !modelReady {
		return StateResult{State: StateNoModel}
	}
	hasSummary := snapshot.Exists && !snapshot.GeneratedAt.IsZero() && snapshot.Summary != ""
	// 退避判定不看指纹是否一致：失败期间事实还在变化（卡片进度、新消息）也不能立刻重试，
	// 否则活跃工作区会退化成每一轮扫描都调用模型、每次都失败。
	failedRecently := snapshot.Exists &&
		snapshot.ErrorCode != "" &&
		!snapshot.AttemptedAt.IsZero() &&
		now.Sub(snapshot.AttemptedAt) < FailureBackoff(snapshot.FailureCount)

	if hasSummary && snapshot.ComputedFingerprint == fingerprint {
		// 事实安静的项目也要每天换样：跨过 UTC 自然日边界后允许再生成一次；
		// 今天已经尝试过（无论成功失败）就不再触发，因此每项目每天最多一次，也不会提高轮询频率。
		if !failedRecently && dailyRefreshDue(snapshot, now) {
			return StateResult{State: StateOutdated, Refreshing: true}
		}
		return StateResult{State: StateReady}
	}
	if hasSummary {
		if failedRecently {
			return StateResult{State: StateOutdated, ErrorCode: snapshot.ErrorCode}
		}
		return StateResult{State: StateOutdated, Refreshing: true}
	}
	if failedRecently {
		return StateResult{State: StateFailed, ErrorCode: snapshot.ErrorCode}
	}
	return StateResult{State: StateGenerating, Refreshing: true}
}

// StoredItem 是持久化在快照里的 AI 条目：对程序事实的改写，或 AI 提出的需回复讨论。
type StoredItem struct {
	Key      string `json:"key"`
	FactKey  string `json:"fact_key,omitempty"`
	CardID   string `json:"card_id"`
	Title    string `json:"title"`
	NextStep string `json:"next_step"`
}

// StoredRoutineNote 是折叠区里的次要进展说明，同样必须指向仍可见的卡片。
type StoredRoutineNote struct {
	CardID string `json:"card_id"`
	Note   string `json:"note"`
}

// Stored 是一次成功生成并校验后的持久化载荷。
type Stored struct {
	Summary string `json:"summary"`
	// Intro 是模型写的整页导语（受限 Markdown，已按白名单清洗与截断）。
	Intro        string              `json:"intro,omitempty"`
	Items        []StoredItem        `json:"items"`
	RoutineNotes []StoredRoutineNote `json:"routine_notes"`
	// Sections 是校验通过的受控布局引用；只保存组件/强调级别/短标题/条目 ID/动作 ID。
	Sections []LayoutSection `json:"sections,omitempty"`
	// Aside 是宽屏右栏辅助区块（最多 maxAsideSections 个），与主区共用同一套校验与去重。
	Aside []LayoutSection `json:"aside,omitempty"`
	// Assessment 是跨卡局势判断（见 assessment.go）；旧快照与模型未给出时为 nil。
	Assessment *Assessment `json:"assessment,omitempty"`
}

// DecodeStoredItems 读取快照中的 AI 条目；损坏数据按空处理，不影响程序事实回退。
func DecodeStoredItems(raw string) []StoredItem {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var items []StoredItem
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil
	}
	return items
}

// DecodeStoredRoutine 读取快照中的折叠进展说明。
func DecodeStoredRoutine(raw string) []StoredRoutineNote {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var notes []StoredRoutineNote
	if err := json.Unmarshal([]byte(raw), &notes); err != nil {
		return nil
	}
	return notes
}

// BuildRunningFacts 返回真实处于排队/运行中的执行事实：来自当前 Attempt 状态，
// 不从卡片状态（例如 working）推断，也不属于需要用户处理的事项。
func BuildRunningFacts(source store.ProjectOverviewSource) []Fact {
	facts := make([]Fact, 0)
	for _, card := range source.Cards {
		if IsTerminal(card) {
			continue
		}
		status := card.CurrentAttemptStatus
		if status != StatusRunning && status != StatusQueued {
			continue
		}
		// 同一张卡挂着待人工放行时，执行是停在放行前、不是自己在推进：
		// 再用「正在执行」描述它，页面就会一边说等待放行、一边说正在跑。
		waitsApproval := card.PendingApprovals > 0
		detail := DefaultNextStep(status)
		if waitsApproval {
			detail = WaitsApprovalDetail
		}
		facts = append(facts, Fact{
			Key:           factKey("running_attempt", status, card.ID),
			Type:          "running_attempt",
			Category:      CategoryActivity,
			Status:        status,
			Urgency:       UrgencyLow,
			Rank:          5,
			CardID:        card.ID,
			CardKind:      card.Kind,
			CardTitle:     card.Title,
			Detail:        detail,
			UpdatedAt:     card.CurrentAttemptStartedAt,
			WaitsApproval: waitsApproval,
		})
	}
	sort.SliceStable(facts, func(i, j int) bool {
		if !facts[i].UpdatedAt.Equal(facts[j].UpdatedAt) {
			return facts[i].UpdatedAt.After(facts[j].UpdatedAt)
		}
		return facts[i].Key < facts[j].Key
	})
	return facts
}
