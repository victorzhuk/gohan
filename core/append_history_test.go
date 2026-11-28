package gohan

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/types"
)

// jumpAppender is a HistoryAppender whose store version does not advance by
// the appended message count: every append returns expected plus a fixed
// jump, so a driver that assumed an incremental version appends stale.
type jumpAppender struct {
	version  int64
	expected []int64
}

func (a *jumpAppender) Append(_ context.Context, expected int64, _ ...types.Message) (int64, error) {
	a.expected = append(a.expected, expected)
	if expected != a.version {
		return 0, fmt.Errorf("append at version %d: %w", expected, types.ErrVersionConflict)
	}
	a.version = expected + 7
	return a.version, nil
}

func TestHistoryAppendVersion(t *testing.T) {
	script := [][]types.ModelChunk{
		{toolCall("c1", "record")},
		{turnTextChunk("done")},
	}

	t.Run("before-batch shape chains the store version", func(t *testing.T) {
		effect := types.SideEffect
		app := &jumpAppender{}
		_, err := newNativeDrive(turnConfig{
			model:    (&scriptTurns{turns: script}).model(),
			assemble: turnAssemble(nil),
			tools:    turnToolset(&argsRecorder{}),
			maxTurns: 4,
			scheduler: runtime.SchedulerConfig{EffectOf: func(types.ToolUse) types.Effect {
				return effect
			}},
		}, nil).withLifecycle(NewLifecycle(WithLifecycleAppender(app))).drive(context.Background())
		if err != nil {
			t.Fatalf("drive: %v", err)
		}
		want := []int64{0, 7, 14}
		if !slices.Equal(app.expected, want) {
			t.Fatalf("appended expected versions = %v, want %v", app.expected, want)
		}
	})

	t.Run("step-end shape chains the store version", func(t *testing.T) {
		effect := types.ReadOnly
		app := &jumpAppender{}
		_, err := newNativeDrive(turnConfig{
			model:    (&scriptTurns{turns: script}).model(),
			assemble: turnAssemble(nil),
			tools:    turnToolset(&argsRecorder{}),
			maxTurns: 4,
			scheduler: runtime.SchedulerConfig{EffectOf: func(types.ToolUse) types.Effect {
				return effect
			}},
		}, nil).withLifecycle(NewLifecycle(WithLifecycleAppender(app))).drive(context.Background())
		if err != nil {
			t.Fatalf("drive: %v", err)
		}
		want := []int64{0, 7}
		if !slices.Equal(app.expected, want) {
			t.Fatalf("appended expected versions = %v, want %v", app.expected, want)
		}
	})
}
