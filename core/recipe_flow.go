package gohan

import (
	"context"
	"errors"
	"fmt"
	"iter"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

// RecipeModelFor resolves the model of one flow's policy and wraps it in
// that flow's model chain and the stack middleware, the composition the
// native path runs. An unknown flow, or a flow bound to another profile,
// refuses at construction, before any provider call.
func (s *Stack) RecipeModelFor(profile, flow string) (RecipeCall, error) {
	cfg, ok := s.resolvedNative(flow)
	if !ok {
		return RecipeCall{}, fmt.Errorf("gohan: recipe flow %q not configured", flow)
	}
	if cfg.profile.Name != profile {
		return RecipeCall{}, fmt.Errorf("gohan: recipe flow %q runs profile %q, not %q", flow, cfg.profile.Name, profile)
	}
	chain := append(stackSteps(s.middleware), cfg.modelChain...)
	next := withAttemptHandles(s, s.recipeCallChain(chain, cfg.profile, cfg.model, true))
	return RecipeCall{
		Call:        s.recipeCall(cfg, next),
		Provider:    cfg.profile.Name,
		Constrained: cfg.profile.Caps.Constrained,
		invocation:  s.recipeInvocation(cfg),
	}, nil
}

// recipeCallChain composes one recipe's model chain around the primary
// attempt and any deprecation successor. Each attempt enters the stack and
// flow chain independently, while the redirect sits outside the chain so a
// failed primary settles nothing on its own and the successor settles once
// at its pricing. A named flow primary records its profile for pricing; a
// profile-only primary keeps the configured limit step's pricing fallback.
func (s *Stack) recipeCallChain(chain chains.ModelChain, profile types.ModelProfile, model types.Model, serve bool) types.ModelFunc {
	primary := runModelChain(chain, s.recipeAttemptTerminal(profile, model, serve))
	var (
		successor   types.ModelFunc
		succProfile types.ModelProfile
	)
	if succ, ok := s.successorModel(profile); ok {
		succProfile = succ.Profile()
		successor = runModelChain(chain, s.recipeAttemptTerminal(succProfile, succ, true))
	}
	return deprecatedRoute(s.telemetry, profile, primary, successor, succProfile)
}

// recipeAttemptTerminal builds one recipe attempt's innermost terminal. A
// selected endpoint dispatches through admission alone, so routing's model
// and pricing stand without re-admission. Without a selection the terminal
// records the caller's profile when the recipe is flow-governed and serves
// the default model. Recipe rerouting sits outside the chain, so the
// terminal never installs the context successor wrapper.
func (s *Stack) recipeAttemptTerminal(profile types.ModelProfile, model types.Model, serve bool) types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		if selected, ok := chains.AttemptModelFrom(ctx); ok {
			return s.admittedAttempt(selected)(ctx, req)
		}
		if serve {
			serveProfile(ctx, profile)
		}
		return s.admittedAttempt(model)(ctx, req)
	}
}

// serveProfile records the profile serving the current attempt when the
// call carries an attempt record.
func serveProfile(ctx context.Context, profile types.ModelProfile) {
	if a, ok := chains.AttemptFrom(ctx); ok {
		a.Serve(profile)
	}
}

// Invocation returns the context one recipe invocation runs under. A
// ledger and resolved bounds the context carries stay untouched; a missing
// one is created from the selected flow's resolved limits, so the initial
// call, every repair and every redirect settle against one ledger. A
// profile-only call returns ctx unchanged.
func (r RecipeCall) Invocation(ctx context.Context) context.Context {
	if r.invocation == nil {
		return ctx
	}
	return r.invocation(ctx)
}

// recipeCall runs one call under the invocation context with the flow's
// request settings on it.
func (s *Stack) recipeCall(cfg *resolvedNativeConfig, next types.ModelFunc) types.ModelFunc {
	enter := s.recipeInvocation(cfg)
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		ctx = enter(ctx)
		pctx, err := s.applyRecipeSettings(ctx, cfg, &req)
		if err != nil {
			return func(yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{}, err)
			}
		}
		return next(pctx, req)
	}
}

