package std

import (
	"time"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/internal/tooldefaults"
)

// ToolDefaults is the policy copy of the neutral tool baseline: one
// timeout per effect class and the inline output cap. A preset carries
// one so a service reads, edits and re-wires the values in place instead
// of reaching into core.
type ToolDefaults struct {
	ReadOnlyTimeout   time.Duration
	IdempotentTimeout time.Duration
	SideEffectTimeout time.Duration
	MaxOutput         int
}

// Timeout returns the timeout for an effect class; the zero value and any
// unknown effect resolve to ReadOnlyTimeout.
func (d ToolDefaults) Timeout(e types.Effect) time.Duration {
	switch e {
	case types.SideEffect:
		return d.SideEffectTimeout
	case types.Idempotent:
		return d.IdempotentTimeout
	default:
		return d.ReadOnlyTimeout
	}
}

// DefaultToolDefaults is the neutral baseline the presets carry. It
// mirrors the immutable source in internal/tooldefaults. NewTool keeps
// its own pre-stack defaults, so editing this value tunes what presets
// advertise, not what NewTool derives.
var DefaultToolDefaults = ToolDefaults{
	ReadOnlyTimeout:   tooldefaults.Timeout(types.ReadOnly),
	IdempotentTimeout: tooldefaults.Timeout(types.Idempotent),
	SideEffectTimeout: tooldefaults.Timeout(types.SideEffect),
	MaxOutput:         tooldefaults.MaxOutput,
}
