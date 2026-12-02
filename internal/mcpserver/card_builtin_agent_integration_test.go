package mcpserver

import (
	"context"
	"testing"

	"github.com/uvwt/CycleDock/internal/agentsession"
	"github.com/uvwt/CycleDock/internal/auth"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/testdb"
)

func TestMCPCardBuiltInAgentSwitchTools(t *testing.T) {
	testdb.ForEach(t, func(t *testing.T, pool *sqldb.DB) {
		ctx := context.Background()
		dataStore := store.New(pool)
		sessionService := agentsession.NewService(pool)

		humanAuth, err := auth.New(pool, auth.Config{AdminPassword: "mcp-card-switch-password"})
		if err != nil {
			t.Fatalf("create human auth: %v", err)
		}
		humanSession, err := humanAuth.Login(ctx, "mcp-card-switch-password")
		if err != nil {
			t.Fatalf("human login: %v", err)
		}
		project, err := dataStore.CreateProject(ctx, humanSession.Identity.WorkspaceID, "MCP Switch Project", "")
		if err != nil {
			t.Fatal(err)
		}

		cs := setupTestMCPClient(t, pool, dataStore, sessionService, humanSession.Identity)

		// 1. create_discussion 支持 builtin_agent_enabled=false，且保持幂等。
		discOut, errText, isErr := callToolJSON[CardOutput](t, cs, "create_discussion", map[string]any{
			"project_id":            project.ID.String(),
			"builtin_agent_enabled": false,
			"idempotency_key":       "mcp-disc-off-1",
		})
		if isErr {
			t.Fatalf("create_discussion failed: %s", errText)
		}
		if discOut.Card.BuiltInAgentEnabled {
			t.Fatalf("expected created discussion builtin_agent_enabled=false")
		}

		// 2. generate_work 缺省为 true，显式 false 时为 false。
		todoDefault, errText, isErr := callToolJSON[CardOutput](t, cs, "generate_work", map[string]any{
			"discussion_id":   discOut.Card.ID,
			"kind":            "todo",
			"title":           "默认开启内置代理 Todo",
			"description":     "验证向后兼容默认 true",
			"idempotency_key": "mcp-gen-default-1",
		})
		if isErr {
			t.Fatalf("generate_work default failed: %s", errText)
		}
		if !todoDefault.Card.BuiltInAgentEnabled {
			t.Fatalf("expected default generated todo builtin_agent_enabled=true")
		}

		todoOff, errText, isErr := callToolJSON[CardOutput](t, cs, "generate_work", map[string]any{
			"discussion_id":         discOut.Card.ID,
			"kind":                  "todo",
			"title":                 "外部专享 Todo",
			"description":           "仅由外部客户端认领",
			"builtin_agent_enabled": false,
			"idempotency_key":       "mcp-gen-off-1",
		})
		if isErr {
			t.Fatalf("generate_work off failed: %s", errText)
		}
		if todoOff.Card.BuiltInAgentEnabled {
			t.Fatalf("expected explicit false generated todo builtin_agent_enabled=false")
		}

		// 3. update_card 支持单独修改 builtin_agent_enabled，且不破坏标题与描述。
		updatedOut, errText, isErr := callToolJSON[CardOutput](t, cs, "update_card", map[string]any{
			"card_id":               todoOff.Card.ID,
			"builtin_agent_enabled": true,
		})
		if isErr {
			t.Fatalf("update_card builtin_agent_enabled failed: %s", errText)
		}
		if !updatedOut.Card.BuiltInAgentEnabled || updatedOut.Card.Title != "外部专享 Todo" {
			t.Fatalf("unexpected updated card: %+v", updatedOut.Card)
		}

		// 4. get_card 与 list_cards 均返回最新的 builtin_agent_enabled。
		getOut, errText, isErr := callToolJSON[GetCardOutput](t, cs, "get_card", map[string]any{
			"card_id": discOut.Card.ID,
		})
		if isErr {
			t.Fatalf("get_card failed: %s", errText)
		}
		if getOut.Card.BuiltInAgentEnabled {
			t.Fatalf("get_card discOut expected builtin_agent_enabled=false")
		}

		listOut, errText, isErr := callToolJSON[ListCardsOutput](t, cs, "list_cards", map[string]any{})
		if isErr {
			t.Fatalf("list_cards failed: %s", errText)
		}
		found := map[string]bool{}
		for _, c := range listOut.Cards {
			found[c.ID] = c.BuiltInAgentEnabled
		}
		if enabled, ok := found[discOut.Card.ID]; !ok || enabled {
			t.Fatalf("list_cards discOut ok=%v enabled=%v, want false", ok, enabled)
		}
		if enabled, ok := found[todoOff.Card.ID]; !ok || !enabled {
			t.Fatalf("list_cards todoOff ok=%v enabled=%v, want true", ok, enabled)
		}
	})
}
