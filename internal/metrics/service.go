package metrics

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

const (
	defaultDays = 7
	minDays     = 1
	maxDays     = 30
)

var catalog = []MetricDef{
	{
		Key:         "requests",
		Name:        "Total API Requests",
		Description: "Total daily HTTP and RPC API request count across selected services.",
		Unit:        "count",
		Dimensions:  []string{"date", "service"},
	},
	{
		Key:         "tokens",
		Name:        "LLM Token Volume",
		Description: "Combined prompt and completion token volume processed per day.",
		Unit:        "tokens",
		Dimensions:  []string{"date", "service"},
	},
	{
		Key:          "cost_usd",
		Name:         "Estimated Spend",
		Description:  "Estimated daily infrastructure and model inference spend in USD.",
		Unit:         "USD",
		Dimensions:   []string{"date", "service"},
		RequiredRole: "finance",
	},
	{
		Key:          "p95_latency_ms",
		Name:         "P95 Request Latency",
		Description:  "Daily worst-case 95th-percentile request latency in milliseconds.",
		Unit:         "ms",
		Dimensions:   []string{"date", "service"},
		RequiredRole: "sre",
	},
}

// Service implements metric catalog browsing, RBAC checks, and query coordination.
type Service struct {
	store Store
}

// NewService constructs a metrics Service backed by the provided Store.
func NewService(store Store) *Service {
	return &Service{store: store}
}

// HasAccess reports whether a caller with roles may query the metric definition.
func HasAccess(roles []string, def MetricDef) bool {
	if def.RequiredRole == "" {
		return true
	}
	return slices.Contains(roles, "admin") || slices.Contains(roles, def.RequiredRole)
}

// NormalizeFilter applies defaults, bounds clamping, and validation to a QueryFilter.
func NormalizeFilter(f QueryFilter) (QueryFilter, error) {
	service := strings.TrimSpace(f.Service)
	if service == "" {
		service = "all"
	}

	days := f.Days
	if days == 0 {
		days = defaultDays
	} else if days < minDays {
		days = minDays
	} else if days > maxDays {
		days = maxDays
	}

	groupBy := strings.ToLower(strings.TrimSpace(f.GroupBy))
	if groupBy == "" {
		groupBy = GroupByTotal
	}
	if groupBy != GroupByTotal && groupBy != GroupByService {
		return QueryFilter{}, fmt.Errorf("%w: group_by must be %q or %q", ErrInvalidFilter, GroupByTotal, GroupByService)
	}
	// A single-service filter already scopes rows to that service.
	if service != "all" {
		groupBy = GroupByService
	}

	return QueryFilter{
		Service: service,
		Days:    days,
		GroupBy: groupBy,
	}, nil
}

// List returns the full metric catalog annotated with per-metric RBAC accessibility.
func (s *Service) List(user string, roles []string) CatalogView {
	normRoles := make([]string, len(roles))
	copy(normRoles, roles)

	items := make([]CatalogItem, 0, len(catalog))
	for _, def := range catalog {
		items = append(items, CatalogItem{
			Key:          def.Key,
			Name:         def.Name,
			Unit:         def.Unit,
			RequiredRole: def.RequiredRole,
			Accessible:   HasAccess(normRoles, def),
		})
	}

	return CatalogView{
		View:    "list",
		User:    user,
		Roles:   normRoles,
		Metrics: items,
	}
}

// Describe returns detailed metadata for a single metric, including RBAC accessibility.
func (s *Service) Describe(roles []string, metricKey string) (DescriptionView, error) {
	def, ok := lookupMetric(metricKey)
	if !ok {
		return DescriptionView{}, fmt.Errorf("%w: %s", ErrUnknownMetric, metricKey)
	}

	dims := make([]string, len(def.Dimensions))
	copy(dims, def.Dimensions)

	return DescriptionView{
		View:         "describe",
		Key:          def.Key,
		Name:         def.Name,
		Description:  def.Description,
		Unit:         def.Unit,
		Dimensions:   dims,
		RequiredRole: def.RequiredRole,
		Accessible:   HasAccess(roles, def),
	}, nil
}

// GetMetric enforces RBAC, validates filters, and queries time-series points from the store.
func (s *Service) GetMetric(ctx context.Context, user string, roles []string, metricKey string, filter QueryFilter) (SeriesView, error) {
	def, ok := lookupMetric(metricKey)
	if !ok {
		return SeriesView{}, fmt.Errorf("%w: %s", ErrUnknownMetric, metricKey)
	}
	if !HasAccess(roles, def) {
		return SeriesView{}, fmt.Errorf("%w: metric %q requires role %q", ErrAccessDenied, def.Key, def.RequiredRole)
	}

	normFilter, err := NormalizeFilter(filter)
	if err != nil {
		return SeriesView{}, err
	}

	services, err := s.store.ListServices(ctx)
	if err != nil {
		return SeriesView{}, fmt.Errorf("list services: %w", err)
	}
	available := append([]string{"all"}, services...)

	if normFilter.Service != "all" && !slices.Contains(services, normFilter.Service) {
		return SeriesView{}, fmt.Errorf("%w: unknown service %q", ErrInvalidFilter, normFilter.Service)
	}

	qr, err := s.store.QueryMetric(ctx, def.Key, normFilter)
	if err != nil {
		return SeriesView{}, fmt.Errorf("query metric %q: %w", def.Key, err)
	}
	points := qr.Points
	if points == nil {
		points = []DataPoint{}
	}

	return SeriesView{
		View:              "series",
		User:              user,
		Key:               def.Key,
		Name:              def.Name,
		Unit:              def.Unit,
		RequiredRole:      def.RequiredRole,
		Filter:            normFilter,
		AvailableServices: available,
		Summary:           qr.Summary,
		Points:            points,
	}, nil
}

func lookupMetric(key string) (MetricDef, bool) {
	normalized := strings.TrimSpace(key)
	for _, def := range catalog {
		if def.Key == normalized {
			return def, true
		}
	}
	return MetricDef{}, false
}
