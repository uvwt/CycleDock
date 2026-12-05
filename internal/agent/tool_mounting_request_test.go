package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/agentsession"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/realtime"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
)

// requestedBuiltInTools 从真实模型请求体里取出内置基础工具名称，按名称排序。
//
// 这里刻意只统计 internalToolDefinitions() 声明的内置基础工具：按服务可用性附加的
// 历史 / 附件 / 产物工具，以及设备 Skill 与 MCP 原生工具都不计入，
// 以便与挂载矩阵的目标数量对齐。
func requestedBuiltInTools(t *testing.T, body modelRequest) []string {
	t.Helper()
	declared := map[string]bool{}
	for _, definition := range internalToolDefinitions() {
		declared[definition.Function.Name] = true
	}
	encoded, err := json.Marshal(body.Tools)
	if err != nil {
		t.Fatalf("marshal request tools: %v", err)
	}
	var raw []map[string]any
	if err := json.Unmarshal(encoded, &raw); err != nil {
		t.Fatalf("decode request tools: %v", err)
	}
	names := make([]string, 0, len(raw))
	for _, item := range raw {
		name, _ := item["name"].(string)
		if name == "" {
			if fn, ok := item["function"].(map[string]any); ok {
				name, _ = fn["name"].(string)
			}
		}
		if declared[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// turnToolMountCase 描述一类轮次在真实模型请求里应有的基础工具面。
type turnToolMountCase struct {
	name        string
	wantCount   int
	wantPresent []string
	wantAbsent  []string
}

func assertTurnToolMount(t *testing.T, body modelRequest, want turnToolMountCase) {
	t.Helper()
	names := requestedBuiltInTools(t, body)
	t.Logf("[%s] %d 个基础工具：%s", want.name, len(names), strings.Join(names, ", "))
	if len(names) != want.wantCount {
		t.Fatalf("[%s] 内置基础工具数量=%d，期望 %d：%s",
			want.name, len(names), want.wantCount, strings.Join(names, ", "))
	}
	present := map[string]bool{}
	for _, name := range names {
		present[name] = true
	}
	for _, expected := range want.wantPresent {
		if !present[expected] {
			t.Errorf("[%s] 期望挂载 %s，实际：%s", want.name, expected, strings.Join(names, ", "))
		}
	}
	for _, unexpected := range want.wantAbsent {
		if present[unexpected] {
			t.Errorf("[%s] 不应挂载 %s，实际：%s", want.name, unexpected, strings.Join(names, ", "))
		}
	}
}

// turnRequestProbe 收集本轮运行中每一次真实模型请求体。
type turnRequestProbe struct {
	mu       sync.Mutex
	requests []modelRequest
}

func (p *turnRequestProbe) record(body modelRequest) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = append(p.requests, body)
}

func (p *turnRequestProbe) snapshot() []modelRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]modelRequest, len(p.requests))
	copy(out, p.requests)
	return out
}

// newReplyingModelServer 启动一个只会用固定文案结轮的模型服务，并记录每次请求。
//
// 回复固定走 reply_message(end_turn=true)，因此不会触发任何真实写操作，
// 一轮运行最多产生一次模型请求。
func newReplyingModelServer(t *testing.T, probe *turnRequestProbe) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var body modelRequest
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Errorf("decode model request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		probe.record(body)

		w.Header().Set("Content-Type", "application/json")
		writeModelResponse(t, w, "", []modelclient.ToolCall{{
			ID:   "tool-mount-probe-reply-" + uuid.NewString(),
			Type: "function",
			Function: modelclient.ToolFunction{
				Name: "reply_message",
				Arguments: `{"type":"text","content":"工具面探针轮次结束。",` +
					`"end_turn":true,"idempotency_key":"tool-mount-probe-reply"}`,
			},
		}})
	}))
	t.Cleanup(server.Close)
	return server
}

// probeFixture 是一轮请求级探针所需的同一个工作区内的固定夹具。
type probeFixture struct {
	dataStore *store.Store
	pool      *sqldb.DB
	workspace uuid.UUID
	human     uuid.UUID
	project   uuid.UUID
	settings  store.AgentSettings
	runner    *Runner
}

