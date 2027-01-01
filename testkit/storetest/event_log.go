package storetest

import (
	"context"
	"errors"
	"iter"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// refuseStale asserts the log refuses a cursor older than what it still
// retains with an error wrapping stores.ErrStaleCursor.
func refuseStale(t *testing.T, log EventLogStore, ctx context.Context, run string, after int64) {
	t.Helper()
	for _, err := range log.Read(ctx, run, after) {
		if err == nil {
			continue
		}
		if !errors.Is(err, stores.ErrStaleCursor) {
			t.Fatalf("Read(%q, after=%d) = %v, want stores.ErrStaleCursor", run, after, err)
		}
		return
	}
	t.Fatalf("Read(%q, after=%d) served events, want a stale-cursor refusal", run, after)
}

// EventLogStore is the EventLog port as the conformance suite sees it.
type EventLogStore interface {
	Append(ctx context.Context, runID string, e Event) error
	Read(ctx context.Context, runID string, afterSeq int64) iter.Seq2[Event, error]
	Expire(ctx context.Context, olderThan time.Time) error
}

// EventRunsEraser is the optional run-scoped erasure surface.
type EventRunsEraser interface {
	EraseRuns(ctx context.Context, runIDs []string) (int, error)
}

// EventRunsExpirer is the optional run-scoped expiry surface.
type EventRunsExpirer interface {
	ExpireRuns(ctx context.Context, runIDs []string, olderThan time.Time) (int, error)
}

// Event is the port-level shape of a stored stream record.
type Event struct {
	Payload types.Event
	Meta    types.EventMeta
}

// EventLogFactory returns a fresh, empty log holding at most capacity events
// per run. The store clock is now: instants the log persists and expiry are
// judged by it, never by the wall clock.
type EventLogFactory func(t *testing.T, now func() time.Time, capacity int) EventLogStore

// EventLogSuiteName is the subtest prefix shared by the EventLog suite.
const EventLogSuiteName = "stores.event-log"

// EventLog runs the EventLog conformance suite against the implementation
// produced by newLog. It covers the streams contract: a run's Seq values are
// exactly 1..N in delivery order, Read delivers catch-up from any afterSeq
// with no gap or duplicate, a reader that starts mid-run sees only what it
// asked for, Expire drops by store time across runs, and a full per-run log
// evicts its oldest events while Seq keeps growing.
func EventLog(t *testing.T, newLog EventLogFactory) {
	t.Run(EventLogSuiteName+".gapless-seq", func(t *testing.T) {
		start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
		clock := start
		log := newLog(t, func() time.Time { return clock }, 8)

		ctx := context.Background()
		const perRun = 5
		for i := range perRun {
			for _, run := range []string{"run-a", "run-b"} {
				if err := log.Append(ctx, run, Event{Payload: types.TextDelta{Delta: "d"}}); err != nil {
					t.Fatalf("Append(%q) #%d: %v", run, i+1, err)
				}
			}
		}

		for _, run := range []string{"run-a", "run-b"} {
			seq := int64(0)
			for e, err := range log.Read(ctx, run, 0) {
				if err != nil {
					t.Fatalf("Read(%q): %v", run, err)
				}
				seq++
				if e.Meta.Seq != seq {
					t.Fatalf("Read(%q) event %d: Seq = %d, want %d", run, seq, e.Meta.Seq, seq)
				}
				if e.Meta.Time.IsZero() || e.Meta.Time.Before(start) {
					t.Fatalf("Read(%q) event %d: Time = %v, want a store-clock instant", run, seq, e.Meta.Time)
				}
				delta, ok := e.Payload.(types.TextDelta)
				if !ok || delta.Delta != "d" {
					t.Fatalf("Read(%q) event %d: payload %#v, want the appended TextDelta", run, seq, e.Payload)
				}
			}
			if seq != perRun {
				t.Fatalf("Read(%q) delivered %d events, want %d", run, seq, perRun)
			}
		}
	})

	t.Run(EventLogSuiteName+".read-catch-up", func(t *testing.T) {
		log := newLog(t, time.Now, 8)

		ctx := context.Background()
		const total = 5
		for i := range total {
			if err := log.Append(ctx, "run", Event{Payload: types.TextDelta{Turn: i}}); err != nil {
				t.Fatalf("Append #%d: %v", i+1, err)
			}
		}

		for _, tc := range []struct {
			after   int64
			wantSeq []int64
		}{
			{after: 0, wantSeq: []int64{1, 2, 3, 4, 5}},
			{after: 2, wantSeq: []int64{3, 4, 5}},
			{after: 5, wantSeq: nil},
			{after: 99, wantSeq: nil},
		} {
			var got []int64
			for e, err := range log.Read(ctx, "run", tc.after) {
				if err != nil {
					t.Fatalf("Read(after=%d): %v", tc.after, err)
				}
				got = append(got, e.Meta.Seq)
			}
			if len(got) != len(tc.wantSeq) {
				t.Fatalf("Read(after=%d) delivered %v, want %v", tc.after, got, tc.wantSeq)
			}
			for i, seq := range tc.wantSeq {
				if got[i] != seq {
					t.Fatalf("Read(after=%d) delivered %v, want %v", tc.after, got, tc.wantSeq)
				}
			}
		}
	})

	t.Run(EventLogSuiteName+".mid-run-reader", func(t *testing.T) {
		log := newLog(t, time.Now, 8)

		ctx := context.Background()
		for i := range 4 {
			if err := log.Append(ctx, "run", Event{Payload: types.TextDelta{Turn: i}}); err != nil {
				t.Fatalf("Append #%d: %v", i+1, err)
			}
		}

		// A reader attaching after the run already delivered Seq 2 catches up
		// from 2 and sees exactly 3 and 4, once each.
		var got []int64
		for e, err := range log.Read(ctx, "run", 2) {
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			got = append(got, e.Meta.Seq)
		}
		if len(got) != 2 || got[0] != 3 || got[1] != 4 {
			t.Fatalf("mid-run reader got %v, want [3 4]", got)
		}

		// Reading again from the same point repeats the same window, never a
		// partial or shifted one.
		var again []int64
		for e, err := range log.Read(ctx, "run", 2) {
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			again = append(again, e.Meta.Seq)
		}
		if len(again) != 2 || again[0] != 3 || again[1] != 4 {
			t.Fatalf("second mid-run read got %v, want [3 4]", again)
		}
	})

	t.Run(EventLogSuiteName+".read-break-stops", func(t *testing.T) {
		log := newLog(t, time.Now, 8)

		ctx := context.Background()
		for i := range 5 {
			if err := log.Append(ctx, "run", Event{Payload: types.TextDelta{Turn: i}}); err != nil {
				t.Fatalf("Append #%d: %v", i+1, err)
			}
		}

		var got []int64
		for e, err := range log.Read(ctx, "run", 0) {
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			got = append(got, e.Meta.Seq)
			if len(got) == 2 {
				break
			}
		}
		if len(got) != 2 || got[0] != 1 || got[1] != 2 {
			t.Fatalf("broken read got %v, want [1 2]", got)
		}
	})

	t.Run(EventLogSuiteName+".expire-by-store-clock", func(t *testing.T) {
		start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
		clock := start
		log := newLog(t, func() time.Time { return clock }, 64)

		ctx := context.Background()
		for _, run := range []string{"run-a", "run-b"} {
			for i := range 2 {
				if err := log.Append(ctx, run, Event{Payload: types.TextDelta{Turn: i}}); err != nil {
					t.Fatalf("Append(%q) early #%d: %v", run, i+1, err)
				}
			}
		}

		clock = start.Add(time.Minute)
		for _, run := range []string{"run-a", "run-b"} {
			for i := range 2 {
				if err := log.Append(ctx, run, Event{Payload: types.TextDelta{Turn: 10 + i}}); err != nil {
					t.Fatalf("Append(%q) late #%d: %v", run, i+1, err)
				}
			}
		}

		if err := log.Expire(ctx, start.Add(time.Second)); err != nil {
			t.Fatalf("Expire: %v", err)
		}

		// Only the events recorded at the later store time survive, in both
		// runs, and each keeps its original Seq.
		for _, run := range []string{"run-a", "run-b"} {
			// A cursor below the retained window is refused, not served
			// as an overlapping window.
			refuseStale(t, log, ctx, run, 0)
			want := []int64{3, 4}
			var got []int64
			for e, err := range log.Read(ctx, run, 2) {
				if err != nil {
					t.Fatalf("Read(%q): %v", run, err)
				}
				delta, ok := e.Payload.(types.TextDelta)
				if !ok || delta.Turn < 10 {
					t.Fatalf("Read(%q): event %#v survived expiry, want only late events", run, e.Payload)
				}
				got = append(got, e.Meta.Seq)
			}
			if len(got) != len(want) {
				t.Fatalf("Read(%q) after Expire got %v, want %v", run, got, want)
			}
			for i, seq := range want {
				if got[i] != seq {
					t.Fatalf("Read(%q) after Expire got %v, want %v", run, got, want)
				}
			}
		}

		// An expiry horizon after every recorded instant drops everything.
		if err := log.Expire(ctx, clock.Add(time.Second)); err != nil {
			t.Fatalf("Expire: %v", err)
		}
		for _, run := range []string{"run-a", "run-b"} {
			// Nothing is retained any more: any cursor below the next
			// sequence is refused, a cursor at it serves nothing.
			refuseStale(t, log, ctx, run, 0)
			refuseStale(t, log, ctx, run, 3)
			for e, err := range log.Read(ctx, run, 4) {
				if err != nil {
					t.Fatalf("Read(%q, after=4): %v", run, err)
				}
				t.Fatalf("Read(%q, after=4) delivered %T after full expiry", run, e.Payload)
			}
		}
	})

	t.Run(EventLogSuiteName+".ring-evicts-oldest", func(t *testing.T) {
		clock := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
		log := newLog(t, func() time.Time { return clock }, 4)

		ctx := context.Background()
		const total = 6
		for i := range total {
			if err := log.Append(ctx, "run", Event{Payload: types.TextDelta{Turn: i}}); err != nil {
				t.Fatalf("Append #%d: %v", i+1, err)
			}
		}

		// The two oldest are gone; what remains is ordered and gapless within
		// the retained window, and the surviving Seq values show the store
		// never restarted numbering.
		// The window starts at seq 3: a cursor below it is refused.
		refuseStale(t, log, ctx, "run", 0)
		refuseStale(t, log, ctx, "run", 1)
		var got []int64
		for e, err := range log.Read(ctx, "run", 2) {
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			delta, ok := e.Payload.(types.TextDelta)
			if !ok || delta.Turn != int(e.Meta.Seq)-1 {
				t.Fatalf("Read: event %d carries payload %#v, want Turn %d", e.Meta.Seq, e.Payload, int(e.Meta.Seq)-1)
			}
			got = append(got, e.Meta.Seq)
		}
		if len(got) != 4 || got[0] != 3 || got[3] != 6 {
			t.Fatalf("Read after eviction got %v, want [3 4 5 6]", got)
		}

		if err := log.Append(ctx, "run", Event{Payload: types.TextDelta{Turn: total}}); err != nil {
			t.Fatalf("Append after eviction: %v", err)
		}
		last := int64(0)
		for e, err := range log.Read(ctx, "run", total-1) {
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			last = e.Meta.Seq
		}
		if last != total+1 {
			t.Fatalf("Seq after eviction = %d, want %d: numbering must keep growing", last, total+1)
		}
	})

	t.Run(EventLogSuiteName+".ring-window-capacity-three", func(t *testing.T) {
		log := newLog(t, time.Now, 3)

		ctx := context.Background()
		for i := range 5 {
			if err := log.Append(ctx, "run", Event{Payload: types.TextDelta{Turn: i}}); err != nil {
				t.Fatalf("Append #%d: %v", i+1, err)
			}
		}

		readSeqs := func(after int64) []int64 {
			t.Helper()
			var got []int64
			for e, err := range log.Read(ctx, "run", after) {
				if err != nil {
					t.Fatalf("Read(after=%d): %v", after, err)
				}
				delta, ok := e.Payload.(types.TextDelta)
				if !ok || delta.Turn != int(e.Meta.Seq)-1 {
					t.Fatalf("Read(after=%d): event %d carries %#v, want Turn %d", after, e.Meta.Seq, e.Payload, int(e.Meta.Seq)-1)
				}
				got = append(got, e.Meta.Seq)
			}
			return got
		}

		refuseStale(t, log, ctx, "run", 0)
		refuseStale(t, log, ctx, "run", 1)
		if got := readSeqs(2); len(got) != 3 || got[0] != 3 || got[1] != 4 || got[2] != 5 {
			t.Fatalf("Read(after=2) after saturation got %v, want [3 4 5]", got)
		}
		if got := readSeqs(4); len(got) != 1 || got[0] != 5 {
			t.Fatalf("Read(after=4) after saturation got %v, want [5]", got)
		}

		// Numbering keeps growing past the evicted window.
		if err := log.Append(ctx, "run", Event{Payload: types.TextDelta{Turn: 5}}); err != nil {
			t.Fatalf("Append after saturation: %v", err)
		}
		if got := readSeqs(5); len(got) != 1 || got[0] != 6 {
			t.Fatalf("Read(after=5) got %v, want [6]: seq must keep growing across eviction", got)
		}
	})

	t.Run(EventLogSuiteName+".runs-are-isolated", func(t *testing.T) {
		log := newLog(t, time.Now, 8)

		ctx := context.Background()
		if err := log.Append(ctx, "run-a", Event{Payload: types.TextDelta{Delta: "a"}}); err != nil {
			t.Fatalf("Append(run-a): %v", err)
		}
		if err := log.Append(ctx, "run-b", Event{Payload: types.TextDelta{Delta: "b"}}); err != nil {
			t.Fatalf("Append(run-b): %v", err)
		}

		for _, err := range log.Read(ctx, "run-c", 0) {
			if err != nil {
				t.Fatalf("Read(run-c): %v", err)
			}
			t.Fatal("Read of an unknown run delivered an event")
		}

		var b []string
		for e, err := range log.Read(ctx, "run-b", 0) {
			if err != nil {
				t.Fatalf("Read(run-b): %v", err)
			}
			if e.Meta.Seq != 1 {
				t.Fatalf("Read(run-b): Seq = %d, want 1: numbering is run-local", e.Meta.Seq)
			}
			delta, ok := e.Payload.(types.TextDelta)
			if !ok {
				t.Fatalf("Read(run-b): payload %#v, want a TextDelta", e.Payload)
			}
			b = append(b, delta.Delta)
		}
		if len(b) != 1 || b[0] != "b" {
			t.Fatalf("Read(run-b) delivered %v, want only run-b's own event", b)
		}
	})

	t.Run(EventLogSuiteName+".negative-cursor", func(t *testing.T) {
		log := newLog(t, time.Now, 8)
		ctx := context.Background()
		for i := range 3 {
			if err := log.Append(ctx, "run", Event{Payload: types.TextDelta{Turn: i}}); err != nil {
				t.Fatalf("Append #%d: %v", i+1, err)
			}
		}
		for _, after := range []int64{-1, -7} {
			var got []int64
			for e, err := range log.Read(ctx, "run", after) {
				if err != nil {
					t.Fatalf("Read(after=%d): %v", after, err)
				}
				got = append(got, e.Meta.Seq)
			}
			if len(got) != 3 || got[0] != 1 || got[2] != 3 {
				t.Fatalf("Read(after=%d) delivered %v, want [1 2 3]", after, got)
			}
		}
		for e, err := range log.Read(ctx, "run-unknown", -1) {
			if err != nil {
				t.Fatalf("Read(unknown, after=-1): %v", err)
			}
			t.Fatalf("Read(unknown, after=-1) delivered %T", e.Payload)
		}
	})

	t.Run(EventLogSuiteName+".erase-runs", func(t *testing.T) {
		ctx := context.Background()
		log := newLog(t, time.Now, 8)
		eraser, ok := log.(EventRunsEraser)
		if !ok {
			t.Skip("store does not implement EraseRuns")
		}
		for i := range 3 {
			if err := log.Append(ctx, "run-a", Event{Payload: types.TextDelta{Turn: i}}); err != nil {
				t.Fatalf("Append(run-a) #%d: %v", i+1, err)
			}
		}
		for i := range 2 {
			if err := log.Append(ctx, "run-b", Event{Payload: types.TextDelta{Turn: i}}); err != nil {
				t.Fatalf("Append(run-b) #%d: %v", i+1, err)
			}
		}
		removed, err := eraser.EraseRuns(ctx, []string{"run-a"})
		if err != nil {
			t.Fatalf("EraseRuns: %v", err)
		}
		if removed != 3 {
			t.Fatalf("EraseRuns removed %d events, want 3", removed)
		}
		for e, err := range log.Read(ctx, "run-a", 0) {
			if err != nil {
				t.Fatalf("Read(run-a) after erase: %v", err)
			}
			t.Fatalf("Read(run-a) after erase delivered %T", e.Payload)
		}
		var keptB []int64
		for e, err := range log.Read(ctx, "run-b", 0) {
			if err != nil {
				t.Fatalf("Read(run-b) after erase: %v", err)
			}
			keptB = append(keptB, e.Meta.Seq)
		}
		if len(keptB) != 2 || keptB[0] != 1 || keptB[1] != 2 {
			t.Fatalf("unselected run-b after erase = %v, want [1 2]", keptB)
		}
		if err := log.Append(ctx, "run-a", Event{Payload: types.TextDelta{Turn: 9}}); err != nil {
			t.Fatalf("Append(run-a) after erase: %v", err)
		}
		var fresh []int64
		for e, err := range log.Read(ctx, "run-a", 0) {
			if err != nil {
				t.Fatalf("Read(run-a) fresh: %v", err)
			}
			fresh = append(fresh, e.Meta.Seq)
		}
		if len(fresh) != 1 || fresh[0] != 1 {
			t.Fatalf("run-a fresh sequence = %v, want [1]", fresh)
		}
		if removed, err := eraser.EraseRuns(ctx, []string{"run-missing"}); err != nil || removed != 0 {
			t.Fatalf("EraseRuns(unknown) = (%d, %v), want (0, nil)", removed, err)
		}
	})

	t.Run(EventLogSuiteName+".expire-runs", func(t *testing.T) {
		start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
		clock := start
		log := newLog(t, func() time.Time { return clock }, 64)
		expirer, ok := log.(EventRunsExpirer)
		if !ok {
			t.Skip("store does not implement ExpireRuns")
		}
		ctx := context.Background()
		for i := range 3 {
			clock = start.Add(time.Duration(i) * time.Minute)
			if err := log.Append(ctx, "run-a", Event{Payload: types.TextDelta{Turn: i}}); err != nil {
				t.Fatalf("Append(run-a) #%d: %v", i+1, err)
			}
		}
		for i := range 2 {
			clock = start.Add(time.Duration(i) * time.Minute)
			if err := log.Append(ctx, "run-b", Event{Payload: types.TextDelta{Turn: i}}); err != nil {
				t.Fatalf("Append(run-b) #%d: %v", i+1, err)
			}
		}
		cut := start.Add(30 * time.Second)
		removed, err := expirer.ExpireRuns(ctx, []string{"run-a"}, cut)
		if err != nil {
			t.Fatalf("ExpireRuns: %v", err)
		}
		if removed != 1 {
			t.Fatalf("ExpireRuns removed %d events, want 1", removed)
		}
		refuseStale(t, log, ctx, "run-a", 0)
		var keptA []int64
		for e, err := range log.Read(ctx, "run-a", 1) {
			if err != nil {
				t.Fatalf("Read(run-a after ExpireRuns): %v", err)
			}
			keptA = append(keptA, e.Meta.Seq)
		}
		if len(keptA) != 2 || keptA[0] != 2 || keptA[1] != 3 {
			t.Fatalf("run-a retained = %v, want [2 3]", keptA)
		}
		var keptB []int64
		for e, err := range log.Read(ctx, "run-b", 0) {
			if err != nil {
				t.Fatalf("Read(run-b): %v", err)
			}
			keptB = append(keptB, e.Meta.Seq)
		}
		if len(keptB) != 2 || keptB[0] != 1 || keptB[1] != 2 {
			t.Fatalf("unselected run-b = %v, want [1 2]", keptB)
		}

		removed, err = expirer.ExpireRuns(ctx, []string{"run-a"}, start.Add(5*time.Minute))
		if err != nil {
			t.Fatalf("ExpireRuns all: %v", err)
		}
		if removed != 2 {
			t.Fatalf("ExpireRuns all removed %d events, want 2", removed)
		}
		refuseStale(t, log, ctx, "run-a", 0)
		refuseStale(t, log, ctx, "run-a", 2)
		for e, err := range log.Read(ctx, "run-a", 3) {
			if err != nil {
				t.Fatalf("Read(run-a, after=3): %v", err)
			}
			t.Fatalf("Read(run-a, after=3) delivered %T after full expiry", e.Payload)
		}
		clock = start.Add(6 * time.Minute)
		if err := log.Append(ctx, "run-a", Event{Payload: types.TextDelta{Turn: 9}}); err != nil {
			t.Fatalf("Append(run-a) after full expiry: %v", err)
		}
		var last []int64
		for e, err := range log.Read(ctx, "run-a", 3) {
			if err != nil {
				t.Fatalf("Read(run-a) new event: %v", err)
			}
			last = append(last, e.Meta.Seq)
		}
		if len(last) != 1 || last[0] != 4 {
			t.Fatalf("run-a seq after full expiry append = %v, want [4]", last)
		}
	})

	t.Run(EventLogSuiteName+".expire-non-chronological", func(t *testing.T) {
		start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
		clock := start
		log := newLog(t, func() time.Time { return clock }, 64)
		ctx := context.Background()

		// Seq 1 at 0m, seq 2 at 2m, seq 3 at 1m, seq 4 at 3m: expiry by
		// time drops interior sequences, not just a leading prefix.
		for _, at := range []time.Duration{0, 2 * time.Minute, time.Minute, 3 * time.Minute} {
			clock = start.Add(at)
			if err := log.Append(ctx, "run", Event{Payload: types.TextDelta{Turn: int(at / time.Minute)}}); err != nil {
				t.Fatalf("Append at %v: %v", at, err)
			}
		}
		// A second run keeps a chronological run to observe the strict
		// cutoff: event 2 sits exactly on the cutoff instant and survives.
		for _, at := range []time.Duration{0, 2 * time.Minute, 3 * time.Minute} {
			clock = start.Add(at)
			if err := log.Append(ctx, "run-boundary", Event{Payload: types.TextDelta{Turn: int(at / time.Minute)}}); err != nil {
				t.Fatalf("Append boundary at %v: %v", at, err)
			}
		}
		cut := start.Add(2 * time.Minute)
		if err := log.Expire(ctx, cut); err != nil {
			t.Fatalf("Expire: %v", err)
		}

		// run kept seq 2 (at cut) and seq 4; seq 1 and 3 are gone. The
		// retained window starts at 2, so cursors 0 and 2 are stale. Cursor 1
		// crosses the interior gap at 3 and must refuse before serving seq 2.
		refuseStale(t, log, ctx, "run", 0)
		refuseStale(t, log, ctx, "run", 2)
		var delivered []int64
		var gapErr error
		for e, err := range log.Read(ctx, "run", 1) {
			if err != nil {
				gapErr = err
				break
			}
			delivered = append(delivered, e.Meta.Seq)
		}
		if !errors.Is(gapErr, stores.ErrStaleCursor) {
			t.Fatalf("Read(run, after=1) across interior gap = %v, want ErrStaleCursor", gapErr)
		}
		if len(delivered) != 0 {
			t.Fatalf("Read(run, after=1) delivered %v before refusing the interior gap", delivered)
		}
		var tail []int64
		for e, err := range log.Read(ctx, "run", 3) {
			if err != nil {
				t.Fatalf("Read(run, after=3): %v", err)
			}
			tail = append(tail, e.Meta.Seq)
		}
		if len(tail) != 1 || tail[0] != 4 {
			t.Fatalf("Read(run, after=3) = %v, want [4]", tail)
		}

		refuseStale(t, log, ctx, "run-boundary", 0)
		var boundary []int64
		for e, err := range log.Read(ctx, "run-boundary", 1) {
			if err != nil {
				t.Fatalf("Read(run-boundary, after=1): %v", err)
			}
			boundary = append(boundary, e.Meta.Seq)
		}
		if len(boundary) != 2 || boundary[0] != 2 || boundary[1] != 3 {
			t.Fatalf("boundary retained = %v, want [2 3]: an event at the cutoff survives", boundary)
		}
	})
}
