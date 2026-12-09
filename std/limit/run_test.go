package limit

import (
	"context"
	"errors"
	"iter"
	"math"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/retry"
)

var testPricing = types.Pricing{Input: 0.01, Output: 0.02}

// spendModel returns a model func that streams one chunk carrying usage for
// cost coins of spend.
func spendModel(cost float64) types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{Usage: &types.Usage{InputTokens: int(cost / testPricing.Input)}}, nil)
		}
	}
}

func collect(seq iter.Seq2[types.ModelChunk, error]) error {
	for _, err := range seq {
		if err != nil {
			return err
		}
	}
	return nil
}

var okTool types.ToolFunc = func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
	return types.ToolResult{}, nil
}

type warnSink struct {
	mu     sync.Mutex
	events []types.Event
}

func (s *warnSink) Emit(_ context.Context, e types.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
}

func (s *warnSink) snapshot() []types.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]types.Event(nil), s.events...)
}

func TestRunLimits(t *testing.T) {
	t.Run("two independent runs each spend the full budget", func(t *testing.T) {
		mw := Limits(types.RunLimits{MaxCost: 0.03, MaxWallClock: time.Minute}, testPricing)
		for run := range 2 {
			ctx := chains.WithLimitsState(context.Background(), chains.NewLimitsState())
			err := collect(mw(spendModel(0.01))(ctx, types.ModelRequest{}))
			if err != nil {
				t.Fatalf("run %d: err = %v, want within budget", run, err)
			}
			err = collect(mw(spendModel(0.01))(ctx, types.ModelRequest{}))
			if err != nil {
				t.Fatalf("run %d: err = %v, want within budget", run, err)
			}
		}
	})

	t.Run("without a ledger the steps forward unchanged", func(t *testing.T) {
		mw := Limits(types.RunLimits{MaxCost: 0.005, MaxWallClock: time.Minute}, testPricing)
		tmw := ToolLimits(types.RunLimits{MaxToolCalls: 0, MaxWallClock: time.Minute})
		if err := collect(mw(spendModel(0.01))(context.Background(), types.ModelRequest{})); err != nil {
			t.Fatalf("model call: %v", err)
		}
		if _, err := tmw(okTool)(context.Background(), types.ToolUse{}); err != nil {
			t.Fatalf("tool call: %v", err)
		}
	})

	t.Run("provider calls share the tool total", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		l := types.RunLimits{MaxToolCalls: 2, MaxWallClock: time.Minute}
		mw := Limits(l, testPricing)
		tmw := ToolLimits(l)
		for i := range 2 {
			if err := collect(mw(spendModel(0))(ctx, types.ModelRequest{})); err != nil {
				t.Fatalf("model call %d: %v", i, err)
			}
			if _, err := tmw(okTool)(ctx, types.ToolUse{}); err != nil {
				t.Fatalf("tool call %d: %v", i, err)
			}
		}
		snap := st.Snapshot()
		if snap.ToolUses != 2 {
			t.Fatalf("toolUses = %d, want 2", snap.ToolUses)
		}
	})

	t.Run("provider tool usage charges the tool total", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		mw := Limits(types.RunLimits{MaxWallClock: time.Minute}, types.Pricing{Input: 0.01, ProviderCall: map[string]float64{"search": 0.5}})
		err := collect(mw(func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Usage: &types.Usage{InputTokens: 1, ProviderToolCalls: map[string]int{"search": 1}}}, nil)
			}
		})(ctx, types.ModelRequest{}))
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if st.Cost() != 0.51 {
			t.Fatalf("cost = %v, want 0.51", st.Cost())
		}
	})

	t.Run("wall clock overrun refuses the next model call", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			st := chains.NewLimitsState()
			ctx := chains.WithLimitsState(context.Background(), st)
			mw := Limits(types.RunLimits{MaxWallClock: time.Minute}, testPricing)
			if err := collect(mw(spendModel(0))(ctx, types.ModelRequest{})); err != nil {
				t.Fatalf("first call: %v", err)
			}
			time.Sleep(2 * time.Minute)
			err := collect(mw(spendModel(0))(ctx, types.ModelRequest{}))
			var over *types.LimitExceededError
			if !errors.As(err, &over) || over.Limit != "MaxWallClock" {
				t.Fatalf("err = %v, want *LimitExceededError{Limit: MaxWallClock}", err)
			}
		})
	})

	t.Run("a streaming call cut by the wall clock reports MaxWallClock", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			st := chains.NewLimitsState()
			ctx := chains.WithLimitsState(context.Background(), st)
			mw := Limits(types.RunLimits{MaxWallClock: time.Minute}, testPricing)
			slow := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					time.Sleep(2 * time.Minute)
					yield(types.ModelChunk{}, nil)
				}
			}
			err := collect(mw(slow)(ctx, types.ModelRequest{}))
			var over *types.LimitExceededError
			if !errors.As(err, &over) || over.Limit != "MaxWallClock" {
				t.Fatalf("err = %v, want *LimitExceededError{Limit: MaxWallClock}", err)
			}
		})
	})

	t.Run("a retry wait past the deadline returns the provider error without sleeping", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			st := chains.NewLimitsState()
			ctx := chains.WithLimitsState(context.Background(), st)
			mw := Limits(types.RunLimits{MaxWallClock: 100 * time.Millisecond}, testPricing)
			transient := &types.ModelError{Class: types.ClassTransient, Provider: "test", RetryAfter: 2 * time.Second}
			calls := 0
			model := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					calls++
					yield(types.ModelChunk{}, transient)
				}
			}
			start := time.Now()
			err := collect(mw(retry.RetryAfter()(model))(ctx, types.ModelRequest{}))
			if elapsed := time.Since(start); elapsed != 0 {
				t.Fatalf("fake elapsed = %v, want 0 (wait declined before sleeping)", elapsed)
			}
			if !errors.Is(err, transient) {
				t.Fatalf("err = %v, want the original provider error", err)
			}
			if calls != 1 {
				t.Fatalf("provider entries = %d, want 1", calls)
			}
		})
	})

	t.Run("passing MaxTurns records the counter and does not refuse", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		mw := Limits(types.RunLimits{MaxTurns: 2, MaxWallClock: time.Minute}, testPricing)
		for range 4 {
			if err := collect(mw(spendModel(0))(ctx, types.ModelRequest{})); err != nil {
				t.Fatalf("call: err = %v, want no refusal past MaxTurns", err)
			}
		}
		if snap := st.Snapshot(); snap.Turns != 4 {
			t.Fatalf("turns = %d, want 4", snap.Turns)
		}
	})

	t.Run("passing MaxToolCalls records the counter and does not refuse", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		tmw := ToolLimits(types.RunLimits{MaxToolCalls: 1, MaxWallClock: time.Minute})
		for i := range 3 {
			if _, err := tmw(okTool)(ctx, types.ToolUse{}); err != nil {
				t.Fatalf("call %d: err = %v, want no refusal past MaxToolCalls", i, err)
			}
		}
		if snap := st.Snapshot(); snap.ToolUses != 3 {
			t.Fatalf("toolUses = %d, want 3", snap.ToolUses)
		}
	})

	t.Run("a cost overrun returns a LimitExceededError", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		mw := Limits(types.RunLimits{MaxCost: 0.015, MaxWallClock: time.Minute}, testPricing)
		if err := collect(mw(spendModel(0.01))(ctx, types.ModelRequest{})); err != nil {
			t.Fatalf("first call: %v", err)
		}
		err := collect(mw(spendModel(0.01))(ctx, types.ModelRequest{}))
		var over *types.LimitExceededError
		if !errors.As(err, &over) || over.Limit != "MaxCost" {
			t.Fatalf("err = %v, want *LimitExceededError{Limit: MaxCost}", err)
		}
		if st.Cost() != 0.02 {
			t.Fatalf("cost = %v, want 0.02", st.Cost())
		}
	})

	t.Run("limits.token-budget-precheck", func(t *testing.T) {
		l := types.RunLimits{MaxTotalTokens: 1000, MaxWallClock: time.Minute}
		st := chains.NewLimitsStateSeeded(0, chains.WithSeedTokens(1200))
		ctx := chains.WithLimitsState(context.Background(), st)
		var modelEntries, toolEntries int
		model := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			modelEntries++
			return func(yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Usage: &types.Usage{InputTokens: 10}}, nil)
			}
		}
		err := collect(Limits(l, testPricing)(model)(ctx, types.ModelRequest{}))
		over, ok := errors.AsType[*types.LimitExceededError](err)
		if !ok || over.Limit != "MaxTotalTokens" || over.Value != 1200 {
			t.Fatalf("model call err = %v, want *LimitExceededError{Limit: MaxTotalTokens, Value: 1200}", err)
		}
		tool := func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			toolEntries++
			return types.ToolResult{}, nil
		}
		_, err = ToolLimits(l)(tool)(ctx, types.ToolUse{})
		over, ok = errors.AsType[*types.LimitExceededError](err)
		if !ok || over.Limit != "MaxTotalTokens" || over.Value != 1200 {
			t.Fatalf("tool call err = %v, want *LimitExceededError{Limit: MaxTotalTokens, Value: 1200}", err)
		}
		if modelEntries != 0 || toolEntries != 0 {
			t.Fatalf("entries = %d model, %d tool, want both refused before entry", modelEntries, toolEntries)
		}
	})

	t.Run("limits.token-budget-counts-cache", func(t *testing.T) {
		l := types.RunLimits{MaxTotalTokens: 1000, MaxWallClock: time.Minute}
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		model := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Usage: &types.Usage{InputTokens: 100, CachedInputTokens: 600, CacheWriteTokens: 200, OutputTokens: 150}}, nil)
			}
		}
		err := collect(Limits(l, testPricing)(model)(ctx, types.ModelRequest{}))
		over, ok := errors.AsType[*types.LimitExceededError](err)
		if !ok || over.Limit != "MaxTotalTokens" || over.Value != 1050 {
			t.Fatalf("err = %v, want *LimitExceededError{Limit: MaxTotalTokens, Value: 1050}", err)
		}
		if got := st.Tokens(); got != 1050 {
			t.Fatalf("tokens = %d, want 1050", got)
		}
	})

	t.Run("a branch under the cap on its own spend refuses at the tree total", func(t *testing.T) {
		parent := chains.NewLimitsState()
		parent.Charge(types.Usage{InputTokens: 900}, types.Pricing{})
		child := parent.Branch()
		child.Charge(types.Usage{InputTokens: 200}, types.Pricing{})
		if got := child.Tokens(); got != 200 {
			t.Fatalf("branch tokens = %d, want the local 200 below the cap", got)
		}
		if got := child.TreeTokens(); got != 1100 {
			t.Fatalf("branch tree tokens = %d, want the shared 1100 above the cap", got)
		}
		l := types.RunLimits{MaxTotalTokens: 1000, MaxWallClock: time.Minute}
		ctx := chains.WithLimitsState(context.Background(), child)
		var modelEntries, toolEntries int
		model := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			modelEntries++
			return func(yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Usage: &types.Usage{InputTokens: 10}}, nil)
			}
		}
		err := collect(Limits(l, testPricing)(model)(ctx, types.ModelRequest{}))
		over, ok := errors.AsType[*types.LimitExceededError](err)
		if !ok || over.Limit != "MaxTotalTokens" || over.Value != 1100 {
			t.Fatalf("model call err = %v, want *LimitExceededError{Limit: MaxTotalTokens, Value: 1100}", err)
		}
		tool := func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			toolEntries++
			return types.ToolResult{}, nil
		}
		_, err = ToolLimits(l)(tool)(ctx, types.ToolUse{})
		over, ok = errors.AsType[*types.LimitExceededError](err)
		if !ok || over.Limit != "MaxTotalTokens" || over.Value != 1100 {
			t.Fatalf("tool call err = %v, want *LimitExceededError{Limit: MaxTotalTokens, Value: 1100}", err)
		}
		if modelEntries != 0 || toolEntries != 0 {
			t.Fatalf("entries = %d model, %d tool, want both refused before entry", modelEntries, toolEntries)
		}
	})

	t.Run("limits.token-budget-equality", func(t *testing.T) {
		l := types.RunLimits{MaxTotalTokens: 1000, MaxWallClock: time.Minute}
		st := chains.NewLimitsStateSeeded(0, chains.WithSeedTokens(1000))
		ctx := chains.WithLimitsState(context.Background(), st)
		var toolEntries int
		tool := func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			toolEntries++
			return types.ToolResult{}, nil
		}
		if _, err := ToolLimits(l)(tool)(ctx, types.ToolUse{}); err != nil {
			t.Fatalf("tool call at the bound: %v", err)
		}
		if toolEntries != 1 {
			t.Fatalf("tool entries = %d, want the call at the bound to start", toolEntries)
		}
		model := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Usage: &types.Usage{InputTokens: 10}}, nil)
			}
		}
		err := collect(Limits(l, testPricing)(model)(ctx, types.ModelRequest{}))
		over, ok := errors.AsType[*types.LimitExceededError](err)
		if !ok || over.Limit != "MaxTotalTokens" || over.Value != 1010 {
			t.Fatalf("settlement err = %v, want *LimitExceededError{Limit: MaxTotalTokens, Value: 1010}", err)
		}
	})

	t.Run("limits.token-budget-failed-attempt", func(t *testing.T) {
		l := types.RunLimits{MaxTotalTokens: 1000, SoftRatio: 0.8, MaxWallClock: time.Minute}
		st := chains.NewLimitsState()
		sink := &warnSink{}
		ctx := types.WithSink(chains.WithLimitsState(context.Background(), st), sink)
		modelErr := &types.ModelError{Class: types.ClassPermanent, Provider: "test"}
		var entries int
		model := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			entries++
			return func(yield func(types.ModelChunk, error) bool) {
				if !yield(types.ModelChunk{Usage: &types.Usage{InputTokens: 1100}}, nil) {
					return
				}
				yield(types.ModelChunk{}, modelErr)
			}
		}
		mw := Limits(l, testPricing)
		err := collect(mw(model)(ctx, types.ModelRequest{}))
		if !errors.Is(err, modelErr) {
			t.Fatalf("err = %v, want the model's own error", err)
		}
		if over, ok := errors.AsType[*types.LimitExceededError](err); ok {
			t.Fatalf("err = %v, want no limit error on the failing attempt", over)
		}
		events := sink.snapshot()
		if len(events) != 1 {
			t.Fatalf("sink events = %v, want one warning from the settled failed charge", events)
		}
		if w, ok := events[0].(types.LimitWarning); !ok || w.Limit != "MaxTotalTokens" || w.Ratio != 1.1 {
			t.Fatalf("sink event = %#v, want LimitWarning{MaxTotalTokens, 1.1}", events[0])
		}
		if got := st.Tokens(); got != 1100 {
			t.Fatalf("tokens = %d, want the failing attempt's 1100 charged once", got)
		}
		if got := st.Cost(); got != 11 {
			t.Fatalf("cost = %v, want the failed attempt's exact 11 at the fixture pricing", got)
		}
		err = collect(mw(model)(ctx, types.ModelRequest{}))
		over, ok := errors.AsType[*types.LimitExceededError](err)
		if !ok || over.Limit != "MaxTotalTokens" || over.Value != 1100 {
			t.Fatalf("next call err = %v, want *LimitExceededError{Limit: MaxTotalTokens, Value: 1100}", err)
		}
		if entries != 1 {
			t.Fatalf("model entries = %d, want the refusal to precede the next charge", entries)
		}
	})

	t.Run("a token warning reaches the run sink once", func(t *testing.T) {
		l := types.RunLimits{MaxTotalTokens: 1000, SoftRatio: 0.8, MaxWallClock: time.Minute}
		st := chains.NewLimitsState()
		sink := &warnSink{}
		ctx := types.WithSink(chains.WithLimitsState(context.Background(), st), sink)
		mw := Limits(l, testPricing)
		model := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Usage: &types.Usage{InputTokens: 800}}, nil)
			}
		}
		for range 2 {
			if err := collect(mw(model)(ctx, types.ModelRequest{})); err != nil {
				t.Fatalf("call: %v", err)
			}
			model = func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					yield(types.ModelChunk{Usage: &types.Usage{InputTokens: 1}}, nil)
				}
			}
		}
		events := sink.snapshot()
		if len(events) != 1 {
			t.Fatalf("sink events = %v, want one warning", events)
		}
		w, ok := events[0].(types.LimitWarning)
		if !ok || w.Limit != "MaxTotalTokens" || w.Ratio != 0.8 {
			t.Fatalf("sink event = %#v, want LimitWarning{MaxTotalTokens, 0.8}", events[0])
		}
	})

	t.Run("the driver reserves against the context ledger and a refused batch spends nothing", func(t *testing.T) {
		ctx := chains.WithLimitsState(context.Background(), chains.NewLimitsState())
		st, ok := chains.LimitsStateFrom(ctx)
		if !ok {
			t.Fatal("context carries no ledger")
		}
		l := types.RunLimits{MaxToolCalls: 1, MaxWallClock: time.Minute}
		_, refund, err := st.ReserveBatch(ctx, l, 2)
		if !errors.Is(err, types.ErrBatchOverrun) {
			t.Fatalf("err = %v, want ErrBatchOverrun", err)
		}
		refund()
		if got := st.Snapshot().ToolUses; got != 0 {
			t.Fatalf("toolUses = %d, want 0 after refused reservation", got)
		}
		tmw := ToolLimits(l)
		if _, err := tmw(okTool)(ctx, types.ToolUse{}); err != nil {
			t.Fatalf("call inside remaining budget: %v", err)
		}
	})

	t.Run("an accepted batch reserves once and its calls charge nothing more", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		l := types.RunLimits{MaxToolCalls: 3, MaxWallClock: time.Minute}
		batchCtx, refund, err := st.ReserveBatch(ctx, l, 2)
		if err != nil {
			t.Fatalf("ReserveBatch: %v", err)
		}
		tmw := ToolLimits(l)
		for i := range 2 {
			if _, err := tmw(okTool)(batchCtx, types.ToolUse{}); err != nil {
				t.Fatalf("batch call %d: %v", i, err)
			}
		}
		if got := st.Snapshot().ToolUses; got != 2 {
			t.Fatalf("toolUses = %d, want 2 (reserved once)", got)
		}
		refund()
	})

	t.Run("releasing a refused batch after partial execution refunds spent slots", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		l := types.RunLimits{MaxToolCalls: 3, MaxWallClock: time.Minute}
		batchCtx, refund, err := st.ReserveBatch(ctx, l, 3)
		if err != nil {
			t.Fatalf("ReserveBatch: %v", err)
		}
		tmw := ToolLimits(l)
		if _, err := tmw(okTool)(batchCtx, types.ToolUse{}); err != nil {
			t.Fatalf("first batch call: %v", err)
		}
		refund()
		if got := st.Snapshot().ToolUses; got != 0 {
			t.Fatalf("toolUses = %d, want 0 after refund", got)
		}
	})

	t.Run("limits.wall-clock", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			st := chains.NewLimitsState()
			ctx := chains.WithLimitsState(context.Background(), st)
			l := types.RunLimits{MaxWallClock: time.Minute}
			tmw := ToolLimits(l)
			var toolCtx context.Context
			slow := types.ToolFunc(func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
				toolCtx = ctx
				time.Sleep(2 * time.Minute)
				return types.ToolResult{}, context.DeadlineExceeded
			})
			_, err := tmw(slow)(ctx, types.ToolUse{})
			var over *types.LimitExceededError
			if !errors.As(err, &over) || over.Limit != "MaxWallClock" {
				t.Fatalf("err = %v, want *LimitExceededError{Limit: MaxWallClock}", err)
			}
			if toolCtx == nil || !errors.Is(toolCtx.Err(), context.DeadlineExceeded) {
				t.Fatalf("tool ctx = %v, want cancelled by the wall clock", toolCtx)
			}
		})
	})

	t.Run("concurrent independent ledgers never share counters", func(t *testing.T) {
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				st := chains.NewLimitsState()
				ctx := chains.WithLimitsState(context.Background(), st)
				tmw := ToolLimits(types.RunLimits{MaxToolCalls: 5, MaxWallClock: time.Minute})
				for range 3 {
					if _, err := tmw(okTool)(ctx, types.ToolUse{}); err != nil {
						t.Errorf("call: %v", err)
						return
					}
				}
				if snap := st.Snapshot(); snap.ToolUses != 3 {
					t.Errorf("toolUses = %d, want 3", snap.ToolUses)
				}
			}()
		}
		wg.Wait()
	})
}

