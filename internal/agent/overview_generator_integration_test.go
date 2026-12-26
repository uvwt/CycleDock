package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/overview"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
)

type overviewModelProbe struct {
	mu     sync.Mutex
	mode   string
	delay  time.Duration
	calls  int
	inputs []overview.ModelInput
}

func (p *overviewModelProbe) setMode(mode string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mode = mode
}

func (p *overviewModelProbe) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *overviewModelProbe) setDelay(delay time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.delay = delay
}

func (p *overviewModelProbe) lastInput() overview.ModelInput {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.inputs) == 0 {
		return overview.ModelInput{}
	}
	return p.inputs[len(p.inputs)-1]
}

func newOverviewModelServer(t *testing.T, probe *overviewModelProbe) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body modelRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode overview model request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		// 概要生成是无工具的一次性调用：不应暴露任何 tools。
		if len(body.Tools) > 0 {
			t.Errorf("overview generation must not expose tools, got %d", len(body.Tools))
		}
		var payload string
		for _, message := range body.Messages {
			if message.Role == "user" {
				payload = message.PlainText()
			}
		}
		var input overview.ModelInput
		if err := json.Unmarshal([]byte(payload), &input); err != nil {
			t.Errorf("overview model input is not structured JSON: %v", err)
			http.Error(w, "bad payload", http.StatusBadRequest)
			return
		}
		probe.mu.Lock()
		probe.calls++
		probe.inputs = append(probe.inputs, input)
		mode := probe.mode
		delay := probe.delay
		probe.mu.Unlock()

		if mode == "cut" {
			// 模拟上游在生成中途把连接掐断（只读半截就 EOF）：
			// 这类失败在公开摘要与日志里都必须能归因，不能退化成通用失败。
			if hijacker, ok := w.(http.Hijacker); ok {
				conn, _, err := hijacker.Hijack()
				if err == nil {
					_ = conn.Close()
					return
				}
			}
			http.Error(w, "cut", http.StatusBadGateway)
			return
		}

		if delay > 0 {
			// 模拟上游长生成：能否在预算内返回取决于调用方给的超时。
			time.Sleep(delay)
		}

		w.Header().Set("Content-Type", "application/json")
		switch mode {
		case "error":
			http.Error(w, `{"error":{"message":"upstream exploded"}}`, http.StatusInternalServerError)
		case "invalid":
			writeModelResponse(t, w, `{"summary":"","items":[],"routine_notes":[]}`, nil)
		case "assessment":
			writeModelResponse(t, w, overviewAssessmentAnswer(input), nil)
		default:
			writeModelResponse(t, w, overviewStructuredAnswer(input), nil)
		}
	}))
}

func overviewStructuredAnswer(input overview.ModelInput) string {
	items := make([]map[string]any, 0)
	attentionIDs := make([]string, 0)
	messageIDs := make([]string, 0)
	runningIDs := make([]string, 0)
	factCount := 0
	for _, item := range input.Items {
		switch item.Kind {
		case "fact":
			factCount++
			attentionIDs = append(attentionIDs, item.ItemID)
			items = append(items, map[string]any{
				"item_id":   item.ItemID,
				"title":     "请处理：" + item.CardTitle,
				"next_step": "下一步：" + item.CardTitle,
			})
		case "message":
			messageIDs = append(messageIDs, item.ItemID)
			items = append(items, map[string]any{
				"item_id":   item.ItemID,
				"title":     "等你回复：" + item.CardTitle,
				"next_step": "回到原消息查看",
			})
		case "running":
			runningIDs = append(runningIDs, item.ItemID)
		}
	}
	section := func(component, emphasis, title string, ids, actions []string) map[string]any {
		if ids == nil {
			ids = []string{}
		}
		if actions == nil {
			actions = []string{}
		}
		return map[string]any{
			"component": component, "emphasis": emphasis, "title": title, "hint": "",
			"item_ids": ids, "actions": actions,
		}
	}
	sections := make([]map[string]any, 0)
	if len(attentionIDs) > 0 {
		sections = append(sections, section("attention_list", "primary", "请优先处理", attentionIDs, []string{"open_card"}))
	}
	if len(messageIDs) > 0 {
		sections = append(sections, section("attention_list", "secondary", "等你回复", messageIDs, []string{"open_card", "open_message"}))
	}
	if len(runningIDs) > 0 {
		sections = append(sections, section("running_list", "secondary", "正在运行", runningIDs, []string{"open_card"}))
	}
	checkinIDs := make([]string, 0)
	for _, checkin := range input.Checkins {
		checkinIDs = append(checkinIDs, checkin.ItemID)
	}
	if len(checkinIDs) > 0 {
		sections = append(sections, section("checkin_board", "compact", "巡检状态", checkinIDs, []string{"open_card"}))
	}
	routineIDs := make([]string, 0)
	for _, routine := range input.Routine {
		routineIDs = append(routineIDs, routine.ItemID)
	}
	if len(routineIDs) > 0 {
		sections = append(sections, section("routine_list", "compact", "例行正常", routineIDs, []string{"open_card"}))
	}
	sections = append(sections, section("stat_strip", "compact", "实时计数", []string{}, []string{}))
	payload, _ := json.Marshal(map[string]any{
		"summary":       fmt.Sprintf("AI 概要：%d 项需要你处理", factCount),
		"items":         items,
		"sections":      sections,
		"routine_notes": []any{},
	})
	return string(payload)
}

