package httpapi

import (
	"context"
	"fmt"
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

// scriptedWeixinAdapter 在通用 stub 之上提供可控的发送失败注入，模拟微信平台拒绝与主动推送额度用尽。
type scriptedWeixinAdapter struct {
	*stubChannelAdapter

	mu       sync.Mutex
	failErr  error
	failOnce error
	attempts int
}

func newScriptedWeixinAdapter() *scriptedWeixinAdapter {
	return &scriptedWeixinAdapter{stubChannelAdapter: newStubChannelAdapter(domain.ChannelPlatformWeixin)}
}

func (s *scriptedWeixinAdapter) FailAlways(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failErr = err
}

func (s *scriptedWeixinAdapter) ClearFailure() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failErr = nil
	s.failOnce = nil
}

func (s *scriptedWeixinAdapter) Attempts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attempts
}

func (s *scriptedWeixinAdapter) Send(ctx context.Context, msg channels.OutboundMessage) error {
	s.mu.Lock()
	s.attempts++
	fail := s.failErr
	if fail == nil && s.failOnce != nil {
		fail = s.failOnce
		s.failOnce = nil
	}
	s.mu.Unlock()
	if fail != nil {
		return fail
	}
	return s.stubChannelAdapter.Send(ctx, msg)
}

func (s *scriptedWeixinAdapter) SentMessages() []channels.OutboundMessage {
	return s.stubChannelAdapter.SentMessages()
}

// insertSystemTurnAndReply 模拟主聊天上由 system 触发的最终回复（mirror_web_messages 开启时会镜像推送到 IM）。
func insertSystemTurnAndReply(
	t *testing.T,
	ctx context.Context,
	s *store.Store,
	workspaceID, cardID, sourceID uuid.UUID,
	key, content string,
) {
	t.Helper()
	turnID := uuid.New()
	if _, err := s.Pool().Exec(ctx, `
		INSERT INTO card_turns (id, workspace_id, card_id, source, content, created_by_source_id, dispatch_mode, idempotency_key, request_hash)
		VALUES ($1, $2, $3, 'system', $4, $5, 'enqueue', $6, $7)
	`, turnID, workspaceID, cardID, content, sourceID, "turn-"+key, "hash-"+key); err != nil {
		t.Fatalf("insert system turn %s: %v", key, err)
	}
	claim, err := s.ClaimCardTurnAttempt(ctx, workspaceID, cardID, sourceID, time.Now().UTC(), 5*time.Minute)
	if err != nil {
		t.Fatalf("claim card turn %s: %v", key, err)
	}
	if _, _, err := s.PublishReply(ctx, store.PublishReplyParams{
		WorkspaceID:    workspaceID,
		CardID:         cardID,
		AttemptID:      claim.Attempt.ID,
		RunnerSourceID: sourceID,
		IdempotencyKey: "reply-" + key,
		FinishOnEnd:    true,
		Message: store.ReplyMessage{
			Type:    "text",
			Content: content,
			EndTurn: true,
		},
	}); err != nil {
		t.Fatalf("publish reply %s: %v", key, err)
	}
}

// moveTodoToReviewViaOtherDiscussion 在一条独立讨论下派生 Todo 并推进到 Review，产生【待验收】高价值通知。
func moveTodoToReviewViaOtherDiscussion(
	t *testing.T,
	ctx context.Context,
	handler http.Handler,
	s *store.Store,
	cookie *http.Cookie,
	workspaceID, projectID, sourceID uuid.UUID,
	title, key string,
) uuid.UUID {
	t.Helper()
	autoStart := false
	disc, err := s.CreateDiscussion(ctx, workspaceID, projectID, sourceID)
	if err != nil {
		t.Fatalf("create discussion for %s: %v", key, err)
	}
	todo, err := s.GenerateWorkFromDiscussion(ctx, store.GenerateWorkParams{
		WorkspaceID:           workspaceID,
		DiscussionID:          disc.ID,
		SourceID:              sourceID,
		Kind:                  domain.CardKindTodo,
		Title:                 title,
		Description:           "验收摘要合并",
		RequiredConfirmations: 1,
		AutoStart:             &autoStart,
		IdempotencyKey:        "gen-" + key,
	})
	if err != nil {
		t.Fatalf("generate todo %s: %v", key, err)
	}
	if _, err := s.Pool().Exec(ctx, `
		UPDATE cards SET todo_state = 'working' WHERE workspace_id = $1 AND id = $2
	`, workspaceID, todo.Card.ID); err != nil {
		t.Fatalf("move todo %s to working: %v", key, err)
	}
	res, err := s.ConfirmCard(ctx, store.ConfirmCardParams{WorkspaceID: workspaceID, CardID: todo.Card.ID, SourceID: sourceID, Content: "已核查", IdempotencyKey: "confirm-" + key})
	if err != nil || !res.MovedToReview {
		t.Fatalf("confirm todo %s to review: res=%+v err=%v", key, res, err)
	}
	_ = handler
	_ = cookie
	return todo.Card.ID
}

