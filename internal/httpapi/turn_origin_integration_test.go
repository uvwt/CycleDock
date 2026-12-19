package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/uvwt/CycleDock/internal/auth"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/trigger"
)

func TestTurnOrigins(t *testing.T) {
	handler, pool, s := newHTTPIntegration(t)
	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]string{"password": httpIntegrationPassword}, nil, nil)
	cookie := responseCookie(t, login, sessionCookieName)
	var me identityResponse
	decodeRecorder(t, login, &me)
	ctx := context.Background()
	ws, human := uuid.MustParse(me.Workspace.ID), uuid.MustParse(me.Source.ID)
	project, err := s.CreateProject(ctx, ws, "验收演示", "")
	if err != nil {
		t.Fatal(err)
	}
	main, _, err := s.EnsureMainDiscussion(ctx, ws, project.ID, human)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := s.CreateSource(ctx, ws, domain.SourceKindCycleAgent, "Cycle Agent")
	if err != nil {
		t.Fatal(err)
	}
	todo, err := s.CreateTodoCard(ctx, ws, project.ID, human, "修复移动端搜索框", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.MoveTodo(ctx, ws, todo.ID, agent.ID, domain.TodoStateWorking); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/cards/" + main.ID.String()
	get := func(path string, into any) {
		t.Helper()
		res := doJSON(t, handler, http.MethodGet, path, nil, cookie, nil)
		if res.Code != 200 {
			t.Fatalf("%s: %d %s", path, res.Code, res.Body.String())
		}
		decodeRecorder(t, res, into)
	}
	now := time.Now().UTC().Add(time.Second)
	run := func(kind, reply string, followup *store.ReplyFollowup) store.AttemptClaim {
		t.Helper()
		claim, err := s.ClaimNextTurnAttempt(ctx, ws, agent.ID, now, time.Minute)
		if err != nil || claim == nil {
			t.Fatalf("claim %s: %v", kind, err)
		}
		var detail cardDetailResponse
		get(base, &detail)
		if detail.CurrentAttempt == nil || detail.CurrentAttempt.Origin == nil {
			t.Fatalf("missing current origin %s", kind)
		}
		origin := detail.CurrentAttempt.Origin
		var raw string
		if err := pool.QueryRow(ctx, `SELECT content FROM card_turns WHERE workspace_id=$1 AND card_id=$2 AND id=$3`, ws, main.ID, claim.Turn.ID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		if !origin.CreatedAt.Equal(claim.Turn.CreatedAt) || origin.Source != claim.Turn.Source {
			t.Fatal("wrong turn metadata")
		}
		if kind == "human" {
			if origin.Source != "human" || origin.Content != "" || origin.Kind != "" {
				t.Fatal("human misclassified")
			}
		} else {
			if origin.Kind != kind || origin.CardID != todo.ID.String() || origin.CardTitle != todo.Title || origin.Content != raw || strings.Contains(raw, "reply_message") {
				t.Fatalf("%s: unexpected trigger %+v", kind, origin)
			}
			loaded, err := s.LoadAgentCardContext(ctx, ws, claim.Attempt.ID, agent.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(loaded.TurnContent, raw) || strings.Count(loaded.TurnContent, "reply_message") != 1 {
				t.Fatalf("missing/duplicate internal instructions for %s", kind)
			}
		}
		if kind == "review" {
			if _, _, err := s.PublishReply(ctx, store.PublishReplyParams{WorkspaceID: ws, CardID: main.ID, AttemptID: claim.Attempt.ID, RunnerSourceID: agent.ID, Message: store.ReplyMessage{Type: "text", Content: "子任务已进入待验收。"}, IdempotencyKey: "review-first"}); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := s.PublishReply(ctx, store.PublishReplyParams{WorkspaceID: ws, CardID: main.ID, AttemptID: claim.Attempt.ID, RunnerSourceID: agent.ID, Message: store.ReplyMessage{Type: "text", Content: reply, EndTurn: true, Followup: followup}, IdempotencyKey: kind + "-last"}); err != nil {
			t.Fatal(err)
		}
		if err := s.CompleteAttempt(ctx, ws, main.ID, claim.Attempt.ID, agent.ID, now.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		var trace traceOverviewResponse
		get(base+"/attempts/"+claim.Attempt.ID.String()+"/trace", &trace)
		if trace.Origin == nil || *trace.Origin != *origin {
			t.Fatalf("trace mismatch for %s", kind)
		}
		now = now.Add(2 * time.Second)
		return *claim
	}
	if _, err := s.SubmitSessionComment(ctx, store.SubmitSessionCommentParams{WorkspaceID: ws, CardID: main.ID, AuthorSourceID: human, Content: "子任务终态回调：搜索框修好了吗？", DispatchMode: domain.DispatchModeEnqueue, IdempotencyKey: "ordinary-comment"}); err != nil {
		t.Fatal(err)
	}
	run("human", "还在测试，有结果我会告诉你。", nil)
	moved, err := s.ConfirmCard(ctx, store.ConfirmCardParams{WorkspaceID: ws, CardID: todo.ID, SourceID: agent.ID, Content: "测试通过", IdempotencyKey: "review"})
	if err != nil || !moved.MovedToReview {
		t.Fatalf("review: %v", err)
	}
	step := "复查移动端搜索框的输入、清空和键盘收起。\n<img src=x onerror=alert(1)> [示例](https://example.org)\n" + strings.Repeat("核对窄屏布局与长标题换行。\n", 9)
	review := run("review", "我会再核对一次手机上的显示效果。", &store.ReplyFollowup{State: "in_progress", NextStep: step})
	if n, err := s.ProcessDueCardFollowups(ctx, ws, now.Add(time.Hour), 10); err != nil || n != 1 {
		t.Fatalf("check count=%d err=%v", n, err)
	}
	check := run("followup", "手机上已复查，搜索框没有遮挡。", nil)
	var page cardTimelineResponse
	get(base+"/timeline?limit=1", &page)
	if len(page.AttemptHistory) != 1 || page.AttemptHistory[0].Origin == nil || !strings.Contains(page.AttemptHistory[0].Origin.Content, strings.TrimSpace(step)) {
		t.Fatal("paged trigger lost long followup")
	}
	var detail cardDetailResponse
	get(base+"?all=true", &detail)
	if len(detail.AttemptHistory) != 3 {
		t.Fatalf("history length %d", len(detail.AttemptHistory))
	}
	for _, scope := range [][2]uuid.UUID{{uuid.New(), main.ID}, {ws, todo.ID}} {
		got, err := s.TurnOrigins(ctx, scope[0], scope[1], []uuid.UUID{review.Turn.ID, check.Turn.ID})
		if err != nil || len(got) != 0 {
			t.Fatalf("out of scope: %v %v", got, err)
		}
	}
	path := "/attempts/" + review.Attempt.ID.String() + "/trace"
	if res := doJSON(t, handler, http.MethodGet, "/api/v1/cards/"+todo.ID.String()+path, nil, cookie, nil); res.Code != 404 {
		t.Fatalf("wrong card: %d", res.Code)
	}
	if res := doJSON(t, handler, http.MethodGet, base+path, nil, nil, nil); res.Code != 401 {
		t.Fatalf("anonymous: %d", res.Code)
	}
	member := httptest.NewRequest(http.MethodGet, base+path, nil).WithContext(context.WithValue(ctx, identityContextKey{}, auth.Identity{WorkspaceID: ws, Role: "member"}))
	api := &API{store: s}
	rec := httptest.NewRecorder()
	api.getAttemptTrace(rec, member)
	if rec.Code != 403 {
		t.Fatalf("member trace: %d", rec.Code)
	}
	a := attemptResponse{TurnID: review.Turn.ID.String()}
	if err := api.attachTurnOrigins(member, main.ID, nil, &a); err != nil || a.Origin != nil {
		t.Fatal("member got origin")
	}
}

func TestTraceHidesInternalParts(t *testing.T) {
	raw := []byte(`{"content":{"parts":[{"text":"private-input"},{"thought":true,"text":"private-thought"},{"thoughtSignature":"private-signature"},{"functionCall":{"name":"lookup","args":{"token":"private-key"}}},{"functionResponse":{"name":"lookup","response":{"ok":true}}}]},"actions":{"stateDelta":{"x":"private"},"compaction":{"compactedContent":{"parts":[{"thought":true,"text":"private"},{"text":"summary"}]}}}}`)
	for _, include := range []bool{true, false} {
		body, err := json.Marshal(visibleTracePayload(raw, include))
		if err != nil {
			t.Fatal(err)
		}
		text := string(body)
		if strings.Contains(text, "private") || !strings.Contains(text, "summary") || strings.Contains(text, "functionCall") != include || strings.Contains(text, "functionResponse") != include {
			t.Fatalf("unexpected trace: %s", text)
		}
	}
}

// 事件类触发的「本轮触发」要有可读摘要：自唤醒用登记的回查事项，超时用匹配键，
// Webhook 用投递记录；确实没有可用字段时不留空壳字段。
func TestTurnOriginTriggerSummaries(t *testing.T) {
	handler, _, s := newHTTPIntegration(t)
	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]string{"password": httpIntegrationPassword}, nil, nil)
	var me identityResponse
	decodeRecorder(t, login, &me)
	ctx := context.Background()
	ws, human := uuid.MustParse(me.Workspace.ID), uuid.MustParse(me.Source.ID)
	project, err := s.CreateProject(ctx, ws, "触发摘要验收", "")
	if err != nil {
		t.Fatal(err)
	}
	main, _, err := s.EnsureMainDiscussion(ctx, ws, project.ID, human)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := s.CreateSource(ctx, ws, domain.SourceKindCycleAgent, "Cycle Agent")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(time.Minute)

	origin := func(turnID uuid.UUID) store.TurnOrigin {
		t.Helper()
		got, err := s.TurnOrigins(ctx, ws, main.ID, []uuid.UUID{turnID})
		if err != nil {
			t.Fatal(err)
		}
		if got[turnID] == nil {
			t.Fatalf("missing origin for turn %s", turnID)
		}
		return *got[turnID]
	}
	runTurn := func(turnID uuid.UUID) {
		t.Helper()
		claim, err := s.ClaimNextTurnAttempt(ctx, ws, agent.ID, now, time.Minute)
		if err != nil || claim == nil {
			t.Fatalf("claim %s: %v", turnID, err)
		}
		if claim.Turn.ID != turnID {
			t.Fatalf("claimed %s, want %s", claim.Turn.ID, turnID)
		}
		if err := s.CompleteAttempt(ctx, ws, main.ID, claim.Attempt.ID, agent.ID, now.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		now = now.Add(5 * time.Second)
	}
	dueTurn := func() uuid.UUID {
		t.Helper()
		turns, err := s.ProcessDueCardWatchers(ctx, ws, now.Add(time.Minute), 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(turns) != 1 {
			t.Fatalf("due watcher turns = %d, want 1", len(turns))
		}
		return turns[0]
	}

	// 1. 延时自唤醒：摘要用登记时的回查事项。
	if _, err := s.CreateCardWatcher(ctx, store.CreateCardWatcherParams{
		WorkspaceID:       ws,
		CardID:            main.ID,
		Kind:              domain.WatcherKindWakeup,
		Note:              "复查 PR #176 的 CI 结果",
		DispatchMode:      domain.DispatchModeEnqueue,
		ExpiresAt:         now.Add(time.Second),
		CreatedBySourceID: uuid.NullUUID{UUID: agent.ID, Valid: true},
		IdempotencyKey:    "watch-wakeup-summary",
	}); err != nil {
		t.Fatal(err)
	}
	wakeupTurn := dueTurn()
	runTurn(wakeupTurn)
	wakeup := origin(wakeupTurn)
	if wakeup.Kind != "wakeup" || !wakeup.Summary || wakeup.Content != "延时自唤醒：复查 PR #176 的 CI 结果" {
		t.Fatalf("wakeup origin = %+v", wakeup)
	}

	// 2. 等待事件超时：摘要把匹配键翻成短描述，并带上登记时的等待说明。
	matchKey := "github:uvwt/cycledock:pr:176:ci_completed"
	if _, err := s.CreateCardWatcher(ctx, store.CreateCardWatcherParams{
		WorkspaceID:       ws,
		CardID:            main.ID,
		Kind:              domain.WatcherKindEvent,
		MatchKey:          matchKey,
		Note:              "等 PR #176 CI",
		DispatchMode:      domain.DispatchModeEnqueue,
		ExpiresAt:         now.Add(time.Second),
		CreatedBySourceID: uuid.NullUUID{UUID: agent.ID, Valid: true},
		IdempotencyKey:    "watch-timeout-summary",
	}); err != nil {
		t.Fatal(err)
	}
	timeoutTurn := dueTurn()
	runTurn(timeoutTurn)
	timeout := origin(timeoutTurn)
	if timeout.Kind != "timeout" || !timeout.Summary || timeout.Content != "等待事件超时：GitHub uvwt/cycledock PR #176 CI 完成；等待事项：等 PR #176 CI" {
		t.Fatalf("timeout origin = %+v", timeout)
	}

	// 3. Webhook 唤醒：摘要来自投递记录的事件类型、动作与载荷摘要，不搬原始信封。
	if _, err := s.CreateCardWatcher(ctx, store.CreateCardWatcherParams{
		WorkspaceID:       ws,
		CardID:            main.ID,
		Kind:              domain.WatcherKindEvent,
		MatchKey:          matchKey,
		Note:              "等 CI 结果",
		DispatchMode:      domain.DispatchModeEnqueue,
		ExpiresAt:         now.Add(time.Hour),
		CreatedBySourceID: uuid.NullUUID{UUID: agent.ID, Valid: true},
		IdempotencyKey:    "watch-webhook-summary",
	}); err != nil {
		t.Fatal(err)
	}
	trig, _, err := s.CreateTrigger(ctx, ws, human, store.CreateTriggerInput{
		Name:        "GitHub CI",
		Provider:    domain.TriggerProviderGitHub,
		RoutingMode: domain.TriggerRoutingMatchWatchers,
	})
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := s.ProcessVerifiedWebhookDelivery(ctx, trig, trigger.ParsedEvent{
		Provider:   domain.TriggerProviderGitHub,
		DeliveryID: "delivery-summary-1",
		EventType:  "workflow_run",
		Action:     "completed",
		Summary:    "CI 通过",
		MatchKeys:  []string{matchKey},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(delivery.Delivery.TriggeredWatcherTurnIDs) != 1 {
		t.Fatalf("watcher turns = %v, want 1", delivery.Delivery.TriggeredWatcherTurnIDs)
	}
	webhookTurn := delivery.Delivery.TriggeredWatcherTurnIDs[0]
	runTurn(webhookTurn)
	webhook := origin(webhookTurn)
	if webhook.Kind != "webhook" || !webhook.Summary || webhook.Content != "GitHub 事件：workflow_run/completed；CI 通过；等待事项：等 CI 结果" {
		t.Fatalf("webhook origin = %+v", webhook)
	}
	for _, raw := range []string{"webhook_secret", "request_hash", "<untrusted", "event="} {
		if strings.Contains(webhook.Content, raw) {
			t.Fatalf("raw envelope leaked into summary: %q", webhook.Content)
		}
	}

	// 4. 取不到任何可用字段时只保留类别，content/card 字段不残留空壳值。
	direct, _, err := s.CreateTrigger(ctx, ws, human, store.CreateTriggerInput{
		Name:            "静默投递",
		Provider:        domain.TriggerProviderGitHub,
		RoutingMode:     domain.TriggerRoutingFixedCard,
		TargetCardID:    uuid.NullUUID{UUID: main.ID, Valid: true},
		TargetProjectID: uuid.NullUUID{UUID: project.ID, Valid: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	quiet, err := s.ProcessVerifiedWebhookDelivery(ctx, direct, trigger.ParsedEvent{
		Provider:   domain.TriggerProviderGitHub,
		DeliveryID: "delivery-summary-quiet",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !quiet.Delivery.TriggeredTurnID.Valid {
		t.Fatalf("quiet delivery did not create a turn: %+v", quiet.Delivery)
	}
	quietTurn := quiet.Delivery.TriggeredTurnID.UUID
	runTurn(quietTurn)
	got := origin(quietTurn)
	if got.Kind != "webhook" || got.Content != "" || got.CardID != "" || got.Summary {
		t.Fatalf("empty trigger origin should stay shell-free: %+v", got)
	}
}
