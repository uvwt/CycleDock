package domain

import "errors"

type CardKind string

const (
	CardKindDiscussion CardKind = "discussion"
	CardKindTodo       CardKind = "todo"
	CardKindOngoing    CardKind = "ongoing"
)

type DiscussionState string

const (
	DiscussionStateActive   DiscussionState = "active"
	DiscussionStateArchived DiscussionState = "archived"
)

type TodoState string

const (
	TodoStateTodo    TodoState = "todo"
	TodoStateWorking TodoState = "working"
	TodoStateReview  TodoState = "review"
	TodoStateDone    TodoState = "done"
)

type OngoingState string

const (
	OngoingStateActive   OngoingState = "active"
	OngoingStatePaused   OngoingState = "paused"
	OngoingStateArchived OngoingState = "archived"
)

type SourceKind string

const (
	SourceKindHuman       SourceKind = "human"
	SourceKindCycleAgent  SourceKind = "cycle_agent"
	SourceKindOAuthClient SourceKind = "oauth_client"
)

type EventType string

const (
	EventTypeComment      EventType = "comment"
	EventTypeProgress     EventType = "progress"
	EventTypeFinding      EventType = "finding"
	EventTypeResult       EventType = "result"
	EventTypeCheckin      EventType = "checkin"
	EventTypeConfirm      EventType = "confirm"
	EventTypeReject       EventType = "reject"
	EventTypeStatusChange EventType = "status_change"
	EventTypeCheckinAck   EventType = "checkin_ack"
	EventTypeToolApproval EventType = "tool_approval"
)

type ToolGuardMode string

const (
	ToolGuardModeDisabled      ToolGuardMode = "disabled"
	ToolGuardModeBlockHighRisk ToolGuardMode = "block_high_risk"
	ToolGuardModeStrict        ToolGuardMode = "strict"
)

type ToolApprovalStatus string

const (
	ToolApprovalStatusPending    ToolApprovalStatus = "pending"
	ToolApprovalStatusApproved   ToolApprovalStatus = "approved"
	ToolApprovalStatusRejected   ToolApprovalStatus = "rejected"
	ToolApprovalStatusSuperseded ToolApprovalStatus = "superseded"
)

type CheckinStatus string

const (
	CheckinHealthy      CheckinStatus = "healthy"
	CheckinWarning      CheckinStatus = "warning"
	CheckinCritical     CheckinStatus = "critical"
	CheckinAcknowledged CheckinStatus = "acknowledged"
	CheckinUnknown      CheckinStatus = "unknown"
)

type DispatchMode string

const (
	DispatchModeEnqueue   DispatchMode = "enqueue"
	DispatchModeInterrupt DispatchMode = "interrupt"
)

// TurnIntent 说明一条 Turn 的意图，与 dispatch_mode（排队还是打断）正交。
// append_work 表示这条 Turn 带来了新的工作要求或返工要求，会让上一轮已记录的确认失效；
// follow_up 只是追问、进度查询或补充说明，不产生任何状态副作用。
type TurnIntent string

const (
	TurnIntentFollowUp   TurnIntent = "follow_up"
	TurnIntentAppendWork TurnIntent = "append_work"
)

// ConfirmationBlockedAppendWork 是确认被拦下时的原因码：卡片上已有更晚的追加工作要求，
// 本次确认不计入新一轮。这是正常的业务结果，不是错误，Agent 应把新要求留给后续 Turn。
const ConfirmationBlockedAppendWork = "append_work_pending"

type TurnSource string

const (
	TurnSourceHuman    TurnSource = "human"
	TurnSourceSchedule TurnSource = "schedule"
	TurnSourceSystem   TurnSource = "system"
	TurnSourceTrigger  TurnSource = "trigger"
)

type TriggerProvider string

const (
	TriggerProviderGitHub   TriggerProvider = "github"
	TriggerProviderCircleCI TriggerProvider = "circleci"
	TriggerProviderGeneric  TriggerProvider = "generic"
)

type TriggerAuthMode string

const (
	TriggerAuthGitHubHMAC   TriggerAuthMode = "github_hmac_sha256"
	TriggerAuthCircleCIHMAC TriggerAuthMode = "circleci_hmac_sha256"
	TriggerAuthGenericHMAC  TriggerAuthMode = "generic_hmac_sha256"
	TriggerAuthBearer       TriggerAuthMode = "bearer"
)

type TriggerRoutingMode string

const (
	TriggerRoutingFixedCard     TriggerRoutingMode = "fixed_card"
	TriggerRoutingMatchWatchers TriggerRoutingMode = "match_watchers"
	TriggerRoutingCreateTodo    TriggerRoutingMode = "create_todo"
)

type TriggerDeliveryStatus string

const (
	TriggerDeliveryTriggered TriggerDeliveryStatus = "triggered"
	TriggerDeliveryFiltered  TriggerDeliveryStatus = "filtered"
	TriggerDeliveryIgnored   TriggerDeliveryStatus = "ignored"
	TriggerDeliveryCooldown  TriggerDeliveryStatus = "cooldown"
	TriggerDeliveryRejected  TriggerDeliveryStatus = "rejected"
)

type WatcherKind string

const (
	WatcherKindEvent  WatcherKind = "event"
	WatcherKindWakeup WatcherKind = "wakeup"
)

type WatcherStatus string

