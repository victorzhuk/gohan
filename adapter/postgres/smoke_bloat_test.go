package postgres_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/victorzhuk/gohan/adapter/postgres"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/testkit/storetest"
)

const (
	bloatWorkers     = 8
	bloatSmokeCycles = 1_000
)

func newBloatDB(t *testing.T, schema string) *postgres.DB {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(dsn(t))
	if err != nil {
		t.Fatalf("parse pool config: %v", err)
	}
	cfg.MaxConns = bloatWorkers
	// The fixture measures dead tuples and reserve p99, not durability.
	cfg.ConnConfig.RuntimeParams["synchronous_commit"] = "off"
	return newDB(t, schema, postgres.WithPool(cfg))
}

// TestBloatSmoke checks the reserve/complete path in short runs. Its name
// intentionally carries no scenario ID because the qualifying bound needs
// the full soak lane.
func TestBloatSmoke(t *testing.T) {
	t.Run("bloat-smoke", func(t *testing.T) {
		db := newBloatDB(t, fmt.Sprintf("bloat_smoke_%d", time.Now().UnixNano()))
		cycles := bloatSmokeCycles
		bound := int64(2*cycles + 64)
		// The smoke finishes before autovacuum's first naptime, so it cannot
		// hold the soak dead-tuple bound.
		storetest.Bloat(t, bloatHarness(db, false, bound), cycles, 500*time.Millisecond, bound)
	})
}

func bloatHarness(db *postgres.DB, autovacuumDisabled bool, deadTupleBound int64) storetest.BloatHarness {
	return func(ctx context.Context, cycles int) (storetest.BloatResult, error) {
		if err := configureBloatAutovacuum(ctx, db, autovacuumDisabled); err != nil {
			return storetest.BloatResult{}, err
		}
		j := postgres.NewJournal(db)
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		perWorker := make([][]time.Duration, bloatWorkers)
		var firstErr error
		var once sync.Once
		var wg sync.WaitGroup
		wg.Add(bloatWorkers)
		for w := range bloatWorkers {
			w := w
			go func() {
				defer wg.Done()
				share := make([]time.Duration, 0, cycles/bloatWorkers+1)
				for i := w; i < cycles; i += bloatWorkers {
					// Each cycle uses its own session: the partial index on
					// (session_id) WHERE state = 0 keeps one entry per
					// completed cycle, and with a single shared session every
					// per-cycle lookup walks that whole dead range, so the run
					// costs quadratic time instead of measuring bloat.
					k := types.CallKey{SessionID: fmt.Sprintf("bloat-%d", i), CallID: fmt.Sprintf("c%d", i)}
					start := time.Now()
					if _, _, err := j.Reserve(ctx, k, "tool", "fp", json.RawMessage(`{}`)); err != nil {
						once.Do(func() {
							firstErr = err
							cancel()
						})
						return
					}
					share = append(share, time.Since(start))
					if err := j.Complete(ctx, k, types.ToolResult{ID: k.CallID}); err != nil {
						once.Do(func() {
							firstErr = err
							cancel()
						})
						return
					}
				}
				perWorker[w] = share
			}()
		}
		wg.Wait()
		if firstErr != nil {
			return storetest.BloatResult{}, firstErr
		}
		lat := make([]time.Duration, 0, cycles)
		for _, share := range perWorker {
			lat = append(lat, share...)
		}
		if len(lat) != cycles {
			return storetest.BloatResult{}, fmt.Errorf("successful cycles = %d, want %d", len(lat), cycles)
		}
		sort.Slice(lat, func(a, b int) bool { return lat[a] < lat[b] })
		var stored int
		if err := db.Pool().QueryRow(ctx, `SELECT count(*) FROM journal_record`).Scan(&stored); err != nil {
			return storetest.BloatResult{}, err
		}
		if stored != cycles {
			return storetest.BloatResult{}, fmt.Errorf("journal rows = %d, want %d", stored, cycles)
		}
		dead, err := bloatDeadTuples(ctx, db)
		if err != nil {
			return storetest.BloatResult{}, err
		}
		if !autovacuumDisabled && dead > deadTupleBound {
			dead, err = drainBloatDeadTuples(ctx, db, dead, deadTupleBound)
			if err != nil {
				return storetest.BloatResult{}, err
			}
		}
		return storetest.BloatResult{Cycles: cycles, P99Latency: lat[(len(lat)*99)/100], DeadTuples: dead}, nil
	}
}

func bloatDeadTuples(ctx context.Context, db *postgres.DB) (int64, error) {
	var dead int64
	err := db.Pool().QueryRow(ctx, `SELECT coalesce(sum(s.n_dead_tup), 0) FROM pg_stat_user_tables s WHERE s.schemaname = $1 AND (s.relname = 'journal_record' OR s.relid IN (SELECT i.inhrelid FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhparent JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = 'journal_record'))`, db.Schema()).Scan(&dead)
	return dead, err
}

// drainBloatDeadTuples polls until dead tuples fall to bound or two
// autovacuum naptimes pass. A fast run can finish inside one naptime, before
// autovacuum clears the dead tuples.
func drainBloatDeadTuples(ctx context.Context, db *postgres.DB, dead, bound int64) (int64, error) {
	var naptime int
	if err := db.Pool().QueryRow(ctx, `SELECT setting::int FROM pg_settings WHERE name = 'autovacuum_naptime'`).Scan(&naptime); err != nil {
		return 0, err
	}
	deadline := time.NewTimer(2 * time.Duration(naptime) * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for dead > bound {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-deadline.C:
			return dead, nil
		case <-ticker.C:
		}
		var err error
		dead, err = bloatDeadTuples(ctx, db)
		if err != nil {
			return 0, err
		}
	}
	return dead, nil
}

func configureBloatAutovacuum(ctx context.Context, db *postgres.DB, disabled bool) error {
	var setting string
	if err := db.Pool().QueryRow(ctx, `SELECT setting FROM pg_settings WHERE name = 'autovacuum'`).Scan(&setting); err != nil {
		return err
	}
	if setting != "on" {
		return fmt.Errorf("autovacuum = %q, want on", setting)
	}
	rows, err := db.Pool().Query(ctx, `
SELECT c.relname
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relkind = 'r'
  AND c.relname LIKE 'journal\_record\_p%'
ORDER BY c.relname`, db.Schema())
	if err != nil {
		return err
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		tables = append(tables, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(tables) == 0 {
		return fmt.Errorf("schema %s has no journal_record tables", db.Schema())
	}
	if disabled {
		for _, name := range tables {
			qualified := pgx.Identifier{db.Schema(), name}.Sanitize()
			if _, err := db.Pool().Exec(ctx, `ALTER TABLE `+qualified+` SET (autovacuum_enabled = false)`); err != nil {
				return fmt.Errorf("disable autovacuum on %s: %w", name, err)
			}
		}
		var active int
		if err := db.Pool().QueryRow(ctx, `
SELECT count(*)
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relkind = 'r'
  AND c.relname LIKE 'journal\_record\_p%'
  AND NOT coalesce(c.reloptions, '{}') @> ARRAY['autovacuum_enabled=false']`, db.Schema()).Scan(&active); err != nil {
			return err
		}
		if active != 0 {
			return fmt.Errorf("journal_record tables with autovacuum enabled = %d, want 0", active)
		}
	}
	return nil
}
