package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/overview"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
)

func insertOverviewCheckinRow(t *testing.T, pool *sqldb.DB, workspaceID, cardID, actorID uuid.UUID, status string) uuid.UUID {
	t.Helper()
	eventID := uuid.New()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO events (id, workspace_id, card_id, event_type, actor_source_id, content, checkin_status)
		VALUES ($1, $2, $3, 'checkin', $4, $5, $6)
	`, eventID, workspaceID, cardID, actorID, "巡检："+status, status)
	if err != nil {
		t.Fatalf("insert checkin: %v", err)
	}
	return eventID
}

func decodeOverviewView(t *testing.T, body []byte) overview.View {
	t.Helper()
	var view overview.View
	if err := json.Unmarshal(body, &view); err != nil {
		t.Fatalf("decode overview response: %v body=%s", err, string(body))
	}
	return view
}

func TestProjectOverviewEndpoint_NoModelFallbackAndWorkspaceIsolation(t *testing.T) {
	handler, pool, dataStore := newHTTPIntegration(t)
	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]any{"password": httpIntegrationPassword}, nil, nil)
	if login.Code != http.StatusOK {
		t.Fatal(login.Body.String())
	}
	cookie := login.Result().Cookies()[0]
	var person identityResponse
	decodeRecorder(t, login, &person)
	workspaceID := uuid.MustParse(person.Workspace.ID)
	humanSourceID := uuid.MustParse(person.Source.ID)
	ctx := context.Background()

	project, err := dataStore.CreateProject(ctx, workspaceID, "Overview API Project", "")
	if err != nil {
		t.Fatal(err)
	}
	alert, err := dataStore.CreateOngoingCard(ctx, workspaceID, project.ID, humanSourceID, "磁盘巡检", "", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}
	insertOverviewCheckinRow(t, pool, workspaceID, alert.ID, humanSourceID, "critical")
	healthy, err := dataStore.CreateOngoingCard(ctx, workspaceID, project.ID, humanSourceID, "备份巡检", "", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}
	insertOverviewCheckinRow(t, pool, workspaceID, healthy.ID, humanSourceID, "healthy")
	review, err := dataStore.CreateTodoCard(ctx, workspaceID, project.ID, humanSourceID, "待验收任务", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE cards SET todo_state = 'review' WHERE workspace_id = $1 AND id = $2`, workspaceID, review.ID); err != nil {
		t.Fatal(err)
	}

	// 1. 未配置模型：明确返回 no_model，并回退到程序核实事实。
	resp := doJSON(t, handler, http.MethodGet, "/api/v1/projects/"+project.ID.String()+"/overview", nil, cookie, nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("overview status=%d body=%s", resp.Code, resp.Body.String())
	}
	view := decodeOverviewView(t, resp.Body.Bytes())
	if view.State != overview.StateNoModel || view.SummarySource != overview.SummarySourceProgram || view.Layout.Source != overview.LayoutSourceProgram {
		t.Fatalf("expected no_model program fallback, got %+v", view)
	}
	// 没有任何 AI 概览时不再用计数拼一段总述：摘要留空，由前端按 state 给诚实的等待/失败提示。
	if view.Summary != "" || view.GeneratedAt != nil {
		t.Fatalf("no-model view must not invent a summary or AI timestamp: %+v", view)
	}
	if view.Counts.Critical != 1 || view.Counts.Review != 1 || view.Counts.CheckinTotal != 2 || view.Counts.RoutineHealthy != 1 {
		t.Fatalf("program counts wrong: %+v", view.Counts)
	}
	sections := make([]string, 0)
	for _, section := range view.Layout.Sections {
		sections = append(sections, section.Component+":"+section.Title)
	}
	if len(sections) < 4 || sections[1] != "attention_list:需要处理的异常" {
		t.Fatalf("program layout order wrong: %v", sections)
	}
	if len(view.Items) != 2 || view.Items[0].CardID != alert.ID.String() || view.Items[0].Status != overview.StatusCritical {
		t.Fatalf("program facts must show without model: %+v", view.Items)
	}
	if view.Items[0].AIRefined || view.Items[0].NextStep == "" {
		t.Fatalf("fallback item must carry program next step: %+v", view.Items[0])
	}
	if view.Items[1].CardID != review.ID.String() || view.Items[1].Status != overview.StatusReview {
		t.Fatalf("review todo must be listed after alert: %+v", view.Items[1])
	}
	if len(view.Routine.HealthyOngoings) != 1 || view.Routine.HealthyOngoings[0].CardID != healthy.ID.String() {
		t.Fatalf("healthy ongoing should be folded: %+v", view.Routine)
	}

	// 2. 配置模型并写入一份 AI 快照后返回 ready，并保留 AI 改写与来源入口。
	if _, err := dataStore.SaveAgentSettings(ctx, workspaceID, store.AgentSettingsInput{
		Routes: []store.ModelRouteInput{{
			Enabled: true, ProviderType: "openai_compatible",
			ProviderBaseURL: "https://example.com/v1", Model: "overview-test",
		}},
	}); err != nil {
		t.Fatalf("save agent settings: %v", err)
	}
	source, err := dataStore.LoadProjectOverviewSource(ctx, workspaceID, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	facts := overview.BuildFacts(source)
	if len(facts) != 2 {
		t.Fatalf("expected 2 facts, got %+v", facts)
	}
	fingerprint := overview.FingerprintSource(source)
	storedItems := []overview.StoredItem{{
		Key: "fact:" + facts[0].Key, FactKey: facts[0].Key, CardID: alert.ID.String(),
		Title: "磁盘只剩 3%", NextStep: "先确认写入已暂停",
	}}
	if err := dataStore.WithProjectOverviewLock(ctx, workspaceID, project.ID, func(ctx context.Context, session store.OverviewSession) error {
		sections := []overview.LayoutSection{{Component: overview.ComponentAttentionList, Emphasis: overview.EmphasisPrimary, Title: "需要处理的异常", ItemIDs: []string{facts[0].Key}, Actions: []string{overview.ActionOpenCard}}}
		return session.SaveResult(ctx, fingerprint, "磁盘空间告急，另有验收等你确认。", storedItems, []overview.StoredRoutineNote{}, sections)
	}); err != nil {
		t.Fatalf("seed overview snapshot: %v", err)
	}
	resp = doJSON(t, handler, http.MethodGet, "/api/v1/projects/"+project.ID.String()+"/overview", nil, cookie, nil)
	view = decodeOverviewView(t, resp.Body.Bytes())
	if view.State != overview.StateReady || view.SummarySource != "ai" || view.Summary != "磁盘空间告急，另有验收等你确认。" {
		t.Fatalf("expected ready AI overview, got %+v", view)
	}
	if view.GeneratedAt == nil || view.Refreshing {
		t.Fatalf("ready view should expose generated_at and not refresh: %+v", view)
	}
	if len(view.Items) != 2 || view.Items[0].Title != "磁盘只剩 3%" || !view.Items[0].AIRefined {
		t.Fatalf("AI title should be applied to fact item: %+v", view.Items)
	}

	// 3. 卡片被归档（权限/可见范围变化）后，旧 AI 条目不能再泄露，状态回到过期刷新中。
	if _, err := pool.Exec(ctx, `UPDATE cards SET todo_state = 'done' WHERE workspace_id = $1 AND id = $2`, workspaceID, review.ID); err != nil {
		t.Fatal(err)
	}
	resp = doJSON(t, handler, http.MethodGet, "/api/v1/projects/"+project.ID.String()+"/overview", nil, cookie, nil)
	view = decodeOverviewView(t, resp.Body.Bytes())
	if view.State != overview.StateOutdated {
		t.Fatalf("changed facts should mark overview outdated: %+v", view)
	}
	for _, item := range view.Items {
		if item.CardID == review.ID.String() {
			t.Fatalf("completed card leaked into overview: %+v", item)
		}
	}

	// 4. 其他工作区的项目不可读取，防止跨工作区泄露摘要与事实。
	otherWorkspace, err := dataStore.CreateWorkspace(ctx, "Other Overview WS")
	if err != nil {
		t.Fatal(err)
	}
	otherProject, err := dataStore.CreateProject(ctx, otherWorkspace.ID, "Other Project", "")
	if err != nil {
		t.Fatal(err)
	}
	resp = doJSON(t, handler, http.MethodGet, "/api/v1/projects/"+otherProject.ID.String()+"/overview", nil, cookie, nil)
	if resp.Code != http.StatusNotFound {
		t.Fatalf("cross-workspace project overview must be 404, got %d body=%s", resp.Code, resp.Body.String())
	}
	resp = doJSON(t, handler, http.MethodGet, "/api/v1/projects/"+uuid.NewString()+"/overview", nil, cookie, nil)
	if resp.Code != http.StatusNotFound {
		t.Fatalf("unknown project overview must be 404, got %d", resp.Code)
	}
	resp = doJSON(t, handler, http.MethodGet, "/api/v1/projects/"+project.ID.String()+"/overview", nil, nil, nil)
	if resp.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous overview read must be 401, got %d", resp.Code)
	}
}
