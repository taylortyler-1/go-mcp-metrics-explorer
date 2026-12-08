package metrics

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type stubStore struct {
	services          []string
	points            []DataPoint
	summary           SeriesSummary
	queryCalled       bool
	listServicesCalls int
	lastKey           string
	lastFilter        QueryFilter
}

func (s *stubStore) QueryMetric(_ context.Context, metricKey string, filter QueryFilter) (QueryResult, error) {
	s.queryCalled = true
	s.lastKey = metricKey
	s.lastFilter = filter
	return QueryResult{
		Summary: s.summary,
		Points:  s.points,
	}, nil
}

func (s *stubStore) ListServices(_ context.Context) ([]string, error) {
	s.listServicesCalls++
	return s.services, nil
}

func TestServiceRBACPersonas(t *testing.T) {
	t.Parallel()

	personas := []struct {
		user    string
		roles   []string
		allowed map[string]bool
	}{
		{
			user:  "alice",
			roles: []string{"analyst"},
			allowed: map[string]bool{
				"requests":       true,
				"tokens":         true,
				"cost_usd":       false,
				"p95_latency_ms": false,
			},
		},
		{
			user:  "bob",
			roles: []string{"analyst", "finance"},
			allowed: map[string]bool{
				"requests":       true,
				"tokens":         true,
				"cost_usd":       true,
				"p95_latency_ms": false,
			},
		},
		{
			user:  "charlie",
			roles: []string{"analyst", "finance", "sre"},
			allowed: map[string]bool{
				"requests":       true,
				"tokens":         true,
				"cost_usd":       true,
				"p95_latency_ms": true,
			},
		},
		{
			user:  "dana",
			roles: []string{"admin"},
			allowed: map[string]bool{
				"requests":       true,
				"tokens":         true,
				"cost_usd":       true,
				"p95_latency_ms": true,
			},
		},
	}

	allKeys := []string{"requests", "tokens", "cost_usd", "p95_latency_ms"}

	for _, tc := range personas {
		t.Run(tc.user, func(t *testing.T) {
			t.Parallel()

			store := &stubStore{
				services: []string{"api-gateway", "embeddings", "llm-inference"},
				points:   []DataPoint{{Date: "2026-12-01", Service: "all", Value: 42}},
			}
			svc := NewService(store)

			list := svc.List(tc.user, tc.roles)
			if list.View != "list" {
				t.Fatalf("List view = %q, want list", list.View)
			}
			if len(list.Metrics) != len(allKeys) {
				t.Fatalf("List returned %d metrics, want %d", len(list.Metrics), len(allKeys))
			}
			for i, item := range list.Metrics {
				if item.Key != allKeys[i] {
					t.Errorf("catalog[%d].Key = %q, want %q", i, item.Key, allKeys[i])
				}
				if item.Accessible != tc.allowed[item.Key] {
					t.Errorf("catalog %q accessible = %v, want %v", item.Key, item.Accessible, tc.allowed[item.Key])
				}
			}

			for _, key := range allKeys {
				desc, err := svc.Describe(tc.roles, key)
				if err != nil {
					t.Fatalf("Describe(%q) unexpected error: %v", key, err)
				}
				if desc.View != "describe" {
					t.Errorf("Describe(%q) view = %q, want describe", key, desc.View)
				}
				if desc.Accessible != tc.allowed[key] {
					t.Errorf("Describe(%q) accessible = %v, want %v", key, desc.Accessible, tc.allowed[key])
				}

				store.queryCalled = false
				store.listServicesCalls = 0

				series, err := svc.GetMetric(context.Background(), tc.user, tc.roles, key, QueryFilter{})
				if tc.allowed[key] {
					if err != nil {
						t.Fatalf("GetMetric(%q) unexpected error: %v", key, err)
					}
					if !store.queryCalled {
						t.Errorf("GetMetric(%q) did not call store.QueryMetric", key)
					}
					if series.View != "series" {
						t.Errorf("GetMetric(%q) view = %q, want series", key, series.View)
					}
					if !slices.Equal(series.AvailableServices, []string{"all", "api-gateway", "embeddings", "llm-inference"}) {
						t.Errorf("GetMetric(%q) availableServices = %v", key, series.AvailableServices)
					}
				} else {
					if !errors.Is(err, ErrAccessDenied) {
						t.Fatalf("GetMetric(%q) err = %v, want ErrAccessDenied", key, err)
					}
					if store.queryCalled || store.listServicesCalls > 0 {
						t.Errorf("GetMetric(%q) touched store on access denial (queryCalled=%v, listServicesCalls=%d)", key, store.queryCalled, store.listServicesCalls)
					}
				}
			}
		})
	}
}

