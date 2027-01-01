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
	return newDB(t, schema, postgres.WithPool(cfg))
}

// TestBloatSmoke checks the reserve/complete path in short runs. Its name
// intentionally carries no scenario ID because the qualifying bound needs
// the full soak lane.
func TestBloatSmoke(t *testing.T) {
	t.Run("bloat-smoke", func(t *testing.T) {
		db := newBloatDB(t, fmt.Sprintf("bloat_smoke_%d", time.Now().UnixNano()))
		cycles := bloatSmokeCycles
		// The smoke finishes before autovacuum's first naptime, so it cannot
		// hold the soak dead-tuple bound.
		storetest.Bloat(t, bloatHarness(db, false), cycles, 500*time.Millisecond, int64(2*cycles+64))
	})
}

func bloatHarness(db *postgres.DB, autovacuumDisabled bool) storetest.BloatHarness {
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
					k := types.CallKey{SessionID: "bloat", CallID: fmt.Sprintf("c%d", i)}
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
		if err := db.Pool().QueryRow(ctx, `SELECT count(*) FROM journal_record WHERE session_id = 'bloat'`).Scan(&stored); err != nil {
			return storetest.BloatResult{}, err
		}
		if stored != cycles {
			return storetest.BloatResult{}, fmt.Errorf("journal rows = %d, want %d", stored, cycles)
		}
		var dead int64
		if err := db.Pool().QueryRow(ctx, `SELECT coalesce(sum(s.n_dead_tup), 0) FROM pg_stat_user_tables s WHERE s.schemaname = $1 AND (s.relname = 'journal_record' OR s.relid IN (SELECT i.inhrelid FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhparent JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = 'journal_record'))`, db.Schema()).Scan(&dead); err != nil {
			return storetest.BloatResult{}, err
		}
		return storetest.BloatResult{Cycles: cycles, P99Latency: lat[(len(lat)*99)/100], DeadTuples: dead}, nil
	}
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
