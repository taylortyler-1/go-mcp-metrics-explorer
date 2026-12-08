package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/taylortyler-1/go-mcp-metrics-explorer/internal/auth"
	"github.com/taylortyler-1/go-mcp-metrics-explorer/internal/config"
	"github.com/taylortyler-1/go-mcp-metrics-explorer/internal/mcpserver"
	"github.com/taylortyler-1/go-mcp-metrics-explorer/internal/metrics"
	"github.com/taylortyler-1/go-mcp-metrics-explorer/internal/store"
)

var version = "v1.0.0"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr, os.Getenv); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	if getenv == nil {
		getenv = os.Getenv
	}

	subcmd := "serve"
	subArgs := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		subcmd = args[0]
		subArgs = args[1:]
	}

	switch subcmd {
	case "serve":
		return runServe(ctx, subArgs, stdout, stderr, getenv)
	case "migrate":
		return runMigrate(ctx, subArgs, stdout, stderr, getenv)
	case "seed":
		return runSeed(ctx, subArgs, stdout, stderr, getenv)
	case "catalog":
		return runCatalog(subArgs, stdout, stderr)
	case "healthcheck":
		return runHealthcheck(ctx, subArgs, stderr, getenv)
	case "version":
		_, err := fmt.Fprintf(stdout, "metrics-server %s (%s)\n", version, runtime.Version())
		return err
	case "help", "-h", "--help":
		printUsage(stdout)
		return nil
	default:
		printUsage(stderr)
		return fmt.Errorf("unknown subcommand %q", subcmd)
	}
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, `Usage: metrics-server <subcommand> [flags]

Subcommands:
  serve         Run the HTTP/MCP server (default)
  migrate       Apply SQLite schema migrations and exit
  seed          Migrate and seed deterministic usage data
  catalog       Print metric catalog and RBAC access matrix
  healthcheck   Probe HTTP /healthz endpoint and exit 0/1
  version       Print binary and Go runtime version`)
}

func runServe(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfg := config.BindFlags(fs, getenv)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}

	logger, err := newLogger(stdout, cfg.LogLevel, cfg.LogFormat)
	if err != nil {
		return err
	}
	slog.SetDefault(logger)

	st, err := store.NewStore(cfg.DBDSN)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	if cfg.AutoMigrate {
		if err := st.Migrate(ctx); err != nil {
			return err
		}
	}
	if cfg.AutoSeed {
		if _, err := st.Seed(ctx, time.Now().UTC(), 30, false); err != nil {
			return err
		}
	}

	handler, err := buildServeHandler(ctx, cfg, st, logger)
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.HTTPAddr, err)
	}

	httpSrv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	logger.Info("metrics server listening", "addr", ln.Addr().String(), "auth_mode", cfg.AuthMode, "env", cfg.Env)
	if cfg.AuthMode == "dev" {
		previewURL := formatPreviewURL(ln.Addr().String())
		logger.Warn("running in DEV AUTH mode; do not use in production",
			"default_user", cfg.DevUser,
			"preview_url", previewURL,
		)
	}

	errCh := make(chan error, 1)
	go func() {
		err := httpSrv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		errCh <- err
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("shutting down server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown http server: %w", err)
		}
		return <-errCh
	}
}

func buildServeHandler(ctx context.Context, cfg *config.Config, st *store.Store, logger *slog.Logger) (http.Handler, error) {
	svc := metrics.NewService(st)
	mcpSrv := mcpserver.New(svc, mcpserver.Options{UIFile: cfg.UIFile})
	mcpHandler := mcpserver.NewHTTPHandler(mcpSrv, logger)

	var authMW func(http.Handler) http.Handler
	if cfg.AuthMode == "dev" {
		authMW = auth.NewDevAuthMiddleware(cfg.DevUser, cfg.ParsedDevRoles())
	} else {
		verifier, err := auth.NewOIDCVerifier(ctx, cfg.OAuthIssuerURL, cfg.ResourceURL, cfg.OAuthJWKSURL)
		if err != nil {
			return nil, fmt.Errorf("init oauth verifier: %w", err)
		}
		authMW = auth.NewBearerMiddleware(verifier, cfg.PublicBaseURL, cfg.RequiredScope)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, `{"status":"ok"}`)
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if err := st.Ping(r.Context()); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, `{"status":"not ready"}`)
			return
		}
		writeJSON(w, http.StatusOK, `{"status":"ready"}`)
	})

	auth.RegisterProtectedResourceRoutes(mux, cfg.ResourceURL, cfg.OAuthIssuerURL, cfg.RequiredScope)
	mux.Handle("/mcp", authMW(mcpHandler))

	if cfg.AuthMode == "dev" {
		mcpserver.RegisterPreviewRoutes(mux, mcpserver.Options{UIFile: cfg.UIFile})
	}

	return mux, nil
}

