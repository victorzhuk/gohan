package chains

import (
	"context"
	"errors"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestChainLimits(t *testing.T) {
	limits := func(maxCost float64) types.RunLimits {
		return types.RunLimits{MaxTurns: 10, MaxToolCalls: 10, MaxCost: maxCost, MaxWallClock: time.Minute, SoftRatio: 0.8}
	}
	pending := types.Pricing{Input: 0.04}

	t.Run("limits.hard-cost-abort", func(t *testing.T) {
		st := NewLimitsState()
		if _, err := st.ChargeModelCall(limits(0.05), time.Now()); err != nil {
			t.Fatalf("first call within budget: %v", err)
		}
		st.Charge(types.Usage{InputTokens: 2}, pending)
		if err := st.AfterCharge(limits(0.05)); err == nil {
			t.Fatal("AfterCharge passed a hard cost overrun")
		}
		var over *types.LimitExceededError
		_, err := st.ChargeModelCall(limits(0.05), time.Now())
		if !errors.As(err, &over) || over.Limit != "MaxCost" {
			t.Fatalf("second call err = %v, want abort before the next model call", err)
		}
		if st.Cost() != 0.08 {
			t.Fatalf("cost = %v, want 0.08", st.Cost())
		}
		warns := st.Warnings()
		if len(warns) != 1 || warns[0].Limit != "MaxCost" || math.Abs(warns[0].Ratio-0.08/0.05) > 1e-9 {
			t.Fatalf("warnings = %+v, want one MaxCost warning at the soft ratio", warns)
		}
	})

	t.Run("limits.cost-accumulates", func(t *testing.T) {
		st := NewLimitsState()
		for range 2 {
			if _, err := st.ChargeModelCall(limits(0.10), time.Now()); err != nil {
				t.Fatalf("call within budget: %v", err)
			}
			st.Charge(types.Usage{InputTokens: 1}, pending)
		}
		st.Charge(types.Usage{InputTokens: 1}, pending)
		var over *types.LimitExceededError
		_, err := st.ChargeModelCall(limits(0.10), time.Now())
		if !errors.As(err, &over) || over.Limit != "MaxCost" {
			t.Fatalf("third spend err = %v, want *LimitExceededError{Limit: MaxCost}", err)
		}
		if st.Cost() != 0.12 {
			t.Fatalf("cost = %v, want 0.12", st.Cost())
		}
		// Row 25 owns the root projection: Done.Cost on the root run must
		// equal this sum once the tree accounting lands.
	})

	t.Run("limits.token-budget-warning-scope", func(t *testing.T) {
		bounded := limits(10)
		bounded.MaxTotalTokens = 1000
		prices := types.Pricing{Input: 0.01}
		st := NewLimitsState()
		if _, err := st.ChargeModelCall(bounded, time.Now()); err != nil {
			t.Fatalf("call within budget: %v", err)
		}
		st.Charge(types.Usage{InputTokens: 800}, prices)
		if err := st.AfterCharge(bounded); err != nil {
			t.Fatalf("AfterCharge at the soft ratios = %v, want the spend to pass", err)
		}
		st.Charge(types.Usage{InputTokens: 100}, prices)
		if err := st.AfterCharge(bounded); err != nil {
			t.Fatalf("AfterCharge past the ratios = %v, want the spend under both bounds to pass", err)
		}
		warns := st.Warnings()
		if len(warns) != 2 || warns[0].Limit != "MaxCost" || warns[1].Limit != "MaxTotalTokens" {
			t.Fatalf("warnings = %+v, want one MaxCost then one MaxTotalTokens warning", warns)
		}
		if warns[0].Ratio != 0.8 || warns[1].Ratio != 0.8 {
			t.Fatalf("ratios = %v and %v, want 0.8 on both limits", warns[0].Ratio, warns[1].Ratio)
		}
		sib := st.Branch()
		sib.Charge(types.Usage{InputTokens: 150}, prices)
		err := sib.AfterCharge(bounded)
		over, ok := errors.AsType[*types.LimitExceededError](err)
		if !ok || over.Limit != "MaxCost" {
			t.Fatalf("sibling AfterCharge = %v, want the MaxCost abort to keep priority", err)
		}
		sibWarns := sib.Warnings()
		if len(sibWarns) != 2 || sibWarns[0].Limit != "MaxCost" || sibWarns[1].Limit != "MaxTotalTokens" {
			t.Fatalf("sibling warnings = %+v, want its own MaxCost then MaxTotalTokens warning", sibWarns)
		}
		if sibWarns[0].Ratio != 1.05 || sibWarns[1].Ratio != 1.05 {
			t.Fatalf("sibling ratios = %v and %v, want 1.05 on both limits", sibWarns[0].Ratio, sibWarns[1].Ratio)
		}
		if got := st.SubtreeTokens(); got != 1050 {
			t.Fatalf("parent subtree tokens = %d, want 1050 with the pre-branch spend", got)
		}
		if got := sib.SubtreeTokens(); got != 150 {
			t.Fatalf("sibling subtree tokens = %d, want only its own 150", got)
		}
		if got := st.Warnings(); len(got) != 2 {
			t.Fatalf("parent warnings = %+v, want the first two only", got)
		}
	})

	t.Run("context carries one ledger per run", func(t *testing.T) {
		if _, ok := LimitsStateFrom(context.Background()); ok {
			t.Fatal("LimitsStateFrom reports ok on a bare context")
		}
		st := NewLimitsState()
		ctx := WithLimitsState(context.Background(), st)
		got, ok := LimitsStateFrom(ctx)
		if !ok || got != st {
			t.Fatalf("LimitsStateFrom = %v, %v; want the set ledger", got, ok)
		}
	})

	t.Run("snapshot reports counters without mutating them", func(t *testing.T) {
		st := NewLimitsState()
		if _, err := st.ChargeModelCall(limits(0.10), time.Now()); err != nil {
			t.Fatalf("spend: %v", err)
		}
		st.Charge(types.Usage{InputTokens: 1}, pending)
		before := st.Snapshot()
		if before.Cost != 0.04 || before.Turns != 1 || len(before.Warnings) != 0 {
			t.Fatalf("snapshot = %+v, want one turn at 0.04 and no warnings", before)
		}
		if _, err := st.ChargeModelCall(limits(0.10), time.Now()); err != nil {
			t.Fatalf("second spend: %v", err)
		}
		st.Charge(types.Usage{InputTokens: 1}, pending)
		after := st.Snapshot()
		if after.Cost != 0.08 || after.Turns != 2 {
			t.Fatalf("second snapshot = %+v, want two turns at 0.08", after)
		}
		before.Warnings = append(before.Warnings, types.LimitWarning{Limit: "MaxCost"})
		if len(st.Snapshot().Warnings) != 0 {
			t.Fatal("mutating a snapshot's warnings reached the ledger")
		}
		sib := st.Branch()
		sib.Charge(types.Usage{InputTokens: 1}, pending)
		snap := st.Snapshot()
		if snap.Cost != 0.08 || snap.Tokens != 2 {
			t.Fatalf("snapshot own counters = %v/%d, want 0.08/2", snap.Cost, snap.Tokens)
		}
		if snap.TreeCost != 0.12 || snap.TreeTokens != 3 {
			t.Fatalf("snapshot tree pair = %v/%d, want 0.12/3", snap.TreeCost, snap.TreeTokens)
		}
	})

	t.Run("limits.resumed-child-charges-parent-cost", func(t *testing.T) {
		parent := NewLimitsStateSeeded(0.08, WithSeedTokens(2))
		child := parent.ResumeBranch(0.04, 1)
		child.Charge(types.Usage{InputTokens: 1}, pending)
		if got := parent.TreeCost(); math.Abs(got-0.12) > 1e-9 {
			t.Fatalf("parent tree cost = %v, want 0.12 with the resumed child's charge", got)
		}
		if got := child.TreeCost(); math.Abs(got-0.12) > 1e-9 {
			t.Fatalf("child tree cost = %v, want the shared parent tree 0.12", got)
		}
		if got := child.Cost(); math.Abs(got-0.08) > 1e-9 {
			t.Fatalf("child cost = %v, want its recorded 0.04 seed plus the new 0.04 charge", got)
		}
		_, err := parent.ChargeModelCall(limits(0.10), time.Now())
		over, ok := errors.AsType[*types.LimitExceededError](err)
		if !ok || over.Limit != "MaxCost" || math.Abs(over.Value-0.12) > 1e-9 {
			t.Fatalf("parent admission err = %v, want *LimitExceededError{Limit: MaxCost, Value: 0.12}", err)
		}
	})

	t.Run("resumed branch rows keep the seed once", func(t *testing.T) {
		prices := types.Pricing{Input: 0.01}
		root := NewLimitsStateSeeded(9, WithSeedTokens(900))
		mid := root.ResumeBranch(6, 600)
		leaf := mid.ResumeBranch(3, 350)
		grand := mid.Branch()
		grand.Charge(types.Usage{InputTokens: 100}, prices)
		leaf.Charge(types.Usage{InputTokens: 50}, prices)

		if got := leaf.RowTokens(); got != 400 {
			t.Fatalf("leaf row tokens = %d, want its seed plus the new charge 400", got)
		}
		if got := mid.RowTokens(); got != 750 {
			t.Fatalf("mid row tokens = %d, want its seed plus new descendant spend 750, not the doubled history", got)
		}
		if got := mid.SubtreeTokens(); got != 750 {
			t.Fatalf("mid subtree tokens = %d, want 750", got)
		}
		if got := root.RowTokens(); got != 1050 {
			t.Fatalf("root row tokens = %d, want the shared tree 1050", got)
		}
		if got := root.SubtreeTokens(); got != 1050 {
			t.Fatalf("root subtree tokens = %d, want the tree total 1050", got)
		}
		if got := leaf.Cost(); got != 3.5 {
			t.Fatalf("leaf cost = %v, want its recorded spend plus the new charge 3.5", got)
		}
		if got := mid.SubtreeCost(); got != 7.5 {
			t.Fatalf("mid subtree cost = %v, want its seed plus new descendant spend 7.5, not the doubled seed", got)
		}
		if got := root.SubtreeCost(); got != 10.5 {
			t.Fatalf("root subtree cost = %v, want the shared total 10.5 without the doubled seed", got)
		}
		for name, st := range map[string]*LimitsState{"leaf": leaf, "mid": mid, "grand": grand} {
			if got, want := st.Snapshot().TreeTokens, st.TreeTokens(); got != want || want != 1050 {
				t.Fatalf("%s snapshot %d vs enforcement %d, want the shared tree 1050", name, got, want)
			}
		}
	})

	t.Run("a lineage read never sees a resumed branch before its seed", func(t *testing.T) {
		const (
			rounds   = 400
			seedTok  = int64(100)
			floorTok = int64(50)
		)
		var (
			current atomic.Pointer[LimitsState]
			wg      sync.WaitGroup
		)
		stop := make(chan struct{})
		readers := runtime.GOMAXPROCS(0)
		if readers > 6 {
			readers = 6
		}
		if readers < 2 {
			readers = 2
		}
		wg.Add(readers)
		for range readers {
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
					}
					st := current.Load()
					if st == nil {
						continue
					}
					if got := st.SubtreeTokens(); got < floorTok {
						t.Errorf("lineage read %d below the floor %d: a child total was read before its seed landed", got, floorTok)
						return
					}
				}
			}()
		}
		for range rounds {
			parent := NewLimitsState()
			parent.Charge(types.Usage{InputTokens: 50}, pending)
			current.Store(parent)
			parent.ResumeBranch(0, seedTok)
		}
		close(stop)
		wg.Wait()
	})

	t.Run("branches started concurrently share one tree spend", func(t *testing.T) {
		hub := NewLimitsState()
		hub.Charge(types.Usage{InputTokens: 1}, pending)
		const n = 8
		branches := make([]*LimitsState, n)
		var wg sync.WaitGroup
		wg.Add(n)
		for i := range branches {
			go func(i int) {
				defer wg.Done()
				branches[i] = hub.Branch()
			}(i)
		}
		wg.Wait()
		for _, b := range branches {
			b.charge(types.Usage{InputTokens: 1}, pending)
		}
		for i, b := range branches {
			if got := b.TreeCost(); got != float64(n+1)*pending.Input {
				t.Fatalf("branch %d tree cost = %v, want %v", i, got, float64(n+1)*pending.Input)
			}
		}
		if got := hub.SubtreeCost(); got != float64(n+1)*pending.Input {
			t.Fatalf("hub subtree cost = %v, want %v with the pre-branch spend", got, float64(n+1)*pending.Input)
		}
		if got := hub.SubtreeTokens(); got != int64(n+1) {
			t.Fatalf("hub subtree tokens = %d, want %d", got, n+1)
		}
		if got := branches[0].SubtreeCost(); got != pending.Input {
			t.Fatalf("branch subtree cost = %v, want only its own %v", got, pending.Input)
		}
	})

	t.Run("soft ratio does not abort", func(t *testing.T) {
		st := NewLimitsState()
		if _, err := st.ChargeModelCall(limits(1.0), time.Now()); err != nil {
			t.Fatalf("err = %v, want a spend under MaxCost to pass", err)
		}
		st.Charge(types.Usage{InputTokens: 20}, pending)
		if err := st.AfterCharge(limits(1.0)); err != nil {
			t.Fatalf("AfterCharge = %v, want a spend at the soft ratio to pass", err)
		}
		warns := st.Warnings()
		if len(warns) != 1 || warns[0].Ratio != 0.8 {
			t.Fatalf("warnings = %+v, want one warning at ratio 0.8", warns)
		}
	})

	t.Run("a zero soft ratio emits no warning", func(t *testing.T) {
		st := NewLimitsState()
		quiet := limits(1.0)
		quiet.SoftRatio = 0
		if _, err := st.ChargeModelCall(quiet, time.Now()); err != nil {
			t.Fatalf("call within budget: %v", err)
		}
		st.Charge(types.Usage{InputTokens: 1}, pending)
		if err := st.AfterCharge(quiet); err != nil {
			t.Fatalf("AfterCharge = %v, want a spend under MaxCost to pass", err)
		}
		if warns := st.Warnings(); len(warns) != 0 {
			t.Fatalf("warnings = %+v, want none at SoftRatio 0", warns)
		}
	})
}

