package agent

import (
	"testing"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/store"
)

// 换档或换模型时不能复用上一份推理上下文：路由键必须把档位和模型名一起算进去。
func TestReasoningRouteKeySeparatesEffortAndModel(t *testing.T) {
	base := store.ModelRoute{
		ID:           uuid.New(),
		ProviderType: "openai_compatible",
		Model:        "gpt-6.3-astra",
	}
	baseURL := "http://127.0.0.1:18090/v1"

	keys := map[string]bool{}
	for _, config := range []modelclient.Config{
		{BaseURL: baseURL, Model: base.Model, ReasoningEffort: ""},
		{BaseURL: baseURL, Model: base.Model, ReasoningEffort: "high"},
		{BaseURL: baseURL, Model: base.Model, ReasoningEffort: "low"},
		{BaseURL: baseURL, Model: "other-model", ReasoningEffort: "high"},
	} {
		key := reasoningRouteKey(base, config)
		if keys[key] {
			t.Fatalf("route key collision for config %+v", config)
		}
		keys[key] = true
	}

	// 另一个路由即使模型和档位完全相同也不共享键。
	other := base
	other.ID = uuid.New()
	if reasoningRouteKey(base, modelclient.Config{BaseURL: baseURL}) ==
		reasoningRouteKey(other, modelclient.Config{BaseURL: baseURL}) {
		t.Fatalf("distinct routes must not share a reasoning key")
	}
}
