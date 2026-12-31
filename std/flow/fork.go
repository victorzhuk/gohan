package flow

import (
	"context"
	"errors"
	"strconv"
	"sync"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// defaultParallelism is the per-wave cap a fan-out applies when the caller
// sets none.
const defaultParallelism = 8

// FanOption configures a fan-out wave's failure policy and concurrency cap.
type FanOption func(*fanConfig)

// fanConfig holds the wave's failure policy and per-wave child cap.
type fanConfig struct {
	onError     types.OnError
	parallelism int
	explicit    bool
}

func newFanConfig(opts []FanOption) fanConfig {
	c := fanConfig{parallelism: defaultParallelism}
	for _, opt := range opts {
		opt(&c)
	}
	if c.parallelism <= 0 {
		c.parallelism = defaultParallelism
	}
	return c
}

// WithOnError selects the wave's failure policy; FailFast is the default.
func WithOnError(e types.OnError) FanOption {
	return func(c *fanConfig) { c.onError = e }
}

// WithParallelism caps the children running concurrently per wave; queued
// children start as running ones finish. Values n <= 0 are ignored and keep
// the default of 8. The cap only tightens: a run-tree gate in the context
// keeps bounding the wave.
func WithParallelism(n int) FanOption {
	return func(c *fanConfig) {
		if n > 0 {
			c.parallelism = n
			c.explicit = true
		}
	}
}

// Fork returns a Flow over input slices that invokes child once per input.
// Results land at their input positions regardless of completion order. A
// run-tree gate in the context bounds the children of every overlapping
// wave of the tree together; without one, a bare recipe shares its
// construction cap across concurrent invocations.
func Fork[In, Out any](child gohan.Flow[In, Out], opts ...FanOption) gohan.Flow[[]In, []Out] {
	c := newFanConfig(opts)
	sem := make(chan struct{}, c.parallelism)
	return fanFlow[[]In, []Out]{
		fn: func(ctx context.Context, in []In) ([]Out, error) {
			return runFan(ctx, c, sem, in, func(ctx context.Context, _ int, v In) (Out, error) {
				return child.Invoke(ctx, v)
			})
		},
	}
}

// fanWave resolves one invocation's wave cap and its run-tree gate. A gate
// in the context admits the children of every overlapping wave of the tree
// through one shared cap, so the wave's own cap tightens to the gate
// capacity; an explicit cap only tightens further, and without one the
// wave defaults to the run's resolved MaxParallelChildren. A recipe with
// no run-limit context and no explicit cap keeps the shared construction
// semaphore.
func fanWave(ctx context.Context, c fanConfig, sem chan struct{}) (*chains.TreeGate, chan struct{}, error) {
	gate, hasGate := chains.TreeGateFrom(ctx)
	waveCap := c.parallelism
	if !c.explicit {
		if limits, ok := chains.RunLimitsFrom(ctx); ok && limits.MaxParallelChildren > 0 {
			waveCap = limits.MaxParallelChildren
		}
	}
	if hasGate {
		waveCap = min(waveCap, gate.Capacity())
	}
	if waveCap <= 0 {
		return nil, nil, errors.New("flow.fork: zero run-tree gate capacity")
	}
	if hasGate {
		return gate, make(chan struct{}, waveCap), nil
	}
	if c.explicit {
		return nil, sem, nil
	}
	if limits, ok := chains.RunLimitsFrom(ctx); ok && limits.MaxParallelChildren > 0 {
		return nil, make(chan struct{}, waveCap), nil
	}
	return nil, sem, nil
}

// runFan invokes child for every input under the wave's cap. Under FailFast
// the first error cancels the siblings and is returned; under Collect every
// child settles, failed positions hold nil in the returned
// *types.PartialError, and the failures come back keyed by input position.
// A cancelled wave ctx cancels the children and returns the ctx error, and
// the caller's return waits for every started child. A child runs only
// after it holds the run-tree gate and releases the gate on completion or
// cancellation, so overlapping waves never exceed the tree cap and
// cancellation leaks no slot.
func runFan[In, Mid any](ctx context.Context, c fanConfig, sem chan struct{}, in []In, child func(context.Context, int, In) (Mid, error)) ([]Mid, error) {
	gate, wave, err := fanWave(ctx, c, sem)
	if err != nil {
		return nil, err
	}
	results := make([]Mid, len(in))
	errs := make([]error, len(in))
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg       sync.WaitGroup
		once     sync.Once
		firstErr error
	)
launch:
	for i := range in {
		if ctx.Err() != nil {
			break
		}
		select {
		case wave <- struct{}{}:
		default:
			select {
			case wave <- struct{}{}:
			case <-runCtx.Done():
				break launch
			}
		}
		if c.onError == types.FailFast && runCtx.Err() != nil {
			<-wave
			break launch
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			defer func() { <-wave }()
			if gate != nil {
				if !gate.Acquire(runCtx) {
					errs[i] = runCtx.Err()
					return
				}
				defer gate.Release()
			}
			results[i], errs[i] = child(runCtx, i, in[i])
			if errs[i] != nil && c.onError == types.FailFast {
				once.Do(func() { firstErr = errs[i]; cancel() })
			}
		}(i)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.onError == types.Collect {
		for _, err := range errs {
			var suspend *types.SuspendError
			if err != nil && errors.As(err, &suspend) {
				return nil, err
			}
		}
		var failed []error
		for i, err := range errs {
			if err != nil {
				failed = append(failed, &types.StepError{Step: strconv.Itoa(i), Err: err})
			}
		}
		if len(failed) > 0 {
			seen := make([]any, len(results))
			for i, r := range results {
				if errs[i] != nil {
					seen[i] = nil
					continue
				}
				seen[i] = r
			}
			return nil, &types.PartialError{Results: seen, Errors: failed}
		}
	}
	return results, nil
}

// fanFlow adapts a plain function to the Flow contract without the runtime
// stepper; a plain function has no checkpoint to resume from, so Resume
// refuses rather than re-executing the wave.
type fanFlow[In, Out any] struct {
	fn func(context.Context, In) (Out, error)
}

func (f fanFlow[In, Out]) Invoke(ctx context.Context, in In) (Out, error) {
	return f.fn(ctx, in)
}

func (fanFlow[In, Out]) Resume(context.Context, types.ResumeToken, stores.ResumeInput) (Out, error) {
	var zero Out
	return zero, types.ErrNotSuspendable
}
