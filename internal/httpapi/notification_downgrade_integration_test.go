package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/channels"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
)

// startTodoReview 在当前无活跃监督讨论的 Todo 上模拟一次「进入待验收并发出最终答复」的完整 Attempt。
func startTodoReview(t *testing.T, env *supervisorPushTestEnv, cardID uuid.UUID, key string) {
	t.Helper()
	if _, err := env.store.CreateHumanTurn(env.ctx, env.workspaceID, cardID, env.sourceID, "开始 "+key, "turn-"+key, domain.DispatchModeEnqueue); err != nil {
		t.Fatalf("create human turn %s: %v", key, err)
	}
	claim := env.claimForCard(t, cardID, time.Now().UTC())
	if _, err := env.store.ConfirmCard(env.ctx, store.ConfirmCardParams{
		WorkspaceID: env.workspaceID, CardID: cardID, SourceID: env.runnerID,
		Content: "完成 " + key, IdempotencyKey: "confirm-" + key,
	}); err != nil {
		t.Fatalf("confirm card %s: %v", key, err)
	}
	if _, _, err := env.store.PublishReply(env.ctx, store.PublishReplyParams{
		WorkspaceID: env.workspaceID, CardID: cardID, AttemptID: claim.Attempt.ID,
		RunnerSourceID: env.runnerID,
		Message:        store.ReplyMessage{Type: "text", Content: "已完成 " + key, EndTurn: true},
		IdempotencyKey: "reply-" + key, FinishOnEnd: true,
	}); err != nil {
		t.Fatalf("publish review reply %s: %v", key, err)
	}
}

func newWorkingTodo(t *testing.T, env *supervisorPushTestEnv, title string) uuid.UUID {
	t.Helper()
	todo, err := env.store.CreateTodoCard(env.ctx, env.workspaceID, env.projectID, env.sourceID, title, "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatalf("create todo %s: %v", title, err)
	}
	if err := env.store.MoveTodo(env.ctx, env.workspaceID, todo.ID, env.runnerID, domain.TodoStateWorking); err != nil {
		t.Fatalf("move todo %s to working: %v", title, err)
	}
	return todo.ID
}

func TestNotificationPreferencesAPI_DefaultsAndCardOverride(t *testing.T) {
	handler, _, dataStore := newHTTPIntegration(t)
	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]any{"password": httpIntegrationPassword}, nil, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("login: %d %s", login.Code, login.Body.String())
	}
	cookie := login.Result().Cookies()[0]
	var person identityResponse
	decodeRecorder(t, login, &person)
	workspaceID := uuid.MustParse(person.Workspace.ID)
	sourceID := uuid.MustParse(person.Source.ID)

	ctx := context.Background()
	project, err := dataStore.CreateProject(ctx, workspaceID, "Notify Pref API Project", "")
	if err != nil {
		t.Fatal(err)
	}
	todo, err := dataStore.CreateTodoCard(ctx, workspaceID, project.ID, sourceID, "偏好 API Todo", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 默认关闭。
	rec := doJSON(t, handler, http.MethodGet, "/api/v1/notifications/preferences", nil, cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get preferences: %d %s", rec.Code, rec.Body.String())
	}
	var prefs notificationPreferencesResponse
	decodeRecorder(t, rec, &prefs)
	if prefs.TodoCompletionNotificationsEnabled {
		t.Fatalf("default todo_completion_notifications_enabled = true, want false")
	}

	// 2. 打开 Workspace 默认；缺字段请求被拒绝。
	rec = doJSON(t, handler, http.MethodPut, "/api/v1/notifications/preferences", map[string]any{
		"todo_completion_notifications_enabled": true,
	}, cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable preferences: %d %s", rec.Code, rec.Body.String())
	}
	decodeRecorder(t, rec, &prefs)
	if !prefs.TodoCompletionNotificationsEnabled {
		t.Fatalf("enable preference not persisted")
	}
	if rec = doJSON(t, handler, http.MethodPut, "/api/v1/notifications/preferences", map[string]any{}, cookie, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing preference field status = %d, want 400", rec.Code)
	}

	// 3. 卡片详情返回默认 mode=default，静音默认仍为 false。
	rec = doJSON(t, handler, http.MethodGet, "/api/v1/cards/"+todo.ID.String(), nil, cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get card: %d %s", rec.Code, rec.Body.String())
	}
	var detail cardDetailResponse
	decodeRecorder(t, rec, &detail)
	if detail.Card.TodoNotificationMode != store.TodoNotificationModeDefault || detail.Card.NotificationsMuted {
		t.Fatalf("card defaults: mode=%q muted=%v", detail.Card.TodoNotificationMode, detail.Card.NotificationsMuted)
	}

	// 4. 卡片级手动开启与静音互不覆盖；非法 mode 返回 400。
	rec = doJSON(t, handler, http.MethodPost, "/api/v1/cards/"+todo.ID.String()+"/notifications", map[string]any{"todo_notification_mode": "on"}, cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("set card mode on: %d %s", rec.Code, rec.Body.String())
	}
	var cardResp cardResponse
	decodeRecorder(t, rec, &cardResp)
	if cardResp.TodoNotificationMode != store.TodoNotificationModeOn || cardResp.NotificationsMuted {
		t.Fatalf("card mode on response: %+v", cardResp)
	}
	rec = doJSON(t, handler, http.MethodPost, "/api/v1/cards/"+todo.ID.String()+"/notifications", map[string]any{"muted": true}, cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("mute card: %d %s", rec.Code, rec.Body.String())
	}
	decodeRecorder(t, rec, &cardResp)
	if !cardResp.NotificationsMuted || cardResp.TodoNotificationMode != store.TodoNotificationModeOn {
		t.Fatalf("mute-only request lost todo mode: %+v", cardResp)
	}
	if rec = doJSON(t, handler, http.MethodPost, "/api/v1/cards/"+todo.ID.String()+"/notifications", map[string]any{"todo_notification_mode": "sometimes"}, cookie, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid todo mode status = %d, want 400", rec.Code)
	}
	if rec = doJSON(t, handler, http.MethodPost, "/api/v1/cards/"+todo.ID.String()+"/notifications", map[string]any{}, cookie, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty notification toggle status = %d, want 400", rec.Code)
	}
}

