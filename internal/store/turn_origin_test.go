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

// 跟催尾部追加给 Agent 的内部操作规则不属于触发事实，不能出现在可展开原文里。
func TestFollowupFactTrimsInternalInstruction(t *testing.T) {
	ws, card, actor, target, followup := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	facts := "[后续跟进核查] 你之前收到子任务回执（card_id=" + target.String() + "），系统登记了一项需要跟进的后续，至今仍没有可核实的交代。\n" +
		"followup_id=" + followup.String() + "\nround=1\n已自动跟催 1/3 次；已交代内容：waiting_for=；next_step=复查移动端搜索框；note="
	key := "card-followup:" + followup.String() + ":check:1"
	for _, suffix := range []string{"", "\n" + checkInstruction, "\n请先核实实际进展，再用自然的中文在主聊天向用户说明现状。"} {
		content := facts + suffix
		hash := stableRequestHash("card_followup", ws.String(), card.String(), actor.String(), key, content)
		got := callbackFacts(ws, card, actor, key, hash, content)
		if got.target != target || got.kind != "followup" || got.text != facts {
			t.Fatalf("followup snapshot mismatch: %+v", got)
		}
		if strings.Contains(got.text, "cycledock_watch_event") || strings.Contains(got.text, "reply_message") {
			t.Fatal("internal instruction leaked into trigger text")
		}
		if callbackFacts(ws, card, actor, key, "", content).kind != "" {
			t.Fatal("forged followup classified")
		}
	}
}

// 待人工确认的提示同样不能把尾部内部规则带进原文（含历史缩写版本），且事实本身不被误裁。
func TestNoticeFactTrimsInternalInstruction(t *testing.T) {
	ws, card, actor, target, followup := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	facts := "[后续跟进待人工确认] 子任务回执（card_id=" + target.String() + "）的跟进项需要用户确认，系统不会自动销账。\n" +
		"followup_id=" + followup.String() + "\nround=1\n原因=等待用户确认；已交代内容：waiting_for=；next_step=；note=请先核实实际进展后再说明"
	key := "card-followup:" + followup.String() + ":notice"
	for _, suffix := range []string{"", "\n" + noticeInstruction, "\n请用自然的一句中文向用户说明现在卡在哪一步、需要用户确认什么。"} {
		content := facts + suffix
		hash := stableRequestHash("card_followup", ws.String(), card.String(), actor.String(), key, content)
		got := callbackFacts(ws, card, actor, key, hash, content)
		if got.target != target || got.kind != "notice" || got.text != facts {
			t.Fatalf("notice snapshot mismatch: %+v", got)
		}
		if strings.Contains(got.text, noticeInstruction) || strings.Contains(got.text, "reply_message") {
			t.Fatal("internal instruction leaked into notice text")
		}
		if callbackFacts(ws, card, actor, key, "", content).kind != "" {
			t.Fatal("forged notice classified")
		}
	}
}
