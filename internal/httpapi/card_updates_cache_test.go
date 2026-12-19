package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/auth"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/realtime"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
)

func TestCardUpdatesCacheSingleflightAndVersionInvalidation(t *testing.T) {
	cache := newCardUpdatesCache()
	wsID := uuid.New()

	var (
		version atomic.Uint64
		loads   atomic.Int32
	)
	started := make(chan struct{})
	release := make(chan struct{})

	load := func(ctx context.Context) ([]cardUpdate, error) {
		n := loads.Add(1)
		if n == 1 {
			close(started)
			<-release
		}
		return []cardUpdate{{
			ID:             "card-1",
			Revision:       fmt.Sprintf("rev-%d-v%d", n, version.Load()),
			MessagePreview: "hello",
		}}, nil
	}

	// 同版本下 8 个并发请求只触发一次底层 load。
	const workers = 8
	var wg sync.WaitGroup
	results := make([][]cardUpdate, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = cache.getOrLoad(context.Background(), wsID, version.Load(), version.Load, load)
		}(i)
	}
	<-started
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := loads.Load(); got != 1 {
		t.Fatalf("concurrent loads = %d, want 1", got)
	}
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d err = %v", i, errs[i])
		}
		if len(results[i]) != 1 || results[i][0].Revision != "rev-1-v0" {
			t.Fatalf("worker %d got %+v", i, results[i])
		}
	}

	// 同一版本再次读取直接命中缓存，不触发新查询。
	cached, err := cache.getOrLoad(context.Background(), wsID, version.Load(), version.Load, load)
	if err != nil {
		t.Fatal(err)
	}
	if loads.Load() != 1 || cached[0].Revision != "rev-1-v0" {
		t.Fatalf("cache hit failed: loads=%d got=%+v", loads.Load(), cached)
	}

	// 版本递增（对应 NotifyWorkspace）后立刻穿透缓存加载新快照。
	version.Add(1)
	fresh, err := cache.getOrLoad(context.Background(), wsID, version.Load(), version.Load, load)
	if err != nil {
		t.Fatal(err)
	}
	if loads.Load() != 2 || fresh[0].Revision != "rev-2-v1" {
		t.Fatalf("version invalidation failed: loads=%d got=%+v", loads.Load(), fresh)
	}
}