func TestTodoCompletionNotification_DefaultOffThenManualEnable(t *testing.T) {
	env := newSupervisorPushTestEnv(t)
	todoDefaultOff := newWorkingTodo(t, env, "默认关闭待办")
	env.baseline(t)

	startTodoReview(t, env, todoDefaultOff, "default-off")
	u := env.findUpdate(t, todoDefaultOff)
	if !u.TodoCompletionNotification || u.TodoCompletionNotificationsEnabled || u.NotificationSuppressed {
		t.Fatalf("review update classification = %+v, want completion notification disabled & unsuppressed", u)
	}
	if sent := env.deliverAndDecode(t); len(sent) != 0 {
		t.Fatalf("todo completion with default off must not push, got %+v", sent)
	}
	// 状态、事件与时间线照常保留。
	card, err := env.store.GetCard(env.ctx, env.workspaceID, todoDefaultOff)
	if err != nil {
		t.Fatal(err)
	}
	if card.TodoState.String != string(domain.TodoStateReview) || card.TodoNotificationMode != store.TodoNotificationModeDefault {
		t.Fatalf("review state must be preserved: state=%q mode=%q", card.TodoState.String, card.TodoNotificationMode)
	}
	events, err := env.store.ListCardEvents(env.ctx, env.workspaceID, todoDefaultOff)
	if err != nil {
		t.Fatal(err)
	}
	sawReviewState, sawFinalMessage := false, false
	for _, ev := range events {
		if ev.EventType == string(domain.EventTypeStatusChange) {
			sawReviewState = true
		}
		if ev.EventType == "message" && ev.Content == "已完成 default-off" {
			sawFinalMessage = true
		}
	}
	if !sawReviewState || !sawFinalMessage {
		t.Fatalf("events must be retained: reviewState=%v message=%v", sawReviewState, sawFinalMessage)
	}

	// 开启默认开关不会补推此前已静默的旧触发。
	if _, err := env.store.SetTodoCompletionNotificationsEnabled(env.ctx, env.workspaceID, true); err != nil {
		t.Fatal(err)
	}
	if sent := env.deliverAndDecode(t); len(sent) != 0 {
		t.Fatalf("enabling preference must not replay old review notification, got %+v", sent)
	}

	// 开启后新的待办进入待验收：恰好一条推送，且重复投递不重复发。
	todoOptIn := newWorkingTodo(t, env, "开启后的待办")
	startTodoReview(t, env, todoOptIn, "opt-in")
	u = env.findUpdate(t, todoOptIn)
	if !u.TodoCompletionNotification || !u.TodoCompletionNotificationsEnabled || u.NotificationUrgent {
		t.Fatalf("opt-in review update = %+v", u)
	}
	sent := env.deliverAndDecode(t)
	if len(sent) != 1 || sent[0].CardID != todoOptIn.String() || sent[0].Body != "已完成 opt-in" {
		t.Fatalf("expected exactly one opt-in review push, got %+v", sent)
	}
	if sent := env.deliverAndDecode(t); len(sent) != 0 {
		t.Fatalf("review push must not repeat on next tick, got %+v", sent)
	}

	// 关闭 Workspace 默认后，卡片级手动 on 仍恢复通知（从卡片菜单打开）。
	if _, err := env.store.SetTodoCompletionNotificationsEnabled(env.ctx, env.workspaceID, false); err != nil {
		t.Fatal(err)
	}
	todoCardOn := newWorkingTodo(t, env, "卡片手动开启")
	onMode := store.TodoNotificationModeOn
	if _, err := env.store.SetCardNotificationPreferences(env.ctx, env.workspaceID, todoCardOn, nil, &onMode); err != nil {
		t.Fatal(err)
	}
	startTodoReview(t, env, todoCardOn, "card-on")
	u = env.findUpdate(t, todoCardOn)
	if !u.TodoCompletionNotification || !u.TodoCompletionNotificationsEnabled {
		t.Fatalf("card-level on must enable completion push: %+v", u)
	}
	if sent := env.deliverAndDecode(t); len(sent) != 1 || sent[0].CardID != todoCardOn.String() {
		t.Fatalf("expected one card-level on review push, got %+v", sent)
	}

	// 显式卡片 off 在 Workspace 开启时也不通知。
	if _, err := env.store.SetTodoCompletionNotificationsEnabled(env.ctx, env.workspaceID, true); err != nil {
		t.Fatal(err)
	}
	todoCardOff := newWorkingTodo(t, env, "卡片手动关闭")
	offMode := store.TodoNotificationModeOff
	if _, err := env.store.SetCardNotificationPreferences(env.ctx, env.workspaceID, todoCardOff, nil, &offMode); err != nil {
		t.Fatal(err)
	}
	startTodoReview(t, env, todoCardOff, "card-off")
	if sent := env.deliverAndDecode(t); len(sent) != 0 {
		t.Fatalf("card-level off must stay silent even when workspace enabled, got %+v", sent)
	}

	// 用户直接聊天与定时任务（周期巡检）不受待办完成通知默认关闭影响。
	discussion, err := env.store.CreateDiscussion(env.ctx, env.workspaceID, env.projectID, env.sourceID)
	if err != nil {
		t.Fatal(err)
	}
	ongoing, err := env.store.CreateOngoingCard(env.ctx, env.workspaceID, env.projectID, env.sourceID, "周期巡检", "", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}
	env.baseline(t)
	for _, tc := range []struct {
		card uuid.UUID
		key  string
		text string
	}{
		{card: discussion.ID, key: "disc-reply", text: "讨论卡直接回复"},
		{card: ongoing.ID, key: "ongoing-reply", text: "周期巡检汇总"},
	} {
		if _, err := env.store.CreateHumanTurn(env.ctx, env.workspaceID, tc.card, env.sourceID, "触发 "+tc.key, "turn-"+tc.key, domain.DispatchModeEnqueue); err != nil {
			t.Fatalf("human turn %s: %v", tc.key, err)
		}
		claim := env.claimForCard(t, tc.card, time.Now().UTC())
		if _, _, err := env.store.PublishReply(env.ctx, store.PublishReplyParams{
			WorkspaceID: env.workspaceID, CardID: tc.card, AttemptID: claim.Attempt.ID,
			RunnerSourceID: env.runnerID,
			Message:        store.ReplyMessage{Type: "text", Content: tc.text, EndTurn: true},
			IdempotencyKey: "reply-" + tc.key, FinishOnEnd: true,
		}); err != nil {
			t.Fatalf("reply %s: %v", tc.key, err)
		}
		u := env.findUpdate(t, tc.card)
		if u.TodoCompletionNotification {
			t.Fatalf("%s must not be classified as todo completion notification: %+v", tc.key, u)
		}
		sent := env.deliverAndDecode(t)
		if len(sent) != 1 || sent[0].CardID != tc.card.String() || sent[0].Body != tc.text {
			t.Fatalf("expected normal push for %s, got %+v", tc.key, sent)
		}
	}
}

