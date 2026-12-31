package gohan

import (
	"context"
	"fmt"
	"iter"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

// RecipeCall is one governed recipe model call: the middleware composition
// the native conversation runs, wrapped around the selected profile's
// model. Provider names the profile, so a recipe reports model errors
// without holding the model itself.
type RecipeCall struct {
	Call     types.ModelFunc
	Provider string
	// Constrained reports whether the profile declares Caps.Constrained,
	// so a recipe can pick the constrained or the tool-schema path.
	Constrained bool

	// invocation seeds a governed call's invocation context; nil keeps a
	// profile-only call on the caller's context.
	invocation func(context.Context) context.Context
}

// RecipeModel resolves one profile's model and wraps it in the same
// middleware composition the native path uses. An unknown profile refuses
// at construction, before any provider call.
func (s *Stack) RecipeModel(profile string) (RecipeCall, error) {
	m, ok := modelForProfile(s.models, profile)
	if !ok {
		return RecipeCall{}, fmt.Errorf("gohan: recipe profile %q not configured", profile)
	}
	return RecipeCall{
		Call:        withAttemptHandles(s, s.recipeCallChain(stackSteps(s.middleware), m.Profile(), m, false)),
		Provider:    m.Profile().Name,
		Constrained: m.Profile().Caps.Constrained,
	}, nil
}

// admittedAttempt builds one provider attempt: the stack's stream
// supervision around the model, wrapped with the run context's admission
// hook read at call time. Without a hook the attempt stays supervision
// only, so a gate that dropped the hook for its terminal never admits
// twice. Admission sits outside supervision and inside the flow's model
// chain, so a queued wait is never classified as a provider timeout and
// every retry, fallback and hedge attempt re-enters it.
func (s *Stack) admittedAttempt(m types.Model) types.ModelFunc {
	gen := s.supervised(m)
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		if hook, ok := chains.AttemptAdmissionFrom(ctx); ok {
			return hook(m.Profile(), providerKeyID(m), gen)(ctx, req)
		}
		return gen(ctx, req)
	}
}

// providerKeyID names the credential identity the model declares for its
// attempts; a model without the port shares its profile's anonymous key.
// The identity never carries the token.
func providerKeyID(m types.Model) string {
	pki, ok := m.(types.ProviderKeyIdentity)
	if !ok {
		return ""
	}
	return pki.ProviderKeyID()
}

// attemptTerminalBuilder returns the selected continuation builder the
// run context carries: every endpoint the routing selects serves through
// the stack's supervision and the context's admission hook, with no slot
// and no successor of its own. Stack middleware routers that replace
// their next dispatch candidates through it.
func (s *Stack) attemptTerminalBuilder() chains.AttemptTerminalBuilder {
	return func(m types.Model) types.ModelFunc {
		return s.admittedAttempt(m)
	}
}

// endpointTerminal builds the innermost terminal of one composed chain.
// The registered tail dispatches the selected endpoint through the
// context: a selected endpoint serves admitted and supervised only,
// because the gate owns admission and the successor wrapper outside the
// slot owns rerouting. Without a selection the direct terminal serves the
// default endpoint through the context's successor wrapper when one is
// installed, so reroutes stay outside the attempt.
func endpointTerminal(s *Stack, def types.Model) types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		if selected, ok := chains.AttemptModelFrom(ctx); ok {
			return s.admittedAttempt(selected)(ctx, req)
		}
		if wrap, ok := chains.AttemptSuccessorFrom(ctx); ok {
			return wrap(def, s.admittedAttempt(def), nil)(ctx, req)
		}
		return s.admittedAttempt(def)(ctx, req)
	}
}

// successorAttempt resolves the successor profile's model stream when the
// given profile declares one that is configured; nil otherwise, which keeps
// the original deprecation error on the call. The successor always
// acquires its own admission slot, so it applies the installed admission
// directly instead of reading the context hook.
func (s *Stack) successorAttempt(profile types.ModelProfile) (types.ModelFunc, types.ModelProfile) {
	m, gen := s.successorReroute(profile)
	if gen == nil {
		return nil, types.ModelProfile{}
	}
	succProfile := m.Profile()
	if s.attemptAdmission == nil {
		return gen, succProfile
	}
	hook := s.attemptAdmission
	keyID := providerKeyID(m)
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return hook(succProfile, keyID, gen)(ctx, req)
	}, succProfile
}

// successorModel resolves the configured successor profile's model, or
// nil when the profile declares no successor that is configured.
func (s *Stack) successorModel(profile types.ModelProfile) (types.Model, bool) {
	if profile.Successor == "" {
		return nil, false
	}
	m, ok := modelForProfile(s.models, profile.Successor)
	return m, ok
}

// successorReroute resolves the configured successor's model and its
// supervised stream without admission: the routing decorator's gate
// acquires the admission — the stack hook or the registry, never both —
// once around the provider. nil, nil when the profile declares no
// configured successor.
func (s *Stack) successorReroute(profile types.ModelProfile) (types.Model, types.ModelFunc) {
	if profile.Successor == "" {
		return nil, nil
	}
	m, ok := modelForProfile(s.models, profile.Successor)
	if !ok {
		return nil, nil
	}
	return m, s.supervised(m)
}

// attemptSuccessorWrapper returns the context successor handle. Routing
// applies it outside its gate, so rerouting against the selected
// endpoint's profile starts only after the primary slot released. The
// decorator wraps the resolved successor and its supervised stream with
// the routing gate; without one the reroute keeps the direct admission.
func (s *Stack) attemptSuccessorWrapper() chains.AttemptSuccessor {
	return func(m types.Model, next types.ModelFunc, decorate chains.AttemptSuccessorDecorator) types.ModelFunc {
		var (
			succ        types.ModelFunc
			succProfile types.ModelProfile
		)
		if decorate != nil {
			if sm, ss := s.successorReroute(m.Profile()); ss != nil {
				succ = decorate(sm, ss)
				succProfile = sm.Profile()
			}
		} else {
			succ, succProfile = s.successorAttempt(m.Profile())
		}
		return deprecatedRoute(s.telemetry, m.Profile(), next, succ, succProfile)
	}
}

// RequirePrompts refuses a declared prompt consumer when one of its
// required PromptSet fields is empty or its name is not a PromptSet field
// at all. The refusal names the consumer and the field, so a caller
// surfaces the gap at construction rather than sending a half-configured
// prompt to a model.
func RequirePrompts(ps chains.PromptSet, consumer string, fields ...string) error {
	lookup := chains.PromptFields(ps)
	for _, f := range fields {
		v, ok := lookup[f]
		if !ok {
			return fmt.Errorf("gohan: prompt consumer %q: unknown prompt field %q", consumer, f)
		}
		if v == "" {
			return fmt.Errorf("gohan: prompt consumer %q: prompt field %q is empty", consumer, f)
		}
	}
	return nil
}
