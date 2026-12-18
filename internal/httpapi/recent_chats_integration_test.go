package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
)

// TestRecentChatPreviewTrimming 覆盖「最近聊过」预览的收敛规则：
// 多段正文折成单行、超长按字符截断并加省略号、只有附件的空正文保持空串交给前端占位。
func TestRecentChatPreviewTrimming(t *testing.T) {
	multiLine := "第一段说明\n\n第二段   还有     多余空格"
	if got := recentChatPreview(multiLine); got != "第一段说明 第二段 还有 多余空格" {
		t.Fatalf("多行正文未折成单行：%q", got)
	}

	long := strings.Repeat("好", recentChatPreviewMaxRunes+20)
	preview := recentChatPreview(long)
	if !strings.HasSuffix(preview, "…") {
		t.Fatalf("超长正文没有省略号：%q", preview)
	}
	if utf8.RuneCountInString(preview) != recentChatPreviewMaxRunes {
		t.Fatalf("截断长度应为 %d 个字符，实际 %d", recentChatPreviewMaxRunes, utf8.RuneCountInString(preview))
	}

	if got := recentChatPreview("   \n  "); got != "" {
		t.Fatalf("空白正文应回落为空串，实际 %q", got)
	}
}

// TestRecentChatsHTTPFlow 覆盖接口层：只返回本人发过言的会话、按本人发言时间倒序、
// 预览与定位点取自本人那条消息，自动巡检/Agent 消息不进场，未登录不可读。
func TestRecentChatsHTTPFlow(t *testing.T) {
	handler, _, dataStore := newHTTPIntegration(t)
	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login",
		map[string]any{"password": httpIntegrationPassword}, nil, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("login: %d %s", login.Code, login.Body.String())
	}
	cookie := responseCookie(t, login, sessionCookieName)
	var identity identityResponse
	decodeRecorder(t, login, &identity)
	workspaceID := uuid.MustParse(identity.Workspace.ID)
	humanSourceID := uuid.MustParse(identity.Source.ID)
	ctx := context.Background()

	project, err := dataStore.CreateProject(ctx, workspaceID, "最近聊过", "")
	if err != nil {
		t.Fatal(err)
	}
	discussion, err := dataStore.CreateDiscussion(ctx, workspaceID, project.ID, humanSourceID)
	if err != nil {
		t.Fatal(err)
	}
	todo, err := dataStore.CreateTodoCard(ctx, workspaceID, project.ID, humanSourceID, "待办卡", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	ongoing, err := dataStore.CreateOngoingCard(ctx, workspaceID, project.ID, humanSourceID, "巡检卡", "", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := dataStore.CreateSource(ctx, workspaceID, domain.SourceKindCycleAgent, "巡检 Agent")
	if err != nil {
		t.Fatal(err)
	}

	submit := func(cardID uuid.UUID, content, key string) store.SubmitSessionCommentResult {
		t.Helper()
		result, err := dataStore.SubmitSessionComment(ctx, store.SubmitSessionCommentParams{
			WorkspaceID:    workspaceID,
			CardID:         cardID,
			AuthorSourceID: humanSourceID,
			Content:        content,
			IdempotencyKey: key,
			DispatchMode:   domain.DispatchModeEnqueue,
		})
		if err != nil {
			t.Fatalf("提交本人发言失败: %v", err)
		}
		return result
	}

	discussionMessage := submit(discussion.ID, "讨论里我说的那句", "recent-http-discussion")
	// 超长正文用来到接口上验证预览已截断。
	todoMessage := submit(todo.ID, strings.Repeat("长", recentChatPreviewMaxRunes+10), "recent-http-todo")

	// 巡检卡上只有自动轮次和 Agent 输出：本人没发过言，不该出现在列表里。
	if _, err := dataStore.CreateSystemTurn(ctx, workspaceID, ongoing.ID, agent.ID, "系统推进巡检", "recent-http-system"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dataStore.AddAgentComment(ctx, workspaceID, ongoing.ID, agent.ID, "巡检结论", "recent-http-agent"); err != nil {
		t.Fatal(err)
	}

	unauth := doJSON(t, handler, http.MethodGet,
		"/api/v1/projects/"+project.ID.String()+"/recent-chats", nil, nil, nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("未登录读取应为 401，实际 %d", unauth.Code)
	}

	res := doJSON(t, handler, http.MethodGet,
		"/api/v1/projects/"+project.ID.String()+"/recent-chats", nil, cookie, nil)
	if res.Code != http.StatusOK {
		t.Fatalf("读取最近聊过失败: %d %s", res.Code, res.Body.String())
	}
	var chats []recentChatResponse
	decodeRecorder(t, res, &chats)
	if len(chats) != 2 {
		t.Fatalf("预期只有本人发过言的 2 个会话，实际 %d: %+v", len(chats), chats)
	}
	// 本人最后一次发言在待办卡上，因此待办卡排第一。
	if chats[0].CardID != todo.ID.String() || chats[1].CardID != discussion.ID.String() {
		t.Fatalf("倒序不成立：%+v", chats)
	}
	if chats[0].MessageID != todoMessage.EventID.String() || chats[1].MessageID != discussionMessage.EventID.String() {
		t.Fatalf("定位点没有取本人那条消息：%+v", chats)
	}
	if chats[0].Sequence <= 0 || chats[1].Sequence <= 0 {
		t.Fatalf("事件序号缺失：%+v", chats)
	}
	if !strings.HasSuffix(chats[0].Preview, "…") {
		t.Fatalf("长正文预览没有截断：%q", chats[0].Preview)
	}
	if chats[1].Preview != "讨论里我说的那句" {
		t.Fatalf("预览应等于本人那条消息，实际 %q", chats[1].Preview)
	}
	if chats[0].OccurredAt.IsZero() || chats[1].OccurredAt.IsZero() {
		t.Fatalf("个人发言时间缺失：%+v", chats)
	}
	for _, chat := range chats {
		if chat.CardID == ongoing.ID.String() {
			t.Fatalf("只有自动轮次的巡检卡不应出现：%+v", chat)
		}
	}
}
