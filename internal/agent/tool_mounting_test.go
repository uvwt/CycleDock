package agent

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
)

// builtInToolsFor 返回某类卡种 / 轮次实际挂载的内置工具名（不含按服务可用性附加的
// 历史、附件、产物与设备 / MCP 原生工具），按名称排序便于比较与打印。
func builtInToolsFor(t *testing.T, ctx store.AgentCardContext) []string {
	t.Helper()
	tools, err := buildADKTools(context.Background(), attemptToolRuntime{context: ctx})
	if err != nil {
		t.Fatalf("build tools: %v", err)
	}
	names := make([]string, 0, len(tools))
	for _, item := range tools {
		names = append(names, item.Name())
	}
	sort.Strings(names)
	return names
}

// TestToolMountingMatrix 钉住四类卡种与主聊天主动轮次的内置工具挂载面。
//
// 这个用例的价值不在「数量等于多少」，而在于把「哪些工具不该出现在模型请求里」
// 一次性写清楚：以后新增工具若忘了规划卡种归属，这里会立刻暴露。
func TestToolMountingMatrix(t *testing.T) {
	discussion := store.AgentCardContext{CardKind: domain.CardKindDiscussion}
	todo := store.AgentCardContext{CardKind: domain.CardKindTodo}
	ongoing := store.AgentCardContext{CardKind: domain.CardKindOngoing}
	proactive := store.AgentCardContext{
		CardKind:           domain.CardKindDiscussion,
		IsMainDiscussion:   true,
		IsBuiltInProactive: true,
	}

	for _, test := range []struct {
		name        string
		ctx         store.AgentCardContext
		wantCount   int
		wantPresent []string
		wantAbsent  []string
	}{
		{
			name:      "discussion",
			ctx:       discussion,
			wantCount: 20,
			wantPresent: []string{
				"reply_message", "cycledock_list_cards", "cycledock_inspect_card_session",
				"cycledock_generate_work", "cycledock_send_card_message", "cycledock_update_card",
				"cycledock_list_schedules", "cycledock_watch_event", "cycledock_schedule_wakeup",
				"cycledock_list_watchers", "cycledock_cancel_watcher",
				"cycledock_list_triggers", "cycledock_create_trigger", "cycledock_update_trigger",
				"cycledock_delete_trigger", "search_mcp_tools", "call_mcp_tool",
			},
			// 讨论卡没有可验收的交付物，也没有可巡检的健康状态。
			wantAbsent: []string{"cycledock_check_in", "cycledock_confirm_card"},
		},
		{
			name:      "todo",
			ctx:       todo,
			wantCount: 18,
			wantPresent: []string{
				"reply_message", "cycledock_confirm_card", "cycledock_update_card",
				"cycledock_send_card_message", "cycledock_list_schedules", "cycledock_create_schedule",
				"cycledock_watch_event", "cycledock_schedule_wakeup", "cycledock_list_watchers",
				"cycledock_cancel_watcher", "cycledock_list_triggers", "cycledock_create_trigger",
				"cycledock_update_trigger", "cycledock_delete_trigger",
				"search_mcp_tools", "call_mcp_tool",
			},
			// 工作卡互相自治：不能全局盘点、不能翻阅别卡会话、不能派生新卡。
			// Todo 的巡检没有意义（巡检是 Ongoing 健康事实）。
			wantAbsent: []string{
				"cycledock_list_cards", "cycledock_inspect_card_session",
				"cycledock_generate_work", "cycledock_check_in",
			},
		},
		{
			name:      "ongoing-manual",
			ctx:       ongoing,
			wantCount: 15,
			// 人工轮次保留完整排程管理。
			wantPresent: []string{
				"reply_message", "cycledock_check_in", "cycledock_update_card",
				"cycledock_send_card_message",
				"cycledock_list_schedules", "cycledock_create_schedule",
				"cycledock_update_schedule", "cycledock_delete_schedule",
				"cycledock_list_watchers", "cycledock_watch_event", "cycledock_schedule_wakeup",
				"cycledock_cancel_watcher",
				"cycledock_list_triggers", "search_mcp_tools", "call_mcp_tool",
			},
			// Ongoing 由人派生；确认与验收只属于 Todo；Webhook 写入被触发器模块的卡种规则挡住。
			wantAbsent: []string{
				"cycledock_generate_work", "cycledock_confirm_card",
				"cycledock_list_cards", "cycledock_inspect_card_session",
				"cycledock_create_trigger", "cycledock_update_trigger", "cycledock_delete_trigger",
			},
		},
		{
			name:      "built-in-proactive",
			ctx:       proactive,
			wantCount: 7,
			wantPresent: []string{
				"reply_message", "cycledock_list_cards",
				"cycledock_list_schedules", "cycledock_list_watchers", "cycledock_list_triggers",
				"search_mcp_tools", "call_mcp_tool",
			},
			// 主动轮次只读：建卡、改卡、排程写入、Webhook 写入、等待项登记与取消都不挂。
			wantAbsent: []string{
				"cycledock_inspect_card_session",
				"cycledock_generate_work", "cycledock_send_card_message", "cycledock_update_card",
				"cycledock_check_in", "cycledock_confirm_card",
				"cycledock_create_schedule", "cycledock_update_schedule", "cycledock_delete_schedule",
				"cycledock_watch_event", "cycledock_schedule_wakeup", "cycledock_cancel_watcher",
				"cycledock_create_trigger", "cycledock_update_trigger", "cycledock_delete_trigger",
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			names := builtInToolsFor(t, test.ctx)
			if len(names) != test.wantCount {
				t.Fatalf("内置工具数量=%d，期望 %d: %s", len(names), test.wantCount, strings.Join(names, ", "))
			}
			present := map[string]bool{}
			for _, name := range names {
				present[name] = true
			}
			for _, want := range test.wantPresent {
				if !present[want] {
					t.Errorf("期望挂载 %s，实际: %s", want, strings.Join(names, ", "))
				}
			}
			for _, unwanted := range test.wantAbsent {
				if present[unwanted] {
					t.Errorf("不应挂载 %s，实际: %s", unwanted, strings.Join(names, ", "))
				}
			}
		})
	}
}