// overviewAssessmentAnswer 是带跨卡判断的模型输出：把全部待处理事实合并成一条优先项挂在同一条证据链上，
// 正文只留这一个区块，其余事项交给页面追加的可追溯区块（合成桩，不调用真实模型）。
func overviewAssessmentAnswer(input overview.ModelInput) string {
	factIDs := make([]string, 0)
	runningIDs := make([]string, 0)
	items := make([]map[string]any, 0)
	for _, item := range input.Items {
		switch item.Kind {
		case "fact":
			factIDs = append(factIDs, item.ItemID)
			items = append(items, map[string]any{
				"item_id": item.ItemID, "title": "请处理：" + item.CardTitle, "next_step": "打开卡片确认",
			})
		case "running":
			runningIDs = append(runningIDs, item.ItemID)
		}
	}
	priorities := make([]map[string]any, 0)
	handling := make([]map[string]any, 0)
	verdict := "watch"
	sections := make([]map[string]any, 0)
	if len(factIDs) > 0 {
		verdict = "action_needed"
		evidence := factIDs
		if len(evidence) > 3 {
			evidence = evidence[:3]
		}
		priorities = append(priorities, map[string]any{
			"title":        "把待处理事项合并成一件先做",
			"why":          "这些卡片都还没处理，且卡在同一条发布链路上。",
			"impact":       "继续停着会卡住后续发布验证。",
			"next_step":    "先打开第一张卡确认，再依次处理。",
			"evidence_ids": evidence,
		})
		sections = append(sections, map[string]any{
			"component": "attention_list", "emphasis": "primary", "width": "full", "height": "normal",
			"title": "先处理", "hint": "", "item_ids": factIDs,
		})
	} else {
		sections = append(sections, map[string]any{
			"component": "text_block", "emphasis": "secondary", "width": "full", "height": "short",
			"title": "今天的情况", "hint": "", "body": "现在没有需要你处理的事项。", "item_ids": []string{},
		})
	}
	if len(runningIDs) > 0 {
		handling = append(handling, map[string]any{
			"title":        "已有执行在自主运行",
			"owner":        "当前执行正在运行",
			"next_step":    "等这一轮跑完看结果",
			"evidence_ids": []string{runningIDs[0]},
		})
	}
	payload, _ := json.Marshal(map[string]any{
		"summary":       fmt.Sprintf("AI 判断：%d 项需要你处理", len(factIDs)),
		"intro":         "先处理桌面上的待放行与异常事项。",
		"items":         items,
		"sections":      sections,
		"routine_notes": []any{},
		"assessment": map[string]any{
			"verdict":    verdict,
			"headline":   "先处理待放行与异常事项。",
			"priorities": priorities,
			"handling":   handling,
			"watch":      []any{},
		},
	})
	return string(payload)
}

func insertOverviewCheckin(t *testing.T, pool *sqldb.DB, workspaceID, cardID, actorID uuid.UUID, status string) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO events (id, workspace_id, card_id, event_type, actor_source_id, content, checkin_status)
		VALUES ($1, $2, $3, 'checkin', $4, $5, $6)
	`, uuid.New(), workspaceID, cardID, actorID, "巡检结果："+status, status)
	if err != nil {
		t.Fatalf("insert checkin event: %v", err)
	}
}

func insertOverviewComment(t *testing.T, pool *sqldb.DB, workspaceID, cardID, actorID uuid.UUID, content string) uuid.UUID {
	t.Helper()
	eventID := uuid.New()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO events (id, workspace_id, card_id, event_type, actor_source_id, content)
		VALUES ($1, $2, $3, 'comment', $4, $5)
	`, eventID, workspaceID, cardID, actorID, content)
	if err != nil {
		t.Fatalf("insert comment event: %v", err)
	}
	return eventID
}

