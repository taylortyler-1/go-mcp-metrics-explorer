package config

import (
	"flag"
	"slices"
	"strings"
	"testing"
	"time"
)

func mapGetenv(env map[string]string) func(string) string {
	return func(key string) string {
		return env[key]
	}
}

func TestDefaultsAndValidation(t *testing.T) {
	t.Parallel()

	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	cfg := BindFlags(fs, mapGetenv(nil))
	if err := fs.Parse(nil); err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}

	if cfg.Env != "development" {
		t.Errorf("Env = %q, want development", cfg.Env)
	}
	if cfg.HTTPAddr != ":8080" {
		t.Errorf("HTTPAddr = %q, want :8080", cfg.HTTPAddr)
	}
	if cfg.ShutdownTimeout != 10*time.Second {
		t.Errorf("ShutdownTimeout = %s, want 10s", cfg.ShutdownTimeout)
	}
	if cfg.AuthMode != "oauth" {
		t.Errorf("AuthMode = %q, want oauth", cfg.AuthMode)
	}
	if !cfg.AutoMigrate || !cfg.AutoSeed {
		t.Errorf("AutoMigrate=%v, AutoSeed=%v, want true/true", cfg.AutoMigrate, cfg.AutoSeed)
	}
}

func TestEnvAndFlagOverridePrecedence(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		"METRICS_HTTP_ADDR":        ":9090",
		"METRICS_LOG_FORMAT":       "json",
		"METRICS_AUTH_MODE":        "dev",
		"METRICS_DEV_USER":         "bob",
		"METRICS_DEV_ROLES":        "analyst, finance",
		"METRICS_AUTO_SEED":        "false",
		"METRICS_SHUTDOWN_TIMEOUT": "25s",
	}

	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	cfg := BindFlags(fs, mapGetenv(env))
	if err := fs.Parse([]string{"--http-addr=:7070", "--dev-user=charlie"}); err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}

	if cfg.HTTPAddr != ":7070" {
		t.Errorf("HTTPAddr = %q, want :7070 (flag override)", cfg.HTTPAddr)
	}
	if cfg.DevUser != "charlie" {
		t.Errorf("DevUser = %q, want charlie (flag override)", cfg.DevUser)
	}
	if cfg.LogFormat != "json" {
		t.Errorf("LogFormat = %q, want json (from env)", cfg.LogFormat)
	}
	if cfg.AutoSeed {
		t.Error("AutoSeed = true, want false (from env)")
	}
	if cfg.ShutdownTimeout != 25*time.Second {
		t.Errorf("ShutdownTimeout = %s, want 25s (from env)", cfg.ShutdownTimeout)
	}
	if !slices.Equal(cfg.ParsedDevRoles(), []string{"analyst", "finance"}) {
		t.Errorf("ParsedDevRoles = %v, want [analyst finance]", cfg.ParsedDevRoles())
	}
}

func TestValidationErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		env     map[string]string
		args    []string
		wantSub string
	}{
		{
			name:    "production forbids dev auth",
			env:     map[string]string{"METRICS_ENV": "production", "METRICS_AUTH_MODE": "dev"},
			wantSub: "auth-mode=dev is forbidden",
		},
		{
			name:    "invalid auth mode",
			env:     map[string]string{"METRICS_AUTH_MODE": "basic"},
			wantSub: "invalid auth-mode",
		},
		{
			name:    "invalid oauth jwks url",
			env:     map[string]string{"METRICS_AUTH_MODE": "oauth", "METRICS_OAUTH_JWKS_URL": "not-a-url"},
			wantSub: "invalid oauth-jwks-url",
		},
		{
			name:    "missing resource url in oauth mode",
			args:    []string{"--resource-url="},
			wantSub: "resource-url is required",
		},
		{
			name:    "invalid bool env",
			env:     map[string]string{"METRICS_AUTO_MIGRATE": "maybe"},
			wantSub: "invalid boolean for METRICS_AUTO_MIGRATE",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fs := flag.NewFlagSet("serve", flag.ContinueOnError)
			cfg := BindFlags(fs, mapGetenv(tc.env))
			if err := fs.Parse(tc.args); err != nil {
				t.Fatalf("Parse failed: %v", err)
			}
			err := cfg.Validate()
			if err == nil {
				t.Fatalf("Validate succeeded, want error containing %q", tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("Validate error = %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}
}
