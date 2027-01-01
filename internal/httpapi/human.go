package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/realtime"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/store/db"
)

func (api *API) mountHumanRoutes(r chi.Router) {
	r.Get("/workspaces", api.listWorkspaces)
	r.Post("/workspaces/{workspaceID}/switch", api.switchWorkspace)
	r.Post("/workspaces/{workspaceID}/attachments", api.uploadWorkspaceAttachment)
	r.Get("/workspaces/{workspaceID}/attachments/{attachmentID}", api.getWorkspaceAttachment)

	r.Get("/projects", api.listProjects)
	r.Post("/projects", api.createProject)
	r.Get("/projects/{projectID}", api.getProject)
	r.Patch("/projects/{projectID}", api.updateProject)
	r.Get("/projects/{projectID}/cards", api.listProjectCards)
	r.Get("/projects/{projectID}/cards/done", api.listProjectDoneCards)
	r.Post("/projects/{projectID}/cards/read", api.markCardsRead)
	r.Get("/projects/{projectID}/recent-chats", api.listProjectRecentChats)
	r.Get("/projects/{projectID}/schedules", api.listProjectSchedules)
	r.Get("/projects/{projectID}/overview", api.getProjectOverview)
	// 工作台「刷新」是显式写操作：与上面的只读 GET 分开，避免读路径被当成生成触发点。
	r.Post("/projects/{projectID}/overview/refresh", api.triggerProjectOverviewRefresh)
	r.Get("/projects/{projectID}/activity", api.listProjectActivity)
	r.Get("/projects/{projectID}/activity/agents", api.listProjectActivityAgents)
	r.Post("/projects/{projectID}/discussions", api.createDiscussion)
	r.Get("/projects/{projectID}/main-discussion", api.getMainDiscussion)
	r.Post("/projects/{projectID}/main-discussion", api.openMainDiscussion)
	r.Post("/projects/{projectID}/todos", api.createTodo)

	r.Get("/cards/updates/stream", api.streamCardUpdates)
	r.Get("/notifications/push", api.getPushConfig)
	r.Get("/notifications/preferences", api.getNotificationPreferences)
	r.Put("/notifications/preferences", api.setNotificationPreferences)
	r.Put("/notifications/push/subscription", api.savePushSubscription)
	r.Delete("/notifications/push/subscription", api.deletePushSubscription)
	r.Post("/notifications/push/presence", api.touchPushPresence)
	r.Post("/notifications/push/inactive", api.idlePushSubscription)
	r.Post("/notifications/push/seen", api.ackPushCards)
	r.Get("/cards/{cardID}", api.getCard)
	r.Get("/cards/{cardID}/device-usage", api.listCardDeviceUsage)
	r.Get("/cards/{cardID}/timeline", api.getCardTimeline)
	r.Get("/cards/{cardID}/stream", api.streamCard)
	r.Post("/cards/{cardID}/read", api.markCardRead)
	r.Post("/cards/{cardID}/unread", api.markCardUnread)
	r.Patch("/cards/{cardID}", api.updateCard)
	r.Post("/cards/{cardID}/pin", api.togglePinCard)
	r.Post("/cards/{cardID}/notifications", api.toggleCardNotifications)
	r.Put("/cards/{cardID}/builtin-agent", api.setCardBuiltInAgentEnabled)
	r.Post("/cards/{cardID}/move", api.moveCard)
	r.Post("/cards/{cardID}/start", api.startCard)
	r.Post("/cards/{cardID}/discussion-state", api.setDiscussionState)
	r.Delete("/cards/{cardID}", api.deleteCard)
	r.Post("/cards/{cardID}/ongoing-state", api.setOngoingState)
	r.Post("/cards/{cardID}/acknowledge-checkin", api.acknowledgeCheckin)
	r.Post("/cards/{cardID}/model-route", api.setCardModelRoute)
	r.Put("/cards/{cardID}/reasoning-effort", api.setCardReasoningEffort)
	r.Post("/cards/{cardID}/comments", api.submitComment)
	r.Patch("/cards/{cardID}/comments/{eventID}", api.editComment)
	r.Post("/cards/{cardID}/messages/{eventID}/regenerate", api.regenerateMessage)
	r.Post("/cards/{cardID}/reply", api.replyAndContinue)
	r.Post("/cards/{cardID}/tool-approvals/{approvalID}/resolve", api.resolveToolApproval)
	r.Get("/cards/{cardID}/tool-whitelists", api.listCardToolWhitelists)
	r.Delete("/cards/{cardID}/tool-whitelists", api.clearCardToolWhitelists)
	r.Delete("/cards/{cardID}/tool-whitelists/{whitelistID}", api.deleteCardToolWhitelist)
	r.Post("/cards/{cardID}/turns/{turnID}/cancel", api.cancelPendingTurn)
	r.Post("/cards/{cardID}/turns/{turnID}/steer", api.steerPendingTurn)
	r.Patch("/cards/{cardID}/turns/{turnID}", api.editPendingTurn)
	r.Post("/cards/{cardID}/attempts/{attemptID}/retry", api.retryAttempt)
	r.Post("/cards/{cardID}/attempts/{attemptID}/cancel", api.cancelAttempt)
	r.Get("/cards/{cardID}/attempts/{attemptID}/trace", api.getAttemptTrace)
	r.Get("/cards/{cardID}/attempts/{attemptID}/trace/events", api.getAttemptTraceEvents)

	r.Get("/cards/{cardID}/schedules", api.listSchedules)
	r.Post("/cards/{cardID}/schedules", api.createSchedule)
	r.Put("/cards/{cardID}/schedules/{scheduleID}", api.updateSchedule)
	r.Delete("/cards/{cardID}/schedules/{scheduleID}", api.deleteSchedule)

	r.Get("/cards/{cardID}/watchers", api.listCardWatchers)
	r.Post("/cards/{cardID}/watchers/{watcherID}/cancel", api.cancelCardWatcher)
	r.Get("/watchers", api.listWorkspaceWatchers)

	r.Get("/triggers", api.listTriggers)
	r.Get("/triggers/deliveries", api.listWorkspaceTriggerDeliveries)
	r.Post("/triggers", api.createTrigger)
	r.Patch("/triggers/{triggerID}", api.updateTrigger)
	r.Post("/triggers/{triggerID}/rotate-secret", api.rotateTriggerSecret)
	r.Delete("/triggers/{triggerID}", api.deleteTrigger)
	r.Get("/triggers/{triggerID}/deliveries", api.listTriggerDeliveries)

	r.Get("/channels", api.listRemoteChannels)
	r.Post("/channels", api.createRemoteChannel)
	r.Get("/projects/{projectID}/primary-push-route", api.getProjectPrimaryPushRoute)
	r.Put("/projects/{projectID}/primary-push-route", api.updateProjectPrimaryPushRoute)
	r.Put("/channels/{channelID}", api.updateRemoteChannel)
	r.Post("/channels/{channelID}/enabled", api.toggleRemoteChannel)
	r.Post("/channels/{channelID}/test", api.testRemoteChannel)
	r.Delete("/channels/{channelID}", api.deleteRemoteChannel)
	r.Post("/channels/qr/start", api.startChannelQRConnect)
	r.Get("/channels/qr/{sessionID}", api.pollChannelQRConnect)
	r.Post("/channels/qr/{sessionID}/cancel", api.cancelChannelQRConnect)
	r.Post("/remote-channels/qr/start", api.startChannelQRConnect)
	r.Get("/remote-channels/qr/{sessionID}", api.pollChannelQRConnect)
	r.Post("/remote-channels/qr/{sessionID}/cancel", api.cancelChannelQRConnect)
	r.Post("/channels/weixin/login/start", api.startWeixinLogin)
	r.Get("/channels/weixin/login/{sessionID}", api.pollWeixinLogin)

	r.Get("/agent/status", api.getAgentStatus)
	r.Get("/agent/settings", api.getAgentSettings)
	r.Get("/agent/web-search", api.getWebSearchSettings)
	r.Put("/agent/web-search", api.saveWebSearchSettings)
	r.Post("/agent/web-search/test", api.testWebSearchProvider)
	r.Put("/agent/settings", api.saveAgentSettings)
	r.Put("/agent/builtin-agent", api.setBuiltInAgentEnabled)
	r.Get("/agent/tool-guard", api.getToolGuardSettings)
	r.Put("/agent/tool-guard", api.saveToolGuardSettings)
	r.Get("/agent/api-credentials", api.listAgentAPICredentials)
	r.Post("/agent/api-credentials", api.createAgentAPICredential)
	r.Put("/agent/api-credentials/{credentialID}", api.updateAgentAPICredential)
	r.Delete("/agent/api-credentials/{credentialID}", api.deleteAgentAPICredential)
	r.Post("/agent/provider-test", api.testAgentProvider)
	r.Post("/agent/provider-models", api.listAgentProviderModels)
	r.Get("/agent/model-auth", api.getModelAuthStatus)
	r.Post("/agent/model-auth/chatgpt/start", api.startChatGPTModelAuth)
	r.Post("/agent/model-auth/chatgpt/complete", api.completeChatGPTHostedTest)
	r.Post("/agent/model-auth/grok/start", api.startGrokModelAuth)
	r.Post("/agent/model-auth/grok/poll", api.pollGrokModelAuth)
	r.Delete("/agent/model-auth/{provider}/{credentialID}", api.disconnectModelAuth)
	r.Get("/agent/models", api.listAgentModels)
	r.Get("/agent/oauth-clients", api.listAuthorizedAIClients)
	r.Get("/oauth/consent", api.oauthConsentGet)
	r.Post("/oauth/consent", api.oauthConsentSubmit)
	r.Post("/agent/mcp-test", api.testAgentMCP)
	r.Get("/agent/mcp-connections", api.listAgentMCPConnections)
	r.Post("/agent/mcp-connections", api.createAgentMCPConnection)
	r.Put("/agent/mcp-connections/{connectionID}", api.updateAgentMCPConnection)
	r.Delete("/agent/mcp-connections/{connectionID}", api.deleteAgentMCPConnection)
	r.Get("/agent/nexusdock", api.getNexusDockConnection)
	r.Get("/agent/nexusdock/devices", api.listNexusDockDevices)
	r.Get("/agent/nexusdock/fleet", api.getNexusDockFleet)
	r.Get("/agent/device-tool-guards", api.listDeviceToolGuards)
	r.Get("/agent/device-tool-guards/{nodeID}", api.getDeviceToolGuard)
	r.Put("/agent/device-tool-guards/{nodeID}", api.saveDeviceToolGuard)
	r.Delete("/agent/device-tool-guards/{nodeID}", api.deleteDeviceToolGuard)
	r.Post("/agent/nexusdock/connect", api.connectNexusDock)
	r.Delete("/agent/nexusdock", api.disconnectNexusDock)
}

