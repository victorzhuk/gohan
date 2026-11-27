package chains

import (
	"context"
	"sync"

	"github.com/victorzhuk/gohan/core/types"
)

type limitsStateKey struct{}

// WithLimitsState returns a context that carries one run's ledger. The
// invocation factory sets it once per run; a preset never captures one.
func WithLimitsState(ctx context.Context, st *LimitsState) context.Context {
	return context.WithValue(ctx, limitsStateKey{}, st)
}

// LimitsStateFrom reports the ledger the context carries, if any.
func LimitsStateFrom(ctx context.Context) (*LimitsState, bool) {
	st, ok := ctx.Value(limitsStateKey{}).(*LimitsState)
	if !ok || st == nil {
		return nil, false
	}
	return st, true
}

type runLimitsKey struct{}
type treeGateKey struct{}

// WithRunLimits carries the flow's resolved run limits and, when the
// context carries no tree gate yet, installs one sized by
// MaxParallelChildren. The first installer in a run tree sizes the gate;
// sub-flow contexts inherit it, so overlapping waves share one admission
// cap while each run keeps its own resolved values.
func WithRunLimits(ctx context.Context, l types.RunLimits) context.Context {
	ctx = context.WithValue(ctx, runLimitsKey{}, l)
	if l.MaxParallelChildren > 0 {
		if _, ok := TreeGateFrom(ctx); !ok {
			ctx = WithTreeGate(ctx, NewTreeGate(l.MaxParallelChildren))
		}
	}
	return ctx
}

// RunLimitsFrom reports the resolved run limits the context carries, if
// any. Limit middleware prefers it over its configured argument and a
// fan-out wave reads its default cap from it; absent, both fall back to
// what they were given, so standalone use keeps its configured behavior.
func RunLimitsFrom(ctx context.Context) (types.RunLimits, bool) {
	l, ok := ctx.Value(runLimitsKey{}).(types.RunLimits)
	return l, ok
}

// TreeGate admits simultaneous children across one run tree. Overlapping
// waves in the same tree share the gate, so the tree's
// MaxParallelChildren bounds the total running children, not each wave.
type TreeGate struct {
	sem chan struct{}
}

// NewTreeGate returns a gate that admits capacity children at once.
func NewTreeGate(capacity int) *TreeGate {
	if capacity < 1 {
		capacity = 1
	}
	return &TreeGate{sem: make(chan struct{}, capacity)}
}

// Capacity reports how many children the gate admits at once.
func (g *TreeGate) Capacity() int { return cap(g.sem) }

// WithTreeGate carries the run tree's admission gate in ctx.
func WithTreeGate(ctx context.Context, g *TreeGate) context.Context {
	return context.WithValue(ctx, treeGateKey{}, g)
}

// TreeGateFrom reports the gate the context carries, if any.
func TreeGateFrom(ctx context.Context) (*TreeGate, bool) {
	g, ok := ctx.Value(treeGateKey{}).(*TreeGate)
	if !ok || g == nil {
		return nil, false
	}
	return g, true
}

// Acquire holds one child slot, blocking until a slot frees or ctx ends.
// The caller releases the slot with Release when its child finishes, so
// cancellation never leaks a slot.
func (g *TreeGate) Acquire(ctx context.Context) bool {
	select {
	case g.sem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

// Release frees one child slot.
func (g *TreeGate) Release() { <-g.sem }

// Attempt is the per-call record of the profile serving a model call's
// current attempt. The limit step settles the call's usage at the recorded
// profile's pricing and marks the record metered; the fallback records each
// endpoint it tries; the hedge records the winner and reads the mark so an
// attempt a limit step already settled is never charged again.
type Attempt struct {
	mu      sync.Mutex
	profile types.ModelProfile
	served  bool
	metered bool
}

// NewAttempt returns an empty record.
func NewAttempt() *Attempt { return &Attempt{} }

type attemptKey struct{}

// WithAttempt carries the call's attempt record in ctx.
func WithAttempt(ctx context.Context, a *Attempt) context.Context {
	return context.WithValue(ctx, attemptKey{}, a)
}

// attemptCarrier is a context that carries an attempt record without a
// context value of its own. A step that fuses the record with the rest of
// its per-call state answers the lookup here, so the record costs no
// separate context allocation.
type attemptCarrier interface {
	AttemptRecord() *Attempt
}

// AttemptFrom reports the attempt record the context carries, if any.
func AttemptFrom(ctx context.Context) (*Attempt, bool) {
	if a, ok := ctx.Value(attemptKey{}).(*Attempt); ok && a != nil {
		return a, true
	}
	if c, ok := ctx.(attemptCarrier); ok {
		if a := c.AttemptRecord(); a != nil {
			return a, true
		}
	}
	return nil, false
}

// Serve records the profile now serving the call's current attempt.
func (a *Attempt) Serve(p types.ModelProfile) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.profile = p
	a.served = true
}

// Served reports the serving profile; ok is false before the first Serve.
func (a *Attempt) Served() (types.ModelProfile, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.profile, a.served
}

// Meter marks the record: a limit step settled this attempt's forwarded
// usage.
func (a *Attempt) Meter() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.metered = true
}

// Metered reports whether a limit step settled the attempt.
func (a *Attempt) Metered() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.metered
}
