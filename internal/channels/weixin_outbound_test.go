package channels

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
)

func newTestWeixinBatch() *weixinOutboundBatch {
	return &weixinOutboundBatch{cursors: map[uuid.UUID]store.RemoteChannelOutboundCursor{}, held: map[uuid.UUID]bool{}}
}

func TestWeixinOutboundBatch_SingleNoticeKeepsOriginalText(t *testing.T) {
	b := newTestWeixinBatch()
	b.add(weixinNotice{
		cardID:    uuid.New(),
		cardTitle: "夜间备份校验",
		eventKey:  "status:ch:card:1",
		kind:      weixinNoticeReview,
		text:      "【待验收】夜间备份校验 已进入 Review，请及时核查确认。",
		cardURL:   "https://cycledock.example/cards/1",
	})
	if got := b.render(); got != "【待验收】夜间备份校验 已进入 Review，请及时核查确认。" {
		t.Fatalf("单条通知应保留原文，got %q", got)
	}
	if key := b.noticeKey(); key != "status:ch:card:1" {
		t.Fatalf("单条通知的账本标识应沿用原事件 key，got %q", key)
	}
	if !b.important() {
		t.Fatal("待验收属于高价值通知")
	}
	if label := b.label(); label != "【待验收】夜间备份校验 已进入 Review，请及时核查确认。" {
		t.Fatalf("单条未送达简述应取正文首行，got %q", label)
	}
}

func TestWeixinOutboundBatch_MultipleNoticesMergeIntoOneSummary(t *testing.T) {
	b := newTestWeixinBatch()
	b.add(weixinNotice{cardID: uuid.New(), cardTitle: "夜间备份校验", eventKey: "ev-1", kind: weixinNoticeReview, text: "【待验收】夜间备份校验 已进入 Review，请及时核查确认。"})
	b.add(weixinNotice{cardID: uuid.New(), cardTitle: "主聊天", eventKey: "ev-2", kind: weixinNoticeMainChat, text: "第一条主聊天消息"})
	b.add(weixinNotice{cardID: uuid.New(), cardTitle: "主聊天", eventKey: "ev-3", kind: weixinNoticeMainChat, text: "第二条主聊天消息"})

	text := b.render()
	if !strings.Contains(text, "【CycleDock 通知汇总】3 条通知已合并发送") {
		t.Fatalf("多条通知应合并成一条摘要，got %q", text)
	}
	if !strings.Contains(text, "· 待验收 1 条：夜间备份校验") {
		t.Fatalf("摘要应列出高价值通知的卡片标题，got %q", text)
	}
	if !strings.Contains(text, "· 主聊天消息 2 条") {
		t.Fatalf("摘要应按来源计数，got %q", text)
	}
	if strings.Contains(text, "第一条主聊天消息") || strings.Contains(text, "【待验收】") {
		t.Fatalf("合并摘要不应逐条回灌原文，got %q", text)
	}
	if got := utf8.RuneCountInString(text); got > weixinBacklogSummaryMaxRunes {
		t.Fatalf("摘要长度 %d 超过单条消息上限 %d", got, weixinBacklogSummaryMaxRunes)
	}
	if label := b.label(); label != "3 条通知合并（待验收 1、主聊天消息 2）" {
		t.Fatalf("多条未送达简述应按类型计数，got %q", label)
	}
}

func TestWeixinOutboundBatch_SummaryStaysWithinSingleMessageLimit(t *testing.T) {
	b := newTestWeixinBatch()
	longTitle := strings.Repeat("超长标题", 30)
	kinds := []weixinNoticeKind{weixinNoticeApproval, weixinNoticeFailure, weixinNoticeReview, weixinNoticeSchedule, weixinNoticeCheckin, weixinNoticeMainChat}
	for i := 0; i < 30; i++ {
		kind := kinds[i%len(kinds)]
		b.add(weixinNotice{
			cardID:    uuid.New(),
			cardTitle: longTitle,
			eventKey:  "ev-many-" + strings.Repeat("x", i+1),
			kind:      kind,
			text:      strings.Repeat("很长的通知正文", 40),
		})
	}
	text := b.render()
	if !strings.HasPrefix(text, "【CycleDock 通知汇总】30 条通知已合并发送") {
		t.Fatalf("摘要开头应说明合并条数，got %q", text)
	}
	if got := utf8.RuneCountInString(text); got > weixinBacklogSummaryMaxRunes {
		t.Fatalf("30 条积压合并后长度 %d 仍超过 %d，会被拆成多条刷屏", got, weixinBacklogSummaryMaxRunes)
	}
	if label := b.label(); utf8.RuneCountInString(label) > weixinNoticeLabelMaxRunes {
		t.Fatalf("未送达简述超长：%d", utf8.RuneCountInString(label))
	}
}

