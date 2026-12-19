package agent

import (
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
)

// 内置工具挂载矩阵。
//
// 这里只决定「模型能看见哪些内置工具」，不承担权限判定：同一个工具真正被调用时，
// 仍由 handler 与 Domain 状态机各自校验工作区、卡种与目标范围。两层必须同时成立，
// 所以本文件的改动不能替代服务端校验，也不能只靠服务端校验把写工具留在模型顺手可用的位置。
//
// 矩阵只做「少挂」不做「多挂」：新工具默认对所有卡种可见，除非在这里显式排除。
// 这样新增只读工具不会因为漏填矩阵而整体不可用；反过来，新增写工具必须自己补齐
// 卡种限制，否则就会默认对全部卡种开放。

// builtInProactiveToolNames 是主聊天内置主动轮次（后台静默定时触发）的全部内置工具。
// 这类轮次只有两种结局：读完就发 1 条气泡，或什么都不发；因此只保留读取与 MCP 检索，
// 任何建卡、改卡、改日程、Webhook 配置、等待项登记都不在其中。
//
// 刻意不含 cycledock_inspect_card_session：后台主动轮次不应翻阅任意卡片的会话全文。
// 人工 Discussion 轮次不在此白名单约束范围内，仍可按需读取下属任务卡会话。
var builtInProactiveToolNames = map[string]bool{
	"reply_message":            true,
	"cycledock_list_cards":     true,
	"cycledock_list_schedules": true,
	"cycledock_list_watchers":  true,
	"cycledock_list_triggers":  true,
	"search_mcp_tools":         true,
	"call_mcp_tool":            true,
	// 联网搜索是只读能力：主动轮次同样使用所在工作区保存的服务商配置。
	"web_search": true,
}

// workCardOnlyUnmountedTools 是只归属 Discussion 的全局视角工具。
// Todo 与 Ongoing 等具体工作卡互相自治：禁止全局盘点与翻阅彼此底层会话，
// 协作必须通过 cycledock_send_card_message 显式委派。
var workCardOnlyUnmountedTools = map[string]bool{
	"cycledock_list_cards":           true,
	"cycledock_inspect_card_session": true,
}

// discussionUnmountedTools：讨论卡不是工作卡，没有可验收的执行成果也没有可巡检的健康状态。
var discussionUnmountedTools = map[string]bool{
	"cycledock_check_in":     true,
	"cycledock_confirm_card": true,
}

// todoUnmountedTools：Todo 卡只执行自身任务，不派生新卡；巡检只服务于 Ongoing 健康状态。
var todoUnmountedTools = map[string]bool{
	"cycledock_generate_work": true,
	"cycledock_check_in":      true,
}

// ongoingUnmountedTools：Ongoing 由人派生并长期运行，不允许自行再派生新卡；
// 确认与验收只对 Todo 有意义，Ongoing 用 check_in 表达健康事实。
var ongoingUnmountedTools = map[string]bool{
	"cycledock_generate_work": true,
	"cycledock_confirm_card":  true,
}

// toolMountedForTurn 返回某类卡种 / 轮次是否给模型挂载指定内置工具。
func toolMountedForTurn(card store.AgentCardContext, toolName string) bool {
	if card.IsBuiltInProactive {
		return builtInProactiveToolNames[toolName]
	}
	if card.CardKind != domain.CardKindDiscussion && workCardOnlyUnmountedTools[toolName] {
		return false
	}
	// Webhook 写入口属于工作区配置：沿用触发器模块既有的卡种判定，
	// 不在这里另写一份白名单，避免两处规则漂移。
	if isTriggerWriteToolName(toolName) && !triggerWriteAllowedForCard(card.CardKind) {
		return false
	}
	switch card.CardKind {
	case domain.CardKindDiscussion:
		return !discussionUnmountedTools[toolName]
	case domain.CardKindTodo:
		return !todoUnmountedTools[toolName]
	case domain.CardKindOngoing:
		return !ongoingUnmountedTools[toolName]
	default:
		return true
	}
}
