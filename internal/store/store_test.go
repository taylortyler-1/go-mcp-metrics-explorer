package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/taylortyler-1/go-mcp-metrics-explorer/internal/metrics"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := NewStore(":memory:")
	if err != nil {
		t.Fatalf("NewStore(:memory:) failed: %v", err)
	}
	t.Cleanup(func() {
		_ = st.Close()
	})
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate failed: %v", err)
	}
	return st
}

func TestSeedIdempotencyAndReset(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := newTestStore(t)
	anchor := time.Date(2026, 12, 8, 15, 30, 0, 0, time.UTC)

	inserted, err := st.Seed(ctx, anchor, 30, false)
	if err != nil {
		t.Fatalf("first Seed failed: %v", err)
	}
	if inserted != 90 {
		t.Fatalf("first Seed inserted = %d, want 90", inserted)
	}

	insertedAgain, err := st.Seed(ctx, anchor, 30, false)
	if err != nil {
		t.Fatalf("second Seed failed: %v", err)
	}
	if insertedAgain != 0 {
		t.Fatalf("second Seed inserted = %d, want 0", insertedAgain)
	}

	resetInserted, err := st.Seed(ctx, anchor, 30, true)
	if err != nil {
		t.Fatalf("reset Seed failed: %v", err)
	}
	if resetInserted != 90 {
		t.Fatalf("reset Seed inserted = %d, want 90", resetInserted)
	}

	services, err := st.ListServices(ctx)
	if err != nil {
		t.Fatalf("ListServices failed: %v", err)
	}
	wantServices := []string{"api-gateway", "embeddings", "llm-inference"}
	if !slices.Equal(services, wantServices) {
		t.Fatalf("ListServices = %v, want %v", services, wantServices)
	}
}

func TestQueryMetricModesAndMetrics(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := newTestStore(t)
	anchor := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)

	if _, err := st.Seed(ctx, anchor, 30, false); err != nil {
		t.Fatalf("Seed failed: %v", err)
	}

	// GroupByTotal for 7 days -> 7 points with Service == "all".
	totalRes, err := st.QueryMetric(ctx, "requests", metrics.QueryFilter{
		Service: "all",
		Days:    7,
		GroupBy: metrics.GroupByTotal,
	})
	if err != nil {
		t.Fatalf("QueryMetric total failed: %v", err)
	}
	if len(totalRes.Points) != 7 {
		t.Fatalf("total points len = %d, want 7", len(totalRes.Points))
	}
	if totalRes.Summary.Days != 7 || totalRes.Summary.Total == nil || *totalRes.Summary.Total <= 0 {
		t.Fatalf("unexpected total summary: %+v", totalRes.Summary)
	}
	if totalRes.Summary.LatestDate != "2026-12-08" || totalRes.Summary.PeakValue < totalRes.Summary.LatestValue {
		t.Errorf("unexpected latest/peak in summary: %+v", totalRes.Summary)
	}
	for _, pt := range totalRes.Points {
		if pt.Service != "all" {
			t.Errorf("total point service = %q, want all", pt.Service)
		}
		if pt.Value <= 0 {
			t.Errorf("total point value = %v, want > 0", pt.Value)
		}
	}

	// GroupByService across all services for 7 days -> 21 points (7 * 3).
	multiRes, err := st.QueryMetric(ctx, "requests", metrics.QueryFilter{
		Service: "all",
		Days:    7,
		GroupBy: metrics.GroupByService,
	})
	if err != nil {
		t.Fatalf("QueryMetric multi-series failed: %v", err)
	}
	if len(multiRes.Points) != 21 {
		t.Fatalf("multi-series points len = %d, want 21", len(multiRes.Points))
	}
	if multiRes.Summary.Total == nil || *multiRes.Summary.Total != *totalRes.Summary.Total {
		t.Errorf("multi-series window total = %v, want %v", multiRes.Summary.Total, totalRes.Summary.Total)
	}

	// Single service filter -> 7 points all for llm-inference.
	singleRes, err := st.QueryMetric(ctx, "tokens", metrics.QueryFilter{
		Service: "llm-inference",
		Days:    7,
		GroupBy: metrics.GroupByService,
	})
	if err != nil {
		t.Fatalf("QueryMetric single service failed: %v", err)
	}
	if len(singleRes.Points) != 7 {
		t.Fatalf("single-service points len = %d, want 7", len(singleRes.Points))
	}
	for _, pt := range singleRes.Points {
		if pt.Service != "llm-inference" {
			t.Errorf("single-service point service = %q, want llm-inference", pt.Service)
		}
	}

	// All 4 metric keys execute cleanly; p95_latency_ms omits additive Total.
	for _, key := range []string{"requests", "tokens", "cost_usd", "p95_latency_ms"} {
		qr, err := st.QueryMetric(ctx, key, metrics.QueryFilter{
			Service: "all",
			Days:    14,
			GroupBy: metrics.GroupByTotal,
		})
		if err != nil {
			t.Fatalf("QueryMetric(%q) failed: %v", key, err)
		}
		if len(qr.Points) != 14 {
			t.Fatalf("QueryMetric(%q) len = %d, want 14", key, len(qr.Points))
		}
		if key == "p95_latency_ms" && qr.Summary.Total != nil {
			t.Errorf("p95_latency_ms summary.Total = %v, want nil for non-additive metric", *qr.Summary.Total)
		}
		if key != "p95_latency_ms" && qr.Summary.Total == nil {
			t.Errorf("%s summary.Total = nil, want non-nil", key)
		}
	}

	// Unknown metric returns ErrUnknownMetric.
	if _, err := st.QueryMetric(ctx, "unknown_metric", metrics.QueryFilter{Days: 7}); !errors.Is(err, metrics.ErrUnknownMetric) {
		t.Fatalf("unknown metric err = %v, want ErrUnknownMetric", err)
	}
}

func TestQueryMetricEmptyTable(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := newTestStore(t)

	qr, err := st.QueryMetric(ctx, "requests", metrics.QueryFilter{
		Service: "all",
		Days:    7,
		GroupBy: metrics.GroupByTotal,
	})
	if err != nil {
		t.Fatalf("QueryMetric on empty table failed: %v", err)
	}
	if len(qr.Points) != 0 || qr.Summary.Days != 0 {
		t.Fatalf("QueryMetric on empty table returned %+v, want 0 points/days", qr)
	}
}
