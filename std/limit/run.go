// Package limit ships the run limit policy and the local MaxInFlight
// bulkhead. The policy reads the run's ledger from the invocation context
// and enforces the run's limits against it; the per-endpoint ceiling arrives
// as a constructor argument.
package limit

import (
	"context"
	"iter"
	"sync/atomic"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/internal/attemptkey"
	"github.com/victorzhuk/gohan/internal/tokenbound"
)

// Limits returns the model-chain limit step over the run's ledger. It
// charges the message's usage at message end through the pricing, warns
// once at the soft ratio and aborts on a hard cost overrun or an expired
// wall clock. Passing MaxTurns only records the counter: the driver ends
// the run at its effect boundary. Fallback and retry run inside the step,
// so a chunk is charged once no matter how many endpoints it took to
// serve. The assembly cache's outcome mark folds into the usage before
// the charge, so a served prefix prices at the cached rate. Every exit —
// the stream's end, a model error, a consumer break — charges the usage
// consumed so far, exactly once. A call that never reported usage
// settles nothing: the cache mark folds into a reported usage, never
// into an empty one. When the context carries the run's
// resolved limits they govern the step; without them, or without a ledger
// in the context, the step keeps its configured behavior and forwards
// unchanged. When the call's context carries a served attempt record,
// usage settles at that endpoint's pricing instead of the configured
// value.
func Limits(l types.RunLimits, p types.Pricing) types.ModelMiddleware {
	cfg := &config{limits: l, pricing: p}
	return func(next types.ModelFunc) types.ModelFunc {
		return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				limits := cfg.limits
				if resolved, ok := chains.RunLimitsFrom(ctx); ok {
					// The run's resolved limits govern; the captured value
					// only serves standalone use without a run context.
					limits = resolved
				}
				if bound, ok := tokenbound.Bound(ctx); ok {
					// The tree token bound crosses subflow boundaries
					// alone; no other field of the calling limits moves.
					limits.MaxTotalTokens = bound
				}
				st, ok := chains.LimitsStateFrom(ctx)
				if !ok {
					for chunk, err := range next(ctx, req) {
						if !yield(chunk, err) {
							return
						}
					}
					return
				}
				remaining, err := st.ChargeModelCall(limits, time.Now())
				if err != nil {
					yield(types.ModelChunk{}, err)
					return
				}
				callCtx, cancel := context.WithTimeout(ctx, remaining)
				defer cancel()
				// An inherited record stays the one downstream steps see:
				// it is already visible through the timeout wrapper and the
				// call settles under it. Without one, a fresh record is
				// materialized only when a step below first looks it up, so
				// a chain that never asks pays nothing for it. The call's
				// final usage reports through the loop and rides in the
				// call state, so a call that never reported usage settles
				// nothing.
				state := &callState{Context: callCtx}
				var attempt *chains.Attempt
				if inherited, ok := chains.AttemptFrom(ctx); ok {
					inherited.Meter()
					attempt = inherited
				} else {
					callCtx = state
				}
				for chunk, cerr := range next(callCtx, req) {
					if cerr != nil {
						settleUsage(st, ctx, state.usage, state.haveUsage, req, cfg.pricing, state, attempt)
						// The settled charge still warns at the threshold; the
						// attempt's own outcome stays the return value.
						_ = st.AfterChargeWithContext(ctx, limits)
						if callCtx.Err() != nil && ctx.Err() == nil {
							yield(types.ModelChunk{}, &types.LimitExceededError{Limit: "MaxWallClock", Value: limits.MaxWallClock.Seconds()})
							return
						}
						yield(chunk, cerr)
						return
					}
					if chunk.Usage != nil {
						state.usage = *chunk.Usage
						state.haveUsage = true
					}
					if !yield(chunk, nil) {
						settleUsage(st, ctx, state.usage, state.haveUsage, req, cfg.pricing, state, attempt)
						_ = st.AfterChargeWithContext(ctx, limits)
						return
					}
					if callCtx.Err() != nil && ctx.Err() == nil {
						settleUsage(st, ctx, state.usage, state.haveUsage, req, cfg.pricing, state, attempt)
						_ = st.AfterChargeWithContext(ctx, limits)
						yield(types.ModelChunk{}, &types.LimitExceededError{Limit: "MaxWallClock", Value: limits.MaxWallClock.Seconds()})
						return
					}
				}
				if callCtx.Err() != nil && ctx.Err() == nil {
					settleUsage(st, ctx, state.usage, state.haveUsage, req, cfg.pricing, state, attempt)
					_ = st.AfterChargeWithContext(ctx, limits)
					yield(types.ModelChunk{}, &types.LimitExceededError{Limit: "MaxWallClock", Value: limits.MaxWallClock.Seconds()})
					return
				}
				settleUsage(st, ctx, state.usage, state.haveUsage, req, cfg.pricing, state, attempt)
				if err := st.AfterChargeWithContext(ctx, limits); err != nil {
					yield(types.ModelChunk{}, err)
				}
			}
		}
	}
}

