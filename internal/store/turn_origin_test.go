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

// 跟催的关联卡恰好就是本卡时，仍要产出类别与裁剪后的触发事实，而不是只剩一个时间戳。
func TestSystemTriggerFactsKeepsOwnCardFollowup(t *testing.T) {
	ws, card, actor, followup := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	facts := "[后续跟进核查] 你之前收到子任务回执（card_id=" + card.String() + "），系统登记了一项需要跟进的后续，至今仍没有可核实的交代。\n" +
		"followup_id=" + followup.String() + "\nround=2\n已自动跟催 2/3 次；已交代内容：waiting_for=CI；next_step=复查窄屏；note="
	key := "card-followup:" + followup.String() + ":check:2"
	content := facts + "\n" + checkInstruction
	hash := stableRequestHash("card_followup", ws.String(), card.String(), actor.String(), key, content)
	kind, text, target, ok := systemTriggerFacts(ws, card, actor, key, hash, content)
	if !ok || kind != "followup" || target != card || text != facts {
		t.Fatalf("own-card followup not classified: kind=%q ok=%v target=%v text=%q", kind, ok, target, text)
	}
	if strings.Contains(text, "cycledock_watch_event") || strings.Contains(text, "reply_message") || strings.Contains(text, checkInstruction) {
		t.Fatal("internal instruction leaked into own-card followup text")
	}
	// 换一张卡重算摘要、或请求摘要不符时都不再算作可展示的触发事实。
	if _, _, _, ok := systemTriggerFacts(ws, uuid.New(), actor, key, hash, content); ok {
		t.Fatal("followup classified for another card")
	}
	if _, _, _, ok := systemTriggerFacts(ws, card, actor, key, "", content); ok {
		t.Fatal("forged followup classified")
	}
}

func TestTriggerOriginKindAndKeyParsing(t *testing.T) {
	watcher, triggerID, delivery := uuid.New(), uuid.New(), "delivery-1"
	for _, c := range []struct{ key, kind string }{
		{"watcher-wakeup:" + watcher.String(), "wakeup"},
		{"watcher-timeout:" + watcher.String(), "timeout"},
		{"watcher:" + watcher.String() + ":" + delivery, "webhook"},
		{"trigger:" + triggerID.String() + ":" + delivery, "webhook"},
		{"", ""},
		{"schedule:2026-12-19", ""},
	} {
		if got := triggerOriginKind(c.key); got != c.kind {
			t.Fatalf("kind of %q = %q, want %q", c.key, got, c.kind)
		}
	}
	if gotWatcher, _, gotDelivery := parseTriggerKey("watcher:" + watcher.String() + ":" + delivery); gotWatcher != watcher || gotDelivery != delivery {
		t.Fatal("watcher event key parsed wrong")
	}
	if gotWatcher, _, _ := parseTriggerKey("watcher-wakeup:" + watcher.String()); gotWatcher != watcher {
		t.Fatal("wakeup key parsed wrong")
	}
	if gotWatcher, _, _ := parseTriggerKey("watcher-timeout:" + watcher.String()); gotWatcher != watcher {
		t.Fatal("timeout key parsed wrong")
	}
	if _, gotTrigger, gotDelivery := parseTriggerKey("trigger:" + triggerID.String() + ":" + delivery); gotTrigger != triggerID.String() || gotDelivery != delivery {
		t.Fatal("trigger key parsed wrong")
	}
	if gotWatcher, gotTrigger, gotDelivery := parseTriggerKey("not-a-trigger-key"); gotWatcher != uuid.Nil || gotTrigger != "" || gotDelivery != "" {
		t.Fatal("unknown key parsed something")
	}
}

// 事件类摘要只用已有的 watcher 字段与投递记录拼一句短描述；没有可用字段就返回空。
func TestComposeTriggerText(t *testing.T) {
	watcher := triggerWatcherFacts{matchKey: "github:uvwt/cycledock:pr:176:ci_completed", note: "等 PR #176 CI"}
	delivery := triggerDeliveryFacts{provider: "github", eventType: "workflow_run", eventAction: "completed", payload: "CI 通过"}

	if got := composeTriggerText("wakeup", triggerWatcherFacts{note: "复查 PR #176 的 CI"}, triggerDeliveryFacts{}, false); got != "延时自唤醒：复查 PR #176 的 CI" {
		t.Fatalf("wakeup summary = %q", got)
	}
	if got := composeTriggerText("timeout", watcher, triggerDeliveryFacts{}, false); got != "等待事件超时：GitHub uvwt/cycledock PR #176 CI 完成；等待事项：等 PR #176 CI" {
		t.Fatalf("timeout summary = %q", got)
	}
	if got := composeTriggerText("webhook", watcher, delivery, true); got != "GitHub 事件：workflow_run/completed；CI 通过；等待事项：等 PR #176 CI" {
		t.Fatalf("webhook summary with delivery = %q", got)
	}
	if got := composeTriggerText("webhook", watcher, triggerDeliveryFacts{}, false); got != "GitHub uvwt/cycledock PR #176 CI 完成；等待事项：等 PR #176 CI" {
		t.Fatalf("webhook summary from match key = %q", got)
	}
	for _, empty := range []struct {
		kind       string
		watcher    triggerWatcherFacts
		delivery   triggerDeliveryFacts
		hasPayload bool
	}{
		{"wakeup", triggerWatcherFacts{}, triggerDeliveryFacts{}, false},
		{"timeout", triggerWatcherFacts{}, triggerDeliveryFacts{}, false},
		{"webhook", triggerWatcherFacts{}, triggerDeliveryFacts{}, false},
		{"webhook", triggerWatcherFacts{}, triggerDeliveryFacts{provider: "github"}, true},
		{"unknown", watcher, delivery, true},
	} {
		if got := composeTriggerText(empty.kind, empty.watcher, empty.delivery, empty.hasPayload); got != "" {
			t.Fatalf("%s should stay empty without usable fields, got %q", empty.kind, got)
		}
	}
	// 摘要里的凭据仍走既有脱敏口径，不会因为换成摘要就漏出去。
	if got := safeTriggerText(composeTriggerText("wakeup", triggerWatcherFacts{note: "webhook_secret=sample"}, triggerDeliveryFacts{}, false)); got != agentdata.Redacted {
		t.Fatalf("sensitive watcher note not redacted: %q", got)
	}
}

func TestHumanizeMatchKey(t *testing.T) {
	for _, c := range []struct{ key, want string }{
		{"github:uvwt/cycledock:pr:176:ci_completed", "GitHub uvwt/cycledock PR #176 CI 完成"},
		{"github:uvwt/cycledock:sha:abc1234:ci_completed", "GitHub uvwt/cycledock 提交 abc1234 CI 完成"},
		{"github:uvwt/cycledock:branch:main:ci_completed", "GitHub uvwt/cycledock 分支 main CI 完成"},
		{"circleci:uvwt/cycledock:workflow:build:completed", "CircleCI uvwt/cycledock workflow build 已完成"},
		{"github:pull_request:opened", "github:pull_request:opened"},
		{"", ""},
	} {
		if got := humanizeMatchKey(c.key); got != c.want {
			t.Fatalf("humanize %q = %q, want %q", c.key, got, c.want)
		}
	}
}