// TestRunLimitsSettlement pins the charge points of the shipped policy:
// the usage a model invocation consumed is charged exactly once on every
// exit — the stream's end, a model error, a consumer break, a caller
// cancel — and a cache-marked request prices the served prefix at the
// cached rate.
func TestRunLimitsSettlement(t *testing.T) {
	mark := func(hit bool, tokens int) types.ModelRequest {
		return chains.Mark(types.ModelRequest{}, chains.Outcome{Hit: hit, Tokens: tokens})
	}
	stream := func(chunks ...types.ModelChunk) types.ModelFunc {
		return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				for _, c := range chunks {
					if !yield(c, nil) {
						return
					}
				}
			}
		}
	}
	expensive := stream(types.ModelChunk{Kind: types.DeltaText, Delta: "x", Usage: &types.Usage{InputTokens: 6}})

	t.Run("a cache hit charges the served prefix at the cached rate", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		p := types.Pricing{Input: 1, CachedInput: 0.1, CacheWrite: 2}
		mw := Limits(types.RunLimits{MaxCost: 100, MaxWallClock: time.Minute}, p)
		if err := collect(mw(expensive)(ctx, mark(true, 4))); err != nil {
			t.Fatalf("call: %v", err)
		}
		// 6 uncached input tokens at 1 coin plus 4 served tokens at 0.1;
		// the same 10 tokens at the full input price would charge 10.
		if got := st.Cost(); math.Abs(got-6.4) > 1e-9 {
			t.Fatalf("cost = %v, want 6.4, the cached rate", got)
		}
	})

	t.Run("a repopulating miss charges the written prefix at the write rate", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		p := types.Pricing{Input: 1, CachedInput: 0.1, CacheWrite: 2}
		mw := Limits(types.RunLimits{MaxCost: 100, MaxWallClock: time.Minute}, p)
		if err := collect(mw(expensive)(ctx, mark(false, 4))); err != nil {
			t.Fatalf("call: %v", err)
		}
		if got := st.Cost(); math.Abs(got-14) > 1e-9 {
			t.Fatalf("cost = %v, want 14, the cache-write rate", got)
		}
	})

	t.Run("a model error charges the usage consumed before it once", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		mw := Limits(types.RunLimits{MaxWallClock: time.Minute}, testPricing)
		next := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "a", Usage: &types.Usage{InputTokens: 2}}, nil)
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "b", Usage: &types.Usage{InputTokens: 3}}, nil)
				yield(types.ModelChunk{}, errors.New("provider dropped"))
			}
		}
		err := collect(mw(next)(ctx, types.ModelRequest{}))
		if err == nil || err.Error() != "provider dropped" {
			t.Fatalf("err = %v, want the provider error", err)
		}
		// Usage is cumulative per invocation: the last reported total is
		// the consumed spend, charged once.
		if got := st.Cost(); got != 3*testPricing.Input {
			t.Fatalf("cost = %v, want %v, the consumed usage charged once", got, 3*testPricing.Input)
		}
	})

	t.Run("a consumer break charges the usage consumed before it once", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		mw := Limits(types.RunLimits{MaxWallClock: time.Minute}, testPricing)
		var breaks int
		next := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				if !yield(types.ModelChunk{Kind: types.DeltaText, Delta: "a", Usage: &types.Usage{InputTokens: 2}}, nil) {
					return
				}
				if !yield(types.ModelChunk{Kind: types.DeltaText, Delta: "b", Usage: &types.Usage{InputTokens: 4}}, nil) {
					breaks++
					return
				}
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "never"}, nil)
			}
		}
		for chunk, err := range mw(next)(ctx, types.ModelRequest{}) {
			if err != nil {
				t.Fatalf("stream: %v", err)
			}
			if chunk.Delta == "b" {
				break
			}
		}
		if breaks != 1 {
			t.Fatalf("the inner stream saw %d breaks, want 1", breaks)
		}
		if got := st.Cost(); got != 4*testPricing.Input {
			t.Fatalf("cost = %v, want %v, the consumed chunks charged once", got, 4*testPricing.Input)
		}
	})

	t.Run("a caller cancel reports the caller's error and still charges", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx, cancel := context.WithCancel(chains.WithLimitsState(context.Background(), st))
		defer cancel()
		mw := Limits(types.RunLimits{MaxWallClock: time.Hour}, testPricing)
		next := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				if !yield(types.ModelChunk{Kind: types.DeltaText, Delta: "a", Usage: &types.Usage{InputTokens: 1}}, nil) {
					return
				}
				<-ctx.Done()
				yield(types.ModelChunk{}, ctx.Err())
			}
		}
		var err error
		for chunk, cerr := range mw(next)(ctx, types.ModelRequest{}) {
			if cerr != nil {
				err = cerr
				break
			}
			if chunk.Delta == "a" {
				cancel()
			}
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want the caller's context error", err)
		}
		var over *types.LimitExceededError
		if errors.As(err, &over) && over.Limit == "MaxWallClock" {
			t.Fatalf("err = %v, want no MaxWallClock mislabel on a caller cancel", err)
		}
		if got := st.Cost(); got != testPricing.Input {
			t.Fatalf("cost = %v, want the consumed chunk charged once", got)
		}
	})

	t.Run("a tree cost past MaxCost refuses the tool before it executes", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		st.Charge(types.Usage{InputTokens: 2}, types.Pricing{Input: 1})
		var executed bool
		tmw := ToolLimits(types.RunLimits{MaxCost: 1.0, MaxWallClock: time.Minute})
		_, err := tmw(func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			executed = true
			return types.ToolResult{}, nil
		})(ctx, types.ToolUse{})
		var over *types.LimitExceededError
		if !errors.As(err, &over) || over.Limit != "MaxCost" {
			t.Fatalf("err = %v, want *LimitExceededError{Limit: MaxCost}", err)
		}
		if executed {
			t.Fatal("the tool ran past the tree's MaxCost")
		}
	})

	t.Run("fallback inside the step charges once per chunk and twice over two chunks", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		mw := Limits(types.RunLimits{MaxCost: 1.0, MaxWallClock: time.Minute}, testPricing)
		// The fallback runs inside the limit step: endpoint A fails
		// before the first chunk, endpoint B serves the message, and
		// only B's chunk crosses the limit boundary.
		attempts := 0
		next := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				attempts += 2
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "x", Usage: &types.Usage{InputTokens: 1}}, nil)
			}
		}
		if err := collect(mw(next)(ctx, types.ModelRequest{})); err != nil {
			t.Fatalf("first chunk: %v", err)
		}
		if attempts != 2 {
			t.Fatalf("attempts = %d, want two endpoints per message", attempts)
		}
		if got := st.Cost(); got != testPricing.Input {
			t.Fatalf("cost = %v, want one charge of %v", got, testPricing.Input)
		}
		if err := collect(mw(next)(ctx, types.ModelRequest{})); err != nil {
			t.Fatalf("second chunk: %v", err)
		}
		if attempts != 4 {
			t.Fatalf("attempts = %d, want two endpoints per message", attempts)
		}
		if got := st.Cost(); got != 2*testPricing.Input {
			t.Fatalf("cost = %v, want %v over two chunks", got, 2*testPricing.Input)
		}
	})

	t.Run("a call that never reported usage settles nothing", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		mw := Limits(types.RunLimits{MaxWallClock: time.Minute}, testPricing)
		modelErr := errors.New("provider refused")
		next := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{}, modelErr)
			}
		}
		if err := collect(mw(next)(ctx, mark(true, 100))); !errors.Is(err, modelErr) {
			t.Fatalf("err = %v, want the model's own error", err)
		}
		if got := st.Tokens(); got != 0 {
			t.Fatalf("tokens = %d, want 0; the mark never invents spend for a call that reported no usage", got)
		}
		if got := st.Cost(); got != 0 {
			t.Fatalf("cost = %v, want 0", got)
		}
		if err := collect(mw(expensive)(ctx, types.ModelRequest{})); err != nil {
			t.Fatalf("next call: %v", err)
		}
		if got := st.Cost(); got != 6*testPricing.Input {
			t.Fatalf("cost = %v, want only the next call's %v", got, 6*testPricing.Input)
		}
	})
}