func TestUrgentNotifications_DefaultOffKeepsSingleFailureExpiredAndApproval(t *testing.T) {
	env := newSupervisorPushTestEnv(t)
	todoFail := newWorkingTodo(t, env, "失败与超时待办")
	env.baseline(t)

	// 1. 失败（默认完成通知关闭 + 无监督回调）：必须保留一条推送。
	if _, err := env.store.CreateHumanTurn(env.ctx, env.workspaceID, todoFail, env.sourceID, "执行失败场景", "urgent-fail-turn", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	attempt1 := env.claimForCard(t, todoFail, now)
	// 失败前先有执行中的进度气泡（未 end_turn）；Attempt 失败后该气泡定稿并触发失败通知。
	if _, _, err := env.store.PublishReply(env.ctx, store.PublishReplyParams{
		WorkspaceID: env.workspaceID, CardID: todoFail, AttemptID: attempt1.Attempt.ID,
		RunnerSourceID: env.runnerID,
		Message:        store.ReplyMessage{Type: "text", Content: "正在尝试连接上游服务…", EndTurn: false},
		IdempotencyKey: "urgent-fail-progress",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.store.FinishAttempt(env.ctx, env.workspaceID, todoFail, attempt1.Attempt.ID, domain.AttemptStatusFailed, "上游服务连接失败", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	u := env.findUpdate(t, todoFail)
	if !u.NotificationUrgent || u.TodoCompletionNotification || u.NotificationSuppressed {
		t.Fatalf("failed attempt must stay urgent & not completion-classified: %+v", u)
	}
	sent := env.deliverAndDecode(t)
	if len(sent) != 1 || sent[0].CardID != todoFail.String() {
		t.Fatalf("expected one failure push, got %+v", sent)
	}
	if sent := env.deliverAndDecode(t); len(sent) != 0 {
		t.Fatalf("failure push must not repeat, got %+v", sent)
	}

	// 2. 自动重试本身不额外刷通知；重试再次超时（expired）时仍只保留一条。
	retry, err := env.store.RetryAttempt(env.ctx, env.workspaceID, todoFail, attempt1.Attempt.ID, env.runnerID, domain.AttemptReasonRetry)
	if err != nil {
		t.Fatal(err)
	}
	attempt2 := env.claimForCard(t, todoFail, now.Add(3*time.Second))
	if attempt2.Attempt.ID != retry.Attempt.ID {
		t.Fatalf("claimed %s, want retried attempt %s", attempt2.Attempt.ID, retry.Attempt.ID)
	}
	if sent := env.deliverAndDecode(t); len(sent) != 0 {
		t.Fatalf("claiming retry attempt must not push, got %+v", sent)
	}
	// 重试 Attempt 发出收尾气泡后超时（expired）：该状态仍属于紧急通知。
	if _, _, err := env.store.PublishReply(env.ctx, store.PublishReplyParams{
		WorkspaceID: env.workspaceID, CardID: todoFail, AttemptID: attempt2.Attempt.ID,
		RunnerSourceID: env.runnerID,
		Message:        store.ReplyMessage{Type: "text", Content: "重试后等待回执超时", EndTurn: true},
		IdempotencyKey: "urgent-expired-reply",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.store.FinishAttempt(env.ctx, env.workspaceID, todoFail, attempt2.Attempt.ID, domain.AttemptStatusExpired, "超过等待上限", now.Add(4*time.Second)); err != nil {
		t.Fatal(err)
	}
	if u := env.findUpdate(t, todoFail); !u.NotificationUrgent {
		t.Fatalf("expired attempt must stay urgent: %+v", u)
	}
	sent = env.deliverAndDecode(t)
	if len(sent) != 1 || sent[0].CardID != todoFail.String() {
		t.Fatalf("expected one expired push, got %+v", sent)
	}
	if sent := env.deliverAndDecode(t); len(sent) != 0 {
		t.Fatalf("expired push must not repeat, got %+v", sent)
	}

	// 3. 待人工审批工具调用：即使卡片被静音、完成通知默认关闭，仍穿透并只推一条。
	todoApproval := newWorkingTodo(t, env, "审批待办")
	if _, err := env.store.SetCardNotificationsMuted(env.ctx, env.workspaceID, todoApproval, true); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateHumanTurn(env.ctx, env.workspaceID, todoApproval, env.sourceID, "执行高危操作", "urgent-approval-turn", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	approvalClaim := env.claimForCard(t, todoApproval, now.Add(10*time.Second))
	approval, err := env.store.CreateToolApproval(env.ctx, store.CreateToolApprovalParams{
		WorkspaceID: env.workspaceID,
		CardID:      todoApproval,
		TurnID:      &approvalClaim.Turn.ID,
		AttemptID:   &approvalClaim.Attempt.ID,
		ToolCallID:  "call-urgent-1",
		ToolName:    "exec_command",
		Arguments:   map[string]any{"cmd": "rm -rf /tmp/urgent-test"},
		RiskLevel:   "high",
		Reason:      "可能修改系统文件",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.PublishToolApprovalEvent(env.ctx, store.PublishToolApprovalEventParams{
		WorkspaceID:    env.workspaceID,
		CardID:         todoApproval,
		AttemptID:      approvalClaim.Attempt.ID,
		RunnerSourceID: env.runnerID,
		ApprovalID:     approval.ID,
		Content:        "敏感操作待确认：exec_command",
	}); err != nil {
		t.Fatal(err)
	}
	u = env.findUpdate(t, todoApproval)
	if u.NotificationKind != "tool_approval" || !u.NotificationUrgent {
		t.Fatalf("tool approval update classification = %+v", u)
	}
	sent = env.deliverAndDecode(t)
	if len(sent) != 1 || sent[0].CardID != todoApproval.String() || sent[0].Body != "敏感操作待确认：exec_command" {
		t.Fatalf("expected exactly one tool approval push, got %+v", sent)
	}
	if sent := env.deliverAndDecode(t); len(sent) != 0 {
		t.Fatalf("tool approval push must not repeat, got %+v", sent)
	}
}

type deliveredPush struct {
	Endpoint string
	Payload  pushPayload
}

type crossChannelEnv struct {
	t           *testing.T
	ctx         context.Context
	api         *API
	store       *store.Store
	dispatcher  *channels.Dispatcher
	stub        *stubChannelAdapter
	sender      *recordingSender
	workspaceID uuid.UUID
	projectID   uuid.UUID
	channelID   uuid.UUID
	mainCardID  uuid.UUID
	humanSource uuid.UUID
	runnerID    uuid.UUID
	desktop     string
	phone       string
}

// setupCrossChannelEnv 建立一个跨通道去重测试环境。
// grace 为「外部主推优先窗口」：传负值表示显式关闭窗口（确定性用例），
// 传正值表示真实窗口（用于验证窗口内延后、窗口过期后回退）。
func setupCrossChannelEnv(t *testing.T, grace time.Duration) *crossChannelEnv {
	t.Helper()
	handler, pool, dataStore := newHTTPIntegration(t)
	ctx := context.Background()
	// 打一行方言标记：CI 的 PostgreSQL 阶段与本地 SQLite 阶段的输出可以直接对照，
	// 避免「测试是否真的跑在 PG 上」这类只能靠猜的疑问。
	t.Logf("cross-channel dedupe env on dialect %s (external grace %s)", pool.Dialect(), grace)
	if err := dataStore.ConfigureChannelEncryption("0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20"); err != nil {
		t.Fatalf("configure channel encryption: %v", err)
	}
	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]any{"password": httpIntegrationPassword}, nil, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("login: %d %s", login.Code, login.Body.String())
	}
	cookie := responseCookie(t, login, sessionCookieName)
	var person identityResponse
	decodeRecorder(t, login, &person)
	workspaceID := uuid.MustParse(person.Workspace.ID)
	humanSourceID := uuid.MustParse(person.Source.ID)
	humanAccountID := uuid.MustParse(person.HumanAccountID)

	project, err := dataStore.CreateProject(ctx, workspaceID, "Cross Channel Dedupe Project", "")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	createRec := doJSON(t, handler, http.MethodPost, "/api/v1/channels", map[string]any{
		"name":                "飞书主推通道",
		"platform":            "feishu",
		"role":                "main_chat",
		"transport":           "websocket",
		"enabled":             true,
		"project_id":          project.ID.String(),
		"mirror_web_messages": true,
		"group_policy":        "all",
		"config":              map[string]any{"app_id": "cli_a", "target_chat_id": "oc_feishu_a"},
		"secrets":             map[string]any{"app_secret": "sec-a"},
	}, cookie, nil)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create channel: %d %s", createRec.Code, createRec.Body.String())
	}
	var chResp struct {
		Channel remoteChannelDTO `json:"channel"`
	}
	decodeRecorder(t, createRec, &chResp)
	channelID := chResp.Channel.ID
	putRoute := doJSON(t, handler, http.MethodPut, "/api/v1/projects/"+project.ID.String()+"/primary-push-route", map[string]any{
		"mode":       "channel",
		"channel_id": channelID.String(),
	}, cookie, nil)
	if putRoute.Code != http.StatusOK {
		t.Fatalf("set primary push route: %d %s", putRoute.Code, putRoute.Body.String())
	}

	stub := newStubChannelAdapter(domain.ChannelPlatformFeishu)
	mgr := channels.NewManager(dataStore, nil, "https://cycledock.example.com")
	mgr.SetAdapterFactory(func(ch store.RemoteChannel, _ store.RemoteChannelSecrets) (channels.Adapter, error) {
		return stub, nil
	})
	mgrCtx, cancelMgr := context.WithCancel(ctx)
	t.Cleanup(cancelMgr)
	if err := mgr.Start(mgrCtx); err != nil {
		t.Fatalf("start channel manager: %v", err)
	}
	t.Cleanup(mgr.Stop)
	dispatcher := channels.NewDispatcher(dataStore, mgr, nil, "https://cycledock.example.com")

	mainDisc, _, err := dataStore.EnsureMainDiscussion(ctx, workspaceID, project.ID, humanSourceID)
	if err != nil {
		t.Fatalf("ensure main discussion: %v", err)
	}
	runner, err := dataStore.CreateSource(ctx, workspaceID, domain.SourceKindCycleAgent, "Runner")
	if err != nil {
		t.Fatalf("create runner source: %v", err)
	}

	desktopEndpoint := "https://push.example.test/cross-desktop"
	phoneEndpoint := "https://push.example.test/cross-phone"
	for _, endpoint := range []string{desktopEndpoint, phoneEndpoint} {
		if _, err := dataStore.SavePushSubscription(ctx, workspaceID, humanAccountID, store.PushSubscription{
			Endpoint: endpoint, P256dh: "key", AuthSecret: "auth",
		}); err != nil {
			t.Fatalf("save push subscription %s: %v", endpoint, err)
		}
		if err := dataStore.IdlePushSubscription(ctx, workspaceID, humanAccountID, endpoint); err != nil {
			t.Fatalf("idle push subscription %s: %v", endpoint, err)
		}
	}
	sender := &recordingSender{publicKey: "test"}
	// 默认关闭外部优先窗口：让「外部已送达/投递中 → 回退 WebPush」这些断言与
	// SQLite 毫秒内耗时的抖动无关；窗口语义本身由专门的宽限窗口用例覆盖。
	api := &API{pool: pool, store: dataStore, push: sender, pushExternalGrace: grace}
	if err := api.deliverWorkspacePushes(ctx, workspaceID); err != nil {
		t.Fatalf("baseline push delivery: %v", err)
	}
	if len(sender.snapshot()) != 0 {
		t.Fatalf("baseline must not push, got %d pushes", len(sender.snapshot()))
	}
	return &crossChannelEnv{
		t: t, ctx: ctx, api: api, store: dataStore, dispatcher: dispatcher, stub: stub, sender: sender,
		workspaceID: workspaceID, projectID: project.ID, channelID: channelID, mainCardID: mainDisc.ID,
		humanSource: humanSourceID, runnerID: runner.ID, desktop: desktopEndpoint, phone: phoneEndpoint,
	}
}

func (e *crossChannelEnv) publishReply(key, text string) {
	e.t.Helper()
	if _, err := e.store.CreateHumanTurn(e.ctx, e.workspaceID, e.mainCardID, e.humanSource, "问题 "+key, "cc-turn-"+key, domain.DispatchModeEnqueue); err != nil {
		e.t.Fatalf("create human turn %s: %v", key, err)
	}
	claim, err := e.store.ClaimNextTurnAttempt(e.ctx, e.workspaceID, e.runnerID, time.Now().UTC(), time.Minute)
	if err != nil || claim == nil {
		e.t.Fatalf("claim attempt %s: claim=%v err=%v", key, claim, err)
	}
	if claim.Attempt.CardID != e.mainCardID {
		e.t.Fatalf("claimed card %s, want main discussion %s", claim.Attempt.CardID, e.mainCardID)
	}
	if _, _, err := e.store.PublishReply(e.ctx, store.PublishReplyParams{
		WorkspaceID: e.workspaceID, CardID: e.mainCardID, AttemptID: claim.Attempt.ID,
		RunnerSourceID: e.runnerID,
		Message:        store.ReplyMessage{Type: "text", Content: text, EndTurn: true},
		IdempotencyKey: "cc-reply-" + key, FinishOnEnd: true,
	}); err != nil {
		e.t.Fatalf("publish reply %s: %v", key, err)
	}
}

func (e *crossChannelEnv) deliverPush() []deliveredPush {
	e.t.Helper()
	before := len(e.sender.snapshot())
	if err := e.api.deliverWorkspacePushes(e.ctx, e.workspaceID); err != nil {
		e.t.Fatalf("deliver workspace pushes: %v", err)
	}
	recs := e.sender.snapshot()
	out := make([]deliveredPush, 0, len(recs)-before)
	for _, rec := range recs[before:] {
		var payload pushPayload
		if err := json.Unmarshal(rec.payload, &payload); err != nil {
			e.t.Fatalf("unmarshal push payload: %v", err)
		}
		out = append(out, deliveredPush{Endpoint: rec.endpoint, Payload: payload})
	}
	return out
}

func (e *crossChannelEnv) mainUpdate() cardUpdate {
	e.t.Helper()
	updates, err := e.api.cardUpdates(e.ctx, e.workspaceID)
	if err != nil {
		e.t.Fatalf("card updates: %v", err)
	}
	for _, u := range updates {
		if u.ID == e.mainCardID.String() {
			return u
		}
	}
	e.t.Fatalf("main discussion %s not found in card updates", e.mainCardID)
	return cardUpdate{}
}

func TestCrossChannelNotificationDedupe_ExternalFirstThenWebPushFallback(t *testing.T) {
	env := setupCrossChannelEnv(t, -1)

	// 1. 外部主推先送达：WebPush 必须被抑制（每个订阅都不补推）。
	env.publishReply("external-first", "外部主推先送达")
	if err := env.dispatcher.DeliverOnce(env.ctx); err != nil {
		t.Fatalf("deliver external first: %v", err)
	}
	msgs := env.stub.SentMessages()
	if len(msgs) != 1 || !strings.Contains(msgs[0].Text, "外部主推先送达") {
		t.Fatalf("expected external channel to receive one message, got %+v", msgs)
	}
	if sent := env.deliverPush(); len(sent) != 0 {
		t.Fatalf("external delivered must suppress webpush, got %+v", sent)
	}
	u := env.mainUpdate()
	if u.NotificationTriggerKey == "" || u.NotificationUrgent {
		t.Fatalf("main chat update trigger classification = %+v", u)
	}
	delivery, err := env.store.GetCardNotificationDelivery(env.ctx, env.workspaceID, env.mainCardID, u.NotificationTriggerKey)
	if err != nil {
		t.Fatal(err)
	}
	if delivery.ExternalStatus != store.DeliveryExternalDelivered || delivery.WebPushStatus != store.DeliveryWebPushPending {
		t.Fatalf("ledger after external first = %+v", delivery)
	}
	if sent := env.deliverPush(); len(sent) != 0 {
		t.Fatalf("second tick after external delivered must stay silent, got %+v", sent)
	}
	// 账本只应该记录真实可通知事件（正式消息/审批/失败），不能因为「主聊天卡 + 有主推通道」
	// 就给没有通知内容的快照凭空建一行 message:<card>:0。
	for _, key := range env.ledgerKeys() {
		if strings.HasSuffix(key, ":0") {
			t.Fatalf("ledger must not contain placeholder trigger key %q", key)
		}
	}

	// 2. 浏览器 WebPush 先送达：外部通道再投递同一触发必须跳过且推进游标，不重复刷 IM。
	env.publishReply("webpush-first", "浏览器先送达")
	sent := env.deliverPush()
	if len(sent) != 2 {
		t.Fatalf("expected one webpush per idle subscription, got %+v", sent)
	}
	endpoints := map[string]bool{}
	for _, push := range sent {
		if push.Payload.Body != "浏览器先送达" {
			t.Fatalf("unexpected webpush body: %+v", push.Payload)
		}
		if endpoints[push.Endpoint] {
			t.Fatalf("duplicate webpush to endpoint %s", push.Endpoint)
		}
		endpoints[push.Endpoint] = true
	}
	if !endpoints[env.desktop] || !endpoints[env.phone] {
		t.Fatalf("expected both desktop and phone endpoints, got %+v", endpoints)
	}
	u = env.mainUpdate()
	delivery, err = env.store.GetCardNotificationDelivery(env.ctx, env.workspaceID, env.mainCardID, u.NotificationTriggerKey)
	if err != nil {
		t.Fatal(err)
	}
	if delivery.WebPushStatus != store.DeliveryWebPushDelivered {
		t.Fatalf("ledger after webpush first = %+v", delivery)
	}
	beforeStub := len(env.stub.SentMessages())
	if err := env.dispatcher.DeliverOnce(env.ctx); err != nil {
		t.Fatalf("deliver external after webpush: %v", err)
	}
	if got := len(env.stub.SentMessages()); got != beforeStub {
		t.Fatalf("external channel must skip trigger already delivered by webpush, got %+v", env.stub.SentMessages()[beforeStub:])
	}
	// 游标已推进：再次调度不会重复尝试同一事件。
	if err := env.dispatcher.DeliverOnce(env.ctx); err != nil {
		t.Fatalf("second external tick after skip: %v", err)
	}
	if got := len(env.stub.SentMessages()); got != beforeStub {
		t.Fatalf("skipped event must not be retried, got %d messages", got-beforeStub)
	}
	if sent := env.deliverPush(); len(sent) != 0 {
		t.Fatalf("no duplicate webpush after external skip, got %+v", sent)
	}
}

func TestCrossChannelNotificationDedupe_InFlightDeferThenFallbackAndConcurrentClaims(t *testing.T) {
	env := setupCrossChannelEnv(t, -1)

	// 1. 外部通道正在投递（已抢占未确认）：WebPush 本轮等待，不抢跑。
	env.publishReply("inflight", "外部投递进行中")
	u := env.mainUpdate()
	now := time.Now().UTC()
	if u.NotificationTriggerKey == "" {
		t.Fatalf("missing trigger key for main chat update: %+v", u)
	}
	ok, reason, _, err := env.store.ClaimExternalCardNotificationDelivery(env.ctx, env.workspaceID, env.mainCardID, u.NotificationTriggerKey, env.channelID, now, 2*time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim external in-flight: ok=%v reason=%q err=%v", ok, reason, err)
	}
	if sent := env.deliverPush(); len(sent) != 0 {
		t.Fatalf("webpush must wait while external claim is active, got %+v", sent)
	}
	// 外部最终被跳过（例如本地安全配额/死信）：释放账本后 WebPush 回退补发，每个空闲设备一条。
	if err := env.store.MarkExternalCardNotificationFinished(env.ctx, env.workspaceID, env.mainCardID, u.NotificationTriggerKey, env.channelID, store.DeliveryExternalSkipped, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	sent := env.deliverPush()
	if len(sent) != 2 {
		t.Fatalf("expected webpush fallback to both subscriptions, got %+v", sent)
	}
	for _, push := range sent {
		if push.Payload.Body != "外部投递进行中" {
			t.Fatalf("unexpected fallback body: %+v", push.Payload)
		}
	}
	if sent := env.deliverPush(); len(sent) != 0 {
		t.Fatalf("fallback webpush must not repeat, got %+v", sent)
	}
	// 外部通道稍后处理同一事件：因 WebPush 已送达而跳过，不产生跨通道重复。
	beforeStub := len(env.stub.SentMessages())
	if err := env.dispatcher.DeliverOnce(env.ctx); err != nil {
		t.Fatalf("external tick after fallback: %v", err)
	}
	if got := len(env.stub.SentMessages()); got != beforeStub {
		t.Fatalf("external channel must skip trigger after webpush fallback, got %+v", env.stub.SentMessages()[beforeStub:])
	}

	// 2. 并发两轮投递同一新触发：账本原子抢占保证每个设备只收到一条 WebPush。
	env.publishReply("concurrent", "并发投递只发一次")
	before := len(env.sender.snapshot())
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- env.api.deliverWorkspacePushes(env.ctx, env.workspaceID)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent deliverWorkspacePushes: %v", err)
		}
	}
	recs := env.sender.snapshot()[before:]
	if len(recs) != 2 {
		t.Fatalf("concurrent delivery must send exactly one webpush per device, got %d", len(recs))
	}
	seen := map[string]bool{}
	for _, rec := range recs {
		if seen[rec.endpoint] {
			t.Fatalf("duplicate webpush to endpoint %s under concurrency", rec.endpoint)
		}
		seen[rec.endpoint] = true
	}
	if sent := env.deliverPush(); len(sent) != 0 {
		t.Fatalf("concurrent trigger must not repeat next tick, got %+v", sent)
	}
}

// ledgerKeys 读取当前工作区去重账本里的触发键，用于断言脏行与去重范围。
func (e *crossChannelEnv) ledgerKeys() []string {
	e.t.Helper()
	rows, err := e.store.Pool().Query(e.ctx, `
SELECT trigger_key FROM card_notification_deliveries WHERE workspace_id = $1 ORDER BY trigger_key`, e.workspaceID)
	if err != nil {
		e.t.Fatalf("list ledger keys: %v", err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			e.t.Fatalf("scan ledger key: %v", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatalf("iterate ledger keys: %v", err)
	}
	return keys
}

// ageCardNotificationDelivery 把账本行的 created_at 前推，模拟「外部优先窗口已经过期」。
// 直接写库而不是 sleep，是为了让宽限窗口语义在 SQLite 与 PostgreSQL 上都确定成立：
// 两个方言都接受 time.Time 参数（SQLite 存定长 UTC 文本，PG 存 timestamptz）。
func (e *crossChannelEnv) ageCardNotificationDelivery(triggerKey string, age time.Duration) {
	e.t.Helper()
	createdAt := time.Now().UTC().Add(-age)
	if _, err := e.store.Pool().Exec(e.ctx, `
UPDATE card_notification_deliveries SET created_at = $4
WHERE workspace_id = $1 AND card_id = $2 AND trigger_key = $3
`, e.workspaceID, e.mainCardID, triggerKey, createdAt); err != nil {
		e.t.Fatalf("age ledger row %s: %v", triggerKey, err)
	}
}

// TestCrossChannelNotificationGraceWindow_DefersThenFallsBack 锁定「外部主推优先窗口」的真实语义：
// 窗口内 WebPush 不抢跑（账本保持 pending、快照不推进），窗口过期后由 WebPush 兜底送达，
// 之后外部通道再处理同一触发必须跳过，避免跨通道重复。
func TestCrossChannelNotificationGraceWindow_DefersThenFallsBack(t *testing.T) {
	env := setupCrossChannelEnv(t, 5*time.Second)

	env.publishReply("grace", "外部优先窗口内的消息")
	u := env.mainUpdate()
	if u.NotificationTriggerKey == "" {
		t.Fatalf("missing trigger key for main chat update: %+v", u)
	}
	if sent := env.deliverPush(); len(sent) != 0 {
		t.Fatalf("webpush must wait inside the external grace window, got %+v", sent)
	}
	delivery, err := env.store.GetCardNotificationDelivery(env.ctx, env.workspaceID, env.mainCardID, u.NotificationTriggerKey)
	if err != nil {
		t.Fatal(err)
	}
	if delivery.ExternalStatus != store.DeliveryExternalPending || delivery.WebPushStatus != store.DeliveryWebPushPending {
		t.Fatalf("ledger inside grace window = %+v", delivery)
	}

	// 窗口过期：外部通道仍未送达，WebPush 必须兜底，且两个空闲设备各一条。
	env.ageCardNotificationDelivery(u.NotificationTriggerKey, 30*time.Second)
	sent := env.deliverPush()
	if len(sent) != 2 {
		t.Fatalf("expected webpush fallback to both idle subscriptions after grace expired, got %+v", sent)
	}
	for _, push := range sent {
		if push.Payload.Body != "外部优先窗口内的消息" {
			t.Fatalf("unexpected fallback body: %+v", push.Payload)
		}
	}
	delivery, err = env.store.GetCardNotificationDelivery(env.ctx, env.workspaceID, env.mainCardID, u.NotificationTriggerKey)
	if err != nil {
		t.Fatal(err)
	}
	if delivery.WebPushStatus != store.DeliveryWebPushDelivered {
		t.Fatalf("ledger after fallback = %+v", delivery)
	}

	// 外部通道随后处理同一触发：WebPush 已送达，必须跳过且不重复刷 IM。
	beforeStub := len(env.stub.SentMessages())
	if err := env.dispatcher.DeliverOnce(env.ctx); err != nil {
		t.Fatalf("external tick after grace fallback: %v", err)
	}
	if got := len(env.stub.SentMessages()); got != beforeStub {
		t.Fatalf("external channel must skip trigger already delivered by webpush, got %+v", env.stub.SentMessages()[beforeStub:])
	}
	if sent := env.deliverPush(); len(sent) != 0 {
		t.Fatalf("fallback must not repeat on next tick, got %+v", sent)
	}
}