// config holds the constructor's limits and pricing behind one pointer,
// so closures capture eight bytes instead of copying both values at
// every level.
type config struct {
	limits  types.RunLimits
	pricing types.Pricing
}

// callState is one model call's fused context: it answers the attempt key
// through Context.Value, so wrappers above it keep the record visible and
// the step costs no separate context value for the record. The usage the
// call consumed rides in the same allocation, its presence held apart
// from its value so a reported zero still settles.
type callState struct {
	context.Context
	record    atomic.Pointer[chains.Attempt]
	usage     types.Usage
	haveUsage bool
}

// answer returns the call's attempt record, materializing it already
// metered on the first lookup; later lookups share the same record.
func (c *callState) answer() *chains.Attempt {
	a := c.record.Load()
	if a == nil {
		a = chains.NewAttempt()
		a.Meter()
		if c.record.CompareAndSwap(nil, a) {
			return a
		}
		a = c.record.Load()
	}
	return a
}

// Value answers the attempt key with the call's record; every other key
// forwards to the wrapped context.
func (c *callState) Value(key any) any {
	if _, ok := key.(attemptkey.Key); ok {
		return c.answer()
	}
	return c.Context.Value(key)
}

// settleUsage charges the usage one model invocation consumed and records
// the run cost. A call that reported no usage settles nothing: no cache
// mark invents spend for it. Presence is the flag, not the value, so a
// reported zero usage still settles. The cache mark folds in first, so a
// served prefix prices at the cached rate; RecordCost dedupes, so
// composing paths can call it again without duplicating the metric.
func settleUsage(
	st *chains.LimitsState,
	ctx context.Context,
	u types.Usage,
	reported bool,
	req types.ModelRequest,
	p types.Pricing,
	state *callState,
	a *chains.Attempt,
) {
	if !reported {
		return
	}
	if a == nil {
		a = state.record.Load()
	}
	if a != nil {
		if prof, ok := a.Served(); ok {
			p = prof.Pricing
		}
	}
	st.Charge(chains.ApplyCacheUsage(u, req), p)
	st.RecordCost(ctx)
}

// ToolLimits returns the tool-chain limit step over the run's ledger. It
// refuses a call once the tree's cost passed MaxCost, charges each call
// against the tool total — consuming a reserved batch slot when the call
// runs inside one — and bounds the call by the wall clock the run has
// left, so a tool's context is cancelled when the run overruns. It never
// refuses a call for a counter: ending the run on MaxTurns or MaxToolCalls
// belongs to the driver. When the context carries the run's resolved
// limits they govern the step; without them, or without a ledger in the
// context, the step keeps its configured behavior and forwards unchanged.
func ToolLimits(l types.RunLimits) types.ToolMiddleware {
	return func(next types.ToolFunc) types.ToolFunc {
		return func(ctx context.Context, call types.ToolUse) (res types.ToolResult, err error) {
			limits := l
			if resolved, ok := chains.RunLimitsFrom(ctx); ok {
				// The run's resolved limits govern; the captured value
				// only serves standalone use without a run context.
				limits = resolved
			}
			if bound, ok := tokenbound.Bound(ctx); ok {
				// The tree token bound crosses subflow boundaries
				// alone; no other field of the calling limits moves.
				limits.MaxTotalTokens = bound
			}
			st, ok := chains.LimitsStateFrom(ctx)
			if !ok {
				return next(ctx, call)
			}
			if limits.MaxCost > 0 {
				if cost := st.TreeCost(); cost > limits.MaxCost {
					return types.ToolResult{}, &types.LimitExceededError{Limit: "MaxCost", Value: cost}
				}
			}
			if limits.MaxTotalTokens > 0 {
				if total := st.TreeTokens(); total > int64(limits.MaxTotalTokens) {
					return types.ToolResult{}, &types.LimitExceededError{Limit: "MaxTotalTokens", Value: float64(total)}
				}
			}
			var remaining time.Duration
			if st.ConsumeReservation(ctx) {
				remaining, err = st.WallClockLeft(limits, time.Now())
			} else {
				remaining, err = st.ChargeToolCall(limits, time.Now())
			}
			if err != nil {
				return types.ToolResult{}, err
			}
			callCtx, cancel := context.WithTimeout(ctx, remaining)
			defer cancel()
			res, err = next(callCtx, call)
			if err != nil && callCtx.Err() != nil && ctx.Err() == nil {
				return types.ToolResult{}, &types.LimitExceededError{Limit: "MaxWallClock", Value: limits.MaxWallClock.Seconds()}
			}
			return res, err
		}
	}
}
