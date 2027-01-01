//go:build full

package postgres_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/testkit/storetest"
)

const bloatSoakCycles = 1_000_000

// bloatDeadTupleBound holds the soak to a fraction of its cycles, so a run
// with autovacuum disabled fails once dead tuples accumulate.
func bloatDeadTupleBound(cycles int) int64 {
	return int64(cycles)/2 + 64
}

// TestBloatSoak is the dedicated non-short lane for the 1M-cycle bloat
// bounds. The short gate skips it so only a completed soak run qualifies.
func TestBloatSoak(t *testing.T) {
	if testing.Short() {
		t.Skip("bloat soak runs only in the dedicated non-short lane")
	}

	t.Run("stores.bloat-bound", func(t *testing.T) {
		db := newBloatDB(t, fmt.Sprintf("bloat_bound_%d", time.Now().UnixNano()))
		cycles := bloatSoakCycles
		bound := bloatDeadTupleBound(cycles)
		storetest.Bloat(t, bloatHarness(db, false, bound), cycles, 500*time.Millisecond, bound)
	})

	t.Run("stores.bloat-bound-strict", func(t *testing.T) {
		db := newBloatDB(t, fmt.Sprintf("bloat_strict_%d", time.Now().UnixNano()))
		cycles := bloatSoakCycles
		bound := bloatDeadTupleBound(cycles)
		res, err := bloatHarness(db, true, bound)(t.Context(), cycles)
		if err != nil {
			t.Fatalf("autovacuum-disabled control: %v", err)
		}
		if res.Cycles != cycles {
			t.Fatalf("control ran %d cycles, want %d", res.Cycles, cycles)
		}
		if res.DeadTuples <= bound {
			t.Fatalf("dead tuples = %d, want above bound %d with autovacuum disabled", res.DeadTuples, bound)
		}
	})
}
