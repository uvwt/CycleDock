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

func TestDeviceUsagePurposeLine(t *testing.T) {
	for _, tc := range []struct {
		name, raw, want string
	}{
		{"empty", "", ""},
		{"missing keeps empty", "   ", ""},
		{"collapse whitespace", "  先\n看日志\t再 重启 ", "先 看日志 再 重启"},
		{"truncated", strings.Repeat("错", deviceUsagePurposeLimit+10), strings.Repeat("错", deviceUsagePurposeLimit-1) + "…"},
		{"too long after normalization", strings.Repeat("字", deviceUsagePurposeLimit), strings.Repeat("字", deviceUsagePurposeLimit)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := deviceUsagePurposeLine(tc.raw)
			if got != tc.want {
				t.Fatalf("deviceUsagePurposeLine(%q) = %q, want %q", tc.raw, got, tc.want)
			}
			if runes := []rune(got); len(runes) > deviceUsagePurposeLimit {
				t.Fatalf("purpose exceeds limit: %d runes", len(runes))
			}
		})
	}
}