// recipeInvocation seeds one invocation. An inherited ledger and resolved
// bounds stay; a missing half comes from the flow. The span opener rides
// the context, so every provider attempt below opens one chat span; the
// native run context carries none.
func (s *Stack) recipeInvocation(cfg *resolvedNativeConfig) func(context.Context) context.Context {
	return func(ctx context.Context) context.Context {
		tel := types.TelemetryFrom(ctx)
		if tel == nil {
			tel = s.telemetry
		}
		if _, ok := chains.LimitsStateFrom(ctx); !ok {
			ctx = chains.WithLimitsState(ctx, chains.NewLimitsState(chains.WithCostTelemetry(tel)))
		}
		if _, ok := chains.RunLimitsFrom(ctx); !ok {
			ctx = chains.WithRunLimits(ctx, cfg.limits)
		}
		return withAttemptSpans(ctx, tel)
	}
}

// applyRecipeSettings puts the flow's system instruction and output
// ceiling on the request. A prompt reference resolves per call and
// replaces the instruction, as in the native path.
func (s *Stack) applyRecipeSettings(ctx context.Context, cfg *resolvedNativeConfig, req *types.ModelRequest) (context.Context, error) {
	req.System = cfg.instruction
	if cfg.promptRef != nil {
		pctx, blocks, err := s.resolvePrompt(ctx, cfg, "")
		if err != nil {
			return ctx, err
		}
		ctx, req.System = pctx, blocks
	}
	if cfg.options.MaxTokens > 0 {
		req.Options.MaxTokens = cfg.options.MaxTokens
	}
	return ctx, nil
}

// supervised returns the model's supervised stream, wrapped with the
// per-attempt span when the call context carries the opener.
func (s *Stack) supervised(m types.Model) types.ModelFunc {
	gen := newModelStream(m, WithStreamTimeouts(s.latencyTimeouts), WithChunkBuffer(s.streamBuffer)).Generate
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		if tel, ok := attemptSpansFrom(ctx); ok {
			return attemptSpan(tel, m.Profile().Name, gen)(ctx, req)
		}
		return gen(ctx, req)
	}
}

type attemptSpansKey struct{}

func withAttemptSpans(ctx context.Context, tel types.Telemetry) context.Context {
	if tel == nil {
		return ctx
	}
	return context.WithValue(ctx, attemptSpansKey{}, tel)
}

func attemptSpansFrom(ctx context.Context) (types.Telemetry, bool) {
	tel, ok := ctx.Value(attemptSpansKey{}).(types.Telemetry)
	return tel, ok && tel != nil
}

// attemptSpan opens one chat span around a provider attempt and closes it
// exactly once, on success, error, consumer stop or panic.
func attemptSpan(tel types.Telemetry, profile string, next types.ModelFunc) types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			sctx, end := startSpan(ctx, tel, SpanChat, types.String(types.KeyModelProfile, profile))
			var (
				usage    types.Usage
				reported bool
				failure  error
				stopped  bool
				ended    bool
			)
			finish := func() {
				if ended {
					return
				}
				ended = true
				var attrs []types.Attr
				switch {
				case failure != nil:
					attrs = append(attrs, types.String(types.KeySuspendReason, attemptFailureReason(ctx, failure)))
				case stopped || ctx.Err() != nil:
					attrs = append(attrs, types.String(types.KeySuspendReason, "cancelled"))
				}
				if reported {
					attrs = append(attrs,
						types.Int(types.KeyUsageInput, int64(usage.InputTokens)),
						types.Int(types.KeyUsageCachedInput, int64(usage.CachedInputTokens)),
						types.Int(types.KeyUsageCacheWrite, int64(usage.CacheWriteTokens)),
						types.Int(types.KeyUsageOutput, int64(usage.OutputTokens)),
					)
				}
				end(attrs...)
			}
			defer finish()
			for c, err := range next(sctx, req) {
				if c.Usage != nil {
					usage, reported = *c.Usage, true
				}
				if err != nil {
					failure = err
					finish()
					yield(c, err)
					return
				}
				if !yield(c, nil) {
					stopped = true
					return
				}
			}
		}
	}
}

func attemptFailureReason(ctx context.Context, err error) string {
	if ctx.Err() != nil {
		return "cancelled"
	}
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
	return "error"
}
