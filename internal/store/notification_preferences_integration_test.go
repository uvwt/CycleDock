package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
)

func TestNotificationPreferencesDefaultsAndCardOverrides(t *testing.T) {
	s := requireIntegration(t)
	ctx := context.Background()
	f := newFixture(t, s, domain.CardKindTodo)

	// 1. Workspace 未保存过偏好时默认关闭，不影响任何卡片行。
	prefs, err := s.GetNotificationPreferences(ctx, f.WorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	if prefs.TodoCompletionNotificationsEnabled {
		t.Fatalf("default workspace todo completion notifications = true, want false")
	}

	// 2. 新建（旧）卡片默认 mode=default，跟随 Workspace 默认（关闭），不影响原静音值。
	card, err := s.GetCard(ctx, f.WorkspaceID, f.CardID)
	if err != nil {
		t.Fatal(err)
	}
	if card.TodoNotificationMode != TodoNotificationModeDefault {
		t.Fatalf("new card todo_notification_mode = %q, want default", card.TodoNotificationMode)
	}
	if card.NotificationsMuted {
		t.Fatalf("new card notifications_muted = true, want false")
	}
	if EffectiveTodoCompletionNotificationsEnabled(card.TodoNotificationMode, prefs.TodoCompletionNotificationsEnabled) {
		t.Fatalf("default card should inherit disabled workspace default")
	}

	// 3. 打开 Workspace 默认后，默认模式卡片生效；显式 off 卡片不受影响。
	if _, err := s.SetTodoCompletionNotificationsEnabled(ctx, f.WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	prefs, err = s.GetNotificationPreferences(ctx, f.WorkspaceID)
	if err != nil || !prefs.TodoCompletionNotificationsEnabled {
		t.Fatalf("workspace preference not persisted: %+v err=%v", prefs, err)
	}
	off := TodoNotificationModeOff
	card, err = s.SetCardNotificationPreferences(ctx, f.WorkspaceID, f.CardID, nil, &off)
	if err != nil {
		t.Fatal(err)
	}
	if card.TodoNotificationMode != TodoNotificationModeOff {
		t.Fatalf("todo_notification_mode = %q, want off", card.TodoNotificationMode)
	}
	if EffectiveTodoCompletionNotificationsEnabled(card.TodoNotificationMode, prefs.TodoCompletionNotificationsEnabled) {
		t.Fatalf("explicit off card must override enabled workspace default")
	}

	// 4. 只切换静音时必须保留现有通知模式；只切换模式时必须保留现有静音值。
	muted := true
	card, err = s.SetCardNotificationPreferences(ctx, f.WorkspaceID, f.CardID, &muted, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !card.NotificationsMuted || card.TodoNotificationMode != TodoNotificationModeOff {
		t.Fatalf("mute-only update lost todo mode: %+v", card)
	}
	on := TodoNotificationModeOn
	card, err = s.SetCardNotificationPreferences(ctx, f.WorkspaceID, f.CardID, nil, &on)
	if err != nil {
		t.Fatal(err)
	}
	if !card.NotificationsMuted || card.TodoNotificationMode != TodoNotificationModeOn {
		t.Fatalf("mode-only update lost muted flag: %+v", card)
	}
	if !EffectiveTodoCompletionNotificationsEnabled(card.TodoNotificationMode, false) {
		t.Fatalf("explicit on card must enable completion notifications even when workspace default is off")
	}

	// 5. 非法模式被拒绝，跨 Workspace 更新返回 ErrNotFound。
	invalid := "sometimes"
	if _, err := s.SetCardNotificationPreferences(ctx, f.WorkspaceID, f.CardID, nil, &invalid); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("invalid mode err = %v, want ErrInvalidTransition", err)
	}
	if _, err := s.SetCardNotificationPreferences(ctx, uuid.New(), f.CardID, &muted, &on); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-workspace update err = %v, want ErrNotFound", err)
	}

	// 6. 开关复核：关闭 Workspace 默认后显式 on 仍生效，显式 off 与 default 均关闭。
	if _, err := s.SetTodoCompletionNotificationsEnabled(ctx, f.WorkspaceID, false); err != nil {
		t.Fatal(err)
	}
	if !EffectiveTodoCompletionNotificationsEnabled(TodoNotificationModeOn, false) ||
		EffectiveTodoCompletionNotificationsEnabled(TodoNotificationModeOff, true) ||
		EffectiveTodoCompletionNotificationsEnabled(TodoNotificationModeDefault, false) {
		t.Fatalf("EffectiveTodoCompletionNotificationsEnabled matrix broke")
	}
	if _, err := NormalizeTodoNotificationMode("ON"); err != nil {
		t.Fatalf("normalize uppercase mode: %v", err)
	}
	if _, err := NormalizeTodoNotificationMode(""); err == nil {
		t.Fatalf("empty todo notification mode must be rejected")
	}
}

func TestCardNotificationDeliveryLedgerExternalFirstAndFallback(t *testing.T) {
	s := requireIntegration(t)
	ctx := context.Background()
	f := newFixture(t, s, domain.CardKindTodo)
	triggerKey := "todo-review:" + f.CardID.String() + ":7"
	channelA := uuid.New()
	channelB := uuid.New()
	now := time.Now().UTC().Truncate(time.Millisecond)
	lease := 2 * time.Minute

	// Ensure 幂等：重复初始化不覆盖已有状态。
	d1, err := s.EnsureCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, triggerKey)
	if err != nil {
		t.Fatal(err)
	}
	if d1.ExternalStatus != DeliveryExternalPending || d1.WebPushStatus != DeliveryWebPushPending {
		t.Fatalf("fresh ledger state = %+v", d1)
	}

	// 外部通道 A 抢占成功；同通道重试可续租并累加 attempts；其他通道被挡。
	ok, reason, d2, err := s.ClaimExternalCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, triggerKey, channelA, now, lease)
	if err != nil || !ok {
		t.Fatalf("channel A claim: ok=%v reason=%q err=%v", ok, reason, err)
	}
	if d2.ExternalAttempts != 1 || d2.ExternalChannelID.UUID != channelA {
		t.Fatalf("after claim: %+v", d2)
	}
	ok, reason, d3, err := s.ClaimExternalCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, triggerKey, channelA, now.Add(10*time.Second), lease)
	if err != nil || !ok || d3.ExternalAttempts != 2 {
		t.Fatalf("same channel retry: ok=%v reason=%q attempts=%d err=%v", ok, reason, d3.ExternalAttempts, err)
	}
	if ok, reason, _, err := s.ClaimExternalCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, triggerKey, channelB, now.Add(10*time.Second), lease); err != nil || ok || reason != "claimed_by_other" {
		t.Fatalf("other channel must be blocked while claimed: ok=%v reason=%q err=%v", ok, reason, err)
	}
	// 外部投递进行中时 WebPush 必须等待，防止两边同时发送。
	if ok, reason, _, err := s.ClaimWebPushCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, triggerKey, now.Add(10*time.Second), lease); err != nil || ok || reason != "external_claimed" {
		t.Fatalf("webpush must wait for external claim: ok=%v reason=%q err=%v", ok, reason, err)
	}

	// 外部送达后：WebPush 不再补推，其他通道也不能重复送达。
	if err := s.MarkExternalCardNotificationDelivered(ctx, f.WorkspaceID, f.CardID, triggerKey, channelA, now.Add(15*time.Second)); err != nil {
		t.Fatal(err)
	}
	after, err := s.GetCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, triggerKey)
	if err != nil || after.ExternalStatus != DeliveryExternalDelivered || !after.ExternalDeliveredAt.Valid {
		t.Fatalf("external delivered state = %+v err=%v", after, err)
	}
	if ok, reason, _, err := s.ClaimWebPushCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, triggerKey, now.Add(16*time.Second), lease); err != nil || ok || reason != "external_delivered" {
		t.Fatalf("webpush after external delivered: ok=%v reason=%q err=%v", ok, reason, err)
	}
	if ok, reason, _, err := s.ClaimExternalCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, triggerKey, channelB, now.Add(16*time.Second), lease); err != nil || ok || reason != "already_delivered" {
		t.Fatalf("second external channel after delivery: ok=%v reason=%q err=%v", ok, reason, err)
	}

	// 另一触发：外部通道被本地配额跳过 → 标记 skipped → WebPush 可兜底且只抢到一次。
	fallbackKey := "attempt-failure:" + f.CardID.String() + ":attempt-1"
	ok, _, _, err = s.ClaimExternalCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, fallbackKey, channelA, now, lease)
	if err != nil || !ok {
		t.Fatalf("claim fallback external: ok=%v err=%v", ok, err)
	}
	if err := s.MarkExternalCardNotificationFinished(ctx, f.WorkspaceID, f.CardID, fallbackKey, channelA, DeliveryExternalSkipped, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if ok, _, _, err := s.ClaimWebPushCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, fallbackKey, now.Add(2*time.Second), lease); err != nil || !ok {
		t.Fatalf("webpush fallback after skipped external: ok=%v err=%v", ok, err)
	}
	if ok, reason, _, err := s.ClaimWebPushCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, fallbackKey, now.Add(3*time.Second), lease); err != nil || ok || reason != "webpush_claimed" {
		t.Fatalf("second webpush claim must be blocked: ok=%v reason=%q err=%v", ok, reason, err)
	}
	// WebPush 全部订阅失败时释放抢占，后续轮次可重试。
	if err := s.ReleaseWebPushCardNotificationClaim(ctx, f.WorkspaceID, f.CardID, fallbackKey, now.Add(4*time.Second)); err != nil {
		t.Fatal(err)
	}
	if ok, _, _, err := s.ClaimWebPushCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, fallbackKey, now.Add(5*time.Second), lease); err != nil || !ok {
		t.Fatalf("webpush claim after release: ok=%v err=%v", ok, err)
	}
	// 至少一个订阅成功 → 标记 delivered，此时外部通道反向被抑制，避免重复。
	if err := s.MarkWebPushCardNotificationDelivered(ctx, f.WorkspaceID, f.CardID, fallbackKey, now.Add(6*time.Second)); err != nil {
		t.Fatal(err)
	}
	if ok, reason, _, err := s.ClaimExternalCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, fallbackKey, channelB, now.Add(7*time.Second), lease); err != nil || ok || reason != "webpush_delivered" {
		t.Fatalf("external after webpush delivered: ok=%v reason=%q err=%v", ok, reason, err)
	}
	// 另一设备仍落后时 WebPush 可按订阅快照补齐（账本仍允许 webpush 抢占）。
	if ok, _, _, err := s.ClaimWebPushCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, fallbackKey, now.Add(8*time.Second), lease); err != nil || !ok {
		t.Fatalf("webpush for lagging subscription: ok=%v err=%v", ok, err)
	}
}

