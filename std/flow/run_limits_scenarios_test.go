package flow

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

// waveBarrier counts fan-out children and holds each one until `at`
// children run at once or the guard elapses, so a test observes the real
// peak instead of guessing at scheduling.
type waveBarrier struct {
	mu      sync.Mutex
	counter fanCounter
	release chan struct{}
	once    sync.Once
	at      int
}

func newWaveBarrier(at int) *waveBarrier {
	return &waveBarrier{release: make(chan struct{}), at: at}
}

func (b *waveBarrier) child(_ context.Context, in string) (string, error) {
	b.counter.enter()
	defer b.counter.exit()
	if b.counter.peak() >= b.at {
		b.once.Do(func() { close(b.release) })
	}
	select {
	case <-b.release:
	case <-time.After(2 * time.Second):
	}
	return in, nil
}

func TestSubflowFanCap(t *testing.T) {
	t.Run("subflows.overlapping-wave-tree-cap", func(t *testing.T) {
		ctx := chains.WithRunLimits(t.Context(), types.RunLimits{MaxParallelChildren: 4})
		bar := newWaveBarrier(4)
		child := fanFlow[string, string]{fn: bar.child}
		mr := MapReduce(child, func(mids []string) (string, error) {
			return strings.Join(mids, "|"), nil
		})
		r1 := invokeAsync(t, mr, ctx, []string{"a", "b", "c", "d"})
		r2 := invokeAsync(t, mr, ctx, []string{"e", "f", "g", "h"})
		for i, r := range []fanResult[string]{<-r1, <-r2} {
			if r.err != nil {
				t.Fatalf("wave %d: %v", i+1, r.err)
			}
		}
		if peak := bar.counter.peak(); peak != 4 {
			t.Fatalf("peak concurrent children across waves = %d, want the tree cap 4", peak)
		}
	})

	t.Run("subflows.explicit-wave-cap", func(t *testing.T) {
		ctx := chains.WithRunLimits(t.Context(), types.RunLimits{MaxParallelChildren: 4})
		bar := newWaveBarrier(2)
		f := Fork(fanFlow[string, string]{fn: bar.child}, WithParallelism(2))
		res := <-invokeAsync(t, f, ctx, []string{"1", "2", "3", "4", "5", "6"})
		if res.err != nil {
			t.Fatalf("fork invoke: %v", res.err)
		}
		if peak := bar.counter.peak(); peak != 2 {
			t.Fatalf("peak concurrent children = %d, want the explicit cap 2 under a tree cap of 4", peak)
		}
	})

	t.Run("subflows.bare-recipe-cap", func(t *testing.T) {
		bar := newWaveBarrier(8)
		f := Fork(fanFlow[string, string]{fn: bar.child})
		res := <-invokeAsync(t, f, t.Context(), []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10"})
		if res.err != nil {
			t.Fatalf("fork invoke: %v", res.err)
		}
		if peak := bar.counter.peak(); peak != 8 {
			t.Fatalf("peak concurrent children = %d, want the bare default 8", peak)
		}
	})
}
