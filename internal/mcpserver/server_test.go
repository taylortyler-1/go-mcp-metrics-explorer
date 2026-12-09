package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/taylortyler-1/go-mcp-metrics-explorer/internal/auth"
	"github.com/taylortyler-1/go-mcp-metrics-explorer/internal/metrics"
	"github.com/taylortyler-1/go-mcp-metrics-explorer/internal/store"
)

type headerRoundTripper struct {
	base    http.RoundTripper
	headers map[string]string
}

func (h *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	for k, v := range h.headers {
		clone.Header.Set(k, v)
	}
	return h.base.RoundTrip(clone)
}

func setupTestServer(t *testing.T) *httptest.Server {
	t.Helper()

	ctx := context.Background()
	st, err := store.NewStore(":memory:")
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate failed: %v", err)
	}
	if _, err := st.Seed(ctx, time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC), 30, false); err != nil {
		t.Fatalf("Seed failed: %v", err)
	}

	svc := metrics.NewService(st)
	srv := New(svc, Options{})
	handler := auth.NewDevAuthMiddleware("alice", nil)(NewHTTPHandler(srv, nil))

	httpSrv := httptest.NewServer(handler)
	t.Cleanup(httpSrv.Close)
	return httpSrv
}

func connectAsUser(t *testing.T, url string, debugUser string) *mcp.ClientSession {
	t.Helper()

	headers := map[string]string{}
	if debugUser != "" {
		headers["X-Debug-User"] = debugUser
	}
	httpClient := &http.Client{
		Transport: &headerRoundTripper{
			base:    http.DefaultTransport,
			headers: headers,
		},
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:             url,
		HTTPClient:           httpClient,
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("client.Connect(%q) failed: %v", debugUser, err)
	}
	t.Cleanup(func() {
		_ = session.Close()
	})
	return session
}

func decodeStructured[T any](t *testing.T, res *mcp.CallToolResult) T {
	t.Helper()
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal StructuredContent failed: %v", err)
	}
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal StructuredContent failed: %v (raw=%s)", err, string(b))
	}
	return out
}

func extractText(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func TestListToolsAndAppResource(t *testing.T) {
	t.Parallel()

	httpSrv := setupTestServer(t)
	session := connectAsUser(t, httpSrv.URL, "")
	ctx := context.Background()

	toolsRes, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}

	byName := make(map[string]*mcp.Tool, len(toolsRes.Tools))
	for _, tool := range toolsRes.Tools {
		byName[tool.Name] = tool
	}
	for _, name := range []string{"list_metrics", "describe_metric", "get_metric", "open_metrics_explorer"} {
		tool, ok := byName[name]
		if !ok {
			t.Fatalf("missing tool %q in ListTools", name)
		}
		uiMeta, ok := tool.Meta["ui"].(map[string]any)
		if !ok {
			t.Fatalf("tool %q missing _meta.ui: %+v", name, tool.Meta)
		}
		if name == "open_metrics_explorer" {
			if uri, _ := uiMeta["resourceUri"].(string); uri != AppResourceURI {
				t.Errorf("open_metrics_explorer resourceUri = %q, want %q", uri, AppResourceURI)
			}
		}
	}

	readRes, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: AppResourceURI})
	if err != nil {
		t.Fatalf("ReadResource failed: %v", err)
	}
	if len(readRes.Contents) != 1 {
		t.Fatalf("ReadResource contents len = %d, want 1", len(readRes.Contents))
	}
	if readRes.Contents[0].MIMEType != AppMIMEType {
		t.Errorf("resource MIME = %q, want %q", readRes.Contents[0].MIMEType, AppMIMEType)
	}
	html := readRes.Contents[0].Text
	if !strings.Contains(html, "<html") || !strings.Contains(html, "<title>Metrics Explorer</title>") {
		t.Errorf("unexpected resource HTML (missing built Metrics Explorer title): len=%d", len(html))
	}
	if strings.Contains(html, "<body>placeholder</body>") {
		t.Error("resource HTML still contains placeholder content")
	}
	if strings.Contains(html, "<script src=") || strings.Contains(html, "<link ") {
		t.Error("resource HTML must be self-contained without external script/link tags")
	}
}