func TestCardUpdatesCacheDoesNotBackfillStaleVersion(t *testing.T) {
	cache := newCardUpdatesCache()
	wsID := uuid.New()

	var (
		version atomic.Uint64
		loads   atomic.Int32
	)
	entered := make(chan struct{})
	release := make(chan struct{})

	// 模拟 v0 正在查询期间发生了写入（版本升为 v1）：v0 返回后绝不能污染缓存。
	done := make(chan []cardUpdate, 1)
	go func() {
		res, err := cache.getOrLoad(context.Background(), wsID, 0, version.Load, func(context.Context) ([]cardUpdate, error) {
			loads.Add(1)
			close(entered)
			<-release
			return []cardUpdate{{ID: "c", Revision: "stale-v0"}}, nil
		})
		if err != nil {
			t.Errorf("v0 load err: %v", err)
		}
		done <- res
	}()

	<-entered
	version.Store(1)
	close(release)
	<-done

	if _, ok := cache.get(wsID, 0, time.Now()); ok {
		t.Fatal("stale v0 entry must not be cached after version advanced")
	}
	if _, ok := cache.get(wsID, 1, time.Now()); ok {
		t.Fatal("v1 entry must not be populated by v0 query")
	}
	res, err := cache.getOrLoad(context.Background(), wsID, 1, version.Load, func(context.Context) ([]cardUpdate, error) {
		loads.Add(1)
		return []cardUpdate{{ID: "c", Revision: "fresh-v1"}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if loads.Load() != 2 || res[0].Revision != "fresh-v1" {
		t.Fatalf("expected fresh load for v1, loads=%d res=%+v", loads.Load(), res)
	}
}

func TestCardUpdatesPreviewAndIntermediateBubbleFallback(t *testing.T) {
	handler, pool, dataStore := newHTTPIntegration(t)
	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]string{"password": httpIntegrationPassword}, nil, nil)
	var me identityResponse
	decodeRecorder(t, login, &me)

	ctx := context.Background()
	wsID := uuid.MustParse(me.Workspace.ID)
	humanID := uuid.MustParse(me.Source.ID)
	runner, err := dataStore.CreateSource(ctx, wsID, domain.SourceKindCycleAgent, "Runner")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, wsID, "Fallback Preview", "")
	if err != nil {
		t.Fatal(err)
	}
	card, err := dataStore.CreateDiscussion(ctx, wsID, project.ID, humanID)
	if err != nil {
		t.Fatal(err)
	}

	live := realtime.NewHub()
	dataStore.SetWorkspaceChangedNotifier(live.NotifyWorkspace)
	api := &API{pool: pool, store: dataStore, live: live, updatesCache: newCardUpdatesCache()}

	// 第一轮：完成一条有效可通知答复。
	if _, err := dataStore.CreateHumanTurn(ctx, wsID, card.ID, humanID, "第一问", uuid.NewString(), domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	first, err := dataStore.ClaimNextTurnAttempt(ctx, wsID, runner.ID, time.Now(), time.Minute)
	if err != nil || first == nil {
		t.Fatalf("claim first: %v", err)
	}
	if _, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
		WorkspaceID: wsID, CardID: card.ID, AttemptID: first.Attempt.ID, RunnerSourceID: runner.ID,
		Message: store.ReplyMessage{Type: "text", Content: "上一轮最终有效结论", EndTurn: true},
		IdempotencyKey: uuid.NewString(), FinishOnEnd: true,
	}); err != nil {
		t.Fatal(err)
	}

	// 第二轮运行中：连续写入多条 end_turn=false 中间气泡，以及一条带 preview=true 的历史消息事件。
	if _, err := dataStore.CreateHumanTurn(ctx, wsID, card.ID, humanID, "第二问", uuid.NewString(), domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	second, err := dataStore.ClaimNextTurnAttempt(ctx, wsID, runner.ID, time.Now(), time.Minute)
	if err != nil || second == nil {
		t.Fatalf("claim second: %v", err)
	}
	for i := 0; i < 3; i++ {
		if _, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
			WorkspaceID: wsID, CardID: card.ID, AttemptID: second.Attempt.ID, RunnerSourceID: runner.ID,
			Message: store.ReplyMessage{Type: "text", Content: fmt.Sprintf("过程汇报 %d", i+1), EndTurn: false},
			IdempotencyKey: uuid.NewString(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO events (id, workspace_id, card_id, event_type, actor_source_id, attempt_id, content, message, idempotency_key)
VALUES ($1, $2, $3, 'message', $4, $5, '草稿流式预览', '{"type":"text","preview":true,"end_turn":true}', $6)`,
		uuid.New(), wsID, card.ID, runner.ID, second.Attempt.ID, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	live.NotifyWorkspace(wsID)

	findCard := func(srcID uuid.UUID) cardUpdate {
		t.Helper()
		updates, err := api.cardUpdatesForSource(ctx, wsID, srcID)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range updates {
			if u.ID == card.ID.String() {
				return u
			}
		}
		t.Fatalf("card %s missing", card.ID)
		return cardUpdate{}
	}

	// 运行期间 preview=true 与 end_turn=false 都必须被跳过，准确回退到上一条有效答复。
	got := findCard(humanID)
	if got.MessagePreview != "上一轮最终有效结论" {
		t.Fatalf("preview fallback while running = %q, want %q", got.MessagePreview, "上一轮最终有效结论")
	}

	// 已读游标解耦验证：标记未读仅变化当前 humanID 的 ReadRevision，不触发工作区版本号变化。
	otherHuman, err := dataStore.CreateSource(ctx, wsID, domain.SourceKindHuman, "Other")
	if err != nil {
		t.Fatal(err)
	}
	beforeVer := live.WorkspaceVersion(wsID)
	if _, err := dataStore.MarkCardUnread(ctx, wsID, card.ID, humanID); err != nil {
		t.Fatal(err)
	}
	live.NotifyWorkspaceSSE(wsID)
	if afterVer := live.WorkspaceVersion(wsID); afterVer != beforeVer {
		t.Fatalf("NotifyWorkspaceSSE changed workspace version: %d -> %d", beforeVer, afterVer)
	}
	humanView := findCard(humanID)
	otherView := findCard(otherHuman.ID)
	if humanView.Revision != otherView.Revision {
		t.Fatalf("workspace revision diverged across sources: %s vs %s", humanView.Revision, otherView.Revision)
	}
	if !strings.HasSuffix(humanView.ReadRevision, ":true") || !strings.HasSuffix(otherView.ReadRevision, ":false") {
		t.Fatalf("read revisions not isolated: human=%q other=%q", humanView.ReadRevision, otherView.ReadRevision)
	}

	// 当第二轮结束后，即使未显式传 end_turn=true，最后一条非 preview 中间消息也会成为最终可见摘要，
	// 而 preview=true 的草稿仍必须被忽略。
	if err := dataStore.FinishAttempt(ctx, wsID, card.ID, second.Attempt.ID, domain.AttemptStatusCompleted, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	afterFinish := findCard(humanID)
	if afterFinish.MessagePreview != "过程汇报 3" {
		t.Fatalf("preview after attempt completion = %q, want %q", afterFinish.MessagePreview, "过程汇报 3")
	}
}

// previewFallbackFixture 固化“上一轮已交出有效结论、本轮正在运行”的卡片现场，
// 让预览回退的边界用例只描述各自的差异条件，不必重复搭建登录、项目与两轮 Turn。
type previewFallbackFixture struct {
	ctx       context.Context
	api       *API
	pool      *sqldb.DB
	dataStore *store.Store
	live      *realtime.Hub
	wsID      uuid.UUID
	humanID   uuid.UUID
	runnerID  uuid.UUID
	cardID    uuid.UUID
	runningID uuid.UUID
}

func newPreviewFallbackFixture(t *testing.T) *previewFallbackFixture {
	t.Helper()
	handler, pool, dataStore := newHTTPIntegration(t)
	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]string{"password": httpIntegrationPassword}, nil, nil)
	var me identityResponse
	decodeRecorder(t, login, &me)

	ctx := context.Background()
	wsID := uuid.MustParse(me.Workspace.ID)
	humanID := uuid.MustParse(me.Source.ID)
	runner, err := dataStore.CreateSource(ctx, wsID, domain.SourceKindCycleAgent, "Runner")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, wsID, "Fallback Preview", "")
	if err != nil {
		t.Fatal(err)
	}
	card, err := dataStore.CreateDiscussion(ctx, wsID, project.ID, humanID)
	if err != nil {
		t.Fatal(err)
	}

	live := realtime.NewHub()
	dataStore.SetWorkspaceChangedNotifier(live.NotifyWorkspace)
	f := &previewFallbackFixture{
		ctx: ctx, api: &API{pool: pool, store: dataStore, live: live, updatesCache: newCardUpdatesCache()},
		pool: pool, dataStore: dataStore, live: live,
		wsID: wsID, humanID: humanID, runnerID: runner.ID, cardID: card.ID,
	}

	// 第一轮：结束时给出 end_turn=true 的有效结论。
	firstID := f.startTurn(t, "第一问", domain.DispatchModeEnqueue)
	if _, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
		WorkspaceID: wsID, CardID: card.ID, AttemptID: firstID, RunnerSourceID: runner.ID,
		Message: store.ReplyMessage{Type: "text", Content: "上一轮最终有效结论", EndTurn: true},
		IdempotencyKey: uuid.NewString(), FinishOnEnd: true,
	}); err != nil {
		t.Fatal(err)
	}

	// 第二轮：运行中，只写 end_turn=false 的中间气泡。
	f.runningID = f.startTurn(t, "第二问", domain.DispatchModeEnqueue)
	for i := 0; i < 3; i++ {
		if _, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
			WorkspaceID: wsID, CardID: card.ID, AttemptID: f.runningID, RunnerSourceID: runner.ID,
			Message: store.ReplyMessage{Type: "text", Content: fmt.Sprintf("过程汇报 %d", i+1), EndTurn: false},
			IdempotencyKey: uuid.NewString(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// startTurn 以人类身份投递一轮对话，并领取这一轮的 Attempt。
func (f *previewFallbackFixture) startTurn(t *testing.T, content string, mode domain.DispatchMode) uuid.UUID {
	t.Helper()
	if _, err := f.dataStore.CreateHumanTurn(f.ctx, f.wsID, f.cardID, f.humanID, content, uuid.NewString(), mode); err != nil {
		t.Fatal(err)
	}
	claim, err := f.dataStore.ClaimNextTurnAttempt(f.ctx, f.wsID, f.runnerID, time.Now(), time.Minute)
	if err != nil || claim == nil {
		t.Fatalf("claim attempt for %q: %v", content, err)
	}
	return claim.Attempt.ID
}

// preview 走生产路径读取当前人工视角下的卡片预览。
func (f *previewFallbackFixture) preview(t *testing.T) cardUpdate {
	t.Helper()
	updates, err := f.api.cardUpdatesForSource(f.ctx, f.wsID, f.humanID)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range updates {
		if u.ID == f.cardID.String() {
			return u
		}
	}
	t.Fatalf("card %s missing from card updates", f.cardID)
	return cardUpdate{}
}

// 主线 CI 曾偶发在运行期把「过程汇报 3」当成卡片预览：SQLite 的 created_at 只精确到毫秒，
// 同一张卡的两轮 Attempt 落在同一毫秒时，“卡片最新 Attempt”会退化成 UUID 随机序，
// 借用它判断气泡是否定稿就会把运行中的中间气泡放出来。这里人为对齐两个 Attempt 的 created_at，
// 稳定复现该边界，要求预览仍然锚定在上一轮有效结论上。
func TestCardUpdatesPreviewIgnoresRunningBubblesWhenAttemptsShareCreatedAt(t *testing.T) {
	// 同刻创建的“最新 Attempt”退化成 UUID 随机序，单张卡只能碰运气命中错序，
	// 因此用多张互相独立的卡把“任一错序都会翻车”的条件压成稳定可复现。
	const tiedCards = 8
	for i := 0; i < tiedCards; i++ {
		f := newPreviewFallbackFixture(t)
		if _, err := f.pool.Exec(f.ctx, `
UPDATE turn_attempts
SET created_at = (SELECT MIN(created_at) FROM turn_attempts WHERE workspace_id = $1 AND card_id = $2)
WHERE workspace_id = $1 AND card_id = $2`, f.wsID, f.cardID); err != nil {
			t.Fatal(err)
		}
		f.live.NotifyWorkspace(f.wsID)

		if got := f.preview(t).MessagePreview; got != "上一轮最终有效结论" {
			t.Fatalf("card %d: preview while running = %q, want %q", i, got, "上一轮最终有效结论")
		}

		// 本轮结束后，最后一条非预览气泡才成为卡片摘要。
		if err := f.dataStore.FinishAttempt(f.ctx, f.wsID, f.cardID, f.runningID, domain.AttemptStatusCompleted, "", time.Now()); err != nil {
			t.Fatal(err)
		}
		f.live.NotifyWorkspace(f.wsID)
		if got := f.preview(t).MessagePreview; got != "过程汇报 3" {
			t.Fatalf("card %d: preview after attempt completion = %q, want %q", i, got, "过程汇报 3")
		}
	}
}

// 被人类插话替代（superseded）的 Attempt 里留下的中间气泡不是有效结论：
// 旧 Attempt 已经不在运行，后续轮次也不能把它的过程汇报翻成卡片预览。
func TestCardUpdatesPreviewIgnoresSupersededAttemptBubbles(t *testing.T) {
	f := newPreviewFallbackFixture(t)
	interruptID := f.startTurn(t, "第三问", domain.DispatchModeInterrupt)
	if interruptID == f.runningID {
		t.Fatal("interrupting human turn must claim a new attempt, not the superseded one")
	}
	f.live.NotifyWorkspace(f.wsID)

	if got := f.preview(t).MessagePreview; got != "上一轮最终有效结论" {
		t.Fatalf("preview after interrupting turn = %q, want %q", got, "上一轮最终有效结论")
	}
}

func TestStreamCardUpdatesCoalescesRapidBurstWithoutDroppingFinalSnapshot(t *testing.T) {
	_, pool, dataStore := newHTTPIntegration(t)
	authService, err := auth.New(pool, auth.Config{AdminPassword: httpIntegrationPassword})
	if err != nil {
		t.Fatal(err)
	}
	live := realtime.NewHub()
	dataStore.SetWorkspaceChangedNotifier(live.NotifyWorkspace)

	apiServer := New(pool, dataStore, authService, Config{Live: live})
	server := httptest.NewServer(apiServer.Handler())
	defer server.Close()

	loginReq, _ := http.NewRequest(http.MethodPost, server.URL+"/api/v1/auth/login", strings.NewReader(`{"password":"`+httpIntegrationPassword+`"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginResp, err := http.DefaultClient.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	var me identityResponse
	if err := json.NewDecoder(loginResp.Body).Decode(&me); err != nil {
		t.Fatal(err)
	}
	loginResp.Body.Close()
	var sessionCookie *http.Cookie
	for _, c := range loginResp.Cookies() {
		if c.Name == sessionCookieName {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatal("missing session cookie")
	}

	ctx := context.Background()
	wsID := uuid.MustParse(me.Workspace.ID)
	humanID := uuid.MustParse(me.Source.ID)
	project, err := dataStore.CreateProject(ctx, wsID, "Burst Project", "")
	if err != nil {
		t.Fatal(err)
	}
	card, err := dataStore.CreateDiscussion(ctx, wsID, project.ID, humanID)
	if err != nil {
		t.Fatal(err)
	}

	streamCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, server.URL+"/api/v1/cards/updates/stream", nil)
	req.AddCookie(sessionCookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	snapshots := make(chan []cardUpdate, 32)
	go func() {
		buf := make([]byte, 0, 4096)
		tmp := make([]byte, 4096)
		for {
			n, err := resp.Body.Read(tmp)
			if n > 0 {
				buf = append(buf, tmp[:n]...)
				for {
					idx := strings.Index(string(buf), "\n\n")
					if idx < 0 {
						break
					}
					frame := string(buf[:idx])
					buf = buf[idx+2:]
					for _, line := range strings.Split(frame, "\n") {
						if strings.HasPrefix(line, "data: ") {
							var updates []cardUpdate
							if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &updates); err == nil {
								snapshots <- updates
							}
						}
					}
				}
			}
			if err != nil {
				close(snapshots)
				return
			}
		}
	}()

	// 首帧初始快照。
	select {
	case <-snapshots:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial snapshot")
	}

	// 短时间内连续修改 6 次标题，验证：合并防抖减少中间快照数量，同时尾沿绝不丢失最终标题。
	for i := 1; i <= 6; i++ {
		title := fmt.Sprintf("Burst Title %d", i)
		if _, err := dataStore.UpdateCardText(ctx, wsID, card.ID, title, ""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(15 * time.Millisecond)
	}

	var (
		receivedCount int
		sawFinal      bool
	)
	deadline := time.After(2 * time.Second)
	for !sawFinal {
		select {
		case snap, ok := <-snapshots:
			if !ok {
				t.Fatal("stream closed before final snapshot")
			}
			receivedCount++
			for _, u := range snap {
				if u.ID == card.ID.String() && u.Title == "Burst Title 6" {
					sawFinal = true
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for Burst Title 6, received %d snapshots", receivedCount)
		}
	}
	if receivedCount >= 6 {
		t.Fatalf("expected burst coalescing to emit fewer than 6 snapshots, got %d", receivedCount)
	}
}

func TestStreamPollCombinedQueryDetectsEventAndAttemptTransitions(t *testing.T) {
	_, pool, dataStore := newHTTPIntegration(t)
	ctx := context.Background()
	ws, err := dataStore.CreateWorkspace(ctx, "Stream Poll Workspace")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, ws.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	runner, err := dataStore.CreateSource(ctx, ws.ID, domain.SourceKindCycleAgent, "Runner")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, ws.ID, "Stream Project", "")
	if err != nil {
		t.Fatal(err)
	}
	card, err := dataStore.CreateDiscussion(ctx, ws.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}

	api := &API{pool: pool, store: dataStore}
	var (
		lastSeq   int64
		lastStage string
		emitted   []realtime.Event
	)
	send := func(ev realtime.Event, _ int64) bool {
		emitted = append(emitted, ev)
		return true
	}

	// 尚无 Turn / Attempt 时不得报错，也不得误报 attempt 事件；
	// 注意 CreateDiscussion 已创建初始事件，所以这里先记录初始 lastSeq。
	if err := api.streamPoll(ctx, ws.ID, card.ID, &lastSeq, &lastStage, send); err != nil {
		t.Fatalf("empty streamPoll: %v", err)
	}
	for _, ev := range emitted {
		if ev.Type != "event.created" {
			t.Fatalf("unexpected event on empty card: %+v", ev)
		}
	}
	emitted = nil

	// 写入一条事件并认领执行，验证单次 streamPoll 能同时感知 event.created、attempt.stage 与 attempt.finished。
	if _, err := dataStore.CreateHumanTurn(ctx, ws.ID, card.ID, human.ID, "hello", uuid.NewString(), domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	claim, err := dataStore.ClaimNextTurnAttempt(ctx, ws.ID, runner.ID, time.Now(), time.Minute)
	if err != nil || claim == nil {
		t.Fatalf("claim: %v", err)
	}
	if _, _, err := dataStore.PublishReply(ctx, store.PublishReplyParams{
		WorkspaceID: ws.ID, CardID: card.ID, AttemptID: claim.Attempt.ID, RunnerSourceID: runner.ID,
		Message: store.ReplyMessage{Type: "text", Content: "reply", EndTurn: false}, IdempotencyKey: uuid.NewString(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := api.streamPoll(ctx, ws.ID, card.ID, &lastSeq, &lastStage, send); err != nil {
		t.Fatalf("running streamPoll: %v", err)
	}
	if len(emitted) != 2 || emitted[0].Type != "event.created" || emitted[1].Type != "attempt.stage" || emitted[1].AttemptID != claim.Attempt.ID.String() {
		t.Fatalf("emitted after reply+claim = %+v (lastSeq=%d, lastStage=%q)", emitted, lastSeq, lastStage)
	}
	emitted = nil

	// 幂等复查：无变化时不重复发事件。
	if err := api.streamPoll(ctx, ws.ID, card.ID, &lastSeq, &lastStage, send); err != nil {
		t.Fatalf("noop streamPoll: %v", err)
	}
	if len(emitted) != 0 {
		t.Fatalf("expected no duplicate events, got %+v", emitted)
	}

	// Attempt 完成后应发出 attempt.finished。
	if err := dataStore.FinishAttempt(ctx, ws.ID, card.ID, claim.Attempt.ID, domain.AttemptStatusCompleted, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := api.streamPoll(ctx, ws.ID, card.ID, &lastSeq, &lastStage, send); err != nil {
		t.Fatalf("finished streamPoll: %v", err)
	}
	foundFinished := false
	for _, ev := range emitted {
		if ev.Type == "attempt.finished" && ev.AttemptID == claim.Attempt.ID.String() {
			foundFinished = true
		}
	}
	if !foundFinished {
		t.Fatalf("expected attempt.finished, got %+v", emitted)
	}
}

func BenchmarkCardUpdatesSnapshot(b *testing.B) {
	ctx := context.Background()
	pool, err := sqldb.OpenURL(ctx, "sqlite://"+filepath.Join(b.TempDir(), "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer pool.Close()
	if err := sqldb.MigrateUp(ctx, pool, ""); err != nil {
		b.Fatal(err)
	}
	dataStore := store.New(pool)
	ws, err := dataStore.CreateWorkspace(ctx, "Bench Workspace")
	if err != nil {
		b.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, ws.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		b.Fatal(err)
	}
	runner, err := dataStore.CreateSource(ctx, ws.ID, domain.SourceKindCycleAgent, "Runner")
	if err != nil {
		b.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, ws.ID, "Bench Project", "")
	if err != nil {
		b.Fatal(err)
	}

	// 构造 60 张卡片 × 30 条历史消息（1800 条 message 事件）模拟活跃工作区负载。
	for i := 0; i < 60; i++ {
		card, err := dataStore.CreateTodoCard(ctx, ws.ID, project.ID, human.ID, fmt.Sprintf("Card %02d", i), "", uuid.NullUUID{}, 1)
		if err != nil {
			b.Fatal(err)
		}
		for j := 0; j < 30; j++ {
			if _, err := pool.Exec(ctx, `
INSERT INTO events (id, workspace_id, card_id, event_type, actor_source_id, content, message, idempotency_key)
VALUES ($1, $2, $3, 'message', $4, $5, '{"type":"text","end_turn":true}', $6)`,
				uuid.New(), ws.ID, card.ID, runner.ID, fmt.Sprintf("card %d message %d payload body", i, j), uuid.NewString()); err != nil {
				b.Fatal(err)
			}
		}
	}

	b.Run("uncached_db_query", func(b *testing.B) {
		api := &API{pool: pool, store: dataStore}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			updates, err := api.cardUpdatesForSource(ctx, ws.ID, human.ID)
			if err != nil || len(updates) != 60 {
				b.Fatalf("updates=%d err=%v", len(updates), err)
			}
		}
	})

	b.Run("cached_shared_snapshot", func(b *testing.B) {
		live := realtime.NewHub()
		api := &API{pool: pool, store: dataStore, live: live, updatesCache: newCardUpdatesCache()}
		if _, err := api.cardUpdatesForSource(ctx, ws.ID, human.ID); err != nil {
			b.Fatal(err)
		}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			updates, err := api.cardUpdatesForSource(ctx, ws.ID, human.ID)
			if err != nil || len(updates) != 60 {
				b.Fatalf("updates=%d err=%v", len(updates), err)
			}
		}
	})
}
