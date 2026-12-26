package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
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

// streamCallRecord 记录一次真实发出的概要请求，用于核对「模型实际看到的约束」
// 与同一次生成里重试请求是否保持输入、schema 完全一致。
type streamCallRecord struct {
	Input     overview.ModelInput
	Payload   string
	System    string
	Schema    map[string]any
	Strict    bool
	BodyBytes int
}

type overviewStreamProbe struct {
	mu     sync.Mutex
	calls  []streamCallRecord
	script func(call int, input overview.ModelInput) string
}

func (p *overviewStreamProbe) setScript(script func(call int, input overview.ModelInput) string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.script = script
}

func (p *overviewStreamProbe) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.calls)
}

func (p *overviewStreamProbe) records() []streamCallRecord {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]streamCallRecord(nil), p.calls...)
}

// newOverviewStreamServer 提供受控的 SSE 流式上游：请求体与约束全部留在本地，
// 回答由脚本按 call 序号生成，用来分别模拟合法 JSON 但引用非法、缺 item_ids
// 与裁剪后旧引用三种上游输出。
func newOverviewStreamServer(t *testing.T, probe *overviewStreamProbe) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read overview stream request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		var body modelRequest
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("decode overview stream request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if len(body.Tools) > 0 {
			t.Errorf("overview generation must not expose tools, got %d", len(body.Tools))
		}
		var payload, system string
		for _, message := range body.Messages {
			switch message.Role {
			case "user":
				payload = message.PlainText()
			case "system":
				system = message.PlainText()
			}
		}
		var input overview.ModelInput
		if err := json.Unmarshal([]byte(payload), &input); err != nil {
			t.Errorf("overview model input is not structured JSON: %v", err)
			http.Error(w, "bad payload", http.StatusBadRequest)
			return
		}
		var envelope map[string]any
		if err := json.Unmarshal(raw, &envelope); err != nil {
			t.Errorf("decode overview request envelope: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		schema, strict := overviewStreamOutputSchema(envelope)

		probe.mu.Lock()
		index := len(probe.calls) + 1
		record := streamCallRecord{
			Input: input, Payload: payload, System: system,
			Schema: schema, Strict: strict, BodyBytes: len(raw),
		}
		probe.calls = append(probe.calls, record)
		script := probe.script
		probe.mu.Unlock()

		answer := ""
		if script != nil {
			answer = script(index, input)
		}
		if answer == "" {
			t.Errorf("stream probe script returned an empty answer for call %d", index)
			http.Error(w, "empty scripted answer", http.StatusInternalServerError)
			return
		}
		writeOverviewStreamChunks(t, w, answer)
	}))
}

// overviewStreamOutputSchema 从真实请求体里取出传给上游的 JSON Schema 与 strict，
// 断言必须基于线上同一个字段，而不是测试里复制的一份。
func overviewStreamOutputSchema(envelope map[string]any) (map[string]any, bool) {
	format, _ := envelope["response_format"].(map[string]any)
	jsonSchema, _ := format["json_schema"].(map[string]any)
	schema, _ := jsonSchema["schema"].(map[string]any)
	strict, _ := jsonSchema["strict"].(bool)
	return schema, strict
}

func writeOverviewStreamChunks(t *testing.T, w http.ResponseWriter, answer string) {
	t.Helper()
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flusher, ok := w.(http.Flusher)
	if !ok {
		t.Errorf("stream response writer does not support flush")
		http.Error(w, "no flusher", http.StatusInternalServerError)
		return
	}
	runes := []rune(answer)
	half := len(runes) / 2
	if half == 0 {
		half = len(runes)
	}
	writeChunk := func(payload map[string]any) {
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Errorf("marshal stream chunk: %v", err)
			return
		}
		fmt.Fprintf(w, "data: %s\n\n", encoded)
		flusher.Flush()
	}
	if half > 0 {
		writeChunk(map[string]any{"choices": []any{map[string]any{
			"delta":         map[string]any{"content": string(runes[:half])},
			"finish_reason": nil,
		}}})
	}
	if half < len(runes) {
		writeChunk(map[string]any{"choices": []any{map[string]any{
			"delta":         map[string]any{"content": string(runes[half:])},
			"finish_reason": nil,
		}}})
	}
	writeChunk(map[string]any{"choices": []any{map[string]any{
		"delta":         map[string]any{},
		"finish_reason": "stop",
	}}})
	fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}

// sameScaleOverviewEnv 是同一套生产规模的数据库造数：30 个待验收 Todo、18 个待放行审批、
// 10 个运行中 Todo、8 条讨论消息，条目数与生产失败的 64~66 条同量级。
type sameScaleOverviewEnv struct {
	store       *store.Store
	pool        *sqldb.DB
	dispatcher  *Dispatcher
	logs        *recordingLog
	workspaceID uuid.UUID
	projectID   uuid.UUID
	humanID     uuid.UUID
	agentID     uuid.UUID
	dialogIDs   []uuid.UUID
	runningIDs  []uuid.UUID
	reviewIDs   []uuid.UUID
}

