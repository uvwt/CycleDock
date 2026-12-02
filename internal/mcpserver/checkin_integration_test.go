package mcpserver

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/uvwt/CycleDock/internal/agentsession"
	"github.com/uvwt/CycleDock/internal/auth"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/testdb"
)

func TestCheckInToolSchemaAllowsCardIDOrAttemptID(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "cycledock", Version: "test"}, nil)
	registerTools(server, nil, nil)
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ctx := context.Background()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer serverSession.Close()

	client := mcp.NewClient(&mcp.Implementation{Name: "schema-test-client", Version: "test"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	discovered, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var checkInTool *mcp.Tool
	for _, candidate := range discovered.Tools {
		if candidate.Name == "check_in" {
			checkInTool = candidate
			break
		}
	}
	if checkInTool == nil {
		t.Fatal("check_in tool was not discovered")
	}

	rawSchema, err := json.Marshal(checkInTool.InputSchema)
	if err != nil {
		t.Fatalf("marshal check_in input schema: %v", err)
	}
	var schema struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	if err := json.Unmarshal(rawSchema, &schema); err != nil {
		t.Fatalf("unmarshal check_in input schema %s: %v", rawSchema, err)
	}
	for _, prop := range []string{"attempt_id", "card_id", "status", "content", "idempotency_key"} {
		if _, ok := schema.Properties[prop]; !ok {
			t.Fatalf("check_in schema missing property %q: %s", prop, rawSchema)
		}
	}
	for _, req := range []string{"status", "content", "idempotency_key"} {
		if !slices.Contains(schema.Required, req) {
			t.Fatalf("check_in schema missing required field %q: required=%v", req, schema.Required)
		}
	}
	if slices.Contains(schema.Required, "attempt_id") || slices.Contains(schema.Required, "card_id") {
		t.Fatalf("attempt_id and card_id must both be optional in schema: required=%v", schema.Required)
	}
}

func TestMCPCheckIn_StandaloneAndAttemptModes(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, pool *sqldb.DB) {
		ctx := context.Background()
		dataStore := store.New(pool)
		sessionService := agentsession.NewService(pool)

		// 1) 初始化测试工作区、项目、内置 Agent、Ongoing 卡片、Todo 卡片与跨租户卡片。
		wsA, err := dataStore.CreateWorkspace(ctx, "CheckIn Workspace A")
		if err != nil {
			t.Fatal(err)
		}
		humanA, err := dataStore.CreateSource(ctx, wsA.ID, domain.SourceKindHuman, "Owner A")
		if err != nil {
			t.Fatal(err)
		}
		builtInA, err := dataStore.CreateSource(ctx, wsA.ID, domain.SourceKindCycleAgent, "Cycle Agent")
		if err != nil {
			t.Fatal(err)
		}
		accountA := uuid.New()
		if _, err := pool.Exec(ctx, `INSERT INTO human_accounts (id, display_name) VALUES ($1, $2)`, accountA, "Owner A"); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO workspace_memberships (workspace_id, human_account_id, source_id, role)
			VALUES ($1, $2, $3, 'owner')
		`, wsA.ID, accountA, humanA.ID); err != nil {
			t.Fatal(err)
		}
		projA, err := dataStore.CreateProject(ctx, wsA.ID, "Ops", "")
		if err != nil {
			t.Fatal(err)
		}
		ongoingCard, err := dataStore.CreateOngoingCard(ctx, wsA.ID, projA.ID, humanA.ID, "代理服务器每日巡检", "巡检代理状态", uuid.NullUUID{})
		if err != nil {
			t.Fatal(err)
		}
		todoCard, err := dataStore.CreateTodoCard(ctx, wsA.ID, projA.ID, humanA.ID, "普通任务", "", uuid.NullUUID{}, 1)
		if err != nil {
			t.Fatal(err)
		}

		wsB, err := dataStore.CreateWorkspace(ctx, "CheckIn Workspace B")
		if err != nil {
			t.Fatal(err)
		}
		humanB, err := dataStore.CreateSource(ctx, wsB.ID, domain.SourceKindHuman, "Owner B")
		if err != nil {
			t.Fatal(err)
		}
		projB, err := dataStore.CreateProject(ctx, wsB.ID, "Private Ops", "")
		if err != nil {
			t.Fatal(err)
		}
		foreignOngoing, err := dataStore.CreateOngoingCard(ctx, wsB.ID, projB.ID, humanB.ID, "他租户巡检", "", uuid.NullUUID{})
		if err != nil {
			t.Fatal(err)
		}

		// 先模拟内置 Agent 巡检写入 critical 告警后结束 Attempt。
		sched, err := dataStore.CreateSchedule(ctx, wsA.ID, ongoingCard.ID, domain.ScheduleRule{
			Frequency: domain.ScheduleDaily, Hour: 9, Minute: 0, Timezone: "Asia/Shanghai",
		}, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := dataStore.CreateScheduleTurn(ctx, wsA.ID, sched.ID, time.Now().UTC(), "scheduled patrol"); err != nil {
			t.Fatal(err)
		}
		builtInClaim, err := dataStore.ClaimNextTurnAttempt(ctx, wsA.ID, builtInA.ID, time.Now().UTC(), store.DefaultClaimLease)
		if err != nil || builtInClaim == nil {
			t.Fatalf("claim built-in schedule turn: %+v err=%v", builtInClaim, err)
		}
		critical := domain.CheckinCritical
		if _, _, err := dataStore.AddAttemptEvent(ctx, store.AttemptEventParams{
			WorkspaceID: wsA.ID, CardID: ongoingCard.ID, AttemptID: builtInClaim.Attempt.ID,
			RunnerSourceID: builtInA.ID, Type: domain.EventTypeCheckin,
			Content: "GCP 台湾失联", Checkin: &critical, IdempotencyKey: "builtin-critical-1",
		}); err != nil {
			t.Fatal(err)
		}
		if err := dataStore.CompleteAttempt(ctx, wsA.ID, ongoingCard.ID, builtInClaim.Attempt.ID, builtInA.ID, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}

		client := setupTestMCPClient(t, pool, dataStore, sessionService, auth.Identity{
			HumanAccountID: accountA,
			WorkspaceID:    wsA.ID,
			SourceID:       humanA.ID,
			DisplayName:    "Owner A",
		})

		// 2) 外部 MCP 客户端在无 running Attempt 时，直接按 card_id 上报恢复 healthy。
		standaloneOut := callCheckInTool(t, ctx, client, map[string]any{
			"card_id":         ongoingCard.ID.String(),
			"status":          "healthy",
			"content":         "复核确认 GCP 台湾与 RN 均恢复正常，端到端 HTTP 204 通过。",
			"idempotency_key": "mcp-standalone-healthy-1",
		})
		if standaloneOut.EventID == "" || standaloneOut.Reused {
			t.Fatalf("unexpected standalone check_in output: %+v", standaloneOut)
		}

		// 幂等重试应返回同一事件。
		replayedOut := callCheckInTool(t, ctx, client, map[string]any{
			"card_id":         ongoingCard.ID.String(),
			"status":          "healthy",
			"content":         "复核确认 GCP 台湾与 RN 均恢复正常，端到端 HTTP 204 通过。",
			"idempotency_key": "mcp-standalone-healthy-1",
		})
		if !replayedOut.Reused || replayedOut.EventID != standaloneOut.EventID {
			t.Fatalf("standalone replay mismatch: first=%+v replay=%+v", standaloneOut, replayedOut)
		}

		// 验证 get_card、list_cards 与 get_card_session(simple) 一致反映新健康状态且未生成多余 Turn。
		cardDetail := callMCPToolDecoded[GetCardOutput](t, ctx, client, "get_card", map[string]any{
			"card_id": ongoingCard.ID.String(), "event_limit": 20,
		})
		if cardDetail.Card.Health != "healthy" {
			t.Fatalf("get_card health=%q want healthy", cardDetail.Card.Health)
		}
		if len(cardDetail.PendingTurns) != 0 || cardDetail.CurrentAttempt != nil || len(cardDetail.AttemptHistory) != 1 {
			t.Fatalf("standalone check_in should not create turns or attempts: pending=%d current=%+v history=%d",
				len(cardDetail.PendingTurns), cardDetail.CurrentAttempt, len(cardDetail.AttemptHistory))
		}
		lastEvent := cardDetail.Timeline[len(cardDetail.Timeline)-1]
		if lastEvent.ID != standaloneOut.EventID || lastEvent.Type != "checkin" || lastEvent.CheckinStatus != "healthy" || lastEvent.AttemptID != "" {
			t.Fatalf("unexpected standalone timeline event: %+v", lastEvent)
		}

		listed := callMCPToolDecoded[ListCardsOutput](t, ctx, client, "list_cards", map[string]any{})
		var foundListedHealth string
		for _, item := range listed.Cards {
			if item.ID == ongoingCard.ID.String() {
				foundListedHealth = item.Health
			}
		}
		if foundListedHealth != "healthy" {
			t.Fatalf("list_cards health=%q want healthy", foundListedHealth)
		}

		sessionOut := callMCPToolDecoded[GetCardSessionOutput](t, ctx, client, "get_card_session", map[string]any{
			"card_id": ongoingCard.ID.String(), "mode": "simple",
		})
		if len(sessionOut.Bubbles) == 0 || !strings.Contains(sessionOut.Bubbles[len(sessionOut.Bubbles)-1].Content, "恢复正常") {
			t.Fatalf("get_card_session simple should include standalone check-in: %+v", sessionOut.Bubbles)
		}

		// 3) 校验参数边界：缺少 attempt_id/card_id、非法状态、非 Ongoing 卡片、跨租户与已结束 Attempt 均拒绝。
		for _, tc := range []struct {
			name    string
			args    map[string]any
			wantSub string
		}{
			{
				name:    "missing both attempt_id and card_id",
				args:    map[string]any{"status": "healthy", "content": "ok", "idempotency_key": "missing-target"},
				wantSub: "INVALID_REQUEST",
			},
			{
				name:    "invalid status",
				args:    map[string]any{"card_id": ongoingCard.ID.String(), "status": "acknowledged", "content": "ack", "idempotency_key": "bad-status"},
				wantSub: "INVALID_REQUEST",
			},
			{
				name:    "todo card rejected",
				args:    map[string]any{"card_id": todoCard.ID.String(), "status": "healthy", "content": "wrong kind", "idempotency_key": "todo-reject"},
				wantSub: "INVALID_TRANSITION",
			},
			{
				name:    "foreign workspace card rejected",
				args:    map[string]any{"card_id": foreignOngoing.ID.String(), "status": "healthy", "content": "cross tenant", "idempotency_key": "foreign-reject"},
				wantSub: "NOT_FOUND",
			},
			{
				name:    "completed foreign attempt rejected",
				args:    map[string]any{"attempt_id": builtInClaim.Attempt.ID.String(), "status": "healthy", "content": "stale attempt", "idempotency_key": "stale-attempt"},
				wantSub: "ATTEMPT_NOT_CURRENT",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				res, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "check_in", Arguments: tc.args})
				if err != nil {
					t.Fatalf("protocol error: %v", err)
				}
				if !res.IsError {
					t.Fatalf("expected tool error for %s, got %+v", tc.name, res.StructuredContent)
				}
				msg := toolResultText(res)
				if !strings.Contains(msg, tc.wantSub) {
					t.Fatalf("error=%q want substring %q", msg, tc.wantSub)
				}
			})
		}

		// 4) 验证传统 attempt_id 模式以及同时传 attempt_id + card_id 的校验。
		callMCPToolDecoded[TurnOutput](t, ctx, client, "create_turn", map[string]any{
			"card_id": ongoingCard.ID.String(), "content": "run external patrol", "idempotency_key": "ext-turn-1",
		})
		claimed := callMCPToolDecoded[AttemptOutput](t, ctx, client, "claim_attempt", map[string]any{
			"card_id": ongoingCard.ID.String(),
		})
		mismatchRes, err := client.CallTool(ctx, &mcp.CallToolParams{
			Name: "check_in",
			Arguments: map[string]any{
				"attempt_id":      claimed.Attempt.ID,
				"card_id":         todoCard.ID.String(),
				"status":          "warning",
				"content":         "mismatched card",
				"idempotency_key": "attempt-card-mismatch",
			},
		})
		if err != nil || !mismatchRes.IsError || !strings.Contains(toolResultText(mismatchRes), "card_id does not match attempt_id") {
			t.Fatalf("mismatched attempt_id/card_id should fail: res=%+v err=%v", mismatchRes, err)
		}

		attemptCheckIn := callCheckInTool(t, ctx, client, map[string]any{
			"attempt_id":      claimed.Attempt.ID,
			"card_id":         ongoingCard.ID.String(),
			"status":          "warning",
			"content":         "磁盘使用率升至 86%，需留意。",
			"idempotency_key": "mcp-attempt-warning-1",
		})
		if attemptCheckIn.EventID == "" || attemptCheckIn.Reused {
			t.Fatalf("attempt-bound check_in failed: %+v", attemptCheckIn)
		}
		afterAttempt := callMCPToolDecoded[GetCardOutput](t, ctx, client, "get_card", map[string]any{
			"card_id": ongoingCard.ID.String(), "event_limit": 20,
		})
		if afterAttempt.Card.Health != "warning" {
			t.Fatalf("health after attempt check_in=%q want warning", afterAttempt.Card.Health)
		}
		latestAttemptEvent := afterAttempt.Timeline[len(afterAttempt.Timeline)-1]
		if latestAttemptEvent.AttemptID != claimed.Attempt.ID {
			t.Fatalf("attempt-bound check_in attempt_id=%q want %q", latestAttemptEvent.AttemptID, claimed.Attempt.ID)
		}

		// 5) Paused Ongoing 卡片应拒绝新的 standalone check_in。
		if err := dataStore.SetOngoingState(ctx, wsA.ID, ongoingCard.ID, humanA.ID, domain.OngoingStatePaused, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		pausedRes, err := client.CallTool(ctx, &mcp.CallToolParams{
			Name: "check_in",
			Arguments: map[string]any{
				"card_id":         ongoingCard.ID.String(),
				"status":          "healthy",
				"content":         "paused check",
				"idempotency_key": "mcp-paused-reject",
			},
		})
		if err != nil || !pausedRes.IsError || !strings.Contains(toolResultText(pausedRes), "INVALID_TRANSITION") {
			t.Fatalf("paused card check_in should fail with INVALID_TRANSITION: res=%+v err=%v", pausedRes, err)
		}
	})
}

func callCheckInTool(t *testing.T, ctx context.Context, client *mcp.ClientSession, args map[string]any) EventOutput {
	t.Helper()
	return callMCPToolDecoded[EventOutput](t, ctx, client, "check_in", args)
}

func callMCPToolDecoded[T any](t *testing.T, ctx context.Context, client *mcp.ClientSession, name string, args map[string]any) T {
	t.Helper()
	res, err := client.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call MCP tool %s: %v", name, err)
	}
	if res.IsError {
		t.Fatalf("MCP tool %s returned error: %s", name, toolResultText(res))
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal %s structured content: %v", name, err)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal %s output %s: %v", name, raw, err)
	}
	return out
}

func toolResultText(res *mcp.CallToolResult) string {
	if res == nil {
		return ""
	}
	parts := make([]string, 0, len(res.Content))
	for _, item := range res.Content {
		if text, ok := item.(*mcp.TextContent); ok {
			parts = append(parts, text.Text)
		}
	}
	return strings.Join(parts, "\n")
}
