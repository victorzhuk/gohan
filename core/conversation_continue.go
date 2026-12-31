package gohan

import (
	"context"
	"errors"
	"iter"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// Continue runs one assistant turn on the session's existing history
// without appending input. It follows the same lifecycle, lease and
// idempotency rules as Send: a live lease refuses before anything starts,
// a handed-off session refuses with ErrSessionHandedOff, and a session
// without messages refuses with ErrEmptyHistory.
func (c *conversation) Continue(ctx context.Context, sessionID string) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		if err := requirePrincipal(ctx, c.allowAnonymous); err != nil {
			yield(nil, err)
			return
		}
		if err := c.checkAnonymousSession(ctx, sessionID); err != nil {
			yield(nil, err)
			return
		}
		// The gate is held from the control read through track, so a
		// takeover cannot interleave between the read and lease admission.
		gate := c.sessionGate(sessionID)
		gate.Lock()
		ctrl, err := c.sessionControl(ctx, sessionID)
		if err != nil {
			gate.Unlock()
			yield(nil, err)
			return
		}
		if ctrl == stores.ControlHuman {
			gate.Unlock()
			yield(nil, types.ErrSessionHandedOff)
			return
		}
		key, _ := IdempotencyKey(ctx)
		runID, rerr := newRunID()
		if rerr != nil {
			gate.Unlock()
			yield(nil, rerr)
			return
		}
		pre := NewPreemptor()
		if err := c.admitRun(runID, pre); err != nil {
			gate.Unlock()
			yield(nil, err)
			return
		}
		lease, serr := c.runs.Start(ctx, stores.Run{
			SessionID:      c.shadowSession(sessionID, runID),
			RunID:          runID,
			Flow:           c.spec,
			OperationID:    key,
			Mode:           c.runMode(),
			NoticeEndpoint: c.noticeEndpoint,
		}, stores.LeaseTTL)
		if serr != nil {
			c.dropRun(runID, pre)
			gate.Unlock()
			var exists stores.OperationExistsError
			if errors.As(serr, &exists) {
				if aerr := c.authorizeReplay(ctx, sessionID, exists.RunID); aerr != nil {
					yield(nil, aerr)
					return
				}
				c.reattach(ctx, exists.RunID, yield)
				return
			}
			yield(nil, serr)
			return
		}
		untrack := c.track(sessionID, runID)
		gate.Unlock()
		ctx = c.runIdentityCtx(ctx, runID, sessionID)
		hist, err := c.load(ctx, sessionID)
		if err == nil && len(hist.Messages) == 0 {
			err = types.ErrEmptyHistory
		}
		if err != nil {
			lc := NewLifecycle(c.verifyOptions([]LifecycleOption{WithLifecycleRuns(c.runs, lease), WithLifecycleNoticeEndpoint(c.noticeEndpoint), WithLifecycleApprovalPolicy(c.policySrc), WithLifecycleToolSpecs(c.toolSpecs)})...)
			if ferr := lc.finishRun(ctx, runtime.State{}, stores.Failed, nil, types.StopFailed); ferr != nil {
				err = ferr
			}
			untrack()
			c.dropRun(runID, pre)
			yield(nil, err)
			return
		}
		defer untrack()
		c.stream(ctx, lease, sessionID, nil, pre, yield)
	}
}
