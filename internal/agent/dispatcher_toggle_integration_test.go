package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/agentartifact"
	"github.com/uvwt/CycleDock/internal/agentsession"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/store"
)

func TestDispatcherDisableBuiltInAgentKeepsMaintenanceWithoutClaimingTurns(t *testing.T) {
	dataStore, pool := newAgentIntegrationStore(t)
	ctx := context.Background()

	var modelCalls atomic.Int32
	modelHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		modelCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		writeModelResponse(t, w, "unexpected built-in call", nil)
	}))
	defer modelHTTP.Close()

	workspace, err := dataStore.CreateWorkspace(ctx, "Runtime Disabled Workspace")
	if err != nil {
		t.Fatal(err)
	}
	project, err := dataStore.CreateProject(ctx, workspace.ID, "External MCP Only", "")
	if err != nil {
		t.Fatal(err)
	}
	human, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindHuman, "Alice")
	if err != nil {
		t.Fatal(err)
	}
	externalClient, err := dataStore.CreateSource(ctx, workspace.ID, domain.SourceKindOAuthClient, "Antigravity")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.SaveAgentSettings(ctx, workspace.ID, testRunnerSettings(modelHTTP.URL, "test-model")); err != nil {
		t.Fatal(err)
	}

	// 1. 普通待处理 Turn：不应被内置 Dispatcher 认领，模型接口调用数必须为 0。
	todoCard, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID, "交给外部认领", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CreateHumanTurn(ctx, workspace.ID, todoCard.ID, human.ID, "等待外部 MCP 客户端", "runtime-disabled-turn-1", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}

	// 2. 外部客户端过期租约：即便关闭内置 Cycle Agent，维护循环仍应照常回收过期租约。
	expiredCard, err := dataStore.CreateTodoCard(ctx, workspace.ID, project.ID, human.ID, "外部过期租约卡", "", uuid.NullUUID{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CreateHumanTurn(ctx, workspace.ID, expiredCard.ID, human.ID, "外部执行超时", "runtime-disabled-expired", domain.DispatchModeEnqueue); err != nil {
		t.Fatal(err)
	}
	extClaim, err := dataStore.ClaimCardTurnAttempt(ctx, workspace.ID, expiredCard.ID, externalClient.ID, time.Now().UTC().Add(-5*time.Minute), time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	dispatcher := NewDispatcher(dataStore, modelclient.New(), nil, DispatcherConfig{
		DisableBuiltInAgent: true,
		PollInterval:        25 * time.Millisecond,
		MaintenanceEvery:    50 * time.Millisecond,
		SessionService:      agentsession.NewPostgresService(pool),
		ArtifactService:     agentartifact.NewPostgresService(pool),
	})
	dataStore.SetWorkReadyNotifier(dispatcher.Wake)

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = dispatcher.Run(runCtx)
	}()

	time.Sleep(150 * time.Millisecond)
	cancel()
	<-done

	if calls := modelCalls.Load(); calls != 0 {
		t.Fatalf("expected 0 model calls when DisableBuiltInAgent=true, got %d", calls)
	}

	// todoCard 上的 Turn 必须仍处于待处理且无 current Attempt，可供外部客户端认领。
	pendingTurns, err := dataStore.ListPendingTurns(ctx, workspace.ID, todoCard.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pendingTurns) != 1 {
		t.Fatalf("expected 1 pending turn remaining for external client, got %d", len(pendingTurns))
	}
	currentAttempt, err := dataStore.CurrentAttemptView(ctx, workspace.ID, todoCard.ID)
	if err != nil {
		t.Fatal(err)
	}
	if currentAttempt != nil {
		t.Fatalf("expected no built-in attempt claimed, got %+v", currentAttempt)
	}

	// 外部客户端过期的租约必须已被维护循环标记为 expired。
	expiredView, err := dataStore.GetAttemptView(ctx, workspace.ID, extClaim.Attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if expiredView.Status != domain.AttemptStatusExpired {
		t.Fatalf("expected expired external lease to be cleaned up, got status=%s", expiredView.Status)
	}

	// 顺带验证 runnableAgentSettings 拒绝已关闭的工作区配置。
	if runnableAgentSettings(store.AgentSettings{
		WorkspaceAgentSetting: func() (s store.AgentSettings) {
			s.BuiltinAgentEnabled = false
			return s
		}().WorkspaceAgentSetting,
		Routes: []store.ModelRoute{{Enabled: true}},
	}) {
		t.Fatalf("runnableAgentSettings returned true when BuiltinAgentEnabled=false")
	}
}
