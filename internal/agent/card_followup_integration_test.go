package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/agentsession"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/realtime"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/trigger"
)

// 端到端验证「回执后跟进」真实自动再唤醒链路：
// Review 回调 → 模型只回一句普通气泡就结束（被系统自动跟催）
// → 跟催轮次里登记 watch_event 并交代等待 → 真实 Webhook 唤醒
// → 核实结案。全程走真实 Runner、真实 PostgreSQL 与真实排队/唤醒链路。
func TestBuiltInFollowup_PlainReplyGetsNudgedThenWaitAndSettlesAfterWebhookWakeup(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Followup Workspace")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Project", "")
	if err != nil {
		t.Fatal(err)
	}
	mainChat, _, err := dataStore.EnsureMainDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}
	todoCard, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID, "合入子任务", "完成后合入 main", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}

	var step atomic.Int32
	matchKey := "github:uvwt/cycledock:pr:77:ci_completed"
	modelHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var body modelRequest
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Errorf("decode model request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if !requestIncludesTool(body, "reply_message") {
			t.Errorf("expected reply_message in built-in tool list")
		}
		w.Header().Set("Content-Type", "application/json")
		switch step.Add(1) {
		case 1:
			// 第 1 回合：子任务 Review 回调。模型只回一句普通气泡就结束，没有交代后续。
			writeModelResponse(t, w, "", []modelclient.ToolCall{{
				ID: "callback-reply", Type: "function",
				Function: modelclient.ToolFunction{
					Name: "reply_message",
					Arguments: `{"type":"text","content":"子任务已进入待验收，麻烦看一下。",` +
						`"end_turn":true,"idempotency_key":"followup-e2e-callback-reply"}`,
				},
			}})
		case 2:
			// 第 2 回合：系统自动跟催。模型这次登记 watch_event 并交代等待。
			rawMessages, _ := json.Marshal(body.Messages)
			if !strings.Contains(string(rawMessages), "后续跟进核查") {
				t.Errorf("expected nudge turn content in model context")
			}
			watchArgs, _ := json.Marshal(map[string]any{
				"match_key":       matchKey,
				"note":            "PR #77 CI 完成后继续合入",
				"timeout_minutes": 45,
				"idempotency_key": "followup-e2e-watch-pr-77",
			})
			writeModelResponse(t, w, "", []modelclient.ToolCall{
				{
					ID: "watch-77", Type: "function",
					Function: modelclient.ToolFunction{Name: "cycledock_watch_event", Arguments: string(watchArgs)},
				},
				{
					ID: "waiting-reply", Type: "function",
					Function: modelclient.ToolFunction{
						Name: "reply_message",
						Arguments: `{"type":"text","content":"已登记等待 PR #77 的 CI，全绿后我继续合入。",` +
							`"end_turn":true,"idempotency_key":"followup-e2e-waiting-reply",` +
							`"followup":{"state":"waiting","source_card_id":"` + todoCard.ID.String() + `",` +
							`"waiting_for":"PR #77 的 CI","next_step":"CI 全绿后合入 main","owner":"assistant"}}`,
					},
				},
			})
		case 3:
			// 第 3 回合：CI 完成的 Webhook 唤醒轮次。模型给出带可核实证据的结案。
			writeModelResponse(t, w, "", []modelclient.ToolCall{{
				ID: "settled-reply", Type: "function",
				Function: modelclient.ToolFunction{
					Name: "reply_message",
					Arguments: `{"type":"text","content":"CI 已通过，子任务仍在待验收，我这边没有其他待办了。",` +
						`"end_turn":true,"idempotency_key":"followup-e2e-settled-reply",` +
						`"followup":{"state":"settled","source_card_id":"` + todoCard.ID.String() + `",` +
						`"evidence":[{"kind":"card_state","ref":"` + todoCard.ID.String() + `:review"}]}}`,
				},
			}})
		default:
			t.Errorf("unexpected model step %d", step.Load())
			writeModelResponse(t, w, "unexpected", nil)
		}
	}))
	defer modelHTTP.Close()

	settings, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelHTTP.URL, "followup-e2e-model"))
	if err != nil {
		t.Fatal(err)
	}
	if err := dataStore.MoveTodo(ctx, workspace.ID, todoCard.ID, settings.SourceID, domain.TodoStateWorking); err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(dataStore, modelclient.New(), nil, RunnerConfig{
		SessionService: agentsession.NewPostgresService(pool),
		Live:           realtime.NewHub(),
	})

	// 子任务确认进入 Review：系统自动向主聊天入队 Review 回调并登记跟进项。
	confirmed, err := dataStore.ConfirmCard(ctx, store.ConfirmCardParams{
		WorkspaceID: workspace.ID, CardID: todoCard.ID, SourceID: settings.SourceID,
		Content: "verified", IdempotencyKey: "followup-e2e-review",
	})
	if err != nil || !confirmed.MovedToReview {
		t.Fatalf("confirm=%+v err=%v", confirmed, err)
	}
	followups, err := dataStore.ListCardFollowups(ctx, workspace.ID, todoCard.ID)
	if err != nil || len(followups) != 1 {
		t.Fatalf("followups=%+v err=%v", followups, err)
	}
	followupID := followups[0].ID

	// 第 1 回合：真实 Runner 跑完回调回合，模型只回一句普通气泡。
	claim1, err := dataStore.ClaimNextTurnAttempt(ctx, workspace.ID, settings.SourceID, time.Now().UTC(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.RunAttempt(ctx, *claim1); err != nil {
		t.Fatalf("run callback attempt: %v", err)
	}
	followups, _ = dataStore.ListCardFollowups(ctx, workspace.ID, todoCard.ID)
	if followups[0].Status != "open" {
		t.Fatalf("plain one-line reply must not settle followup: %+v", followups[0])
	}
	if keys := cardFollowupTurns(t, pool, mainChat.ID); len(keys) != 0 {
		t.Fatalf("no nudge expected yet: %v", keys)
	}

	// 到期核查：系统自动把主聊天叫回来催办。
	if processed, err := dataStore.ProcessDueCardFollowups(ctx, workspace.ID, time.Now().UTC().Add(10*time.Minute), 10); err != nil || processed != 1 {
		t.Fatalf("process due=%d err=%v, want 1", processed, err)
	}
	nudgeTurns := cardFollowupTurns(t, pool, mainChat.ID)
	if len(nudgeTurns) != 1 || nudgeTurns[0] != "card-followup:"+followupID.String()+":check:1" {
		t.Fatalf("nudge turns=%v", nudgeTurns)
	}

	// 第 2 回合：真实 Runner 跑跟催轮次，模型登记 watch_event 并交代 waiting。
	claim2, err := dataStore.ClaimNextTurnAttempt(ctx, workspace.ID, settings.SourceID, time.Now().UTC(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.RunAttempt(ctx, *claim2); err != nil {
		t.Fatalf("run nudge attempt: %v", err)
	}
	followups, _ = dataStore.ListCardFollowups(ctx, workspace.ID, todoCard.ID)
	if followups[0].Status != "waiting" || !followups[0].WatcherID.Valid {
		t.Fatalf("waiting followup=%+v", followups[0])
	}
	if followups[0].WaitingFor != "PR #77 的 CI" {
		t.Fatalf("waiting_for=%q", followups[0].WaitingFor)
	}
	watcherID := followups[0].WatcherID.UUID

	// 真实 Webhook 投递命中主聊天上 armed 的 watcher，自动入队唤醒轮次。
	if err := dataStore.ConfigureTriggerEncryption(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dataStore.ConfigureTriggerEncryption("") })
	trig, _, err := dataStore.CreateTrigger(ctx, workspace.ID, human.ID, store.CreateTriggerInput{
		Name: "GitHub CI", Provider: domain.TriggerProviderGitHub,
		RoutingMode: domain.TriggerRoutingMatchWatchers,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := dataStore.ProcessVerifiedWebhookDelivery(ctx, trig, trigger.ParsedEvent{
		Provider:   domain.TriggerProviderGitHub,
		DeliveryID: "delivery-" + uuid.NewString(),
		EventType:  "workflow_run",
		Action:     "completed",
		Conclusion: "success",
		Repository: "uvwt/CycleDock",
		Summary:    "CI passed",
		MatchKeys:  []string{matchKey},
	}, time.Now().UTC().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.WokenCardIDs) != 1 || res.WokenCardIDs[0] != mainChat.ID {
		t.Fatalf("woken cards=%v, want main chat", res.WokenCardIDs)
	}
	watchers, err := dataStore.ListCardWatchers(ctx, workspace.ID, mainChat.ID, false, 10)
	if err != nil {
		t.Fatal(err)
	}
	foundTriggered := false
	for _, w := range watchers {
		if w.ID == watcherID && w.Status == domain.WatcherStatusTriggered {
			foundTriggered = true
		}
	}
	if !foundTriggered {
		t.Fatalf("expected watcher %s triggered, got %+v", watcherID, watchers)
	}

	// 第 3 回合：真实 Runner 跑唤醒轮次，模型给可核实证据结案。
	claim3, err := dataStore.ClaimNextTurnAttempt(ctx, workspace.ID, settings.SourceID, time.Now().UTC(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.RunAttempt(ctx, *claim3); err != nil {
		t.Fatalf("run wakeup attempt: %v", err)
	}
	followups, _ = dataStore.ListCardFollowups(ctx, workspace.ID, todoCard.ID)
	if followups[0].Status != "settled" || followups[0].ResolvedAt == nil {
		t.Fatalf("settled followup=%+v", followups[0])
	}
	if !strings.Contains(followups[0].Note, "已核实") {
		t.Fatalf("resolved note=%q", followups[0].Note)
	}
	// 结案后不再有任何新的跟催轮次。
	if processed, err := dataStore.ProcessDueCardFollowups(ctx, workspace.ID, time.Now().UTC().Add(48*time.Hour), 10); err != nil || processed != 0 {
		t.Fatalf("settled followup must not be nudged: processed=%d err=%v", processed, err)
	}
	if got := cardFollowupTurns(t, pool, mainChat.ID); len(got) != 1 {
		t.Fatalf("unexpected extra followup turns: %v", got)
	}
}

func cardFollowupTurns(t *testing.T, pool *sqldb.DB, cardID uuid.UUID) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT idempotency_key FROM card_turns
		WHERE card_id=$1 AND idempotency_key LIKE 'card-followup:%'
		ORDER BY sequence ASC
	`, cardID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return keys
}
