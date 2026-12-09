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
// A finished or failed run with nothing left to replay resolves from its
// stored row, so a late attach returns instead of waiting; a suspended run
// waits for its resume unless the replay already carried the Suspended
// event. It yields the full stores.Event so Meta.Seq and the tree fields
// survive. A refused caller gets one error tuple and no event.
func (c *conversation) AttachStream(ctx context.Context, runID string, afterSeq int64) iter.Seq2[stores.Event, error] {
	return func(yield func(stores.Event, error) bool) {
		run, err := c.authorizeAttach(ctx, runID)
		if err != nil {
			yield(stores.Event{}, err)
			return
		}
		c.mu.Lock()
		local := c.live[run.SessionID] == run.RunID
		c.mu.Unlock()
		seq := afterSeq
		// Local wakeups only reach same-instance waiters; the ticker makes
		// a second conversation over the shared event log catch up too.
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for first := true; ; first = false {
			wake, stop := c.subscribe(runID)
			terminal, advanced, ok := c.replayStream(ctx, runID, &seq, yield)
			if !ok || terminal {
				stop()
				return
			}
			if !advanced {
				// Nothing replayed, so the run's boundary comes from its
				// stored row instead of a marker: the attach-time row on the
				// first pass, and once the driver here has untracked the
				// run, a fresh read of that row.
				if first && runBoundary(run.State) {
					stop()
					return
				}
				if local && !c.tracks(run.SessionID, run.RunID) {
					if fresh, ferr := c.runByID(ctx, runID); ferr == nil && runBoundary(fresh.State) {
						stop()
						return
					}
				}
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
// session, then the session owner. It returns the row it loaded, so the
// attach can resolve the run's boundary from the attach-time state. A run
// whose row or session cannot be read fails closed rather than streaming
// to an unverified caller.
func (c *conversation) authorizeAttach(ctx context.Context, runID string) (stores.Run, error) {
	p, ok := types.PrincipalFrom(ctx)
	if !ok {
		return stores.Run{}, types.ErrNoPrincipal
	}
	run, err := c.runByID(ctx, runID)
	if err != nil {
		return stores.Run{}, fmt.Errorf("attach run %s: %w", runID, err)
	}
	if err := authorizeSession(ctx, sessionOwnerReader(c.log), p, run.SessionID, types.ScopeSessionRead); err != nil {
		return stores.Run{}, fmt.Errorf("attach run %s: %w", runID, err)
	}
	return run, nil
}

// runByID reads one run row through the optional ByID surface.
func (c *conversation) runByID(ctx context.Context, runID string) (stores.Run, error) {
	byID, ok := c.runs.(runByIDReader)
	if !ok {
		return stores.Run{}, fmt.Errorf("run %s: run lookup is not wired: %w", runID, types.ErrSessionForbidden)
	}
	return byID.ByID(ctx, runID)
}

// runBoundary reports whether the row's state ends an attach sequence from
// durable state alone. A finished or failed run has no further events. A
// suspended run does not: its boundary is the recorded Suspended event, and
// a cursor past it must wait for the resume instead of treating the
// suspension as the run's end, or a resume racing this attach would be
// missed.
func runBoundary(state stores.RunState) bool {
	switch state {
	case stores.Finished, stores.Failed:
		return true
	default:
		return false
	}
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
