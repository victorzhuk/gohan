package openfeature

import (
	"context"
	"fmt"
	"time"

	sdk "github.com/open-feature/go-sdk/openfeature"

	"github.com/victorzhuk/gohan/core/types"
)

// Flags implements the gohan flags port over an OpenFeature client. The
// freshness stamp is this adapter's observation of the evaluation, read
// from its own clock: the SDK exposes no provider-supplied instant.
type Flags struct {
	client *sdk.Client
	now    func() time.Time
}

// Option adjusts Flags.
type Option func(*Flags)

// WithClock replaces the clock that stamps successful evaluations.
func WithClock(now func() time.Time) Option {
	return func(f *Flags) { f.now = now }
}

// New binds the bridge to a client for one OpenFeature domain.
func New(client *sdk.Client, opts ...Option) *Flags {
	f := &Flags{client: client}
	for _, opt := range opts {
		opt(f)
	}
	if f.now == nil {
		f.now = func() time.Time { return time.Now().UTC() }
	}
	return f
}

// Bool evaluates a boolean flag and maps the SDK result onto the
// freshness contract.
func (f *Flags) Bool(ctx context.Context, key string, def bool, fc types.FlagContext) (bool, types.Freshness, error) {
	return evaluate(f, ctx, key, def, fc, func(ec sdk.EvaluationContext) (bool, sdk.EvaluationDetails, error) {
		details, err := f.client.BooleanValueDetails(ctx, key, def, ec)
		return details.Value, details.EvaluationDetails, err
	})
}

// String evaluates a string flag and maps the SDK result onto the
// freshness contract.
func (f *Flags) String(ctx context.Context, key string, def string, fc types.FlagContext) (string, types.Freshness, error) {
	return evaluate(f, ctx, key, def, fc, func(ec sdk.EvaluationContext) (string, sdk.EvaluationDetails, error) {
		details, err := f.client.StringValueDetails(ctx, key, def, ec)
		return details.Value, details.EvaluationDetails, err
	})
}

// Int evaluates an integer flag and maps the SDK result onto the
// freshness contract.
func (f *Flags) Int(ctx context.Context, key string, def int64, fc types.FlagContext) (int64, types.Freshness, error) {
	return evaluate(f, ctx, key, def, fc, func(ec sdk.EvaluationContext) (int64, sdk.EvaluationDetails, error) {
		details, err := f.client.IntValueDetails(ctx, key, def, ec)
		return details.Value, details.EvaluationDetails, err
	})
}

// evaluate runs one SDK detail call and maps the result onto the
// freshness contract: the reason classifies the evaluation, the context
// is the only error path, and a defaulted observation never carries a
// fabricated instant.
func evaluate[T any](
	f *Flags,
	ctx context.Context,
	key string,
	def T,
	fc types.FlagContext,
	call func(sdk.EvaluationContext) (T, sdk.EvaluationDetails, error),
) (T, types.Freshness, error) {
	value, details, err := call(evaluationContext(fc))
	switch {
	case ctx.Err() != nil:
		return def, defaulted(), fmt.Errorf("flag %s: %w", key, ctx.Err())
	case err != nil:
		// The SDK already fell back to the caller default. The outage
		// must read as a defaulted observation, not as a denial: live
		// control suspends on default and denies only after its control
		// wait.
		return def, defaulted(), nil
	case details.Reason == sdk.ErrorReason || details.Reason == "":
		// The SDK may surface ERROR or an empty reason without an error
		// value. Either way the provider evaluation did not decide, so
		// the caller default is the value and no instant was observed.
		return def, defaulted(), nil
	default:
		return value, f.observation(details.Reason), nil
	}
}

// observation classifies one evaluation by its SDK reason. TARGETING_MATCH
// and SPLIT are live decisions; DEFAULT and STATIC are provider-evaluated
// defaults that still carry the observation instant; an ERROR or missing
// reason is an SDK fallback with no evaluation instant at all.
func (f *Flags) observation(reason sdk.Reason) types.Freshness {
	switch reason {
	case sdk.TargetingMatchReason, sdk.SplitReason:
		return types.Freshness{EvaluatedAt: f.now()}
	case sdk.ErrorReason, "":
		return types.Freshness{FromDefault: true}
	default:
		return types.Freshness{FromDefault: true, EvaluatedAt: f.now()}
	}
}

// defaulted reports the SDK fallback freshness: from default, never
// evaluated.
func defaulted() types.Freshness {
	return types.Freshness{FromDefault: true}
}

// evaluationContext maps the gohan flag context onto the SDK evaluation
// context: the session is the targeting key and tenant, subject and flow
// ride as attributes.
func evaluationContext(fc types.FlagContext) sdk.EvaluationContext {
	return sdk.NewEvaluationContext(fc.Session, map[string]any{
		"tenant":  fc.Tenant,
		"subject": fc.Subject,
		"flow":    fc.Flow,
	})
}