// newProbeFixture 在同一工作区内准备好数据库、模型服务与 Runner。
//
// 所有轮次夹具都放在同一个工作区里，避免出现「在工作区 A 建卡、却在工作区 B 认领执行」。
func newProbeFixture(t *testing.T, probe *turnRequestProbe) *probeFixture {
	t.Helper()
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, "工具面探针工作区")
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatalf("create human source: %v", err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "探针项目", "")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	settings, err := dataStore.SaveAgentSettings(
		ctx, workspace.ID, testRunnerSettings(newReplyingModelServer(t, probe).URL, "tool-mount-probe-model"),
	)
	if err != nil {
		t.Fatalf("save agent settings: %v", err)
	}

	return &probeFixture{
		dataStore: dataStore,
		pool:      pool,
		workspace: workspace.ID,
		human:     human.ID,
		project:   project.ID,
		settings:  settings,
		runner: NewRunner(dataStore, modelclient.New(), nil, RunnerConfig{
			SessionService: agentsession.NewPostgresService(pool),
			Live:           realtime.NewHub(),
		}),
	}
}

// runClaimedAttempt 认领并跑完当前排队的一轮执行，返回本轮产生的模型请求。
func (f *probeFixture) runClaimedAttempt(t *testing.T, probe *turnRequestProbe) []modelRequest {
	t.Helper()
	ctx := context.Background()
	claim, err := f.dataStore.ClaimNextTurnAttempt(ctx, f.workspace, f.settings.SourceID, time.Now().UTC(), time.Minute)
	if err != nil {
		t.Fatalf("claim attempt: %v", err)
	}
	if claim == nil {
		t.Fatalf("claim attempt returned nil: 说明没有可执行的排队轮次")
	}
	before := len(probe.snapshot())
	if err := f.runner.RunAttempt(ctx, *claim); err != nil {
		t.Fatalf("run attempt: %v", err)
	}
	requests := probe.snapshot()
	if len(requests) <= before {
		t.Fatalf("本轮没有产生任何模型请求")
	}
	return requests[before:]
}

// assertAllRequests 要求本轮每一次模型请求都满足同一工具面。
func assertAllRequests(t *testing.T, requests []modelRequest, want turnToolMountCase) {
	t.Helper()
	for index, body := range requests {
		assertTurnToolMount(t, body, turnToolMountCase{
			name:        fmt.Sprintf("%s 第%d次请求", want.name, index+1),
			wantCount:   want.wantCount,
			wantPresent: want.wantPresent,
			wantAbsent:  want.wantAbsent,
		})
	}
}

// TestToolMountingOnRealModelRequests 逐类轮次核对真实模型请求里的基础工具面。
//
// 覆盖普通 Discussion、Todo、Ongoing 人工轮次、Ongoing 循环排程自动轮次，
// 以及主聊天内置主动轮次；每类都用真实 Runner 发起一次真实模型请求。
func TestToolMountingOnRealModelRequests(t *testing.T) {
	for _, test := range []struct {
		name    string
		prepare func(t *testing.T, f *probeFixture) turnToolMountCase
	}{
		{
			name:    "discussion",
			prepare: prepareDiscussionTurn,
		},
		{
			name:    "todo",
			prepare: prepareTodoTurn,
		},
		{
			name:    "ongoing-manual",
			prepare: prepareOngoingManualTurn,
		},
		{
			name:    "ongoing-schedule",
			prepare: prepareOngoingScheduleTurn,
		},
		{
			name:    "built-in-proactive",
			prepare: prepareProactiveTurn,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			probe := &turnRequestProbe{}
			f := newProbeFixture(t, probe)
			want := test.prepare(t, f)
			requests := f.runClaimedAttempt(t, probe)
			assertAllRequests(t, requests, want)
		})
	}
}

// 普通 Discussion：不挂 check_in 与 confirm_card，其余内置工具保持可用。
func prepareDiscussionTurn(t *testing.T, f *probeFixture) turnToolMountCase {
	t.Helper()
	ctx := context.Background()
	card, _, err := f.dataStore.EnsureMainDiscussion(ctx, f.workspace, f.project, f.human)
	if err != nil {
		t.Fatalf("ensure main discussion: %v", err)
	}
	if _, err := f.dataStore.CreateHumanTurn(
		ctx, f.workspace, card.ID, f.human, "盘点一下当前进展", "probe-discussion-turn",
		domain.DispatchModeEnqueue,
	); err != nil {
		t.Fatalf("create human turn: %v", err)
	}
	return turnToolMountCase{
		name:      "discussion",
		wantCount: 20,
		wantPresent: []string{
			"reply_message", "cycledock_list_cards", "cycledock_inspect_card_session",
			"cycledock_generate_work", "cycledock_send_card_message", "cycledock_update_card",
			"cycledock_list_schedules", "cycledock_watch_event", "cycledock_schedule_wakeup",
			"cycledock_list_watchers", "cycledock_cancel_watcher",
			"cycledock_list_triggers", "cycledock_create_trigger", "cycledock_update_trigger",
			"cycledock_delete_trigger", "search_mcp_tools", "call_mcp_tool",
		},
		wantAbsent: []string{"cycledock_check_in", "cycledock_confirm_card"},
	}
}

