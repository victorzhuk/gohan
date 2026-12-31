package route

import (
	"context"
	"errors"
	"iter"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/retry"
)

// ChainFunc builds one endpoint's inner pipeline — retry, then limiter, then
// the adapter — as a ModelFunc bound to that endpoint.
type ChainFunc func(types.Model) types.ModelFunc

// FallbackConfig holds the callbacks a Fallback reports to.
type FallbackConfig struct {
	// Served is called once, with the endpoint whose call completed. It is
	// the charging point: run charging (RunLimits) reads the usage off this
	// endpoint's call.
	Served func(types.Model)

	// selfGated marks the endpoint chain as running its own admission gate
	// once per provider invocation.
	selfGated bool
}

// FallbackOption configures a Fallback.
type FallbackOption func(*FallbackConfig)

// WithServed sets the callback invoked with the endpoint that served the
// call; its usage is the usage to charge.
func WithServed(fn func(types.Model)) FallbackOption {
	return func(c *FallbackConfig) { c.Served = fn }
}

// SelfGatedChain marks the per-endpoint chain as running its own admission
// gate: it acquires the attempt's slot and the breaker's grant once per
// provider invocation through the handles the pipeline installs, and
// resolves the probe outcome through the candidate's ProbeLedger. The
// Fallback then only orders candidates and records outcomes: it acquires
// nothing, and a pinned candidate's closed-only breaker admission happens
// inside the gate, after the slot.
//
// Without the option the Fallback gates the chain itself: it acquires one
// grant per candidate before the chain runs — closed-only for a pinned
// candidate — and settles or releases it at the candidate's exit. In a
// hedged call's coordination context it also claims the candidate's
// endpoint for its branch first, and the claim keeps until the candidate's
// iterator exits; an endpoint the other branch holds live skips without a
// recorded failure.
func SelfGatedChain() FallbackOption {
	return func(c *FallbackConfig) { c.selfGated = true }
}

// Fallback fails a model call over to the next endpoint of the router's
// strategy order, running it through the chain each candidate endpoint gets.
// Frozen: no spec declares the shape.
//
// Fallback wraps the retry middleware in each endpoint's chain: a transient
// error is retried on the same endpoint first (the retry policy), and only
// an exhausted retry surfaces here. A rate-limited error never retries on
// the same endpoint, so it fails over at once. ClassAuth, ClassPermanent and
// ClassContentPolicy never fail over; ClassVersionDrift does.
//
// Failover happens before the first chunk only: once any endpoint has
// emitted a chunk, an error surfaces and no further endpoint is tried, at
// most once per chunk stream.
//
// A chain built by SelfGated runs its own admission gate once per provider
// invocation. Any other chain is gated by the Fallback: it acquires the
// candidate's breaker grant before the chain runs — closed-only for a
// pinned candidate — and settles or releases it at the candidate's exit.
// An admission refusal — the half-open probe held, a limiter denying the
// attempt's slot, or the pinned endpoint not closed — records no failure
// and hands the call to the next candidate before the first chunk; after
// the first chunk every error surfaces. An outcome an owned probe already
// resolved is recorded no second time, and a refusal arriving after that
// resolution surfaces the genuine provider failure, never the refusal.
// A reroute whose successor the gate admitted attributes its outcome and
// charging to the successor; a successor refused before its provider
// keeps the candidate's attribution.
// A call the consumer stops mid-stream charges the endpoint but records
// no success.
func Fallback(r *Router, chain ChainFunc, opts ...FallbackOption) types.ModelFunc {
	var cfg FallbackConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	selfGated := cfg.selfGated
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			var candidates []types.Model
			if name, pinned := TargetFrom(ctx); pinned {
				m, ok := r.endpoint(name)
				if !ok {
					yield(types.ModelChunk{}, &types.ModelError{
						Class: types.ClassTransient,
						Code:  "unknown_target",
					})
					return
				}
				candidates = []types.Model{m}
			} else {
				candidates = r.Candidates()
			}
			if len(candidates) == 0 {
				yield(types.ModelChunk{}, &types.ModelError{
					Class: types.ClassTransient,
					Code:  "all_endpoints_open",
				})
				return
			}
			var (
				lastErr   error
				lastChunk types.ModelChunk
			)
			for i, m := range candidates {
				done, chunk, err := tryCandidate(ctx, chain(m), req, m, yield, r, &cfg, selfGated)
				if done {
					return
				}
				lastErr, lastChunk = err, chunk
				if i+1 < len(candidates) {
					countFailover(ctx, err, candidates[i+1].Profile().Name)
				}
			}
			yield(lastChunk, lastErr)
		}
	}
}

