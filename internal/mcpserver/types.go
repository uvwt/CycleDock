package mcpserver

type EmptyInput struct{}

type ListCardsInput struct{}

type GetCardInput struct {
	CardID     string `json:"card_id" jsonschema:"CycleDock card UUID"`
	EventLimit int32  `json:"event_limit,omitempty" jsonschema:"Recent durable timeline events to return, 1-100; default 50"`
}

type ListSchedulesInput struct {
	CardID string `json:"card_id" jsonschema:"Ongoing Card UUID"`
}

type ScheduleRuleInput struct {
	Frequency       string `json:"frequency" jsonschema:"daily, weekly, monthly, or interval"`
	DayOfWeek       *int   `json:"day_of_week,omitempty" jsonschema:"Required for weekly; Sunday=0 through Saturday=6"`
	DayOfMonth      *int   `json:"day_of_month,omitempty" jsonschema:"Required for monthly; day 1 through 28"`
	Hour            int    `json:"hour,omitempty" jsonschema:"Local hour 0 through 23; required for daily/weekly/monthly"`
	Minute          int    `json:"minute,omitempty" jsonschema:"Local minute 0 through 59; required for daily/weekly/monthly"`
	Timezone        string `json:"timezone" jsonschema:"IANA timezone, e.g. Asia/Shanghai; never a UTC offset"`
	IntervalMinutes *int   `json:"interval_minutes,omitempty" jsonschema:"Required for interval; recurrence interval in minutes (1-1440)"`
}

type CreateScheduleInput struct {
	CardID string            `json:"card_id" jsonschema:"Ongoing Card UUID"`
	Rule   ScheduleRuleInput `json:"rule" jsonschema:"Full recurring schedule rule"`
}

type UpdateScheduleInput struct {
	CardID     string            `json:"card_id" jsonschema:"Ongoing Card UUID"`
	ScheduleID string            `json:"schedule_id" jsonschema:"Schedule UUID from list_schedules"`
	Rule       ScheduleRuleInput `json:"rule" jsonschema:"Full rule from list_schedules, including unchanged fields"`
	Enabled    bool              `json:"enabled" jsonschema:"Whether the schedule should trigger; false pauses without deleting history"`
}

type DeleteScheduleInput struct {
	CardID     string `json:"card_id" jsonschema:"Ongoing Card UUID"`
	ScheduleID string `json:"schedule_id" jsonschema:"Schedule UUID from list_schedules"`
}

type ScheduleView struct {
	ID              string            `json:"id"`
	CardID          string            `json:"card_id"`
	Rule            ScheduleRuleInput `json:"rule"`
	Enabled         bool              `json:"enabled"`
	NextTriggerAt   string            `json:"next_trigger_at"`
	LastTriggeredAt string            `json:"last_triggered_at,omitempty"`
}

type ListSchedulesOutput struct {
	Schedules []ScheduleView `json:"schedules"`
}

type ScheduleOutput struct {
	Schedule ScheduleView `json:"schedule"`
}

type DeleteScheduleOutput struct {
	Deleted bool `json:"deleted"`
}

type CreateDiscussionInput struct {
	ProjectID           string `json:"project_id" jsonschema:"Project UUID"`
	BuiltInAgentEnabled *bool  `json:"builtin_agent_enabled,omitempty" jsonschema:"Whether CycleDock's built-in Cycle Agent may claim Turns on this Discussion; defaults to true. Pass false to leave this Discussion for external MCP clients."`
	IdempotencyKey      string `json:"idempotency_key" jsonschema:"Stable unique key for safe retries"`
}

type GenerateWorkInput struct {
	DiscussionID          string `json:"discussion_id" jsonschema:"Source Discussion UUID"`
	Kind                  string `json:"kind" jsonschema:"AI-classified work kind: todo or ongoing"`
	Title                 string `json:"title"`
	Description           string `json:"description,omitempty"`
	RequiredConfirmations int32  `json:"required_confirmations,omitempty" jsonschema:"Todo confirmation threshold; default 1"`
	AutoStart             *bool  `json:"auto_start,omitempty" jsonschema:"Whether to immediately enqueue the initial Turn when called by the built-in Cycle Agent; default true. Pass false to create/backlog the card without starting execution immediately."`
	BuiltInAgentEnabled   *bool  `json:"builtin_agent_enabled,omitempty" jsonschema:"Whether CycleDock's built-in Cycle Agent may claim Turns on the generated Card; default true. Pass false to leave the Card for external MCP clients."`
	IdempotencyKey        string `json:"idempotency_key" jsonschema:"Stable unique key for safe retries"`
}

