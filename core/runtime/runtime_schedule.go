package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// ToolFunc executes one governed tool call. The cancel shield and the
// journal reach the scheduler as values of this shape; a leaf cannot import
// the packages that build them.
type ToolFunc func(ctx context.Context, call types.ToolUse) (types.ToolResult, error)

// ToolMiddleware wraps a ToolFunc, the way the shield middleware does.
type ToolMiddleware func(next ToolFunc) ToolFunc

// SchedulerConfig carries the batch's wiring: the per-call effect lookup,
// the journal and its key and fingerprint derivations, and the resolved
// strategy - Parallel is the profile's ParallelTools capability combined
// with the sequential hint, MaxParallel the resolved cap.
type SchedulerConfig struct {
	EffectOf    func(types.ToolUse) types.Effect
	Shield      ToolMiddleware
	Journal     stores.Journal
	Key         func(types.ToolUse) types.CallKey
	Fingerprint func(types.ToolUse) stores.Fingerprint
	Parallel    bool
	MaxParallel int
}

// Schedule executes one batch of tool calls. ReadOnly calls run
// concurrently, at most MaxParallel at a time, when the resolved strategy
// allows parallel tools; every other effect runs sequentially in call
// order after the read-only group, each journaled reserve → call →
// complete. One call's failure never cancels another: every call produces
// a result, and the first execution error is returned after the batch.
// A panicking call is contained at the batch boundary and renders as a
// Failed(Permanent) result; an execution error leaves the call's journal
// entry reserved for Verify to reconcile on resume.
// Results come back in call order, never completion order.
func Schedule(ctx context.Context, calls []types.ToolUse, exec ToolFunc, cfg SchedulerConfig) ([]types.ToolResult, error) {
	if cfg.Shield != nil {
		exec = cfg.Shield(exec)
	}
	results := make([]types.ToolResult, len(calls))
	if !cfg.Parallel {
		var batchErr error
		for i, call := range calls {
			res, err := execCall(ctx, call, exec, cfg)
			results[i] = res
			if err != nil && batchErr == nil {
				batchErr = err
			}
		}
		return results, batchErr
	}
	parallel := make([]int, 0, len(calls))
	sequential := make([]int, 0, len(calls))
	for i, call := range calls {
		if cfg.EffectOf(call) == types.ReadOnly {
			parallel = append(parallel, i)
			continue
		}
		sequential = append(sequential, i)
	}
	max := cfg.MaxParallel
	if max < 1 {
		max = 1
	}
	sem := make(chan struct{}, max)
	var wg sync.WaitGroup
	var once sync.Once
	var batchErr error
	for _, i := range parallel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			res, err := execCall(ctx, calls[i], exec, cfg)
			results[i] = res
			if err != nil {
				once.Do(func() { batchErr = err })
			}
		}()
	}
	wg.Wait()
	for _, i := range sequential {
		res, err := execCall(ctx, calls[i], exec, cfg)
		results[i] = res
		if err != nil && batchErr == nil {
			batchErr = err
		}
	}
	return results, batchErr
}

// execCall runs one call and contains a panic at the batch boundary: a
// panicking tool becomes a Failed(Permanent) result whose cause names the
// tool and the panic value, and the entry the journal reserve holds stays
// for Verify to reconcile.
func execCall(ctx context.Context, call types.ToolUse, exec ToolFunc, cfg SchedulerConfig) (res types.ToolResult, err error) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		res = types.ToolResult{
			ID:      call.ID,
			Outcome: types.Failed,
			Error:   &types.ToolError{Kind: types.Permanent, Message: fmt.Sprintf("tool %s panicked: %v", call.Name, r)},
		}
		err = &types.StepError{Step: call.Name, Err: fmt.Errorf("panic: %v", r)}
	}()
	return execOne(ctx, call, exec, cfg)
}

// execOne runs one call, replaying a recorded journal entry instead of
// executing when the journal already holds a completed one for the call's
// key. A reserved entry — a call whose earlier attempt never settled —
// re-executes on the same pinned key. An execution error leaves the
// reservation open; nothing records a result the call never settled, so
// Verify reconciles it through the journal's unknown set on resume.
func execOne(ctx context.Context, call types.ToolUse, exec ToolFunc, cfg SchedulerConfig) (types.ToolResult, error) {
	effect := types.ReadOnly
	if cfg.EffectOf != nil {
		effect = cfg.EffectOf(call)
	}
	if effect == types.ReadOnly || cfg.Journal == nil || cfg.Key == nil || cfg.Fingerprint == nil {
		return exec(ctx, call)
	}
	key := cfg.Key(call)
	entry, created, err := cfg.Journal.Reserve(ctx, key, call.Name, cfg.Fingerprint(call), json.RawMessage(call.Args))
	if err != nil {
		return types.ToolResult{}, err
	}
	if !created && entry.State == stores.Completed {
		return entry.Result, nil
	}
	res, err := exec(ctx, call)
	if err != nil {
		// The outcome is unknown: a reserved entry stays reserved and a
		// fresh one stays fresh, so Verify reconciles it through the
		// journal's unknown set on resume.
		return res, err
	}
	if cerr := cfg.Journal.Complete(ctx, key, res); cerr != nil {
		return res, cerr
	}
	return res, nil
}
