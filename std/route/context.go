package route

import (
	"context"
	"sync"

	"github.com/victorzhuk/gohan/core/types"
)

type attemptBreakerKey struct{}
type probeLedgerKey struct{}
type targetKey struct{}

// WithAttemptBreaker installs the endpoint breaker an attempt consults when
// it enters the provider. The endpoint pipeline installs it per candidate;
// the admission gate consumes it with AllowProbe and releases the held
// probe with ReleaseProbe.
func WithAttemptBreaker(ctx context.Context, b *Breaker) context.Context {
	return context.WithValue(ctx, attemptBreakerKey{}, b)
}

// AttemptBreakerFrom reports the breaker the attempt carries, if any. ok is
// false when the context carries no breaker or a nil one.
func AttemptBreakerFrom(ctx context.Context) (*Breaker, bool) {
	b, ok := ctx.Value(attemptBreakerKey{}).(*Breaker)
	return b, ok && b != nil
}

// WithTarget pins the call to one endpoint by profile name: a hedge
// secondary has already chosen its endpoint, so the fallback skips the
// candidate ordering.
func WithTarget(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, targetKey{}, name)
}

// TargetFrom reports the endpoint name the call is pinned to, if any.
func TargetFrom(ctx context.Context) (string, bool) {
	name, ok := ctx.Value(targetKey{}).(string)
	return name, ok && name != ""
}

// ProbeLedger carries one candidate's probe settlement from the attempt
// gate back to the Fallback. The gate resolves an owned probe outcome
// under the breaker lock before the error item reaches the fallback, so
// the fallback records it no second time, and a later refusal inside the
// same attempt surfaces the genuine provider failure instead of the
// refusal. The successor gate also marks the ledger with the model that
// entered the provider after its grants, so a reroute lands on the
// successor: the Fallback keeps the candidate's attribution until that
// mark.
type ProbeLedger struct {
	mu      sync.Mutex
	err     error
	settled bool
	served  types.Model
}

// SettleProbeOutcome marks the candidate's half-open probe outcome
// resolved. A nil err resolves a successful probe.
func (l *ProbeLedger) SettleProbeOutcome(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.err = err
	l.settled = true
}

// outcome reports the settled genuine outcome. Read-only: it never
// settles.
func (l *ProbeLedger) outcome() (error, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err, l.settled
}

// MarkServed records the model that entered the provider for this
// candidate attempt. The successor gate calls it after the successor's
// slot, claim and probe are granted, so the Fallback attributes the
// candidate's outcome to the endpoint that actually served.
func (l *ProbeLedger) MarkServed(m types.Model) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.served = m
}

// ServedModel reports the model a reroute marked as serving, if any.
func (l *ProbeLedger) ServedModel() (types.Model, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.served, l.served != nil
}

// ResetOutcome clears a settled probe outcome so a refusal later in the
// attempt cannot surface it again. The reroute boundary calls it before
// the successor's gate runs: the deprecated attempt's outcome must not
// resurrect through a denied successor. History a lease already recorded
// on a breaker stays recorded.
func (l *ProbeLedger) ResetOutcome() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.err = nil
	l.settled = false
}

// WithProbeLedger installs the candidate's probe ledger for the attempt
// gate to settle.
func WithProbeLedger(ctx context.Context, l *ProbeLedger) context.Context {
	return context.WithValue(ctx, probeLedgerKey{}, l)
}

// ProbeLedgerFrom reports the candidate's probe ledger, if any.
func ProbeLedgerFrom(ctx context.Context) (*ProbeLedger, bool) {
	l, ok := ctx.Value(probeLedgerKey{}).(*ProbeLedger)
	return l, ok && l != nil
}
