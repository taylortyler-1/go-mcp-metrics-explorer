package store

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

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
	defer stmt.Close()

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
