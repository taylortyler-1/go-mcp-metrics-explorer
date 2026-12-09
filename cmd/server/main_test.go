package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/taylortyler-1/go-mcp-metrics-explorer/internal/config"
	"github.com/taylortyler-1/go-mcp-metrics-explorer/internal/metrics"
	"github.com/taylortyler-1/go-mcp-metrics-explorer/internal/store"
)

func emptyGetenv(string) string {
	return ""
}

func TestRunVersion(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	err := run(context.Background(), []string{"version"}, &stdout, &stderr, emptyGetenv)
	if err != nil {
		t.Fatalf("run(version) failed: %v", err)
	}
	got := stdout.String()
	if !strings.Contains(got, "metrics-server") || !strings.Contains(got, version) {
		t.Fatalf("unexpected version output: %q", got)
	}
}

func TestRunCatalog(t *testing.T) {
	t.Parallel()

	t.Run("table output for alice", func(t *testing.T) {
		t.Parallel()
		var stdout, stderr bytes.Buffer
		err := run(context.Background(), []string{"catalog", "--as-user=alice"}, &stdout, &stderr, emptyGetenv)
		if err != nil {
			t.Fatalf("run(catalog) failed: %v", err)
		}
		out := stdout.String()
		for _, want := range []string{"KEY", "NAME", "UNIT", "REQUIRED ROLE", "ACCESS", "requests", "cost_usd", "finance", "unlocked", "locked"} {
			if !strings.Contains(out, want) {
				t.Errorf("catalog table missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("json output with role override", func(t *testing.T) {
		t.Parallel()
		var stdout, stderr bytes.Buffer
		err := run(context.Background(), []string{"catalog", "--as-user=guest", "--roles=finance", "--json"}, &stdout, &stderr, emptyGetenv)
		if err != nil {
			t.Fatalf("run(catalog --json) failed: %v", err)
		}
		var view metrics.CatalogView
		if err := json.Unmarshal(stdout.Bytes(), &view); err != nil {
			t.Fatalf("unmarshal catalog JSON failed: %v\nraw=%s", err, stdout.String())
		}
		if view.User != "guest" || len(view.Roles) != 1 || view.Roles[0] != "finance" {
			t.Fatalf("unexpected view identity: %+v", view)
		}
		for _, item := range view.Metrics {
			want := item.Key != "p95_latency_ms"
			if item.Accessible != want {
				t.Errorf("metric %q accessible=%v, want %v", item.Key, item.Accessible, want)
			}
		}
	})
}

func TestRunMigrateAndSeed(t *testing.T) {
	t.Parallel()

	dbPath := filepath.Join(t.TempDir(), "cli-test.db")
	dsn := "file:" + dbPath

	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"migrate", "--db-dsn=" + dsn}, &stdout, &stderr, emptyGetenv); err != nil {
		t.Fatalf("run(migrate) failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "database migrations applied") {
		t.Errorf("unexpected migrate output: %q", stdout.String())
	}

	stdout.Reset()
	if err := run(context.Background(), []string{"seed", "--db-dsn=" + dsn, "--days=10"}, &stdout, &stderr, emptyGetenv); err != nil {
		t.Fatalf("run(seed) failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "rows_inserted=30") {
		t.Errorf("expected rows_inserted=30, got: %q", stdout.String())
	}

	// Idempotent re-seed inserts 0 rows unless --reset is set.
	stdout.Reset()
	if err := run(context.Background(), []string{"seed", "--db-dsn=" + dsn, "--days=10"}, &stdout, &stderr, emptyGetenv); err != nil {
		t.Fatalf("run(seed idempotent) failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "rows_inserted=0") {
		t.Errorf("expected rows_inserted=0, got: %q", stdout.String())
	}

	stdout.Reset()
	if err := run(context.Background(), []string{"seed", "--db-dsn=" + dsn, "--days=5", "--reset"}, &stdout, &stderr, emptyGetenv); err != nil {
		t.Fatalf("run(seed --reset) failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "rows_inserted=15") {
		t.Errorf("expected rows_inserted=15, got: %q", stdout.String())
	}
}

func TestRunHealthcheck(t *testing.T) {
	t.Parallel()

	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okSrv.Close()

	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"healthcheck", "--url=" + okSrv.URL, "--timeout=2s"}, &stdout, &stderr, emptyGetenv); err != nil {
		t.Fatalf("run(healthcheck ok) failed: %v", err)
	}

	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failSrv.Close()

	if err := run(context.Background(), []string{"healthcheck", "--url=" + failSrv.URL}, &stdout, &stderr, emptyGetenv); err == nil {
		t.Fatal("run(healthcheck 503) expected error, got nil")
	}
}

func TestRunServeRejectsDevInProduction(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	err := run(context.Background(), []string{"serve", "--env=production", "--auth-mode=dev"}, &stdout, &stderr, emptyGetenv)
	if err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("expected production/dev guard error, got: %v", err)
	}
}

func TestBuildServeHandlerDevRoutes(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st, err := store.NewStore(":memory:")
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate failed: %v", err)
	}
	if _, err := st.Seed(ctx, time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC), 7, false); err != nil {
		t.Fatalf("Seed failed: %v", err)
	}

	cfg := &config.Config{
		Env:            "development",
		AuthMode:       "dev",
		DevUser:        "alice",
		ResourceURL:    "http://localhost:8080/mcp",
		PublicBaseURL:  "http://localhost:8080",
		OAuthIssuerURL: "http://localhost:8081/realms/mcp",
		RequiredScope:  "mcp:tools",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler, err := buildServeHandler(ctx, cfg, st, logger)
	if err != nil {
		t.Fatalf("buildServeHandler failed: %v", err)
	}

	cases := []struct {
		path     string
		wantCode int
		wantSub  string
	}{
		{path: "/healthz", wantCode: http.StatusOK, wantSub: `"status":"ok"`},
		{path: "/readyz", wantCode: http.StatusOK, wantSub: `"status":"ready"`},
		{path: "/.well-known/oauth-protected-resource/mcp", wantCode: http.StatusOK, wantSub: `"http://localhost:8080/mcp"`},
		{path: "/preview", wantCode: http.StatusOK, wantSub: `mcp-app-frame`},
		{path: "/preview/app.html", wantCode: http.StatusOK, wantSub: `Metrics Explorer`},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != tc.wantCode {
			t.Errorf("GET %s status = %d, want %d (body=%s)", tc.path, rec.Code, tc.wantCode, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), tc.wantSub) {
			t.Errorf("GET %s body missing %q: %s", tc.path, tc.wantSub, rec.Body.String())
		}
	}
}

func TestBuildServeHandlerOAuthHidesPreview(t *testing.T) {
	t.Parallel()

	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"keys":[]}`))
	}))
	defer jwksSrv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st, err := store.NewStore(":memory:")
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	defer st.Close()

	cfg := &config.Config{
		Env:            "production",
		AuthMode:       "oauth",
		ResourceURL:    "http://localhost:8080/mcp",
		PublicBaseURL:  "http://localhost:8080",
		OAuthIssuerURL: "http://localhost:8081/realms/mcp",
		OAuthJWKSURL:   jwksSrv.URL,
		RequiredScope:  "mcp:tools",
	}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	handler, err := buildServeHandler(ctx, cfg, st, logger)
	if err != nil {
		t.Fatalf("buildServeHandler(oauth) failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/preview", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /preview in oauth mode = %d, want 404", rec.Code)
	}

	reqMCP := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`))
	recMCP := httptest.NewRecorder()
	handler.ServeHTTP(recMCP, reqMCP)
	if recMCP.Code != http.StatusUnauthorized {
		t.Errorf("POST /mcp unauthenticated in oauth mode = %d, want 401", recMCP.Code)
	}
}