type projectResponse struct {
	ID                   string    `json:"id"`
	Name                 string    `json:"name"`
	Description          string    `json:"description"`
	PrimaryPushMode      string    `json:"primary_push_mode,omitempty"`
	PrimaryPushChannelID string    `json:"primary_push_channel_id,omitempty"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

type cardResponse struct {
	ID                       string     `json:"id"`
	ProjectID                string     `json:"project_id"`
	Kind                     string     `json:"kind"`
	Title                    string     `json:"title"`
	Description              string     `json:"description"`
	DiscussionState          string     `json:"discussion_state,omitempty"`
	TodoState                string     `json:"todo_state,omitempty"`
	OngoingState             string     `json:"ongoing_state,omitempty"`
	SourceDiscussionID       string     `json:"source_discussion_id,omitempty"`
	Health                   string     `json:"health,omitempty"`
	CurrentAttemptStatus     string     `json:"current_attempt_status,omitempty"`
	CurrentAttemptStartedAt  *time.Time `json:"current_attempt_started_at,omitempty"`
	CurrentAttemptRunnerName string     `json:"current_attempt_runner_name,omitempty"`
	CurrentAttemptRunnerKind string     `json:"current_attempt_runner_kind,omitempty"`
	CurrentAttemptTurnSource string     `json:"current_attempt_turn_source,omitempty"`
	UnreadHumanReplyEventID  *string    `json:"unread_human_reply_event_id,omitempty"`
	UnreadHumanReplySequence *int64     `json:"unread_human_reply_sequence,omitempty"`
	LatestAttemptStatus      string     `json:"latest_attempt_status,omitempty"`
	LatestMessageSequence    *int64     `json:"latest_message_sequence,omitempty"`
	LastReadMessageSequence  *int64     `json:"last_read_message_sequence,omitempty"`
	MarkedUnread             *bool      `json:"marked_unread,omitempty"`
	Unread                   *bool      `json:"unread,omitempty"`
	PreferredModelRouteID    *string    `json:"preferred_model_route_id,omitempty"`
	// PreferredReasoningEffort 是该卡会话级思考强度覆盖，空串表示跟随路由默认。
	PreferredReasoningEffort string `json:"preferred_reasoning_effort"`
	// ReasoningLevels 是当前生效模型可选的档位，输入框选择器只列这些值；为空表示该模型没有档位证据。
	ReasoningLevels      []string   `json:"reasoning_levels,omitempty"`
	PinnedAt             *time.Time `json:"pinned_at,omitempty"`
	NotificationsMuted   bool       `json:"notifications_muted"`
	TodoNotificationMode string     `json:"todo_notification_mode"`
	BuiltinAgentEnabled  bool       `json:"builtin_agent_enabled"`
	// CheckinCriteria 是 Ongoing 卡的巡检判定条件（自然语言），未配置时返回 null。
	CheckinCriteria *string   `json:"checkin_criteria"`
	CheckinDisabled bool      `json:"checkin_disabled"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`

	// 只在列表摘要中返回：被安全守卫挂起、等待人工确认的工具调用数量。
	PendingToolApprovalCount *int64 `json:"pending_tool_approval_count,omitempty"`
	// 列表摘要与创建/详情接口返回：卡片自身附带的图片数量及详情元数据。
	AttachmentCount *int64                     `json:"attachment_count,omitempty"`
	Attachments     []store.CardAttachmentMeta `json:"attachments,omitempty"`

	// 远程通道专属讨论卡托管标记：当讨论卡由某个远程通道自动创建并托管时返回，
	// 前端据此对标题与描述做只读保护（仍允许置顶、静音、归档与删除）。
	ManagedByRemoteChannelID       *string `json:"managed_by_remote_channel_id,omitempty"`
	ManagedByRemoteChannelName     *string `json:"managed_by_remote_channel_name,omitempty"`
	ManagedByRemoteChannelPlatform *string `json:"managed_by_remote_channel_platform,omitempty"`
}

// recentChatResponse 是「最近聊过」的一行：会话 + 本人最后那条可见消息。
// MessageID/Sequence 指向 Timeline 里真实存在的事件，前端据此定位回原对话。
type recentChatResponse struct {
	CardID     string    `json:"card_id"`
	MessageID  string    `json:"message_id"`
	Sequence   int64     `json:"sequence"`
	Preview    string    `json:"preview"`
	OccurredAt time.Time `json:"occurred_at"`
}

func applyRemoteChannelBinding(resp *cardResponse, b store.RemoteChannelConversationBinding) {
	id := b.ChannelID.String()
	name := b.ChannelName
	platform := string(b.Platform)
	resp.ManagedByRemoteChannelID = &id
	resp.ManagedByRemoteChannelName = &name
	resp.ManagedByRemoteChannelPlatform = &platform
}

type cardReadResponse struct {
	LastReadMessageSequence int64 `json:"last_read_message_sequence"`
	Unread                  bool  `json:"unread"`
	MarkedUnread            bool  `json:"marked_unread"`
}

// maxBulkMarkReadCards 限制一次批量标已读的卡片上限。前端按当前列表的未读数提交，
// 正常情况下远低于该值；超限说明请求异常，直接拒绝，不做静默截断。
const maxBulkMarkReadCards = 200

type bulkMarkCardsReadRequest struct {
	CardIDs []string `json:"card_ids"`
}

type bulkMarkCardsReadResponse struct {
	UpdatedCount   int      `json:"updated_count"`
	UpdatedCardIDs []string `json:"updated_card_ids"`
}

type attemptResponse struct {
	Origin           *store.TurnOrigin `json:"origin,omitempty"`
	DeviceNodeID     string            `json:"device_node_id,omitempty"`
	DeviceName       string            `json:"device_name,omitempty"`
	Model            string            `json:"model,omitempty"`
	ID               string            `json:"id"`
	TurnID           string            `json:"turn_id"`
	SourceEventID    string            `json:"source_event_id,omitempty"`
	AttemptNumber    int               `json:"attempt_number"`
	Reason           string            `json:"reason"`
	RetryOfAttemptID string            `json:"retry_of_attempt_id,omitempty"`
	Status           string            `json:"status"`
	CurrentStage     string            `json:"current_stage,omitempty"`
	ProgressSummary  string            `json:"progress_summary,omitempty"`
	ErrorSummary     string            `json:"error_summary,omitempty"`
	CanRetry         bool              `json:"can_retry,omitempty"`
	CreatedAt        time.Time         `json:"created_at"`
	StartedAt        *time.Time        `json:"started_at,omitempty"`
	FinishedAt       *time.Time        `json:"finished_at,omitempty"`
}

type eventResponse struct {
	ID              string                `json:"id"`
	Sequence        int64                 `json:"sequence"`
	Type            string                `json:"type"`
	AttemptID       string                `json:"attempt_id,omitempty"`
	SourceCardID    string                `json:"source_card_id,omitempty"`
	SourceCardTitle string                `json:"source_card_title,omitempty"`
	Content         string                `json:"content"`
	CheckinStatus   string                `json:"checkin_status,omitempty"`
	Message         json.RawMessage       `json:"message,omitempty"`
	ToolApprovalID  string                `json:"tool_approval_id,omitempty"`
	ToolApproval    *toolApprovalResponse `json:"tool_approval,omitempty"`
	ActorName       string                `json:"actor_name"`
	ActorKind       string                `json:"actor_kind"`
	CreatedAt       time.Time             `json:"created_at"`
}

type pendingTurnResponse struct {
	DeviceNodeID  string    `json:"device_node_id,omitempty"`
	DeviceName    string    `json:"device_name,omitempty"`
	ID            string    `json:"id"`
	Sequence      int64     `json:"sequence"`
	Source        string    `json:"source"`
	DispatchMode  string    `json:"dispatch_mode"`
	SourceEventID string    `json:"source_event_id,omitempty"`
	Content       string    `json:"content"`
	CreatedAt     time.Time `json:"created_at"`
}

type scheduleResponse struct {
	ID              string     `json:"id"`
	Enabled         bool       `json:"enabled"`
	Frequency       string     `json:"frequency"`
	DayOfWeek       *int       `json:"day_of_week,omitempty"`
	DayOfMonth      *int       `json:"day_of_month,omitempty"`
	Hour            int        `json:"hour"`
	Minute          int        `json:"minute"`
	IntervalMinutes *int       `json:"interval_minutes,omitempty"`
	Timezone        string     `json:"timezone"`
	NextTriggerAt   time.Time  `json:"next_trigger_at"`
	LastTriggeredAt *time.Time `json:"last_triggered_at,omitempty"`
}

type projectScheduleResponse struct {
	ID                    string     `json:"id"`
	CardID                string     `json:"card_id"`
	CardTitle             string     `json:"card_title"`
	OngoingState          string     `json:"ongoing_state"`
	Enabled               bool       `json:"enabled"`
	Frequency             string     `json:"frequency"`
	DayOfWeek             *int       `json:"day_of_week,omitempty"`
	DayOfMonth            *int       `json:"day_of_month,omitempty"`
	Hour                  int        `json:"hour"`
	Minute                int        `json:"minute"`
	IntervalMinutes       *int       `json:"interval_minutes,omitempty"`
	Timezone              string     `json:"timezone"`
	NextTriggerAt         time.Time  `json:"next_trigger_at"`
	LastTriggeredAt       *time.Time `json:"last_triggered_at,omitempty"`
	LastAttemptStatus     string     `json:"last_attempt_status,omitempty"`
	LastAttemptFinishedAt *time.Time `json:"last_attempt_finished_at,omitempty"`
}

type activityAgentResponse struct {
	ID   string            `json:"id"`
	Name string            `json:"name"`
	Kind domain.SourceKind `json:"kind"`
}

type projectActivityResponse struct {
	ID           string            `json:"id"`
	CardID       string            `json:"card_id"`
	CardTitle    string            `json:"card_title"`
	CardKind     string            `json:"card_kind"`
	ActivityType string            `json:"activity_type"`
	Status       string            `json:"status"`
	Content      string            `json:"content"`
	ActorName    string            `json:"actor_name,omitempty"`
	SourceID     string            `json:"source_id,omitempty"`
	SourceKind   domain.SourceKind `json:"source_kind,omitempty"`
	OccurredAt   time.Time         `json:"occurred_at"`
}

type cardDetailResponse struct {
	Card           cardResponse          `json:"card"`
	CurrentAttempt *attemptResponse      `json:"current_attempt"`
	Timeline       []eventResponse       `json:"timeline"`
	HasMoreBefore  bool                  `json:"has_more_before"`
	OldestSequence int64                 `json:"oldest_sequence"`
	PendingTurns   []pendingTurnResponse `json:"pending_turns"`
	AttemptHistory []attemptResponse     `json:"attempt_history"`
	Schedules      []scheduleResponse    `json:"schedules"`
	Health         string                `json:"health"`
	LastCheckin    *eventResponse        `json:"last_checkin"`
}

type cardTimelineResponse struct {
	AttemptHistory []attemptResponse `json:"attempt_history"`
	Timeline       []eventResponse   `json:"timeline"`
	HasMoreBefore  bool              `json:"has_more_before"`
	OldestSequence int64             `json:"oldest_sequence"`
}

type doneCardsResponse struct {
	Cards      []cardResponse `json:"cards"`
	TotalCount int64          `json:"total_count"`
	HasMore    bool           `json:"has_more"`
}

type commentResultResponse struct {
	EventID string `json:"event_id"`
	TurnID  string `json:"turn_id"`
	Reused  bool   `json:"reused"`
}

type retryResultResponse struct {
	AttemptID string `json:"attempt_id"`
	Reused    bool   `json:"reused"`
}

func (api *API) listProjects(w http.ResponseWriter, r *http.Request) {
	identity := identityFromRequest(r)
	projects, err := api.store.ListProjects(r.Context(), identity.WorkspaceID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	response := make([]projectResponse, 0, len(projects))
	for _, project := range projects {
		response = append(response, projectToResponse(project))
	}
	writeJSON(w, http.StatusOK, response)
}

func (api *API) createProject(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	request.Name = strings.TrimSpace(request.Name)
	if request.Name == "" {
		writeError(w, http.StatusBadRequest, "invalid_name", "project name is required")
		return
	}
	identity := identityFromRequest(r)
	project, err := api.store.CreateProject(
		r.Context(), identity.WorkspaceID,
		request.Name, strings.TrimSpace(request.Description),
	)
	if err != nil {
		api.handleError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, projectToResponse(project))
}

func (api *API) getProject(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseUUIDParam(w, r, "projectID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	project, err := api.store.GetProject(r.Context(), identity.WorkspaceID, projectID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, projectToResponse(project))
}

func (api *API) updateProject(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseUUIDParam(w, r, "projectID")
	if !ok {
		return
	}
	var request struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	request.Name = strings.TrimSpace(request.Name)
	if request.Name == "" {
		writeError(w, http.StatusBadRequest, "invalid_name", "project name is required")
		return
	}
	identity := identityFromRequest(r)
	project, err := api.store.UpdateProject(
		r.Context(), identity.WorkspaceID, projectID,
		request.Name, strings.TrimSpace(request.Description),
	)
	if err != nil {
		api.handleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, projectToResponse(project))
}

func (api *API) listProjectCards(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseUUIDParam(w, r, "projectID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)

	channelBindings, _ := api.store.ListRemoteChannelConversationBindings(r.Context(), identity.WorkspaceID)

	// If caller explicitly passes all=true, retain backward-compatible full query.
	// Otherwise, default to truncated active cards + latest N done cards.
	if r.URL.Query().Get("all") == "true" {
		cards, err := api.store.ListProjectCardSummaries(
			r.Context(), identity.WorkspaceID, projectID, identity.SourceID,
		)
		if err != nil {
			api.handleError(w, err)
			return
		}
		response := make([]cardResponse, 0, len(cards))
		for _, card := range cards {
			item := cardSummaryToResponse(card)
			if b, ok := channelBindings[card.ID]; ok {
				applyRemoteChannelBinding(&item, b)
			}
			response = append(response, item)
		}
		writeJSON(w, http.StatusOK, response)
		return
	}

	doneLimit := 30
	if limitStr := r.URL.Query().Get("done_limit"); limitStr != "" {
		if parsed, err := strconv.Atoi(limitStr); err == nil && parsed >= 0 {
			doneLimit = parsed
		}
	}

	var (
		activeCards []db.ListProjectActiveCardSummariesRow
		doneCards   []db.ListProjectDoneCardsPagedRow
	)
	group, groupCtx := errgroup.WithContext(r.Context())
	group.Go(func() error {
		var err error
		activeCards, err = api.store.ListProjectActiveCardSummaries(
			groupCtx, identity.WorkspaceID, projectID, identity.SourceID,
		)
		return err
	})
	if doneLimit > 0 {
		group.Go(func() error {
			var err error
			doneCards, err = api.store.ListProjectDoneCardsPaged(
				groupCtx, identity.WorkspaceID, projectID, identity.SourceID, int32(doneLimit), 0,
			)
			return err
		})
	}
	if err := group.Wait(); err != nil {
		api.handleError(w, err)
		return
	}

	response := make([]cardResponse, 0, len(activeCards)+len(doneCards))
	for _, card := range activeCards {
		item := activeCardSummaryToResponse(card)
		if b, ok := channelBindings[card.ID]; ok {
			applyRemoteChannelBinding(&item, b)
		}
		response = append(response, item)
	}
	for _, card := range doneCards {
		item := doneCardSummaryToResponse(card)
		if b, ok := channelBindings[card.ID]; ok {
			applyRemoteChannelBinding(&item, b)
		}
		response = append(response, item)
	}

	writeJSON(w, http.StatusOK, response)
}

func (api *API) listProjectDoneCards(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseUUIDParam(w, r, "projectID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)

	limit := 30
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if parsed, err := strconv.Atoi(limitStr); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	offset := 0
	if offsetStr := r.URL.Query().Get("offset"); offsetStr != "" {
		if parsed, err := strconv.Atoi(offsetStr); err == nil && parsed >= 0 {
			offset = parsed
		}
	}

	doneCards, err := api.store.ListProjectDoneCardsPaged(
		r.Context(), identity.WorkspaceID, projectID, identity.SourceID, int32(limit), int32(offset),
	)
	if err != nil {
		api.handleError(w, err)
		return
	}

	totalCount, err := api.store.CountProjectDoneCards(r.Context(), identity.WorkspaceID, projectID)
	if err != nil {
		api.handleError(w, err)
		return
	}

	cards := make([]cardResponse, 0, len(doneCards))
	for _, card := range doneCards {
		cards = append(cards, doneCardSummaryToResponse(card))
	}

	writeJSON(w, http.StatusOK, doneCardsResponse{
		Cards:      cards,
		TotalCount: totalCount,
		HasMore:    int64(offset+len(doneCards)) < totalCount,
	})
}

func (api *API) listProjectRecentChats(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseUUIDParam(w, r, "projectID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)

	chats, err := api.store.ListProjectRecentChats(
		r.Context(), identity.WorkspaceID, projectID, identity.SourceID, recentChatRowLimit,
	)
	if err != nil {
		api.handleError(w, err)
		return
	}

	response := make([]recentChatResponse, 0, len(chats))
	for _, chat := range chats {
		response = append(response, recentChatResponse{
			CardID:     chat.CardID.String(),
			MessageID:  chat.MessageID.String(),
			Sequence:   chat.MessageSequence,
			Preview:    recentChatPreview(chat.Content),
			OccurredAt: chat.CreatedAt.Time,
		})
	}
	writeJSON(w, http.StatusOK, response)
}

// recentChatRowLimit 限制一次返回的会话数：快速切换只需要最近聊过的那一段，
// 不做分页就不会因为项目卡片多而拉回大量正文。
const recentChatRowLimit int32 = 60

// recentChatPreviewMaxRunes 是列表预览的最大字符数，超出部分截断：
// 列表只负责“一眼认出聊过什么”，全文点进去看。
const recentChatPreviewMaxRunes = 120

// recentChatPreview 把用户消息压成单行预览。
// 折叠换行与连续空白，避免一条多段消息把列表行撑成多行；空白正文（例如只有附件）回落到空串，
// 由前端展示占位说明，不猜测内容。
func recentChatPreview(content string) string {
	single := strings.Join(strings.Fields(content), " ")
	runes := []rune(single)
	if len(runes) <= recentChatPreviewMaxRunes {
		return single
	}
	return strings.TrimSpace(string(runes[:recentChatPreviewMaxRunes-1])) + "…"
}

func (api *API) markCardRead(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)

	var upToSequence int64
	if raw := r.URL.Query().Get("up_to_sequence"); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed <= 0 {
			writeError(w, http.StatusBadRequest, "invalid_up_to_sequence", "up_to_sequence must be a positive integer")
			return
		}
		upToSequence = parsed
	}

	var (
		sequence int64
		err      error
	)
	if upToSequence > 0 {
		sequence, err = api.store.MarkCardReadUpTo(
			r.Context(), identity.WorkspaceID, cardID, identity.SourceID, upToSequence,
		)
	} else {
		sequence, err = api.store.MarkCardRead(
			r.Context(), identity.WorkspaceID, cardID, identity.SourceID,
		)
	}
	if err != nil {
		api.handleError(w, err)
		return
	}
	response := cardReadResponse{
		LastReadMessageSequence: sequence,
		Unread:                  false,
		MarkedUnread:            false,
	}
	if upToSequence > 0 {
		if state, stateErr := api.store.GetCardReadState(r.Context(), identity.WorkspaceID, cardID, identity.SourceID); stateErr == nil {
			response.Unread = state.Unread
			response.MarkedUnread = state.MarkedUnread
		}
	}
	if api.live != nil {
		api.live.NotifyWorkspaceSSE(identity.WorkspaceID)
	}
	writeJSON(w, http.StatusOK, response)
}

func (api *API) markCardUnread(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	sequence, err := api.store.MarkCardUnread(
		r.Context(), identity.WorkspaceID, cardID, identity.SourceID,
	)
	if err != nil {
		api.handleError(w, err)
		return
	}
	if api.live != nil {
		api.live.NotifyWorkspaceSSE(identity.WorkspaceID)
	}
	writeJSON(w, http.StatusOK, cardReadResponse{
		LastReadMessageSequence: sequence,
		Unread:                  true,
		MarkedUnread:            true,
	})
}

// markCardsRead 用一次请求把同一项目内多张卡片标为已读，替代前端逐卡发请求。
//
// 参数校验先于任何写入：ID 非法、集合为空或超过上限都整批拒绝，所以失败时一张卡都不会变。
// 项目按当前认证身份所在 Workspace 校验，跨 Workspace 的项目直接 404，不会变成静默成功。
// 项目内已经失效或不属于该项目的卡片 ID 由存储层忽略，返回的 updated_count 是真正发生变化的数量，
// 重复点击（已经全部已读）时返回 0。
func (api *API) markCardsRead(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseUUIDParam(w, r, "projectID")
	if !ok {
		return
	}
	var request bulkMarkCardsReadRequest
	if !decodeJSON(w, r, &request) {
		return
	}
	identity := identityFromRequest(r)
	if _, err := api.store.GetProject(r.Context(), identity.WorkspaceID, projectID); err != nil {
		api.handleError(w, err)
		return
	}

	// 同一批里重复的 ID 只算一次，避免前端重复选择把计数和上限判断带偏。
	cardIDs := make([]uuid.UUID, 0, len(request.CardIDs))
	seen := make(map[uuid.UUID]struct{}, len(request.CardIDs))
	for _, raw := range request.CardIDs {
		cardID, err := uuid.Parse(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_card_id", "card_ids must contain valid card ids")
			return
		}
		if _, duplicate := seen[cardID]; duplicate {
			continue
		}
		seen[cardID] = struct{}{}
		cardIDs = append(cardIDs, cardID)
	}
	if len(cardIDs) == 0 {
		writeError(w, http.StatusBadRequest, "empty_card_ids", "card_ids must not be empty")
		return
	}
	if len(cardIDs) > maxBulkMarkReadCards {
		writeError(w, http.StatusBadRequest, "too_many_card_ids",
			fmt.Sprintf("card_ids must not exceed %d cards", maxBulkMarkReadCards))
		return
	}

	updated, err := api.store.MarkCardsRead(
		r.Context(), identity.WorkspaceID, projectID, identity.SourceID, cardIDs,
	)
	if err != nil {
		api.handleError(w, err)
		return
	}
	if len(updated) > 0 && api.live != nil {
		api.live.NotifyWorkspaceSSE(identity.WorkspaceID)
	}
	response := bulkMarkCardsReadResponse{
		UpdatedCount:   len(updated),
		UpdatedCardIDs: make([]string, 0, len(updated)),
	}
	for _, cardID := range updated {
		response.UpdatedCardIDs = append(response.UpdatedCardIDs, cardID.String())
	}
	writeJSON(w, http.StatusOK, response)
}

func (api *API) listProjectSchedules(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseUUIDParam(w, r, "projectID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	rows, err := api.store.ListProjectSchedules(r.Context(), identity.WorkspaceID, projectID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	response := make([]projectScheduleResponse, 0, len(rows))
	for _, row := range rows {
		hour, minute := scheduleHourMinute(row.TimeOfDay.Microseconds)
		item := projectScheduleResponse{
			ID: row.ID.String(), CardID: row.CardID.String(), CardTitle: row.CardTitle,
			Enabled: row.Enabled, Frequency: row.Frequency, Hour: hour, Minute: minute,
			Timezone: row.Timezone, NextTriggerAt: row.NextTriggerAt.Time,
		}
		if row.OngoingState.Valid {
			item.OngoingState = row.OngoingState.String
		}
		if row.DayOfWeek.Valid {
			value := int(row.DayOfWeek.Int16)
			item.DayOfWeek = &value
		}
		if row.DayOfMonth.Valid {
			value := int(row.DayOfMonth.Int16)
			item.DayOfMonth = &value
		}
		if row.IntervalMinutes.Valid {
			value := int(row.IntervalMinutes.Int32)
			item.IntervalMinutes = &value
		}
		if row.LastTriggeredAt.Valid {
			value := row.LastTriggeredAt.Time
			item.LastTriggeredAt = &value
		}
		if row.LastAttemptStatus.Valid {
			item.LastAttemptStatus = row.LastAttemptStatus.String
		}
		if row.LastAttemptFinishedAt.Valid {
			value := row.LastAttemptFinishedAt.Time
			item.LastAttemptFinishedAt = &value
		}
		response = append(response, item)
	}
	writeJSON(w, http.StatusOK, response)
}

func (api *API) listProjectActivity(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseUUIDParam(w, r, "projectID")
	if !ok {
		return
	}
	limit := int32(60)
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 100 {
			writeError(w, http.StatusBadRequest, "invalid_limit", "limit must be between 1 and 100")
			return
		}
		limit = int32(value)
	}
	var sourceID uuid.NullUUID
	if raw := strings.TrimSpace(r.URL.Query().Get("source_id")); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil {
			writeError(w, http.StatusBadRequest, "invalid_source_id", "source_id must be a non-zero UUID")
			return
		}
		sourceID = uuid.NullUUID{UUID: id, Valid: true}
	}
	identity := identityFromRequest(r)
	rows, err := api.store.ListProjectActivity(r.Context(), identity.WorkspaceID, projectID, limit, sourceID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	response := make([]projectActivityResponse, 0, len(rows))
	for _, row := range rows {
		response = append(response, projectActivityResponse{
			ID: row.ID.String(), CardID: row.CardID.String(), CardTitle: row.CardTitle,
			CardKind: row.CardKind, ActivityType: row.ActivityType, Status: row.Status,
			Content: row.Content, ActorName: row.ActorName, OccurredAt: row.OccurredAt.Time,
			SourceID: row.SourceID, SourceKind: domain.SourceKind(row.SourceKind),
		})
	}
	writeJSON(w, http.StatusOK, response)
}

func (api *API) listProjectActivityAgents(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseUUIDParam(w, r, "projectID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	rows, err := api.store.ListProjectActivityAgents(r.Context(), identity.WorkspaceID, projectID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	response := make([]activityAgentResponse, 0, len(rows))
	for _, row := range rows {
		response = append(response, activityAgentResponse{
			ID: row.ID.String(), Name: row.Name, Kind: domain.SourceKind(row.Kind),
		})
	}
	writeJSON(w, http.StatusOK, response)
}

func (api *API) createDiscussion(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseUUIDParam(w, r, "projectID")
	if !ok {
		return
	}
	var preferredRouteID uuid.NullUUID
	builtInAgentEnabled := true
	if r.Body != nil && r.ContentLength > 0 {
		var request struct {
			PreferredModelRouteID *string `json:"preferred_model_route_id,omitempty"`
			BuiltInAgentEnabled   *bool   `json:"builtin_agent_enabled,omitempty"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		if request.PreferredModelRouteID != nil && strings.TrimSpace(*request.PreferredModelRouteID) != "" {
			id, err := uuid.Parse(strings.TrimSpace(*request.PreferredModelRouteID))
			if err != nil || id == uuid.Nil {
				writeError(w, http.StatusBadRequest, "invalid_preferred_model_route_id", "invalid preferred_model_route_id")
				return
			}
			preferredRouteID = uuid.NullUUID{UUID: id, Valid: true}
		}
		if request.BuiltInAgentEnabled != nil {
			builtInAgentEnabled = *request.BuiltInAgentEnabled
		}
	}
	identity := identityFromRequest(r)
	if _, err := api.store.GetProject(r.Context(), identity.WorkspaceID, projectID); err != nil {
		api.handleError(w, err)
		return
	}
	card, err := api.store.CreateDiscussionWithOptions(
		r.Context(), identity.WorkspaceID, projectID, identity.SourceID, preferredRouteID, builtInAgentEnabled,
	)
	if err != nil {
		api.handleError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, cardToResponse(card))
}

