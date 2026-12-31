package std

import (
	"context"
	"errors"
	"iter"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/limit"
	"github.com/victorzhuk/gohan/std/route"
)

// The canonical per-endpoint pipeline the fallback step assembles for
// every router candidate: the endpoint breaker outside, the attempt
// admission next, the retry policy around the bound endpoint chain, and
// the gated terminal innermost. The breaker and the limiter only install
// handles in the call context; the admission gate consumes both once per
// provider invocation, so a retry's backoff holds neither a slot nor a
// probe and every re-entry acquires them again. The run context's stack
// admission hook replaces the registry's admission — never layers on it —
// and the stack successor wrapper around the attempt reroutes after the
// attempt's slot released.

// breakerMW installs the endpoint's breaker for the attempt to consume.
func breakerMW(r *route.Router, m types.Model) types.ModelMiddleware {
	b := r.Breaker(m.Profile().Name)
	return func(next types.ModelFunc) types.ModelFunc {
		return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return next(route.WithAttemptBreaker(ctx, b), req)
		}
	}
}

// limiterMW installs the endpoint's attempt admission for the gate to
// consume. The context's stack hook replaces the registry: a hooked
// candidate forwards without a registry admission, so the hook alone owns
// the slot. A disabled cap forwards without an admission; a registry
// conflict surfaces when the attempt is consumed.
func limiterMW(reg *limit.Registry, m types.Model) types.ModelMiddleware {
	return func(next types.ModelFunc) types.ModelFunc {
		return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				if _, hooked := chains.AttemptAdmissionFrom(ctx); hooked {
					for chunk, streamErr := range next(ctx, req) {
						if !yield(chunk, streamErr) {
							return
						}
					}
					return
				}
				adm, admErr := reg.AdmissionFor(m.Profile(), credentialID(m))
				if admErr != nil {
					yield(types.ModelChunk{}, admErr)
					return
				}
				nextCtx := ctx
				if adm != nil {
					nextCtx = limit.WithAdmission(ctx, adm)
				}
				for chunk, streamErr := range next(nextCtx, req) {
					if !yield(chunk, streamErr) {
						return
					}
				}
			}
		}
	}
}

// admissionGate consumes the handles the pipeline installed: it acquires
// the endpoint's admission slot, then the endpoint's hedge claim — a claim
// the other hedged branch holds live refuses the entry before any breaker
// account — then the breaker's grant — closed-only for a pinned attempt,
// under the breaker lock, after the slot — and only then enters the
// terminal. The claim keeps until the gate's iterator exits. The gate
// settles the owned probe's outcome under the breaker lock exactly once,
// before the error item reaches the retry's backoff, and reports the
// settlement through the candidate's probe ledger, so the fallback records
// it no second time. Any exit releases exactly what it holds: a denied
// attempt consumes no probe, and a cancelled or consumer-stopped one keeps
// the failure history. When the context carries the stack's admission
// hook, the hook wraps the breaker check and the provider exactly once per
// invocation, and the gate drops the hook from the context it hands the
// admitted region.
type admissionGate struct {
	term types.Model
}

func (g admissionGate) Profile() types.ModelProfile { return g.term.Profile() }

func (g admissionGate) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		if hook, ok := chains.AttemptAdmissionFrom(ctx); ok {
			g.throughHook(ctx, req, hook, yield)
			return
		}
		if adm, ok := limit.AdmissionFrom(ctx); ok {
			release, err := adm(ctx)
			if err != nil {
				yield(types.ModelChunk{}, err)
				return
			}
			defer release()
		}
		releaseClaim, claimed := route.ClaimHedgeEndpoint(ctx, g.term.Profile().Name)
		if !claimed {
			// The other hedge branch holds this endpoint's live claim:
			// refuse the entry as an admission denial — no breaker
			// account, no probe.
			yield(types.ModelChunk{}, route.ErrAdmissionDenied)
			return
		}
		if releaseClaim != nil {
			defer releaseClaim()
		}
		g.probeAndStream(ctx, req, yield)
	}
}

// identity names the profile and the credential identity the gate's
// attempt declares for the stack hook.
func (g admissionGate) identity() (types.ModelProfile, string) {
	if tm, ok := g.term.(terminalModel); ok {
		return tm.m.Profile(), credentialID(tm.m)
	}
	if ss, ok := g.term.(servedSuccessor); ok {
		return ss.succ.Profile(), credentialID(ss.succ)
	}
	return g.term.Profile(), ""
}

// throughHook admits through the stack's hook: the hook wraps the breaker
// check and the provider once per invocation, with the endpoint's hedge
// claim taken after the slot and before the breaker. The gate drops the
// hook from the context it hands the admitted region, so the terminal
// inside the slot never admits again, and a caller cancellation after the
// grant surfaces the context cause before any provider or probe entry;
// the hook's own release closes the slot.
func (g admissionGate) throughHook(ctx context.Context, req types.ModelRequest, hook chains.AttemptAdmission, yield func(types.ModelChunk, error) bool) {
	profile, key := g.identity()
	attempt := hook(profile, key, func(actx context.Context, areq types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(y func(types.ModelChunk, error) bool) {
			if actx.Err() != nil {
				y(types.ModelChunk{}, context.Cause(actx))
				return
			}
			releaseClaim, claimed := route.ClaimHedgeEndpoint(actx, profile.Name)
			if !claimed {
				// The other hedge branch holds this endpoint's live
				// claim: refuse after the slot, before the breaker —
				// no breaker account, no probe.
				y(types.ModelChunk{}, route.ErrAdmissionDenied)
				return
			}
			if releaseClaim != nil {
				defer releaseClaim()
			}
			g.probeAndStream(actx, areq, y)
		}
	})
	admitted := chains.WithAttemptAdmission(ctx, nil)
	for chunk, streamErr := range attempt(admitted, req) {
		if !yield(chunk, streamErr) {
			return
		}
	}
}

