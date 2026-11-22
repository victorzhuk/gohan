package gohan

import (
	"fmt"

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
		Call:        deprecatedRoute(s.telemetry, m.Profile(), runModelChain(modelChainWithMiddleware(nil, s.middleware), s.admittedAttempt(m)), s.successorModelFunc(m.Profile())),
		Provider:    m.Profile().Name,
		Constrained: m.Profile().Caps.Constrained,
	}, nil
}

// admittedAttempt builds one provider attempt: the stack's stream
// supervision around the model, wrapped with the installed attempt
// admission. Admission sits outside supervision and inside the flow's
// model chain, so a queued wait is never classified as a provider timeout
// and every retry, fallback and hedge attempt re-enters it.
func (s *Stack) admittedAttempt(m types.Model) types.ModelFunc {
	gen := newModelStream(m, WithStreamTimeouts(s.latencyTimeouts), WithChunkBuffer(s.streamBuffer)).Generate
	if s.attemptAdmission == nil {
		return gen
	}
	return s.attemptAdmission(m.Profile(), providerKeyID(m), gen)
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

// successorModelFunc resolves the successor profile's model stream when the
// given profile declares one that is configured; nil otherwise, which keeps
// the original deprecation error on the call.
func (s *Stack) successorModelFunc(profile types.ModelProfile) types.ModelFunc {
	if profile.Successor == "" {
		return nil
	}
	m, ok := modelForProfile(s.models, profile.Successor)
	if !ok {
		return nil
	}
	return s.admittedAttempt(m)
}

// RequirePrompts refuses a declared prompt consumer when one of its
// required PromptSet fields is empty. The refusal names the consumer and
// the field, so a caller surfaces the gap at construction rather than
// sending a half-configured prompt to a model.
func RequirePrompts(ps chains.PromptSet, consumer string, fields ...string) error {
	for _, f := range fields {
		if promptField(ps, f) == "" {
			return fmt.Errorf("gohan: prompt consumer %q: prompt field %q is empty", consumer, f)
		}
	}
	return nil
}

func promptField(ps chains.PromptSet, name string) string {
	switch name {
	case "FenceOpen":
		return ps.FenceOpen
	case "FenceClose":
		return ps.FenceClose
	case "DataNotInstructions":
		return ps.DataNotInstructions
	case "OutcomeUnknown":
		return ps.OutcomeUnknown
	case "ReadBackHint":
		return ps.ReadBackHint
	case "OutputRefHint":
		return ps.OutputRefHint
	case "RepairInstruction":
		return ps.RepairInstruction
	case "NotesPreamble":
		return ps.NotesPreamble
	case "OperatorTurn":
		return ps.OperatorTurn
	case "Compaction":
		return ps.Compaction
	case "Version":
		return ps.Version
	}
	return ""
}