// Todo：不挂 generate_work 与 check_in。
func prepareTodoTurn(t *testing.T, f *probeFixture) turnToolMountCase {
	t.Helper()
	ctx := context.Background()
	card, err := f.dataStore.CreateTodoCard(
		ctx, f.workspace, f.project, f.human, "探针待办", "验证工具挂载面", uuid.NullUUID{}, 1,
	)
	if err != nil {
		t.Fatalf("create todo card: %v", err)
	}
	if _, err := f.dataStore.CreateHumanTurn(
		ctx, f.workspace, card.ID, f.human, "执行这个待办", "probe-todo-turn",
		domain.DispatchModeEnqueue,
	); err != nil {
		t.Fatalf("create human turn: %v", err)
	}
	return turnToolMountCase{
		name:      "todo",
		wantCount: 18,
		wantPresent: []string{
			"reply_message", "cycledock_confirm_card", "cycledock_update_card",
			"cycledock_send_card_message", "cycledock_list_schedules", "cycledock_create_schedule",
			"cycledock_watch_event", "cycledock_schedule_wakeup", "cycledock_list_watchers",
			"cycledock_cancel_watcher", "cycledock_list_triggers", "cycledock_create_trigger",
			"cycledock_update_trigger", "cycledock_delete_trigger",
			"search_mcp_tools", "call_mcp_tool",
		},
		wantAbsent: []string{
			"cycledock_list_cards", "cycledock_inspect_card_session",
			"cycledock_generate_work", "cycledock_check_in",
		},
	}
}

// Ongoing 人工轮次：不挂 generate_work 与 confirm_card，完整保留人工排程管理。
func prepareOngoingManualTurn(t *testing.T, f *probeFixture) turnToolMountCase {
	t.Helper()
	ctx := context.Background()
	card, err := f.dataStore.CreateOngoingCard(
		ctx, f.workspace, f.project, f.human, "探针长期监控", "验证工具挂载面", uuid.NullUUID{},
	)
	if err != nil {
		t.Fatalf("create ongoing card: %v", err)
	}
	if _, err := f.dataStore.CreateHumanTurn(
		ctx, f.workspace, card.ID, f.human, "先检查一次当前状态", "probe-ongoing-manual-turn",
		domain.DispatchModeEnqueue,
	); err != nil {
		t.Fatalf("create human turn: %v", err)
	}
	return turnToolMountCase{
		name:      "ongoing-manual",
		wantCount: 15,
		wantPresent: []string{
			"reply_message", "cycledock_check_in", "cycledock_update_card",
			"cycledock_send_card_message",
			"cycledock_list_schedules", "cycledock_create_schedule",
			"cycledock_update_schedule", "cycledock_delete_schedule",
			"cycledock_list_watchers", "cycledock_watch_event", "cycledock_schedule_wakeup",
			"cycledock_cancel_watcher",
			"cycledock_list_triggers", "search_mcp_tools", "call_mcp_tool",
		},
		wantAbsent: []string{
			"cycledock_generate_work", "cycledock_confirm_card",
			"cycledock_list_cards", "cycledock_inspect_card_session",
			"cycledock_create_trigger", "cycledock_update_trigger", "cycledock_delete_trigger",
		},
	}
}

// Ongoing 循环排程自动轮次：当前仍保留通用排程写入，受限自停尚未落地。
//
// 这里断言的是「现状」而不是目标终态：通用 create/update/delete_schedule 仍在，
// 因为受限自停需要的连续无效计数与新门槛尚未拍板，替代品未上线前不做一刀切下架。
func prepareOngoingScheduleTurn(t *testing.T, f *probeFixture) turnToolMountCase {
	t.Helper()
	ctx := context.Background()
	card, err := f.dataStore.CreateOngoingCard(
		ctx, f.workspace, f.project, f.human, "探针定时监控", "循环排程轮次工具面", uuid.NullUUID{},
	)
	if err != nil {
		t.Fatalf("create ongoing card: %v", err)
	}
	rule := domain.ScheduleRule{
		Frequency: domain.ScheduleDaily,
		Hour:      9,
		Minute:    0,
		Timezone:  "Asia/Shanghai",
	}
	created, err := f.dataStore.CreateSchedule(ctx, f.workspace, card.ID, rule, time.Now().UTC())
	if err != nil {
		t.Fatalf("create schedule: %v", err)
	}
	if _, err := f.dataStore.CreateScheduleTurn(
		ctx, f.workspace, created.ID, created.NextTriggerAt, "按排程检查一次当前状态",
	); err != nil {
		t.Fatalf("create schedule turn: %v", err)
	}
	return turnToolMountCase{
		name:      "ongoing-schedule",
		wantCount: 15,
		wantPresent: []string{
			"reply_message", "cycledock_check_in",
			"cycledock_list_schedules", "cycledock_create_schedule",
			"cycledock_update_schedule", "cycledock_delete_schedule",
			"cycledock_watch_event", "cycledock_schedule_wakeup",
			"cycledock_list_watchers", "cycledock_cancel_watcher",
			"cycledock_update_card", "cycledock_send_card_message",
			"cycledock_list_triggers", "search_mcp_tools", "call_mcp_tool",
		},
		wantAbsent: []string{
			"cycledock_generate_work", "cycledock_confirm_card",
			"cycledock_list_cards", "cycledock_inspect_card_session",
			"cycledock_create_trigger", "cycledock_update_trigger", "cycledock_delete_trigger",
		},
	}
}