// probeAndStream enters the provider under the breaker's grant. The lease
// owns a half-open probe; the gate settles the owned probe's outcome
// under the breaker lock exactly once, before the error item reaches the
// retry's backoff, and reports the settlement through the candidate's
// probe ledger, so the fallback records it no second time. Any exit
// releases exactly what it holds: a denied attempt consumes no probe, and
// a cancelled or consumer-stopped one keeps the failure history.
func (g admissionGate) probeAndStream(ctx context.Context, req types.ModelRequest, yield func(types.ModelChunk, error) bool) {
	b, hasBreaker := route.AttemptBreakerFrom(ctx)
	var settle func(stopped bool, streamErr error)
	if hasBreaker {
		var lease *route.Lease
		if _, pinned := route.TargetFrom(ctx); pinned {
			lease, _ = b.AdmitClosed()
		} else {
			lease, _ = b.Admit()
		}
		if lease == nil {
			yield(types.ModelChunk{}, route.ErrAdmissionDenied)
			return
		}
		defer lease.Release()
		cell, _ := route.ProbeLedgerFrom(ctx)
		settle = func(stopped bool, streamErr error) {
			switch {
			case stopped, callerCanceled(ctx, streamErr), ctx.Err() != nil:
				// The consumer stopped or the caller's call is over:
				// release the owned probe and keep the failure history.
				lease.Release()
			default:
				if lease.Settle(streamErr) && cell != nil {
					cell.SettleProbeOutcome(streamErr)
				}
			}
		}
	}
	for chunk, streamErr := range g.term.Generate(ctx, req) {
		if streamErr != nil {
			if settle != nil {
				settle(false, streamErr)
			}
			yield(chunk, streamErr)
			return
		}
		if !yield(chunk, nil) {
			if settle != nil {
				settle(true, nil)
			}
			return
		}
	}
	if settle != nil {
		settle(false, nil)
	}
}

// callerCanceled reports whether err is the caller's own cancellation: the
// context has ended and the error is the context's Err or Cause.
func callerCanceled(ctx context.Context, err error) bool {
	if ctx.Err() == nil {
		return false
	}
	return errors.Is(err, ctx.Err()) || errors.Is(err, context.Cause(ctx))
}

// terminalModel serves one endpoint attempt: the run context's terminal
// builder — supervision only — builds the selected endpoint's stream and
// keeps the captured native downstream it wraps; a standalone run without
// a builder reaches the candidate's own model stream.
type terminalModel struct {
	m types.Model
}

func (t terminalModel) Profile() types.ModelProfile { return t.m.Profile() }

func (t terminalModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	if build, ok := chains.AttemptTerminalFrom(ctx); ok {
		return build(t.m)(ctx, req)
	}
	return t.m.Generate(ctx, req)
}

// credentialID names the credential identity the model declares for its
// attempts; a model without the port shares the profile's anonymous key.
func credentialID(m types.Model) string {
	if pki, ok := m.(types.ProviderKeyIdentity); ok {
		return pki.ProviderKeyID()
	}
	return ""
}

// servedSuccessor streams the resolved successor's supervised stream and
// marks the served attempt as the successor. The gate calls it only after
// the successor's provider entry is allowed — slot, claim, probe — so an
// entry refused before the provider never flips the served profile. The
// same moment marks the candidate's probe ledger with the successor
// model, so the Fallback records the outcome against the successor and
// charges it.
type servedSuccessor struct {
	succ   types.Model
	stream types.ModelFunc
}

func (t servedSuccessor) Profile() types.ModelProfile { return t.succ.Profile() }

func (t servedSuccessor) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	if cell, ok := route.ProbeLedgerFrom(ctx); ok {
		cell.MarkServed(t.succ)
	}
	if a, ok := chains.AttemptFrom(ctx); ok {
		a.Serve(t.succ.Profile())
	}
	return t.stream(ctx, req)
}

// successorDecorator wraps a routed attempt's resolved successor and its
// supervised stream with the same real provider gate: the successor's own
// breaker when the router registered one, its admission — the stack hook
// or the chain registry, never both — and its own hedge claim acquired
// after the slot and before the breaker. The previous attempt's slot and
// claim released before the reroute starts, and the successor's errors
// settle the successor's breaker, never the previous one's history. The
// boundary clears the previous attempt's settled probe result before the
// successor's gate runs, so a refused successor cannot surface it again.
func successorDecorator(r *route.Router, reg *limit.Registry) chains.AttemptSuccessorDecorator {
	return func(succ types.Model, stream types.ModelFunc) types.ModelFunc {
		gated := admissionGate{term: servedSuccessor{succ: succ, stream: stream}}
		attempt := limiterMW(reg, succ)(gated.Generate)
		if b := r.Breaker(succ.Profile().Name); b != nil {
			attempt = breakerMW(r, succ)(attempt)
		}
		return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				if cell, ok := route.ProbeLedgerFrom(ctx); ok {
					cell.ResetOutcome()
				}
				for chunk, streamErr := range attempt(ctx, req) {
					if !yield(chunk, streamErr) {
						return
					}
				}
			}
		}
	}
}