func TestEndToEndPersonaRBACAndQueries(t *testing.T) {
	t.Parallel()

	httpSrv := setupTestServer(t)
	ctx := context.Background()

	// Alice: analyst only.
	alice := connectAsUser(t, httpSrv.URL, "")

	listRes, err := alice.CallTool(ctx, &mcp.CallToolParams{Name: "list_metrics", Arguments: map[string]any{}})
	if err != nil || listRes.IsError {
		t.Fatalf("alice list_metrics failed: err=%v res=%+v", err, listRes)
	}
	catalog := decodeStructured[metrics.CatalogView](t, listRes)
	if catalog.User != "alice" || !slices.Equal(catalog.Roles, []string{"analyst"}) {
		t.Fatalf("alice catalog identity = user:%q roles:%v", catalog.User, catalog.Roles)
	}
	if len(catalog.Metrics) != 4 {
		t.Fatalf("alice catalog count = %d, want 4", len(catalog.Metrics))
	}
	for _, m := range catalog.Metrics {
		wantAccess := m.Key == "requests" || m.Key == "tokens"
		if m.Accessible != wantAccess {
			t.Errorf("alice catalog %q accessible = %v, want %v", m.Key, m.Accessible, wantAccess)
		}
	}

	// Alice describe_metric works on locked metric and reports accessible=false.
	descRes, err := alice.CallTool(ctx, &mcp.CallToolParams{
		Name:      "describe_metric",
		Arguments: map[string]any{"metric": "cost_usd"},
	})
	if err != nil || descRes.IsError {
		t.Fatalf("alice describe_metric failed: err=%v res=%+v", err, descRes)
	}
	desc := decodeStructured[metrics.DescriptionView](t, descRes)
	if desc.View != "describe" || desc.Accessible || desc.RequiredRole != "finance" {
		t.Errorf("alice describe_metric(cost_usd) = %+v", desc)
	}

	// Alice get_metric requests total -> 7 points (service: all).
	totalRes, err := alice.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_metric",
		Arguments: map[string]any{"metric": "requests", "days": 7, "group_by": "total"},
	})
	if err != nil || totalRes.IsError {
		t.Fatalf("alice get_metric(requests total) failed: err=%v res=%+v", err, totalRes)
	}
	totalSeries := decodeStructured[metrics.SeriesView](t, totalRes)
	if len(totalSeries.Points) != 7 {
		t.Fatalf("alice requests total len = %d, want 7", len(totalSeries.Points))
	}
	for _, pt := range totalSeries.Points {
		if pt.Service != "all" {
			t.Errorf("total point service = %q, want all", pt.Service)
		}
	}
	totalText := extractText(totalRes)
	for _, want := range []string{"Summary: window_total=", "daily_avg=", "Daily values:", "[all]:"} {
		if !strings.Contains(totalText, want) {
			t.Errorf("get_metric text fallback missing %q:\n%s", want, totalText)
		}
	}

	// Alice get_metric requests by service -> 21 multi-series points.
	multiRes, err := alice.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_metric",
		Arguments: map[string]any{"metric": "requests", "days": 7, "group_by": "service"},
	})
	if err != nil || multiRes.IsError {
		t.Fatalf("alice get_metric(requests service) failed: err=%v res=%+v", err, multiRes)
	}
	multiSeries := decodeStructured[metrics.SeriesView](t, multiRes)
	if len(multiSeries.Points) != 21 {
		t.Fatalf("alice requests multi-series len = %d, want 21", len(multiSeries.Points))
	}

	// Alice get_metric cost_usd -> IsError == true containing "access denied".
	deniedRes, err := alice.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_metric",
		Arguments: map[string]any{"metric": "cost_usd"},
	})
	if err != nil {
		t.Fatalf("alice get_metric(cost_usd) protocol error: %v", err)
	}
	if !deniedRes.IsError || !strings.Contains(extractText(deniedRes), "access denied") {
		t.Fatalf("alice get_metric(cost_usd) expected IsError with access denied, got IsError=%v text=%q", deniedRes.IsError, extractText(deniedRes))
	}

	// Alice open_metrics_explorer({}) -> structuredContent.view == "list".
	openRes, err := alice.CallTool(ctx, &mcp.CallToolParams{
		Name:      "open_metrics_explorer",
		Arguments: map[string]any{},
	})
	if err != nil || openRes.IsError {
		t.Fatalf("alice open_metrics_explorer({}) failed: err=%v res=%+v", err, openRes)
	}
	openCatalog := decodeStructured[metrics.CatalogView](t, openRes)
	if openCatalog.View != "list" {
		t.Fatalf("open_metrics_explorer({}) view = %q, want list", openCatalog.View)
	}

	// Alice open_metrics_explorer({metric: "requests"}) -> structuredContent.view == "series".
	openSeriesRes, err := alice.CallTool(ctx, &mcp.CallToolParams{
		Name:      "open_metrics_explorer",
		Arguments: map[string]any{"metric": "requests", "days": 7},
	})
	if err != nil || openSeriesRes.IsError {
		t.Fatalf("alice open_metrics_explorer(requests) failed: err=%v res=%+v", err, openSeriesRes)
	}
	openSeries := decodeStructured[metrics.SeriesView](t, openSeriesRes)
	if openSeries.View != "series" || len(openSeries.Points) != 7 {
		t.Fatalf("open_metrics_explorer(requests) = view:%q points:%d, want series/7", openSeries.View, len(openSeries.Points))
	}
	openSeriesText := extractText(openSeriesRes)
	if !strings.Contains(openSeriesText, "window_total=") || strings.Contains(openSeriesText, "Daily values:") {
		t.Errorf("open_metrics_explorer text should include headline stats without full daily list, got:\n%s", openSeriesText)
	}

	// Alice open_metrics_explorer({metric: "cost_usd"}) -> IsError == true containing "access denied".
	openDeniedRes, err := alice.CallTool(ctx, &mcp.CallToolParams{
		Name:      "open_metrics_explorer",
		Arguments: map[string]any{"metric": "cost_usd"},
	})
	if err != nil {
		t.Fatalf("alice open_metrics_explorer(cost_usd) protocol error: %v", err)
	}
	if !openDeniedRes.IsError || !strings.Contains(extractText(openDeniedRes), "access denied") {
		t.Fatalf("alice open_metrics_explorer(cost_usd) expected IsError with access denied, got IsError=%v text=%q", openDeniedRes.IsError, extractText(openDeniedRes))
	}

	// Bob: analyst + finance.
	bob := connectAsUser(t, httpSrv.URL, "bob")
	bobCost, err := bob.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_metric",
		Arguments: map[string]any{"metric": "cost_usd"},
	})
	if err != nil || bobCost.IsError {
		t.Fatalf("bob get_metric(cost_usd) failed: err=%v res=%+v", err, bobCost)
	}
	bobSRE, err := bob.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_metric",
		Arguments: map[string]any{"metric": "p95_latency_ms"},
	})
	if err != nil {
		t.Fatalf("bob get_metric(p95_latency_ms) protocol error: %v", err)
	}
	if !bobSRE.IsError {
		t.Fatal("bob get_metric(p95_latency_ms) expected IsError=true")
	}

	// Charlie: analyst + finance + sre -> all 4 succeed.
	charlie := connectAsUser(t, httpSrv.URL, "charlie")
	for _, key := range []string{"requests", "tokens", "cost_usd", "p95_latency_ms"} {
		res, err := charlie.CallTool(ctx, &mcp.CallToolParams{
			Name:      "get_metric",
			Arguments: map[string]any{"metric": key},
		})
		if err != nil || res.IsError {
			t.Fatalf("charlie get_metric(%q) failed: err=%v res=%+v", key, err, res)
		}
	}
}