func TestRunServeDefaultSubcommandAndGracefulShutdown(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dbPath := filepath.Join(t.TempDir(), "serve.db")
	var stdout, stderr bytes.Buffer
	errCh := make(chan error, 1)

	go func() {
		// Pass flags directly without "serve" to verify defaulting to serve.
		errCh <- run(ctx, []string{
			"--http-addr=127.0.0.1:0",
			"--auth-mode=dev",
			"--db-dsn=file:" + dbPath,
			"--shutdown-timeout=2s",
		}, &stdout, &stderr, emptyGetenv)
	}()

	time.Sleep(150 * time.Millisecond)
	cancel()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("run(default serve) failed: %v (stderr=%s)", err, stderr.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for serve shutdown")
	}

	out := stdout.String()
	if !strings.Contains(out, "running in DEV AUTH mode") || !strings.Contains(out, "shutting down server") {
		t.Errorf("unexpected serve logs:\n%s", out)
	}
}

func TestRunHelpUnknownAndJSONDebugLogs(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"help"}, &stdout, &stderr, emptyGetenv); err != nil {
		t.Fatalf("run(\"help\") failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "Usage: metrics-server <subcommand> [flags]") {
		t.Errorf("run(\"help\") missing usage text:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if err := run(context.Background(), []string{"--help"}, &stdout, &stderr, emptyGetenv); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("run(\"--help\") err = %v, want flag.ErrHelp", err)
	}
	if !strings.Contains(stderr.String(), "Usage of serve:") {
		t.Errorf("run(\"--help\") missing serve flag usage:\n%s", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	err := run(context.Background(), []string{"not-a-subcommand"}, &stdout, &stderr, emptyGetenv)
	if err == nil || !strings.Contains(err.Error(), "unknown subcommand") {
		t.Fatalf("unknown subcommand err = %v, want unknown subcommand error", err)
	}
	if !strings.Contains(stderr.String(), "Usage: metrics-server <subcommand> [flags]") {
		t.Errorf("unknown subcommand stderr missing usage text:\n%s", stderr.String())
	}

	// Verify --log-format=json with --log-level=debug emits structured JSON logs.
	dbPath := filepath.Join(t.TempDir(), "json-log.db")
	stdout.Reset()
	stderr.Reset()
	if err := run(context.Background(), []string{
		"migrate",
		"--db-dsn=file:" + dbPath,
		"--log-format=json",
		"--log-level=debug",
	}, &stdout, &stderr, emptyGetenv); err != nil {
		t.Fatalf("run(migrate json debug) failed: %v", err)
	}
	var logEntry map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &logEntry); err != nil {
		t.Fatalf("expected JSON log line, got %q: %v", stdout.String(), err)
	}
	if logEntry["msg"] != "database migrations applied" {
		t.Errorf("JSON log msg = %v, want database migrations applied", logEntry["msg"])
	}
}

func TestReadyzReturns503WhenStoreClosed(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st, err := store.NewStore(":memory:")
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	cfg := &config.Config{
		Env:            "development",
		AuthMode:       "dev",
		DevUser:        "alice",
		ResourceURL:    "http://localhost:8080/mcp",
		PublicBaseURL:  "http://localhost:8080",
		OAuthIssuerURL: "http://localhost:8081/realms/mcp",
		RequiredScope:  "mcp:tools",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler, err := buildServeHandler(ctx, cfg, st, logger)
	if err != nil {
		t.Fatalf("buildServeHandler failed: %v", err)
	}

	if err := st.Close(); err != nil {
		t.Fatalf("st.Close failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /readyz after store close status = %d, want 503", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"status":"not ready"`) {
		t.Errorf("GET /readyz body = %q, want not ready", rec.Body.String())
	}
}
