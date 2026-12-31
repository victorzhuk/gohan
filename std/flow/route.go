package flow

import (
	"context"
	"fmt"
	"maps"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
)

// Route returns a Flow that asks the decider which named subflow runs. An
// unknown key fails as a Permanent model error naming the key; a decider
// failure fails closed. The decision lands in a gohan.decide span when the
// run carries telemetry. Construction problems surface at Invoke, before
// any child runs.
func Route[In, Out any](s *gohan.Stack, d types.Decider[In, string], routes map[string]gohan.Flow[In, Out]) gohan.Flow[In, Out] {
	snapshot := maps.Clone(routes)
	return fanFlow[In, Out]{fn: func(ctx context.Context, in In) (Out, error) {
		var zero Out
		if s == nil {
			return zero, fmt.Errorf("flow.route: nil stack")
		}
		if d == nil {
			return zero, fmt.Errorf("flow.route: nil decider")
		}
		dctx := ctx
		end := func(attrs ...types.Attr) {}
		if tel := types.TelemetryFrom(ctx); tel != nil {
			dctx, end = tel.StartSpan(ctx, "gohan.decide")
		}
		dec, err := d.Decide(dctx, in)
		if err != nil {
			end(types.String(types.KeyRouterDecision, "error"))
			return zero, err
		}
		end(
			types.String(types.KeyRouterDecision, dec.Value),
			types.Float(types.KeyRouterConfidence, dec.Confidence),
		)
		child, ok := snapshot[dec.Value]
		if !ok || child == nil {
			return zero, &types.ModelError{
				Class: types.ClassPermanent,
				Err:   fmt.Errorf("gohan: flow.route: unknown route %q", dec.Value),
			}
		}
		return child.Invoke(ctx, in)
	}}
}