// tryCandidate streams one endpoint. It reports done=true when the fallback
// must stop (the endpoint served, or the error surfaced to the caller), and
// err=nil when another endpoint should be tried. chunk is the terminal
// chunk the candidate's error arrived on, so a caller that exhausts its
// candidate list surfaces the last attempt's measured usage with its error.
func tryCandidate(
	ctx context.Context,
	next types.ModelFunc,
	req types.ModelRequest,
	m types.Model,
	yield func(types.ModelChunk, error) bool,
	r *Router,
	cfg *FallbackConfig,
	selfGated bool,
) (done bool, chunk types.ModelChunk, err error) {
	if a, ok := chains.AttemptFrom(ctx); ok {
		a.Serve(m.Profile())
	}
	name := m.Profile().Name
	tryCtx := ctx
	var (
		lease *Lease
		cell  *ProbeLedger
	)
	if selfGated {
		cell = &ProbeLedger{}
		tryCtx = WithProbeLedger(ctx, cell)
	} else {
		release, claimed := ClaimHedgeEndpoint(ctx, name)
		if !claimed {
			// The other hedge branch holds this endpoint's live claim:
			// skip the candidate without recording a failure; the
			// claimant stays eligible to win.
			return false, types.ModelChunk{}, ErrAdmissionDenied
		}
		if release != nil {
			defer release()
		}
		b := r.Breaker(name)
		var ok bool
		if _, pinned := TargetFrom(ctx); pinned {
			lease, ok = b.AdmitClosed()
		} else {
			lease, ok = b.Admit()
		}
		if !ok {
			return false, types.ModelChunk{}, ErrAdmissionDenied
		}
		defer lease.Release()
	}
	// The probe's outcome is resolved exactly once: the gate settles an
	// owned probe and reports it through the ledger; a plain chain settles
	// the fallback's own lease here.
	settled := false
	probeOutcome := func() (error, bool) {
		if cell == nil {
			return nil, false
		}
		return cell.outcome()
	}
	syncProbe := func(streamErr error) {
		if settled {
			return
		}
		if _, ok := probeOutcome(); ok {
			settled = true
			return
		}
		if lease != nil && lease.Settle(streamErr) {
			settled = true
		}
	}
	// The outcome lands on the endpoint that entered its provider: a
	// reroute the successor gate admitted marks the ledger with the
	// successor model, every other path keeps the candidate.
	actual := func() types.Model {
		if cell == nil {
			return m
		}
		if am, ok := cell.ServedModel(); ok {
			return am
		}
		return m
	}

	chunks := 0
	for chunk, streamErr := range next(tryCtx, req) {
		if streamErr == nil {
			chunks++
			if !yield(chunk, nil) {
				if lease != nil {
					lease.Release()
				}
				if cfg.Served != nil {
					cfg.Served(actual())
				}
				return true, types.ModelChunk{}, nil
			}
			continue
		}
		if callerCanceled(ctx, streamErr) {
			if lease != nil {
				lease.Release()
			}
			yield(chunk, streamErr)
			return true, chunk, streamErr
		}
		if ctx.Err() != nil {
			// The caller's call is over: the outcome is the caller's, the
			// breaker keeps its history, and the error still surfaces.
			if lease != nil {
				lease.Release()
			}
			yield(chunk, streamErr)
			return true, chunk, streamErr
		}
		if chunks == 0 && admissionRefusal(streamErr) {
			if e, probed := probeOutcome(); probed {
				// A later refusal in an attempt whose probe already
				// resolved must not mask the genuine provider failure.
				streamErr = e
			} else {
				if lease != nil {
					lease.Release()
				}
				return false, chunk, streamErr
			}
		}
		syncProbe(streamErr)
		if !settled {
			r.RecordFailure(actual().Profile().Name, streamErr)
		}
		if chunks > 0 || !failoverEligible(streamErr) {
			yield(chunk, streamErr)
			return true, chunk, streamErr
		}
		return false, chunk, streamErr
	}
	syncProbe(nil)
	served(ctx, r, cfg, actual(), settled)
	return true, types.ModelChunk{}, nil
}