func TestPreviewRoutes(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	RegisterPreviewRoutes(mux, Options{})

	// GET /preview serves the dev preview host page.
	reqHost := httptest.NewRequest(http.MethodGet, "/preview", nil)
	recHost := httptest.NewRecorder()
	mux.ServeHTTP(recHost, reqHost)

	if recHost.Code != http.StatusOK {
		t.Fatalf("GET /preview status = %d, want 200", recHost.Code)
	}
	if ct := recHost.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("GET /preview Content-Type = %q, want text/html", ct)
	}
	hostBody := recHost.Body.String()
	for _, want := range []string{
		`id="mcp-app-frame"`,
		`sandbox="allow-scripts"`,
		`src="/preview/app.html"`,
		`ui/initialize`,
		`ui/notifications/initialized`,
		`open_metrics_explorer`,
	} {
		if !strings.Contains(hostBody, want) {
			t.Errorf("GET /preview body missing %q", want)
		}
	}

	// GET /preview/app.html serves the self-contained MCP App HTML.
	reqApp := httptest.NewRequest(http.MethodGet, "/preview/app.html", nil)
	recApp := httptest.NewRecorder()
	mux.ServeHTTP(recApp, reqApp)

	if recApp.Code != http.StatusOK {
		t.Fatalf("GET /preview/app.html status = %d, want 200", recApp.Code)
	}
	if ct := recApp.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("GET /preview/app.html Content-Type = %q, want text/html", ct)
	}
	appBody := recApp.Body.String()
	if !strings.Contains(appBody, "<html") || !strings.Contains(appBody, "<title>Metrics Explorer</title>") {
		t.Errorf("GET /preview/app.html unexpected HTML (len=%d)", len(appBody))
	}
}

