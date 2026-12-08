package chains

import (
	"context"

	"github.com/victorzhuk/gohan/core/types"
)

type attemptTerminalKey struct{}

// AttemptTerminalBuilder builds one model's terminal stream for an
// attempt the chain selects: supervision only, no admission.
type AttemptTerminalBuilder func(types.Model) types.ModelFunc

// WithAttemptTerminal carries the run's terminal builder in ctx. The
// per-endpoint pipeline reads it to supervise every endpoint attempt it
// selects; the direct terminal ignores it.
func WithAttemptTerminal(ctx context.Context, build AttemptTerminalBuilder) context.Context {
	return context.WithValue(ctx, attemptTerminalKey{}, build)
}

// AttemptTerminalFrom reports the terminal builder the context carries,
// if any.
func AttemptTerminalFrom(ctx context.Context) (AttemptTerminalBuilder, bool) {
	build, ok := ctx.Value(attemptTerminalKey{}).(AttemptTerminalBuilder)
	return build, ok
}

type attemptModelKey struct{}

// WithAttemptModel records the endpoint model the current attempt
// selected. The core tail dispatch reads it to run the registered steps
// after a fallback against that endpoint. It stays internal to core: no
// exported caller dispatches through it.
func WithAttemptModel(ctx context.Context, m types.Model) context.Context {
	return context.WithValue(ctx, attemptModelKey{}, m)
}

// AttemptModelFrom reports the endpoint model the context carries, if
// any. A typed nil model reads as absent.
func AttemptModelFrom(ctx context.Context) (types.Model, bool) {
	m, ok := ctx.Value(attemptModelKey{}).(types.Model)
	return m, ok && m != nil
}

// AttemptAdmission wraps one provider attempt: the selected profile, the
// credential identity the attempt uses and the supervised provider
// stream.
type AttemptAdmission func(types.ModelProfile, string, types.ModelFunc) types.ModelFunc

type attemptAdmissionKey struct{}

// WithAttemptAdmission carries the stack's admission hook in ctx. A
// typed nil hook reads as absent, so a gate can drop the hook for the
// terminal inside its own slot.
func WithAttemptAdmission(ctx context.Context, hook AttemptAdmission) context.Context {
	return context.WithValue(ctx, attemptAdmissionKey{}, hook)
}

// AttemptAdmissionFrom reports the admission hook the context carries,
// if any. A typed nil hook is absent.
func AttemptAdmissionFrom(ctx context.Context) (AttemptAdmission, bool) {
	hook, ok := ctx.Value(attemptAdmissionKey{}).(AttemptAdmission)
	return hook, ok && hook != nil
}

// AttemptSuccessorDecorator wraps one reroute's resolved successor and its
// supervised stream: the routing step's gate — the successor's admission,
// its breaker and its hedge claim — wraps here.
type AttemptSuccessorDecorator func(types.Model, types.ModelFunc) types.ModelFunc

// AttemptSuccessor wraps one attempt's continuation with deprecation
// rerouting for the selected endpoint, so the reroute runs outside the
// attempt's admission slot. decorate, when non-nil, wraps the resolved
// successor and its supervised stream; without it the reroute keeps the
// direct admission.
type AttemptSuccessor func(types.Model, types.ModelFunc, AttemptSuccessorDecorator) types.ModelFunc

type attemptSuccessorKey struct{}

// WithAttemptSuccessor carries the stack's successor wrapper in ctx. A
// typed nil wrapper reads as absent.
func WithAttemptSuccessor(ctx context.Context, wrap AttemptSuccessor) context.Context {
	return context.WithValue(ctx, attemptSuccessorKey{}, wrap)
}

// AttemptSuccessorFrom reports the successor wrapper the context
// carries, if any. A typed nil wrapper is absent.
func AttemptSuccessorFrom(ctx context.Context) (AttemptSuccessor, bool) {
	wrap, ok := ctx.Value(attemptSuccessorKey{}).(AttemptSuccessor)
	return wrap, ok && wrap != nil
}
