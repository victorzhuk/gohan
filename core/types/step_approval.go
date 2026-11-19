package types

import "context"

// StepApproval names the definition step a governed call executes under.
// Required marks a step whose calls the gate must suspend for human
// approval regardless of the tool's effect.
type StepApproval struct {
	Definition string
	Step       string
	Required   bool
}

type stepApprovalKey struct{}

// WithStepApproval installs the definition step a governed call runs
// under. The gate reads it with StepApprovalFrom.
func WithStepApproval(ctx context.Context, a StepApproval) context.Context {
	return context.WithValue(ctx, stepApprovalKey{}, a)
}

// StepApprovalFrom reports the step approval in ctx, or ok == false
// outside a call wired with one.
func StepApprovalFrom(ctx context.Context) (StepApproval, bool) {
	a, ok := ctx.Value(stepApprovalKey{}).(StepApproval)
	return a, ok
}