type UpdateCardInput struct {
	CardID              string  `json:"card_id"`
	Title               *string `json:"title,omitempty"`
	Description         *string `json:"description,omitempty"`
	BuiltInAgentEnabled *bool   `json:"builtin_agent_enabled,omitempty" jsonschema:"Whether CycleDock's built-in Cycle Agent may claim Turns on this Card. Set false to leave this Card for external MCP clients."`
	CheckinCriteria     *string `json:"checkin_criteria,omitempty" jsonschema:"Ongoing cards only: saved natural-language check-in criteria. Empty string clears it."`
	CheckinDisabled     *bool   `json:"checkin_disabled,omitempty" jsonschema:"Ongoing cards only: disable health check-in for this Card. When disabled the health field is no longer reported and check_in writes are rejected."`
}

type MoveCardInput struct {
	CardID string `json:"card_id"`
	State  string `json:"state" jsonschema:"Agent-visible Todo state: todo or working. Review requires confirm_card; Done requires a human."`
}

type AddCommentInput struct {
	CardID         string `json:"card_id"`
	Content        string `json:"content"`
	IdempotencyKey string `json:"idempotency_key"`
}

type CreateTurnInput struct {
	CardID         string `json:"card_id"`
	Content        string `json:"content" jsonschema:"Durable new work direction queued on this Card"`
	IdempotencyKey string `json:"idempotency_key" jsonschema:"Stable unique key for safe retries"`
	DispatchMode   string `json:"dispatch_mode,omitempty" jsonschema:"Optional dispatch mode: enqueue or interrupt. Defaults to enqueue."`
	Intent         string `json:"intent,omitempty" jsonschema:"Optional message intent: follow_up (default) for questions, progress checks or clarifications with no state side effect; append_work when the message adds work or requires rework, which opens a new confirmation round so the card cannot be handed to Review on stale results. Orthogonal to dispatch_mode."`
}

type ClaimAttemptInput struct {
	CardID string `json:"card_id"`
}

type HeartbeatAttemptInput struct {
	AttemptID string `json:"attempt_id"`
}

type ReportProgressInput struct {
	AttemptID      string `json:"attempt_id"`
	Stage          string `json:"stage"`
	Summary        string `json:"summary" jsonschema:"Current durable progress summary"`
	EventContent   string `json:"event_content,omitempty" jsonschema:"Only set when progress itself is a meaningful timeline fact"`
	IdempotencyKey string `json:"idempotency_key,omitempty" jsonschema:"Required when event_content is set"`
}

type AddFindingInput struct {
	AttemptID      string `json:"attempt_id"`
	Content        string `json:"content" jsonschema:"Durable finding worth carrying into future turns"`
	IdempotencyKey string `json:"idempotency_key"`
}

type CheckInInput struct {
	AttemptID      string `json:"attempt_id,omitempty" jsonschema:"Running Attempt UUID owned by this Source when reporting inside a claimed Attempt. Omit attempt_id and pass card_id to record a standalone external check-in directly on an active Ongoing Card."`
	CardID         string `json:"card_id,omitempty" jsonschema:"Active Ongoing Card UUID for a standalone check-in without a running Attempt. If both attempt_id and card_id are provided, card_id must match the Attempt's Card."`
	Status         string `json:"status" jsonschema:"healthy, warning, or critical"`
	Content        string `json:"content" jsonschema:"Concise 1-2 sentence evidence-based highlight (key takeaways, core metrics, or anomalies)."`
	IdempotencyKey string `json:"idempotency_key" jsonschema:"Stable unique key for safe retries"`
}

type FinishAttemptInput struct {
	AttemptID string `json:"attempt_id"`
	Outcome   string `json:"outcome" jsonschema:"completed or failed"`
	Summary   string `json:"summary,omitempty" jsonschema:"Failure summary"`
}

type ConfirmCardInput struct {
	CardID         string `json:"card_id"`
	Content        string `json:"content" jsonschema:"What was verified before handing the card to human Review"`
	IdempotencyKey string `json:"idempotency_key"`
	AttemptID      string `json:"attempt_id,omitempty" jsonschema:"Optional id of the running Attempt that did the verification. When supplied, the confirmation only counts if that execution round already covers the latest appended work requirement; otherwise it reports blocked instead of moving the card to Review."`
}