func countAllEvents(t *testing.T, pool *sqldb.DB) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM events`).Scan(&count); err != nil {
		t.Fatalf("count events: %v", err)
	}
	return count
}

func renderOverviewForTest(t *testing.T, dataStore *store.Store, workspaceID, projectID uuid.UUID) overview.View {
	t.Helper()
	ctx := context.Background()
	source, err := dataStore.LoadProjectOverviewSource(ctx, workspaceID, projectID)
	if err != nil {
		t.Fatalf("load overview source: %v", err)
	}
	snapshot, err := dataStore.GetProjectOverviewSnapshot(ctx, workspaceID, projectID)
	if err != nil {
		t.Fatalf("load overview snapshot: %v", err)
	}
	return overview.Render(source, snapshot, true, time.Now())
}

func TestOverviewRefresh_BackgroundPipelineAndFallbacks(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Overview WS")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	agentSource, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindCycleAgent, "Cycle Agent")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Overview Project", "")
	if err != nil {
		t.Fatal(err)
	}

	probe := &overviewModelProbe{mode: "ok"}
	modelHTTP := newOverviewModelServer(t, probe)
	defer modelHTTP.Close()
	if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelHTTP.URL, "overview-model")); err != nil {
		t.Fatalf("save agent settings: %v", err)
	}

	// 三类卡片混合：异常定时、待放行工具审批的待办、待验收待办、正常定时与有可见消息的讨论。
	alertCard, err := dataStore.CreateOngoingCard(ctx, workspace.ID, project.ID, human.ID, "磁盘巡检", "检查磁盘", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}
	insertOverviewCheckin(t, pool, workspace.ID, alertCard.ID, agentSource.ID, "critical")

	healthyCard, err := dataStore.CreateOngoingCard(ctx, workspace.ID, project.ID, human.ID, "备份巡检", "检查备份", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}
	insertOverviewCheckin(t, pool, workspace.ID, healthyCard.ID, agentSource.ID, "healthy")

	approvalCard, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID, "部署服务", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CreateToolApproval(ctx, store.CreateToolApprovalParams{
		WorkspaceID: workspace.ID, CardID: approvalCard.ID, ToolCallID: "call-overview-1",
		ToolName: "exec_command", Arguments: map[string]any{"cmd": "rm -rf /tmp/x"},
		RiskLevel: "high", Reversible: false, Reason: "高风险命令需要人工确认",
	}); err != nil {
		t.Fatalf("create tool approval: %v", err)
	}

	reviewCard, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID, "验收首页概要", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE cards SET todo_state = 'review' WHERE workspace_id = $1 AND id = $2`, workspace.ID, reviewCard.ID); err != nil {
		t.Fatalf("mark todo review: %v", err)
	}

	discussionCard, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE cards SET title = $3 WHERE workspace_id = $1 AND id = $2`, workspace.ID, discussionCard.ID, "首页方案讨论"); err != nil {
		t.Fatalf("title discussion: %v", err)
	}
	commentEventID := insertOverviewComment(t, pool, workspace.ID, discussionCard.ID, human.ID, "这个方案什么时候能上线？")

	dispatcher := NewDispatcher(dataStore, modelclient.New(), slog.New(slog.NewTextHandler(io.Discard, nil)), DispatcherConfig{})
	eventsBefore := countAllEvents(t, pool)

	// 1. 首次后台刷新 → 生成结构化概要，跨类型事实与 AI 改写合并。
	dispatcher.refreshOverviews(ctx)
	if probe.callCount() != 1 {
		t.Fatalf("expected 1 model call after first refresh, got %d", probe.callCount())
	}
	view := renderOverviewForTest(t, dataStore, workspace.ID, project.ID)
	if view.State != overview.StateReady || view.SummarySource != "ai" || !strings.Contains(view.Summary, "3 项") {
		t.Fatalf("expected ready AI overview, got %+v", view)
	}
	if len(view.Items) != 4 {
		t.Fatalf("expected 4 items (alert/approval/review/message), got %d: %+v", len(view.Items), view.Items)
	}
	if view.Items[0].CardID != alertCard.ID.String() || view.Items[0].Status != overview.StatusCritical ||
		view.Items[0].Title != "请处理：磁盘巡检" || !view.Items[0].AIRefined {
		t.Fatalf("first item should be AI-refined critical alert: %+v", view.Items[0])
	}
	if view.Items[1].CardID != approvalCard.ID.String() || view.Items[1].Category != overview.CategoryApproval {
		t.Fatalf("second item should be pending approval: %+v", view.Items[1])
	}
	if view.Items[2].CardID != reviewCard.ID.String() || view.Items[2].Category != overview.CategoryReview {
		t.Fatalf("third item should be review waiting: %+v", view.Items[2])
	}
	if view.Items[3].CardID != discussionCard.ID.String() || view.Items[3].MessageEventID != commentEventID.String() {
		t.Fatalf("fourth item should point at the real discussion message: %+v", view.Items[3])
	}
	if len(view.Routine.HealthyOngoings) != 1 || view.Routine.HealthyOngoings[0].CardID != healthyCard.ID.String() {
		t.Fatalf("healthy ongoing should be folded: %+v", view.Routine)
	}
	if probe.lastInput().PreviousSummary != "" || len(probe.lastInput().PreviousSections) != 0 {
		t.Fatalf("first generation should have no previous layout context: %+v", probe.lastInput())
	}

	// 2. 无变化再次刷新 → 不调用模型。
	dispatcher.refreshOverviews(ctx)
	if probe.callCount() != 1 {
		t.Fatalf("unchanged facts must not call model again, got %d calls", probe.callCount())
	}

	// 3. 反复正常巡检不冲掉待处理事项，也不触发模型空转。
	insertOverviewCheckin(t, pool, workspace.ID, healthyCard.ID, agentSource.ID, "healthy")
	insertOverviewCheckin(t, pool, workspace.ID, healthyCard.ID, agentSource.ID, "healthy")
	dispatcher.refreshOverviews(ctx)
	if probe.callCount() != 1 {
		t.Fatalf("repeated healthy checkins must not call model, got %d calls", probe.callCount())
	}
	view = renderOverviewForTest(t, dataStore, workspace.ID, project.ID)
	if view.State != overview.StateReady || len(view.Items) != 4 || view.Items[0].CardID != alertCard.ID.String() {
		t.Fatalf("repeated healthy checkins must keep pending items: %+v", view)
	}

	// 4. AI 失败（上游 500）→ 记为 model_error，保留上次摘要并显示失败状态。
	if err := dataStore.AcknowledgeCheckin(ctx, workspace.ID, alertCard.ID, human.ID, "已知晓，正在处理"); err != nil {
		t.Fatalf("acknowledge checkin: %v", err)
	}
	probe.setMode("error")
	callsBeforeError := probe.callCount()
	dispatcher.refreshOverviews(ctx)
	// 上游 5xx 属于可重试错误，路由内部可能重试；只要确实尝试过模型调用即可。
	callsAfterError := probe.callCount()
	if callsAfterError <= callsBeforeError {
		t.Fatalf("expected model attempt after acked facts changed, got %d calls", callsAfterError)
	}
	view = renderOverviewForTest(t, dataStore, workspace.ID, project.ID)
	if view.State != overview.StateOutdated || view.ErrorCode != "model_error" || view.Refreshing {
		t.Fatalf("expected outdated+model_error after upstream failure: %+v", view)
	}
	// 事实已变（巡检被确认）但新结果没生成成功：整页继续展示上一版 AI 概览，
	// 计数与条目按当前事实重算（已确认的异常不再留在待办里）。
	if view.SummarySource != "ai" || view.Layout.Source != "ai" || view.Summary == "" {
		t.Fatalf("failure must keep the previous AI overview: %+v", view)
	}
	if len(view.Items) != 3 || view.GeneratedAt.IsZero() || view.GeneratedAt.After(view.FactsAsOf) {
		t.Fatalf("previous AI overview must keep its real generation time and live items: %+v", view)
	}
	if view.Counts.PendingApprovals != 1 || view.Counts.Review != 1 || view.Counts.NewReplies != 1 {
		t.Fatalf("failure fallback counts wrong: %+v", view.Counts)
	}

	// 5. 退避窗口内再次刷新 → 不重复打模型。
	dispatcher.refreshOverviews(ctx)
	if probe.callCount() != callsAfterError {
		t.Fatalf("backoff window must not retry model, got %d calls (was %d)", probe.callCount(), callsAfterError)
	}

	// 6. 退避过后返回非法 JSON → 记为 invalid_output，仍不覆盖成功摘要；随后恢复正常。
	if _, err := pool.Exec(ctx, `UPDATE project_overview_snapshots SET attempted_at = $3 WHERE workspace_id = $1 AND project_id = $2`,
		workspace.ID, project.ID, time.Now().UTC().Add(-2*overview.RetryBackoff)); err != nil {
		t.Fatalf("rewind attempt time: %v", err)
	}
	probe.setMode("invalid")
	callsBeforeInvalid := probe.callCount()
	dispatcher.refreshOverviews(ctx)
	callsAfterInvalid := probe.callCount()
	if callsAfterInvalid <= callsBeforeInvalid {
		t.Fatalf("expected retry after backoff, got %d calls (was %d)", callsAfterInvalid, callsBeforeInvalid)
	}
	snapshot, err := dataStore.GetProjectOverviewSnapshot(ctx, workspace.ID, project.ID)
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if snapshot.ErrorCode != "invalid_output" || snapshot.Summary == "" {
		t.Fatalf("invalid output should record error without clearing summary: %+v", snapshot)
	}

	if _, err := pool.Exec(ctx, `UPDATE project_overview_snapshots SET attempted_at = $3 WHERE workspace_id = $1 AND project_id = $2`,
		workspace.ID, project.ID, time.Now().UTC().Add(-2*overview.RetryBackoff)); err != nil {
		t.Fatalf("rewind attempt time: %v", err)
	}
	probe.setMode("ok")
	callsBeforeSuccess := probe.callCount()
	dispatcher.refreshOverviews(ctx)
	if probe.callCount() != callsBeforeSuccess+1 {
		t.Fatalf("expected one successful retry, got %d calls (was %d)", probe.callCount(), callsBeforeSuccess)
	}
	view = renderOverviewForTest(t, dataStore, workspace.ID, project.ID)
	if view.State != overview.StateReady || view.ErrorCode != "" || len(view.Items) != 3 {
		t.Fatalf("acknowledged alert must disappear after regeneration: %+v", view)
	}
	for _, item := range view.Items {
		if item.CardID == alertCard.ID.String() {
			t.Fatalf("resolved alert still occupies first screen: %+v", item)
		}
	}

	// 7. 新可见消息到来 → 增量重新生成并更新消息入口。
	newEventID := insertOverviewComment(t, pool, workspace.ID, discussionCard.ID, human.ID, "补充：先做窄屏版本")
	callsBeforeMessage := probe.callCount()
	dispatcher.refreshOverviews(ctx)
	if probe.callCount() != callsBeforeMessage+1 {
		t.Fatalf("new visible message should trigger regeneration, got %d calls (was %d)", probe.callCount(), callsBeforeMessage)
	}
	view = renderOverviewForTest(t, dataStore, workspace.ID, project.ID)
	foundMessage := false
	for _, item := range view.Items {
		if item.CardID == discussionCard.ID.String() {
			foundMessage = true
			if item.MessageEventID != newEventID.String() {
				t.Fatalf("message item should point to newest real event %s, got %s", newEventID, item.MessageEventID)
			}
		}
	}
	if !foundMessage {
		t.Fatalf("discussion message item missing after update: %+v", view.Items)
	}
	// 上一轮编排作为上下文传给模型，保持布局稳定、避免丢失已有关注点。
	previous := probe.lastInput()
	previousText := previous.PreviousSummary
	for _, section := range previous.PreviousSections {
		previousText += "|" + section.Component + ":" + section.Title
	}
	if !strings.Contains(previousText, "AI 概要") || !strings.Contains(previousText, "请优先处理") {
		t.Fatalf("previous layout/summary should be provided to model, got %q", previousText)
	}

	// 8. 概要刷新只写快照表：不产生任何新 Event / 卡片状态 / 未读变化。
	// 只有测试显式写入的 4 条事件（2 次健康巡检 + 1 次人工确认 + 1 条新消息）。
	if after := countAllEvents(t, pool); after != eventsBefore+4 {
		t.Fatalf("overview refresh must not write card events (expected +4 explicit test events), got before=%d after=%d", eventsBefore, after)
	}
	var approvalState string
	if err := pool.QueryRow(ctx, `SELECT todo_state FROM cards WHERE workspace_id = $1 AND id = $2`, workspace.ID, approvalCard.ID).Scan(&approvalState); err != nil {
		t.Fatalf("approval card should stay readable: %v", err)
	}
	if approvalState != "todo" {
		t.Fatalf("overview refresh must not change card state, got %q", approvalState)
	}
	var pendingApprovals int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM card_tool_approvals WHERE workspace_id = $1 AND card_id = $2 AND status = 'pending'`, workspace.ID, approvalCard.ID).Scan(&pendingApprovals); err != nil {
		t.Fatalf("count approvals: %v", err)
	}
	if pendingApprovals != 1 {
		t.Fatalf("overview refresh must not resolve approvals, pending=%d", pendingApprovals)
	}

	// 9. 工作区/项目隔离：另一个工作区不能读取本项目事实与概要快照。
	otherWorkspace, err := dataStore.CreateWorkspace(ctx, "Other WS")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.LoadProjectOverviewSource(ctx, otherWorkspace.ID, project.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-workspace overview read must be rejected, got %v", err)
	}
	otherHuman, err := dataStore.CreateSource(ctx, otherWorkspace.ID, domain.SourceKindHuman, "Other Human")
	if err != nil {
		t.Fatal(err)
	}
	otherProject, err := dataStore.CreateProject(ctx, otherWorkspace.ID, "Other Project", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CreateTodoCard(ctx, otherWorkspace.ID, otherProject.ID, otherHuman.ID, "另一个项目的任务", "", uuid.NullUUID{}, 1); err != nil {
		t.Fatal(err)
	}
	otherView := renderOverviewForTest(t, dataStore, otherWorkspace.ID, otherProject.ID)
	if len(otherView.Items) != 0 || otherView.SummarySource != overview.SummarySourceProgram || otherView.Layout.Source != overview.LayoutSourceProgram || otherView.GeneratedAt != nil {
		t.Fatalf("other workspace project must not inherit AI summaries/layout: %+v", otherView)
	}
	if otherView.Counts.AttentionTotal != 0 || otherView.Counts.CheckinTotal != 0 || strings.Contains(otherView.Summary, "AI 概要") {
		t.Fatalf("other workspace project counts or summary leaked: %+v", otherView)
	}
}

