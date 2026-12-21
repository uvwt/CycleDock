package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/store/db"
)

// bulkReadFixture 是批量已读用例的公共基座：登录后的 handler、存储与当前项目。
type bulkReadFixture struct {
	handler       http.Handler
	dataStore     *store.Store
	cookie        *http.Cookie
	ctx           context.Context
	workspaceID   uuid.UUID
	humanSourceID uuid.UUID
	agentSourceID uuid.UUID
	project       db.Project
}

func newBulkReadFixture(t *testing.T) bulkReadFixture {
	t.Helper()
	handler, _, dataStore := newHTTPIntegration(t)
	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login",
		map[string]any{"password": httpIntegrationPassword}, nil, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("login: %d %s", login.Code, login.Body.String())
	}
	cookie := responseCookie(t, login, sessionCookieName)
	var identity identityResponse
	decodeRecorder(t, login, &identity)

	ctx := context.Background()
	workspaceID := uuid.MustParse(identity.Workspace.ID)
	humanSourceID := uuid.MustParse(identity.Source.ID)
	project, err := dataStore.CreateProject(ctx, workspaceID, "Bulk Read", "")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	agent, err := dataStore.CreateSource(ctx, workspaceID, domain.SourceKindCycleAgent, "Bulk Read Agent")
	if err != nil {
		t.Fatalf("create agent source: %v", err)
	}
	return bulkReadFixture{
		handler:       handler,
		dataStore:     dataStore,
		cookie:        cookie,
		ctx:           ctx,
		workspaceID:   workspaceID,
		humanSourceID: humanSourceID,
		agentSourceID: agent.ID,
		project:       project,
	}
}

func (f bulkReadFixture) createTodo(t *testing.T, title string) db.Card {
	t.Helper()
	card, err := f.dataStore.CreateTodoCard(
		f.ctx, f.workspaceID, f.project.ID, f.humanSourceID, title, "", uuid.NullUUID{}, 1,
	)
	if err != nil {
		t.Fatalf("create todo card %q: %v", title, err)
	}
	return card
}

// markUnreadByAgentReply 造一张「有新消息」的真未读卡：自己留言触发 Turn，
// Agent 回复推进最新消息序号，此时读游标仍停在 0。
func (f bulkReadFixture) markUnreadByAgentReply(t *testing.T, card db.Card) {
	t.Helper()
	if _, err := f.dataStore.SubmitSessionComment(f.ctx, store.SubmitSessionCommentParams{
		WorkspaceID:    f.workspaceID,
		CardID:         card.ID,
		AuthorSourceID: f.humanSourceID,
		Content:        "请检查这个任务",
		IdempotencyKey: "bulk-read-" + card.ID.String(),
		DispatchMode:   domain.DispatchModeEnqueue,
	}); err != nil {
		t.Fatalf("submit comment: %v", err)
	}
	claim, err := f.dataStore.ClaimCardTurnAttempt(
		f.ctx, f.workspaceID, card.ID, f.agentSourceID, time.Now().UTC(), time.Minute,
	)
	if err != nil {
		t.Fatalf("claim attempt: %v", err)
	}
	if _, _, err := f.dataStore.PublishReply(f.ctx, store.PublishReplyParams{
		WorkspaceID:    f.workspaceID,
		CardID:         card.ID,
		AttemptID:      claim.Attempt.ID,
		RunnerSourceID: f.agentSourceID,
		IdempotencyKey: "bulk-read-reply-" + card.ID.String(),
		Message:        store.ReplyMessage{Type: "text", Content: "检查完成", EndTurn: true},
		FinishOnEnd:    true,
	}); err != nil {
		t.Fatalf("publish reply: %v", err)
	}
	state, err := f.dataStore.GetCardReadState(f.ctx, f.workspaceID, card.ID, f.humanSourceID)
	if err != nil {
		t.Fatalf("load read state: %v", err)
	}
	if !state.Unread || state.LatestMessageSequence == 0 {
		t.Fatalf("card %s should be unread after agent reply: %+v", card.ID, state)
	}
}

// markUnreadManually 走单卡接口把一张卡标为未读，用来覆盖「手动未读」这条既有语义。
func (f bulkReadFixture) markUnreadManually(t *testing.T, cardID uuid.UUID) {
	t.Helper()
	rec := doJSON(t, f.handler, http.MethodPost,
		"/api/v1/cards/"+cardID.String()+"/unread", map[string]any{}, f.cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("mark card %s unread: %d %s", cardID, rec.Code, rec.Body.String())
	}
}

