package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/channels"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/realtime"
	"github.com/uvwt/CycleDock/internal/store"
)

// TestChannelDispatcherEventDrivenWakeAndIncrementalDelivery 验证远程通道出站调度器接入
// realtime.Hub 后，在超长兜底间隔（1 小时）下仍能被工作区变更信号毫秒级唤醒，
// 且只增量扫描发生变动的卡片，同时保持原有投递语义与失败退避后不丢消息。
func TestChannelDispatcherEventDrivenWakeAndIncrementalDelivery(t *testing.T) {
	handler, _, dataStore := newHTTPIntegration(t)
	ctx := context.Background()

	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]string{"password": httpIntegrationPassword}, nil, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("login failed %d: %s", login.Code, login.Body.String())
	}
	cookie := responseCookie(t, login, sessionCookieName)
	var me identityResponse
	decodeRecorder(t, login, &me)
	workspaceID := uuid.MustParse(me.Workspace.ID)
	humanSrcID := uuid.MustParse(me.Source.ID)

	project, err := dataStore.CreateProject(ctx, workspaceID, "事件驱动推送测试项目", "")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	agentSrc, err := dataStore.CreateSource(ctx, workspaceID, domain.SourceKindCycleAgent, "Cycle Agent")
	if err != nil {
		t.Fatalf("create agent source: %v", err)
	}

	// 准备若干历史卡片（模拟线上大量存量历史卡片），其中两张设为已完成/归档。
	for i := 0; i < 4; i++ {
		c, err := dataStore.CreateTodoCard(ctx, workspaceID, project.ID, humanSrcID, "历史卡片", "", uuid.NullUUID{}, 1)
		if err != nil {
			t.Fatalf("create history card %d: %v", i, err)
		}
		if i < 2 {
			if _, err := dataStore.Pool().Exec(ctx, `UPDATE cards SET todo_state = 'done' WHERE workspace_id = $1 AND id = $2`, workspaceID, c.ID); err != nil {
				t.Fatalf("mark history card done: %v", err)
			}
		}
	}

	// 开启一个启用中的 Telegram 主聊天通道（已绑定目标会话 + 开启网页镜像便于直接测试出站）。
	chRec := doJSON(t, handler, http.MethodPost, "/api/v1/channels", map[string]any{
		"name":                "Telegram 事件驱动测试",
		"platform":            "telegram",
		"role":                "main_chat",
		"transport":           "long_poll",
		"enabled":             true,
		"project_id":          project.ID.String(),
		"mirror_web_messages": true,
		"config": map[string]any{
			"target_chat_id": "tg-event-driven-chat",
		},
		"secrets": map[string]any{
			"bot_token": "tok-event-driven",
		},
	}, cookie, nil)
	if chRec.Code != http.StatusCreated {
		t.Fatalf("create channel %d: %s", chRec.Code, chRec.Body.String())
	}
	var chResp struct {
		Channel remoteChannelDTO `json:"channel"`
	}
	decodeRecorder(t, chRec, &chResp)
	channelID := chResp.Channel.ID

	// 配置该项目的主推通道指向本通道，使项目主聊天镜像生效。
	if _, err := dataStore.UpdateProjectPrimaryPushRoute(ctx, workspaceID, project.ID, domain.PrimaryPushModeChannel, uuid.NullUUID{UUID: channelID, Valid: true}); err != nil {
		t.Fatalf("update project primary push route: %v", err)
	}

	stub := newStubChannelAdapter(domain.ChannelPlatformTelegram)
	mgr := channels.NewManager(dataStore, nil, "https://dock.test")
	mgr.SetAdapterFactory(func(ch store.RemoteChannel, _ store.RemoteChannelSecrets) (channels.Adapter, error) {
		if ch.ID == channelID {
			return stub, nil
		}
		return newStubChannelAdapter(ch.Platform), nil
	})
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := mgr.Start(runCtx); err != nil {
		t.Fatalf("start manager: %v", err)
	}
	defer mgr.Stop()

	live := realtime.NewHub()
	dataStore.SetWorkspaceChangedNotifier(live.NotifyWorkspace)

	dispatcher := channels.NewDispatcher(dataStore, mgr, nil, "https://dock.test")
	dispatcher.SetBackoffBase(20 * time.Millisecond)

	// 兜底间隔设为 1 小时，证明推送完全由实时事件唤醒而非定时轮询。
	dispDone := make(chan struct{})
	go func() {
		defer close(dispDone)
		dispatcher.Run(runCtx, time.Hour, live)
	}()
	defer func() {
		cancel()
		<-dispDone
	}()

	// 给 Run 首轮全量对齐和水位建立一点缓冲时间。
	time.Sleep(150 * time.Millisecond)

	// 创建该项目的主聊天卡（main_chat 通道镜像的是项目主聊天或自己的专属讨论卡），
	// 产生一条 Agent 最终回复，PublishReply 事务提交后自动触发 NotifyWorkspace。
	disc, _, err := dataStore.EnsureMainDiscussion(ctx, workspaceID, project.ID, humanSrcID)
	if err != nil {
		t.Fatalf("ensure main discussion: %v", err)
	}
	if _, err := dataStore.CreateHumanTurn(ctx, workspaceID, disc.ID, humanSrcID, "触发事件驱动出站", "ev-drive-1", domain.DispatchModeEnqueue); err != nil {
		t.Fatalf("create turn: %v", err)
	}
	claim, err := dataStore.ClaimNextTurnAttempt(ctx, workspaceID, agentSrc.ID, time.Now().UTC(), 5*time.Minute)
	if err != nil || claim == nil {
		t.Fatalf("claim attempt: claim=%v err=%v", claim, err)
	}
	if _, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
		WorkspaceID:    workspaceID,
		CardID:         disc.ID,
		AttemptID:      claim.Attempt.ID,
		RunnerSourceID: agentSrc.ID,
		IdempotencyKey: "ev-drive-reply-1",
		FinishOnEnd:    true,
		Message: store.ReplyMessage{
			Type:    "text",
			Content: "实时事件驱动回推命中",
			EndTurn: true,
		},
	}); err != nil {
		t.Fatalf("publish reply: %v", err)
	}

	waitForSent := func(substr string, timeout time.Duration) {
		t.Helper()
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			for _, m := range stub.SentMessages() {
				if strings.Contains(m.Text, substr) {
					return
				}
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for outbound message containing %q; sent=%+v", substr, stub.SentMessages())
	}

	waitForSent("实时事件驱动回推命中", 3*time.Second)

	// 验证失败退避期间不推进水位：让下一条消息首次失败，退避结束后再次唤醒时仍能补发成功。
	stub.FailNextMatching("失败退避后补发验证")
	if _, err := dataStore.CreateHumanTurn(ctx, workspaceID, disc.ID, humanSrcID, "第二轮消息", "ev-drive-2", domain.DispatchModeEnqueue); err != nil {
		t.Fatalf("create turn 2: %v", err)
	}
	claim2, err := dataStore.ClaimNextTurnAttempt(ctx, workspaceID, agentSrc.ID, time.Now().UTC(), 5*time.Minute)
	if err != nil || claim2 == nil {
		t.Fatalf("claim attempt 2: claim=%v err=%v", claim2, err)
	}
	if _, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
		WorkspaceID:    workspaceID,
		CardID:         disc.ID,
		AttemptID:      claim2.Attempt.ID,
		RunnerSourceID: agentSrc.ID,
		IdempotencyKey: "ev-drive-reply-2",
		FinishOnEnd:    true,
		Message: store.ReplyMessage{
			Type:    "text",
			Content: "失败退避后补发验证",
			EndTurn: true,
		},
	}); err != nil {
		t.Fatalf("publish reply 2: %v", err)
	}

	// 等待退避窗口过去后再次发一次工作区通知，应补发出刚才失败的消息且不重复发送第一条。
	time.Sleep(120 * time.Millisecond)
	live.NotifyWorkspace(workspaceID)
	waitForSent("失败退避后补发验证", 3*time.Second)

	var firstCount, secondCount int
	for _, m := range stub.SentMessages() {
		if strings.Contains(m.Text, "实时事件驱动回推命中") {
			firstCount++
		}
		if strings.Contains(m.Text, "失败退避后补发验证") {
			secondCount++
		}
	}
	if firstCount != 1 || secondCount != 1 {
		t.Fatalf("unexpected delivery counts: first=%d second=%d (want 1, 1)", firstCount, secondCount)
	}
}
