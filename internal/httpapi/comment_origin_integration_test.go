package httpapi

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
)

// 验证卡片时间线 HTTP 响应对「跨卡片委派」与「外部 MCP 直接评论/建 Turn」的字段契约：
// 只有跨卡片委派携带 source_card_id 与 source_card_title，非跨卡片外部 comment 必须为空。
func TestCardTimelineDistinguishesCrossCardDelegationFromExternalComment(t *testing.T) {
	handler, _, dataStore, _ := newHTTPIntegrationWithAttachments(t)

	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"password": httpIntegrationPassword,
	}, nil, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("login: %d %s", login.Code, login.Body.String())
	}
	cookie := responseCookie(t, login, sessionCookieName)
	var identity identityResponse
	decodeRecorder(t, login, &identity)
	workspaceID := uuid.MustParse(identity.Workspace.ID)
	humanSourceID := uuid.MustParse(identity.Source.ID)

	ctx := context.Background()
	project, err := dataStore.CreateProject(ctx, workspaceID, "Comment Origin Test", "")
	if err != nil {
		t.Fatal(err)
	}
	sourceCard, err := dataStore.CreateTodoCard(ctx, workspaceID, project.ID, humanSourceID, "主控源卡片", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	targetCard, err := dataStore.CreateTodoCard(ctx, workspaceID, project.ID, humanSourceID, "目标执行卡片", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	cycleAgent, err := dataStore.CreateSource(ctx, workspaceID, domain.SourceKindCycleAgent, "Cycle Agent")
	if err != nil {
		t.Fatal(err)
	}
	externalMCP, err := dataStore.CreateSource(ctx, workspaceID, domain.SourceKindOAuthClient, "Google Antigravity")
	if err != nil {
		t.Fatal(err)
	}

	// 1. 跨卡片委派（模拟 cycledock_send_card_message）：携带 source_card_id。
	delegatedRes, err := dataStore.SubmitAgentTurn(
		ctx, workspaceID, targetCard.ID, cycleAgent.ID,
		"跨卡片委派：请协助核查日志", "origin-delegate-1",
		uuid.NullUUID{UUID: sourceCard.ID, Valid: true},
		domain.DispatchModeEnqueue, domain.TurnIntentFollowUp,
	)
	if err != nil {
		t.Fatalf("SubmitAgentTurn (cross-card): %v", err)
	}

	// 2. 外部 MCP 客户端直接 add_comment：不带 source_card_id。
	externalCommentID, _, err := dataStore.AddAgentComment(
		ctx, workspaceID, targetCard.ID, externalMCP.ID,
		"外部 MCP 备注：已定位到前端样式文件", "origin-ext-comment-1",
	)
	if err != nil {
		t.Fatalf("AddAgentComment: %v", err)
	}

	// 3. 外部 MCP 客户端直接 create_turn：同样属于当前卡片的外部评论，不带 source_card_id。
	externalTurnRes, err := dataStore.SubmitAgentTurn(
		ctx, workspaceID, targetCard.ID, externalMCP.ID,
		"外部 MCP 发起新轮次：开始修复与验证", "origin-ext-turn-1",
		uuid.NullUUID{},
		domain.DispatchModeEnqueue, domain.TurnIntentFollowUp,
	)
	if err != nil {
		t.Fatalf("SubmitAgentTurn (external MCP): %v", err)
	}

	assertTimeline := func(t *testing.T, endpoint string, timeline []eventResponse) {
		t.Helper()
		byID := make(map[string]eventResponse, len(timeline))
		for _, item := range timeline {
			byID[item.ID] = item
		}

		delegated, ok := byID[delegatedRes.EventID.String()]
		if !ok {
			t.Fatalf("%s missing delegated event %s", endpoint, delegatedRes.EventID)
		}
		if delegated.Type != string(domain.EventTypeComment) {
			t.Fatalf("%s delegated type=%q, want comment", endpoint, delegated.Type)
		}
		if delegated.SourceCardID != sourceCard.ID.String() {
			t.Fatalf("%s delegated source_card_id=%q, want %q", endpoint, delegated.SourceCardID, sourceCard.ID)
		}
		if delegated.SourceCardTitle != "主控源卡片" {
			t.Fatalf("%s delegated source_card_title=%q, want 主控源卡片", endpoint, delegated.SourceCardTitle)
		}

		for _, tc := range []struct {
			name string
			id   uuid.UUID
		}{
			{name: "add_comment", id: externalCommentID},
			{name: "create_turn", id: externalTurnRes.EventID},
		} {
			ext, ok := byID[tc.id.String()]
			if !ok {
				t.Fatalf("%s missing external event (%s) %s", endpoint, tc.name, tc.id)
			}
			if ext.Type != string(domain.EventTypeComment) {
				t.Fatalf("%s external (%s) type=%q, want comment", endpoint, tc.name, ext.Type)
			}
			if ext.ActorKind != string(domain.SourceKindOAuthClient) {
				t.Fatalf("%s external (%s) actor_kind=%q, want oauth_client", endpoint, tc.name, ext.ActorKind)
			}
			if ext.SourceCardID != "" || ext.SourceCardTitle != "" {
				t.Fatalf("%s external (%s) must not carry source card info, got id=%q title=%q",
					endpoint, tc.name, ext.SourceCardID, ext.SourceCardTitle)
			}
		}
	}

	// 覆盖三条时间线输出路径：默认分页详情、全量详情、历史分页接口。
	for _, endpoint := range []string{
		"/api/v1/cards/" + targetCard.ID.String(),
		"/api/v1/cards/" + targetCard.ID.String() + "?all=true",
		"/api/v1/cards/" + targetCard.ID.String() + "/timeline",
	} {
		rec := doJSON(t, handler, http.MethodGet, endpoint, nil, cookie, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", endpoint, rec.Code, rec.Body.String())
		}
		var payload struct {
			Timeline []eventResponse `json:"timeline"`
		}
		decodeRecorder(t, rec, &payload)
		assertTimeline(t, endpoint, payload.Timeline)
	}
}
