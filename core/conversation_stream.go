package gohan

import (
	"context"
	"errors"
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
		seq := afterSeq
		// Local wakeups only reach same-instance waiters; the ticker makes
		// a second conversation over the shared event log catch up too.
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			wake, stop := c.subscribe(runID)
			terminal, advanced, ok := c.replayStream(ctx, run, &seq, yield)
			if !ok {
				stop()
				return
			}
			if terminal {
				stop()
				return
			}
			if runBoundary(run.State) {
				stop()
				c.awaitTerminalEvent(ctx, run, &seq, yield)
				return
			}
			if !advanced {
				fresh, ferr := c.runByID(ctx, runID)
				if ferr != nil {
					stop()
					yield(stores.Event{}, fmt.Errorf("attach run %s: %w", runID, ferr))
					return
				}
				if runBoundary(fresh.State) {
					stop()
					c.awaitTerminalEvent(ctx, fresh, &seq, yield)
					return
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

// terminalPublicationWait bounds how long a terminal row waits for its
// terminal record to become visible in the event log. Tests shorten it to
// exercise the missing-record path without changing public configuration.
var terminalPublicationWait = completionBound

// terminalPublicationPoll is one wait iteration's re-read interval.
const terminalPublicationPoll = 10 * time.Millisecond

// awaitTerminalEvent delivers events past *seq until a terminal record is
// visible or the run ends without one. A terminal record at or before *seq
// satisfies the boundary; a newer one is replayed through yield rather than
// dropped. The wait is bounded by terminalPublicationWait and ctx, and
// reports types.ErrTerminalEventMissing only after the bound.
func (c *conversation) awaitTerminalEvent(ctx context.Context, run stores.Run, seq *int64, yield func(stores.Event, error) bool) {
	deadline := time.Now().Add(terminalPublicationWait)
	var scan int64
	for {
		if err := ctx.Err(); err != nil {
			yield(stores.Event{}, err)
			return
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			yield(stores.Event{}, types.ErrTerminalEventMissing)
			return
		}
		seen := false
		var readErr error
		for {
			readCtx, cancel := context.WithDeadline(ctx, deadline)
			seen = false
			readErr = nil
			for e, err := range c.events.Read(readCtx, run.RunID, scan) {
				if err != nil {
					readErr = err
					break
				}
				scan = max(scan, e.Meta.Seq)
				if e.Meta.Seq <= *seq {
					switch e.Payload.(type) {
					case Done, TerminalError:
						seen = true
					}
					continue
				}
				if _, feedback := e.Payload.(types.FeedbackRecorded); feedback && runBoundary(run.State) {
					continue
				}
				if !yield(e, nil) {
					cancel()
					return
				}
				*seq = e.Meta.Seq
				switch e.Payload.(type) {
				case Done, Suspended, TerminalError:
					cancel()
					return
				}
			}
			cancel()
			if readErr == nil {
				break
			}
			if !errors.Is(readErr, stores.ErrStaleCursor) || scan >= *seq {
				break
			}
			next, err := c.earliestReadableCursor(ctx, run.RunID, scan, *seq, deadline)
			if err != nil {
				readErr = err
				break
			}
			scan = next
		}
		if readErr != nil {
			if err := ctx.Err(); err != nil {
				yield(stores.Event{}, err)
				return
			}
			if errors.Is(readErr, context.DeadlineExceeded) {
				yield(stores.Event{}, types.ErrTerminalEventMissing)
				return
			}
			yield(stores.Event{}, readErr)
			return
		}
		if seen {
			return
		}
		timer := time.NewTimer(min(remaining, terminalPublicationPoll))
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			yield(stores.Event{}, ctx.Err())
			return
		}
	}
}

// earliestReadableCursor finds the smallest cursor above stale that the log
// serves without a stale error, bounded by the caller cursor. Each probe
// reads only its first tuple under the same deadline.
func (c *conversation) earliestReadableCursor(ctx context.Context, runID string, stale, bound int64, deadline time.Time) (int64, error) {
	lo, hi := stale, bound
	for hi-lo > 1 {
		mid := lo + (hi-lo)/2
		ok, err := c.cursorReadable(ctx, runID, mid, deadline)
		if err != nil {
			return 0, err
		}
		if ok {
			hi = mid
		} else {
			lo = mid
		}
	}
	return hi, nil
}

// cursorReadable reports whether the log serves afterSeq. A stale cursor is
// a negative answer; any other read error propagates.
func (c *conversation) cursorReadable(ctx context.Context, runID string, afterSeq int64, deadline time.Time) (bool, error) {
	readCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	for _, err := range c.events.Read(readCtx, runID, afterSeq) {
		if err == nil {
			return true, nil
		}
		if errors.Is(err, stores.ErrStaleCursor) {
			return false, nil
		}
		return false, err
	}
	return true, nil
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
func (c *conversation) replayStream(ctx context.Context, run stores.Run, seq *int64, yield func(stores.Event, error) bool) (terminal, advanced, live bool) {
	for e, err := range c.events.Read(ctx, run.RunID, *seq) {
		if err != nil {
			yield(stores.Event{}, err)
			return false, advanced, false
		}
		// A cursor at or beyond Done can still see log-only feedback.
		if _, feedback := e.Payload.(types.FeedbackRecorded); feedback && runBoundary(run.State) {
			continue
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