func (f bulkReadFixture) summary(t *testing.T, projectID, cardID uuid.UUID) cardResponse {
	t.Helper()
	rec := doJSON(t, f.handler, http.MethodGet,
		"/api/v1/projects/"+projectID.String()+"/cards", nil, f.cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list cards: %d %s", rec.Code, rec.Body.String())
	}
	var cards []cardResponse
	decodeRecorder(t, rec, &cards)
	for _, item := range cards {
		if item.ID == cardID.String() {
			if item.Unread == nil || item.MarkedUnread == nil ||
				item.LatestMessageSequence == nil || item.LastReadMessageSequence == nil {
				t.Fatalf("card summary omitted read state: %+v", item)
			}
			return item
		}
	}
	t.Fatalf("card %s missing from project %s summary", cardID, projectID)
	return cardResponse{}
}

func (f bulkReadFixture) postBulk(
	t *testing.T,
	projectID uuid.UUID,
	cardIDs []string,
) *bulkMarkCardsReadResponse {
	t.Helper()
	rec := doJSON(t, f.handler, http.MethodPost,
		"/api/v1/projects/"+projectID.String()+"/cards/read",
		map[string]any{"card_ids": cardIDs}, f.cookie, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk mark read: %d %s", rec.Code, rec.Body.String())
	}
	var response bulkMarkCardsReadResponse
	decodeRecorder(t, rec, &response)
	return &response
}

func (f bulkReadFixture) postBulkStatus(
	t *testing.T,
	projectID uuid.UUID,
	cardIDs []string,
	cookie *http.Cookie,
) int {
	t.Helper()
	rec := doJSON(t, f.handler, http.MethodPost,
		"/api/v1/projects/"+projectID.String()+"/cards/read",
		map[string]any{"card_ids": cardIDs}, cookie, nil)
	return rec.Code
}

func assertCardRead(t *testing.T, summary cardResponse, wantLastRead int64) {
	t.Helper()
	if *summary.Unread || *summary.MarkedUnread {
		t.Fatalf("card %s should be read: %+v", summary.ID, summary)
	}
	if wantLastRead >= 0 && *summary.LastReadMessageSequence != wantLastRead {
		t.Fatalf("card %s last read sequence = %d, want %d",
			summary.ID, *summary.LastReadMessageSequence, wantLastRead)
	}
}

// 一次批量请求要把带新消息的卡和手动未读的卡都标成已读：游标推进到最新消息序号，
// 已读的卡不被重复计入，重复点击返回 0 且不报错。
func TestBulkMarkCardsReadMarksWholeList(t *testing.T) {
	f := newBulkReadFixture(t)
	cardWithReply := f.createTodo(t, "有新回复的任务")
	f.markUnreadByAgentReply(t, cardWithReply)
	cardMarkedUnread := f.createTodo(t, "手动未读的任务")
	f.markUnreadManually(t, cardMarkedUnread.ID)
	cardAlreadyRead := f.createTodo(t, "本来就已读的任务")

	before := f.summary(t, f.project.ID, cardWithReply.ID)
	response := f.postBulk(t, f.project.ID, []string{
		cardWithReply.ID.String(),
		cardMarkedUnread.ID.String(),
		cardAlreadyRead.ID.String(),
		cardWithReply.ID.String(), // 重复 ID 只算一次
	})
	if response.UpdatedCount != 2 || len(response.UpdatedCardIDs) != 2 {
		t.Fatalf("bulk mark read = %+v, want 2 updated cards", response)
	}
	updated := map[string]bool{}
	for _, id := range response.UpdatedCardIDs {
		updated[id] = true
	}
	if !updated[cardWithReply.ID.String()] || !updated[cardMarkedUnread.ID.String()] ||
		updated[cardAlreadyRead.ID.String()] {
		t.Fatalf("unexpected updated card ids: %+v", response.UpdatedCardIDs)
	}

	assertCardRead(t, f.summary(t, f.project.ID, cardWithReply.ID), *before.LatestMessageSequence)
	assertCardRead(t, f.summary(t, f.project.ID, cardMarkedUnread.ID), 0)

	// 全部已读后再点一次：幂等，返回实际更新数 0。
	again := f.postBulk(t, f.project.ID, []string{
		cardWithReply.ID.String(),
		cardMarkedUnread.ID.String(),
	})
	if again.UpdatedCount != 0 || len(again.UpdatedCardIDs) != 0 {
		t.Fatalf("second click = %+v, want no updates", again)
	}
	assertCardRead(t, f.summary(t, f.project.ID, cardWithReply.ID), *before.LatestMessageSequence)
}

