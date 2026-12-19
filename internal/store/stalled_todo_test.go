package store

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestLastNonEmptyLineAsksQuestion(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    bool
	}{
		{name: "summary ends with period", content: "已经排查完日志，下一步继续修配置。", want: false},
		{name: "full-width question mark", content: "日志我已经清理完了。\n要我重启一下服务吗？", want: true},
		{name: "ascii question mark", content: "Should I restart the service now?", want: true},
		{name: "trailing markdown emphasis", content: "需要我继续处理吗？**", want: true},
		{name: "question only inside text", content: "你问的是为什么会超时？原因我已经写在上面了。", want: false},
		{name: "closing quote after question mark", content: "「还要继续吗？」", want: true},
		{name: "blank trailing lines ignored", content: "都做完了，等你回来。\n\n", want: false},
		{name: "empty content", content: " ", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := lastNonEmptyLineAsksQuestion(tc.content); got != tc.want {
				t.Fatalf("lastNonEmptyLineAsksQuestion(%q) = %v, want %v", tc.content, got, tc.want)
			}
		})
	}
}

func TestStalledReplyAwaitsUserReplyPrefersStructuredPayload(t *testing.T) {
	choice := []byte(`{"type":"choice","content":"","end_turn":true,"widget":{"question":"选哪个方案","options":[{"value":"a","label":"方案 A"},{"value":"b","label":"方案 B"}]}}`)
	if !stalledReplyAwaitsUserReply(choice, "选哪个方案") {
		t.Fatal("structured choice reply must be treated as waiting for the user")
	}

	textPayload := []byte(`{"type":"text","content":"排查完成后我会继续修。","end_turn":true}`)
	if stalledReplyAwaitsUserReply(textPayload, "要我重启吗？") {
		t.Fatal("payload content must win over the stored content column")
	}

	if !stalledReplyAwaitsUserReply(nil, "要我重启吗？") {
		t.Fatal("missing payload must fall back to the content column")
	}
}

func TestBuildStalledTodoCallbackContent(t *testing.T) {
	cardID := uuid.New()
	attemptID := uuid.New()
	turnID := uuid.New()
	at := time.Date(2026, 12, 18, 11, 29, 0, 0, time.UTC)
	content := buildStalledTodoCallbackContent(stalledTodoCandidate{
		CardID: cardID, Title: "流式气泡修复", TurnNumber: 3, TurnID: turnID,
		AttemptID: attemptID, AttemptNumber: 1, LastMessageAt: at,
		LastMessage: strings.Repeat("进度", 150) + "下一步继续。",
	})
	for _, want := range []string{
		cardID.String(), "流式气泡修复", "子任务停住提示", "kind=todo", "outcome=stalled",
		"turn_number=3", turnID.String(), attemptID.String(), "attempt_number=1",
		"last_message_at=2026-12-18T11:29:00Z", "last_message_excerpt=进度", "…",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("callback content missing %q: %s", want, content)
		}
	}
	for _, forbidden := range []string{"outcome=failed", "outcome=expired"} {
		if strings.Contains(content, forbidden) {
			t.Fatalf("stalled callback must not look like a failure callback: %s", content)
		}
	}

	empty := buildStalledTodoCallbackContent(stalledTodoCandidate{
		CardID: cardID, Title: "", TurnNumber: 1, TurnID: turnID, AttemptID: attemptID,
		AttemptNumber: 1, LastMessageAt: at,
	})
	if !strings.Contains(empty, "未命名卡片 "+cardID.String()) || !strings.Contains(empty, "没有正文") {
		t.Fatalf("empty title/message fallback missing: %s", empty)
	}
}

func TestNormalizeStalledTodoConfigDefaults(t *testing.T) {
	cfg := normalizeStalledTodoConfig(StalledTodoNotifyConfig{})
	if cfg.QuietPeriod != DefaultStalledTodoQuietPeriod || cfg.NotifyMaxAge != DefaultStalledTodoNotifyMaxAge {
		t.Fatalf("defaults not applied: %+v", cfg)
	}
	custom := normalizeStalledTodoConfig(StalledTodoNotifyConfig{QuietPeriod: time.Minute, NotifyMaxAge: time.Hour})
	if custom.QuietPeriod != time.Minute || custom.NotifyMaxAge != time.Hour {
		t.Fatalf("explicit values overwritten: %+v", custom)
	}
}
