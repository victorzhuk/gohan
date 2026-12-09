package gohan

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func subflowChargeTokens(ctx context.Context, tokens int) {
	if ledger, ok := chains.LimitsStateFrom(ctx); ok {
		ledger.Charge(types.Usage{InputTokens: tokens}, types.Pricing{})
	}
}

func TestTokenBudgetSubflowScenarios(t *testing.T) {
	t.Run("limits.token-budget-tree", func(t *testing.T) {
		s := subflowBuild(t, func(l *types.RunLimits) { l.MaxTotalTokens = 1000 })

		var childALedger, childBLedger *chains.LimitsState
		var childAEntries, childBEntries int
		childA := FlowFunc[subflowIn, subflowOut]("child_a", func(ctx context.Context, _ subflowIn) (subflowOut, error) {
			childAEntries++
			childALedger, _ = chains.LimitsStateFrom(ctx)
			subflowChargeTokens(ctx, 400)
			return subflowOut{}, nil
		}, AllowAnonymousFlow())
		childB := FlowFunc[subflowIn, subflowOut]("child_b", func(ctx context.Context, _ subflowIn) (subflowOut, error) {
			childBEntries++
			childBLedger, _ = chains.LimitsStateFrom(ctx)
			subflowChargeTokens(ctx, 400)
			return subflowOut{}, nil
		}, AllowAnonymousFlow())

		toolA, err := s.FlowAsTool("child_a", childA, WithDescription("child a"), WithChildEffect(types.ReadOnly))
		if err != nil {
			t.Fatalf("child a as tool: %v", err)
		}
		toolB, err := s.FlowAsTool("child_b", childB, WithDescription("child b"), WithChildEffect(types.ReadOnly))
		if err != nil {
			t.Fatalf("child b as tool: %v", err)
		}

		parentLedger := chains.NewLimitsState()
		ctx := chains.WithLimitsState(subflowParentCtx(0, "run-parent"), parentLedger)
		parentLedger.Charge(types.Usage{InputTokens: 400}, types.Pricing{})

		if _, err := toolA.Call(ctx, nil); err != nil {
			t.Fatalf("child a call: %v", err)
		}
		_, err = toolB.Call(ctx, nil)
		var over *types.LimitExceededError
		if !errors.As(err, &over) || over.Limit != "MaxTotalTokens" {
			t.Fatalf("child b err = %v, want *LimitExceededError{Limit: MaxTotalTokens}", err)
		}
		if over.Value != 1200 {
			t.Fatalf("abort value = %g, want the tree total 1200", over.Value)
		}
		if got := parentLedger.Tokens(); got != 400 {
			t.Fatalf("parent tokens = %d, want its own charge 400", got)
		}
		if got := parentLedger.TreeTokens(); got != 1200 {
			t.Fatalf("tree tokens = %d, want 1200", got)
		}
		for name, ledger := range map[string]*chains.LimitsState{"child a": childALedger, "child b": childBLedger} {
			if ledger == nil {
				t.Fatalf("%s ran without a ledger", name)
			}
			if got := ledger.Tokens(); got != 400 {
				t.Fatalf("%s tokens = %d, want its own charge 400", name, got)
			}
			if got := ledger.TreeTokens(); got != 1200 {
				t.Fatalf("%s tree tokens = %d, want the shared tree 1200", name, got)
			}
		}
		if childAEntries != 1 || childBEntries != 1 {
			t.Fatalf("child entries a=%d b=%d, want one each", childAEntries, childBEntries)
		}

		_, err = toolA.Call(ctx, nil)
		if !errors.As(err, &over) || over.Limit != "MaxTotalTokens" {
			t.Fatalf("third call err = %v, want *LimitExceededError{Limit: MaxTotalTokens}", err)
		}
		if over.Value != 1200 {
			t.Fatalf("third abort value = %g, want the tree total 1200", over.Value)
		}
		if childAEntries != 1 {
			t.Fatalf("child a entries = %d, want the refused call to stop at the boundary", childAEntries)
		}
	})

	t.Run("bare child explicit cost cap with token-only context", func(t *testing.T) {
		s := subflowBuild(t, func(l *types.RunLimits) {
			l.MaxCost = 500
			l.MaxTotalTokens = 1000
		})
		var childLedger *chains.LimitsState
		child := FlowFunc[subflowIn, subflowOut]("child", func(ctx context.Context, _ subflowIn) (subflowOut, error) {
			childLedger, _ = chains.LimitsStateFrom(ctx)
			childLedger.Charge(types.Usage{InputTokens: 600}, types.Pricing{Input: 1})
			return subflowOut{}, nil
		}, AllowAnonymousFlow())
		tool, err := s.FlowAsTool("child", child, WithDescription("child"), WithChildEffect(types.ReadOnly))
		if err != nil {
			t.Fatalf("child as tool: %v", err)
		}
		parentLedger := chains.NewLimitsState()
		ctx := chains.WithLimitsState(subflowParentCtx(0, "run-parent"), parentLedger)
		_, err = tool.Call(ctx, nil)
		var over *types.LimitExceededError
		if !errors.As(err, &over) || over.Limit != "MaxCost" {
			t.Fatalf("child err = %v, want *LimitExceededError{Limit: MaxCost}", err)
		}
		if over.Value != 600 {
			t.Fatalf("abort value = %g, want the child spend 600", over.Value)
		}
		if childLedger == nil {
			t.Fatal("child ran without a ledger")
		}
		if got := childLedger.Cost(); got != 600 {
			t.Fatalf("child cost = %g, want its own spend 600", got)
		}
		if got := childLedger.Tokens(); got != 600 {
			t.Fatalf("child tokens = %d, want 600", got)
		}
		if got := parentLedger.TreeCost(); got != 600 {
			t.Fatalf("tree cost = %g, want the settled child spend 600", got)
		}
	})
}