func (api *API) getMainDiscussion(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseUUIDParam(w, r, "projectID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	card, err := api.store.MainDiscussion(r.Context(), identity.WorkspaceID, projectID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	resp := cardToResponse(card)
	if readState, readErr := api.store.GetCardReadState(r.Context(), identity.WorkspaceID, card.ID, identity.SourceID); readErr == nil {
		applyCardReadState(&resp, readState)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (api *API) openMainDiscussion(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseUUIDParam(w, r, "projectID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	card, created, err := api.store.EnsureMainDiscussion(
		r.Context(), identity.WorkspaceID, projectID, identity.SourceID,
	)
	if err != nil {
		api.handleError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, cardToResponse(card))
}

func (api *API) createTodo(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseUUIDParam(w, r, "projectID")
	if !ok {
		return
	}
	var request struct {
		Title               string   `json:"title"`
		Description         string   `json:"description"`
		AttachmentIDs       []string `json:"attachment_ids,omitempty"`
		AutoStart           bool     `json:"auto_start"`
		BuiltInAgentEnabled *bool    `json:"builtin_agent_enabled,omitempty"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	request.Title = strings.TrimSpace(request.Title)
	if request.Title == "" {
		writeError(w, http.StatusBadRequest, "invalid_title", "todo title is required")
		return
	}
	attachmentIDs, ok := parseAttachmentIDs(w, request.AttachmentIDs)
	if !ok {
		return
	}

	identity := identityFromRequest(r)
	if _, err := api.store.GetProject(r.Context(), identity.WorkspaceID, projectID); err != nil {
		api.handleError(w, err)
		return
	}
	card, cardAttachments, err := api.store.CreateTodoCardWithDetails(r.Context(), store.CreateTodoCardOptions{
		WorkspaceID:           identity.WorkspaceID,
		ProjectID:             projectID,
		SourceID:              identity.SourceID,
		Title:                 request.Title,
		Description:           strings.TrimSpace(request.Description),
		RequiredConfirmations: 1,
		AttachmentIDs:         attachmentIDs,
		AutoStart:             request.AutoStart,
		BuiltInAgentEnabled:   request.BuiltInAgentEnabled,
	})
	if err != nil {
		api.handleError(w, err)
		return
	}
	resp := cardToResponse(card)
	if len(cardAttachments) > 0 {
		count := int64(len(cardAttachments))
		resp.AttachmentCount = &count
		resp.Attachments = cardAttachments
	}
	writeJSON(w, http.StatusCreated, resp)
}

// startCard 为尚未开始执行过的待办或定时卡片一键发起首轮系统执行。
func (api *API) startCard(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	var request struct {
		DeviceTarget          *store.DeviceTarget `json:"device_target,omitempty"`
		PreferredModelRouteID *string             `json:"preferred_model_route_id,omitempty"`
	}
	if r.ContentLength != 0 {
		if !decodeJSON(w, r, &request) {
			return
		}
	}
	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idempotencyKey == "" {
		writeError(w, http.StatusBadRequest, "idempotency_key_required", "Idempotency-Key header is required")
		return
	}

	var preferredRouteID *uuid.UUID
	if request.PreferredModelRouteID != nil && strings.TrimSpace(*request.PreferredModelRouteID) != "" {
		id, err := uuid.Parse(strings.TrimSpace(*request.PreferredModelRouteID))
		if err != nil || id == uuid.Nil {
			writeError(w, http.StatusBadRequest, "invalid_preferred_model_route_id", "invalid preferred_model_route_id")
			return
		}
		preferredRouteID = &id
	}

	identity := identityFromRequest(r)
	result, err := api.store.StartCardExecution(r.Context(), store.StartCardExecutionParams{
		WorkspaceID:           identity.WorkspaceID,
		CardID:                cardID,
		AuthorSourceID:        identity.SourceID,
		IdempotencyKey:        idempotencyKey,
		DeviceTarget:          request.DeviceTarget,
		PreferredModelRouteID: preferredRouteID,
	})
	if err != nil {
		api.handleError(w, err)
		return
	}
	if !result.Reused && api.live != nil {
		api.live.Publish(cardID, realtime.Event{Type: "card.updated"})
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"turn_id": result.Turn.ID.String(),
		"reused":  result.Reused,
	})
}

func (api *API) getCard(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	ctx := r.Context()
	card, err := api.store.GetCard(ctx, identity.WorkspaceID, cardID)
	if err != nil {
		api.handleError(w, err)
		return
	}

	var (
		currentAttempt  *store.SessionAttemptView
		timelineResp    []eventResponse
		hasMoreBefore   bool
		oldestSeq       int64
		pendingTurns    []store.PendingTurnView
		schedules       []db.CardSchedule
		lastCheckin     *db.Event
		health          domain.CheckinStatus = domain.CheckinUnknown
		cardAttachments []store.CardAttachmentMeta
		readState       *store.CardReadState
	)

	isOngoing := card.Kind == string(domain.CardKindOngoing)
	isAll := r.URL.Query().Get("all") == "true"

	g, gctx := errgroup.WithContext(ctx)

	// 1. CurrentAttemptView
	g.Go(func() error {
		attempt, err := api.store.CurrentAttemptView(gctx, identity.WorkspaceID, cardID)
		if err != nil {
			return fmt.Errorf("current attempt: %w", err)
		}
		currentAttempt = attempt
		return nil
	})

	// 2. Timeline
	g.Go(func() error {
		if isAll {
			timeline, err := api.store.ListCardTimeline(gctx, identity.WorkspaceID, cardID)
			if err != nil {
				return fmt.Errorf("timeline: %w", err)
			}
			timelineResp = timelineToResponse(timeline)
			if len(timelineResp) > 0 {
				oldestSeq = timelineResp[0].Sequence
			}
			return nil
		}

		limit := 50
		if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
			if parsed, err := strconv.Atoi(limitStr); err == nil && parsed > 0 {
				limit = parsed
			}
		}
		rows, err := api.store.ListCardTimelineBefore(
			gctx, identity.WorkspaceID, cardID, 1<<62-1, int32(limit+1),
		)
		if err != nil {
			return fmt.Errorf("timeline before: %w", err)
		}
		if len(rows) > limit {
			hasMoreBefore = true
			rows = rows[1:]
		}
		timelineResp = timelineBeforeToResponse(rows)
		if len(timelineResp) > 0 {
			oldestSeq = timelineResp[0].Sequence
		}
		return nil
	})

	// 3. PendingTurns
	g.Go(func() error {
		turns, err := api.store.ListPendingTurns(gctx, identity.WorkspaceID, cardID)
		if err != nil {
			return fmt.Errorf("pending turns: %w", err)
		}
		pendingTurns = turns
		return nil
	})

	// 3.5. CardAttachments（新建待办等场景下直接挂在卡片上的图片）
	g.Go(func() error {
		atts, err := api.store.ListCardAttachments(gctx, identity.WorkspaceID, cardID)
		if err != nil {
			return fmt.Errorf("card attachments: %w", err)
		}
		cardAttachments = atts
		return nil
	})

	// 3.6. CardReadState（单卡详情同步返回当前人类用户的已读水位线与未读状态，供前端在自动标已读前定位未读分隔符）
	g.Go(func() error {
		state, err := api.store.GetCardReadState(gctx, identity.WorkspaceID, cardID, identity.SourceID)
		if err != nil {
			return fmt.Errorf("card read state: %w", err)
		}
		readState = &state
		return nil
	})

	// 4 & 5. Ongoing specific queries
	if isOngoing {
		g.Go(func() error {
			scheds, err := api.store.ListSchedules(gctx, identity.WorkspaceID, cardID)
			if err != nil {
				return fmt.Errorf("schedules: %w", err)
			}
			schedules = scheds
			return nil
		})

		g.Go(func() error {
			checkin, err := api.store.LatestCheckin(gctx, identity.WorkspaceID, cardID)
			if err != nil {
				return fmt.Errorf("latest checkin: %w", err)
			}
			lastCheckin = checkin
			h, err := api.store.Health(gctx, identity.WorkspaceID, cardID)
			if err != nil {
				return fmt.Errorf("health: %w", err)
			}
			health = h
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		api.handleError(w, err)
		return
	}
	api.attachToolApprovals(ctx, identity.WorkspaceID, cardID, timelineResp)
	api.enrichTimelineAttachments(ctx, identity.WorkspaceID, timelineResp)

	// 6. AttemptHistory depends on oldestSeq from Timeline
	var attemptHistory []store.SessionAttemptView
	if len(timelineResp) > 0 {
		history, err := api.store.ListTimelineAttempts(ctx, identity.WorkspaceID, cardID, oldestSeq, 1<<62-1)
		if err != nil {
			api.handleError(w, err)
			return
		}
		attemptHistory = history
	}

	response := cardDetailResponse{
		Card:           cardToResponse(card),
		Timeline:       timelineResp,
		HasMoreBefore:  hasMoreBefore,
		OldestSequence: oldestSeq,
		PendingTurns:   pendingTurnsToResponse(pendingTurns),
		AttemptHistory: attemptsToResponse(attemptHistory),
		Schedules:      schedulesToResponse(schedules),
		Health:         string(health),
	}
	if binding, ok, bindErr := api.store.GetRemoteChannelForConversationCard(ctx, identity.WorkspaceID, card.ID); bindErr == nil && ok {
		applyRemoteChannelBinding(&response.Card, binding)
	}
	// 输入框的思考强度选择器只列当前模型可用档位；没有档位证据时返回空列表，前端隐藏控件。
	if levels, _ := api.cardReasoningState(ctx, identity.WorkspaceID, card); len(levels) > 0 {
		response.Card.ReasoningLevels = levels
	}
	if readState != nil {
		applyCardReadState(&response.Card, *readState)
	}
	if len(cardAttachments) > 0 {
		count := int64(len(cardAttachments))
		response.Card.AttachmentCount = &count
		response.Card.Attachments = cardAttachments
	}
	if currentAttempt != nil {
		attempt := attemptToResponse(*currentAttempt)
		response.CurrentAttempt = &attempt
		response.Card.CurrentAttemptStatus = string(currentAttempt.Status)
		if currentAttempt.StartedAt != nil {
			startedAt := currentAttempt.StartedAt.UTC()
			response.Card.CurrentAttemptStartedAt = &startedAt
		}
		response.Card.CurrentAttemptRunnerName = currentAttempt.RunnerName
		response.Card.CurrentAttemptRunnerKind = string(currentAttempt.RunnerKind)
		response.Card.CurrentAttemptTurnSource = string(currentAttempt.Source)
	}
	if err := api.attachTurnOrigins(r, cardID, response.AttemptHistory, response.CurrentAttempt); err != nil {
		api.handleError(w, err)
		return
	}
	if len(attemptHistory) > 0 {
		response.Card.LatestAttemptStatus = string(attemptHistory[0].Status)
	}
	if lastCheckin != nil {
		for i := len(response.Timeline) - 1; i >= 0; i-- {
			if response.Timeline[i].ID == lastCheckin.ID.String() {
				checkin := response.Timeline[i]
				response.LastCheckin = &checkin
				break
			}
		}
	}
	if card.Kind == string(domain.CardKindOngoing) {
		response.Card.Health = string(health)
	}
	writeJSON(w, http.StatusOK, response)
}

func (api *API) getCardTimeline(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)

	limit := 50
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if parsed, err := strconv.Atoi(limitStr); err == nil && parsed > 0 {
			limit = parsed
		}
	}

	var beforeSeq int64 = 1<<62 - 1
	if seqStr := r.URL.Query().Get("before_sequence"); seqStr != "" {
		if parsed, err := strconv.ParseInt(seqStr, 10, 64); err == nil && parsed > 0 {
			beforeSeq = parsed
		}
	}

	// Pull limit+1 items to check hasMoreBefore
	rows, err := api.store.ListCardTimelineBefore(
		r.Context(), identity.WorkspaceID, cardID, beforeSeq, int32(limit+1),
	)
	if err != nil {
		api.handleError(w, err)
		return
	}

	hasMoreBefore := false
	if len(rows) > limit {
		hasMoreBefore = true
		rows = rows[1:] // drop the oldest extra item
	}

	timelineResp := timelineBeforeToResponse(rows)
	api.attachToolApprovals(r.Context(), identity.WorkspaceID, cardID, timelineResp)
	api.enrichTimelineAttachments(r.Context(), identity.WorkspaceID, timelineResp)
	var oldestSeq int64
	if len(timelineResp) > 0 {
		oldestSeq = timelineResp[0].Sequence
	}

	attempts, err := api.store.ListTimelineAttempts(r.Context(), identity.WorkspaceID, cardID, oldestSeq, beforeSeq)
	if err != nil {
		api.handleError(w, err)
		return
	}
	history := attemptsToResponse(attempts)
	if err := api.attachTurnOrigins(r, cardID, history, nil); err != nil {
		api.handleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cardTimelineResponse{
		AttemptHistory: history,
		Timeline:       timelineResp,
		HasMoreBefore:  hasMoreBefore,
		OldestSequence: oldestSeq,
	})
}

func (api *API) updateCard(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	var request struct {
		Title               *string `json:"title,omitempty"`
		Description         *string `json:"description,omitempty"`
		BuiltInAgentEnabled *bool   `json:"builtin_agent_enabled,omitempty"`
		// checkin_criteria 使用 RawMessage 区分「未提交」与显式 null（清除配置）。
		CheckinCriteria json.RawMessage `json:"checkin_criteria,omitempty"`
		CheckinDisabled *bool           `json:"checkin_disabled,omitempty"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	if request.Title == nil && request.Description == nil && request.BuiltInAgentEnabled == nil && request.CheckinCriteria == nil && request.CheckinDisabled == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "at least one field must be provided")
		return
	}
	var params store.UpdateCardParams
	if request.Title != nil {
		title := strings.TrimSpace(*request.Title)
		if title == "" {
			writeError(w, http.StatusBadRequest, "invalid_title", "card title is required")
			return
		}
		params.Title = &title
	}
	if request.Description != nil {
		desc := strings.TrimSpace(*request.Description)
		params.Description = &desc
	}
	params.BuiltInAgentEnabled = request.BuiltInAgentEnabled
	params.CheckinDisabled = request.CheckinDisabled
	if request.CheckinCriteria != nil {
		// 显式 null 与空串都表示清除已保存的判定条件。
		criteria := ""
		if string(request.CheckinCriteria) != "null" {
			var value string
			if err := json.Unmarshal(request.CheckinCriteria, &value); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_checkin_criteria", "check-in criteria must be a string or null")
				return
			}
			criteria = value
		}
		params.CheckinCriteria = &criteria
	}

	identity := identityFromRequest(r)
	card, err := api.store.UpdateCard(r.Context(), identity.WorkspaceID, cardID, params)
	if err != nil {
		api.handleError(w, err)
		return
	}
	if api.live != nil {
		api.live.Publish(card.ID, realtime.Event{Type: "card.updated"})
	}
	writeJSON(w, http.StatusOK, cardToResponse(card))
}

func (api *API) setCardBuiltInAgentEnabled(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	var request struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	if request.Enabled == nil {
		writeError(w, http.StatusBadRequest, "invalid_builtin_agent_enabled", "enabled is required.")
		return
	}
	identity := identityFromRequest(r)
	card, err := api.store.SetCardBuiltInAgentEnabled(
		r.Context(), identity.WorkspaceID, cardID, *request.Enabled,
	)
	if err != nil {
		api.handleError(w, err)
		return
	}
	if api.live != nil {
		api.live.Publish(card.ID, realtime.Event{Type: "card.updated"})
	}
	writeJSON(w, http.StatusOK, cardToResponse(card))
}

func (api *API) togglePinCard(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	var request struct {
		Pinned bool `json:"pinned"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	identity := identityFromRequest(r)
	card, err := api.store.SetCardPinned(r.Context(), identity.WorkspaceID, cardID, request.Pinned)
	if err != nil {
		api.handleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cardToResponse(card))
}

func (api *API) toggleCardNotifications(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	var request struct {
		Muted                *bool   `json:"muted"`
		TodoNotificationMode *string `json:"todo_notification_mode"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	if request.Muted == nil && request.TodoNotificationMode == nil {
		writeError(w, http.StatusBadRequest, "invalid_notification_preferences", "muted or todo_notification_mode is required")
		return
	}
	if request.TodoNotificationMode != nil {
		mode, err := store.NormalizeTodoNotificationMode(*request.TodoNotificationMode)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_notification_preferences", "unsupported todo_notification_mode")
			return
		}
		request.TodoNotificationMode = &mode
	}
	identity := identityFromRequest(r)
	card, err := api.store.SetCardNotificationPreferences(r.Context(), identity.WorkspaceID, cardID, request.Muted, request.TodoNotificationMode)
	if err != nil {
		api.handleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cardToResponse(card))
}

func (api *API) moveCard(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	var request struct {
		State string `json:"state"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	state := domain.TodoState(request.State)
	switch state {
	case domain.TodoStateTodo, domain.TodoStateWorking, domain.TodoStateReview, domain.TodoStateDone:
	default:
		writeError(w, http.StatusBadRequest, "invalid_state", "unknown todo state")
		return
	}
	identity := identityFromRequest(r)
	card, err := api.store.MoveTodoWithCard(
		r.Context(), identity.WorkspaceID, cardID, identity.SourceID, state,
	)
	if err != nil {
		api.handleError(w, err)
		return
	}
	if api.live != nil {
		api.live.Publish(card.ID, realtime.Event{Type: "card.updated"})
	}
	writeJSON(w, http.StatusOK, cardToResponse(card))
}

func (api *API) setDiscussionState(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	var request struct {
		State string `json:"state"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	if request.State != string(domain.DiscussionStateArchived) {
		writeError(w, http.StatusBadRequest, "invalid_state", "discussion can only be archived")
		return
	}
	identity := identityFromRequest(r)
	card, err := api.store.ArchiveDiscussionWithCard(
		r.Context(), identity.WorkspaceID, cardID, identity.SourceID,
	)
	if err != nil {
		api.handleError(w, err)
		return
	}
	if api.live != nil {
		api.live.Publish(card.ID, realtime.Event{Type: "card.updated"})
	}
	writeJSON(w, http.StatusOK, cardToResponse(card))
}

func (api *API) deleteCard(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	if err := api.store.DeleteCard(
		r.Context(), identity.WorkspaceID, cardID, identity.SourceID,
	); err != nil {
		api.handleError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (api *API) setOngoingState(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	var request struct {
		State string `json:"state"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	identity := identityFromRequest(r)
	card, err := api.store.SetOngoingStateWithCard(
		r.Context(), identity.WorkspaceID, cardID, identity.SourceID,
		domain.OngoingState(request.State), time.Now().UTC(),
	)
	if err != nil {
		api.handleError(w, err)
		return
	}
	if api.live != nil {
		api.live.Publish(card.ID, realtime.Event{Type: "card.updated"})
	}
	writeJSON(w, http.StatusOK, cardToResponse(card))
}

func (api *API) acknowledgeCheckin(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	var request struct {
		Content string `json:"content"`
	}
	if r.ContentLength > 0 {
		if !decodeJSON(w, r, &request) {
			return
		}
	}
	identity := identityFromRequest(r)
	if err := api.store.AcknowledgeCheckin(
		r.Context(), identity.WorkspaceID, cardID, identity.SourceID, request.Content,
	); err != nil {
		api.handleError(w, err)
		return
	}
	card, err := api.store.GetCard(r.Context(), identity.WorkspaceID, cardID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	health, err := api.store.Health(r.Context(), identity.WorkspaceID, cardID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	resp := cardToResponse(card)
	if card.Kind == string(domain.CardKindOngoing) {
		resp.Health = string(health)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (api *API) setCardModelRoute(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	var request struct {
		PreferredModelRouteID *string `json:"preferred_model_route_id"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	var routeID uuid.NullUUID
	if request.PreferredModelRouteID != nil && strings.TrimSpace(*request.PreferredModelRouteID) != "" {
		id, err := uuid.Parse(strings.TrimSpace(*request.PreferredModelRouteID))
		if err != nil || id == uuid.Nil {
			writeError(w, http.StatusBadRequest, "invalid_preferred_model_route_id", "invalid preferred_model_route_id")
			return
		}
		routeID = uuid.NullUUID{UUID: id, Valid: true}
	}
	identity := identityFromRequest(r)
	card, err := api.store.SetCardPreferredModelRoute(r.Context(), identity.WorkspaceID, cardID, routeID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	if api.live != nil {
		api.live.Publish(card.ID, realtime.Event{Type: "card.updated"})
	}
	writeJSON(w, http.StatusOK, cardToResponse(card))
}

type commentQuoteRequest struct {
	EventID string `json:"event_id"`
	Sender  string `json:"sender"`
	Text    string `json:"text"`
}

func parseCommentQuote(w http.ResponseWriter, raw *commentQuoteRequest) (*store.CommentQuote, bool) {
	if raw == nil {
		return nil, true
	}
	eventID, err := uuid.Parse(strings.TrimSpace(raw.EventID))
	if err != nil || eventID == uuid.Nil {
		writeError(w, http.StatusBadRequest, "invalid_quote", "quote event_id must be a valid UUID")
		return nil, false
	}
	text := strings.TrimSpace(raw.Text)
	if text == "" {
		writeError(w, http.StatusBadRequest, "invalid_quote", "quote text is required")
		return nil, false
	}
	return &store.CommentQuote{
		EventID: eventID,
		Sender:  strings.TrimSpace(raw.Sender),
		Text:    raw.Text,
	}, true
}

func (api *API) submitComment(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	var request struct {
		Content               string               `json:"content"`
		AttachmentIDs         []string             `json:"attachment_ids,omitempty"`
		Quote                 *commentQuoteRequest `json:"quote,omitempty"`
		DeviceTarget          *store.DeviceTarget  `json:"device_target,omitempty"`
		PreferredModelRouteID *string              `json:"preferred_model_route_id,omitempty"`
		ReasoningEffort       *string              `json:"reasoning_effort,omitempty"`
		DispatchMode          string               `json:"dispatch_mode"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	request.Content = strings.TrimSpace(request.Content)
	attachmentIDs, ok := parseAttachmentIDs(w, request.AttachmentIDs)
	if !ok {
		return
	}
	quote, ok := parseCommentQuote(w, request.Quote)
	if !ok {
		return
	}
	if request.Content == "" && len(attachmentIDs) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_content", "comment content or image attachment is required")
		return
	}
	if request.DispatchMode == "" {
		request.DispatchMode = string(domain.DispatchModeEnqueue)
	}
	if request.DispatchMode != string(domain.DispatchModeEnqueue) &&
		request.DispatchMode != string(domain.DispatchModeInterrupt) {
		writeError(w, http.StatusBadRequest, "invalid_dispatch_mode", "dispatch_mode must be enqueue or interrupt")
		return
	}
	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idempotencyKey == "" {
		writeError(w, http.StatusBadRequest, "idempotency_key_required", "Idempotency-Key header is required")
		return
	}

	var preferredRouteID *uuid.UUID
	if request.PreferredModelRouteID != nil && strings.TrimSpace(*request.PreferredModelRouteID) != "" {
		id, err := uuid.Parse(strings.TrimSpace(*request.PreferredModelRouteID))
		if err != nil || id == uuid.Nil {
			writeError(w, http.StatusBadRequest, "invalid_preferred_model_route_id", "invalid preferred_model_route_id")
			return
		}
		preferredRouteID = &id
	}
	reasoningEffort, ok := parseOptionalReasoningEffort(w, request.ReasoningEffort)
	if !ok {
		return
	}

	identity := identityFromRequest(r)
	// 随发言携带的档位来自「选完立刻发送」：先确认当前模型真的支持它，
	// 否则宁可当场拒绝，也不要让这一轮悄悄退回上一档。
	if reasoningEffort != nil && *reasoningEffort != "" &&
		!api.cardSupportsReasoningLevel(r.Context(), identity.WorkspaceID, cardID, *reasoningEffort) {
		writeError(w, http.StatusBadRequest, "unsupported_reasoning_effort",
			fmt.Sprintf("Model does not support reasoning effort %q.", *reasoningEffort))
		return
	}
	result, err := api.store.SubmitSessionComment(r.Context(), store.SubmitSessionCommentParams{
		WorkspaceID: identity.WorkspaceID, CardID: cardID,
		AuthorSourceID:        identity.SourceID,
		Content:               request.Content,
		AttachmentIDs:         attachmentIDs,
		Quote:                 quote,
		IdempotencyKey:        idempotencyKey,
		DeviceTarget:          request.DeviceTarget,
		PreferredModelRouteID: preferredRouteID,
		ReasoningEffort:       reasoningEffort,
		DispatchMode:          domain.DispatchMode(request.DispatchMode),
	})
	if err != nil {
		api.handleError(w, err)
		return
	}
	if !result.Reused && api.live != nil {
		api.live.Publish(cardID, realtime.Event{Type: "card.updated"})
	}
	writeJSON(w, http.StatusCreated, commentResultToResponse(result))
}

func (api *API) editComment(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	eventID, ok := parseUUIDParam(w, r, "eventID")
	if !ok {
		return
	}
	var request struct {
		Content string `json:"content"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	request.Content = strings.TrimSpace(request.Content)
	if request.Content == "" {
		writeError(w, http.StatusBadRequest, "invalid_content", "comment content is required")
		return
	}
	identity := identityFromRequest(r)
	result, err := api.store.EditSessionCommentAndRerun(r.Context(), store.EditSessionCommentParams{
		WorkspaceID:    identity.WorkspaceID,
		CardID:         cardID,
		EventID:        eventID,
		AuthorSourceID: identity.SourceID,
		Content:        request.Content,
	})
	if err != nil {
		api.handleError(w, err)
		return
	}
	if api.live != nil {
		api.live.Publish(cardID, realtime.Event{Type: "timeline.truncated"})
		api.live.Publish(cardID, realtime.Event{Type: "card.updated"})
	}
	writeJSON(w, http.StatusOK, commentResultToResponse(result))
}

// parseOptionalPreferredModelRouteID 解析可选的 preferred_model_route_id 字段。
// 传 nil 或空字符串返回 (nil, true)，表示不指定单次模型覆盖；非合法 UUID 返回 400。
func parseOptionalPreferredModelRouteID(w http.ResponseWriter, raw *string) (*uuid.UUID, bool) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, true
	}
	id, err := uuid.Parse(strings.TrimSpace(*raw))
	if err != nil || id == uuid.Nil {
		writeError(w, http.StatusBadRequest, "invalid_preferred_model_route_id", "invalid preferred_model_route_id")
		return nil, false
	}
	return &id, true
}

// parseOptionalReasoningEffort 解析可选的 reasoning_effort 字段。
// nil 表示没传（沿用该卡会话级覆盖）；空字符串表示显式清除覆盖、重新跟随路由默认；
// 其它值必须是标准档位，非法值直接拒绝，避免把手写的无效等级静默发出去。
func parseOptionalReasoningEffort(w http.ResponseWriter, raw *string) (*string, bool) {
	if raw == nil {
		return nil, true
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		empty := ""
		return &empty, true
	}
	level := modelclient.CanonicalReasoningLevel(trimmed)
	if level == "" {
		writeError(w, http.StatusBadRequest, "invalid_reasoning_effort",
			"reasoning_effort must be one of low, medium, high, xhigh, max")
		return nil, false
	}
	return &level, true
}

func (api *API) regenerateMessage(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	eventID, ok := parseUUIDParam(w, r, "eventID")
	if !ok {
		return
	}
	var request struct {
		PreferredModelRouteID *string `json:"preferred_model_route_id,omitempty"`
	}
	if !decodeOptionalJSON(w, r, &request) {
		return
	}
	preferredRouteID, ok := parseOptionalPreferredModelRouteID(w, request.PreferredModelRouteID)
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	result, err := api.store.RegenerateSessionMessage(r.Context(), store.RegenerateSessionMessageParams{
		WorkspaceID:           identity.WorkspaceID,
		CardID:                cardID,
		EventID:               eventID,
		AuthorSourceID:        identity.SourceID,
		PreferredModelRouteID: preferredRouteID,
	})
	if err != nil {
		api.handleError(w, err)
		return
	}
	if api.live != nil {
		api.live.Publish(cardID, realtime.Event{Type: "timeline.truncated"})
		api.live.Publish(cardID, realtime.Event{Type: "card.updated"})
	}
	writeJSON(w, http.StatusOK, commentResultToResponse(result))
}

func (api *API) replyAndContinue(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	var request struct {
		Content               string               `json:"content"`
		AttachmentIDs         []string             `json:"attachment_ids,omitempty"`
		Quote                 *commentQuoteRequest `json:"quote,omitempty"`
		DeviceTarget          *store.DeviceTarget  `json:"device_target,omitempty"`
		PreferredModelRouteID *string              `json:"preferred_model_route_id,omitempty"`
		ReasoningEffort       *string              `json:"reasoning_effort,omitempty"`
		AttemptID             string               `json:"attempt_id"`
		MessageID             string               `json:"message_id,omitempty"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	request.Content = strings.TrimSpace(request.Content)
	attachmentIDs, ok := parseAttachmentIDs(w, request.AttachmentIDs)
	if !ok {
		return
	}
	quote, ok := parseCommentQuote(w, request.Quote)
	if !ok {
		return
	}
	if request.Content == "" && len(attachmentIDs) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_content", "reply content or image attachment is required")
		return
	}
	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idempotencyKey == "" {
		writeError(w, http.StatusBadRequest, "idempotency_key_required", "Idempotency-Key header is required")
		return
	}

	attemptID, err := uuid.Parse(request.AttemptID)
	if err != nil || attemptID == uuid.Nil {
		writeError(w, http.StatusBadRequest, "invalid_attempt_id", "reply attempt_id is required")
		return
	}
	var messageID uuid.UUID
	if request.MessageID != "" {
		messageID, err = uuid.Parse(request.MessageID)
		if err != nil || messageID == uuid.Nil {
			writeError(w, http.StatusBadRequest, "invalid_message_id", "invalid choice message_id")
			return
		}
	}

	var preferredRouteID *uuid.UUID
	if request.PreferredModelRouteID != nil && strings.TrimSpace(*request.PreferredModelRouteID) != "" {
		id, err := uuid.Parse(strings.TrimSpace(*request.PreferredModelRouteID))
		if err != nil || id == uuid.Nil {
			writeError(w, http.StatusBadRequest, "invalid_preferred_model_route_id", "invalid preferred_model_route_id")
			return
		}
		preferredRouteID = &id
	}
	reasoningEffort, ok := parseOptionalReasoningEffort(w, request.ReasoningEffort)
	if !ok {
		return
	}

	identity := identityFromRequest(r)
	result, err := api.store.ReplySessionAndContinue(r.Context(), store.SubmitSessionCommentParams{
		WorkspaceID: identity.WorkspaceID, CardID: cardID,
		AuthorSourceID:        identity.SourceID,
		Content:               request.Content,
		AttachmentIDs:         attachmentIDs,
		Quote:                 quote,
		IdempotencyKey:        idempotencyKey,
		DeviceTarget:          request.DeviceTarget,
		PreferredModelRouteID: preferredRouteID,
		ReasoningEffort:       reasoningEffort,
		ReplyToAttemptID:      attemptID,
		ChoiceMessageID:       messageID,
	})
	if err != nil {
		api.handleError(w, err)
		return
	}
	if !result.Reused && api.live != nil {
		api.live.Publish(cardID, realtime.Event{Type: "card.updated"})
	}
	writeJSON(w, http.StatusCreated, commentResultToResponse(result))
}

func (api *API) editPendingTurn(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	turnID, ok := parseUUIDParam(w, r, "turnID")
	if !ok {
		return
	}
	var request struct {
		Content string `json:"content"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	request.Content = strings.TrimSpace(request.Content)
	if request.Content == "" {
		writeError(w, http.StatusBadRequest, "invalid_content", "content is required")
		return
	}
	identity := identityFromRequest(r)
	if err := api.store.EditPendingTurn(r.Context(), identity.WorkspaceID, cardID, turnID, identity.SourceID, request.Content); err != nil {
		api.handleError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (api *API) steerPendingTurn(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	turnID, ok := parseUUIDParam(w, r, "turnID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	if err := api.store.SteerPendingTurn(r.Context(), identity.WorkspaceID, cardID, turnID, identity.SourceID, time.Now().UTC()); err != nil {
		api.handleError(w, err)
		return
	}
	if api.live != nil {
		api.live.Publish(cardID, realtime.Event{Type: "card.updated"})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (api *API) cancelPendingTurn(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	turnID, ok := parseUUIDParam(w, r, "turnID")
	if !ok {
		return
	}
	var request struct {
		Reason string `json:"reason"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	identity := identityFromRequest(r)
	if err := api.store.CancelPendingTurn(
		r.Context(), identity.WorkspaceID, cardID, turnID, identity.SourceID, request.Reason,
	); err != nil {
		api.handleError(w, err)
		return
	}
	if api.live != nil {
		api.live.Publish(cardID, realtime.Event{Type: "card.updated"})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (api *API) cancelAttempt(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	attemptID, ok := parseUUIDParam(w, r, "attemptID")
	if !ok {
		return
	}
	var request struct {
		Reason string `json:"reason"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	identity := identityFromRequest(r)
	if err := api.store.CancelAttempt(
		r.Context(), identity.WorkspaceID, cardID, attemptID, identity.SourceID, request.Reason, time.Now().UTC(),
	); err != nil {
		api.handleError(w, err)
		return
	}
	if api.live != nil {
		api.live.Publish(cardID, realtime.Event{Type: "card.updated"})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (api *API) retryAttempt(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	attemptID, ok := parseUUIDParam(w, r, "attemptID")
	if !ok {
		return
	}
	var request struct {
		PreferredModelRouteID *string `json:"preferred_model_route_id,omitempty"`
	}
	if !decodeOptionalJSON(w, r, &request) {
		return
	}
	preferredRouteID, ok := parseOptionalPreferredModelRouteID(w, request.PreferredModelRouteID)
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	settings, err := api.store.GetAgentSettings(r.Context(), identity.WorkspaceID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	if api.disableBuiltInAgent || !settings.BuiltinAgentEnabled {
		writeError(w, http.StatusConflict, "builtin_agent_disabled", "Built-in Cycle Agent is disabled.")
		return
	}
	result, err := api.store.RetryAttemptWithModelRoute(
		r.Context(), identity.WorkspaceID, cardID, attemptID, settings.SourceID, domain.AttemptReasonRetry,
		preferredRouteID,
	)
	if err != nil {
		api.handleError(w, err)
		return
	}
	if !result.Reused && api.live != nil {
		api.live.Publish(cardID, realtime.Event{Type: "card.updated"})
	}
	writeJSON(w, http.StatusCreated, retryResultResponse{
		AttemptID: result.Attempt.ID.String(),
		Reused:    result.Reused,
	})
}

type scheduleRequest struct {
	Enabled         *bool  `json:"enabled,omitempty"`
	Frequency       string `json:"frequency"`
	DayOfWeek       *int   `json:"day_of_week,omitempty"`
	DayOfMonth      *int   `json:"day_of_month,omitempty"`
	Hour            int    `json:"hour"`
	Minute          int    `json:"minute"`
	IntervalMinutes *int   `json:"interval_minutes,omitempty"`
	Timezone        string `json:"timezone"`
}

func (api *API) listSchedules(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	schedules, err := api.store.ListSchedules(r.Context(), identity.WorkspaceID, cardID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, schedulesToResponse(schedules))
}

func (api *API) createSchedule(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	var request scheduleRequest
	if !decodeJSON(w, r, &request) {
		return
	}
	rule, ok := scheduleRuleFromRequest(w, request)
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	schedule, err := api.store.CreateSchedule(
		r.Context(), identity.WorkspaceID, cardID, rule, time.Now().UTC(),
	)
	if err != nil {
		api.handleError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, scheduleFromStore(schedule))
}

func (api *API) updateSchedule(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	scheduleID, ok := parseUUIDParam(w, r, "scheduleID")
	if !ok {
		return
	}
	var request scheduleRequest
	if !decodeJSON(w, r, &request) {
		return
	}
	rule, ok := scheduleRuleFromRequest(w, request)
	if !ok {
		return
	}
	enabled := true
	if request.Enabled != nil {
		enabled = *request.Enabled
	}
	identity := identityFromRequest(r)
	schedule, err := api.store.UpdateSchedule(r.Context(), store.UpdateScheduleParams{
		WorkspaceID: identity.WorkspaceID, CardID: cardID, ScheduleID: scheduleID,
		Rule: rule, Enabled: enabled, After: time.Now().UTC(),
	})
	if err != nil {
		api.handleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, scheduleFromStore(schedule))
}

func (api *API) deleteSchedule(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	scheduleID, ok := parseUUIDParam(w, r, "scheduleID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	if err := api.store.DeleteSchedule(r.Context(), identity.WorkspaceID, cardID, scheduleID); err != nil {
		api.handleError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func scheduleRuleFromRequest(w http.ResponseWriter, request scheduleRequest) (domain.ScheduleRule, bool) {
	rule := domain.ScheduleRule{
		Frequency:       domain.ScheduleFrequency(request.Frequency),
		Hour:            request.Hour,
		Minute:          request.Minute,
		IntervalMinutes: request.IntervalMinutes,
		Timezone:        strings.TrimSpace(request.Timezone),
	}
	if request.DayOfWeek != nil {
		if *request.DayOfWeek < 0 || *request.DayOfWeek > 6 {
			writeError(w, http.StatusBadRequest, "invalid_schedule", "day_of_week must be 0..6")
			return domain.ScheduleRule{}, false
		}
		weekday := time.Weekday(*request.DayOfWeek)
		rule.DayOfWeek = &weekday
	}
	rule.DayOfMonth = request.DayOfMonth
	if err := rule.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_schedule", err.Error())
		return domain.ScheduleRule{}, false
	}
	return rule, true
}

func parseUUIDParam(w http.ResponseWriter, r *http.Request, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, name))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "invalid "+name)
		return uuid.Nil, false
	}
	return id, true
}

func projectToResponse(project db.Project) projectResponse {
	resp := projectResponse{
		ID:              project.ID.String(),
		Name:            project.Name,
		Description:     project.Description,
		PrimaryPushMode: project.PrimaryPushMode,
		CreatedAt:       project.CreatedAt.Time,
		UpdatedAt:       project.UpdatedAt.Time,
	}
	if project.PrimaryPushChannelID.Valid {
		resp.PrimaryPushChannelID = project.PrimaryPushChannelID.UUID.String()
	}
	return resp
}

func applyCardReadState(response *cardResponse, state store.CardReadState) {
	latest := state.LatestMessageSequence
	lastRead := state.LastReadMessageSequence
	markedUnread := state.MarkedUnread
	unread := state.Unread
	response.LatestMessageSequence = &latest
	response.LastReadMessageSequence = &lastRead
	response.MarkedUnread = &markedUnread
	response.Unread = &unread
	if state.UnreadHumanReplyEventID != "" {
		eventID := state.UnreadHumanReplyEventID
		response.UnreadHumanReplyEventID = &eventID
	} else {
		response.UnreadHumanReplyEventID = nil
	}
	if state.UnreadHumanReplySequence > 0 {
		sequence := state.UnreadHumanReplySequence
		response.UnreadHumanReplySequence = &sequence
	} else {
		response.UnreadHumanReplySequence = nil
	}
}

// applyMutedFocusSignals 填充免打扰卡进入焦点所需的客观信号：当前 Attempt 所属 Turn 的来源，
// 以及当前人工阅读游标之后、来自人工 Turn 的最新未读 Agent 回复。规则判断仍由前端统一负责。
func applyMutedFocusSignals(
	response *cardResponse,
	turnSource string,
	unreadHumanReplyEventID string,
	unreadHumanReplySequence int64,
) {
	if turnSource != "" {
		response.CurrentAttemptTurnSource = turnSource
	}
	if unreadHumanReplyEventID != "" {
		eventID := unreadHumanReplyEventID
		response.UnreadHumanReplyEventID = &eventID
	}
	if unreadHumanReplySequence > 0 {
		sequence := unreadHumanReplySequence
		response.UnreadHumanReplySequence = &sequence
	}
}

func todoNotificationModeOrDefault(mode string) string {
	if mode == "" {
		return store.TodoNotificationModeDefault
	}
	return mode
}

func cardToResponse(card db.Card) cardResponse {
	response := cardResponse{
		ID: card.ID.String(), ProjectID: card.ProjectID.String(), Kind: card.Kind,
		Title: card.Title, Description: card.Description,
		NotificationsMuted:       card.NotificationsMuted,
		TodoNotificationMode:     todoNotificationModeOrDefault(card.TodoNotificationMode),
		BuiltinAgentEnabled:      card.BuiltinAgentEnabled,
		CheckinDisabled:          card.CheckinDisabled,
		PreferredReasoningEffort: card.PreferredReasoningEffort,
		CreatedAt:                card.CreatedAt.Time, UpdatedAt: card.UpdatedAt.Time,
	}
	if card.CheckinCriteria.Valid && card.CheckinCriteria.String != "" {
		criteria := card.CheckinCriteria.String
		response.CheckinCriteria = &criteria
	}
	if card.DiscussionState.Valid {
		response.DiscussionState = card.DiscussionState.String
	}
	if card.TodoState.Valid {
		response.TodoState = card.TodoState.String
	}
	if card.OngoingState.Valid {
		response.OngoingState = card.OngoingState.String
	}
	if card.SourceDiscussionID.Valid {
		response.SourceDiscussionID = card.SourceDiscussionID.UUID.String()
	}
	if card.PinnedAt.Valid {
		pinnedAt := card.PinnedAt.Time.UTC()
		response.PinnedAt = &pinnedAt
	}
	if card.PreferredModelRouteID.Valid && card.PreferredModelRouteID.UUID != uuid.Nil {
		routeID := card.PreferredModelRouteID.UUID.String()
		response.PreferredModelRouteID = &routeID
	}
	return response
}

func applyCurrentAttemptSummary(
	response *cardResponse,
	status sqldb.Text,
	startedAt sqldb.Timestamptz,
	runnerName sqldb.Text,
	runnerKind sqldb.Text,
) {
	if status.Valid {
		response.CurrentAttemptStatus = status.String
	}
	if startedAt.Valid {
		t := startedAt.Time.UTC()
		response.CurrentAttemptStartedAt = &t
	}
	if runnerName.Valid {
		response.CurrentAttemptRunnerName = runnerName.String
	}
	if runnerKind.Valid {
		response.CurrentAttemptRunnerKind = runnerKind.String
	}
}

func cardSummaryToResponse(card db.ListProjectCardSummariesRow) cardResponse {
	latestMessageSequence := card.LatestMessageSequence
	lastReadMessageSequence := card.LastReadMessageSequence
	markedUnread := card.MarkedUnread
	unread := card.Unread
	pendingToolApprovalCount := card.PendingToolApprovalCount
	attachmentCount := card.AttachmentCount
	response := cardResponse{
		ID: card.ID.String(), ProjectID: card.ProjectID.String(), Kind: card.Kind,
		Title: card.Title, Description: card.Description,
		NotificationsMuted:   card.NotificationsMuted,
		TodoNotificationMode: todoNotificationModeOrDefault(card.TodoNotificationMode),
		BuiltinAgentEnabled:  card.BuiltinAgentEnabled,
		CheckinDisabled:      card.CheckinDisabled,
		Health:               card.Health, CreatedAt: card.CreatedAt.Time, UpdatedAt: card.UpdatedAt.Time,
		LatestMessageSequence:    &latestMessageSequence,
		LastReadMessageSequence:  &lastReadMessageSequence,
		MarkedUnread:             &markedUnread,
		Unread:                   &unread,
		PendingToolApprovalCount: &pendingToolApprovalCount,
		AttachmentCount:          &attachmentCount,
	}
	if card.DiscussionState.Valid {
		response.DiscussionState = card.DiscussionState.String
	}
	if card.TodoState.Valid {
		response.TodoState = card.TodoState.String
	}
	if card.OngoingState.Valid {
		response.OngoingState = card.OngoingState.String
	}
	if card.SourceDiscussionID.Valid {
		response.SourceDiscussionID = card.SourceDiscussionID.UUID.String()
	}
	applyCurrentAttemptSummary(
		&response,
		card.CurrentAttemptStatus,
		card.CurrentAttemptStartedAt,
		card.CurrentAttemptRunnerName,
		card.CurrentAttemptRunnerKind,
	)
	applyMutedFocusSignals(
		&response,
		card.CurrentAttemptTurnSource,
		card.UnreadHumanReplyEventID,
		card.UnreadHumanReplySequence,
	)
	if card.LatestAttemptStatus != "" {
		response.LatestAttemptStatus = card.LatestAttemptStatus
	}
	if card.PinnedAt.Valid {
		pinnedAt := card.PinnedAt.Time.UTC()
		response.PinnedAt = &pinnedAt
	}
	if card.PreferredModelRouteID.Valid && card.PreferredModelRouteID.UUID != uuid.Nil {
		routeID := card.PreferredModelRouteID.UUID.String()
		response.PreferredModelRouteID = &routeID
	}
	return response
}

func activeCardSummaryToResponse(card db.ListProjectActiveCardSummariesRow) cardResponse {
	latestMessageSequence := card.LatestMessageSequence
	lastReadMessageSequence := card.LastReadMessageSequence
	markedUnread := card.MarkedUnread
	unread := card.Unread
	pendingToolApprovalCount := card.PendingToolApprovalCount
	attachmentCount := card.AttachmentCount
	response := cardResponse{
		ID: card.ID.String(), ProjectID: card.ProjectID.String(), Kind: card.Kind,
		Title: card.Title, Description: card.Description,
		NotificationsMuted:  card.NotificationsMuted,
		BuiltinAgentEnabled: card.BuiltinAgentEnabled,
		CheckinDisabled:     card.CheckinDisabled,
		Health:              card.Health, CreatedAt: card.CreatedAt.Time, UpdatedAt: card.UpdatedAt.Time,
		LatestMessageSequence:    &latestMessageSequence,
		LastReadMessageSequence:  &lastReadMessageSequence,
		MarkedUnread:             &markedUnread,
		Unread:                   &unread,
		PendingToolApprovalCount: &pendingToolApprovalCount,
		AttachmentCount:          &attachmentCount,
	}
	if card.DiscussionState.Valid {
		response.DiscussionState = card.DiscussionState.String
	}
	if card.TodoState.Valid {
		response.TodoState = card.TodoState.String
	}
	if card.OngoingState.Valid {
		response.OngoingState = card.OngoingState.String
	}
	if card.SourceDiscussionID.Valid {
		response.SourceDiscussionID = card.SourceDiscussionID.UUID.String()
	}
	applyCurrentAttemptSummary(
		&response,
		card.CurrentAttemptStatus,
		card.CurrentAttemptStartedAt,
		card.CurrentAttemptRunnerName,
		card.CurrentAttemptRunnerKind,
	)
	applyMutedFocusSignals(
		&response,
		card.CurrentAttemptTurnSource,
		card.UnreadHumanReplyEventID,
		card.UnreadHumanReplySequence,
	)
	if card.LatestAttemptStatus != "" {
		response.LatestAttemptStatus = card.LatestAttemptStatus
	}
	if card.PinnedAt.Valid {
		pinnedAt := card.PinnedAt.Time.UTC()
		response.PinnedAt = &pinnedAt
	}
	if card.PreferredModelRouteID.Valid && card.PreferredModelRouteID.UUID != uuid.Nil {
		routeID := card.PreferredModelRouteID.UUID.String()
		response.PreferredModelRouteID = &routeID
	}
	return response
}

func doneCardSummaryToResponse(card db.ListProjectDoneCardsPagedRow) cardResponse {
	latestMessageSequence := card.LatestMessageSequence
	lastReadMessageSequence := card.LastReadMessageSequence
	markedUnread := card.MarkedUnread
	unread := card.Unread
	pendingToolApprovalCount := card.PendingToolApprovalCount
	attachmentCount := card.AttachmentCount
	response := cardResponse{
		ID: card.ID.String(), ProjectID: card.ProjectID.String(), Kind: card.Kind,
		Title: card.Title, Description: card.Description,
		NotificationsMuted:  card.NotificationsMuted,
		BuiltinAgentEnabled: card.BuiltinAgentEnabled,
		CheckinDisabled:     card.CheckinDisabled,
		Health:              card.Health, CreatedAt: card.CreatedAt.Time, UpdatedAt: card.UpdatedAt.Time,
		LatestMessageSequence:    &latestMessageSequence,
		LastReadMessageSequence:  &lastReadMessageSequence,
		MarkedUnread:             &markedUnread,
		Unread:                   &unread,
		PendingToolApprovalCount: &pendingToolApprovalCount,
		AttachmentCount:          &attachmentCount,
	}
	if card.DiscussionState.Valid {
		response.DiscussionState = card.DiscussionState.String
	}
	if card.TodoState.Valid {
		response.TodoState = card.TodoState.String
	}
	if card.OngoingState.Valid {
		response.OngoingState = card.OngoingState.String
	}
	if card.SourceDiscussionID.Valid {
		response.SourceDiscussionID = card.SourceDiscussionID.UUID.String()
	}
	applyCurrentAttemptSummary(
		&response,
		card.CurrentAttemptStatus,
		card.CurrentAttemptStartedAt,
		card.CurrentAttemptRunnerName,
		card.CurrentAttemptRunnerKind,
	)
	applyMutedFocusSignals(
		&response,
		card.CurrentAttemptTurnSource,
		card.UnreadHumanReplyEventID,
		card.UnreadHumanReplySequence,
	)
	if card.LatestAttemptStatus != "" {
		response.LatestAttemptStatus = card.LatestAttemptStatus
	}
	if card.PinnedAt.Valid {
		pinnedAt := card.PinnedAt.Time.UTC()
		response.PinnedAt = &pinnedAt
	}
	if card.PreferredModelRouteID.Valid && card.PreferredModelRouteID.UUID != uuid.Nil {
		routeID := card.PreferredModelRouteID.UUID.String()
		response.PreferredModelRouteID = &routeID
	}
	return response
}

// 触发原文与追踪使用相同的 owner 权限，不能从历史分页或实时执行旁路读取。
func (api *API) attachTurnOrigins(r *http.Request, cardID uuid.UUID, history []attemptResponse, current *attemptResponse) error {
	identity := identityFromRequest(r)
	if identity.Role != "owner" {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(history)+1)
	for _, a := range history {
		ids = append(ids, uuid.MustParse(a.TurnID))
	}
	if current != nil {
		ids = append(ids, uuid.MustParse(current.TurnID))
	}
	origins, err := api.store.TurnOrigins(r.Context(), identity.WorkspaceID, cardID, ids)
	if err != nil {
		return err
	}
	for i := range history {
		history[i].Origin = origins[ids[i]]
	}
	if current != nil {
		current.Origin = origins[ids[len(history)]]
	}
	return nil
}

func attemptToResponse(item store.SessionAttemptView) attemptResponse {
	response := attemptResponse{
		DeviceNodeID: item.DeviceNodeID, DeviceName: item.DeviceName,
		Model:           item.Model,
		ID:              item.ID.String(),
		TurnID:          item.TurnID.String(),
		AttemptNumber:   item.AttemptNumber,
		Reason:          string(item.Reason),
		Status:          string(item.Status),
		CurrentStage:    item.CurrentStage,
		ProgressSummary: item.ProgressSummary,
		ErrorSummary:    item.ErrorSummary,
		CanRetry:        item.CanRetry,
		CreatedAt:       item.CreatedAt,
		StartedAt:       item.StartedAt,
		FinishedAt:      item.FinishedAt,
	}
	if item.SourceEventID.Valid {
		response.SourceEventID = item.SourceEventID.UUID.String()
	}
	if item.RetryOfAttemptID.Valid {
		response.RetryOfAttemptID = item.RetryOfAttemptID.UUID.String()
	}
	return response
}

func attemptsToResponse(items []store.SessionAttemptView) []attemptResponse {
	response := make([]attemptResponse, 0, len(items))
	for _, item := range items {
		response = append(response, attemptToResponse(item))
	}
	return response
}

func timelineToResponse(rows []db.ListCardTimelineRow) []eventResponse {
	response := make([]eventResponse, 0, len(rows))
	for _, row := range rows {
		item := eventResponse{
			ID: row.ID.String(), Sequence: row.Sequence, Type: row.EventType,
			Content: row.Content, ActorName: row.ActorName, ActorKind: row.ActorKind,
			CreatedAt: row.CreatedAt.Time,
		}
		if row.CheckinStatus.Valid {
			item.CheckinStatus = row.CheckinStatus.String
		}
		if (row.EventType == "message" || row.EventType == "comment") && len(row.Message) > 0 {
			item.Message = json.RawMessage(row.Message)
		}
		if row.AttemptID.Valid {
			item.AttemptID = row.AttemptID.UUID.String()
		}
		if row.SourceCardID.Valid {
			item.SourceCardID = row.SourceCardID.UUID.String()
		}
		if row.SourceCardTitle != "" {
			item.SourceCardTitle = row.SourceCardTitle
		}
		if row.ToolApprovalID.Valid {
			item.ToolApprovalID = row.ToolApprovalID.UUID.String()
		}
		response = append(response, item)
	}
	return response
}

func timelineBeforeToResponse(rows []db.ListCardTimelineBeforeRow) []eventResponse {
	response := make([]eventResponse, 0, len(rows))
	for _, row := range rows {
		item := eventResponse{
			ID: row.ID.String(), Sequence: row.Sequence, Type: row.EventType,
			Content: row.Content, ActorName: row.ActorName, ActorKind: row.ActorKind,
			CreatedAt: row.CreatedAt.Time,
		}
		if row.CheckinStatus.Valid {
			item.CheckinStatus = row.CheckinStatus.String
		}
		if (row.EventType == "message" || row.EventType == "comment") && len(row.Message) > 0 {
			item.Message = json.RawMessage(row.Message)
		}
		if row.AttemptID.Valid {
			item.AttemptID = row.AttemptID.UUID.String()
		}
		if row.SourceCardID.Valid {
			item.SourceCardID = row.SourceCardID.UUID.String()
		}
		if row.SourceCardTitle != "" {
			item.SourceCardTitle = row.SourceCardTitle
		}
		if row.ToolApprovalID.Valid {
			item.ToolApprovalID = row.ToolApprovalID.UUID.String()
		}
		response = append(response, item)
	}
	return response
}

func pendingTurnsToResponse(items []store.PendingTurnView) []pendingTurnResponse {
	response := make([]pendingTurnResponse, 0, len(items))
	for _, item := range items {
		entry := pendingTurnResponse{
			DeviceNodeID: item.DeviceNodeID, DeviceName: item.DeviceName,
			ID:           item.ID.String(),
			Sequence:     item.Sequence,
			Source:       string(item.Source),
			DispatchMode: string(item.DispatchMode),
			Content:      item.Content,
			CreatedAt:    item.CreatedAt,
		}
		if item.SourceEventID.Valid {
			entry.SourceEventID = item.SourceEventID.UUID.String()
		}
		response = append(response, entry)
	}
	return response
}

func schedulesToResponse(items []db.CardSchedule) []scheduleResponse {
	response := make([]scheduleResponse, 0, len(items))
	for _, item := range items {
		response = append(response, scheduleFromDB(item))
	}
	return response
}

func scheduleFromDB(item db.CardSchedule) scheduleResponse {
	hour, minute := scheduleHourMinute(item.TimeOfDay.Microseconds)
	response := scheduleResponse{
		ID: item.ID.String(), Enabled: item.Enabled, Frequency: item.Frequency,
		Hour: hour, Minute: minute,
		Timezone: item.Timezone, NextTriggerAt: item.NextTriggerAt.Time,
	}
	if item.DayOfWeek.Valid {
		value := int(item.DayOfWeek.Int16)
		response.DayOfWeek = &value
	}
	if item.DayOfMonth.Valid {
		value := int(item.DayOfMonth.Int16)
		response.DayOfMonth = &value
	}
	if item.IntervalMinutes.Valid {
		value := int(item.IntervalMinutes.Int32)
		response.IntervalMinutes = &value
	}
	if item.LastTriggeredAt.Valid {
		value := item.LastTriggeredAt.Time
		response.LastTriggeredAt = &value
	}
	return response
}

func scheduleHourMinute(micros int64) (int, int) {
	hour := int(micros / int64(time.Hour/time.Microsecond))
	minute := int((micros % int64(time.Hour/time.Microsecond)) / int64(time.Minute/time.Microsecond))
	return hour, minute
}

func scheduleFromStore(item store.CardSchedule) scheduleResponse {
	response := scheduleResponse{
		ID: item.ID.String(), Enabled: item.Enabled, Frequency: string(item.Rule.Frequency),
		Hour: item.Rule.Hour, Minute: item.Rule.Minute,
		IntervalMinutes: item.Rule.IntervalMinutes, Timezone: item.Rule.Timezone,
		NextTriggerAt: item.NextTriggerAt, LastTriggeredAt: item.LastTriggered,
	}
	if item.Rule.DayOfWeek != nil {
		value := int(*item.Rule.DayOfWeek)
		response.DayOfWeek = &value
	}
	response.DayOfMonth = item.Rule.DayOfMonth
	return response
}

func commentResultToResponse(result store.SubmitSessionCommentResult) commentResultResponse {
	return commentResultResponse{
		EventID: result.EventID.String(),
		TurnID:  result.TurnID.String(),
		Reused:  result.Reused,
	}
}