func TestCardNotificationDeliveryLedgerLeaseAndConcurrency(t *testing.T) {
	s := requireIntegration(t)
	ctx := context.Background()
	f := newFixture(t, s, domain.CardKindTodo)
	channelA := uuid.New()
	channelB := uuid.New()
	now := time.Now().UTC().Truncate(time.Millisecond)
	lease := 2 * time.Minute

	// 1. 外部通道抢占后进程崩溃（不确认也不释放）：租约内 WebPush 等待，过期后回退。
	leaseKey := "message:" + f.CardID.String() + ":11"
	if ok, _, _, err := s.ClaimExternalCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, leaseKey, channelA, now, lease); err != nil || !ok {
		t.Fatalf("claim external: ok=%v err=%v", ok, err)
	}
	if ok, reason, _, err := s.ClaimWebPushCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, leaseKey, now.Add(time.Minute), lease); err != nil || ok || reason != "external_claimed" {
		t.Fatalf("webpush inside lease: ok=%v reason=%q err=%v", ok, reason, err)
	}
	if ok, _, _, err := s.ClaimWebPushCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, leaseKey, now.Add(3*time.Minute), lease); err != nil || !ok {
		t.Fatalf("webpush after external lease expiry: ok=%v err=%v", ok, err)
	}

	// 2. 并发抢占同一触发：两个外部通道只能有一个成功。
	raceKey := "tool-approval:" + f.CardID.String() + ":approval-1"
	start := make(chan struct{})
	results := make(chan bool, 2)
	for _, chID := range []uuid.UUID{channelA, channelB} {
		chID := chID
		go func() {
			<-start
			ok, _, _, err := s.ClaimExternalCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, raceKey, chID, now, lease)
			if err != nil {
				results <- false
				return
			}
			results <- ok
		}()
	}
	close(start)
	winners := 0
	for range 2 {
		if <-results {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("concurrent external claims winners=%d, want 1", winners)
	}

	// 3. 清理只删除超过保留期的记录，且按工作区隔离。
	other := newFixture(t, s, domain.CardKindTodo)
	if _, err := s.EnsureCardNotificationDelivery(ctx, other.WorkspaceID, other.CardID, "message:"+other.CardID.String()+":1"); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneWorkspaceCardNotificationDeliveries(ctx, f.WorkspaceID, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetCardNotificationDelivery(ctx, other.WorkspaceID, other.CardID, "message:"+other.CardID.String()+":1"); err != nil {
		t.Fatalf("prune must not touch other workspace ledger: %v", err)
	}
	if _, err := s.GetCardNotificationDelivery(ctx, f.WorkspaceID, f.CardID, leaseKey); err == nil {
		t.Fatalf("pruned ledger row still visible")
	}
}
