package flow

import (
	"context"

	gohan "github.com/victorzhuk/gohan/core"
)

// Pipeline composes two flows sequentially: the first flow's output feeds
// the second. A first-flow error stops the composition before the second
// flow runs.
func Pipeline[A, B, C any](f gohan.Flow[A, B], g gohan.Flow[B, C]) gohan.Flow[A, C] {
	return fanFlow[A, C]{fn: func(ctx context.Context, in A) (C, error) {
		var zero C
		mid, err := f.Invoke(ctx, in)
		if err != nil {
			return zero, err
		}
		return g.Invoke(ctx, mid)
	}}
}
