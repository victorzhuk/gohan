package limit

import "context"

// Admission acquires one attempt slot and returns the release that gives
// it back. A nil error means the slot is held until release runs; a
// non-nil error means nothing was acquired.
type Admission func(ctx context.Context) (release func(), err error)

type admissionKey struct{}

// WithAdmission carries the endpoint's attempt admission in the call
// context. The innermost admission gate consumes it once per provider
// invocation; the middleware that installs it stays outside the retry, so
// no slot is held through a backoff.
func WithAdmission(ctx context.Context, a Admission) context.Context {
	return context.WithValue(ctx, admissionKey{}, a)
}

// AdmissionFrom reports the attempt admission the context carries, if any.
func AdmissionFrom(ctx context.Context) (Admission, bool) {
	a, ok := ctx.Value(admissionKey{}).(Admission)
	return a, ok
}