// TestLimitsServedPricing pins the served-endpoint settlement: when the
// call's context carries an attempt record a fallback published, the
// usage settles at the serving profile's pricing, not the configured
// value.
func TestLimitsServedPricing(t *testing.T) {
	t.Run("settles-at-the-served-profiles-price", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		mw := Limits(types.RunLimits{MaxWallClock: time.Minute}, types.Pricing{})
		inner := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				if a, ok := chains.AttemptFrom(ctx); ok {
					a.Serve(types.ModelProfile{Pricing: types.Pricing{Input: 2}})
				}
				yield(types.ModelChunk{Usage: &types.Usage{InputTokens: 10}}, nil)
			}
		}
		if err := collect(mw(inner)(ctx, types.ModelRequest{})); err != nil {
			t.Fatalf("err = %v", err)
		}
		if got := st.Cost(); got != 20 {
			t.Fatalf("cost = %v, want the served profile's 20", got)
		}
	})

	t.Run("marks-its-record-metered", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		mw := Limits(types.RunLimits{MaxWallClock: time.Minute}, testPricing)
		inner := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				a, ok := chains.AttemptFrom(ctx)
				if !ok {
					t.Error("inner model ran with no attempt record")
					return
				}
				if !a.Metered() {
					t.Error("the limit step left the record unmetered")
				}
				yield(types.ModelChunk{Usage: &types.Usage{InputTokens: 1}}, nil)
			}
		}
		if err := collect(mw(inner)(ctx, types.ModelRequest{})); err != nil {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("repeated-lookups-share-one-metered-record", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		mw := Limits(types.RunLimits{MaxWallClock: time.Minute}, types.Pricing{})
		inner := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				a1, ok := chains.AttemptFrom(ctx)
				if !ok {
					t.Error("inner model ran with no attempt record")
					return
				}
				a2, ok := chains.AttemptFrom(ctx)
				if !ok || a1 != a2 {
					t.Error("repeated lookup answered a different record")
				}
				if !a1.Metered() {
					t.Error("the materialized record was not metered")
				}
				a1.Serve(types.ModelProfile{Pricing: types.Pricing{Input: 3}})
				yield(types.ModelChunk{Usage: &types.Usage{InputTokens: 1}}, nil)
			}
		}
		if err := collect(mw(inner)(ctx, types.ModelRequest{})); err != nil {
			t.Fatalf("err = %v", err)
		}
		if got := st.Cost(); got != 3 {
			t.Fatalf("cost = %v, want the materialized record's 3", got)
		}
	})

	t.Run("wrapped-context-preserves-the-record", func(t *testing.T) {
		st := chains.NewLimitsState()
		served := chains.NewAttempt()
		served.Serve(types.ModelProfile{Pricing: types.Pricing{Input: 2}})
		ctx := wrappedContext{chains.WithAttempt(chains.WithLimitsState(context.Background(), st), served)}
		mw := Limits(types.RunLimits{MaxWallClock: time.Minute}, types.Pricing{})
		inner := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				a, ok := chains.AttemptFrom(ctx)
				if !ok || a != served {
					t.Error("the limit step did not reuse the inherited record")
				}
				yield(types.ModelChunk{Usage: &types.Usage{InputTokens: 10}}, nil)
			}
		}
		if err := collect(mw(inner)(ctx, types.ModelRequest{})); err != nil {
			t.Fatalf("err = %v", err)
		}
		if got := st.Cost(); got != 20 {
			t.Fatalf("cost = %v, want the inherited record's 20", got)
		}
		if a, ok := chains.AttemptFrom(chains.WithAttempt(context.Background(), nil)); ok {
			t.Fatalf("nil record: AttemptFrom = (%v, %t), want absent", a, ok)
		}
		fresh := chains.NewAttempt()
		if a, ok := chains.AttemptFrom(wrappedContext{chains.WithAttempt(context.Background(), fresh)}); !ok || a != fresh {
			t.Fatalf("override: AttemptFrom = (%v, %t), want the WithAttempt record", a, ok)
		}
	})
}

