package metrics

import (
	"context"
	"errors"
)

var (
	// ErrUnknownMetric indicates a requested metric key is not in the catalog.
	ErrUnknownMetric = errors.New("unknown metric")
	// ErrAccessDenied indicates the caller lacks the required role for a metric.
	ErrAccessDenied = errors.New("access denied")
	// ErrInvalidFilter indicates a query filter parameter failed validation.
	ErrInvalidFilter = errors.New("invalid query filter")
)

const (
	// GroupByTotal aggregates matching services into one daily series.
	GroupByTotal = "total"
	// GroupByService breaks down daily series values per service.
	GroupByService = "service"
)

// MetricDef describes a metric in the catalog along with its RBAC requirement.
type MetricDef struct {
	Key          string   `json:"key"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Unit         string   `json:"unit"`
	Dimensions   []string `json:"dimensions"`
	RequiredRole string   `json:"requiredRole,omitempty"`
}

// QueryFilter specifies service, lookback window, and grouping options for metric queries.
type QueryFilter struct {
	Service string `json:"service"`
	Days    int    `json:"days"`
	GroupBy string `json:"groupBy"`
}

// DataPoint represents a single daily metric observation.
type DataPoint struct {
	Date    string  `json:"date"`
	Service string  `json:"service"`
	Value   float64 `json:"value"`
}

// SeriesSummary holds window-level rollup statistics computed by the store.
type SeriesSummary struct {
	Days        int      `json:"days"`
	Total       *float64 `json:"total,omitempty"`
	DailyAvg    float64  `json:"dailyAvg"`
	LatestDate  string   `json:"latestDate,omitempty"`
	LatestValue float64  `json:"latestValue"`
	PeakDate    string   `json:"peakDate,omitempty"`
	PeakService string   `json:"peakService,omitempty"`
	PeakValue   float64  `json:"peakValue"`
}

// QueryResult bundles the daily series points and window summary computed by Store.
type QueryResult struct {
	Summary SeriesSummary
	Points  []DataPoint
}

// Store defines the persistence contract required by the metrics domain service.
type Store interface {
	QueryMetric(ctx context.Context, metricKey string, filter QueryFilter) (QueryResult, error)
	ListServices(ctx context.Context) ([]string, error)
}

// CatalogItem summarizes a metric and whether the caller may access it.
type CatalogItem struct {
	Key          string `json:"key"`
	Name         string `json:"name"`
	Unit         string `json:"unit"`
	RequiredRole string `json:"requiredRole,omitempty"`
	Accessible   bool   `json:"accessible"`
}

// CatalogView is the structured output returned by list_metrics and the initial explorer view.
type CatalogView struct {
	View    string        `json:"view"`
	User    string        `json:"user"`
	Roles   []string      `json:"roles"`
	Metrics []CatalogItem `json:"metrics"`
}

// DescriptionView is the structured output returned by describe_metric.
type DescriptionView struct {
	View         string   `json:"view"`
	Key          string   `json:"key"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Unit         string   `json:"unit"`
	Dimensions   []string `json:"dimensions"`
	RequiredRole string   `json:"requiredRole,omitempty"`
	Accessible   bool     `json:"accessible"`
}

// SeriesView is the structured output returned by get_metric.
type SeriesView struct {
	View              string        `json:"view"`
	User              string        `json:"user"`
	Key               string        `json:"key"`
	Name              string        `json:"name"`
	Unit              string        `json:"unit"`
	RequiredRole      string        `json:"requiredRole,omitempty"`
	Filter            QueryFilter   `json:"filter"`
	AvailableServices []string      `json:"availableServices"`
	Summary           SeriesSummary `json:"summary"`
	Points            []DataPoint   `json:"points"`
}
