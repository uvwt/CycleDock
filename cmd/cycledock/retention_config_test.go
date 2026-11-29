package main

import (
	"testing"

	"github.com/uvwt/CycleDock/internal/retention"
)

func TestLoadRetentionConfigFromEnv(t *testing.T) {
	clearRetentionEnv := func(t *testing.T) {
		t.Helper()
		for _, key := range []string{
			"CYCLEDOCK_DB_RETENTION_ENABLED",
			"CYCLEDOCK_DB_RETENTION_DRY_RUN",
			"CYCLEDOCK_DB_RETENTION_DAYS",
			"CYCLEDOCK_DB_RETENTION_CLOSED_DAYS",
			"CYCLEDOCK_DB_RETENTION_IMAGE_ARTIFACT_DAYS",
			"CYCLEDOCK_DB_RETENTION_INTERVAL",
			"CYCLEDOCK_DB_RETENTION_BATCH_SIZE",
			"CYCLEDOCK_DB_RETENTION_MAX_BATCHES",
		} {
			t.Setenv(key, "")
		}
	}

	t.Run("defaults", func(t *testing.T) {
		clearRetentionEnv(t)
		cfg, err := loadRetentionConfigFromEnv()
		if err != nil {
			t.Fatalf("loadRetentionConfigFromEnv failed: %v", err)
		}
		if !cfg.Enabled || cfg.DryRun {
			t.Fatalf("unexpected flags: %+v", cfg)
		}
		if cfg.RetentionDays != retention.DefaultRetentionDays ||
			cfg.ClosedRetentionDays != retention.DefaultClosedRetentionDays ||
			cfg.ImageArtifactRetentionDays != retention.DefaultImageArtifactRetentionDays {
			t.Fatalf("unexpected retention days: %+v", cfg)
		}
	})

	t.Run("only_retention_days_configured", func(t *testing.T) {
		clearRetentionEnv(t)
		t.Setenv("CYCLEDOCK_DB_RETENTION_DAYS", "14")
		cfg, err := loadRetentionConfigFromEnv()
		if err != nil {
			t.Fatalf("loadRetentionConfigFromEnv failed: %v", err)
		}
		if cfg.RetentionDays != 14 || cfg.ClosedRetentionDays != 3 || cfg.ImageArtifactRetentionDays != 14 {
			t.Fatalf("unexpected derived days: %+v", cfg)
		}
	})

	t.Run("short_retention_days_caps_default_closed_days", func(t *testing.T) {
		clearRetentionEnv(t)
		t.Setenv("CYCLEDOCK_DB_RETENTION_DAYS", "2")
		cfg, err := loadRetentionConfigFromEnv()
		if err != nil {
			t.Fatalf("loadRetentionConfigFromEnv failed: %v", err)
		}
		if cfg.RetentionDays != 2 || cfg.ClosedRetentionDays != 2 || cfg.ImageArtifactRetentionDays != 2 {
			t.Fatalf("unexpected short derived days: %+v", cfg)
		}
	})

	t.Run("explicit_closed_and_image_days", func(t *testing.T) {
		clearRetentionEnv(t)
		t.Setenv("CYCLEDOCK_DB_RETENTION_DAYS", "10")
		t.Setenv("CYCLEDOCK_DB_RETENTION_CLOSED_DAYS", "2")
		t.Setenv("CYCLEDOCK_DB_RETENTION_IMAGE_ARTIFACT_DAYS", "5")
		cfg, err := loadRetentionConfigFromEnv()
		if err != nil {
			t.Fatalf("loadRetentionConfigFromEnv failed: %v", err)
		}
		if cfg.RetentionDays != 10 || cfg.ClosedRetentionDays != 2 || cfg.ImageArtifactRetentionDays != 5 {
			t.Fatalf("unexpected explicit days: %+v", cfg)
		}
	})

	for _, envKey := range []string{
		"CYCLEDOCK_DB_RETENTION_CLOSED_DAYS",
		"CYCLEDOCK_DB_RETENTION_IMAGE_ARTIFACT_DAYS",
	} {
		for _, badVal := range []string{"0", "-3", "abc"} {
			t.Run(envKey+"="+badVal, func(t *testing.T) {
				clearRetentionEnv(t)
				t.Setenv(envKey, badVal)
				if _, err := loadRetentionConfigFromEnv(); err == nil {
					t.Fatalf("expected error for %s=%q", envKey, badVal)
				}
			})
		}
	}
}