func TestUIFileOverride(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st, err := store.NewStore(":memory:")
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})
	svc := metrics.NewService(st)

	// Valid UIFile override serves custom HTML on ReadResource.
	customHTML := "<!doctype html><html><title>Custom Override</title><body>ok</body></html>"
	tempFile := filepath.Join(t.TempDir(), "custom-ui.html")
	if err := os.WriteFile(tempFile, []byte(customHTML), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	srv := New(svc, Options{UIFile: tempFile})
	httpSrv := httptest.NewServer(auth.NewDevAuthMiddleware("alice", nil)(NewHTTPHandler(srv, nil)))
	t.Cleanup(httpSrv.Close)

	session := connectAsUser(t, httpSrv.URL, "")
	res, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: AppResourceURI})
	if err != nil {
		t.Fatalf("ReadResource(UIFile override) failed: %v", err)
	}
	if len(res.Contents) != 1 || res.Contents[0].Text != customHTML {
		t.Fatalf("ReadResource(UIFile override) = %+v, want %q", res.Contents, customHTML)
	}

	// Nonexistent UIFile returns an error on ReadResource.
	missingPath := filepath.Join(t.TempDir(), "does-not-exist.html")
	missingSrv := New(svc, Options{UIFile: missingPath})
	missingHTTP := httptest.NewServer(auth.NewDevAuthMiddleware("alice", nil)(NewHTTPHandler(missingSrv, nil)))
	t.Cleanup(missingHTTP.Close)

	missingSession := connectAsUser(t, missingHTTP.URL, "")
	if _, err := missingSession.ReadResource(ctx, &mcp.ReadResourceParams{URI: AppResourceURI}); err == nil {
		t.Fatal("ReadResource(missing UIFile) expected error, got nil")
	}
}