// spendFaultRuns wraps the memory runs store with fault slots the
// suspension tests flip: the spend write and the row transition fail
// independently, and rows the boundary started stay addressable by id.
type spendFaultRuns struct {
	stores.Runs
	mem        *stores.MemoryRuns
	spendErr   error
	suspendErr error

	mu      sync.Mutex
	started []string
}

func newSpendFaultRuns() *spendFaultRuns {
	mem := stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
			p, ok := types.PrincipalFrom(ctx)
			return types.RunInfo{Principal: p}, ok
		}),
	)
	return &spendFaultRuns{Runs: mem, mem: mem}
}

func (r *spendFaultRuns) Start(ctx context.Context, row stores.Run, ttl time.Duration) (stores.Lease, error) {
	lease, err := r.mem.Start(ctx, row, ttl)
	if err == nil {
		r.mu.Lock()
		r.started = append(r.started, row.RunID)
		r.mu.Unlock()
	}
	return lease, err
}

func (r *spendFaultRuns) RecordSpend(ctx context.Context, l stores.Lease, cost float64, tokens int64) error {
	if r.spendErr != nil {
		return r.spendErr
	}
	return r.mem.RecordSpend(ctx, l, cost, tokens)
}

func (r *spendFaultRuns) Suspend(ctx context.Context, l stores.Lease, t types.ResumeToken) error {
	if r.suspendErr != nil {
		return r.suspendErr
	}
	return r.mem.Suspend(ctx, l, t)
}

func (r *spendFaultRuns) row(t *testing.T) stores.Run {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.started) != 1 {
		t.Fatalf("boundary started %d rows, want the one child row", len(r.started))
	}
	row, err := r.mem.ByID(context.Background(), r.started[0])
	if err != nil {
		t.Fatalf("read child row: %v", err)
	}
	return row
}

var (
	errSpendBoom   = errors.New("spend store refuses")
	errSuspendBoom = errors.New("suspend store refuses")
)

// suspendingFlow is an opaque child whose Invoke returns the raw
// suspension signal, so the boundary alone governs what crosses.
type suspendingFlow struct{}

func (suspendingFlow) Invoke(ctx context.Context, _ subflowIn) (subflowOut, error) {
	subflowChargeTokens(ctx, 100)
	return subflowOut{}, &types.SuspendError{Token: types.ResumeToken("tok-child"), Reason: types.AwaitingInput}
}

func (suspendingFlow) Resume(context.Context, types.ResumeToken, stores.ResumeInput) (subflowOut, error) {
	return subflowOut{}, nil
}

func suspendingChild() Flow[subflowIn, subflowOut] {
	return suspendingFlow{}
}

func TestTokenBudgetSuspensionPersistence(t *testing.T) {
	call := func(t *testing.T, fr *spendFaultRuns) (error, stores.Run) {
		t.Helper()
		s, err := testBuild(WithStores(stores.Stores{Runs: fr}), WithLimits("parent", subflowLimits(nil)))
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		tool, err := s.FlowAsTool("child", suspendingChild(), WithDescription("child flow"), WithChildEffect(types.ReadOnly))
		if err != nil {
			t.Fatalf("flow as tool: %v", err)
		}
		_, callErr := tool.Call(subflowParentCtx(0, "run-parent"), nil)
		return callErr, fr.row(t)
	}

	t.Run("healthy store returns the resumable token", func(t *testing.T) {
		err, row := call(t, newSpendFaultRuns())
		var susp *types.SuspendError
		if !errors.As(err, &susp) || susp.Token == "" {
			t.Fatalf("call err = %v, want *SuspendError with token", err)
		}
		if row.State != stores.Suspended {
			t.Fatalf("child row state = %v, want suspended", row.State)
		}
		if row.Tokens != 100 {
			t.Fatalf("child row tokens = %d, want the charged 100", row.Tokens)
		}
	})

	t.Run("failed spend write refuses the suspension signal", func(t *testing.T) {
		fr := newSpendFaultRuns()
		fr.spendErr = errSpendBoom
		err, row := call(t, fr)
		var susp *types.SuspendError
		if errors.As(err, &susp) {
			t.Fatalf("call err = %v: a resumable token crossed with the spend write failed", err)
		}
		if !errors.Is(err, errSpendBoom) {
			t.Fatalf("call err = %v, want the spend store cause", err)
		}
		if row.State != stores.Suspended {
			t.Fatalf("child row state = %v, want the recorded suspension", row.State)
		}
	})

	t.Run("failed suspend transition refuses the suspension signal", func(t *testing.T) {
		fr := newSpendFaultRuns()
		fr.suspendErr = errSuspendBoom
		err, row := call(t, fr)
		var susp *types.SuspendError
		if errors.As(err, &susp) {
			t.Fatalf("call err = %v: a resumable token crossed with the store transition failed", err)
		}
		if !errors.Is(err, errSuspendBoom) {
			t.Fatalf("call err = %v, want the suspend store cause", err)
		}
		if row.State != stores.Running {
			t.Fatalf("child row state = %v, want the failed transition left open", row.State)
		}
	})
}