// 主聊天内置主动轮次：恰好 8 个只读工具，不含任何写入类工具。
func prepareProactiveTurn(t *testing.T, f *probeFixture) turnToolMountCase {
	t.Helper()
	ctx := context.Background()
	if _, _, err := f.dataStore.EnsureMainDiscussion(ctx, f.workspace, f.project, f.human); err != nil {
		t.Fatalf("ensure main discussion: %v", err)
	}
	// 内置主动轮次的前置条件（已核实）：
	// 1) 工作区存在启用的模型路由且 builtin_agent_enabled=true（newProbeFixture 已满足）；
	// 2) 项目创建时间早于「当前时间 - 1 分钟」，且早于当日触发时刻；
	// 3) 项目内至少存在一条 human 来源的轮次，才认为项目有过人类活动。
	if _, err := f.pool.Exec(ctx,
		`UPDATE projects SET created_at = '2026-11-01T00:00:00Z' WHERE id = $1`, f.project,
	); err != nil {
		t.Fatalf("adjust project created_at: %v", err)
	}
	mainCard, err := f.dataStore.MainDiscussion(ctx, f.workspace, f.project)
	if err != nil {
		t.Fatalf("load main discussion: %v", err)
	}
	if _, err := f.dataStore.CreateHumanTurn(
		ctx, f.workspace, mainCard.ID, f.human, "记录一下最近的关注点", "probe-proactive-seed-turn",
		domain.DispatchModeEnqueue,
	); err != nil {
		t.Fatalf("create seed human turn: %v", err)
	}
	// 先把这条人类轮次结算掉，避免主聊天「忙」判定让主动轮次礼让。
	seedClaim, err := f.dataStore.ClaimNextTurnAttempt(
		ctx, f.workspace, f.settings.SourceID, time.Date(2026, 11, 1, 1, 0, 0, 0, time.UTC), time.Minute,
	)
	if err != nil {
		t.Fatalf("claim seed attempt: %v", err)
	}
	if seedClaim == nil {
		t.Fatalf("seed claim returned nil")
	}
	if err := f.dataStore.CompleteAttempt(
		ctx, f.workspace, seedClaim.Turn.CardID, seedClaim.Attempt.ID, f.settings.SourceID,
		time.Date(2026, 11, 1, 1, 1, 0, 0, time.UTC),
	); err != nil {
		t.Fatalf("complete seed attempt: %v", err)
	}
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load timezone: %v", err)
	}
	day := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	triggerAt, _, _, err := store.BuiltInProactiveTriggerWindow(f.project, day, store.BuiltInProactiveSlots()[0])
	if err != nil {
		t.Fatalf("compute trigger window: %v", err)
	}
	created, err := f.dataStore.ProcessBuiltInProactiveTurns(ctx, f.workspace, triggerAt.Add(time.Minute))
	if err != nil {
		t.Fatalf("process built-in proactive turns: %v", err)
	}
	if len(created) != 1 {
		t.Fatalf("expected exactly 1 built-in proactive turn, got %d", len(created))
	}
	return turnToolMountCase{
		name:      "built-in-proactive",
		wantCount: 7,
		wantPresent: []string{
			"reply_message", "cycledock_list_cards",
			"cycledock_list_schedules", "cycledock_list_watchers", "cycledock_list_triggers",
			"search_mcp_tools", "call_mcp_tool",
		},
		wantAbsent: []string{
			"cycledock_inspect_card_session",
			"cycledock_generate_work", "cycledock_send_card_message", "cycledock_update_card",
			"cycledock_check_in", "cycledock_confirm_card",
			"cycledock_create_schedule", "cycledock_update_schedule", "cycledock_delete_schedule",
			"cycledock_watch_event", "cycledock_schedule_wakeup", "cycledock_cancel_watcher",
			"cycledock_create_trigger", "cycledock_update_trigger", "cycledock_delete_trigger",
		},
	}
}