// TestWallClockMonotonic pins the MaxWallClock budget to elapsed
// monotonic time: the comparisons in ChargeModelCall and WallClockLeft
// read now.Sub(s.start) with both endpoints from time.Now(), so store
// timestamps and system wall-clock steps cannot move it.
func TestWallClockMonotonic(t *testing.T) {
	limits := types.RunLimits{MaxTurns: 5, MaxToolCalls: 5, MaxWallClock: time.Second}

	// The injected store clock is the only outside time the run sees;
	// each subtest steps it like the scenario steps the wall clock.
	clock := time.Now()
	runStore := stores.NewMemoryRuns(stores.WithMemoryRunClock(func() time.Time { return clock }))
	if _, err := runStore.Start(context.Background(), stores.Run{RunID: "run-wcm", SessionID: "s-wcm"}, time.Minute); err != nil {
		t.Fatalf("start run: %v", err)
	}

	t.Run("limits.wall-clock-monotonic", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// The wall clock steps back an hour and the store clock
			// follows it; the budget still expires after the bound of
			// elapsed time.
			clock = time.Now().Add(-time.Hour).Round(0)
			st := NewLimitsState()
			if _, err := st.ChargeModelCall(limits, time.Now()); err != nil {
				t.Fatalf("first call within budget: %v", err)
			}
			time.Sleep(2 * limits.MaxWallClock)
			_, err := st.ChargeModelCall(limits, time.Now())
			if !isWallClock(err) {
				t.Fatalf("err = %v, want *LimitExceededError{Limit: MaxWallClock}", err)
			}
		})
	})

	t.Run("a store clock jump does not trip the budget", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// An hour of store-clock jumps lands before the budget is
			// read; the limit compares two time.Now() readings only,
			// so the jump cannot spend it.
			clock = time.Now().Add(time.Hour)
			st := NewLimitsState()
			if _, err := st.ChargeModelCall(limits, time.Now()); err != nil {
				t.Fatalf("err = %v, want the store clock jump to leave the budget untouched", err)
			}
		})
	})

	t.Run("elapsed time past the bound trips the budget", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			clock = time.Now().Add(-time.Hour).Round(0)
			st := NewLimitsState()
			if _, err := st.ChargeModelCall(limits, time.Now()); err != nil {
				t.Fatalf("first call within budget: %v", err)
			}
			time.Sleep(2 * limits.MaxWallClock)
			_, err := st.WallClockLeft(limits, time.Now())
			if !isWallClock(err) {
				t.Fatalf("err = %v, want *LimitExceededError{Limit: MaxWallClock}", err)
			}
		})
	})
}