func sameScalePad(prefix string, width int) string {
	trimmed := []rune(prefix)
	if len(trimmed) >= width {
		return string(trimmed[:width])
	}
	return string(trimmed) + strings.Repeat("·", width-len(trimmed))
}

func newSameScaleOverviewEnv(t *testing.T, messageRunes int) *sameScaleOverviewEnv {
	t.Helper()
	ctx := context.Background()
	dataStore, pool := newAgentIntegrationStore(t)
	workspace, err := dataStore.CreateWorkspace(ctx, "同规模概要 WS")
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
	project, err := dataStore.CreateProject(ctx, workspace.ID, "同规模概要 Project", "")
	if err != nil {
		t.Fatal(err)
	}
	logSink := &recordingLog{}
	dispatcher := NewDispatcher(dataStore, modelclient.New(), slog.New(slog.NewTextHandler(logSink, nil)), DispatcherConfig{})
	env := &sameScaleOverviewEnv{
		store: dataStore, pool: pool,
		dispatcher:  dispatcher,
		logs:        logSink,
		workspaceID: workspace.ID, projectID: project.ID,
		humanID: human.ID, agentID: agentSource.ID,
	}
	for i := 0; i < 30; i++ {
		card, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID,
			sameScalePad(fmt.Sprintf("待验收事项%02d-", i), 13), "", uuid.NullUUID{}, 1)
		if err != nil {
			t.Fatalf("create review card: %v", err)
		}
		if _, err := pool.Exec(ctx, `UPDATE cards SET todo_state = 'review' WHERE workspace_id = $1 AND id = $2`, workspace.ID, card.ID); err != nil {
			t.Fatalf("mark review card: %v", err)
		}
		env.reviewIDs = append(env.reviewIDs, card.ID)
	}
	for i := 0; i < 18; i++ {
		card, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID,
			sameScalePad(fmt.Sprintf("待放行事项%02d-", i), 13), "", uuid.NullUUID{}, 1)
		if err != nil {
			t.Fatalf("create approval card: %v", err)
		}
		if _, err := dataStore.CreateToolApproval(ctx, store.CreateToolApprovalParams{
			WorkspaceID: workspace.ID, CardID: card.ID, ToolCallID: fmt.Sprintf("call-same-scale-%02d", i),
			ToolName: "exec_command", Arguments: map[string]any{"cmd": "合成命令"},
			RiskLevel: "high", Reversible: false, Reason: "合成待人工放行",
		}); err != nil {
			t.Fatalf("create tool approval: %v", err)
		}
	}
	for i := 0; i < 10; i++ {
		card, err := dataStore.CreateTodoCardWithOptions(ctx, workspace.ID, project.ID, human.ID,
			sameScalePad(fmt.Sprintf("运行中事项%02d-", i), 13), "", uuid.NullUUID{}, 1, true)
		if err != nil {
			t.Fatalf("create running card: %v", err)
		}
		if _, err := dataStore.ClaimCardTurnAttempt(ctx, workspace.ID, card.ID, agentSource.ID, time.Now().UTC(), time.Minute); err != nil {
			t.Fatalf("claim running card turn: %v", err)
		}
		env.runningIDs = append(env.runningIDs, card.ID)
	}
	for i := 0; i < 8; i++ {
		dialog, err := dataStore.CreateDiscussion(ctx, workspace.ID, project.ID, human.ID)
		if err != nil {
			t.Fatalf("create discussion: %v", err)
		}
		if _, err := pool.Exec(ctx, `UPDATE cards SET title = $3 WHERE workspace_id = $1 AND id = $2`,
			workspace.ID, dialog.ID, sameScalePad(fmt.Sprintf("讨论消息%02d-", i), 13)); err != nil {
			t.Fatalf("title discussion: %v", err)
		}
		insertOverviewComment(t, pool, workspace.ID, dialog.ID, human.ID,
			sameScalePad(fmt.Sprintf("讨论正文%02d-", i), messageRunes))
		env.dialogIDs = append(env.dialogIDs, dialog.ID)
	}
	return env
}

func (env *sameScaleOverviewEnv) setRoutes(t *testing.T, url string) {
	t.Helper()
	if _, err := env.store.SaveAgentSettings(context.Background(), env.workspaceID, testRunnerSettings(url, "overview-stream")); err != nil {
		t.Fatalf("save agent settings: %v", err)
	}
}

