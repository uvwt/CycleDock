package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
)

// authorizationProbe 是一个独立工作区的授权探针夹具。
//
// 每个子用例各用一个新工作区：认领是「一个工作区同一时间只有一个可认领轮次」，
// 共用工作区会让后一个子用例拿不到 claim，从而测不到授权层。
type authorizationProbe struct {
	store     *store.Store
	ctx       context.Context
	workspace uuid.UUID
	human     uuid.UUID
	agent     uuid.UUID
	toolCtx   dummyToolContext
}

func newAuthorizationProbe(t *testing.T, title string) *authorizationProbe {
	t.Helper()
	dataStore, _ := newAgentIntegrationStore(t)
	ctx := context.Background()

	workspace, err := dataStore.CreateWorkspace(ctx, title)
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Human")
	if err != nil {
		t.Fatalf("create human source: %v", err)
	}
	agentSource, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindCycleAgent, "Agent")
	if err != nil {
		t.Fatalf("create agent source: %v", err)
	}
	return &authorizationProbe{
		store:     dataStore,
		ctx:       ctx,
		workspace: workspace.ID,
		human:     human.ID,
		agent:     agentSource.ID,
		toolCtx:   dummyToolContext{ctx: ctx},
	}
}

// runtime 为指定卡片认领一轮，得到可直接调用 handler 的运行时。
func (p *authorizationProbe) runtime(t *testing.T, cardID uuid.UUID) attemptToolRuntime {
	t.Helper()
	if _, err := p.store.CreateHumanTurn(
		p.ctx, p.workspace, cardID, p.human,
		"授权兜底探针", "authz-"+uuid.NewString(),
		domain.DispatchModeEnqueue,
	); err != nil {
		t.Fatalf("create human turn: %v", err)
	}
	claim, err := p.store.ClaimNextTurnAttempt(
		p.ctx, p.workspace, p.agent, time.Now().UTC(), time.Minute,
	)
	if err != nil {
		t.Fatalf("claim attempt: %v", err)
	}
	if claim == nil {
		t.Fatalf("claim attempt returned nil")
	}
	loaded, err := p.store.LoadAgentCardContext(p.ctx, p.workspace, claim.Attempt.ID, p.agent)
	if err != nil {
		t.Fatalf("load agent card context: %v", err)
	}
	return attemptToolRuntime{store: p.store, context: loaded}
}

// callTool 绕过挂载面直接调用内置工具的 handler，用于验证服务端授权仍在。
func (p *authorizationProbe) callTool(
	t *testing.T, runtime attemptToolRuntime, name string, args map[string]any,
) (map[string]any, error) {
	t.Helper()
	handler, err := runtime.internalHandler(name)
	if err != nil {
		t.Fatalf("resolve handler %s: %v", name, err)
	}
	return handler(p.toolCtx, args)
}