func waitForConversationCard(t *testing.T, ctx context.Context, s *store.Store, workspaceID, channelID uuid.UUID) uuid.UUID {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ch, err := s.GetRemoteChannel(ctx, workspaceID, channelID)
		if err == nil && ch.ConversationCardID.Valid {
			return ch.ConversationCardID.UUID
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("通道专属讨论卡未在预期时间内创建")
	return uuid.Nil
}

func listChannelUndeliveredNotices(t *testing.T, handler http.Handler, cookie *http.Cookie, channelID uuid.UUID) []remoteChannelUndeliveredNoticeDTO {
	t.Helper()
	resp := doJSON(t, handler, http.MethodGet, "/api/v1/channels", nil, cookie, nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("list channels failed: %d %s", resp.Code, resp.Body.String())
	}
	var payload struct {
		Channels []remoteChannelDTO `json:"channels"`
	}
	decodeRecorder(t, resp, &payload)
	for _, ch := range payload.Channels {
		if ch.ID == channelID {
			return ch.UndeliveredNotices
		}
	}
	t.Fatalf("channel %s not found in list response", channelID)
	return nil
}

// TestWeixinBacklog_MergeDeferAndUndeliveredVisibility 覆盖个人微信通道积压主动通知的核心行为：
// 解除退避后多条积压合并为一条摘要、单条保持原文、用户来信回复优先于积压摘要、
// 额度用尽与平台拒绝不再静默跳过且真实反映未送达状态，其它渠道仍按条投递。
func TestWeixinBacklog_MergeDeferAndUndeliveredVisibility(t *testing.T) {
	handler, pool, dataStore := newHTTPIntegration(t)
	ctx := context.Background()

	if err := dataStore.ConfigureChannelEncryption("0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20"); err != nil {
		t.Fatalf("configure channel encryption: %v", err)
	}

	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"password": httpIntegrationPassword,
	}, nil, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", login.Code, login.Body.String())
	}
	cookie := responseCookie(t, login, sessionCookieName)
	var identity identityResponse
	decodeRecorder(t, login, &identity)
	workspaceID := uuid.MustParse(identity.Workspace.ID)

	projRec := doJSON(t, handler, http.MethodPost, "/api/v1/projects", map[string]any{
		"name": "个人微信积压排查", "description": "integration test",
	}, cookie, nil)
	if projRec.Code != http.StatusCreated {
		t.Fatalf("create project: %d %s", projRec.Code, projRec.Body.String())
	}
	var project projectResponse
	decodeRecorder(t, projRec, &project)
	projectID := uuid.MustParse(project.ID)

	agentSrc, err := dataStore.CreateSource(ctx, workspaceID, domain.SourceKindCycleAgent, "Cycle Agent")
	if err != nil {
		t.Fatalf("create agent source: %v", err)
	}
	mainDisc, _, err := dataStore.EnsureMainDiscussion(ctx, workspaceID, projectID, uuid.MustParse(identity.Source.ID))
	if err != nil {
		t.Fatalf("ensure main discussion: %v", err)
	}
	mainCardID := mainDisc.ID

	// 个人微信 main_chat 通道：仅此一条主推通道，镜像 Web 主聊天最终回复。
	createWeixin := doJSON(t, handler, http.MethodPost, "/api/v1/channels", map[string]any{
		"name":                "个人微信主聊天",
		"platform":            "weixin",
		"role":                "main_chat",
		"transport":           "long_poll",
		"enabled":             true,
		"project_id":          project.ID,
		"mirror_web_messages": true,
		"group_policy":        "mention_only",
		"allow_from":          []string{"wx-user-1"},
		"config":              map[string]any{"target_chat_id": "wxid-backlog-test"},
		"secrets":             map[string]any{"bot_token": "weixin-backlog-test-token"},
	}, cookie, nil)
	if createWeixin.Code != http.StatusCreated {
		t.Fatalf("create weixin channel: %d %s", createWeixin.Code, createWeixin.Body.String())
	}
	var createdWeixin struct {
		Channel remoteChannelDTO `json:"channel"`
	}
	decodeRecorder(t, createWeixin, &createdWeixin)
	weixinChID := createdWeixin.Channel.ID

	// 另一条非微信通道（企业微信 scheduled_push），用于验证原有逐条推送行为不受影响。
	ongoingCard, err := dataStore.CreateOngoingCard(ctx, workspaceID, projectID, agentSrc.ID, "核心 API 健康巡检", "每小时巡检", uuid.NullUUID{})
	if err != nil {
		t.Fatalf("create ongoing card: %v", err)
	}
	createWecom := doJSON(t, handler, http.MethodPost, "/api/v1/channels", map[string]any{
		"name":           "企微巡检群",
		"platform":       "wecom",
		"role":           "scheduled_push",
		"transport":      "webhook",
		"enabled":        true,
		"project_id":     project.ID,
		"target_card_id": ongoingCard.ID.String(),
		"push_filter":    "all",
		"secrets":        map[string]any{"webhook_url": "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=wecom-backlog-test"},
	}, cookie, nil)
	if createWecom.Code != http.StatusCreated {
		t.Fatalf("create wecom channel: %d %s", createWecom.Code, createWecom.Body.String())
	}
	var createdWecom struct {
		Channel remoteChannelDTO `json:"channel"`
	}
	decodeRecorder(t, createWecom, &createdWecom)
	wecomChID := createdWecom.Channel.ID

	weixinStub := newScriptedWeixinAdapter()
	wecomStub := newStubChannelAdapter(domain.ChannelPlatformWeCom)

	mgr := channels.NewManager(dataStore, nil, "https://cycledock.example")
	mgr.SetAdapterFactory(func(ch store.RemoteChannel, _ store.RemoteChannelSecrets) (channels.Adapter, error) {
		switch ch.ID {
		case weixinChID:
			return weixinStub, nil
		case wecomChID:
			return wecomStub, nil
		default:
			return newStubChannelAdapter(ch.Platform), nil
		}
	})
	mgrCtx, mgrCancel := context.WithCancel(ctx)
	defer mgrCancel()
	if err := mgr.Start(mgrCtx); err != nil {
		t.Fatalf("manager start: %v", err)
	}
	defer mgr.Stop()

	dispatcher := channels.NewDispatcher(dataStore, mgr, nil, "https://cycledock.example")
	dispatcher.SetBackoffBase(0) // 测试里直接观察每次尝试结果，不等待真实退避
	dispatcher.SetMaxEventRetries(2)
	now := time.Now().UTC()
	dispatcher.SetNowFunc(func() time.Time { return now })
	// 将个人微信通道设为项目主推路由（生产里用户发来消息后由 last_active 规则自动生效，这里显式固定）。
	if _, err := pool.Exec(ctx, `
		UPDATE projects SET primary_push_mode = 'channel', primary_push_channel_id = $3
		WHERE workspace_id = $1 AND id = $2
	`, workspaceID, projectID, weixinChID); err != nil {
		t.Fatalf("set project primary push channel: %v", err)
	}
	// 先跑一轮建立游标基线（生产里通道创建后首轮对账就是这个行为），此后再产生的变更为增量积压。
	if err := dispatcher.DeliverOnce(ctx); err != nil {
		t.Fatalf("baseline deliver: %v", err)
	}
	if got := weixinStub.SentMessages(); len(got) != 0 {
		t.Fatalf("基线轮不应发送任何消息：%+v", got)
	}

	// ── 1. 解除退避后的积压：2 条主聊条镜像 + 1 条待验收提醒 → 只发 1 条合并摘要 ──
	insertSystemTurnAndReply(t, ctx, dataStore, workspaceID, mainCardID, agentSrc.ID, "backlog-mirror-1", "积压消息一：夜间巡检全部通过。")
	insertSystemTurnAndReply(t, ctx, dataStore, workspaceID, mainCardID, agentSrc.ID, "backlog-mirror-2", "积压消息二：备份任务已完成。")
	moveTodoToReviewViaOtherDiscussion(t, ctx, handler, dataStore, cookie, workspaceID, projectID, agentSrc.ID, "夜间备份校验", "backlog-review-1")

	if err := dispatcher.DeliverOnce(ctx); err != nil {
		t.Fatalf("deliver accumulated backlog: %v", err)
	}
	sent := weixinStub.SentMessages()
	if len(sent) != 1 {
		t.Fatalf("3 条积压通知应合并成 1 条摘要，实际发送 %d 条：%+v", len(sent), sent)
	}
	summary := sent[0].Text
	if !strings.Contains(summary, "【CycleDock 通知汇总】3 条通知已合并发送") ||
		!strings.Contains(summary, "待验收 1 条：夜间备份校验") ||
		!strings.Contains(summary, "主聊天消息 2 条") {
		t.Fatalf("摘要内容不符合预期：%q", summary)
	}
	if !sent[0].Proactive {
		t.Fatal("合并摘要仍应是主动推送，不能伪装为用户交互回复")
	}
	if strings.Contains(summary, "积压消息一") || strings.Contains(summary, "积压消息二") {
		t.Fatalf("摘要不应逐条回灌旧消息正文：%q", summary)
	}
	if notices := listChannelUndeliveredNotices(t, handler, cookie, weixinChID); len(notices) != 0 {
		t.Fatalf("送达成功后通道未送达列表应为空：%+v", notices)
	}

	// 重试幂等：同一批事件不会因为再跑一轮又发一条。
	if err := dispatcher.DeliverOnce(ctx); err != nil {
		t.Fatalf("deliver again after success: %v", err)
	}
	if got := weixinStub.SentMessages(); len(got) != 1 {
		t.Fatalf("送达后游标应已推进，不应重复发送：%+v", got)
	}

	// ── 2. 单条积压通知：保留原文与卡片链接 ──
	moveTodoToReviewViaOtherDiscussion(t, ctx, handler, dataStore, cookie, workspaceID, projectID, agentSrc.ID, "安全扫描复核", "single-review-1")
	if err := dispatcher.DeliverOnce(ctx); err != nil {
		t.Fatalf("deliver single notice: %v", err)
	}
	sent = weixinStub.SentMessages()
	if len(sent) != 2 {
		t.Fatalf("单条通知应单独发送 1 条，实际 %d 条", len(sent))
	}
	if !strings.Contains(sent[1].Text, "【待验收】安全扫描复核 已进入 Review") || !strings.Contains(sent[1].CardURL, "/cards/") {
		t.Fatalf("单条通知应保留原文与卡片直达链接，got %+v", sent[1])
	}

	// ── 3. 用户来信回复优先：有积压时对话回复先发完，再合并补发积压摘要 ──
	insertSystemTurnAndReply(t, ctx, dataStore, workspaceID, mainCardID, agentSrc.ID, "priority-backlog-1", "积压消息三：有一条旧汇报等待补发。")
	weixinStub.inbound <- channels.InboundMessage{
		ExternalMessageID: "wx-in-1",
		SenderID:          "wx-user-1",
		ChatID:            "wxid-backlog-test",
		ChatType:          "direct",
		Content:           "现在进展如何？",
	}
	convCardID := waitForConversationCard(t, ctx, dataStore, workspaceID, weixinChID)

	// 对话回复尚未发布时：积压摘要先压住，一条都不发。
	if err := dispatcher.DeliverOnce(ctx); err != nil {
		t.Fatalf("deliver while reply pending: %v", err)
	}
	if got := weixinStub.SentMessages(); len(got) != 2 {
		t.Fatalf("对话回复未完成时不应先发积压摘要，got %+v", got[2:])
	}

	claim, err := dataStore.ClaimCardTurnAttempt(ctx, workspaceID, convCardID, agentSrc.ID, time.Now().UTC(), 5*time.Minute)
	if err != nil {
		t.Fatalf("claim conversation turn: %v", err)
	}
	if _, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
		WorkspaceID:    workspaceID,
		CardID:         convCardID,
		AttemptID:      claim.Attempt.ID,
		RunnerSourceID: agentSrc.ID,
		IdempotencyKey: "conv-reply-1",
		FinishOnEnd:    false,
		Message:        store.ReplyMessage{Type: "text", Content: "第一条：正在核查。", EndTurn: false},
	}); err != nil {
		t.Fatalf("publish first conversation bubble: %v", err)
	}
	if _, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
		WorkspaceID:    workspaceID,
		CardID:         convCardID,
		AttemptID:      claim.Attempt.ID,
		RunnerSourceID: agentSrc.ID,
		IdempotencyKey: "conv-reply-2",
		FinishOnEnd:    true,
		Message:        store.ReplyMessage{Type: "text", Content: "第二条：全部处理完毕。", EndTurn: true},
	}); err != nil {
		t.Fatalf("publish second conversation bubble: %v", err)
	}
	if err := dispatcher.DeliverOnce(ctx); err != nil {
		t.Fatalf("deliver conversation reply then backlog: %v", err)
	}
	sent = weixinStub.SentMessages()
	if len(sent) != 5 {
		t.Fatalf("期望 2 条对话回复 + 1 条积压摘要，实际新增 %d 条：%+v", len(sent)-2, sent[2:])
	}
	if sent[2].Proactive || sent[3].Proactive {
		t.Fatalf("对话回复不应标记为主动推送：%+v / %+v", sent[2], sent[3])
	}
	if !strings.Contains(sent[2].Text, "第一条：正在核查。") || !strings.Contains(sent[3].Text, "第二条：全部处理完毕。") {
		t.Fatalf("对话回复应按序先发：%+v / %+v", sent[2], sent[3])
	}
	if !sent[4].Proactive || !strings.Contains(sent[4].Text, "积压消息三") {
		t.Fatalf("对话回复之后应合并补发积压通知，got %+v", sent[4])
	}
	if err := dispatcher.DeliverOnce(ctx); err != nil {
		t.Fatalf("deliver after reply and backlog: %v", err)
	}
	if got := weixinStub.SentMessages(); len(got) != 5 {
		t.Fatalf("对话回复与积压都送达后不应重复发送：%+v", got[5:])
	}

	// ── 4. 额度用尽：不静默跳过，记为「等待重试」，额度恢复后再合并补发 ──
	insertSystemTurnAndReply(t, ctx, dataStore, workspaceID, mainCardID, agentSrc.ID, "quota-backlog-1", "额度受限消息一。")
	insertSystemTurnAndReply(t, ctx, dataStore, workspaceID, mainCardID, agentSrc.ID, "quota-backlog-2", "额度受限消息二。")
	weixinStub.FailAlways(fmt.Errorf("weixin proactive quota: %w", channels.ErrWeixinProactiveQuotaExceeded))

	if err := dispatcher.DeliverOnce(ctx); err != nil {
		t.Fatalf("deliver under quota limit: %v", err)
	}
	if got := weixinStub.SentMessages(); len(got) != 5 {
		t.Fatalf("额度用尽时不应有任何消息发出，got %+v", got[5:])
	}
	notices := listChannelUndeliveredNotices(t, handler, cookie, weixinChID)
	if len(notices) != 1 {
		t.Fatalf("额度用尽应留下 1 条未送达记录，got %+v", notices)
	}
	if notices[0].Status != domain.ChannelNoticeStatusWaiting ||
		notices[0].Reason != domain.ChannelNoticeReasonQuotaExhausted ||
		notices[0].ItemCount != 2 || notices[0].Important || notices[0].Label == "" {
		t.Fatalf("等待重试记录字段不符合预期：%+v", notices[0])
	}
	if notices[0].NextRetryAt == nil || !notices[0].NextRetryAt.After(time.Now()) {
		t.Fatalf("等待重试记录应给出下次可尝试时间：%+v", notices[0])
	}

	// 冷却期内即使额度恢复，也不该抢在用户前探测性发送。
	weixinStub.ClearFailure()
	if err := dispatcher.DeliverOnce(ctx); err != nil {
		t.Fatalf("deliver during quota cooling: %v", err)
	}
	if got := weixinStub.SentMessages(); len(got) != 5 {
		t.Fatalf("冷却期内不应重发积压摘要，got %+v", got[5:])
	}
	if n := listChannelUndeliveredNotices(t, handler, cookie, weixinChID); len(n) != 1 || n[0].Status != domain.ChannelNoticeStatusWaiting {
		t.Fatalf("冷却期内应保持等待重试记录不变：%+v", n)
	}

	// 额度恢复后：两条积压合并补发成功，等待记录被清理。
	now = now.Add(16 * time.Minute)
	if err := dispatcher.DeliverOnce(ctx); err != nil {
		t.Fatalf("deliver after quota recovered: %v", err)
	}
	sent = weixinStub.SentMessages()
	if len(sent) != 6 {
		t.Fatalf("额度恢复后应补发 1 条合并摘要，got %+v", sent[5:])
	}
	if !strings.Contains(sent[5].Text, "【CycleDock 通知汇总】2 条通知已合并发送") {
		t.Fatalf("补发应为合并摘要，got %q", sent[5].Text)
	}
	if n := listChannelUndeliveredNotices(t, handler, cookie, weixinChID); len(n) != 0 {
		t.Fatalf("送达成功后应清理等待重试记录：%+v", n)
	}

	// ── 5. 平台拒绝直到死信：标记最终未送达，之后不再无限重试 ──
	insertSystemTurnAndReply(t, ctx, dataStore, workspaceID, mainCardID, agentSrc.ID, "throttle-backlog-1", "平台限流消息一。")
	insertSystemTurnAndReply(t, ctx, dataStore, workspaceID, mainCardID, agentSrc.ID, "throttle-backlog-2", "平台限流消息二。")
	weixinStub.FailAlways(fmt.Errorf("weixin ret=-2: %w", channels.ErrWeixinSendThrottled))

	if err := dispatcher.DeliverOnce(ctx); err != nil {
		t.Fatalf("first throttled attempt: %v", err)
	}
	notices = listChannelUndeliveredNotices(t, handler, cookie, weixinChID)
	if len(notices) != 1 || notices[0].Status != domain.ChannelNoticeStatusWaiting ||
		notices[0].Reason != domain.ChannelNoticeReasonPlatformThrottled || notices[0].Attempts != 1 {
		t.Fatalf("首次平台拒绝应记为等待重试：%+v", notices)
	}
	if got := weixinStub.SentMessages(); len(got) != 6 {
		t.Fatalf("平台拒绝时不应发送任何消息，got %+v", got[6:])
	}

	if err := dispatcher.DeliverOnce(ctx); err != nil {
		t.Fatalf("second throttled attempt: %v", err)
	}
	notices = listChannelUndeliveredNotices(t, handler, cookie, weixinChID)
	if len(notices) != 1 || notices[0].Status != domain.ChannelNoticeStatusUndelivered ||
		notices[0].Reason != domain.ChannelNoticeReasonPlatformThrottled || notices[0].Attempts != 2 {
		t.Fatalf("达到死信阈值后应标记最终未送达：%+v", notices)
	}
	if notices[0].NextRetryAt != nil {
		t.Fatalf("最终未送达不应再承诺下次重试时间：%+v", notices[0])
	}
	if notices[0].ItemCount != 2 || notices[0].Label == "" {
		t.Fatalf("最终未送达记录应说明涉及通知数量与简述：%+v", notices[0])
	}

	// 平台恢复正常后也不会把已判定最终未送达的旧积压重发（游标已推进），不会误报成功。
	weixinStub.ClearFailure()
	if err := dispatcher.DeliverOnce(ctx); err != nil {
		t.Fatalf("deliver after dead-letter: %v", err)
	}
	if got := weixinStub.SentMessages(); len(got) != 6 {
		t.Fatalf("已判定最终未送达的批次不应被重发：%+v", got[6:])
	}
	if n := listChannelUndeliveredNotices(t, handler, cookie, weixinChID); len(n) != 1 || n[0].Status != domain.ChannelNoticeStatusUndelivered {
		t.Fatalf("最终未送达记录应保留在通道界面可见：%+v", n)
	}

	// ── 6. 其它渠道不受影响：企业微信巡检仍逐条推送，不合并成摘要 ──
	recordCheckin := func(content, key string) {
		t.Helper()
		comment := doJSON(t, handler, http.MethodPost, "/api/v1/cards/"+ongoingCard.ID.String()+"/comments", map[string]any{
			"content":       "trigger " + key,
			"dispatch_mode": "enqueue",
		}, cookie, map[string]string{"Idempotency-Key": "turn-" + key})
		if comment.Code != http.StatusCreated {
			t.Fatalf("create turn %s: %d %s", key, comment.Code, comment.Body.String())
		}
		ck, err := dataStore.ClaimCardTurnAttempt(ctx, workspaceID, ongoingCard.ID, agentSrc.ID, time.Now().UTC(), time.Minute)
		if err != nil {
			t.Fatalf("claim turn %s: %v", key, err)
		}
		status := domain.CheckinWarning
		if _, _, err := dataStore.AddAttemptEvent(ctx, store.AttemptEventParams{
			WorkspaceID:    workspaceID,
			CardID:         ongoingCard.ID,
			AttemptID:      ck.Attempt.ID,
			RunnerSourceID: agentSrc.ID,
			Type:           domain.EventTypeCheckin,
			Content:        content,
			Checkin:        &status,
			IdempotencyKey: "checkin-" + key,
		}); err != nil {
			t.Fatalf("add checkin %s: %v", key, err)
		}
		if err := dataStore.CompleteAttempt(ctx, workspaceID, ongoingCard.ID, ck.Attempt.ID, agentSrc.ID, time.Now().UTC()); err != nil {
			t.Fatalf("complete attempt %s: %v", key, err)
		}
	}
	recordCheckin("磁盘使用率 82%", "w1")
	recordCheckin("内存使用率 91%", "w2")

	if err := dispatcher.DeliverOnce(ctx); err != nil {
		t.Fatalf("deliver wecom checkins: %v", err)
	}
	wecomSent := wecomStub.SentMessages()
	if len(wecomSent) != 2 {
		t.Fatalf("企业微信通道应保持逐条推送 2 条巡检通知，got %d 条：%+v", len(wecomSent), wecomSent)
	}
	for i, msg := range wecomSent {
		if strings.Contains(msg.Text, "通知汇总") {
			t.Fatalf("非微信通道不应被改成合并摘要：第 %d 条 %q", i+1, msg.Text)
		}
	}
	if got := weixinStub.SentMessages(); len(got) != 6 {
		t.Fatalf("其它渠道的巡检通知不应推到微信通道：%+v", got[6:])
	}

	// 兜底确认：主聊天镜像事件使用的事件源表仍可读，且本轮未产生任何对生产环境的副作用。
	var pending int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM remote_channel_undelivered_notices
		WHERE workspace_id = $1 AND channel_id = $2 AND status = 'waiting'
	`, workspaceID, weixinChID).Scan(&pending); err != nil {
		t.Fatalf("count waiting notices: %v", err)
	}
	if pending != 0 {
		t.Fatalf("本轮结束后不应残留等待重试记录：%d", pending)
	}
}