type ProjectView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type CardView struct {
	ID                    string `json:"id"`
	ProjectID             string `json:"project_id"`
	ProjectName           string `json:"project_name,omitempty"`
	Kind                  string `json:"kind"`
	Title                 string `json:"title"`
	Description           string `json:"description"`
	DiscussionState       string `json:"discussion_state,omitempty"`
	TodoState             string `json:"todo_state,omitempty"`
	OngoingState          string `json:"ongoing_state,omitempty"`
	SourceDiscussionID    string `json:"source_discussion_id,omitempty"`
	Health                string `json:"health,omitempty"`
	RequiredConfirmations int32  `json:"required_confirmations"`
	BuiltInAgentEnabled   bool   `json:"builtin_agent_enabled"`
	// CheckinCriteria 只在 Ongoing 卡配置过时返回，未配置为空。
	CheckinCriteria      string `json:"checkin_criteria,omitempty"`
	CheckinDisabled      bool   `json:"checkin_disabled"`
	CurrentAttemptStatus string `json:"current_attempt_status,omitempty"`
	PendingTurnCount     int64  `json:"pending_turn_count,omitempty"`
}

type EventView struct {
	ID            string         `json:"id"`
	Sequence      int64          `json:"sequence"`
	Type          string         `json:"type"`
	AttemptID     string         `json:"attempt_id,omitempty"`
	ActorName     string         `json:"actor_name"`
	ActorKind     string         `json:"actor_kind"`
	Content       string         `json:"content"`
	Message       map[string]any `json:"message,omitempty"`
	CheckinStatus string         `json:"checkin_status,omitempty"`
	CreatedAt     string         `json:"created_at"`
}

type PendingTurnView struct {
	DeviceNodeID  string `json:"device_node_id,omitempty"`
	DeviceName    string `json:"device_name,omitempty"`
	ID            string `json:"id"`
	SourceEventID string `json:"source_event_id,omitempty"`
	Sequence      int64  `json:"sequence"`
	Source        string `json:"source"`
	DispatchMode  string `json:"dispatch_mode"`
	Content       string `json:"content"`
	CreatedAt     string `json:"created_at"`
}

type AttemptView struct {
	DeviceNodeID     string `json:"device_node_id,omitempty"`
	DeviceName       string `json:"device_name,omitempty"`
	ID               string `json:"id"`
	CardID           string `json:"card_id"`
	TurnID           string `json:"turn_id"`
	SourceEventID    string `json:"source_event_id,omitempty"`
	AttemptNumber    int    `json:"attempt_number"`
	Reason           string `json:"reason"`
	RetryOfAttemptID string `json:"retry_of_attempt_id,omitempty"`
	Status           string `json:"status"`
	CurrentStage     string `json:"current_stage,omitempty"`
	ProgressSummary  string `json:"progress_summary,omitempty"`
	ErrorSummary     string `json:"error_summary,omitempty"`
	StartedAt        string `json:"started_at,omitempty"`
	FinishedAt       string `json:"finished_at,omitempty"`
}

type ListProjectsOutput struct {
	Projects []ProjectView `json:"projects"`
}

type ListCardsOutput struct {
	Cards []CardView `json:"cards"`
}

type GetCardOutput struct {
	Card           CardView          `json:"card"`
	Timeline       []EventView       `json:"timeline"`
	PendingTurns   []PendingTurnView `json:"pending_turns"`
	CurrentAttempt *AttemptView      `json:"current_attempt,omitempty"`
	AttemptHistory []AttemptView     `json:"attempt_history"`
}

type CardOutput struct {
	Card   CardView `json:"card"`
	Reused bool     `json:"reused,omitempty"`
}

type EventOutput struct {
	EventID string `json:"event_id"`
	Reused  bool   `json:"reused,omitempty"`
}

type TurnOutput struct {
	EventID string `json:"event_id"`
	TurnID  string `json:"turn_id"`
	Reused  bool   `json:"reused,omitempty"`
}

type AttemptOutput struct {
	Attempt AttemptView `json:"attempt"`
	Reused  bool        `json:"reused,omitempty"`
}

type ProgressOutput struct {
	EventID string `json:"event_id,omitempty"`
	Reused  bool   `json:"reused,omitempty"`
}

type FinishAttemptOutput struct {
	Attempt AttemptView `json:"attempt"`
}

type ConfirmCardOutput struct {
	EventID           string `json:"event_id"`
	ConfirmationCount int64  `json:"confirmation_count"`
	MovedToReview     bool   `json:"moved_to_review"`
	Reused            bool   `json:"reused,omitempty"`
	// Blocked 表示确认被拦下：卡片上已有更晚的追加工作要求，本次成果不计入新一轮。
	// 这是正常结果，不是错误，不需要重试；把新要求留给后续 Turn 即可。
	Blocked       bool   `json:"blocked,omitempty"`
	BlockedReason string `json:"blocked_reason,omitempty"`
}
