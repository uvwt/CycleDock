package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"github.com/uvwt/CycleDock/internal/agentsession"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
)

func TestInspectCardSessionTool(t *testing.T) {
	// 验证 buildADKTools 仅对 Discussion 卡片挂载 cycledock_inspect_card_session
	discTools, err := buildADKTools(attemptToolRuntime{
		context: store.AgentCardContext{CardKind: domain.CardKindDiscussion},
	})
	if err != nil {
		t.Fatal(err)
	}
	var discInspectFound bool
	for _, tool := range discTools {
		if tool.Name() == "cycledock_inspect_card_session" {
			discInspectFound = true
			break
		}
	}
	if !discInspectFound {
		t.Fatalf("expected cycledock_inspect_card_session in discussion card internal tools")
	}

	// 验证 Todo / Ongoing 卡片不挂载 cycledock_inspect_card_session
	todoTools, err := buildADKTools(attemptToolRuntime{
		context: store.AgentCardContext{CardKind: domain.CardKindTodo},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range todoTools {
		if tool.Name() == "cycledock_inspect_card_session" {
			t.Fatalf("cycledock_inspect_card_session must not be mounted on todo cards")
		}
	}

	ongoingTools, err := buildADKTools(attemptToolRuntime{
		context: store.AgentCardContext{CardKind: domain.CardKindOngoing},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range ongoingTools {
		if tool.Name() == "cycledock_inspect_card_session" {
			t.Fatalf("cycledock_inspect_card_session must not be mounted on ongoing cards")
		}
	}

	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Inspect Session Workspace")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Test Human")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Inspect Project", "")
	if err != nil {
		t.Fatal(err)
	}

	discussionCard, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}

	todoCard, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID, "Todo Card", "Testing inspect session", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}

	// Add timeline events to todoCard:
	// 1. Human message
	if _, err := dataStore.SubmitSessionComment(ctx, store.SubmitSessionCommentParams{
		WorkspaceID:    workspace.ID,
		CardID:         todoCard.ID,
		AuthorSourceID: human.ID,
		Content:        "Please implement the feature.",
		IdempotencyKey: "msg-1",
		DispatchMode:   domain.DispatchModeEnqueue,
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Cycle reply message (choice widget)
	agentSource, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindCycleAgent, "Cycle Agent")
	if err != nil {
		t.Fatal(err)
	}
	attemptClaim, err := dataStore.ClaimCardTurnAttempt(ctx, workspace.ID, todoCard.ID, agentSource.ID, time.Now().UTC(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = dataStore.PublishReply(ctx, store.PublishReplyParams{
		WorkspaceID:    workspace.ID,
		CardID:         todoCard.ID,
		AttemptID:      attemptClaim.Attempt.ID,
		RunnerSourceID: agentSource.ID,
		Message: store.ReplyMessage{
			Type:    "choice",
			Content: "Which mode do you prefer?",
			EndTurn: true,
			Widget: &store.ChoiceWidget{
				Question: "Select one:",
				Options: []store.ChoiceOption{
					{Value: "opt1", Label: "Option 1"},
					{Value: "opt2", Label: "Option 2"},
				},
			},
		},
		IdempotencyKey: "msg-2",
	})
	if err != nil {
		t.Fatal(err)
	}

	historySvc := agentsession.NewPostgresService(pool)
	runtime := attemptToolRuntime{
		store:          dataStore,
		historyService: historySvc,
		context: store.AgentCardContext{
			WorkspaceID: workspace.ID,
			CardID:      discussionCard.ID,
			CardKind:    domain.CardKindDiscussion,
		},
	}

	handler, err := runtime.internalHandler("cycledock_inspect_card_session")
	if err != nil {
		t.Fatal(err)
	}
	toolCtx := adkagent.NewStrictContextMock(ctx)

	t.Run("simple mode extracts visible bubbles correctly", func(t *testing.T) {
		resMap, err := handler(&toolCtx, map[string]any{
			"card_id": todoCard.ID.String(),
			"mode":    "simple",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resMap["card_id"] != todoCard.ID.String() {
			t.Errorf("expected card_id %s, got %v", todoCard.ID.String(), resMap["card_id"])
		}
		if resMap["mode"] != "simple" {
			t.Errorf("expected mode simple, got %v", resMap["mode"])
		}
		bubblesRaw, ok := resMap["bubbles"]
		if !ok {
			t.Fatalf("missing bubbles field: %+v", resMap)
		}
		// bubbles is a slice
		bubblesJSON, err := json.Marshal(bubblesRaw)
		if err != nil {
			t.Fatal(err)
		}
		var bubbles []struct {
			Author    string    `json:"author"`
			Content   string    `json:"content"`
			Timestamp time.Time `json:"timestamp"`
		}
		if err := json.Unmarshal(bubblesJSON, &bubbles); err != nil {
			t.Fatal(err)
		}
		if len(bubbles) != 2 {
			t.Fatalf("expected 2 bubbles, got %d: %+v", len(bubbles), bubbles)
		}
		if bubbles[0].Author != "Test Human" {
			t.Errorf("expected author 'Test Human', got %q", bubbles[0].Author)
		}
		if bubbles[0].Content != "Please implement the feature." {
			t.Errorf("expected content 'Please implement the feature.', got %q", bubbles[0].Content)
		}
		if bubbles[1].Author != "Cycle" {
			t.Errorf("expected author 'Cycle', got %q", bubbles[1].Author)
		}
		expectedChoiceContent := "Which mode do you prefer?\nSelect one:\n1. Option 1\n2. Option 2"
		if bubbles[1].Content != expectedChoiceContent {
			t.Errorf("expected choice content %q, got %q", expectedChoiceContent, bubbles[1].Content)
		}
	})

	t.Run("rejects discussion cards", func(t *testing.T) {
		_, err := handler(&toolCtx, map[string]any{
			"card_id": discussionCard.ID.String(),
			"mode":    "simple",
		})
		if err == nil {
			t.Fatal("expected error inspecting discussion card, got nil")
		}
	})

	t.Run("cross workspace card is not accessible", func(t *testing.T) {
		foreignWorkspace, err := dataStore.CreateWorkspace(ctx, "Foreign Workspace")
		if err != nil {
			t.Fatal(err)
		}
		foreignProject, err := dataStore.CreateProject(ctx, foreignWorkspace.ID, "Foreign Project", "")
		if err != nil {
			t.Fatal(err)
		}
		foreignHuman, err := dataStore.CreateSource(ctx, foreignWorkspace.ID, domain.SourceKindHuman, "Foreign Human")
		if err != nil {
			t.Fatal(err)
		}
		foreignCard, err := dataStore.CreateTodoCard(ctx, foreignWorkspace.ID, foreignProject.ID, foreignHuman.ID, "Foreign Card", "", uuid.NullUUID{}, 1)
		if err != nil {
			t.Fatal(err)
		}

		_, err = handler(&toolCtx, map[string]any{
			"card_id": foreignCard.ID.String(),
			"mode":    "simple",
		})
		if err == nil {
			t.Fatal("expected error inspecting foreign workspace card, got nil")
		}
	})

	t.Run("full mode supports backward sequence pagination and invocation/attempt filtering", func(t *testing.T) {
		appName, userID, sessionID := agentsession.Identity(workspace.ID, todoCard.ID)
		created, err := historySvc.Create(ctx, &session.CreateRequest{
			AppName: appName, UserID: userID, SessionID: sessionID,
		})
		if err != nil {
			t.Fatal(err)
		}
		base := time.Now().UTC().Add(-10 * time.Second).Truncate(time.Millisecond)
		for _, ev := range []*session.Event{
			{
				ID: "inspect-e1", InvocationID: "inv-inspect-1", Author: "cycle_agent", Timestamp: base,
				LLMResponse: model.LLMResponse{Content: genai.NewContentFromParts([]*genai.Part{
					genai.NewPartFromFunctionCall("check", map[string]any{"step": 1}),
				}, genai.RoleModel)},
			},
			{
				ID: "inspect-e2", InvocationID: "inv-inspect-1", Author: "cycle_agent", Timestamp: base.Add(time.Second),
				LLMResponse: model.LLMResponse{Content: genai.NewContentFromParts([]*genai.Part{
					genai.NewPartFromFunctionResponse("check", map[string]any{"ok": true}),
				}, genai.RoleUser)},
			},
			{
				ID: "inspect-e3", InvocationID: "inv-inspect-2", Author: "cycle_agent", Timestamp: base.Add(2 * time.Second),
				LLMResponse: model.LLMResponse{Content: genai.NewContentFromParts([]*genai.Part{
					genai.NewPartFromText("second invocation result"),
				}, genai.RoleModel)},
			},
		} {
			if err := historySvc.AppendEvent(ctx, created.Session, ev); err != nil {
				t.Fatalf("append event %s: %v", ev.ID, err)
			}
		}

		resMap, err := handler(&toolCtx, map[string]any{
			"card_id": todoCard.ID.String(),
			"mode":    "full",
			"limit":   2,
		})
		if err != nil {
			t.Fatalf("unexpected error in full mode: %v", err)
		}
		if resMap["mode"] != "full" || resMap["count"] != 2 || resMap["has_more"] != true {
			t.Fatalf("unexpected full page 1: %+v", resMap)
		}
		nextSeq, ok := resMap["next_before_sequence"].(int64)
		if !ok || nextSeq <= 0 {
			t.Fatalf("expected positive next_before_sequence, got %#v", resMap["next_before_sequence"])
		}

		resPage2, err := handler(&toolCtx, map[string]any{
			"card_id":         todoCard.ID.String(),
			"mode":            "full",
			"limit":           2,
			"before_sequence": float64(nextSeq),
		})
		if err != nil {
			t.Fatalf("unexpected error on full page 2: %v", err)
		}
		if resPage2["count"] != 1 || resPage2["has_more"] != false {
			t.Fatalf("unexpected full page 2: %+v", resPage2)
		}

		resByInv, err := handler(&toolCtx, map[string]any{
			"card_id":       todoCard.ID.String(),
			"mode":          "full",
			"invocation_id": "inv-inspect-1",
		})
		if err != nil {
			t.Fatalf("filter by invocation_id failed: %v", err)
		}
		if resByInv["count"] != 2 || resByInv["has_more"] != false {
			t.Fatalf("unexpected invocation_id filter result: %+v", resByInv)
		}

		if _, err := handler(&toolCtx, map[string]any{
			"card_id":         todoCard.ID.String(),
			"mode":            "simple",
			"before_sequence": float64(nextSeq),
		}); err == nil {
			t.Fatal("expected error using before_sequence in simple mode")
		}
	})

	t.Run("rejects non-discussion caller", func(t *testing.T) {
		todoRuntime := attemptToolRuntime{
			store:          dataStore,
			historyService: historySvc,
			context: store.AgentCardContext{
				WorkspaceID: workspace.ID,
				CardID:      todoCard.ID,
				CardKind:    domain.CardKindTodo,
			},
		}
		todoHandler, err := todoRuntime.internalHandler("cycledock_inspect_card_session")
		if err != nil {
			t.Fatal(err)
		}
		_, err = todoHandler(&toolCtx, map[string]any{
			"card_id": todoCard.ID.String(),
			"mode":    "simple",
		})
		if err == nil {
			t.Fatal("expected error for non-discussion caller, got nil")
		}
		if !strings.Contains(err.Error(), "only discussion cards") {
			t.Errorf("expected error message to mention only discussion cards, got %v", err)
		}
	})
}
