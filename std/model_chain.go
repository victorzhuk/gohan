package std

import (
	"context"
	"iter"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/hedge"
	"github.com/victorzhuk/gohan/std/limit"
	"github.com/victorzhuk/gohan/std/retry"
	"github.com/victorzhuk/gohan/std/route"
	"github.com/victorzhuk/gohan/std/telemetry"
)

// ModelChain assembles the recommended model chain around a router: the
// router outermost, the hedge inside it and the fallback innermost, the
// position the ordering rules require. The hedge reads the router's live
// candidate view for its primary and the closed eligibility view for its
// targets, so a breaker-open endpoint is neither and a half-open endpoint
// may lead the call without ever becoming a hedge target; no probe is
// consumed by looking, and the default After reads the rolling P90 the
// latency window records. A policy's supplied candidate view is kept; its
// supplied targets supplier still keeps the closed-only contract.
//
// When the hedge has no closed target other than its primary it can never
// find a different endpoint, so the chain names the step inert and Explain
// carries the note in the step's name.
//
// Compose the limit step outside this chain: the hedge forwards only the
// winner's stream and std/limit.Limits settles it at the served endpoint's
// price. A limit step composed inside the hedge meters the primary attempt
// alone.
//
// The fallback step is always bound: every router candidate runs the
// canonical per-endpoint pipeline — the endpoint breaker, the attempt
// admission, the retry policy, then the bound endpoint chain over the
// gated terminal — so every provider invocation acquires its admission
// slot and its probe on its own, and a retry's backoff holds neither.
func ModelChain(r *route.Router, opts ...ChainOption) chains.ModelChain {
	cfg := chainConfig{}
	for _, o := range opts {
		o(&cfg)
	}
	p := cfg.policy
	if p.Candidates == nil {
		p.Candidates = r.Candidates
	}
	if p.Targets == nil {
		p.Targets = r.Eligible
	} else {
		// The custom supplier keeps its ordered-subset contract, but no
		// open, half-open or unregistered router endpoint may become a
		// hedge target: the supplier's list intersects, by name, the
		// closed eligibility view the router reads live, and the
		// intersection carries the router's canonical eligible model.
		custom := p.Targets
		p.Targets = func() []types.Model {
			closed := make(map[string]types.Model)
			for _, m := range r.Eligible() {
				closed[m.Profile().Name] = m
			}
			var out []types.Model
			for _, m := range custom() {
				if canonical, ok := closed[m.Profile().Name]; ok {
					out = append(out, canonical)
				}
			}
			return out
		}
	}
	var mopts []hedge.Option
	if cfg.latency != nil {
		mopts = append(mopts, hedge.WithLatency(func(endpoint string) time.Duration {
			d, _ := cfg.latency.P90(endpoint)
			return d
		}))
	}
	name := "hedge"
	if !hedgeCanFan(p) {
		name = "hedge (inert: single target)"
	}
	reg := limit.NewRegistry()
	return chains.ModelChain{
		{Name: "router", Kind: chains.KindRouter},
		{Name: name, Kind: chains.KindHedge, Use: hedge.New(p, mopts...)},
		{Name: "fallback", Kind: chains.KindFallback, Use: endpointFallback(r, reg, cfg.endpoints)},
	}
}

// hedgeCanFan reports whether the policy offers a closed target other than
// the endpoint the hedge will run as primary: the first live candidate when
// the candidate view is set, else the first target.
func hedgeCanFan(p hedge.HedgePolicy) bool {
	targets := p.Targets()
	var (
		primary string
		have    bool
	)
	if p.Candidates != nil {
		if candidates := p.Candidates(); len(candidates) > 0 {
			primary, have = candidates[0].Profile().Name, true
		}
	}
	if !have && len(targets) > 0 {
		primary, have = targets[0].Profile().Name, true
	}
	if !have {
		return false
	}
	for _, m := range targets {
		if m.Profile().Name != primary {
			return true
		}
	}
	return false
}

// WithEndpointChain fills the fallback step's user slot: the callback
// composes over the gated terminal, inside the canonical middlewares and
// inside the retry. Without it the gated terminal runs directly.
func WithEndpointChain(chain route.ChainFunc) ChainOption {
	return func(c *chainConfig) { c.endpoints = chain }
}

// endpointFallback drives each router candidate through the endpoint
// pipeline: the canonical middlewares outside, the bound endpoint chain
// over the gated terminal inside. A run without a terminal builder
// reaches the candidate's own model stream; a run carrying one supersedes
// it with the builder's supervised stream. The context's successor
// wrapper reroutes outside the attempt's admission slot and receives the
// gate decorator, so the resolved successor and its supervised stream
// enter through their own admission, breaker and hedge claim.
func endpointFallback(r *route.Router, reg *limit.Registry, endpointChain route.ChainFunc) types.ModelMiddleware {
	toSuccessor := successorDecorator(r, reg)
	return func(_ types.ModelFunc) types.ModelFunc {
		chain := func(m types.Model) types.ModelFunc {
			gated := admissionGate{term: terminalModel{m: m}}
			inner := gated.Generate
			if endpointChain != nil {
				inner = endpointChain(gated)
			}
			attempt := breakerMW(r, m)(limiterMW(reg, m)(retry.Exponential(retry.WithProviderDelay())(inner)))
			// The context's successor wrapper reroutes outside the
			// attempt's admission slot: it observes the invocation context
			// with the hook still installed, so its reroute enters through
			// its own admission after the primary released.
			return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				if wrap, ok := chains.AttemptSuccessorFrom(ctx); ok {
					return wrap(m, attempt, toSuccessor)(ctx, req)
				}
				return attempt(ctx, req)
			}
		}
		return route.Fallback(r, chain, route.SelfGatedChain())
	}
}

// WithHedgePolicy replaces the hedge step's policy. The targets supplier
// the policy carries keeps its ordered-subset behavior but never offers an
// endpoint the router's closed eligibility view excludes. A supplied
// candidate view is kept as-is; without one the router's live candidates
// name the primary endpoint.
func WithHedgePolicy(p hedge.HedgePolicy) ChainOption {
	return func(c *chainConfig) { c.policy = p }
}

// WithLatencyWindow wires the rolling latency window the hedge default
// reads. A zero-value config leaves the step on its 800 ms floor.
func WithLatencyWindow(w *telemetry.LatencyWindow) ChainOption {
	return func(c *chainConfig) { c.latency = w }
}

type chainConfig struct {
	policy    hedge.HedgePolicy
	latency   *telemetry.LatencyWindow
	endpoints route.ChainFunc
}

// ChainOption adjusts the model chain the builder assembles.
type ChainOption func(*chainConfig)
