// Package guards holds the guard contracts shared by the driver and the
// std policy packages. The stage enum and the blocked error live in
// core/types: they predate this package and are referenced, not redeclared.
package guards

import (
	"context"
	"errors"

	"github.com/victorzhuk/gohan/core/types"
)

// GuardAction is what a guard decided about the guarded content.
type GuardAction int

const (
	// Pass lets the content through unchanged. It is the enum's zero
	// value, so a verdict nobody decided reads as Pass: consumers must
	// route Undecided decisions to their stage's block path, and a
	// decider that means Pass reports it with Confidence 1.
	Pass GuardAction = iota
	// Rewrite replaces the content and continues.
	Rewrite
	// Block rejects the content.
	Block
)

// GuardVerdict is the decision value a guard returns.
type GuardVerdict struct {
	Action GuardAction
	// Blocks carries the rewritten content when Action is Rewrite.
	Blocks []types.Block
	Reason string
}

// Undecided reports a decision nobody made: the zero-value verdict (Pass
// without Blocks) at zero confidence. Guards report Confidence 1, so an
// absent confidence marks a lost verdict. Sites that turn a verdict into
// "content passes" treat Undecided as a Block at their stage; a
// deliberate Pass keeps its confidence.
func Undecided(d types.Decision[GuardVerdict]) bool {
	return d.Confidence <= 0 && d.Value.Action == Pass && len(d.Value.Blocks) == 0
}

// GuardInput is the state a guard decides on.
type GuardInput struct {
	Stage  types.GuardStage
	Blocks []types.Block
	Blobs  []types.Blob
	Origin types.Origin
	Run    types.RunInfo
}

// Guard decides on guarded content at one stage. Errors fail closed at
// the call site.
type Guard = types.Decider[GuardInput, GuardVerdict]

// OutputMode selects buffered or windowed output guarding. Buffered with
// Window 0 is the unguarded-in-effect default for intermediate turns.
type OutputMode struct {
	Buffered bool
	Window   int
}

// Fallback answers a GuardBlockedError with the message the caller sees
// instead of the blocked content.
type Fallback func(ctx context.Context, err *types.GuardBlockedError) types.Message

// BlockedFromError converts a guard error into the block the stage takes.
func BlockedFromError(stage types.GuardStage, err error) *types.GuardBlockedError {
	if err == nil {
		return nil
	}
	var gb *types.GuardBlockedError
	if errors.As(err, &gb) {
		return gb
	}
	return &types.GuardBlockedError{Stage: stage, Reason: err.Error(), Err: err}
}
