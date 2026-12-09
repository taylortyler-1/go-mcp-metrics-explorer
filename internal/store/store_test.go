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

func TestQueryMetricExactArithmetic(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := newTestStore(t)

	insertSQL := `
		INSERT INTO daily_usage (date, service, requests, tokens, cost_usd, p95_latency_ms)
		VALUES (?, ?, ?, ?, ?, ?)`
	fixtures := []struct {
		date    string
		service string
		reqs    int64
		tokens  int64
		cost    float64
		latency float64
	}{
		{"2026-12-07", "svc-a", 100, 1000, 10.124, 120.5},
		{"2026-12-07", "svc-b", 250, 3000, 20.124, 340.2},
		{"2026-12-08", "svc-a", 150, 2000, 15.555, 110.0},
		{"2026-12-08", "svc-b", 300, 4000, 25.555, 290.8},
	}
	for _, f := range fixtures {
		if _, err := st.db.ExecContext(ctx, insertSQL, f.date, f.service, f.reqs, f.tokens, f.cost, f.latency); err != nil {
			t.Fatalf("insert fixture (%s, %s) failed: %v", f.date, f.service, err)
		}
	}

	t.Run("requests total", func(t *testing.T) {
		qr, err := st.QueryMetric(ctx, "requests", metrics.QueryFilter{
			Service: "all",
			Days:    7,
			GroupBy: metrics.GroupByTotal,
		})
		if err != nil {
			t.Fatalf("QueryMetric(requests) failed: %v", err)
		}
		if qr.Summary.Days != 2 {
			t.Errorf("Days = %d, want 2", qr.Summary.Days)
		}
		if qr.Summary.Total == nil || *qr.Summary.Total != 800 {
			t.Errorf("Total = %v, want 800", qr.Summary.Total)
		}
		if qr.Summary.DailyAvg != 400 {
			t.Errorf("DailyAvg = %v, want 400", qr.Summary.DailyAvg)
		}
		if qr.Summary.LatestDate != "2026-12-08" || qr.Summary.LatestValue != 450 {
			t.Errorf("Latest = (%q, %v), want (2026-12-08, 450)", qr.Summary.LatestDate, qr.Summary.LatestValue)
		}
		if qr.Summary.PeakDate != "2026-12-08" || qr.Summary.PeakService != "all" || qr.Summary.PeakValue != 450 {
			t.Errorf("Peak = (%q, %q, %v), want (2026-12-08, all, 450)", qr.Summary.PeakDate, qr.Summary.PeakService, qr.Summary.PeakValue)
		}
		wantPoints := []metrics.DataPoint{
			{Date: "2026-12-07", Service: "all", Value: 350},
			{Date: "2026-12-08", Service: "all", Value: 450},
		}
		if !slices.Equal(qr.Points, wantPoints) {
			t.Errorf("Points = %+v, want %+v", qr.Points, wantPoints)
		}
	})

	t.Run("cost_usd total", func(t *testing.T) {
		qr, err := st.QueryMetric(ctx, "cost_usd", metrics.QueryFilter{
			Service: "all",
			Days:    7,
			GroupBy: metrics.GroupByTotal,
		})
		if err != nil {
			t.Fatalf("QueryMetric(cost_usd total) failed: %v", err)
		}
		if qr.Summary.Total == nil || *qr.Summary.Total != 71.36 {
			t.Errorf("Total = %v, want 71.36", qr.Summary.Total)
		}
		if qr.Summary.DailyAvg != 35.68 {
			t.Errorf("DailyAvg = %v, want 35.68", qr.Summary.DailyAvg)
		}
		if qr.Summary.LatestValue != 41.11 {
			t.Errorf("LatestValue = %v, want 41.11", qr.Summary.LatestValue)
		}
		if qr.Summary.PeakValue != 41.11 {
			t.Errorf("PeakValue = %v, want 41.11", qr.Summary.PeakValue)
		}
		wantPoints := []metrics.DataPoint{
			{Date: "2026-12-07", Service: "all", Value: 30.25},
			{Date: "2026-12-08", Service: "all", Value: 41.11},
		}
		if !slices.Equal(qr.Points, wantPoints) {
			t.Errorf("Points = %+v, want %+v", qr.Points, wantPoints)
		}
	})

	t.Run("cost_usd raw window total avoids double-rounding drift", func(t *testing.T) {
		driftStore := newTestStore(t)
		driftRows := []struct {
			date    string
			service string
			cost    float64
		}{
			{"2026-12-07", "svc-a", 10.003},
			{"2026-12-07", "svc-b", 20.003},
			{"2026-12-08", "svc-a", 15.003},
			{"2026-12-08", "svc-b", 25.003},
		}
		for _, r := range driftRows {
			if _, err := driftStore.db.ExecContext(ctx, insertSQL, r.date, r.service, 1, 1, r.cost, 1.0); err != nil {
				t.Fatalf("insert drift fixture failed: %v", err)
			}
		}
		qr, err := driftStore.QueryMetric(ctx, "cost_usd", metrics.QueryFilter{
			Service: "all",
			Days:    7,
			GroupBy: metrics.GroupByTotal,
		})
		if err != nil {
			t.Fatalf("QueryMetric(cost_usd drift) failed: %v", err)
		}
		// Daily rounded points are 30.01 and 40.01 (sum=70.02), whereas raw sum is 70.012 -> 70.01.
		wantPoints := []metrics.DataPoint{
			{Date: "2026-12-07", Service: "all", Value: 30.01},
			{Date: "2026-12-08", Service: "all", Value: 40.01},
		}
		if !slices.Equal(qr.Points, wantPoints) {
			t.Errorf("Points = %+v, want %+v", qr.Points, wantPoints)
		}
		if qr.Summary.Total == nil || *qr.Summary.Total != 70.01 {
			t.Errorf("Total = %v, want 70.01 (computed from raw rows without double-rounding)", qr.Summary.Total)
		}
		if qr.Summary.DailyAvg != 35.01 {
			t.Errorf("DailyAvg = %v, want 35.01", qr.Summary.DailyAvg)
		}
		if qr.Summary.LatestValue != 40.01 {
			t.Errorf("LatestValue = %v, want 40.01", qr.Summary.LatestValue)
		}
		if qr.Summary.PeakValue != 40.01 {
			t.Errorf("PeakValue = %v, want 40.01", qr.Summary.PeakValue)
		}
	})

	t.Run("cost_usd by service", func(t *testing.T) {
		qr, err := st.QueryMetric(ctx, "cost_usd", metrics.QueryFilter{
			Service: "all",
			Days:    7,
			GroupBy: metrics.GroupByService,
		})
		if err != nil {
			t.Fatalf("QueryMetric(cost_usd by service) failed: %v", err)
		}
		if qr.Summary.Total == nil || *qr.Summary.Total != 71.36 {
			t.Errorf("Total = %v, want 71.36", qr.Summary.Total)
		}
		if qr.Summary.PeakService != "svc-b" || qr.Summary.PeakDate != "2026-12-08" {
			t.Errorf("Peak = (%q, %q), want (2026-12-08, svc-b)", qr.Summary.PeakDate, qr.Summary.PeakService)
		}
	})

	t.Run("p95_latency_ms non-additive", func(t *testing.T) {
		qr, err := st.QueryMetric(ctx, "p95_latency_ms", metrics.QueryFilter{
			Service: "all",
			Days:    7,
			GroupBy: metrics.GroupByTotal,
		})
		if err != nil {
			t.Fatalf("QueryMetric(p95_latency_ms) failed: %v", err)
		}
		if qr.Summary.Total != nil {
			t.Errorf("Total = %v, want nil for non-additive metric", *qr.Summary.Total)
		}
		wantPoints := []metrics.DataPoint{
			{Date: "2026-12-07", Service: "all", Value: 340.2},
			{Date: "2026-12-08", Service: "all", Value: 290.8},
		}
		if !slices.Equal(qr.Points, wantPoints) {
			t.Errorf("Points = %+v, want %+v", qr.Points, wantPoints)
		}
		if qr.Summary.DailyAvg != 315.5 {
			t.Errorf("DailyAvg = %v, want 315.5", qr.Summary.DailyAvg)
		}
		if qr.Summary.LatestValue != 290.8 {
			t.Errorf("LatestValue = %v, want 290.8", qr.Summary.LatestValue)
		}
		if qr.Summary.PeakDate != "2026-12-07" || qr.Summary.PeakValue != 340.2 {
			t.Errorf("Peak = (%q, %v), want (2026-12-07, 340.2)", qr.Summary.PeakDate, qr.Summary.PeakValue)
		}
	})

	t.Run("invalid group_by", func(t *testing.T) {
		_, err := st.QueryMetric(ctx, "requests", metrics.QueryFilter{
			Service: "all",
			Days:    7,
			GroupBy: "bad",
		})
		if !errors.Is(err, metrics.ErrInvalidFilter) {
			t.Fatalf("invalid group_by err = %v, want ErrInvalidFilter", err)
		}
	})
}

func TestStorePing(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st, err := NewStore(":memory:")
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	if err := st.Ping(ctx); err != nil {
		t.Fatalf("Ping on open store failed: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := st.Ping(ctx); err == nil {
		t.Fatal("Ping on closed store returned nil, want error")
	}
}