const (
	WatcherStatusArmed     WatcherStatus = "armed"
	WatcherStatusTriggered WatcherStatus = "triggered"
	WatcherStatusExpired   WatcherStatus = "expired"
	WatcherStatusCancelled WatcherStatus = "cancelled"
)

type AttemptReason string

const (
	AttemptReasonInitial  AttemptReason = "initial"
	AttemptReasonRetry    AttemptReason = "retry"
	AttemptReasonRecovery AttemptReason = "recovery"
)

type AttemptStatus string

const (
	AttemptStatusQueued     AttemptStatus = "queued"
	AttemptStatusRunning    AttemptStatus = "running"
	AttemptStatusCompleted  AttemptStatus = "completed"
	AttemptStatusFailed     AttemptStatus = "failed"
	AttemptStatusSuperseded AttemptStatus = "superseded"
	AttemptStatusExpired    AttemptStatus = "expired"
	AttemptStatusCancelled  AttemptStatus = "cancelled"
)

type ScheduleFrequency string

const (
	ScheduleDaily    ScheduleFrequency = "daily"
	ScheduleWeekly   ScheduleFrequency = "weekly"
	ScheduleMonthly  ScheduleFrequency = "monthly"
	ScheduleInterval ScheduleFrequency = "interval"
)

type ChannelPlatform string

const (
	ChannelPlatformWeixin   ChannelPlatform = "weixin"
	ChannelPlatformWeCom    ChannelPlatform = "wecom"
	ChannelPlatformFeishu   ChannelPlatform = "feishu"
	ChannelPlatformDingTalk ChannelPlatform = "dingtalk"
	ChannelPlatformQQ       ChannelPlatform = "qq"
	ChannelPlatformTelegram ChannelPlatform = "telegram"
)

type ChannelRole string

const (
	ChannelRoleMainChat      ChannelRole = "main_chat"
	ChannelRoleScheduledPush ChannelRole = "scheduled_push"
)

type ChannelTransport string

const (
	ChannelTransportLongPoll  ChannelTransport = "long_poll"
	ChannelTransportWebSocket ChannelTransport = "websocket"
	ChannelTransportStream    ChannelTransport = "stream"
	ChannelTransportWebhook   ChannelTransport = "webhook"
)

type ChannelPushFilter string

const (
	ChannelPushFilterAll          ChannelPushFilter = "all"
	ChannelPushFilterWarningsOnly ChannelPushFilter = "warnings_only"
)

type ChannelGroupPolicy string

const (
	ChannelGroupPolicyMentionOnly ChannelGroupPolicy = "mention_only"
	ChannelGroupPolicyAllowlist   ChannelGroupPolicy = "allowlist"
	ChannelGroupPolicyAll         ChannelGroupPolicy = "all"
)

type ChannelRuntimeStatus string

const (
	ChannelRuntimeDisconnected ChannelRuntimeStatus = "disconnected"
	ChannelRuntimeConnecting   ChannelRuntimeStatus = "connecting"
	ChannelRuntimeConnected    ChannelRuntimeStatus = "connected"
	ChannelRuntimeError        ChannelRuntimeStatus = "error"
)

// ChannelNoticeStatus 描述一条未送达通知的当前状态：
// waiting 表示仍在等待重试（例如主动推送额度冷却中），undelivered 表示已停止重试的最终未送达。
type ChannelNoticeStatus string

const (
	ChannelNoticeStatusWaiting     ChannelNoticeStatus = "waiting"
	ChannelNoticeStatusUndelivered ChannelNoticeStatus = "undelivered"
)

// ChannelNoticeReason 说明未送达的原因，用于通道界面如实区分「暂时等待」与「最终未送达」。
type ChannelNoticeReason string

const (
	ChannelNoticeReasonQuotaExhausted    ChannelNoticeReason = "quota_exhausted"
	ChannelNoticeReasonPlatformThrottled ChannelNoticeReason = "platform_throttled"
	ChannelNoticeReasonDeliveryFailed    ChannelNoticeReason = "delivery_failed"
)

// ProjectPrimaryPushMode 定义项目级远程通道唯一主推路由策略。
type ProjectPrimaryPushMode string

const (
	PrimaryPushModeLastActive ProjectPrimaryPushMode = "last_active"
	PrimaryPushModeChannel    ProjectPrimaryPushMode = "channel"
	PrimaryPushModeNone       ProjectPrimaryPushMode = "none"
)

var (
	ErrNotFound = errors.New("not found")
	// ErrValidation 表示请求内容本身不合法（例如非法的思考档位名），HTTP 层映射为 400。
	ErrValidation           = errors.New("validation failed")
	ErrConflict             = errors.New("conflict")
	ErrIdempotencyMismatch  = errors.New("idempotency key reused with different request")
	ErrRunNotCurrent        = errors.New("run is no longer current")
	ErrAttemptNotCurrent    = errors.New("attempt is no longer current")
	ErrHumanRequired        = errors.New("human source required")
	ErrInvalidTransition    = errors.New("invalid card state transition")
	ErrBuiltInAgentDisabled = errors.New("built-in Cycle Agent is disabled")
	// ErrCheckinDisabled 表示该卡片已关闭健康巡检：巡检写入必须整单拒绝，
	// 既不能静默写入，也不能用 check-in_ack 之类旁路继续维护健康状态。
	ErrCheckinDisabled = errors.New("card health check-in is disabled")
)