// 真实链路验收：生成 → 校验 → 保存 → 重新打开读到新概要。
// 每次渲染都重新连库读取事实与快照（不复用内存对象），因此能验证"关掉页面再打开"看到的到底是什么。
// 三种展示状态分开断言：
//  1. 程序兜底：没有可用 AI 快照时（生成中/失败），摘要与布局全部来自程序事实；
//  2. 真实 AI：生成成功并落库后重开，读到这次生成的时间与模型文案，布局来源是 ai；
//  3. 旧缓存：事实再变之后，库里的旧 AI 记录仍可查到（=最近一次成功可识别），但页面不再展示它。
func TestOverviewRefresh_ReloadAfterSaveSeparatesAIStaleCacheAndProgramFallback(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Overview Reload WS")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	agentSource, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindCycleAgent, "Cycle Agent")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "重开验证项目", "")
	if err != nil {
		t.Fatal(err)
	}

	probe := &overviewModelProbe{mode: "ok"}
	modelHTTP := newOverviewModelServer(t, probe)
	defer modelHTTP.Close()
	if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelHTTP.URL, "overview-model")); err != nil {
		t.Fatalf("save agent settings: %v", err)
	}

	// 一张异常定时卡 + 一张有可见消息的讨论卡。
	alertCard, err := dataStore.CreateOngoingCard(ctx, workspace.ID, project.ID, human.ID, "磁盘巡检", "检查磁盘", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}
	insertOverviewCheckin(t, pool, workspace.ID, alertCard.ID, agentSource.ID, "critical")
	discussionCard, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE cards SET title = $3 WHERE workspace_id = $1 AND id = $2`, workspace.ID, discussionCard.ID, "首页方案讨论"); err != nil {
		t.Fatalf("title discussion: %v", err)
	}
	insertOverviewComment(t, pool, workspace.ID, discussionCard.ID, human.ID, "这个方案什么时候能上线？")

	dispatcher := NewDispatcher(dataStore, modelclient.New(), slog.New(slog.NewTextHandler(io.Discard, nil)), DispatcherConfig{})
	eventsAfterSetup := countAllEvents(t, pool)

	// 0) 还没有任何成功快照：程序兜底，且不冒充 AI 内容。
	initial := renderOverviewForTest(t, dataStore, workspace.ID, project.ID)
	if initial.State != overview.StateGenerating || initial.SummarySource != overview.SummarySourceProgram ||
		initial.Layout.Source != overview.LayoutSourceProgram || initial.GeneratedAt != nil {
		t.Fatalf("state before any generation must be program fallback: %+v", initial)
	}

	// 1) 生成 → 校验 → 保存；随后重新读库，必须读到这次的新概要。
	dispatcher.refreshOverviews(ctx)
	if probe.callCount() != 1 {
		t.Fatalf("expected exactly 1 model call, got %d", probe.callCount())
	}
	if after := countAllEvents(t, pool); after != eventsAfterSetup {
		t.Fatalf("overview generation must not write events, %d -> %d", eventsAfterSetup, after)
	}
	reopened := renderOverviewForTest(t, dataStore, workspace.ID, project.ID)
	if reopened.State != overview.StateReady || reopened.SummarySource != overview.SummarySourceAI ||
		reopened.Layout.Source != overview.LayoutSourceAI || reopened.GeneratedAt == nil {
		t.Fatalf("reopened view must be the freshly saved AI overview: %+v", reopened)
	}
	if !strings.Contains(reopened.Summary, "AI 概要：") {
		t.Fatalf("AI summary text must come from the model answer, got %q", reopened.Summary)
	}
	if reopened.GeneratedAt.Before(time.Now().Add(-5 * time.Minute)) {
		t.Fatalf("generated_at must be this run, got %v", reopened.GeneratedAt)
	}
	saved, err := dataStore.GetProjectOverviewSnapshot(ctx, workspace.ID, project.ID)
	if err != nil {
		t.Fatalf("reload snapshot: %v", err)
	}
	if saved.GeneratedAt.IsZero() || !saved.AttemptStartedAt.IsZero() || saved.ErrorCode != "" {
		t.Fatalf("successful save must leave a finished, error-free snapshot: %+v", saved)
	}
	if saved.ComputedFingerprint == "" || saved.Summary == "" || saved.LayoutJSON == "" {
		t.Fatalf("snapshot must persist fingerprint/summary/layout: %+v", saved)
	}
	lastSuccess := saved.GeneratedAt

	// 2) 事实又变了（新消息进来）：上一版 AI 概览继续展示，state 标记为过期/刷新中，
	// 生成时间仍是真实的上一版时间，新回复这类新事实要在条目里立即可见。
	newCommentID := insertOverviewComment(t, pool, workspace.ID, discussionCard.ID, human.ID, "补充一下，明早能上吗？")
	stale := renderOverviewForTest(t, dataStore, workspace.ID, project.ID)
	if stale.State != overview.StateOutdated || stale.SummarySource != overview.SummarySourceAI ||
		stale.Layout.Source != overview.LayoutSourceAI || stale.GeneratedAt == nil {
		t.Fatalf("changed facts must keep showing the previous AI overview as outdated: %+v", stale)
	}
	if !stale.GeneratedAt.Equal(lastSuccess) {
		t.Fatalf("previous AI overview must keep its real generation time %v, got %v", lastSuccess, stale.GeneratedAt)
	}
	if stale.Summary != reopened.Summary {
		t.Fatalf("previous AI summary must stay unchanged until a new valid result is saved: %q vs %q", stale.Summary, reopened.Summary)
	}
	// 旧判断不能把新事实藏起来：新回复必须作为真实条目出现在页面上。
	sawNewReply := false
	for _, item := range stale.Items {
		if item.MessageEventID == newCommentID.String() {
			sawNewReply = true
		}
	}
	if !sawNewReply {
		t.Fatalf("previous AI overview must not hide the new reply %s: %+v", newCommentID, stale.Items)
	}
	staleSnapshot, err := dataStore.GetProjectOverviewSnapshot(ctx, workspace.ID, project.ID)
	if err != nil {
		t.Fatalf("reload stale snapshot: %v", err)
	}
	if !staleSnapshot.GeneratedAt.Equal(lastSuccess) || staleSnapshot.Summary == "" {
		t.Fatalf("last successful generation must stay readable while facts moved on: %+v", staleSnapshot)
	}

	// 3) 上游失败：刷新终态入库，页面继续展示上一版 AI 概览，且不改写"最近一次成功"的记录。
	eventsBeforeFailure := countAllEvents(t, pool)
	probe.setMode("error")
	dispatcher.refreshOverviews(ctx)
	failed := renderOverviewForTest(t, dataStore, workspace.ID, project.ID)
	if failed.ErrorCode == "" || failed.SummarySource != overview.SummarySourceAI ||
		failed.Layout.Source != overview.LayoutSourceAI || failed.GeneratedAt == nil ||
		!failed.GeneratedAt.Equal(lastSuccess) {
		t.Fatalf("failed refresh must keep the previous AI overview with its real time: %+v", failed)
	}
	// 已有成功记录时，失败只加失败终态，状态仍是"过期"，不是"从未生成"。
	if failed.State != overview.StateOutdated || failed.Refreshing {
		t.Fatalf("failed attempt with a prior success must be outdated and not keep retrying: %+v", failed)
	}
	failedSnapshot, err := dataStore.GetProjectOverviewSnapshot(ctx, workspace.ID, project.ID)
	if err != nil {
		t.Fatalf("reload failed snapshot: %v", err)
	}
	if failedSnapshot.ErrorCode == "" || failedSnapshot.FailureCount != 1 || !failedSnapshot.AttemptStartedAt.IsZero() {
		t.Fatalf("failed attempt must be recorded as a finished failure: %+v", failedSnapshot)
	}
	if !failedSnapshot.GeneratedAt.Equal(lastSuccess) {
		t.Fatalf("failed attempt must not rewrite last success time: %+v", failedSnapshot)
	}
	// 失败尝试同样不写业务事件。
	if after := countAllEvents(t, pool); after != eventsBeforeFailure {
		t.Fatalf("failed overview refresh must not write events, %d -> %d", eventsBeforeFailure, after)
	}
}

// 上一版版式回喂模型的真实链路验证：卡片归档后，上一版布局里的条目引用已经失效。
// 旧实现会把上一版布局原样下发、还鼓励模型沿用，模型照抄就让整份输出被拒（item_unknown/layout_field）；
// 现在参考上下文只带本次可引用的 ID，因此在同一场景下第二次刷新仍能成功落库。
func TestOverviewRefresh_DropsStalePreviousLayoutReferencesBeforeModelCall(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Overview Stale Ref WS")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "引用清理项目", "")
	if err != nil {
		t.Fatal(err)
	}

	probe := &overviewModelProbe{mode: "ok"}
	modelHTTP := newOverviewModelServer(t, probe)
	defer modelHTTP.Close()
	if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelHTTP.URL, "overview-model")); err != nil {
		t.Fatalf("save agent settings: %v", err)
	}

	discussionCard, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}
	insertOverviewComment(t, pool, workspace.ID, discussionCard.ID, human.ID, "这个方案什么时候能上线？")

	dispatcher := NewDispatcher(dataStore, modelclient.New(), slog.New(slog.NewTextHandler(io.Discard, nil)), DispatcherConfig{})

	// 第一次生成：讨论消息作为候选条目，模型把它写进布局。
	dispatcher.refreshOverviews(ctx)
	if probe.callCount() != 1 {
		t.Fatalf("expected 1 model call, got %d", probe.callCount())
	}
	first := renderOverviewForTest(t, dataStore, workspace.ID, project.ID)
	if first.State != overview.StateReady || first.Layout.Source != overview.LayoutSourceAI {
		t.Fatalf("first generation must succeed as AI layout: %+v", first)
	}
	messageItemID := "message:" + discussionCard.ID.String()
	found := false
	for _, section := range first.Layout.Sections {
		for _, item := range section.Items {
			if item.Key == messageItemID {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("first layout should reference the discussion message item %q: %+v", messageItemID, first.Layout)
	}

	// 归档这张讨论卡：它整卡退出候选集合，上一版布局里的引用随之失效。
	if _, err := pool.Exec(ctx, `UPDATE cards SET discussion_state = 'archived' WHERE workspace_id = $1 AND id = $2`, workspace.ID, discussionCard.ID); err != nil {
		t.Fatalf("archive discussion: %v", err)
	}
	dispatcher.refreshOverviews(ctx)
	if probe.callCount() != 2 {
		t.Fatalf("expected second model call after fact change, got %d", probe.callCount())
	}
	secondInput := probe.inputs[len(probe.inputs)-1]
	leaked := ""
	for _, section := range append(append([]overview.LayoutSection{}, secondInput.PreviousSections...), secondInput.PreviousAside...) {
		for _, id := range section.ItemIDs {
			if id == messageItemID {
				leaked = id
			}
		}
	}
	if leaked != "" {
		t.Fatalf("stale previous layout reference %q must not reach the model: %+v", leaked, secondInput.PreviousSections)
	}
	// 参考上下文被清理之后，这次生成照常成功落库。
	second := renderOverviewForTest(t, dataStore, workspace.ID, project.ID)
	if second.State != overview.StateReady || second.SummarySource != overview.SummarySourceAI ||
		second.Layout.Source != overview.LayoutSourceAI || second.GeneratedAt == nil {
		t.Fatalf("refresh after archiving must still land a fresh AI overview: %+v", second)
	}
	for _, section := range second.Layout.Sections {
		for _, item := range section.Items {
			if item.CardID == discussionCard.ID.String() {
				t.Fatalf("archived card must not appear in the new overview: %+v", item)
			}
		}
	}
}

// TestOverviewRefresh_AssessmentRoundTripsThroughSnapshotAndRender 走完真实生成→落库→重读→渲染：
// 带判断块的输出写进快照布局列后，重读仍能还原同一条判断、真实证据与精选正文。
func TestOverviewRefresh_AssessmentRoundTripsThroughSnapshotAndRender(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "Assessment WS")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatal(err)
	}
	agentSource, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindCycleAgent, "Cycle Agent")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "Assessment Project", "")
	if err != nil {
		t.Fatal(err)
	}

	probe := &overviewModelProbe{mode: "assessment"}
	modelHTTP := newOverviewModelServer(t, probe)
	defer modelHTTP.Close()
	if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelHTTP.URL, "overview-model")); err != nil {
		t.Fatalf("save agent settings: %v", err)
	}

	alertCard, err := dataStore.CreateOngoingCard(ctx, workspace.ID, project.ID, human.ID, "磁盘巡检", "检查磁盘", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}
	insertOverviewCheckin(t, pool, workspace.ID, alertCard.ID, agentSource.ID, "critical")

	healthyCard, err := dataStore.CreateOngoingCard(ctx, workspace.ID, project.ID, human.ID, "备份巡检", "检查备份", uuid.NullUUID{})
	if err != nil {
		t.Fatal(err)
	}
	insertOverviewCheckin(t, pool, workspace.ID, healthyCard.ID, agentSource.ID, "healthy")

	approvalCard, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID, "部署服务", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CreateToolApproval(ctx, store.CreateToolApprovalParams{
		WorkspaceID: workspace.ID, CardID: approvalCard.ID, ToolCallID: "call-assessment-1",
		ToolName: "exec_command", Arguments: map[string]any{"cmd": "echo hi"},
		RiskLevel: "high", Reversible: false, Reason: "需要人工确认",
	}); err != nil {
		t.Fatalf("create tool approval: %v", err)
	}

	reviewCard, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID, "验收首页概要", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE cards SET todo_state = 'review' WHERE workspace_id = $1 AND id = $2`, workspace.ID, reviewCard.ID); err != nil {
		t.Fatalf("mark todo review: %v", err)
	}

	discussionCard, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE cards SET title = $3 WHERE workspace_id = $1 AND id = $2`, workspace.ID, discussionCard.ID, "首页方案讨论"); err != nil {
		t.Fatalf("title discussion: %v", err)
	}
	insertOverviewComment(t, pool, workspace.ID, discussionCard.ID, human.ID, "这个方案什么时候能上线？")

	dispatcher := NewDispatcher(dataStore, modelclient.New(), slog.New(slog.NewTextHandler(io.Discard, nil)), DispatcherConfig{})
	dispatcher.refreshOverviews(ctx)

	if probe.callCount() != 1 {
		t.Fatalf("expected 1 model call, got %d", probe.callCount())
	}
	snapshot, err := dataStore.GetProjectOverviewSnapshot(ctx, workspace.ID, project.ID)
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if !strings.Contains(snapshot.LayoutJSON, `"assessment"`) || !strings.Contains(snapshot.LayoutJSON, `"verdict":"action_needed"`) {
		t.Fatalf("判断没有随布局落库: %s", snapshot.LayoutJSON)
	}

	view := renderOverviewForTest(t, dataStore, workspace.ID, project.ID)
	if view.State != overview.StateReady {
		t.Fatalf("快照落库后应保持 ready，得到 %q", view.State)
	}
	if view.Assessment == nil || view.Assessment.Verdict != overview.VerdictActionNeeded {
		t.Fatalf("重读后应还原判断块: %+v", view.Assessment)
	}
	if len(view.Assessment.Priorities) != 1 || len(view.Assessment.Priorities[0].Evidence) < 2 {
		t.Fatalf("同因多张卡应合并成一条优先项并保留多张证据: %+v", view.Assessment.Priorities)
	}
	for _, ev := range view.Assessment.Priorities[0].Evidence {
		if ev.CardID == "" || ev.Status == "" || ev.Title == "" {
			t.Fatalf("证据必须来自重读后的真实条目: %+v", ev)
		}
	}
	if len(view.Assessment.Handling) != 0 && view.Assessment.Handling[0].Owner == "" {
		t.Fatalf("处理中事项要说明负责人/状态: %+v", view.Assessment.Handling)
	}
	for _, section := range view.Layout.Sections {
		if section.Component == overview.ComponentRoutineList || section.Component == overview.ComponentCheckinBoard {
			t.Fatalf("有判断时正文不应再逐块铺巡检/例行: %+v", section.Title)
		}
	}
	trace := 0
	for _, section := range view.Layout.Sections {
		if section.Component == overview.ComponentTimeline {
			trace++
			// 桩把待处理事实都放进了正文，没进正文的新回复仍要留在可追溯区块里并带原卡入口。
			if len(section.Items) < 1 || section.Items[0].MessageEventID == "" {
				t.Fatalf("未进正文的真实事项应留在可追溯区块并保留原卡入口: %+v", section.Items)
			}
		}
	}
	if trace != 1 {
		t.Fatalf("应有且仅有一个可追溯区块，得到 %d", trace)
	}
}