func runMigrate(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fs.SetOutput(stderr)

	dbDSN := fs.String("db-dsn", envOrDefault(getenv, "METRICS_DB_DSN", "file:metrics.db"), "SQLite DSN")
	logLevel := fs.String("log-level", envOrDefault(getenv, "METRICS_LOG_LEVEL", "info"), "Log level (debug|info|warn|error)")
	logFormat := fs.String("log-format", envOrDefault(getenv, "METRICS_LOG_FORMAT", "text"), "Log format (text|json)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	logger, err := newLogger(stdout, *logLevel, *logFormat)
	if err != nil {
		return err
	}

	st, err := store.NewStore(*dbDSN)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	if err := st.Migrate(ctx); err != nil {
		return err
	}
	logger.Info("database migrations applied", "db_dsn", *dbDSN)
	return nil
}

func runSeed(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string) error {
	fs := flag.NewFlagSet("seed", flag.ContinueOnError)
	fs.SetOutput(stderr)

	dbDSN := fs.String("db-dsn", envOrDefault(getenv, "METRICS_DB_DSN", "file:metrics.db"), "SQLite DSN")
	days := fs.Int("days", 30, "Number of trailing days to seed")
	reset := fs.Bool("reset", false, "Delete existing rows before seeding")
	logLevel := fs.String("log-level", envOrDefault(getenv, "METRICS_LOG_LEVEL", "info"), "Log level (debug|info|warn|error)")
	logFormat := fs.String("log-format", envOrDefault(getenv, "METRICS_LOG_FORMAT", "text"), "Log format (text|json)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	logger, err := newLogger(stdout, *logLevel, *logFormat)
	if err != nil {
		return err
	}

	st, err := store.NewStore(*dbDSN)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	if err := st.Migrate(ctx); err != nil {
		return err
	}
	inserted, err := st.Seed(ctx, time.Now().UTC(), *days, *reset)
	if err != nil {
		return err
	}
	logger.Info("database seeded", "db_dsn", *dbDSN, "days", *days, "reset", *reset, "rows_inserted", inserted)
	return nil
}

func runCatalog(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("catalog", flag.ContinueOnError)
	fs.SetOutput(stderr)

	asUser := fs.String("as-user", "alice", "User persona for RBAC evaluation")
	rolesCSV := fs.String("roles", "", "Optional comma-separated role override")
	asJSON := fs.Bool("json", false, "Output catalog as formatted JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	roles := auth.ResolvePersona(*asUser, splitCSV(*rolesCSV))
	view := metrics.NewService(nil).List(*asUser, roles)

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(view)
	}

	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "USER:\t%s\tROLES:\t%s\n\n", view.User, formatRoles(view.Roles))
	_, _ = fmt.Fprintln(tw, "KEY\tNAME\tUNIT\tREQUIRED ROLE\tACCESS")
	for _, m := range view.Metrics {
		reqRole := m.RequiredRole
		if reqRole == "" {
			reqRole = "any"
		}
		access := "locked"
		if m.Accessible {
			access = "unlocked"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", m.Key, m.Name, m.Unit, reqRole, access)
	}
	return tw.Flush()
}

func runHealthcheck(ctx context.Context, args []string, stderr io.Writer, getenv func(string) string) error {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	fs.SetOutput(stderr)

	targetURL := fs.String("url", envOrDefault(getenv, "METRICS_HEALTHCHECK_URL", "http://127.0.0.1:8080/healthz"), "Healthcheck URL")
	timeout := fs.Duration("timeout", 3*time.Second, "HTTP request timeout")
	if err := fs.Parse(args); err != nil {
		return err
	}

	reqCtx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, *targetURL, nil)
	if err != nil {
		return fmt.Errorf("build healthcheck request: %w", err)
	}

	client := &http.Client{Timeout: *timeout}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("healthcheck request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("healthcheck returned status %d", resp.StatusCode)
	}
	return nil
}

func newLogger(w io.Writer, levelStr, formatStr string) (*slog.Logger, error) {
	var level slog.Level
	switch strings.ToLower(strings.TrimSpace(levelStr)) {
	case "debug":
		level = slog.LevelDebug
	case "info":
		level = slog.LevelInfo
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		return nil, fmt.Errorf("invalid log-level %q: must be debug, info, warn, or error", levelStr)
	}

	opts := &slog.HandlerOptions{Level: level}
	switch strings.ToLower(strings.TrimSpace(formatStr)) {
	case "text":
		return slog.New(slog.NewTextHandler(w, opts)), nil
	case "json":
		return slog.New(slog.NewJSONHandler(w, opts)), nil
	default:
		return nil, fmt.Errorf("invalid log-format %q: must be text or json", formatStr)
	}
}

func envOrDefault(getenv func(string) string, key, fallback string) string {
	if v := strings.TrimSpace(getenv(key)); v != "" {
		return v
	}
	return fallback
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func formatRoles(roles []string) string {
	if len(roles) == 0 {
		return "(none)"
	}
	return strings.Join(roles, ", ")
}

func formatPreviewURL(listenAddr string) string {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return "http://localhost:8080/preview"
	}
	if host == "" || host == "::" || host == "0.0.0.0" {
		host = "localhost"
	}
	return fmt.Sprintf("http://%s/preview", net.JoinHostPort(host, port))
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body + "\n"))
}
