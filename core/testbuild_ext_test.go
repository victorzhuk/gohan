package gohan_test

import (
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
)

var testRunLimits = types.RunLimits{
	MaxTurns:            1 << 20,
	MaxToolCalls:        1 << 20,
	MaxCost:             1e9,
	MaxWallClock:        time.Hour,
	SoftRatio:           0.8,
	MaxDepth:            16,
	MaxParallelChildren: 64,
	MaxParallelTools:    16,
}

func testBuild(opts ...gohan.Option) (*gohan.Stack, error) {
	return gohan.Build(append([]gohan.Option{gohan.WithLimitBaseline(testRunLimits)}, opts...)...)
}
