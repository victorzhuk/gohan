// Package limit ships the run limit policy and the local MaxInFlight
// bulkhead. The policy reads the run's ledger from the invocation context
// and enforces the run's limits against it; the per-endpoint ceiling arrives
// as a constructor argument.
package limit

import (
	"context"
	"iter"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/internal/attemptkey"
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
// consumed so far, exactly once. When the context carries the run's
// resolved limits they govern the step; without them, or without a ledger
// in the context, the step keeps its configured behavior and forwards
// unchanged. When the call's context carries a served attempt record,
// usage settles at that endpoint's pricing instead of the configured
// value.
func Limits(l types.RunLimits, p types.Pricing) types.ModelMiddleware {
	return func(next types.ModelFunc) types.ModelFunc {
		return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				limits := l
				if resolved, ok := chains.RunLimitsFrom(ctx); ok {
					// The run's resolved limits govern; the captured value
					// only serves standalone use without a run context.
					limits = resolved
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
				// One allocation carries the call's context, its attempt
				// record and the usage it consumed, so the step's per-call
				// cost stays at a single allocation. The state answers the
				// attempt key through Context.Value, so wrappers above it
				// keep the record visible; an inherited record delegates.
				state := &callState{Context: callCtx}
				attempt, ok := chains.AttemptFrom(ctx)
				if !ok {
					attempt = &state.attempt
				} else {
					state.inherited = true
				}
				callCtx = state
				attempt.Meter()
				for chunk, cerr := range next(callCtx, req) {
					if cerr != nil {
						settleUsage(st, ctx, state.usage, req, p, attempt)
						yield(chunk, cerr)
						return
					}
					if chunk.Usage != nil {
						state.usage = *chunk.Usage
					}
					if !yield(chunk, nil) {
						settleUsage(st, ctx, state.usage, req, p, attempt)
						return
					}
					if callCtx.Err() != nil && ctx.Err() == nil {
						settleUsage(st, ctx, state.usage, req, p, attempt)
						yield(types.ModelChunk{}, &types.LimitExceededError{Limit: "MaxWallClock", Value: limits.MaxWallClock.Seconds()})
						return
					}
				}
				if callCtx.Err() != nil && ctx.Err() == nil {
					settleUsage(st, ctx, state.usage, req, p, attempt)
					yield(types.ModelChunk{}, &types.LimitExceededError{Limit: "MaxWallClock", Value: limits.MaxWallClock.Seconds()})
					return
				}
				settleUsage(st, ctx, state.usage, req, p, attempt)
				if err := st.AfterCharge(limits); err != nil {
					yield(types.ModelChunk{}, err)
				}
			}
		}
	}
}

// callState is one model call's per-call state: the call's context, the
// attempt record the call settles under, and the usage the call consumed.
// It is a single allocation, and it answers the attempt lookup, so the
// limit step costs no separate context value for the record.
type callState struct {
	context.Context
	inherited bool
	attempt   chains.Attempt
	usage     types.Usage
}

// Value answers the attempt key with the state's own record; when the
// caller attached a record of its own, the key delegates, so the inherited
// record stays the one downstream steps see. Wrappers above the state
// forward Value here, which keeps the record visible through every
// wrapper.
func (c *callState) Value(key any) any {
	if _, ok := key.(attemptkey.Key); ok && !c.inherited {
		return &c.attempt
	}
	return c.Context.Value(key)
}

// settleUsage charges the usage one model invocation consumed and records
// the run cost. The cache mark folds in first, so a served prefix prices
// at the cached rate; RecordCost dedupes, so composing paths can call it
// again without duplicating the metric.
func settleUsage(st *chains.LimitsState, ctx context.Context, u types.Usage, req types.ModelRequest, p types.Pricing, a *chains.Attempt) {
	if prof, ok := a.Served(); ok {
		p = prof.Pricing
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
			st, ok := chains.LimitsStateFrom(ctx)
			if !ok {
				return next(ctx, call)
			}
			if limits.MaxCost > 0 {
				if cost := st.TreeCost(); cost > limits.MaxCost {
					return types.ToolResult{}, &types.LimitExceededError{Limit: "MaxCost", Value: cost}
				}
			}
			if !st.ConsumeReservation(ctx) {
				if _, err := st.ChargeToolCall(limits, time.Now()); err != nil {
					return types.ToolResult{}, err
				}
			}
			remaining, err := st.WallClockLeft(limits, time.Now())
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