// 失效 ID、跨项目 ID 只会被忽略，不会误改别的项目卡片，也不会造成部分成功。
func TestBulkMarkCardsReadIgnoresCardsOutsideRequestedProject(t *testing.T) {
	f := newBulkReadFixture(t)
	cardInProject := f.createTodo(t, "本项目未读")
	f.markUnreadManually(t, cardInProject.ID)

	otherProject, err := f.dataStore.CreateProject(f.ctx, f.workspaceID, "Other Project", "")
	if err != nil {
		t.Fatalf("create other project: %v", err)
	}
	cardInOtherProject, err := f.dataStore.CreateTodoCard(
		f.ctx, f.workspaceID, otherProject.ID, f.humanSourceID, "别的项目未读", "", uuid.NullUUID{}, 1,
	)
	if err != nil {
		t.Fatalf("create card in other project: %v", err)
	}
	f.markUnreadManually(t, cardInOtherProject.ID)
	missingCardID := uuid.New()

	response := f.postBulk(t, f.project.ID, []string{
		cardInProject.ID.String(),
		cardInOtherProject.ID.String(),
		missingCardID.String(),
	})
	if response.UpdatedCount != 1 || response.UpdatedCardIDs[0] != cardInProject.ID.String() {
		t.Fatalf("bulk mark read = %+v, want only this project's card", response)
	}
	assertCardRead(t, f.summary(t, f.project.ID, cardInProject.ID), 0)

	otherSummary := f.summary(t, otherProject.ID, cardInOtherProject.ID)
	if !*otherSummary.Unread || !*otherSummary.MarkedUnread {
		t.Fatalf("card outside requested project was touched: %+v", otherSummary)
	}

	// 只提交别的项目的卡片：本项目范围内没有可更新的卡，返回 0 而不是报错。
	foreignOnly := f.postBulk(t, f.project.ID, []string{cardInOtherProject.ID.String()})
	if foreignOnly.UpdatedCount != 0 {
		t.Fatalf("foreign-only batch updated %d cards, want 0", foreignOnly.UpdatedCount)
	}
}

