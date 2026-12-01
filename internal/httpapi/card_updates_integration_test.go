package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
)

func TestCardUpdatesScopeAndDurableRevisions(t *testing.T) {
	handler, pool, dataStore := newHTTPIntegration(t)
	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]string{"password": httpIntegrationPassword}, nil, nil)
	cookie := responseCookie(t, login, sessionCookieName)
	var me identityResponse
	decodeRecorder(t, login, &me)
	ctx := context.Background()
	workspaceID := uuid.MustParse(me.Workspace.ID)
	sourceID := uuid.MustParse(me.Source.ID)
	project, err := dataStore.CreateProject(ctx, workspaceID, "Notifications", "")
	if err != nil {
		t.Fatal(err)
	}
	card, err := dataStore.CreateDiscussion(ctx, workspaceID, project.ID, sourceID)
	if err != nil {
		t.Fatal(err)
	}
	api := &API{pool: pool}
	revision := func() string {
		t.Helper()
		updates, err := api.cardUpdatesForSource(ctx, workspaceID, sourceID)
		if err != nil {
			t.Fatal(err)
		}
		if len(updates) != 1 || updates[0].ID != card.ID.String() {
			t.Fatalf("workspace snapshot = %+v", updates)
		}
		return updates[0].Revision
	}
	before := revision()
	if before != revision() {
		t.Fatal("unchanged card changed revision")
	}
	empty, err := api.cardUpdates(ctx, uuid.New())
	if err != nil || len(empty) != 0 {
		t.Fatalf("other workspace snapshot = %+v, %v", empty, err)
	}

	edited := doJSON(t, handler, http.MethodPatch, "/api/v1/cards/"+card.ID.String(), map[string]string{"title": "Updated title", "description": "Updated description"}, cookie, nil)
	if edited.Code != http.StatusOK {
		t.Fatalf("edit: %d %s", edited.Code, edited.Body.String())
	}
	afterEdit := revision()
	if afterEdit == before {
		t.Fatal("card metadata did not change revision")
	}
	turn, err := dataStore.CreateHumanTurn(ctx, workspaceID, card.ID, sourceID, "New message", uuid.NewString(), domain.DispatchModeEnqueue)
	if err != nil {
		t.Fatal(err)
	}
	afterMessage := revision()
	if afterMessage == afterEdit {
		t.Fatal("message did not change revision")
	}
	runner, err := dataStore.CreateSource(ctx, workspaceID, domain.SourceKindCycleAgent, "Runner")
	if err != nil {
		t.Fatal(err)
	}
	claim, err := dataStore.ClaimNextTurnAttempt(ctx, workspaceID, runner.ID, time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if claim == nil || claim.Turn.ID != turn.Turn.ID {
		t.Fatal("turn not claimed")
	}
	afterStart := revision()
	if afterStart == afterMessage {
		t.Fatal("attempt start did not change revision")
	}
	if err := dataStore.HeartbeatAttempt(ctx, workspaceID, card.ID, claim.Attempt.ID, time.Now(), time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE turn_attempts SET current_stage='Generating', updated_at=now() WHERE id=$1`, claim.Attempt.ID); err != nil {
		t.Fatal(err)
	}
	if revision() != afterStart {
		t.Fatal("heartbeat/stage should not trigger a notification")
	}
	if err := dataStore.FinishAttempt(ctx, workspaceID, card.ID, claim.Attempt.ID, domain.AttemptStatusFailed, "Test failure", time.Now()); err != nil {
		t.Fatal(err)
	}
	if revision() == afterStart {
		t.Fatal("attempt failure did not change revision")
	}
	if _, err := dataStore.CreateHumanTurn(ctx, workspaceID, card.ID, sourceID, "请给出结果", uuid.NewString(), domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	second, err := dataStore.ClaimNextTurnAttempt(ctx, workspaceID, runner.ID, time.Now(), time.Minute)
	if err != nil || second == nil {
		t.Fatalf("claim next turn: %v", err)
	}
	answer := strings.Repeat("检查完成", 60)
	if _, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
		WorkspaceID: workspaceID, CardID: card.ID, AttemptID: second.Attempt.ID,
		RunnerSourceID: runner.ID, Message: store.ReplyMessage{Type: "text", Content: answer, EndTurn: true},
		IdempotencyKey: "notification-final", FinishOnEnd: true,
	}); err != nil {
		t.Fatal(err)
	}
	updates, err := api.cardUpdatesForSource(ctx, workspaceID, sourceID)
	if err != nil {
		t.Fatal(err)
	}
	var update cardUpdate
	for _, candidate := range updates {
		if candidate.ID == card.ID.String() {
			update = candidate
			break
		}
	}
	if update.ID == "" {
		t.Fatalf("target card missing from updates: %+v", updates)
	}
	if update.MessagePreview != string([]rune(answer)[:180])+"…" {
		t.Fatalf("model reply preview = %q", update.MessagePreview)
	}
	if update.EventSequence == "0" || update.AttemptStatus != "completed" {
		t.Fatalf("model reply identity/status missing: %+v", update)
	}
	if _, err := dataStore.CreateHumanTurn(ctx, workspaceID, card.ID, sourceID, "请提供报告并确认", uuid.NewString(), domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	third, err := dataStore.ClaimNextTurnAttempt(ctx, workspaceID, runner.ID, time.Now(), time.Minute)
	if err != nil || third == nil {
		t.Fatalf("claim message previews: %v", err)
	}
	// 中间过程气泡（end_turn=false）不应进入通知摘要，保持上一轮最终回复摘要不变。
	if _, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
		WorkspaceID: workspaceID, CardID: card.ID, AttemptID: third.Attempt.ID,
		RunnerSourceID: runner.ID, Message: store.ReplyMessage{Type: "text", Content: "正在生成报告…", EndTurn: false},
		IdempotencyKey: uuid.NewString(),
	}); err != nil {
		t.Fatal(err)
	}
	updatesAfterProgress, err := api.cardUpdatesForSource(ctx, workspaceID, sourceID)
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range updatesAfterProgress {
		if candidate.ID == card.ID.String() && candidate.MessagePreview != update.MessagePreview {
			t.Fatalf("intermediate progress message should not overwrite notification preview: got %q, want %q", candidate.MessagePreview, update.MessagePreview)
		}
	}
	for _, message := range []store.ReplyMessage{
		{Type: "attachment", URL: "https://example.com/report.pdf", Alt: "检查报告", EndTurn: true},
		{Type: "text", Images: []string{"https://example.com/chart-1.png"}, EndTurn: true},
		{Type: "text", Images: []string{"https://example.com/chart-1.png", "https://example.com/chart-2.png"}, EndTurn: true},
		{Type: "choice", EndTurn: true, Widget: &store.ChoiceWidget{Question: "继续执行吗？", Options: []store.ChoiceOption{
			{Value: "yes", Label: "继续"}, {Value: "no", Label: "停止"},
		}}},
	} {
		if _, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
			WorkspaceID: workspaceID, CardID: card.ID, AttemptID: third.Attempt.ID,
			RunnerSourceID: runner.ID, Message: message, IdempotencyKey: uuid.NewString(),
		}); err != nil {
			t.Fatal(err)
		}
		updates, err := api.cardUpdatesForSource(ctx, workspaceID, sourceID)
		if err != nil {
			t.Fatal(err)
		}
		want := message.Alt
		if message.Widget != nil {
			want = message.Widget.Question
		} else if want == "" && len(message.Images) == 1 {
			want = "[图片]"
		} else if want == "" && len(message.Images) > 1 {
			want = "[2 张图片]"
		}
		var target cardUpdate
		for _, candidate := range updates {
			if candidate.ID == card.ID.String() {
				target = candidate
				break
			}
		}
		if target.ID == "" {
			t.Fatalf("target card missing from updates: %+v", updates)
		}
		if target.MessagePreview != want {
			t.Fatalf("%s notification preview=%q want=%q", message.Type, target.MessagePreview, want)
		}
	}

	ongoingCard, err := dataStore.CreateOngoingCard(ctx, workspaceID, project.ID, sourceID, "Soft Archive SSE", "", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}
	ongoingRev := func() string {
		t.Helper()
		updates, err := api.cardUpdatesForSource(ctx, workspaceID, sourceID)
		if err != nil {
			t.Fatal(err)
		}
		for _, candidate := range updates {
			if candidate.ID == ongoingCard.ID.String() {
				return candidate.Revision
			}
		}
		t.Fatalf("ongoing card %s missing from updates", ongoingCard.ID)
		return ""
	}
	sched, err := dataStore.CreateSchedule(ctx, workspaceID, ongoingCard.ID, domain.ScheduleRule{
		Frequency: domain.ScheduleDaily,
		Hour:      9,
		Minute:    0,
		Timezone:  "Asia/Shanghai",
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CreateScheduleTurn(ctx, workspaceID, sched.ID, time.Now().UTC(), "scheduled run"); err != nil {
		t.Fatal(err)
	}
	beforeArchiveRev := ongoingRev()
	if err := dataStore.DeleteSchedule(ctx, workspaceID, ongoingCard.ID, sched.ID); err != nil {
		t.Fatalf("soft-archive schedule: %v", err)
	}
	if afterArchiveRev := ongoingRev(); afterArchiveRev == beforeArchiveRev {
		t.Fatal("soft-archiving schedule did not change card update revision")
	}

	// 手动标记未读/已读只改变当前 human source 的 SSE read_revision，不污染工作空间级 Revision 与其他成员。
	otherHuman, err := dataStore.CreateSource(ctx, workspaceID, domain.SourceKindHuman, "Other Human")
	if err != nil {
		t.Fatal(err)
	}
	updateForSource := func(srcID uuid.UUID) cardUpdate {
		t.Helper()
		updates, err := api.cardUpdatesForSource(ctx, workspaceID, srcID)
		if err != nil {
			t.Fatal(err)
		}
		for _, candidate := range updates {
			if candidate.ID == ongoingCard.ID.String() {
				return candidate
			}
		}
		t.Fatalf("ongoing card %s missing from updates for source %s", ongoingCard.ID, srcID)
		return cardUpdate{}
	}
	beforeUnreadSelf := updateForSource(sourceID)
	beforeUnreadOther := updateForSource(otherHuman.ID)
	if _, err := dataStore.MarkCardUnread(ctx, workspaceID, ongoingCard.ID, sourceID); err != nil {
		t.Fatalf("mark card unread: %v", err)
	}
	afterUnreadSelf := updateForSource(sourceID)
	afterUnreadOther := updateForSource(otherHuman.ID)
	if afterUnreadSelf.ReadRevision == beforeUnreadSelf.ReadRevision {
		t.Fatal("marking card unread did not change self read_revision")
	}
	if afterUnreadSelf.Revision != beforeUnreadSelf.Revision {
		t.Fatal("marking card unread should not mutate workspace-level revision")
	}
	if afterUnreadOther.ReadRevision != beforeUnreadOther.ReadRevision {
		t.Fatal("marking card unread leaked read_revision change to another human source")
	}
	if _, err := dataStore.MarkCardRead(ctx, workspaceID, ongoingCard.ID, sourceID); err != nil {
		t.Fatalf("mark card read: %v", err)
	}
	if afterReadSelf := updateForSource(sourceID); afterReadSelf.ReadRevision == afterUnreadSelf.ReadRevision {
		t.Fatal("marking card read did not change self read_revision")
	}
}

func TestWorkspaceCardStreamDeliversUpdates(t *testing.T) {
	handler, _, dataStore := newHTTPIntegration(t)
	denied := doJSON(t, handler, http.MethodGet, "/api/v1/cards/updates/stream", nil, nil, nil)
	if denied.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated stream = %d", denied.Code)
	}
	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]string{"password": httpIntegrationPassword}, nil, nil)
	cookie := responseCookie(t, login, sessionCookieName)
	var me identityResponse
	decodeRecorder(t, login, &me)
	ctx := context.Background()
	workspaceID := uuid.MustParse(me.Workspace.ID)
	sourceID := uuid.MustParse(me.Source.ID)
	project, err := dataStore.CreateProject(ctx, workspaceID, "Notifications SSE", "")
	if err != nil {
		t.Fatal(err)
	}
	card, err := dataStore.CreateDiscussion(ctx, workspaceID, project.ID, sourceID)
	if err != nil {
		t.Fatal(err)
	}
	other, err := dataStore.CreateWorkspace(ctx, "Private")
	if err != nil {
		t.Fatal(err)
	}
	otherSource, err := dataStore.CreateSource(ctx, other.ID, domain.SourceKindHuman, "Other")
	if err != nil {
		t.Fatal(err)
	}
	otherProject, err := dataStore.CreateProject(ctx, other.ID, "Private", "")
	if err != nil {
		t.Fatal(err)
	}
	otherCard, err := dataStore.CreateDiscussion(ctx, other.ID, otherProject.ID, otherSource.ID)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	client := &http.Client{Timeout: 10 * time.Second}
	req, err := http.NewRequest(http.MethodGet, server.URL+"/api/v1/cards/updates/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d", response.StatusCode)
	}
	reader := bufio.NewReader(response.Body)
	snapshot := func() []cardUpdate {
		t.Helper()
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(line, "data: ") {
				var updates []cardUpdate
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &updates); err != nil {
					t.Fatal(err)
				}
				var selected *cardUpdate
				for i := range updates {
					if updates[i].ID == otherCard.ID.String() || updates[i].ProjectID != project.ID.String() {
						t.Fatalf("SSE leaked another workspace: %+v", updates)
					}
					if updates[i].ID == card.ID.String() {
						if selected != nil {
							t.Fatalf("SSE returned the same Card twice: %+v", updates)
						}
						selected = &updates[i]
					}
				}
				if selected == nil {
					t.Fatalf("SSE did not contain the target Card: %+v", updates)
				}
				// 当前项目可能包含自动创建的主聊天，不应以 Card 总数判断租户隔离。
				return []cardUpdate{*selected}
			}
		}
	}
	initial := snapshot()
	comment := doJSON(t, handler, http.MethodPost, "/api/v1/cards/"+card.ID.String()+"/comments", map[string]string{
		"content": "SSE update", "dispatch_mode": "enqueue",
	}, cookie, map[string]string{"Idempotency-Key": uuid.NewString()})
	if comment.Code != http.StatusCreated {
		t.Fatalf("submit message: %d %s", comment.Code, comment.Body.String())
	}
	changed := snapshot()
	if changed[0].Revision == initial[0].Revision {
		t.Fatal("SSE did not deliver updated revision")
	}
	// 用户 comment 不进入 MessagePreview（仅模型 message 触发推送摘要），因此 MessagePreview 保持为空。
	if changed[0].MessagePreview != "" {
		t.Fatalf("SSE user comment should not set message preview: %+v", changed[0])
	}
	// 新连接立即拿到当前快照，客户端可和断线前版本比较。
	reconnect, err := client.Do(req.Clone(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer reconnect.Body.Close()
	reconnectReader := bufio.NewReader(reconnect.Body)
	for {
		line, err := reconnectReader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "data: ") {
			if !strings.Contains(line, changed[0].Revision) {
				t.Fatalf("reconnect snapshot = %s", line)
			}
			break
		}
	}
}

func TestCardListAndDetailExposeClaimMetadataAndSSEWake(t *testing.T) {
	handler, _, dataStore := newHTTPIntegration(t)
	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]string{"password": httpIntegrationPassword}, nil, nil)
	cookie := responseCookie(t, login, sessionCookieName)
	var me identityResponse
	decodeRecorder(t, login, &me)

	ctx := context.Background()
	workspaceID := uuid.MustParse(me.Workspace.ID)
	sourceID := uuid.MustParse(me.Source.ID)
	project, err := dataStore.CreateProject(ctx, workspaceID, "Claim Indicator", "")
	if err != nil {
		t.Fatal(err)
	}
	card, err := dataStore.CreateTodoCard(ctx, workspaceID, project.ID, sourceID, "测试认领状态", "验证认领者与认领时间", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CreateHumanTurn(ctx, workspaceID, card.ID, sourceID, "开始处理", uuid.NewString(), domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	external, err := dataStore.CreateSource(ctx, workspaceID, domain.SourceKindOAuthClient, "Google Antigravity")
	if err != nil {
		t.Fatal(err)
	}

	// 启动工作区 SSE 流，验证外部 ClaimCardTurnAttempt 会立刻推送最新快照（无需等 45s 兜底轮询）。
	server := httptest.NewServer(handler)
	defer server.Close()
	sseCtx, cancelSSE := context.WithTimeout(ctx, 5*time.Second)
	defer cancelSSE()
	req, err := http.NewRequestWithContext(sseCtx, http.MethodGet, server.URL+"/api/v1/cards/updates/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	sseResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	reader := bufio.NewReader(sseResp.Body)
	readCardSnapshot := func() cardUpdate {
		t.Helper()
		for {
			line, readErr := reader.ReadString('\n')
			if readErr != nil {
				t.Fatalf("read SSE snapshot: %v", readErr)
			}
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var updates []cardUpdate
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &updates); err != nil {
				t.Fatal(err)
			}
			for _, item := range updates {
				if item.ID == card.ID.String() {
					return item
				}
			}
		}
	}

	beforeClaim := readCardSnapshot()
	if beforeClaim.AttemptStatus != "" {
		t.Fatalf("expected empty attempt status before claim, got %q", beforeClaim.AttemptStatus)
	}

	claimedAt := time.Date(2026, 12, 1, 14, 20, 30, 0, time.UTC)
	claim, err := dataStore.ClaimCardTurnAttempt(ctx, workspaceID, card.ID, external.ID, claimedAt, 2*time.Minute)
	if err != nil {
		t.Fatalf("claim external attempt: %v", err)
	}

	afterClaim := readCardSnapshot()
	if afterClaim.AttemptStatus != "running" || afterClaim.Revision == beforeClaim.Revision {
		t.Fatalf("expected SSE update with running status after external claim, got %+v (before=%+v)", afterClaim, beforeClaim)
	}

	// 验证默认列表接口（active+done 分片）与 all=true 接口均返回认领时间与认领者。
	for _, path := range []string{
		"/api/v1/projects/" + project.ID.String() + "/cards",
		"/api/v1/projects/" + project.ID.String() + "/cards?all=true",
	} {
		rec := doJSON(t, handler, http.MethodGet, path, nil, cookie, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body.String())
		}
		var list []cardResponse
		decodeRecorder(t, rec, &list)
		var found *cardResponse
		for i := range list {
			if list[i].ID == card.ID.String() {
				found = &list[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("card %s missing from %s", card.ID, path)
		}
		if found.CurrentAttemptStatus != "running" {
			t.Fatalf("%s status=%q want running", path, found.CurrentAttemptStatus)
		}
		if found.CurrentAttemptStartedAt == nil || !found.CurrentAttemptStartedAt.UTC().Equal(claimedAt) {
			t.Fatalf("%s started_at=%v want %v", path, found.CurrentAttemptStartedAt, claimedAt)
		}
		if found.CurrentAttemptRunnerName != "Google Antigravity" || found.CurrentAttemptRunnerKind != "oauth_client" {
			t.Fatalf("%s runner=%q (%q) want Google Antigravity (oauth_client)", path, found.CurrentAttemptRunnerName, found.CurrentAttemptRunnerKind)
		}
	}

	// 验证单卡详情接口同时在 card 与 current_attempt 中暴露认领元数据。
	detailRec := doJSON(t, handler, http.MethodGet, "/api/v1/cards/"+card.ID.String(), nil, cookie, nil)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("GET card detail: %d %s", detailRec.Code, detailRec.Body.String())
	}
	var detail cardDetailResponse
	decodeRecorder(t, detailRec, &detail)
	if detail.Card.CurrentAttemptStartedAt == nil || !detail.Card.CurrentAttemptStartedAt.UTC().Equal(claimedAt) {
		t.Fatalf("detail.card.current_attempt_started_at=%v want %v", detail.Card.CurrentAttemptStartedAt, claimedAt)
	}
	if detail.Card.CurrentAttemptRunnerName != "Google Antigravity" || detail.Card.CurrentAttemptRunnerKind != "oauth_client" {
		t.Fatalf("detail.card runner=%q (%q)", detail.Card.CurrentAttemptRunnerName, detail.Card.CurrentAttemptRunnerKind)
	}
	if detail.CurrentAttempt == nil || detail.CurrentAttempt.RunnerName != "Google Antigravity" || detail.CurrentAttempt.RunnerKind != "oauth_client" {
		t.Fatalf("detail.current_attempt=%+v", detail.CurrentAttempt)
	}

	// 完成后列表与详情的当前认领态自动清空。
	if err := dataStore.CompleteAttempt(ctx, workspaceID, card.ID, claim.Attempt.ID, external.ID, claimedAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	afterFinishRec := doJSON(t, handler, http.MethodGet, "/api/v1/projects/"+project.ID.String()+"/cards", nil, cookie, nil)
	if afterFinishRec.Code != http.StatusOK {
		t.Fatalf("GET cards after finish: %d", afterFinishRec.Code)
	}
	var listAfter []cardResponse
	decodeRecorder(t, afterFinishRec, &listAfter)
	for _, item := range listAfter {
		if item.ID == card.ID.String() {
			if item.CurrentAttemptStatus != "" || item.CurrentAttemptStartedAt != nil || item.CurrentAttemptRunnerName != "" {
				t.Fatalf("expected cleared claim fields after completion, got %+v", item)
			}
		}
	}
}
