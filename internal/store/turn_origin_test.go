package store

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/agentdata"
)

func TestCallbackFacts(t *testing.T) {
	ws, card, actor, target := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	raw := target.String()
	key := SupervisorReviewCallbackKey(target, 2)
	facts := "子任务终态回调：" + strings.Repeat("测", 8000) + "（" + raw + "）已进入 Review。\ncard_id=" + raw + "\nkind=todo\noutcome=review"
	for _, suffix := range []string{"", "\n" + reviewInstruction, "\n请向用户总结结果。这是完成回调，不要自动重开。"} {
		content := facts + suffix
		hash := stableRequestHash("supervisor_callback", ws.String(), card.String(), actor.String(), raw, content)
		got := callbackFacts(ws, card, actor, key, hash, content)
		if got.target != target || got.kind != "review" || got.text != facts {
			t.Fatal("review snapshot mismatch")
		}
		if callbackFacts(ws, card, actor, key, "", content).kind != "" || callbackFacts(ws, card, actor, "", hash, content).kind != "" {
			t.Fatal("unknown or forged source classified")
		}
	}
	for _, text := range []string{"Authorization: Bearer sample", "cookie: example", "api_key=demo", "token=demo", "<think>private", "system_prompt=internal"} {
		if safeTriggerText(text) != agentdata.Redacted {
			t.Fatal("sensitive trigger leaked")
		}
	}
}