// 参数校验和权限校验必须在写入之前完成：任何一条被拒绝时，同一批里的合法卡片也保持未读。
func TestBulkMarkCardsReadRejectsInvalidBatches(t *testing.T) {
	f := newBulkReadFixture(t)
	cardStillUnread := f.createTodo(t, "校验失败时不该被改动")
	f.markUnreadManually(t, cardStillUnread.ID)

	if status := f.postBulkStatus(t, f.project.ID, []string{}, f.cookie); status != http.StatusBadRequest {
		t.Fatalf("empty batch = %d, want 400", status)
	}

	if status := f.postBulkStatus(t, f.project.ID,
		[]string{cardStillUnread.ID.String(), "not-a-uuid"}, f.cookie,
	); status != http.StatusBadRequest {
		t.Fatalf("invalid card id = %d, want 400", status)
	}
	if summary := f.summary(t, f.project.ID, cardStillUnread.ID); !*summary.Unread {
		t.Fatalf("invalid batch partially marked a card read: %+v", summary)
	}

	overLimit := make([]string, maxBulkMarkReadCards+1)
	for i := range overLimit {
		overLimit[i] = uuid.NewString()
	}
	if status := f.postBulkStatus(t, f.project.ID, overLimit, f.cookie); status != http.StatusBadRequest {
		t.Fatalf("over-limit batch = %d, want 400", status)
	}

	if status := f.postBulkStatus(t, f.project.ID, []string{cardStillUnread.ID.String()}, nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated batch = %d, want 401", status)
	}

	// 跨 Workspace：别的 Workspace 的项目一律 404，且对方的未读状态不受影响。
	otherWorkspace, err := f.dataStore.CreateWorkspace(f.ctx, "Other Workspace")
	if err != nil {
		t.Fatalf("create other workspace: %v", err)
	}
	otherWorkspaceSource, err := f.dataStore.CreateSource(f.ctx, otherWorkspace.ID, domain.SourceKindHuman, "Other Owner")
	if err != nil {
		t.Fatalf("create other workspace source: %v", err)
	}
	otherWorkspaceProject, err := f.dataStore.CreateProject(f.ctx, otherWorkspace.ID, "Other Workspace Project", "")
	if err != nil {
		t.Fatalf("create other workspace project: %v", err)
	}
	foreignCard, err := f.dataStore.CreateTodoCard(
		f.ctx, otherWorkspace.ID, otherWorkspaceProject.ID, otherWorkspaceSource.ID,
		"别人的卡片", "", uuid.NullUUID{}, 1,
	)
	if err != nil {
		t.Fatalf("create foreign card: %v", err)
	}
	if _, err := f.dataStore.MarkCardUnread(f.ctx, otherWorkspace.ID, foreignCard.ID, otherWorkspaceSource.ID); err != nil {
		t.Fatalf("mark foreign card unread: %v", err)
	}
	if status := f.postBulkStatus(t, otherWorkspaceProject.ID,
		[]string{foreignCard.ID.String()}, f.cookie,
	); status != http.StatusNotFound {
		t.Fatalf("cross-workspace batch = %d, want 404", status)
	}
	foreignState, err := f.dataStore.GetCardReadState(f.ctx, otherWorkspace.ID, foreignCard.ID, otherWorkspaceSource.ID)
	if err != nil {
		t.Fatalf("load foreign read state: %v", err)
	}
	if !foreignState.Unread || !foreignState.MarkedUnread {
		t.Fatalf("cross-workspace batch changed foreign read state: %+v", foreignState)
	}
}

// 失败时一张卡都不能动：取消上下文让批量语句在写入前就失败，随后读状态必须保持原样。
func TestMarkCardsReadFailureLeavesReadStateUntouched(t *testing.T) {
	f := newBulkReadFixture(t)
	card := f.createTodo(t, "失败回滚")
	f.markUnreadManually(t, card.ID)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.dataStore.MarkCardsRead(
		ctx, f.workspaceID, f.project.ID, f.humanSourceID, []uuid.UUID{card.ID},
	); err == nil {
		t.Fatal("bulk mark read with canceled context should fail")
	}

	summary := f.summary(t, f.project.ID, card.ID)
	if !*summary.Unread || !*summary.MarkedUnread {
		t.Fatalf("failed batch still changed read state: %+v", summary)
	}
}

// 并发/重复点击：多个请求同时标同一批卡，只有真正改变状态的那一次计入更新数，
// 总数不会超过卡片数量，最终状态是全部已读。
func TestBulkMarkCardsReadConcurrentClicksUpdateOnce(t *testing.T) {
	f := newBulkReadFixture(t)
	cards := make([]db.Card, 3)
	ids := make([]string, len(cards))
	for i := range cards {
		cards[i] = f.createTodo(t, "并发未读 "+uuid.NewString())
		f.markUnreadManually(t, cards[i].ID)
		ids[i] = cards[i].ID.String()
	}

	const clicks = 8
	var (
		wg          sync.WaitGroup
		mu          sync.Mutex
		totalUpdate int
		failures    []string
	)
	for i := 0; i < clicks; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := doJSON(t, f.handler, http.MethodPost,
				"/api/v1/projects/"+f.project.ID.String()+"/cards/read",
				map[string]any{"card_ids": ids}, f.cookie, nil)
			mu.Lock()
			defer mu.Unlock()
			if rec.Code != http.StatusOK {
				failures = append(failures, rec.Body.String())
				return
			}
			var response bulkMarkCardsReadResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
				failures = append(failures, err.Error())
				return
			}
			totalUpdate += response.UpdatedCount
		}()
	}
	wg.Wait()
	if len(failures) > 0 {
		t.Fatalf("concurrent bulk mark read failed: %v", failures)
	}
	if totalUpdate != len(cards) {
		t.Fatalf("concurrent clicks reported %d updates, want %d", totalUpdate, len(cards))
	}
	for _, card := range cards {
		assertCardRead(t, f.summary(t, f.project.ID, card.ID), 0)
	}
}