// wrappedContext is a foreign context wrapper: nothing about it knows the
// attempt key, so a record attached beneath it stays visible only when the
// lookup runs through Context.Value.
type wrappedContext struct{ context.Context }

// terminalErrorModel streams one chunk carrying usage together with the
// error, the shape a provider adapter reports a measured failure with.
func terminalErrorModel(tokens int, err error) types.ModelFunc {
	return func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{Usage: &types.Usage{InputTokens: tokens}}, err)
		}
	}
}

// TestTerminalErrorChunkSettlement pins the measured usage a provider
// attaches to its terminal error chunk: the run's limit step settles that
// usage once when the failing attempt surfaces, and the provider's own
// error stays the surfaced verdict. A retry or a failover keeps a
// discarded attempt's chunk away from the step; those pass-throughs are
// pinned in the retry and route packages.
func TestTerminalErrorChunkSettlement(t *testing.T) {
	limits := types.RunLimits{MaxTotalTokens: 1000, MaxWallClock: time.Minute}
	st := chains.NewLimitsState()
	ctx := chains.WithLimitsState(context.Background(), st)
	modelErr := &types.ModelError{Class: types.ClassPermanent, Provider: "openai"}
	err := collect(Limits(limits, testPricing)(terminalErrorModel(1100, modelErr))(ctx, types.ModelRequest{}))
	if !errors.Is(err, modelErr) {
		t.Fatalf("err = %v, want the provider's own error", err)
	}
	if got := st.Tokens(); got != 1100 {
		t.Fatalf("tokens = %d, want the terminal chunk's 1100 charged once", got)
	}
}
