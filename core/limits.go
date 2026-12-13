package gohan

import (
	"fmt"
	"math"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// Defaults for the fields a preset may leave zero. MaxCost,
// MaxSandboxSeconds, ConsumerStall and MaxTotalTokens have no default:
// zero stays unbounded.
const (
	defaultMaxTurns     = 20
	defaultMaxToolCalls = 50
	defaultMaxWallClock = 10 * time.Minute
	defaultSoftRatio    = 0.8
	defaultMaxBlobBytes = 256 << 20
)

// WithLimits installs the run limits for one flow. The last entry for the
// same flow wins, and a named entry overrides the installed baseline
// regardless of option order. A zero field in the entry inherits the
// baseline, except MaxCost, MaxSandboxSeconds, ConsumerStall and
// MaxTotalTokens, where zero stays unbounded. A registered flow with no
// entry and no baseline fails Build, because unbounded runs are never
// implicit.
func WithLimits(flow string, limits types.RunLimits) Option {
	return func(c *config) error {
		if c.limits == nil {
			c.limits = make(map[string]types.RunLimits)
		}
		c.limits[flow] = limits
		return nil
	}
}

// WithLimitBaseline installs the baseline every flow without a named
// WithLimits entry resolves from: the value a preset's Options carries, or
// a caller-supplied set. The last baseline option wins. A registered flow
// with neither a named entry nor a baseline fails Build, because unbounded
// runs are never implicit.
func WithLimitBaseline(baseline types.RunLimits) Option {
	return func(c *config) error {
		c.baseline = baseline
		c.hasBaseline = true
		return nil
	}
}

// resolveLimits resolves one flow's effective RunLimits: the named
// override when present, else the baseline. In an override, a zero
// MaxTurns, MaxToolCalls, MaxWallClock, SoftRatio, MaxDepth,
// MaxParallelChildren, MaxParallelTools or MaxBlobBytes inherits the
// baseline, and a still-zero value takes the documented default; zero
// MaxCost, MaxSandboxSeconds, ConsumerStall and MaxTotalTokens stays
// unbounded and never inherits. Without an override the baseline stands under the same
// defaults. A flow with neither, or an all-zero named set without a
// baseline, fails before defaulting. Negative or nonfinite bounds and a
// SoftRatio outside [0, 1] fail naming the flow.
func resolveLimits(flow string, named types.RunLimits, hasNamed bool, baseline types.RunLimits, hasBaseline bool) (types.RunLimits, error) {
	if !hasNamed && !hasBaseline {
		return types.RunLimits{}, fmt.Errorf("gohan: flow %q: unbounded run limits", flow)
	}
	if hasNamed && !hasBaseline && named == (types.RunLimits{}) {
		return types.RunLimits{}, fmt.Errorf("gohan: flow %q: unbounded run limits", flow)
	}
	l := named
	if !hasNamed {
		l = baseline
	} else if hasBaseline {
		if l.MaxTurns == 0 {
			l.MaxTurns = baseline.MaxTurns
		}
		if l.MaxToolCalls == 0 {
			l.MaxToolCalls = baseline.MaxToolCalls
		}
		if l.MaxWallClock == 0 {
			l.MaxWallClock = baseline.MaxWallClock
		}
		if l.SoftRatio == 0 {
			l.SoftRatio = baseline.SoftRatio
		}
		if l.MaxDepth == 0 {
			l.MaxDepth = baseline.MaxDepth
		}
		if l.MaxParallelChildren == 0 {
			l.MaxParallelChildren = baseline.MaxParallelChildren
		}
		if l.MaxParallelTools == 0 {
			l.MaxParallelTools = baseline.MaxParallelTools
		}
		if l.MaxBlobBytes == 0 {
			l.MaxBlobBytes = baseline.MaxBlobBytes
		}
	}
	if err := rejectInvalidLimits(flow, l); err != nil {
		return types.RunLimits{}, err
	}
	if l.MaxTurns == 0 {
		l.MaxTurns = defaultMaxTurns
	}
	if l.MaxToolCalls == 0 {
		l.MaxToolCalls = defaultMaxToolCalls
	}
	if l.MaxWallClock == 0 {
		l.MaxWallClock = defaultMaxWallClock
	}
	if l.SoftRatio == 0 {
		l.SoftRatio = defaultSoftRatio
	}
	if l.MaxBlobBytes == 0 {
		l.MaxBlobBytes = defaultMaxBlobBytes
	}
	if l.MaxDepth <= 0 || l.MaxParallelChildren <= 0 || l.MaxParallelTools <= 0 {
		return types.RunLimits{}, fmt.Errorf("gohan: flow %q: unbounded run limits", flow)
	}
	return l, nil
}

func rejectInvalidLimits(flow string, l types.RunLimits) error {
	switch {
	case l.MaxTurns < 0:
		return fmt.Errorf("gohan: flow %q: MaxTurns %d: value must not be negative", flow, l.MaxTurns)
	case l.MaxToolCalls < 0:
		return fmt.Errorf("gohan: flow %q: MaxToolCalls %d: value must not be negative", flow, l.MaxToolCalls)
	case l.MaxCost < 0:
		return fmt.Errorf("gohan: flow %q: MaxCost %g: value must not be negative", flow, l.MaxCost)
	case math.IsNaN(l.MaxCost) || math.IsInf(l.MaxCost, 1):
		return fmt.Errorf("gohan: flow %q: MaxCost %g: value must be finite", flow, l.MaxCost)
	case l.MaxWallClock < 0:
		return fmt.Errorf("gohan: flow %q: MaxWallClock %s: value must not be negative", flow, l.MaxWallClock)
	case math.IsNaN(l.SoftRatio) || l.SoftRatio < 0 || l.SoftRatio > 1:
		return fmt.Errorf("gohan: flow %q: SoftRatio %g: value must be in [0, 1]", flow, l.SoftRatio)
	case l.MaxDepth < 0:
		return fmt.Errorf("gohan: flow %q: MaxDepth %d: value must not be negative", flow, l.MaxDepth)
	case l.MaxParallelChildren < 0:
		return fmt.Errorf("gohan: flow %q: MaxParallelChildren %d: value must not be negative", flow, l.MaxParallelChildren)
	case l.MaxParallelTools < 0:
		return fmt.Errorf("gohan: flow %q: MaxParallelTools %d: value must not be negative", flow, l.MaxParallelTools)
	case l.ConsumerStall < 0:
		return fmt.Errorf("gohan: flow %q: ConsumerStall %s: value must not be negative", flow, l.ConsumerStall)
	case l.MaxSandboxSeconds < 0:
		return fmt.Errorf("gohan: flow %q: MaxSandboxSeconds %g: value must not be negative", flow, l.MaxSandboxSeconds)
	case math.IsNaN(l.MaxSandboxSeconds) || math.IsInf(l.MaxSandboxSeconds, 1):
		return fmt.Errorf("gohan: flow %q: MaxSandboxSeconds %g: value must be finite", flow, l.MaxSandboxSeconds)
	case l.MaxBlobBytes < 0:
		return fmt.Errorf("gohan: flow %q: MaxBlobBytes %d: value must not be negative", flow, l.MaxBlobBytes)
	case l.MaxTotalTokens < 0:
		return fmt.Errorf("gohan: flow %q: MaxTotalTokens %d: value must not be negative", flow, l.MaxTotalTokens)
	}
	return nil
}
