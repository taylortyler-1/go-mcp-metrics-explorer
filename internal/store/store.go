package store

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/taylortyler-1/go-mcp-metrics-explorer/internal/metrics"
	_ "modernc.org/sqlite"
)

var _ metrics.Store = (*Store)(nil)

var metricAggregations = map[string]string{
	"requests":       "SUM(requests)",
	"tokens":         "SUM(tokens)",
	"cost_usd":       "ROUND(SUM(cost_usd), 2)",
	"p95_latency_ms": "MAX(p95_latency_ms)",
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS daily_usage (
    date           TEXT    NOT NULL,
    service        TEXT    NOT NULL,
    requests       INTEGER NOT NULL,
    tokens         INTEGER NOT NULL,
    cost_usd       REAL    NOT NULL,
    p95_latency_ms REAL    NOT NULL,
    PRIMARY KEY (date, service)
);
CREATE INDEX IF NOT EXISTS idx_daily_usage_date ON daily_usage(date);
CREATE INDEX IF NOT EXISTS idx_daily_usage_service_date ON daily_usage(service, date);
`

type serviceProfile struct {
	name        string
	baseReq     float64
	baseTokens  float64
	baseCost    float64
	baseLatency float64
	phaseShift  float64
}

var seedProfiles = []serviceProfile{
	{
		name:        "api-gateway",
		baseReq:     45000,
		baseTokens:  12000,
		baseCost:    35,
		baseLatency: 65,
		phaseShift:  0.0,
	},
	{
		name:        "embeddings",
		baseReq:     20000,
		baseTokens:  3200000,
		baseCost:    28,
		baseLatency: 115,
		phaseShift:  1.1,
	},
	{
		name:        "llm-inference",
		baseReq:     12000,
		baseTokens:  8500000,
		baseCost:    210,
		baseLatency: 420,
		phaseShift:  2.2,
	},
}

// Store persists and queries daily service usage metrics in SQLite.
type Store struct {
	db *sql.DB
}

// NewStore opens a SQLite database, configures WAL and busy timeout pragmas, and verifies connectivity.
func NewStore(dsn string) (*Store, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}

	if dsn == ":memory:" || strings.Contains(dsn, "mode=memory") {
		// In-memory SQLite databases are per-connection unless pooled to a single conn.
		db.SetMaxOpenConns(1)
	}

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	}
	for _, pragma := range pragmas {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("configure sqlite (%s): %w", pragma, err)
		}
	}

	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping store: %w", err)
	}

	return &Store{db: db}, nil
}

// Close closes the underlying SQLite database handle.
func (s *Store) Close() error {
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("close store: %w", err)
	}
	return nil
}

// Ping verifies that the database connection is alive.
func (s *Store) Ping(ctx context.Context) error {
	if err := s.db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping store: %w", err)
	}
	return nil
}

// Migrate creates the daily_usage table and supporting indexes if they do not exist.
func (s *Store) Migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, schemaSQL); err != nil {
		return fmt.Errorf("migrate schema: %w", err)
	}
	return nil
}

// Seed populates deterministic daily usage rows ending on anchorUTC.
func (s *Store) Seed(ctx context.Context, anchorUTC time.Time, days int, reset bool) (int, error) {
	if days <= 0 {
		days = 30
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin seed tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if reset {
		if _, err := tx.ExecContext(ctx, "DELETE FROM daily_usage;"); err != nil {
			return 0, fmt.Errorf("reset daily_usage: %w", err)
		}
	}

	stmt, err := tx.PrepareContext(ctx, `
		INSERT OR IGNORE INTO daily_usage (date, service, requests, tokens, cost_usd, p95_latency_ms)
		VALUES (?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return 0, fmt.Errorf("prepare seed insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	anchorDay := anchorUTC.UTC().Truncate(24 * time.Hour)
	inserted := 0

	for i := days - 1; i >= 0; i-- {
		day := anchorDay.AddDate(0, 0, -i)
		dateStr := day.Format("2006-01-02")
		dayIndex := float64((days - 1) - i)

		weekendFactor := 1.0
		if wd := day.Weekday(); wd == time.Saturday || wd == time.Sunday {
			weekendFactor = 0.68
		}

		for _, prof := range seedProfiles {
			wave := 1.0 + 0.14*math.Sin(dayIndex*0.55+prof.phaseShift) + 0.05*math.Cos(dayIndex*1.15+prof.phaseShift)
			trafficFactor := weekendFactor * wave
			latencyWave := 1.0 + 0.10*math.Sin(dayIndex*0.45+prof.phaseShift*0.7)

			reqs := int64(math.Round(prof.baseReq * trafficFactor))
			tokens := int64(math.Round(prof.baseTokens * trafficFactor))
			cost := math.Round(prof.baseCost*trafficFactor*100) / 100
			latency := math.Round(prof.baseLatency*latencyWave*10) / 10

			res, err := stmt.ExecContext(ctx, dateStr, prof.name, reqs, tokens, cost, latency)
			if err != nil {
				return 0, fmt.Errorf("insert seed row (%s, %s): %w", dateStr, prof.name, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return 0, fmt.Errorf("seed rows affected: %w", err)
			}
			inserted += int(n)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit seed tx: %w", err)
	}

	return inserted, nil
}

// ListServices returns the distinct sorted service names present in daily_usage.
func (s *Store) ListServices(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT DISTINCT service FROM daily_usage ORDER BY service ASC")
	if err != nil {
		return nil, fmt.Errorf("list services: %w", err)
	}
	defer func() { _ = rows.Close() }()

	services := []string{}
	for rows.Next() {
		var svc string
		if err := rows.Scan(&svc); err != nil {
			return nil, fmt.Errorf("scan service: %w", err)
		}
		services = append(services, svc)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate services: %w", err)
	}
	return services, nil
}

// QueryMetric returns daily time-series data points for a whitelisted metric and filter.
func (s *Store) QueryMetric(ctx context.Context, metricKey string, filter metrics.QueryFilter) ([]metrics.DataPoint, error) {
	aggExpr, ok := metricAggregations[metricKey]
	if !ok {
		return nil, fmt.Errorf("%w: %s", metrics.ErrUnknownMetric, metricKey)
	}

	service := strings.TrimSpace(filter.Service)
	if service == "" {
		service = "all"
	}
	groupBy := strings.ToLower(strings.TrimSpace(filter.GroupBy))
	if groupBy == "" {
		groupBy = metrics.GroupByTotal
	}
	if groupBy != metrics.GroupByTotal && groupBy != metrics.GroupByService {
		return nil, fmt.Errorf("%w: group_by must be %q or %q", metrics.ErrInvalidFilter, metrics.GroupByTotal, metrics.GroupByService)
	}

	var maxDate string
	if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(date), '') FROM daily_usage").Scan(&maxDate); err != nil {
		return nil, fmt.Errorf("lookup latest date: %w", err)
	}
	if maxDate == "" {
		return []metrics.DataPoint{}, nil
	}

	maxDateParsed, err := time.Parse("2006-01-02", maxDate)
	if err != nil {
		return nil, fmt.Errorf("parse latest date %q: %w", maxDate, err)
	}
	days := filter.Days
	if days <= 0 {
		days = 7
	}
	cutoffDate := maxDateParsed.AddDate(0, 0, -(days - 1)).Format("2006-01-02")

	var (
		query string
		args  []any
	)
	switch {
	case service == "all" && groupBy == metrics.GroupByTotal:
		query = fmt.Sprintf(`
			SELECT date, 'all' AS service, %s AS value
			FROM daily_usage
			WHERE date >= ?
			GROUP BY date
			ORDER BY date ASC`, aggExpr)
		args = []any{cutoffDate}
	case service == "all" && groupBy == metrics.GroupByService:
		query = fmt.Sprintf(`
			SELECT date, service, %s AS value
			FROM daily_usage
			WHERE date >= ?
			GROUP BY date, service
			ORDER BY date ASC, service ASC`, aggExpr)
		args = []any{cutoffDate}
	default:
		query = fmt.Sprintf(`
			SELECT date, service, %s AS value
			FROM daily_usage
			WHERE date >= ? AND service = ?
			GROUP BY date, service
			ORDER BY date ASC`, aggExpr)
		args = []any{cutoffDate, service}
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query metric %q: %w", metricKey, err)
	}
	defer func() { _ = rows.Close() }()

	points := []metrics.DataPoint{}
	for rows.Next() {
		var dp metrics.DataPoint
		if err := rows.Scan(&dp.Date, &dp.Service, &dp.Value); err != nil {
			return nil, fmt.Errorf("scan data point: %w", err)
		}
		points = append(points, dp)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate data points: %w", err)
	}
	return points, nil
}
