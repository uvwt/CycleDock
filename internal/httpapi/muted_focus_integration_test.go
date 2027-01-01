package httpapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/store/db"
)

// TestMutedCardFocusSignalsHTTPFlow 验证免打扰卡焦点依赖的后端客观信号：
// 当前 Attempt 所属 Turn 的真实来源、人工 Turn 未读回复的定位，以及按上限标记已读不会误清后续自动消息。
func TestMutedCardFocusSignalsHTTPFlow(t *testing.T) {
	handler, pool, dataStore := newHTTPIntegration(t)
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
	project, err := dataStore.CreateProject(ctx, workspaceID, "Muted Focus Signals", "")
	if err != nil {
		t.Fatal(err)
	}
	agent, err := dataStore.CreateSource(ctx, workspaceID, domain.SourceKindCycleAgent, "Muted Focus Agent")
	if err != nil {
		t.Fatal(err)
	}

	newMutedCard := func(title string) db.Card {
		t.Helper()
		card, err := dataStore.CreateTodoCard(ctx, workspaceID, project.ID, humanSourceID, title, "", uuid.NullUUID{}, 1)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := dataStore.SetCardNotificationsMuted(ctx, workspaceID, card.ID, true); err != nil {
			t.Fatal(err)
		}
		return card
	}

	getCardSummary := func(cardID uuid.UUID) cardResponse {
		t.Helper()
		rec := doJSON(t, handler, http.MethodGet,
			"/api/v1/projects/"+project.ID.String()+"/cards", nil, cookie, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("list cards: %d %s", rec.Code, rec.Body.String())
		}
		var cards []cardResponse
		decodeRecorder(t, rec, &cards)
		for _, item := range cards {
			if item.ID == cardID.String() {
				return item
			}
		}
		t.Fatalf("card %s missing from summary", cardID)
		return cardResponse{}
	}

	// 1. 人工 Turn 排队中：必须保留 source=human 与 status=queued，前端才能区分“排队不算运行”。
	queuedCard := newMutedCard("Human queued")
	queuedTurn, err := dataStore.CreateHumanTurn(
		ctx, workspaceID, queuedCard.ID, humanSourceID, "手动排队一轮", "muted-human-queued", domain.DispatchModeEnqueue,
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO turn_attempts (
			id, workspace_id, card_id, turn_id, attempt_number, reason, runner_source_id, status
		) VALUES ($1, $2, $3, $4, 1, 'initial', $5, 'queued')
	`, uuid.New(), workspaceID, queuedCard.ID, queuedTurn.Turn.ID, agent.ID); err != nil {
		t.Fatal(err)
	}
	queuedSummary := getCardSummary(queuedCard.ID)
	if queuedSummary.CurrentAttemptStatus != "queued" || queuedSummary.CurrentAttemptTurnSource != "human" {
		t.Fatalf("queued human attempt summary: %+v", queuedSummary)
	}

	// 2. 人工发消息后真实 running：来源 human、状态 running。
	runningCard := newMutedCard("Human running")
	if _, err := dataStore.SubmitSessionComment(ctx, store.SubmitSessionCommentParams{
		WorkspaceID: workspaceID, CardID: runningCard.ID, AuthorSourceID: humanSourceID,
		Content: "帮我跑一下", IdempotencyKey: "muted-human-running", DispatchMode: domain.DispatchModeEnqueue,
	}); err != nil {
		t.Fatal(err)
	}
	runningClaim, err := dataStore.ClaimCardTurnAttempt(ctx, workspaceID, runningCard.ID, agent.ID, time.Now().UTC(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	runningSummary := getCardSummary(runningCard.ID)
	if runningSummary.CurrentAttemptStatus != "running" || runningSummary.CurrentAttemptTurnSource != "human" {
		t.Fatalf("running human attempt summary: %+v", runningSummary)
	}
	if _, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
		WorkspaceID: workspaceID, CardID: runningCard.ID, AttemptID: runningClaim.Attempt.ID,
		RunnerSourceID: agent.ID, IdempotencyKey: "muted-human-running-reply",
		Message: store.ReplyMessage{Type: "text", Content: "先回复一版", EndTurn: true}, FinishOnEnd: true,
	}); err != nil {
		t.Fatal(err)
	}

	// 3. 自动系统 Turn 真实 running：来源 system，不应被当成人工运行。
	systemCard := newMutedCard("System running")
	if _, err := dataStore.CreateSystemTurn(ctx, workspaceID, systemCard.ID, agent.ID, "自动推进", "muted-system-running"); err != nil {
		t.Fatal(err)
	}
	systemClaim, err := dataStore.ClaimCardTurnAttempt(ctx, workspaceID, systemCard.ID, agent.ID, time.Now().UTC(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	systemSummary := getCardSummary(systemCard.ID)
	if systemSummary.CurrentAttemptStatus != "running" || systemSummary.CurrentAttemptTurnSource != "system" {
		t.Fatalf("running system attempt summary: %+v", systemSummary)
	}
	if _, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
		WorkspaceID: workspaceID, CardID: systemCard.ID, AttemptID: systemClaim.Attempt.ID,
		RunnerSourceID: agent.ID, IdempotencyKey: "muted-system-running-reply",
		Message: store.ReplyMessage{Type: "text", Content: "自动回复", EndTurn: true}, FinishOnEnd: true,
	}); err != nil {
		t.Fatal(err)
	}
	afterSystemReply := getCardSummary(systemCard.ID)
	if afterSystemReply.UnreadHumanReplyEventID != nil || afterSystemReply.UnreadHumanReplySequence != nil {
		t.Fatalf("system reply must not be an unread human reply: %+v", afterSystemReply)
	}

	// 4. 人工回复未读后，又来了自动运行与新报告；仍保留人工回复定位；按上限读完后只清人工回复，自动未读仍保留。
	interleaved := newMutedCard("Human reply then auto")
	if _, err := dataStore.SubmitSessionComment(ctx, store.SubmitSessionCommentParams{
		WorkspaceID: workspaceID, CardID: interleaved.ID, AuthorSourceID: humanSourceID,
		Content: "请先检查磁盘", IdempotencyKey: "muted-interleaved-human", DispatchMode: domain.DispatchModeEnqueue,
	}); err != nil {
		t.Fatal(err)
	}
	humanClaim, err := dataStore.ClaimCardTurnAttempt(ctx, workspaceID, interleaved.ID, agent.ID, time.Now().UTC(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	humanReplyID, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
		WorkspaceID: workspaceID, CardID: interleaved.ID, AttemptID: humanClaim.Attempt.ID,
		RunnerSourceID: agent.ID, IdempotencyKey: "muted-interleaved-human-reply",
		Message: store.ReplyMessage{Type: "text", Content: "磁盘检查结果", EndTurn: true}, FinishOnEnd: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	afterHumanReply := getCardSummary(interleaved.ID)
	if afterHumanReply.UnreadHumanReplyEventID == nil ||
		*afterHumanReply.UnreadHumanReplyEventID != humanReplyID.String() ||
		afterHumanReply.UnreadHumanReplySequence == nil || *afterHumanReply.UnreadHumanReplySequence <= 0 {
		t.Fatalf("human reply not exposed for muted focus: %+v", afterHumanReply)
	}
	humanReplySequence := *afterHumanReply.UnreadHumanReplySequence

	if _, err := dataStore.CreateSystemTurn(ctx, workspaceID, interleaved.ID, agent.ID, "自动巡检报告", "muted-interleaved-system"); err != nil {
		t.Fatal(err)
	}
	autoClaim, err := dataStore.ClaimCardTurnAttempt(ctx, workspaceID, interleaved.ID, agent.ID, time.Now().UTC(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
		WorkspaceID: workspaceID, CardID: interleaved.ID, AttemptID: autoClaim.Attempt.ID,
		RunnerSourceID: agent.ID, IdempotencyKey: "muted-interleaved-system-reply",
		Message: store.ReplyMessage{Type: "text", Content: "自动生成的报告", EndTurn: true}, FinishOnEnd: true,
	}); err != nil {
		t.Fatal(err)
	}
	afterAuto := getCardSummary(interleaved.ID)
	if afterAuto.CurrentAttemptTurnSource != "" {
		// 运行结束后当前 Attempt 为空，来源应为空。
		t.Fatalf("finished auto attempt should not stay current: %+v", afterAuto)
	}
	if afterAuto.UnreadHumanReplyEventID == nil ||
		*afterAuto.UnreadHumanReplyEventID != humanReplyID.String() ||
		afterAuto.UnreadHumanReplySequence == nil ||
		*afterAuto.UnreadHumanReplySequence != humanReplySequence {
		t.Fatalf("auto reply must not replace unread human reply target: %+v", afterAuto)
	}
	if afterAuto.LatestMessageSequence == nil || *afterAuto.LatestMessageSequence <= humanReplySequence {
		t.Fatalf("expected later auto message sequence: %+v", afterAuto)
	}

	// 按人工回复序号标已读：游标只到人工回复，后续自动报告保持未读。
	readRec := doJSON(t, handler, http.MethodPost,
		"/api/v1/cards/"+interleaved.ID.String()+"/read?up_to_sequence="+itoa64(humanReplySequence),
		map[string]any{}, cookie, nil)
	if readRec.Code != http.StatusOK {
		t.Fatalf("mark read up to: %d %s", readRec.Code, readRec.Body.String())
	}
	var readResponse cardReadResponse
	decodeRecorder(t, readRec, &readResponse)
	if readResponse.LastReadMessageSequence != humanReplySequence || !readResponse.Unread {
		t.Fatalf("capped read response: %+v (want seq=%d unread=true)", readResponse, humanReplySequence)
	}
	afterCappedRead := getCardSummary(interleaved.ID)
	if afterCappedRead.UnreadHumanReplyEventID != nil || afterCappedRead.UnreadHumanReplySequence != nil {
		t.Fatalf("human reply should be cleared after capped read: %+v", afterCappedRead)
	}
	if afterCappedRead.Unread == nil || !*afterCappedRead.Unread {
		t.Fatalf("later auto message must remain unread after capped read: %+v", afterCappedRead)
	}
	if afterCappedRead.LastReadMessageSequence == nil || *afterCappedRead.LastReadMessageSequence != humanReplySequence {
		t.Fatalf("cursor advanced past human reply: %+v", afterCappedRead)
	}

	// 详情接口也要返回人工未读状态的一致性字段（清掉后应为空）。
	detailRec := doJSON(t, handler, http.MethodGet,
		"/api/v1/cards/"+interleaved.ID.String(), nil, cookie, nil)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("get card detail: %d %s", detailRec.Code, detailRec.Body.String())
	}
	var detail cardDetailResponse
	decodeRecorder(t, detailRec, &detail)
	if detail.Card.UnreadHumanReplyEventID != nil || detail.Card.Unread == nil || !*detail.Card.Unread {
		t.Fatalf("detail after capped read: %+v", detail.Card)
	}

	// 显式全量已读才清掉后续自动未读。
	fullRead := doJSON(t, handler, http.MethodPost,
		"/api/v1/cards/"+interleaved.ID.String()+"/read", map[string]any{}, cookie, nil)
	if fullRead.Code != http.StatusOK {
		t.Fatalf("mark read all: %d %s", fullRead.Code, fullRead.Body.String())
	}
	afterFullRead := getCardSummary(interleaved.ID)
	if afterFullRead.Unread == nil || *afterFullRead.Unread {
		t.Fatalf("full read should clear unread: %+v", afterFullRead)
	}
}

func itoa64(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [24]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