// isWallClock reports whether err aborts the run on an expired
// MaxWallClock budget.
func isWallClock(err error) bool {
	var over *types.LimitExceededError
	return errors.As(err, &over) && over.Limit == "MaxWallClock"
}

type recordingTelemetry struct {
	records []struct {
		name  string
		value float64
		attrs []types.Attr
	}
}

func (t *recordingTelemetry) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (t *recordingTelemetry) Count(context.Context, string, int64, ...types.Attr) {}

func (t *recordingTelemetry) Record(_ context.Context, name string, v float64, attrs ...types.Attr) {
	t.records = append(t.records, struct {
		name  string
		value float64
		attrs []types.Attr
	}{name, v, attrs})
}

func TestCostPerRunMetric(t *testing.T) {
	pending := types.Pricing{Input: 0.04}
	tel := &recordingTelemetry{}
	st := NewLimitsState(WithCostTelemetry(tel))
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{
		Flow:     "chat",
		CostTags: types.CostTags{Feature: "search", Environment: "prod", CostCenter: "cc-9"},
	})
	st.Charge(types.Usage{InputTokens: 2}, pending)
	st.RecordCost(ctx)
	if len(tel.records) != 1 {
		t.Fatalf("got %d records, want 1", len(tel.records))
	}
	rec := tel.records[0]
	if rec.name != metricCostPerRun {
		t.Errorf("metric = %s, want %s", rec.name, metricCostPerRun)
	}
	if diff := rec.value - 0.08; diff < -1e-9 || diff > 1e-9 {
		t.Errorf("value = %v, want 0.08", rec.value)
	}
	var sawFlow bool
	for _, a := range rec.attrs {
		if a.Key == types.KeyFlow && a.Value == "chat" {
			sawFlow = true
			continue
		}
		t.Errorf("emission carries unexpected attribute %+v", a)
	}
	if !sawFlow {
		t.Error("emission carries no flow label")
	}

	// Repeat calls at an unchanged cumulative cost emit nothing.
	st.RecordCost(ctx)
	if len(tel.records) != 1 {
		t.Fatalf("got %d records after a repeat record, want 1", len(tel.records))
	}

	// Without telemetry the ledger emits nothing.
	silent := NewLimitsState()
	silent.Charge(types.Usage{InputTokens: 1}, pending)
	silent.RecordCost(ctx)
	if len(tel.records) != 1 {
		t.Fatalf("got %d records, want the silent ledger to emit none", len(tel.records))
	}
}

