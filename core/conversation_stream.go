package gohan

import (
	"context"
	"fmt"
	"iter"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// MetaStream is the optional meta-preserving attach surface on a
// Conversation. A transport needs stores.Event.Meta for the SSE id and the
// nested-run identity; Attach yields payloads only.
type MetaStream interface {
	AttachStream(ctx context.Context, runID string, afterSeq int64) iter.Seq2[stores.Event, error]
}

// AttachStream mirrors Attach: it subscribes before replaying, follows live
// events with the same cross-instance ticker, and stops at the run boundary.
// It yields the full stores.Event so Meta.Seq and the tree fields survive.
// A refused caller gets one error tuple and no event.
func (c *conversation) AttachStream(ctx context.Context, runID string, afterSeq int64) iter.Seq2[stores.Event, error] {
	return func(yield func(stores.Event, error) bool) {
		if err := c.authorizeAttach(ctx, runID); err != nil {
			yield(stores.Event{}, err)
			return
		}
		seq := afterSeq
		// Local wakeups only reach same-instance waiters; the ticker makes
		// a second conversation over the shared event log catch up too.
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			wake, stop := c.subscribe(runID)
			terminal, advanced, ok := c.replayStream(ctx, runID, &seq, yield)
			if !ok || terminal {
				stop()
				return
			}
			// The run can complete between the last relay and this check;
			// replaying once more first keeps that tail from being lost.
			if !advanced && c.runEnded(runID) {
				stop()
				return
			}
			if advanced {
				stop()
				continue
			}
			// The subscription stays registered across the select, or a
			// notify arriving now would close a channel nobody waits on
			// and the sequence would sleep past the run's end.
			select {
			case <-wake:
				stop()
			case <-ticker.C:
				stop()
			case <-ctx.Done():
				stop()
				yield(stores.Event{}, ctx.Err())
				return
			}
		}
	}
}

// authorizeAttach admits the caller to the run's session before the attach
// subscribes or reads an event: an actual principal, the run row for its
// session, then the session owner. A run whose row or session cannot be
// read fails closed rather than streaming to an unverified caller.
func (c *conversation) authorizeAttach(ctx context.Context, runID string) error {
	p, ok := types.PrincipalFrom(ctx)
	if !ok {
		return types.ErrNoPrincipal
	}
	byID, ok := c.runs.(runByIDReader)
	if !ok {
		return fmt.Errorf("attach run %s: run lookup is not wired: %w", runID, types.ErrSessionForbidden)
	}
	run, err := byID.ByID(ctx, runID)
	if err != nil {
		return fmt.Errorf("attach run %s: %w", runID, err)
	}
	if err := authorizeSession(ctx, sessionOwnerReader(c.log), p, run.SessionID, types.ScopeSessionRead); err != nil {
		return fmt.Errorf("attach run %s: %w", runID, err)
	}
	return nil
}

// replayStream delivers the events the log holds past *seq, advancing it. It
// reports whether a terminal record went out, whether anything was delivered
// at all, and whether the consumer kept taking events.
func (c *conversation) replayStream(ctx context.Context, runID string, seq *int64, yield func(stores.Event, error) bool) (terminal, advanced, live bool) {
	for e, err := range c.events.Read(ctx, runID, *seq) {
		if err != nil {
			yield(stores.Event{}, err)
			return false, advanced, false
		}
		if !yield(e, nil) {
			return false, advanced, false
		}
		*seq = e.Meta.Seq
		advanced = true
		switch e.Payload.(type) {
		case Done, Suspended, TerminalError:
			// A reattaching client stops at the run's boundary: after a
			// Done, a suspension or the failure terminal it must not be
			// handed records from beyond it in this invocation.
			return true, true, true
		}
	}
	return false, advanced, true
}