func TestListNormalizesNilRoles(t *testing.T) {
	t.Parallel()

	svc := NewService(&stubStore{})
	view := svc.List("anon", nil)
	if view.Roles == nil {
		t.Fatal("List returned nil Roles; expected empty non-nil slice")
	}
}

func TestNormalizeFilter(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		in      QueryFilter
		want    QueryFilter
		wantErr bool
	}{
		{
			name: "defaults",
			in:   QueryFilter{},
			want: QueryFilter{Service: "all", Days: 7, GroupBy: GroupByTotal},
		},
		{
			name: "clamp negative days",
			in:   QueryFilter{Days: -5},
			want: QueryFilter{Service: "all", Days: 1, GroupBy: GroupByTotal},
		},
		{
			name: "clamp over max days",
			in:   QueryFilter{Days: 99},
			want: QueryFilter{Service: "all", Days: 30, GroupBy: GroupByTotal},
		},
		{
			name: "single service forces group_by service",
			in:   QueryFilter{Service: " api-gateway ", Days: 14, GroupBy: GroupByTotal},
			want: QueryFilter{Service: "api-gateway", Days: 14, GroupBy: GroupByService},
		},
		{
			name: "group_by service uppercase trimmed",
			in:   QueryFilter{Service: "all", Days: 10, GroupBy: " SERVICE "},
			want: QueryFilter{Service: "all", Days: 10, GroupBy: GroupByService},
		},
		{
			name:    "invalid group_by",
			in:      QueryFilter{Service: "all", Days: 7, GroupBy: "region"},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := NormalizeFilter(tc.in)
			if tc.wantErr {
				if !errors.Is(err, ErrInvalidFilter) {
					t.Fatalf("NormalizeFilter(%+v) err = %v, want ErrInvalidFilter", tc.in, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeFilter(%+v) unexpected error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Errorf("NormalizeFilter(%+v) = %+v, want %+v", tc.in, got, tc.want)
			}
		})
	}
}

func TestServiceErrorsAndNilPointsNormalization(t *testing.T) {
	t.Parallel()

	store := &stubStore{
		services: []string{"api-gateway", "llm-inference"},
		points:   nil,
	}
	svc := NewService(store)

	if _, err := svc.Describe([]string{"admin"}, "does_not_exist"); !errors.Is(err, ErrUnknownMetric) {
		t.Fatalf("Describe unknown err = %v, want ErrUnknownMetric", err)
	}

	if _, err := svc.GetMetric(context.Background(), "charlie", []string{"admin"}, "does_not_exist", QueryFilter{}); !errors.Is(err, ErrUnknownMetric) {
		t.Fatalf("GetMetric unknown metric err = %v, want ErrUnknownMetric", err)
	}

	if _, err := svc.GetMetric(context.Background(), "charlie", []string{"admin"}, "requests", QueryFilter{Service: "unknown-svc"}); !errors.Is(err, ErrInvalidFilter) {
		t.Fatalf("GetMetric unknown service err = %v, want ErrInvalidFilter", err)
	}

	view, err := svc.GetMetric(context.Background(), "alice", []string{"analyst"}, "requests", QueryFilter{})
	if err != nil {
		t.Fatalf("GetMetric valid err = %v", err)
	}
	if view.Points == nil {
		t.Fatal("GetMetric returned nil Points; expected non-nil empty slice")
	}
}
