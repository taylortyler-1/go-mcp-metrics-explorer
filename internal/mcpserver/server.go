package mcpserver

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/taylortyler-1/go-mcp-metrics-explorer/internal/auth"
	"github.com/taylortyler-1/go-mcp-metrics-explorer/internal/metrics"
)

// Options configures the MCP server instance.
type Options struct {
	UIFile string
}

// DescribeMetricInput defines arguments for the describe_metric tool.
type DescribeMetricInput struct {
	Metric string `json:"metric" jsonschema:"Metric key to describe (e.g. requests, tokens, cost_usd, p95_latency_ms)"`
}

// GetMetricInput defines arguments for the get_metric tool.
type GetMetricInput struct {
	Metric  string `json:"metric" jsonschema:"Metric key to query (requests, tokens, cost_usd, or p95_latency_ms)"`
	Service string `json:"service,omitempty" jsonschema:"Service name filter or 'all' (default: 'all')"`
	Days    int    `json:"days,omitempty" jsonschema:"Lookback window in days, 1 to 30 (default: 7)"`
	GroupBy string `json:"group_by,omitempty" jsonschema:"Aggregation mode: 'total' or 'service' (default: 'total')"`
}

// OpenExplorerInput defines optional arguments for the open_metrics_explorer UI launcher tool.
type OpenExplorerInput struct {
	Metric  string `json:"metric,omitempty" jsonschema:"Optional metric key to open directly in the chart view"`
	Service string `json:"service,omitempty" jsonschema:"Optional service filter or 'all' (default: 'all')"`
	Days    int    `json:"days,omitempty" jsonschema:"Optional lookback window in days, 1 to 30 (default: 7)"`
	GroupBy string `json:"group_by,omitempty" jsonschema:"Optional aggregation mode: 'total' or 'service'"`
}

// New constructs the Metrics Explorer MCP server with its UI resource and four RBAC-enforced tools.
func New(svc *metrics.Service, opts Options) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "metrics-explorer",
		Version: "1.0.0",
	}, nil)

	srv.AddResource(&mcp.Resource{
		URI:         AppResourceURI,
		Name:        "Metrics Explorer App",
		Title:       "Metrics Explorer",
		Description: "Interactive usage metrics catalog and time-series explorer",
		MIMEType:    AppMIMEType,
		Meta: mcp.Meta{
			"ui": map[string]any{"prefersBorder": true},
		},
	}, func(_ context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		html, err := loadAppHTML(opts.UIFile)
		if err != nil {
			return nil, fmt.Errorf("load app html: %w", err)
		}
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{
				URI:      AppResourceURI,
				MIMEType: AppMIMEType,
				Text:     html,
			}},
		}, nil
	})

	modelAndAppMeta := mcp.Meta{
		"ui": map[string]any{"visibility": []string{"model", "app"}},
	}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_metrics",
		Title:       "List Metrics",
		Description: "List all available usage metrics and whether the signed-in caller has RBAC access to each.",
		Meta:        modelAndAppMeta,
	}, func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, metrics.CatalogView, error) {
		caller, err := auth.CallerFromRequest(ctx, req)
		if err != nil {
			return nil, metrics.CatalogView{}, err
		}
		view := svc.List(caller.Username, caller.Roles)
		return textResult(formatCatalogSummary(view)), view, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "describe_metric",
		Title:       "Describe Metric",
		Description: "Return definition, unit, dimensions, and required role for a metric key.",
		Meta:        modelAndAppMeta,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in DescribeMetricInput) (*mcp.CallToolResult, metrics.DescriptionView, error) {
		caller, err := auth.CallerFromRequest(ctx, req)
		if err != nil {
			return nil, metrics.DescriptionView{}, err
		}
		view, err := svc.Describe(caller.Roles, in.Metric)
		if err != nil {
			return nil, metrics.DescriptionView{}, err
		}
		return textResult(formatDescriptionSummary(view)), view, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_metric",
		Title:       "Get Metric",
		Description: "Query daily time-series values and summary statistics for a metric, enforcing RBAC roles and filter bounds. Prefer this headless tool for direct metric questions without launching the UI.",
		Meta:        modelAndAppMeta,
	}, func(ctx context.Context, req *mcp.CallToolRequest, in GetMetricInput) (*mcp.CallToolResult, metrics.SeriesView, error) {
		caller, err := auth.CallerFromRequest(ctx, req)
		if err != nil {
			return nil, metrics.SeriesView{}, err
		}
		view, err := svc.GetMetric(ctx, caller.Username, caller.Roles, in.Metric, metrics.QueryFilter{
			Service: in.Service,
			Days:    in.Days,
			GroupBy: in.GroupBy,
		})
		if err != nil {
			return nil, metrics.SeriesView{}, err
		}
		return textResult(formatSeriesReport(view)), view, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "open_metrics_explorer",
		Title:       "Open Metrics Explorer",
		Description: "Launch the interactive Metrics Explorer UI iframe, starting on the catalog or a metric chart. Only call when the user explicitly asks to open the explorer or view an interactive chart.",
		Meta: mcp.Meta{
			"ui": map[string]any{
				"resourceUri": AppResourceURI,
				"visibility":  []string{"model"},
			},
		},
	}, func(ctx context.Context, req *mcp.CallToolRequest, in OpenExplorerInput) (*mcp.CallToolResult, any, error) {
		caller, err := auth.CallerFromRequest(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		if strings.TrimSpace(in.Metric) == "" {
			view := svc.List(caller.Username, caller.Roles)
			return textResult(formatCatalogSummary(view)), view, nil
		}
		view, err := svc.GetMetric(ctx, caller.Username, caller.Roles, in.Metric, metrics.QueryFilter{
			Service: in.Service,
			Days:    in.Days,
			GroupBy: in.GroupBy,
		})
		if err != nil {
			return nil, nil, err
		}
		return textResult(formatExplorerSeriesSummary(view)), view, nil
	})

	return srv
}

