package conformance

import (
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// testRunLimits mirrors the permissive baseline the core suite installs so
// conformance scenarios that do not exercise limits keep their prior
// unbounded behavior under strict limit resolution.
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
