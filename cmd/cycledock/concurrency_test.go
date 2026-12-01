package main

import (
	"testing"

	"github.com/uvwt/CycleDock/internal/agent"
)

func TestConcurrencyEnvironmentRequiresPositiveInteger(t *testing.T) {
	specs := []struct {
		envKey      string
		defaultVal  int
		expectedDef int
	}{
		{
			envKey:      "CYCLEDOCK_AGENT_MAX_CONCURRENT",
			defaultVal:  agent.DefaultMaxConcurrent,
			expectedDef: 32,
		},
		{
			envKey:      "CYCLEDOCK_AGENT_MAX_CONCURRENT_PER_WORKSPACE",
			defaultVal:  agent.DefaultMaxConcurrentPerWorkspace,
			expectedDef: 10,
		},
	}

	for _, spec := range specs {
		t.Run(spec.envKey, func(t *testing.T) {
			if spec.defaultVal != spec.expectedDef {
				t.Fatalf("unexpected default constant for %s: got %d, want %d", spec.envKey, spec.defaultVal, spec.expectedDef)
			}
			for _, value := range []string{"", " 12 ", "0", "-1", "many", "1.5", "9999999999999999999999999"} {
				t.Run(value, func(t *testing.T) {
					t.Setenv(spec.envKey, value)
					got, err := envPositiveInt(spec.envKey, spec.defaultVal)
					switch value {
					case "":
						if err != nil || got != spec.expectedDef {
							t.Fatalf("default=%d err=%v, want %d", got, err, spec.expectedDef)
						}
					case " 12 ":
						if err != nil || got != 12 {
							t.Fatalf("configured=%d err=%v, want 12", got, err)
						}
					default:
						if err == nil {
							t.Fatalf("invalid concurrency %q accepted", value)
						}
					}
				})
			}
		})
	}
}

func TestBuiltInAgentEnabledEnvironment(t *testing.T) {
	cases := []struct {
		raw     string
		want    bool
		wantErr bool
	}{
		{raw: "", want: true},
		{raw: "true", want: true},
		{raw: "1", want: true},
		{raw: " false ", want: false},
		{raw: "0", want: false},
		{raw: "maybe", wantErr: true},
	}
	for _, tc := range cases {
		t.Run("raw="+tc.raw, func(t *testing.T) {
			t.Setenv("CYCLEDOCK_BUILTIN_AGENT_ENABLED", tc.raw)
			got, err := loadBuiltInAgentEnabledFromEnv()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got %v", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("got=%v want=%v for %q", got, tc.want, tc.raw)
			}
		})
	}
}
