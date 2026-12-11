package store

import (
	"strings"
	"testing"
)

func TestDeviceUsageErrorLine(t *testing.T) {
	for _, tc := range []struct {
		name, summary, want string
	}{
		{"empty", "", ""},
		{"single line", "  connection refused  ", "connection refused"},
		{"first line only", "device offline\nstack line 1\nstack line 2", "device offline"},
		{"collapse whitespace", "run\tfailed  twice", "run failed twice"},
		{"truncated", strings.Repeat("错", deviceUsageReasonLimit+10), strings.Repeat("错", deviceUsageReasonLimit) + "…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := deviceUsageErrorLine(tc.summary); got != tc.want {
				t.Fatalf("deviceUsageErrorLine(%q) = %q, want %q", tc.summary, got, tc.want)
			}
		})
	}
}
