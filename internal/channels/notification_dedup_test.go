package channels

import (
	"testing"

	"github.com/google/uuid"
)

// TestNotificationTriggerKeyForEventMatchesPushKeys 校验外部通道事件到共享通知账本触发键的映射，
// 与 internal/httpapi/push_suppression.go 中 WebPush 生成的键保持完全一致；
// 任何一边改动格式都会让跨通道去重失效，因此逐类事件锁定。
func TestNotificationTriggerKeyForEventMatchesPushKeys(t *testing.T) {
	cardID := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	channelID := uuid.MustParse("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee")
	cases := []struct {
		name     string
		eventKey string
		want     string
	}{
		{
			name:     "main chat message",
			eventKey: "msg:" + channelID.String() + ":" + cardID.String() + ":42",
			want:     "message:" + cardID.String() + ":42",
		},
		{
			name:     "todo review status",
			eventKey: "status:" + channelID.String() + ":" + cardID.String() + ":17",
			want:     "todo-review:" + cardID.String() + ":17",
		},
		{
			name:     "attempt failure",
			eventKey: "attempt:" + channelID.String() + ":" + cardID.String() + ":attempt-abc:failed",
			want:     "attempt-failure:" + cardID.String() + ":attempt-abc",
		},
		{
			name:     "tool approval",
			eventKey: "approval:" + channelID.String() + ":" + cardID.String() + ":approval-xyz",
			want:     "tool-approval:" + cardID.String() + ":approval-xyz",
		},
		// 定时巡检、专属对话卡等不参与 Todo 完成通知跨通道账本的事件保持无触发键，原样发送。
		{name: "scheduled checkin", eventKey: "checkin:" + channelID.String() + ":" + cardID.String() + ":9", want: ""},
		{name: "scheduled message", eventKey: "sched_msg:" + channelID.String() + ":" + cardID.String() + ":9", want: ""},
		{name: "scheduled attempt", eventKey: "sched_attempt:" + channelID.String() + ":" + cardID.String() + ":attempt-1:failed", want: ""},
		{name: "malformed key", eventKey: "msg:only-two", want: ""},
		{name: "empty key", eventKey: "", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := notificationTriggerKeyForEvent(cardID, tc.eventKey); got != tc.want {
				t.Fatalf("notificationTriggerKeyForEvent(%q) = %q, want %q", tc.eventKey, got, tc.want)
			}
		})
	}
}