func TestWeixinOutboundBatch_NoticeKeyStableAcrossOrdering(t *testing.T) {
	first := newTestWeixinBatch()
	first.add(weixinNotice{eventKey: "ev-b", kind: weixinNoticeMainChat, text: "b"})
	first.add(weixinNotice{eventKey: "ev-a", kind: weixinNoticeReview, text: "a"})
	second := newTestWeixinBatch()
	second.add(weixinNotice{eventKey: "ev-a", kind: weixinNoticeReview, text: "a"})
	second.add(weixinNotice{eventKey: "ev-b", kind: weixinNoticeMainChat, text: "b"})

	if first.noticeKey() != second.noticeKey() {
		t.Fatalf("同一批通知的账本标识不应随扫描顺序变化：%q vs %q", first.noticeKey(), second.noticeKey())
	}
	if !strings.HasPrefix(first.noticeKey(), "batch:") {
		t.Fatalf("多条通知应使用批次标识便于重试去重，got %q", first.noticeKey())
	}
	single := newTestWeixinBatch()
	single.add(weixinNotice{eventKey: "ev-a", kind: weixinNoticeMainChat, text: "a"})
	if first.noticeKey() == single.noticeKey() {
		t.Fatal("两条通知的批次与单条通知不应共用账本标识")
	}
}

func TestWeixinOutboundBatch_SkipsEmptyText(t *testing.T) {
	b := newTestWeixinBatch()
	b.add(weixinNotice{eventKey: "ev-empty", kind: weixinNoticeMainChat, text: "   "})
	if len(b.notices) != 0 {
		t.Fatalf("空文本通知不应进入批次：%+v", b.notices)
	}
}

func testWeixinDispatcherForBacklog() (*Dispatcher, store.RemoteChannel) {
	d := NewDispatcher(nil, nil, nil, "")
	ch := store.RemoteChannel{ID: uuid.New(), WorkspaceID: uuid.New(), Platform: domain.ChannelPlatformWeixin}
	return d, ch
}

func TestWeixinBacklogBlocked_QuotaCoolingWindow(t *testing.T) {
	now := time.Now().UTC()
	d, ch := testWeixinDispatcherForBacklog()
	d.SetNowFunc(func() time.Time { return now })

	if d.weixinBacklogBlocked(t.Context(), ch) {
		t.Fatal("额度未冷却且没有对话回复时应允许发送积压")
	}
	d.setWeixinQuotaWait(ch.ID, now.Add(defaultWeixinQuotaRecheckInterval))
	if !d.weixinBacklogBlocked(t.Context(), ch) {
		t.Fatal("额度冷却期内应暂缓积压主动通知")
	}
	now = now.Add(defaultWeixinQuotaRecheckInterval + time.Second)
	if d.weixinBacklogBlocked(t.Context(), ch) {
		t.Fatal("额度冷却结束后应恢复发送积压")
	}
}

func TestWeixinBacklogFailures_ResetOnSuccess(t *testing.T) {
	d, ch := testWeixinDispatcherForBacklog()
	d.SetMaxEventRetries(2)
	attempts, exhausted := d.noteWeixinBacklogFailure(ch.ID)
	if attempts != 1 || exhausted {
		t.Fatalf("首次平台拒绝不应直接死信：attempts=%d exhausted=%v", attempts, exhausted)
	}
	attempts, exhausted = d.noteWeixinBacklogFailure(ch.ID)
	if attempts != 2 || !exhausted {
		t.Fatalf("连续失败达到阈值应判定最终未送达：attempts=%d exhausted=%v", attempts, exhausted)
	}
	d.resetWeixinBacklogFailures(ch.ID)
	attempts, exhausted = d.noteWeixinBacklogFailure(ch.ID)
	if attempts != 1 || exhausted {
		t.Fatalf("成功后失败计数应重新开始：attempts=%d exhausted=%v", attempts, exhausted)
	}
}
