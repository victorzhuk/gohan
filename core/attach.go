package gohan

import (
	"context"
	"iter"
)

// Attach streams one run's events from afterSeq onward through
// AttachStream, yielding payloads only: the events the log already holds
// first, then live ones as the run records them, with no gap or duplicate.
// The sequence ends at the run's boundary: a Done, a Suspended event or a
// TerminalError record; a cancelled context surfaces as a final
// context.Canceled tuple. A caller refused admission gets one error tuple
// carrying ErrNoPrincipal, ErrSessionForbidden or the lookup failure.
func (c *conversation) Attach(ctx context.Context, runID string, afterSeq int64) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		for ev, err := range c.AttachStream(ctx, runID, afterSeq) {
			if err != nil {
				yield(nil, err)
				return
			}
			if !yield(ev.Payload, nil) {
				return
			}
		}
	}
}

// subscribe registers a wake channel for the run; stop unregisters it.
// Subscribe before replaying, or an event recorded between the replay and
// the wait would sleep past its own delivery.
func (c *conversation) subscribe(runID string) (wake chan struct{}, stop func()) {
	ch := make(chan struct{})
	c.mu.Lock()
	if c.waiters == nil {
		c.waiters = map[string]map[chan struct{}]struct{}{}
	}
	set := c.waiters[runID]
	if set == nil {
		set = map[chan struct{}]struct{}{}
		c.waiters[runID] = set
	}
	set[ch] = struct{}{}
	c.mu.Unlock()
	return ch, func() {
		c.mu.Lock()
		if set := c.waiters[runID]; set != nil {
			delete(set, ch)
			if len(set) == 0 {
				delete(c.waiters, runID)
			}
		}
		c.mu.Unlock()
	}
}

// notify wakes every Attach waiting on the run.
func (c *conversation) notify(runID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for ch := range c.waiters[runID] {
		close(ch)
	}
	delete(c.waiters, runID)
}
