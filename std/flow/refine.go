package flow

import (
	"context"
	"fmt"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
)

// Refine regenerates until the judge scores the output at or above the
// threshold, at most maxIterations times; after the cap the last output
// returns without error. A judge failure fails closed. Construction
// problems surface at Invoke, before any generation.
func Refine[Out any](s *gohan.Stack, generate gohan.Flow[[]types.Block, Out], judge types.Decider[Out, float64], threshold float64, maxIterations int) gohan.Flow[[]types.Block, Out] {
	return fanFlow[[]types.Block, Out]{fn: func(ctx context.Context, in []types.Block) (Out, error) {
		var zero Out
		if maxIterations <= 0 {
			return zero, fmt.Errorf("flow.refine: iteration cap must be positive, got %d", maxIterations)
		}
		if s == nil {
			return zero, fmt.Errorf("flow.refine: nil stack")
		}
		if generate == nil {
			return zero, fmt.Errorf("flow.refine: nil generate")
		}
		if judge == nil {
			return zero, fmt.Errorf("flow.refine: nil judge")
		}
		out := zero
		for range maxIterations {
			var err error
			out, err = generate.Invoke(ctx, in)
			if err != nil {
				return zero, err
			}
			d, err := judge.Decide(ctx, out)
			if err != nil {
				return zero, err
			}
			if d.Value >= threshold {
				return out, nil
			}
		}
		return out, nil
	}}
}