func TestUsageCost(t *testing.T) {
	usage := types.Usage{
		InputTokens:       12,
		CachedInputTokens: 6,
		CacheWriteTokens:  4,
		OutputTokens:      20,
		SandboxSeconds:    1.5,
		ProviderToolCalls: map[string]int{"search": 2, "fetch": 1},
	}

	t.Run("tokens price per token", func(t *testing.T) {
		p := types.Pricing{Input: 0.001, CachedInput: 0.0002, CacheWrite: 0.0015, Output: 0.002}
		want := 12*p.Input + 6*p.CachedInput + 4*p.CacheWrite + 20*p.Output
		if got := UsageCost(usage, p); math.Abs(got-want) > 1e-9 {
			t.Fatalf("UsageCost = %v, want %v", got, want)
		}
	})

	t.Run("socialized cache writes price at CachedInput", func(t *testing.T) {
		p := types.Pricing{CachedInput: 0.0002, CacheWrite: 0.5, SocializeCacheWrites: true}
		if got := UsageCost(types.Usage{CacheWriteTokens: 4}, p); math.Abs(got-4*p.CachedInput) > 1e-9 {
			t.Fatalf("UsageCost = %v, want %v", got, 4*p.CachedInput)
		}
	})

	t.Run("sandbox seconds price at SandboxSecond", func(t *testing.T) {
		if got := UsageCost(types.Usage{SandboxSeconds: 1.5}, types.Pricing{SandboxSecond: 0.01}); math.Abs(got-0.015) > 1e-9 {
			t.Fatalf("UsageCost = %v, want 0.015", got)
		}
	})

	t.Run("provider calls price per name", func(t *testing.T) {
		p := types.Pricing{ProviderCall: map[string]float64{"search": 0.03, "fetch": 0.05}}
		want := 2*0.03 + 1*0.05
		if got := UsageCost(types.Usage{ProviderToolCalls: map[string]int{"search": 2, "fetch": 1}}, p); math.Abs(got-want) > 1e-9 {
			t.Fatalf("UsageCost = %v, want %v", got, want)
		}
	})

	t.Run("Charge adds the same cost to the ledger", func(t *testing.T) {
		p := types.Pricing{
			Input:         0.001,
			CachedInput:   0.0002,
			CacheWrite:    0.0015,
			Output:        0.002,
			SandboxSecond: 0.01,
			ProviderCall:  map[string]float64{"search": 0.03, "fetch": 0.05},
		}
		st := NewLimitsState()
		st.Charge(usage, p)
		if math.Abs(st.Cost()-UsageCost(usage, p)) > 1e-9 {
			t.Fatalf("Cost() = %v, want %v", st.Cost(), UsageCost(usage, p))
		}
	})
}
