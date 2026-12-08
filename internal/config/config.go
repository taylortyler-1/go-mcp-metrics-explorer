package config

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds Twelve-Factor runtime settings loaded from METRICS_* env vars and CLI flags.
type Config struct {
	Env             string
	HTTPAddr        string
	ShutdownTimeout time.Duration
	LogLevel        string
	LogFormat       string

	DBDSN       string
	AutoMigrate bool
	AutoSeed    bool

	AuthMode       string
	DevUser        string
	DevRoles       string
	ResourceURL    string
	PublicBaseURL  string
	OAuthIssuerURL string
	OAuthJWKSURL   string
	RequiredScope  string

	UIFile string

	parseErrs []error
}

// BindFlags registers Twelve-Factor flags on fs, defaulting each flag from METRICS_* env vars.
func BindFlags(fs *flag.FlagSet, getenv func(string) string) *Config {
	if getenv == nil {
		getenv = os.Getenv
	}

	cfg := &Config{}

	envStr := func(key, fallback string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return fallback
	}
	envBool := func(key string, fallback bool) bool {
		v := strings.TrimSpace(getenv(key))
		if v == "" {
			return fallback
		}
		parsed, err := strconv.ParseBool(v)
		if err != nil {
			cfg.parseErrs = append(cfg.parseErrs, fmt.Errorf("invalid boolean for %s (%q): %w", key, v, err))
			return fallback
		}
		return parsed
	}
	envDuration := func(key string, fallback time.Duration) time.Duration {
		v := strings.TrimSpace(getenv(key))
		if v == "" {
			return fallback
		}
		parsed, err := time.ParseDuration(v)
		if err != nil {
			cfg.parseErrs = append(cfg.parseErrs, fmt.Errorf("invalid duration for %s (%q): %w", key, v, err))
			return fallback
		}
		return parsed
	}

	fs.StringVar(&cfg.Env, "env", envStr("METRICS_ENV", "development"), "Runtime environment (development|production)")
	fs.StringVar(&cfg.HTTPAddr, "http-addr", envStr("METRICS_HTTP_ADDR", ":8080"), "HTTP listen address")
	fs.DurationVar(&cfg.ShutdownTimeout, "shutdown-timeout", envDuration("METRICS_SHUTDOWN_TIMEOUT", 10*time.Second), "Graceful HTTP shutdown timeout")
	fs.StringVar(&cfg.LogLevel, "log-level", envStr("METRICS_LOG_LEVEL", "info"), "Log level (debug|info|warn|error)")
	fs.StringVar(&cfg.LogFormat, "log-format", envStr("METRICS_LOG_FORMAT", "text"), "Log format (text|json)")

	fs.StringVar(&cfg.DBDSN, "db-dsn", envStr("METRICS_DB_DSN", "file:metrics.db"), "SQLite DSN")
	fs.BoolVar(&cfg.AutoMigrate, "auto-migrate", envBool("METRICS_AUTO_MIGRATE", true), "Run database migrations on startup")
	fs.BoolVar(&cfg.AutoSeed, "auto-seed", envBool("METRICS_AUTO_SEED", true), "Seed deterministic usage data on startup")

	fs.StringVar(&cfg.AuthMode, "auth-mode", envStr("METRICS_AUTH_MODE", "oauth"), "Authentication mode (oauth|dev)")
	fs.StringVar(&cfg.DevUser, "dev-user", envStr("METRICS_DEV_USER", "alice"), "Default user persona in dev auth mode")
	fs.StringVar(&cfg.DevRoles, "dev-roles", envStr("METRICS_DEV_ROLES", ""), "Comma-separated role overrides in dev auth mode")
	fs.StringVar(&cfg.ResourceURL, "resource-url", envStr("METRICS_RESOURCE_URL", "http://localhost:8080/mcp"), "RFC 8707/9728 protected resource identifier")
	fs.StringVar(&cfg.PublicBaseURL, "public-base-url", envStr("METRICS_PUBLIC_BASE_URL", "http://localhost:8080"), "Public base URL for RFC 9728 metadata link")
	fs.StringVar(&cfg.OAuthIssuerURL, "oauth-issuer-url", envStr("METRICS_OAUTH_ISSUER_URL", "http://localhost:8081/realms/mcp"), "Expected OAuth 2.1 JWT issuer URL")
	fs.StringVar(&cfg.OAuthJWKSURL, "oauth-jwks-url", envStr("METRICS_OAUTH_JWKS_URL", "http://localhost:8081/realms/mcp/protocol/openid-connect/certs"), "OAuth 2.1 JWKS endpoint URL")
	fs.StringVar(&cfg.RequiredScope, "oauth-required-scope", envStr("METRICS_OAUTH_REQUIRED_SCOPE", "mcp:tools"), "Required OAuth scope for /mcp")

	fs.StringVar(&cfg.UIFile, "ui-file", envStr("METRICS_UI_FILE", ""), "Optional path override for UI HTML file")

	return cfg
}

// Validate normalizes string fields and checks Twelve-Factor and security constraints.
func (c *Config) Validate() error {
	if len(c.parseErrs) > 0 {
		return errors.Join(c.parseErrs...)
	}

	c.Env = strings.ToLower(strings.TrimSpace(c.Env))
	c.LogLevel = strings.ToLower(strings.TrimSpace(c.LogLevel))
	c.LogFormat = strings.ToLower(strings.TrimSpace(c.LogFormat))
	c.AuthMode = strings.ToLower(strings.TrimSpace(c.AuthMode))

	if c.Env != "development" && c.Env != "production" {
		return fmt.Errorf("invalid env %q: must be development or production", c.Env)
	}
	if c.Env == "production" && c.AuthMode == "dev" {
		return errors.New("auth-mode=dev is forbidden when METRICS_ENV=production")
	}
	if c.AuthMode != "oauth" && c.AuthMode != "dev" {
		return fmt.Errorf("invalid auth-mode %q: must be oauth or dev", c.AuthMode)
	}

	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("invalid log-level %q: must be debug, info, warn, or error", c.LogLevel)
	}
	if c.LogFormat != "text" && c.LogFormat != "json" {
		return fmt.Errorf("invalid log-format %q: must be text or json", c.LogFormat)
	}
	if c.ShutdownTimeout <= 0 {
		return fmt.Errorf("shutdown-timeout must be positive (got %s)", c.ShutdownTimeout)
	}

	if c.AuthMode == "oauth" {
		if err := validateHTTPURL("resource-url", c.ResourceURL); err != nil {
			return err
		}
		if err := validateHTTPURL("oauth-issuer-url", c.OAuthIssuerURL); err != nil {
			return err
		}
		if err := validateHTTPURL("oauth-jwks-url", c.OAuthJWKSURL); err != nil {
			return err
		}
		if err := validateHTTPURL("public-base-url", c.PublicBaseURL); err != nil {
			return err
		}
	}

	return nil
}

// ParsedDevRoles splits DevRoles by comma, trimming whitespace and dropping empty entries.
func (c *Config) ParsedDevRoles() []string {
	if strings.TrimSpace(c.DevRoles) == "" {
		return nil
	}
	parts := strings.Split(c.DevRoles, ",")
	roles := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			roles = append(roles, trimmed)
		}
	}
	return roles
}

func validateHTTPURL(field, raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("%s is required when auth-mode=oauth", field)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid %s %q: %w", field, trimmed, err)
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("invalid %s %q: must be an http or https URL with host", field, trimmed)
	}
	return nil
}