func (env *sameScaleOverviewEnv) waitSettled(t *testing.T) store.ProjectOverviewSnapshot {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(15 * time.Second)
	var snapshot store.ProjectOverviewSnapshot
	for {
		var err error
		snapshot, err = env.store.GetProjectOverviewSnapshot(ctx, env.workspaceID, env.projectID)
		if err != nil {
			t.Fatalf("load overview snapshot: %v", err)
		}
		if snapshot.AttemptStartedAt.IsZero() {
			return snapshot
		}
		if time.Now().After(deadline) {
			t.Fatalf("overview refresh did not settle in time; snapshot=%+v logs=%s", snapshot, env.logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (env *sameScaleOverviewEnv) refresh(t *testing.T) store.ProjectOverviewSnapshot {
	t.Helper()
	started, err := env.dispatcher.RequestManualOverviewRefresh(context.Background(), env.workspaceID, env.projectID)
	if err != nil {
		t.Fatalf("request manual overview refresh: %v", err)
	}
	if !started {
		t.Fatalf("manual overview refresh was not started")
	}
	return env.waitSettled(t)
}

func (env *sameScaleOverviewEnv) waitLogLine(t *testing.T, needle string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		text := env.logs.String()
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, needle) {
				t.Logf("log evidence: %s", line)
				return line
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("log line containing %q not found; logs=%s", needle, text)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func sameScaleGoodAnswer(input overview.ModelInput, summary string) string {
	items := make([]map[string]any, 0, 12)
	attention := make([]string, 0, 8)
	running := make([]string, 0, 8)
	facts := 0
	for _, item := range input.Items {
		// 改写清单只允许 fact/message。
		if (item.Kind == "fact" || item.Kind == "message") && facts < 12 {
			facts++
			items = append(items, map[string]any{
				"item_id":   item.ItemID,
				"title":     "请处理：" + item.CardTitle,
				"next_step": "下一步：" + item.CardTitle,
			})
		}
	}
	attentionFacts := 0
	for _, item := range input.Items {
		if (item.Kind == "fact" || item.Kind == "message") && attentionFacts < 8 {
			attentionFacts++
			attention = append(attention, item.ItemID)
		}
	}
	for _, item := range input.Items {
		if item.Kind == "running" && len(running) < 8 {
			running = append(running, item.ItemID)
		}
	}
	sections := []map[string]any{
		{"component": "attention_list", "emphasis": "primary", "title": "先处理这些", "item_ids": attention, "actions": []string{"open_card"}},
		{"component": "running_list", "emphasis": "secondary", "title": "正在执行", "item_ids": running, "actions": []string{"open_card"}},
		{"component": "stat_strip", "emphasis": "compact", "title": "实时计数"},
	}
	raw, _ := json.Marshal(map[string]any{
		"summary": summary, "intro": "同规模合成数据隔离验证。",
		"items": items, "routine_notes": []any{}, "sections": sections,
	})
	return string(raw)
}

func sameScaleUnknownItemAnswer(input overview.ModelInput, marker string) string {
	var doc map[string]any
	if err := json.Unmarshal([]byte(sameScaleGoodAnswer(input, marker+" 不应落库的概要")), &doc); err != nil {
		panic(err)
	}
	if list, ok := doc["items"].([]any); ok && len(list) > 0 {
		if first, ok := list[0].(map[string]any); ok {
			// 运行态 id 是真实存在、但只属于 running_list 的候选；把它写进 items
			// 改写清单就得到线上那种「合法 JSON、合法 id、但 kind 不允许」的 item_unknown。
			for _, item := range input.Items {
				if item.Kind == "running" {
					first["item_id"] = item.ItemID
					break
				}
			}
		}
	}
	raw, _ := json.Marshal(doc)
	return string(raw)
}

func sameScaleMissingItemIDsAnswer(input overview.ModelInput) string {
	var doc map[string]any
	if err := json.Unmarshal([]byte(sameScaleGoodAnswer(input, "缺 item_ids 的非法合成输出")), &doc); err != nil {
		panic(err)
	}
	if sections, ok := doc["sections"].([]any); ok && len(sections) > 0 {
		if first, ok := sections[0].(map[string]any); ok {
			delete(first, "item_ids")
		}
	}
	raw, _ := json.Marshal(doc)
	return string(raw)
}

func sameScaleReferencingAnswer(input overview.ModelInput, summary, itemID string) string {
	var doc map[string]any
	if err := json.Unmarshal([]byte(sameScaleGoodAnswer(input, summary)), &doc); err != nil {
		panic(err)
	}
	if sections, ok := doc["sections"].([]any); ok && len(sections) > 0 {
		if first, ok := sections[0].(map[string]any); ok {
			if ids, ok := first["item_ids"].([]any); ok {
				combined := append([]any{itemID}, ids...)
				if len(combined) > 8 {
					combined = combined[:8]
				}
				first["item_ids"] = combined
			}
		}
	}
	raw, _ := json.Marshal(doc)
	return string(raw)
}

func sameScaleFactIDs(input overview.ModelInput) map[string]bool {
	ids := map[string]bool{}
	for _, item := range input.Items {
		if item.Kind == "fact" || item.Kind == "message" {
			ids[item.ItemID] = true
		}
	}
	return ids
}

func sameScaleAllCandidateIDs(input overview.ModelInput) map[string]bool {
	ids := sameScaleFactIDs(input)
	for _, item := range input.Items {
		if item.Kind == "running" {
			ids[item.ItemID] = true
		}
	}
	for _, entry := range input.Checkins {
		ids[entry.ItemID] = true
	}
	for _, entry := range input.Routine {
		ids[entry.ItemID] = true
	}
	return ids
}

func sameScaleEnumEqual(got []string, want map[string]bool) bool {
	if len(got) != len(want) {
		return false
	}
	for _, id := range got {
		if !want[id] {
			return false
		}
	}
	return true
}

func assertSameScaleSchema(t *testing.T, record streamCallRecord, label string) {
	t.Helper()
	if record.Strict {
		t.Fatalf("%s: schema must not declare strict mode", label)
	}
	if record.Schema == nil {
		t.Fatalf("%s: request is missing response_format json_schema", label)
	}
	wantFacts := sameScaleFactIDs(record.Input)
	wantAll := sameScaleAllCandidateIDs(record.Input)
	rewrite := agentNestedEnum(t, record.Schema, "properties", "items", "items", "properties", "item_id")
	if !sameScaleEnumEqual(rewrite, wantFacts) {
		t.Fatalf("%s: rewrite item_id enum mismatch: got %v want %v", label, rewrite, wantFacts)
	}
	for _, field := range []string{"sections", "aside"} {
		got := agentNestedEnum(t, record.Schema, "properties", field, "items", "properties", "item_ids", "items")
		if !sameScaleEnumEqual(got, wantAll) {
			t.Fatalf("%s: %s item enum mismatch: got %v want %v", label, field, got, wantAll)
		}
	}
	// 组件约束：条目类组件必须显式带 item_ids；与解析侧的 items_missing 校验对齐。
	required := sameScaleRequiredFields(t, record.Schema, "properties", "sections", "items")
	for _, key := range []string{"component", "emphasis", "width", "height", "title", "item_ids"} {
		if !agentContainsID(required, key) {
			t.Fatalf("%s: section schema lost required field %q: %v", label, key, required)
		}
	}
}

func sameScaleRequiredFields(t *testing.T, root map[string]any, path ...string) []string {
	t.Helper()
	current := root
	for _, key := range path {
		next, ok := current[key].(map[string]any)
		if !ok {
			t.Fatalf("schema path %v: %q is not an object (%T)", path, key, current[key])
		}
		current = next
	}
	list, _ := current["required"].([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		if value, ok := item.(string); ok {
			out = append(out, value)
		}
	}
	return out
}

func TestStreamingSameScaleItemUnknownRetriesOnceAndPersists(t *testing.T) {
	env := newSameScaleOverviewEnv(t, 180)
	probe := &overviewStreamProbe{}
	const marker = "MODEL-RAW-LEAK-MARK"
	const goodSummary = "重试恢复的同规模合成概要"
	probe.setScript(func(call int, input overview.ModelInput) string {
		if call == 1 {
			return sameScaleUnknownItemAnswer(input, marker)
		}
		return sameScaleGoodAnswer(input, goodSummary)
	})
	server := newOverviewStreamServer(t, probe)
	defer server.Close()
	env.setRoutes(t, server.URL)

	snapshot := env.refresh(t)
	if probe.count() != 2 {
		t.Fatalf("expected one retry after item_unknown, got %d calls", probe.count())
	}
	if snapshot.ErrorCode != "" || snapshot.FailureCount != 0 || snapshot.Summary != goodSummary {
		t.Fatalf("retry recovery must persist success, got %+v", snapshot)
	}
	records := probe.records()
	assertSameScaleSchema(t, records[0], "first request")
	assertSameScaleSchema(t, records[1], "retry request")
	if len(records[0].Input.Items) != 66 || len(records[0].Input.ContextMessages) != 8 {
		t.Fatalf("same-scale fixture drifted: items=%d messages=%d", len(records[0].Input.Items), len(records[0].Input.ContextMessages))
	}
	t.Logf("same-scale request payload bytes=%d body bytes=%d items=%d messages=%d", len(records[0].Payload), records[0].BodyBytes, len(records[0].Input.Items), len(records[0].Input.ContextMessages))
	if len(records[0].Payload) < 32000 || len(records[0].Payload) > overview.MaxModelInputBytes {
		t.Fatalf("same-scale payload bytes=%d outside production-sized range", len(records[0].Payload))
	}
	if records[0].Payload != records[1].Payload || !reflect.DeepEqual(records[0].Schema, records[1].Schema) {
		t.Fatalf("retry must reuse the exact same payload and schema")
	}
	if strings.Contains(records[0].System, overview.OverviewItemUnknownRetryInstruction) || strings.Contains(records[0].System, overview.OverviewRetryInstruction) {
		t.Fatalf("first request must not carry retry-only corrections")
	}
	if !strings.Contains(records[1].System, overview.OverviewItemUnknownRetryInstruction) || strings.Contains(records[1].System, overview.OverviewRetryInstruction) {
		t.Fatalf("item_unknown retry must carry only its own fixed correction")
	}
	if strings.Contains(records[1].System, marker) || strings.Contains(records[1].Payload, marker) {
		t.Fatalf("retry request must not echo rejected raw model output")
	}
	if strings.Contains(env.logs.String(), marker) {
		t.Fatalf("logs must not contain rejected raw model output")
	}
	logLine := env.waitLogLine(t, "parse_retry=item_unknown,retry_recovered")
	if strings.Contains(logLine, marker) {
		t.Fatalf("recovery log should be body-free: %s", logLine)
	}
	view := renderOverviewForTest(t, store.New(env.pool), env.workspaceID, env.projectID)
	if view.State != overview.StateReady || view.SummarySource != "ai" || view.Summary != goodSummary {
		t.Fatalf("reopened read should use persisted AI result, got %+v", view)
	}
	if len(view.Layout.Sections) == 0 || len(view.Items) == 0 {
		t.Fatalf("reopened read should render stored layout and items, got %+v", view)
	}
}

func TestStreamingSameScaleMissingItemIDsRetriesOnceAndPersists(t *testing.T) {
	env := newSameScaleOverviewEnv(t, 180)
	probe := &overviewStreamProbe{}
	const goodSummary = "缺 item_ids 重试恢复的同规模合成概要"
	probe.setScript(func(call int, input overview.ModelInput) string {
		if call == 1 {
			return sameScaleMissingItemIDsAnswer(input)
		}
		return sameScaleGoodAnswer(input, goodSummary)
	})
	server := newOverviewStreamServer(t, probe)
	defer server.Close()
	env.setRoutes(t, server.URL)

	snapshot := env.refresh(t)
	if probe.count() != 2 {
		t.Fatalf("expected one retry after items_missing, got %d calls", probe.count())
	}
	if snapshot.ErrorCode != "" || snapshot.FailureCount != 0 || snapshot.Summary != goodSummary {
		t.Fatalf("items_missing retry must persist success, got %+v", snapshot)
	}
	records := probe.records()
	assertSameScaleSchema(t, records[0], "first request")
	assertSameScaleSchema(t, records[1], "retry request")
	if records[0].Payload != records[1].Payload || !reflect.DeepEqual(records[0].Schema, records[1].Schema) {
		t.Fatalf("items_missing retry must reuse the exact same payload and schema")
	}
	if strings.Contains(records[0].System, overview.OverviewRetryInstruction) || strings.Contains(records[0].System, overview.OverviewItemUnknownRetryInstruction) {
		t.Fatalf("first request must not carry retry-only corrections")
	}
	if !strings.Contains(records[1].System, overview.OverviewRetryInstruction) || strings.Contains(records[1].System, overview.OverviewItemUnknownRetryInstruction) {
		t.Fatalf("items_missing retry must carry only its own fixed correction")
	}
	env.waitLogLine(t, "parse_retry=items_missing,retry_recovered")
	view := renderOverviewForTest(t, store.New(env.pool), env.workspaceID, env.projectID)
	if view.State != overview.StateReady || view.SummarySource != "ai" || view.Summary != goodSummary {
		t.Fatalf("reopened read should use persisted AI result, got %+v", view)
	}
}

func TestStreamingSameScaleConsecutiveItemUnknownKeepsLastSuccess(t *testing.T) {
	env := newSameScaleOverviewEnv(t, 180)
	probe := &overviewStreamProbe{}
	const marker = "MODEL-RAW-LEAK-CONSECUTIVE"
	const firstSummary = "第一次成功保留的同规模合成概要"
	probe.setScript(func(call int, input overview.ModelInput) string {
		if call == 1 {
			return sameScaleGoodAnswer(input, firstSummary)
		}
		return sameScaleUnknownItemAnswer(input, marker)
	})
	server := newOverviewStreamServer(t, probe)
	defer server.Close()
	env.setRoutes(t, server.URL)

	first := env.refresh(t)
	if first.ErrorCode != "" || first.Summary != firstSummary {
		t.Fatalf("first generation should succeed, got %+v", first)
	}
	firstItems, firstLayout := first.ItemsJSON, first.LayoutJSON

	insertOverviewComment(t, env.pool, env.workspaceID, env.dialogIDs[0], env.humanID, "连续非法刷新前的新可见消息")
	second := env.refresh(t)
	if probe.count() != 3 {
		t.Fatalf("consecutive invalid generation must retry exactly once (3 calls total), got %d", probe.count())
	}
	if second.ErrorCode != "invalid_output" || second.FailureCount != 1 {
		t.Fatalf("consecutive invalid outputs must fail as invalid_output, got %+v", second)
	}
	if second.Summary != first.Summary || second.ItemsJSON != firstItems || second.LayoutJSON != firstLayout || !second.GeneratedAt.Equal(first.GeneratedAt) {
		t.Fatalf("failure must preserve the last successful snapshot")
	}
	records := probe.records()
	assertSameScaleSchema(t, records[1], "second generation first request")
	assertSameScaleSchema(t, records[2], "second generation retry request")
	if strings.Contains(records[1].System, overview.OverviewItemUnknownRetryInstruction) || !strings.Contains(records[2].System, overview.OverviewItemUnknownRetryInstruction) {
		t.Fatalf("retry instructions should only appear on the second call")
	}
	if records[1].Payload != records[2].Payload || !reflect.DeepEqual(records[1].Schema, records[2].Schema) {
		t.Fatalf("retry must reuse the exact same payload and schema")
	}
	if strings.Contains(env.logs.String(), marker) {
		t.Fatalf("failed generation logs must not carry rejected raw output")
	}
	env.waitLogLine(t, "parse_retry=item_unknown,retry_rejected")
	view := renderOverviewForTest(t, store.New(env.pool), env.workspaceID, env.projectID)
	// 刷新失败不再把整页打回程序内容：上一版 AI 概览继续展示，但状态必须是 outdated、
	// 生成时间仍是上次成功的真实时间，页面据此标明「上一版生成于」，不假装刚刚生成。
	if view.State != overview.StateOutdated || view.ErrorCode != "invalid_output" || view.SummarySource != "ai" || view.Summary != firstSummary {
		t.Fatalf("failed refresh must not present stale AI summary as fresh, got %+v", view)
	}
	if view.GeneratedAt == nil || !view.GeneratedAt.Equal(first.GeneratedAt) {
		t.Fatalf("failed refresh must keep the previous generation time, got %+v", view.GeneratedAt)
	}
}

func TestStreamingBudgetInsufficientSkipsItemUnknownRetryAndPreservesLastSuccess(t *testing.T) {
	env := newSameScaleOverviewEnv(t, 180)
	probe := &overviewStreamProbe{}
	const marker = "MODEL-RAW-LEAK-BUDGET"
	const firstSummary = "预算不足前保留的同规模合成概要"
	probe.setScript(func(call int, input overview.ModelInput) string {
		if call == 1 {
			return sameScaleGoodAnswer(input, firstSummary)
		}
		return sameScaleUnknownItemAnswer(input, marker)
	})
	server := newOverviewStreamServer(t, probe)
	defer server.Close()
	env.setRoutes(t, server.URL)

	first := env.refresh(t)
	if first.ErrorCode != "" || first.Summary != firstSummary {
		t.Fatalf("first generation should succeed, got %+v", first)
	}
	firstItems, firstLayout := first.ItemsJSON, first.LayoutJSON

	insertOverviewComment(t, env.pool, env.workspaceID, env.dialogIDs[0], env.humanID, "预算不足用例的新可见消息")
	// 总预算压到 10s（低于重试最小剩余预算 45s）：首次严格校验被拒后不应再发第二次请求。
	env.dispatcher.overviewTimeout = 10 * time.Second
	second := env.refresh(t)
	if probe.count() != 2 {
		t.Fatalf("insufficient remaining budget must skip retry (1 + 1 calls), got %d", probe.count())
	}
	if second.ErrorCode != "invalid_output" || second.FailureCount != 1 {
		t.Fatalf("skipped retry must still fail as invalid_output, got %+v", second)
	}
	if second.Summary != first.Summary || second.ItemsJSON != firstItems || second.LayoutJSON != firstLayout || !second.GeneratedAt.Equal(first.GeneratedAt) {
		t.Fatalf("skipped retry failure must preserve last successful snapshot")
	}
	records := probe.records()
	if strings.Contains(records[1].System, overview.OverviewItemUnknownRetryInstruction) || strings.Contains(records[1].System, overview.OverviewRetryInstruction) {
		t.Fatalf("first request of failed generation must not carry retry-only corrections")
	}
	if strings.Contains(env.logs.String(), marker) {
		t.Fatalf("logs must not leak rejected raw output")
	}
	logLine := env.waitLogLine(t, "parse_retry=item_unknown,retry_skipped_budget")
	if !strings.Contains(logLine, "parse_kind=item_unknown") || strings.Contains(logLine, marker) {
		t.Fatalf("skipped retry log should expose kind and stay body-free: %s", logLine)
	}
	view := renderOverviewForTest(t, store.New(env.pool), env.workspaceID, env.projectID)
	// 刷新失败不再把整页打回程序内容：上一版 AI 概览继续展示，但状态必须是 outdated、
	// 生成时间仍是上次成功的真实时间，页面据此标明「上一版生成于」，不假装刚刚生成。
	if view.State != overview.StateOutdated || view.ErrorCode != "invalid_output" || view.SummarySource != "ai" || view.Summary != firstSummary {
		t.Fatalf("reopened read after skipped retry must not present stale AI summary as fresh, got %+v", view)
	}
	if view.GeneratedAt == nil || !view.GeneratedAt.Equal(first.GeneratedAt) {
		t.Fatalf("failed refresh must keep the previous generation time, got %+v", view.GeneratedAt)
	}
}

func TestStreamingTrimmedInputDropsStaleReferenceAndNextGoodRecovers(t *testing.T) {
	env := newSameScaleOverviewEnv(t, 180)
	// 上界从 32KB 抬到 35KB（判断契约的增量）后，这套 66 条目 / 8 条消息的夹具落在
	// 35721 字节，已经不让输入超限；而单条消息正文本来就封顶 280 字，加长正文不再改变体积。
	// 这里改为给 8 个讨论各补一条更晚的回复，让上下文消息变成 16 条：裁剪会先丢最旧的
	// 消息回到 8 条附近，条目尾部（含本次要引用的消息条目）仍然留在输入里。
	for _, dialogID := range env.dialogIDs {
		insertOverviewComment(t, env.pool, env.workspaceID, dialogID, env.humanID, sameScalePad("补充讨论正文", 180))
	}
	probe := &overviewStreamProbe{}
	const firstSummary = "第一版引用讨论消息的合成概要"
	var refMu sync.Mutex
	archivedRef := ""
	probe.setScript(func(call int, input overview.ModelInput) string {
		// 裁剪后 Items 尾部会先丢，所以从本次实际输入里挑一条仍存在的消息条目作为引用，
		// 这样用例不依赖 UUID 排序。
		chosen := ""
		for _, item := range input.Items {
			if item.Kind == "message" {
				chosen = item.ItemID
				break
			}
		}
		refMu.Lock()
		archivedRef = chosen
		refMu.Unlock()
		if chosen == "" {
			return ""
		}
		return sameScaleReferencingAnswer(input, firstSummary, chosen)
	})
	server := newOverviewStreamServer(t, probe)
	defer server.Close()
	env.setRoutes(t, server.URL)

	first := env.refresh(t)
	if first.ErrorCode != "" || first.Summary != firstSummary {
		t.Fatalf("first generation should succeed with discussion reference, got %+v", first)
	}
	refMu.Lock()
	referencedRef := archivedRef
	refMu.Unlock()
	if referencedRef == "" {
		t.Fatalf("trimmed first input exposed no message candidate to reference")
	}
	referencedCardID, err := uuid.Parse(strings.TrimPrefix(referencedRef, "message:"))
	if err != nil {
		t.Fatalf("parse referenced message card id from %q: %v", referencedRef, err)
	}
	if !strings.Contains(first.LayoutJSON, referencedRef) {
		t.Fatalf("first stored layout should contain the discussion reference %s", referencedRef)
	}
	records := probe.records()
	if len(records) != 1 {
		t.Fatalf("expected 1 request for first generation, got %d", len(records))
	}
	rec0 := records[0]
	if len(rec0.Payload) > overview.MaxModelInputBytes {
		t.Fatalf("trimmed request payload=%d exceeds cap %d", len(rec0.Payload), overview.MaxModelInputBytes)
	}
	if len(rec0.Input.PreviousSections) != 0 {
		t.Fatalf("first generation should not carry previous sections")
	}
	if len(rec0.Input.ContextMessages) >= 16 || len(rec0.Input.Items) != 66 {
		t.Fatalf("oversized fixture should trim surplus messages only: messages=%d items=%d",
			len(rec0.Input.ContextMessages), len(rec0.Input.Items))
	}
	assertSameScaleSchema(t, rec0, "trimmed first request")
	if strings.Contains(rec0.Payload, "previous_sections") {
		t.Fatalf("trimmed request should not expose previous sections")
	}
	env.waitLogLine(t, "input_trim=")

	// 归档被引用的讨论：上一版布局里的引用已失效，候选里也没有它。
	if _, err := env.pool.Exec(context.Background(), `UPDATE cards SET discussion_state = 'archived' WHERE workspace_id = $1 AND id = $2`,
		env.workspaceID, referencedCardID); err != nil {
		t.Fatalf("archive discussion: %v", err)
	}
	firstItems, firstLayout := first.ItemsJSON, first.LayoutJSON
	probe.setScript(func(call int, input overview.ModelInput) string {
		// 模拟不遵守枚举的上游，继续回显已归档的旧引用；item_reference 不应重试。
		return sameScaleReferencingAnswer(input, "过期引用不应落库的合成概要", referencedRef)
	})
	second := env.refresh(t)
	if probe.count() != 2 {
		t.Fatalf("stale item_reference must not retry (2 calls total), got %d", probe.count())
	}
	rec1 := probe.records()[1]
	if len(rec1.Payload) > overview.MaxModelInputBytes {
		t.Fatalf("second request payload=%d exceeds cap %d", len(rec1.Payload), overview.MaxModelInputBytes)
	}
	if len(rec1.Input.PreviousSections) != 0 {
		t.Fatalf("oversized second request should not carry previous sections")
	}
	if strings.Contains(rec1.Payload, referencedRef) {
		t.Fatalf("trimmed request payload must not include archived discussion id %s", referencedRef)
	}
	assertSameScaleSchema(t, rec1, "trimmed second request")
	if agentContainsID(agentNestedEnum(t, rec1.Schema, "properties", "sections", "items", "properties", "item_ids", "items"), referencedRef) {
		t.Fatalf("trimmed schema must not include archived discussion id")
	}
	if second.ErrorCode != "invalid_output" || second.FailureCount != 1 {
		t.Fatalf("stale item_reference should fail invalid_output, got %+v", second)
	}
	if second.Summary != first.Summary || second.ItemsJSON != firstItems || second.LayoutJSON != firstLayout || !second.GeneratedAt.Equal(first.GeneratedAt) {
		t.Fatalf("stale reference failure must preserve last successful snapshot")
	}
	if active := probe.records()[1]; strings.Contains(active.System, overview.OverviewItemUnknownRetryInstruction) || strings.Contains(active.System, overview.OverviewRetryInstruction) {
		t.Fatalf("item_reference rejection must not inject a retry correction")
	}
	logLine := env.waitLogLine(t, "parse_detail=item_reference")
	if !strings.Contains(logLine, "error_code=invalid_output") || !strings.Contains(logLine, "stage=parse") || !strings.Contains(logLine, "parse_kind=layout_field") || strings.Contains(logLine, "parse_retry=") {
		t.Fatalf("stale reference log should be strict and retry-free: %s", logLine)
	}
	view := renderOverviewForTest(t, store.New(env.pool), env.workspaceID, env.projectID)
	// 刷新失败不再把整页打回程序内容：上一版 AI 概览继续展示，但状态必须是 outdated、
	// 生成时间仍是上次成功的真实时间，页面据此标明「上一版生成于」，不假装刚刚生成。
	if view.State != overview.StateOutdated || view.ErrorCode != "invalid_output" || view.SummarySource != "ai" || view.Summary != firstSummary {
		t.Fatalf("reopened read after stale rejection must not present stale AI summary as fresh, got %+v", view)
	}
	if view.GeneratedAt == nil || !view.GeneratedAt.Equal(first.GeneratedAt) {
		t.Fatalf("failed refresh must keep the previous generation time, got %+v", view.GeneratedAt)
	}

	probe.setScript(func(call int, input overview.ModelInput) string {
		return sameScaleGoodAnswer(input, "旧引用拒绝后恢复的合成概要")
	})
	third := env.refresh(t)
	if probe.count() != 3 {
		t.Fatalf("recovery generation should use one request, got %d total calls", probe.count())
	}
	if third.ErrorCode != "" || third.FailureCount != 0 || third.Summary != "旧引用拒绝后恢复的合成概要" {
		t.Fatalf("next good generation should persist success, got %+v", third)
	}
	if strings.Contains(string(third.LayoutJSON), referencedRef) {
		t.Fatalf("recovered stored layout must not reference archived discussion")
	}
	view = renderOverviewForTest(t, store.New(env.pool), env.workspaceID, env.projectID)
	if view.State != overview.StateReady || view.SummarySource != "ai" || view.Summary != "旧引用拒绝后恢复的合成概要" {
		t.Fatalf("reopened read should show recovered AI summary, got %+v", view)
	}
}
