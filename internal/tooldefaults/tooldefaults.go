// Package tooldefaults owns the neutral tool baseline: the per-effect
// timeout table and the inline output cap. Tool construction and the std
// presets both read from it, so one definition stays authoritative.
package tooldefaults

import (
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// MaxOutput is the tools spec's inline output cap: content beyond it
// moves to the output store.
const MaxOutput = 64 << 10

// Timeout returns the neutral default timeout for an effect class: 10s
// for ReadOnly and any unknown value, 30s for Idempotent, 60s for
// SideEffect.
func Timeout(e types.Effect) time.Duration {
	switch e {
	case types.SideEffect:
		return 60 * time.Second
	case types.Idempotent:
		return 30 * time.Second
	default:
		return 10 * time.Second
	}
}