// TestToolMountingCoversEveryDefinition 保证矩阵对每个内置工具给出明确归属：
// 任何工具在四类卡里至少有一类能挂载，也不存在声明了却永远挂不上、或跨卡泄漏的遗漏。
func TestToolMountingCoversEveryDefinition(t *testing.T) {
	// web_search 是否挂载取决于所在工作区是否启用了联网搜索并保存了服务商密钥，
	// 矩阵用已配置的工作区验证它在常规卡种与定时轮次上有明确归属。
	workspaceID := uuid.MustParse("12121212-1212-4212-8212-121212121212")
	configured := testWorkspaceWebSearchService(workspaceID, true, "fixture-"+uuid.NewString(), nil)
	seen := map[string]bool{}
	cardContexts := []store.AgentCardContext{
		{WorkspaceID: workspaceID, CardKind: domain.CardKindDiscussion},
		{WorkspaceID: workspaceID, CardKind: domain.CardKindTodo},
		{WorkspaceID: workspaceID, CardKind: domain.CardKindOngoing},
		{WorkspaceID: workspaceID, CardKind: domain.CardKindDiscussion, IsMainDiscussion: true, IsBuiltInProactive: true},
	}
	for _, cardContext := range cardContexts {
		for _, name := range builtInToolNamesWithWebSearch(t, cardContext, configured) {
			seen[name] = true
		}
	}
	var unmounted []string
	for _, definition := range internalToolDefinitions() {
		if !seen[definition.Function.Name] {
			unmounted = append(unmounted, definition.Function.Name)
		}
	}
	if len(unmounted) > 0 {
		t.Fatalf("这些内置工具在所有卡种上都挂不上，矩阵漏项: %s", strings.Join(unmounted, ", "))
	}
}

// TestProactiveMountingIsSubsetOfMainChat 保证主动轮次只是主聊天能力的收缩，
// 不会因为白名单写错而出现主聊天没有、只有后台定时轮次才有的工具。
func TestProactiveMountingIsSubsetOfMainChat(t *testing.T) {
	mainChat := builtInToolsFor(t, store.AgentCardContext{
		CardKind: domain.CardKindDiscussion, IsMainDiscussion: true,
	})
	allowed := map[string]bool{}
	for _, name := range mainChat {
		allowed[name] = true
	}
	for _, name := range builtInToolsFor(t, store.AgentCardContext{
		CardKind:           domain.CardKindDiscussion,
		IsMainDiscussion:   true,
		IsBuiltInProactive: true,
	}) {
		if !allowed[name] {
			t.Errorf("主动轮次挂载了主聊天没有的工具: %s", name)
		}
	}
}
