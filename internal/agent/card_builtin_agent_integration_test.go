package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/agentartifact"
	"github.com/uvwt/CycleDock/internal/agentsession"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
)

func TestDispatcherCardBuiltInAgentSwitch_WakeGuardAndTools(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Card Switch Runtime Workspace")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Switch Project", "")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Alice")
	if err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	modelHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		replyArgs, _ := json.Marshal(map[string]any{
			"type":            "text",
			"content":         "内置代理已完成处理",
			"end_turn":        true,
			"idempotency_key": "card-switch-reply-" + uuid.NewString(),
		})
		writeModelResponse(t, w, "", []modelclient.ToolCall{{
			ID:   "reply-1",
			Type: "function",
			Function: modelclient.ToolFunction{
				Name:      "reply_message",
				Arguments: string(replyArgs),
			},
		}})
	}))
	defer modelHTTP.Close()

	settings, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelHTTP.URL, "test-model"))
	if err != nil {
		t.Fatal(err)
	}

	// 卡片 A 关闭内置开关，卡片 B 保持开启。
	cardA, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID, "外部接手卡 A", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.SetCardBuiltInAgentEnabled(ctx, workspace.ID, cardA.ID, false); err != nil {
		t.Fatal(err)
	}
	cardB, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID, "内置执行卡 B", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := dataStore.CreateHumanTurn(ctx, workspace.ID, cardA.ID, human.ID, "A 留给外部客户端", "disp-a-1", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CreateHumanTurn(ctx, workspace.ID, cardB.ID, human.ID, "B 交给内置代理", "disp-b-1", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}

	dispatcher := NewDispatcher(dataStore, modelclient.New(), nil, DispatcherConfig{
		PollInterval:     2 * time.Second,
		MaintenanceEvery: 2 * time.Second,
		SessionService:   agentsession.NewPostgresService(pool),
		ArtifactService:  agentartifact.NewPostgresService(pool),
	})
	dataStore.SetWorkReadyNotifier(dispatcher.Wake)

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = dispatcher.Run(runCtx)
	}()
	dispatcher.Wake()

	// 等待 B 卡被完成，确认 A 卡仍处于 pending 且未被内置认领。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		pendingB, err := dataStore.ListPendingTurns(ctx, workspace.ID, cardB.ID)
		if err != nil {
			t.Fatal(err)
		}
		curB, err := dataStore.CurrentAttemptView(ctx, workspace.ID, cardB.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(pendingB) == 0 && curB == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	pendingA, err := dataStore.ListPendingTurns(ctx, workspace.ID, cardA.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pendingA) != 1 {
		t.Fatalf("expected card A to keep 1 pending turn while disabled, got %d", len(pendingA))
	}

	// 将卡片 A 从关闭切回开启：不依赖长 poll 间隔，SetCardBuiltInAgentEnabled 必须立即唤醒 Dispatcher 并完成 A 卡。
	if _, err := dataStore.SetCardBuiltInAgentEnabled(ctx, workspace.ID, cardA.ID, true); err != nil {
		t.Fatal(err)
	}
	wakeDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(wakeDeadline) {
		pendingA, err = dataStore.ListPendingTurns(ctx, workspace.ID, cardA.ID)
		if err != nil {
			t.Fatal(err)
		}
		curA, err := dataStore.CurrentAttemptView(ctx, workspace.ID, cardA.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(pendingA) == 0 && curA == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancel()
	<-done

	if len(pendingA) != 0 {
		t.Fatalf("expected card A pending turn to be claimed immediately on re-enable, remaining=%d", len(pendingA))
	}

	// 验证 Runner.RunAttempt 兜底守卫：若认领后执行前单卡被关闭，应返回 ErrCardBuiltInAgentDisabled。
	cardC, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID, "Runner 守卫卡 C", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CreateHumanTurn(ctx, workspace.ID, cardC.ID, human.ID, "守卫测试", "runner-guard-c", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	claimC, err := dataStore.ClaimNextBuiltInAttempt(ctx, 2, time.Now().UTC(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.SetCardBuiltInAgentEnabled(ctx, workspace.ID, cardC.ID, false); err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(dataStore, modelclient.New(), nil, RunnerConfig{
		SessionService:  agentsession.NewPostgresService(pool),
		ArtifactService: agentartifact.NewPostgresService(pool),
	})
	runErr := runner.RunAttempt(ctx, *claimC)
	if !errors.Is(runErr, ErrCardBuiltInAgentDisabled) {
		t.Fatalf("RunAttempt err=%v, want ErrCardBuiltInAgentDisabled", runErr)
	}
	if msg := publicRunError(runErr); msg != "Built-in Cycle Agent is disabled for this card." {
		t.Fatalf("publicRunError=%q, want card-disabled message", msg)
	}
	if err := dataStore.FinishAttempt(ctx, workspace.ID, cardC.ID, claimC.Attempt.ID, domain.AttemptStatusFailed, publicRunError(runErr), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	// 验证内置工具 cycledock_generate_work / cycledock_update_card / cycledock_list_cards 支持 builtin_agent_enabled。
	discCard, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CreateHumanTurn(ctx, workspace.ID, discCard.ID, human.ID, "派生一张外部卡并检查列表", "tool-switch-1", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	var toolStep atomic.Int32
	var generatedCardID string
	toolModelHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body modelRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch toolStep.Add(1) {
		case 1:
			writeModelResponse(t, w, "", []modelclient.ToolCall{replyCall("direction-1", "direction-1", "我先创建任务并检查配置。", false)})
		case 2:
			genArgs, _ := json.Marshal(map[string]any{
				"kind":                  "todo",
				"title":                 "外部执行任务",
				"description":           "交由外部客户端处理",
				"builtin_agent_enabled": false,
				"auto_start":            false,
				"idempotency_key":       "gen-ext-todo-1",
			})
			writeModelResponse(t, w, "", []modelclient.ToolCall{{
				ID:   "call-gen",
				Type: "function",
				Function: modelclient.ToolFunction{
					Name:      "cycledock_generate_work",
					Arguments: string(genArgs),
				},
			}})
		case 3:
			// 从上一轮工具结果取出刚生成的 card_id，并验证 cycledock_list_cards 返回 builtin_agent_enabled=false。
			for _, msg := range body.Messages {
				if msg.Role == "tool" && msg.ToolCallID == "call-gen" {
					var payload map[string]any
					if err := json.Unmarshal([]byte(msg.Content), &payload); err == nil {
						if id, ok := payload["card_id"].(string); ok {
							generatedCardID = id
						}
						if enabled, ok := payload["builtin_agent_enabled"].(bool); !ok || enabled {
							t.Errorf("cycledock_generate_work returned builtin_agent_enabled=%v, want false", payload["builtin_agent_enabled"])
						}
					}
				}
			}
			listArgs, _ := json.Marshal(map[string]any{"scope": "project", "kind": "todo"})
			updArgs, _ := json.Marshal(map[string]any{
				"card_id":               generatedCardID,
				"builtin_agent_enabled": true,
			})
			writeModelResponse(t, w, "", []modelclient.ToolCall{
				{
					ID:   "call-list",
					Type: "function",
					Function: modelclient.ToolFunction{
						Name:      "cycledock_list_cards",
						Arguments: string(listArgs),
					},
				},
				{
					ID:   "call-upd",
					Type: "function",
					Function: modelclient.ToolFunction{
						Name:      "cycledock_update_card",
						Arguments: string(updArgs),
					},
				},
			})
		default:
			replyArgs, _ := json.Marshal(map[string]any{
				"type":            "text",
				"content":         "已完成卡片派生与开关切换",
				"end_turn":        true,
				"idempotency_key": "tool-switch-done",
			})
			writeModelResponse(t, w, "", []modelclient.ToolCall{{
				ID:   "call-reply",
				Type: "function",
				Function: modelclient.ToolFunction{
					Name:      "reply_message",
					Arguments: string(replyArgs),
				},
			}})
		}
	}))
	defer toolModelHTTP.Close()

	if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(toolModelHTTP.URL, "test-model")); err != nil {
		t.Fatal(err)
	}
	discClaim, err := dataStore.ClaimNextBuiltInAttempt(ctx, 2, time.Now().UTC(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.RunAttempt(ctx, *discClaim); err != nil {
		t.Fatalf("RunAttempt tool test: %v", err)
	}
	if err := dataStore.CompleteAttempt(ctx, workspace.ID, discCard.ID, discClaim.Attempt.ID, settings.SourceID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if generatedCardID == "" {
		t.Fatalf("expected generatedCardID from cycledock_generate_work")
	}
	parsedGenID, err := uuid.Parse(generatedCardID)
	if err != nil {
		t.Fatal(err)
	}
	genCard, err := dataStore.GetCard(ctx, workspace.ID, parsedGenID)
	if err != nil {
		t.Fatal(err)
	}
	if !genCard.BuiltinAgentEnabled {
		t.Fatalf("expected cycledock_update_card to flip builtin_agent_enabled back to true")
	}
}