// served reports a completed stream. A healthy end closes the breaker and
// charges the endpoint. When the caller's context ended mid-stream the
// consumed usage still charges, but no success is recorded: the breaker
// keeps its history. A probe the gate already settled is recorded no
// second time. The endpoint is the model the candidate's ledger marks as
// serving — a reroute the successor gate admitted — or the candidate
// itself.
func served(ctx context.Context, r *Router, cfg *FallbackConfig, m types.Model, probeSettled bool) {
	if !probeSettled && ctx.Err() == nil {
		r.RecordSuccess(m.Profile().Name)
	}
	if cfg.Served != nil {
		cfg.Served(m)
	}
}

// metricModelFailover counts each hand-off to the next router candidate.
const metricModelFailover = "gohan.model.failover"

// countFailover records the hand-off from the failed candidate to target.
// A run context without a telemetry sink emits nothing.
func countFailover(ctx context.Context, err error, target string) {
	tel := types.TelemetryFrom(ctx)
	if tel == nil {
		return
	}
	tel.Count(ctx, metricModelFailover, 1,
		types.Attr{Key: "class", Value: failoverClass(err)},
		types.Attr{Key: "target", Value: target},
	)
}

// failoverClass names the failure class that moved the call to the next
// candidate: the model error class, an admission refusal, or unknown.
func failoverClass(err error) string {
	if me, ok := errors.AsType[*types.ModelError](err); ok {
		switch me.Class {
		case types.ClassRateLimited:
			return "rate_limited"
		case types.ClassTransient:
			return "transient"
		case types.ClassContextOverflow:
			return "context_overflow"
		case types.ClassContentPolicy:
			return "content_policy"
		case types.ClassDeprecated:
			return "deprecated"
		case types.ClassAuth:
			return "auth"
		case types.ClassPermanent:
			return "permanent"
		case types.ClassVersionDrift:
			return "version_drift"
		}
	}
	if admissionRefusal(err) {
		return "admission"
	}
	return "unknown"
}

// failoverEligible is the package's one failover class table, consulted by
// both the Breaker and the Fallback: rate-limited, transient and
// version-drift errors are eligible, and every other class surfaces to the
// caller. Wrapped errors are found with errors.AsType. The row comes from
// retry.Eligible, the chains error table.
func failoverEligible(err error) bool {
	e, ok := retry.Eligible(err)
	return ok && e.Failover
}

// inFlightLimit is the limit name the local bulkhead denies admission with
// (std/limit's max_in_flight slot denial). A limit error of any other name
// is a genuine provider outcome, not a refusal of this attempt.
const inFlightLimit = "max_in_flight"

// admissionRefusal reports whether streamErr is an admission refusal: the
// breaker's half-open slot or the local bulkhead's maximum in-flight
// denied the attempt before the provider was entered. Such a refusal is no
// endpoint failure: nothing is recorded and, before the first chunk, the
// call moves to the next candidate.
func admissionRefusal(err error) bool {
	if errors.Is(err, ErrAdmissionDenied) {
		return true
	}
	e, ok := errors.AsType[*types.LimitExceededError](err)
	return ok && e.Limit == inFlightLimit
}

// callerCanceled reports whether streamErr is the caller's own
// cancellation: the context has ended and the error is the context's Err
// or Cause. The adapters report the cause and the stream supervisor
// reports ctx.Err(), so both shapes occur; such an error is the caller's
// verdict, never the endpoint's: it surfaces at once without failover and
// the breaker keeps its history.
func callerCanceled(ctx context.Context, err error) bool {
	if ctx.Err() == nil {
		return false
	}
	return errors.Is(err, ctx.Err()) || errors.Is(err, context.Cause(ctx))
}
