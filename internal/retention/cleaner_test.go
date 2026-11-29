package retention

import (
	"testing"
	"time"
)

func TestConfigNormalized(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		got := (Config{}).Normalized()
		if got.RetentionDays != DefaultRetentionDays {
			t.Fatalf("RetentionDays = %d, want %d", got.RetentionDays, DefaultRetentionDays)
		}
		if got.ClosedRetentionDays != DefaultClosedRetentionDays {
			t.Fatalf("ClosedRetentionDays = %d, want %d", got.ClosedRetentionDays, DefaultClosedRetentionDays)
		}
		if got.ImageArtifactRetentionDays != DefaultImageArtifactRetentionDays {
			t.Fatalf("ImageArtifactRetentionDays = %d, want %d", got.ImageArtifactRetentionDays, DefaultImageArtifactRetentionDays)
		}
		if got.Interval != DefaultInterval || got.BatchSize != DefaultBatchSize || got.MaxBatches != DefaultMaxBatchesPerRun {
			t.Fatalf("unexpected defaults: %+v", got)
		}
	})

	t.Run("retention_days_longer_than_closed_default", func(t *testing.T) {
		got := (Config{RetentionDays: 14}).Normalized()
		if got.RetentionDays != 14 || got.ClosedRetentionDays != 3 || got.ImageArtifactRetentionDays != 14 {
			t.Fatalf("unexpected normalized config: %+v", got)
		}
	})

	t.Run("retention_days_shorter_than_closed_default_caps_closed_days", func(t *testing.T) {
		got := (Config{RetentionDays: 2}).Normalized()
		if got.RetentionDays != 2 || got.ClosedRetentionDays != 2 || got.ImageArtifactRetentionDays != 2 {
			t.Fatalf("unexpected normalized config: %+v", got)
		}
	})

	t.Run("explicit_overrides_and_negative_startup_delay", func(t *testing.T) {
		got := (Config{
			RetentionDays:              10,
			ClosedRetentionDays:        5,
			ImageArtifactRetentionDays: 4,
			StartupDelay:               -time.Second,
		}).Normalized()
		if got.RetentionDays != 10 || got.ClosedRetentionDays != 5 || got.ImageArtifactRetentionDays != 4 {
			t.Fatalf("unexpected explicit config: %+v", got)
		}
		if got.StartupDelay != 0 {
			t.Fatalf("StartupDelay = %v, want 0", got.StartupDelay)
		}
	})
}