// TestServerSideAuthorizationOutlivesToolVisibility 固定「挂载面收窄」与「服务端授权」是两层。
//
// 这里刻意绕过工具可见性直接调用 handler：即便某类轮次因为挂载矩阵看不见某个工具，
// 直接发起调用也必须在服务端被拒绝。工具不可见只是收窄引导，不是权限边界本身。
func TestServerSideAuthorizationOutlivesToolVisibility(t *testing.T) {
	t.Run("讨论卡上的 check_in 由服务端拒绝", func(t *testing.T) {
		p := newAuthorizationProbe(t, "授权-讨论卡")
		project, err := p.store.CreateProject(p.ctx, p.workspace, "项目", "")
		if err != nil {
			t.Fatalf("create project: %v", err)
		}
		card, _, err := p.store.EnsureMainDiscussion(p.ctx, p.workspace, project.ID, p.human)
		if err != nil {
			t.Fatalf("ensure main discussion: %v", err)
		}
		runtime := p.runtime(t, card.ID)
		_, callErr := p.callTool(t, runtime, "cycledock_check_in", map[string]any{
			"status": "healthy", "content": "讨论卡不该能写巡检", "idempotency_key": "authz-checkin-discussion",
		})
		if callErr == nil {
			t.Fatalf("check_in on discussion card must be rejected by server side")
		}
		if !strings.Contains(callErr.Error(), "ongoing") {
			t.Fatalf("unexpected rejection reason: %v", callErr)
		}
	})

	t.Run("待办卡上的 check_in 由服务端拒绝", func(t *testing.T) {
		p := newAuthorizationProbe(t, "授权-待办卡")
		project, err := p.store.CreateProject(p.ctx, p.workspace, "项目", "")
		if err != nil {
			t.Fatalf("create project: %v", err)
		}
		card, err := p.store.CreateTodoCard(p.ctx, p.workspace, project.ID, p.human, "授权待办", "", uuid.NullUUID{}, 1)
		if err != nil {
			t.Fatalf("create todo card: %v", err)
		}
		runtime := p.runtime(t, card.ID)
		if _, callErr := p.callTool(t, runtime, "cycledock_check_in", map[string]any{
			"status": "healthy", "content": "待办卡不该能写巡检", "idempotency_key": "authz-checkin-todo",
		}); callErr == nil {
			t.Fatalf("check_in on todo card must be rejected by server side")
		}
	})

	t.Run("长期卡上的 confirm_card 由服务端拒绝", func(t *testing.T) {
		p := newAuthorizationProbe(t, "授权-长期卡验收")
		project, err := p.store.CreateProject(p.ctx, p.workspace, "项目", "")
		if err != nil {
			t.Fatalf("create project: %v", err)
		}
		card, err := p.store.CreateOngoingCard(p.ctx, p.workspace, project.ID, p.human, "授权长期卡", "", uuid.NullUUID{})
		if err != nil {
			t.Fatalf("create ongoing card: %v", err)
		}
		runtime := p.runtime(t, card.ID)
		if _, callErr := p.callTool(t, runtime, "cycledock_confirm_card", map[string]any{
			"content": "长期卡不该能验收", "idempotency_key": "authz-confirm-ongoing",
		}); callErr == nil {
			t.Fatalf("confirm_card on ongoing card must be rejected by server side")
		}
	})

	t.Run("长期卡上的 Webhook 写入由服务端拒绝", func(t *testing.T) {
		p := newAuthorizationProbe(t, "授权-长期卡Webhook")
		project, err := p.store.CreateProject(p.ctx, p.workspace, "项目", "")
		if err != nil {
			t.Fatalf("create project: %v", err)
		}
		card, err := p.store.CreateOngoingCard(p.ctx, p.workspace, project.ID, p.human, "授权长期卡", "", uuid.NullUUID{})
		if err != nil {
			t.Fatalf("create ongoing card: %v", err)
		}
		runtime := p.runtime(t, card.ID)
		writeErr := runtime.ensureTriggerWriteAllowed("cycledock_create_trigger")
		if writeErr == nil {
			t.Fatalf("trigger write on ongoing card must be rejected by server side")
		}
		if !strings.Contains(writeErr.Error(), "discussion or todo") {
			t.Fatalf("unexpected rejection reason: %v", writeErr)
		}
	})

	t.Run("主动轮次上的 Webhook 写入由服务端拒绝", func(t *testing.T) {
		p := newAuthorizationProbe(t, "授权-主动轮次Webhook")
		project, err := p.store.CreateProject(p.ctx, p.workspace, "项目", "")
		if err != nil {
			t.Fatalf("create project: %v", err)
		}
		card, _, err := p.store.EnsureMainDiscussion(p.ctx, p.workspace, project.ID, p.human)
		if err != nil {
			t.Fatalf("ensure main discussion: %v", err)
		}
		runtime := p.runtime(t, card.ID)
		runtime.context.IsBuiltInProactive = true
		writeErr := runtime.ensureTriggerWriteAllowed("cycledock_create_trigger")
		if writeErr == nil {
			t.Fatalf("trigger write during built-in proactive turn must be rejected by server side")
		}
		if !strings.Contains(writeErr.Error(), "built-in proactive") {
			t.Fatalf("unexpected rejection reason: %v", writeErr)
		}
	})

	t.Run("待办卡上的 list_cards 由服务端拒绝", func(t *testing.T) {
		p := newAuthorizationProbe(t, "授权-待办卡盘点")
		project, err := p.store.CreateProject(p.ctx, p.workspace, "项目", "")
		if err != nil {
			t.Fatalf("create project: %v", err)
		}
		card, err := p.store.CreateTodoCard(p.ctx, p.workspace, project.ID, p.human, "授权待办", "", uuid.NullUUID{}, 1)
		if err != nil {
			t.Fatalf("create todo card: %v", err)
		}
		runtime := p.runtime(t, card.ID)
		if _, callErr := p.callTool(t, runtime, "cycledock_list_cards", map[string]any{"scope": "workspace"}); callErr == nil {
			t.Fatalf("list_cards on todo card must be rejected by server side")
		}
	})

	t.Run("主动轮次上的 update_card 由服务端拒绝", func(t *testing.T) {
		p := newAuthorizationProbe(t, "授权-主动轮次改卡")
		project, err := p.store.CreateProject(p.ctx, p.workspace, "项目", "")
		if err != nil {
			t.Fatalf("create project: %v", err)
		}
		card, _, err := p.store.EnsureMainDiscussion(p.ctx, p.workspace, project.ID, p.human)
		if err != nil {
			t.Fatalf("ensure main discussion: %v", err)
		}
		runtime := p.runtime(t, card.ID)
		runtime.context.IsBuiltInProactive = true
		_, callErr := p.callTool(t, runtime, "cycledock_update_card", map[string]any{
			"description": "主动轮次不该能改卡",
		})
		if callErr == nil {
			t.Fatalf("update_card during built-in proactive turn must be rejected by server side")
		}
		if !strings.Contains(callErr.Error(), "built-in proactive") {
			t.Fatalf("unexpected rejection reason: %v", callErr)
		}
	})
}

// TestProactiveMainChatInstructionsMatchMountedTools 要求主动轮次的系统指令与挂载面一致。
//
// 挂载面给了 8 个只读工具，指令却只提到其中一部分时，模型容易自行猜测其余工具的边界。
func TestProactiveMainChatInstructionsMatchMountedTools(t *testing.T) {
	card := store.AgentCardContext{
		WorkspaceName:      "ws",
		ProjectName:        "proj",
		CardTitle:          "主聊天",
		CardKind:           domain.CardKindDiscussion,
		IsMainDiscussion:   true,
		IsBuiltInProactive: true,
	}
	instructions := buildADKInstructions(card, "", `{"nodes":[]}`)
	if strings.Contains(instructions, "cycledock_inspect_card_session") {
		t.Error("proactive instructions must not mention card session inspection")
	}
	human := card
	human.IsBuiltInProactive = false
	if !strings.Contains(buildADKInstructions(human, "", ""), "cycledock_inspect_card_session") {
		t.Error("human Discussion instructions must still describe card session inspection")
	}
	// MCP 检索与调用在指令里以「设备 Skill / MCP 工具」的口径统称，单独按工具名核对会误报。
	for _, name := range []string{
		"reply_message",
		"cycledock_list_cards",
		"cycledock_list_schedules",
		"cycledock_list_watchers",
		"cycledock_list_triggers",
	} {
		if !strings.Contains(instructions, name) {
			t.Errorf("主动轮次指令未说明已挂载工具 %s 的用途", name)
		}
	}
}