// NewHTTPHandler wraps the MCP server in a stateless JSON Streamable HTTP handler.
func NewHTTPHandler(srv *mcp.Server, logger *slog.Logger) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return srv
	}, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		Logger:       logger,
	})
}

func textResult(summary string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: summary},
		},
	}
}

func formatCatalogSummary(v metrics.CatalogView) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Metrics catalog for %s (roles: %s):\n", v.User, strings.Join(v.Roles, ", "))
	for _, m := range v.Metrics {
		access := "accessible"
		if !m.Accessible {
			access = fmt.Sprintf("locked (requires %s)", m.RequiredRole)
		}
		fmt.Fprintf(&b, "- %s (%s, unit=%s): %s\n", m.Key, m.Name, m.Unit, access)
	}
	return strings.TrimSpace(b.String())
}

func formatDescriptionSummary(v metrics.DescriptionView) string {
	role := "any"
	if v.RequiredRole != "" {
		role = v.RequiredRole
	}
	return fmt.Sprintf("%s (%s, unit=%s, requiredRole=%s, accessible=%v): %s",
		v.Name, v.Key, v.Unit, role, v.Accessible, v.Description)
}

func formatExplorerSeriesSummary(v metrics.SeriesView) string {
	stats := summarizeSeriesStats(v)
	if stats == "" {
		return fmt.Sprintf("Opened Metrics Explorer on %s (%s, unit=%s) for %s: 0 points (service=%s, days=%d, group_by=%s).",
			v.Name, v.Key, v.Unit, v.User, v.Filter.Service, v.Filter.Days, v.Filter.GroupBy)
	}
	return fmt.Sprintf("Opened Metrics Explorer on %s (%s, unit=%s) for %s (service=%s, days=%d, group_by=%s) — %s",
		v.Name, v.Key, v.Unit, v.User, v.Filter.Service, v.Filter.Days, v.Filter.GroupBy, stats)
}

func formatSeriesReport(v metrics.SeriesView) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s, unit=%s) for %s (service=%s, days=%d, group_by=%s, points=%d)\n",
		v.Name, v.Key, v.Unit, v.User, v.Filter.Service, v.Filter.Days, v.Filter.GroupBy, len(v.Points))

	if len(v.Points) == 0 {
		b.WriteString("No data points returned for this filter.")
		return b.String()
	}

	fmt.Fprintf(&b, "Summary: %s\n", summarizeSeriesStats(v))
	b.WriteString("Daily values:\n")
	for _, pt := range v.Points {
		fmt.Fprintf(&b, "- %s [%s]: %s\n", pt.Date, pt.Service, formatMetricValue(pt.Value, v.Unit))
	}
	return strings.TrimSpace(b.String())
}

func summarizeSeriesStats(v metrics.SeriesView) string {
	if len(v.Points) == 0 {
		return ""
	}

	dailySum := make(map[string]float64)
	dailyMax := make(map[string]float64)
	peakPt := v.Points[0]

	for _, pt := range v.Points {
		dailySum[pt.Date] += pt.Value
		if cur, ok := dailyMax[pt.Date]; !ok || pt.Value > cur {
			dailyMax[pt.Date] = pt.Value
		}
		if pt.Value > peakPt.Value {
			peakPt = pt
		}
	}

	dates := make([]string, 0, len(dailySum))
	for d := range dailySum {
		dates = append(dates, d)
	}
	slices.Sort(dates)
	latestDate := dates[len(dates)-1]

	if v.Unit == "ms" {
		var sumMax float64
		for _, d := range dates {
			sumMax += dailyMax[d]
		}
		avgPeak := sumMax / float64(len(dates))
		return fmt.Sprintf("days=%d, daily_avg_peak=%s, latest(%s)=%s, window_peak(%s %s)=%s",
			len(dates),
			formatMetricValue(avgPeak, v.Unit),
			latestDate, formatMetricValue(dailyMax[latestDate], v.Unit),
			peakPt.Date, peakPt.Service, formatMetricValue(peakPt.Value, v.Unit),
		)
	}

	var windowTotal float64
	for _, d := range dates {
		windowTotal += dailySum[d]
	}
	dailyAvg := windowTotal / float64(len(dates))
	return fmt.Sprintf("window_total=%s, daily_avg=%s, latest(%s)=%s, peak(%s %s)=%s",
		formatMetricValue(windowTotal, v.Unit),
		formatMetricValue(dailyAvg, v.Unit),
		latestDate, formatMetricValue(dailySum[latestDate], v.Unit),
		peakPt.Date, peakPt.Service, formatMetricValue(peakPt.Value, v.Unit),
	)
}

func formatMetricValue(val float64, unit string) string {
	switch unit {
	case "USD":
		return fmt.Sprintf("$%.2f", val)
	case "ms":
		return fmt.Sprintf("%.1f ms", val)
	default:
		return fmt.Sprintf("%d %s", int64(math.Round(val)), unit)
	}
}
