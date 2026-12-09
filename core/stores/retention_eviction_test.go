package stores

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

var evictBase = time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)

// evictClock is the test clock both stores share, so eviction fences and
// event expiry step together.
type evictClock struct{ now time.Time }

func (c *evictClock) Now() time.Time       { return c.now }
func (c *evictClock) Step(d time.Duration) { c.now = c.now.Add(d) }

func startEvictRun(t *testing.T, ctx context.Context, runs *MemoryRuns, sessionID, runID, opID string) Lease {
	t.Helper()
	lease, err := runs.Start(ctx, Run{
		SessionID:   sessionID,
		RunID:       runID,
		OperationID: opID,
	}, LeaseTTL)
	if err != nil {
		t.Fatalf("start run %s: %v", runID, err)
	}
	return lease
}

func terminateEvictRun(t *testing.T, ctx context.Context, runs *MemoryRuns, lease Lease, state RunState) {
	t.Helper()
	if err := runs.Finish(ctx, lease, state, nil, ""); err != nil {
		t.Fatalf("finish run %s: %v", lease.RunID, err)
	}
}

func appendEvictEvents(t *testing.T, ctx context.Context, log *MemoryEventLog, runID string, n int) {
	t.Helper()
	for i := range n {
		e := Event{Payload: types.LimitWarning{Limit: "tokens", Ratio: float64(i)}}
		if err := log.Append(ctx, runID, e); err != nil {
			t.Fatalf("append event %d for %s: %v", i, runID, err)
		}
	}
}

func readEvictSeqs(ctx context.Context, log *MemoryEventLog, runID string, afterSeq int64) ([]int64, error) {
	var seqs []int64
	for e, err := range log.Read(ctx, runID, afterSeq) {
		if err != nil {
			return seqs, err
		}
		seqs = append(seqs, e.Meta.Seq)
	}
	return seqs, nil
}

// flakyEvents injects failures into the event cleanup the driver performs
// between an eviction and its completion.
type flakyEvents struct {
	*MemoryEventLog
	fail error
}

func (f *flakyEvents) EraseRuns(ctx context.Context, runIDs []string) (int, error) {
	if f.fail != nil {
		return 0, f.fail
	}
	return f.MemoryEventLog.EraseRuns(ctx, runIDs)
}

// TestRetentionEviction drives the memory eviction and expiry surfaces the
// retention sweep wires: stores.maintain-evicts-finished-runs,
// stores.expire-keeps-live-run-sequence, stores.eviction-rechecks-at-mutation,
// stores.eviction-requires-event-cleanup and
// stores.eviction-bounds-notices-and-aliases.
func TestRetentionEviction(t *testing.T) {
	ctx := context.Background()
	approve := func(context.Context, Run) (bool, error) { return true, nil }

	t.Run("stores.maintain-evicts-finished-runs", func(t *testing.T) {
		clock := &evictClock{now: evictBase}
		runs := NewMemoryRuns(WithMemoryRunClock(clock.Now))
		events := NewMemoryEventLog(WithMemoryEventLogClock(clock.Now))

		lease1 := startEvictRun(t, ctx, runs, "s1", "r1", "op-1")
		appendEvictEvents(t, ctx, events, "r1", 2)
		terminateEvictRun(t, ctx, runs, lease1, Finished)
		lease2 := startEvictRun(t, ctx, runs, "s1", "r2", "op-2")
		appendEvictEvents(t, ctx, events, "r2", 2)
		if err := runs.Suspend(ctx, lease2, types.ResumeToken("tok-2")); err != nil {
			t.Fatalf("suspend r2: %v", err)
		}

		// The checkpoint surface is the test's: a suspended run with a
		// live checkpoint stays, the same run without one goes.
		liveCheckpoints := map[string]bool{"r2": true}
		eligible := func(_ context.Context, run Run) (bool, error) {
			switch run.State {
			case Finished, Failed:
				return true, nil
			case Suspended:
				return !liveCheckpoints[run.RunID], nil
			default:
				return false, nil
			}
		}

		removed, err := runs.EvictRuns(ctx, []string{"r1", "r2"}, eligible)
		if err != nil {
			t.Fatalf("evict: %v", err)
		}
		if !slices.Equal(removed, []string{"r1"}) {
			t.Fatalf("removed = %v, want [r1]", removed)
		}
		if _, err := runs.ByID(ctx, "r1"); !errors.Is(err, ErrRunNotFound) {
			t.Errorf("r1 row = %v, want ErrRunNotFound", err)
		}
		if _, err := runs.ByOperation(ctx, "", "op-1"); !errors.Is(err, ErrRunNotFound) {
			t.Errorf("op-1 alias = %v, want ErrRunNotFound", err)
		}
		if _, err := runs.ByID(ctx, "r2"); err != nil {
			t.Errorf("r2 row kept behind its live checkpoint: %v", err)
		}

		if n, err := events.EraseRuns(ctx, []string{"r1"}); err != nil || n != 2 {
			t.Errorf("erase r1 events = %d, %v, want 2", n, err)
		}
		// Erasure drops the sequence counter with the ring, so a fresh
		// cursor reads legal and empty, unlike an expiry.
		seqs, err := readEvictSeqs(ctx, events, "r1", 0)
		if err != nil || len(seqs) != 0 {
			t.Errorf("read r1 after erase = %v, %v, want empty", seqs, err)
		}

		liveCheckpoints["r2"] = false
		removed, err = runs.EvictRuns(ctx, []string{"r2"}, eligible)
		if err != nil {
			t.Fatalf("evict r2: %v", err)
		}
		if !slices.Equal(removed, []string{"r2"}) {
			t.Fatalf("removed r2 = %v, want [r2]", removed)
		}
		live, err := runs.SessionRuns(ctx, "s1")
		if err != nil {
			t.Fatalf("session runs: %v", err)
		}
		if len(live) != 0 {
			t.Errorf("s1 rows left = %d, want none", len(live))
		}
		if notices, err := runs.Notices(ctx, 10); err != nil || len(notices) != 0 {
			t.Errorf("evicted runs kept notices: %v, %v", notices, err)
		}

		// Until the cleanup completes, both ids stay reportable; the
		// completion releases them.
		removed, err = runs.EvictRuns(ctx, []string{"r1", "r2"}, eligible)
		if err != nil {
			t.Fatalf("re-report: %v", err)
		}
		if !slices.Equal(removed, []string{"r1", "r2"}) {
			t.Fatalf("re-reported = %v, want [r1 r2]", removed)
		}
		if err := runs.CompleteRunEviction(ctx, []string{"r1", "r2"}); err != nil {
			t.Fatalf("complete eviction: %v", err)
		}
		if removed, err = runs.EvictRuns(ctx, []string{"r1", "r2"}, eligible); err != nil || len(removed) != 0 {
			t.Fatalf("after completion = %v, %v, want none", removed, err)
		}
	})

	t.Run("stores.expire-keeps-live-run-sequence", func(t *testing.T) {
		clock := &evictClock{now: evictBase}
		log := NewMemoryEventLog(WithMemoryEventLogClock(clock.Now))

		appendEvictEvents(t, ctx, log, "r1", 3)
		clock.Step(10 * time.Minute)
		appendEvictEvents(t, ctx, log, "r3", 2)
		clock.Step(30 * time.Minute)
		appendEvictEvents(t, ctx, log, "r3", 1)
		clock.Step(20 * time.Minute)
		appendEvictEvents(t, ctx, log, "r2", 2)

		n, err := log.ExpireRuns(ctx, []string{"r1", "r2", "r3"}, evictBase.Add(30*time.Minute))
		if err != nil {
			t.Fatalf("expire runs: %v", err)
		}
		if n != 5 {
			t.Fatalf("dropped = %d, want 5", n)
		}
		if _, err := readEvictSeqs(ctx, log, "r1", 0); !errors.Is(err, ErrStaleCursor) {
			t.Errorf("read r1 after expiry = %v, want ErrStaleCursor", err)
		}
		seqs, err := readEvictSeqs(ctx, log, "r2", 0)
		if err != nil || !slices.Equal(seqs, []int64{1, 2}) {
			t.Errorf("r2 seqs = %v, %v, want [1 2]", seqs, err)
		}
		// A cursor below the first surviving sequence is a gap, not an
		// empty window.
		if _, err := readEvictSeqs(ctx, log, "r3", 1); !errors.Is(err, ErrStaleCursor) {
			t.Errorf("read r3 at 1 = %v, want ErrStaleCursor", err)
		}
		seqs, err = readEvictSeqs(ctx, log, "r3", 2)
		if err != nil || !slices.Equal(seqs, []int64{3}) {
			t.Errorf("r3 tail = %v, %v, want [3]", seqs, err)
		}
		// The sequence counter survives the emptied ring.
		appendEvictEvents(t, ctx, log, "r1", 1)
		seqs, err = readEvictSeqs(ctx, log, "r1", 3)
		if err != nil || !slices.Equal(seqs, []int64{4}) {
			t.Errorf("r1 after refill = %v, %v, want [4]", seqs, err)
		}

		// Compaction fingerprints survive per-run expiry: a replayed
		// publication stays a no-op and consumes no sequence.
		accepted, err := log.AppendCompactionEvent(ctx, "pub-1", "r2", Event{Payload: types.Compacted{PublicationID: "pub-1"}})
		if err != nil || !accepted {
			t.Fatalf("compact r2 = %v, %v, want accepted", accepted, err)
		}
		n, err = log.ExpireRuns(ctx, []string{"r2"}, clock.Now().Add(time.Hour))
		if err != nil || n != 3 {
			t.Fatalf("expire r2 = %d, %v, want 3", n, err)
		}
		accepted, err = log.AppendCompactionEvent(ctx, "pub-1", "r2", Event{Payload: types.Compacted{PublicationID: "pub-1"}})
		if err != nil || accepted {
			t.Errorf("replayed publication = %v, %v, want no-op", accepted, err)
		}
		appendEvictEvents(t, ctx, log, "r2", 1)
		seqs, err = readEvictSeqs(ctx, log, "r2", 3)
		if err != nil || !slices.Equal(seqs, []int64{4}) {
			t.Errorf("r2 after expiry = %v, %v, want [4]", seqs, err)
		}
	})

	t.Run("stores.eviction-rechecks-at-mutation", func(t *testing.T) {
		// A run that resumes between the snapshot and the recheck keeps
		// its row: the state fence refuses the removal.
		{
			clock := &evictClock{now: evictBase}
			runs := NewMemoryRuns(WithMemoryRunClock(clock.Now))
			lease := startEvictRun(t, ctx, runs, "s1", "r1", "op-1")
			if err := runs.Suspend(ctx, lease, types.ResumeToken("tok")); err != nil {
				t.Fatalf("suspend: %v", err)
			}
			removed, err := runs.EvictRuns(ctx, []string{"r1"}, func(_ context.Context, snap Run) (bool, error) {
				if snap.State != Suspended {
					t.Errorf("snapshot state = %v, want Suspended", snap.State)
				}
				// No runs lock is held here, so the predicate may take
				// the store's lock to mutate.
				if _, err := runs.Resuming(ctx, "r1", LeaseTTL); err != nil {
					t.Errorf("resume inside predicate: %v", err)
				}
				return true, nil
			})
			if err != nil {
				t.Fatalf("evict: %v", err)
			}
			if len(removed) != 0 {
				t.Fatalf("removed = %v, want none", removed)
			}
			if run, err := runs.ByID(ctx, "r1"); err != nil || run.State != Resuming {
				t.Errorf("r1 after resumed eviction = %v, %v, want Resuming row kept", run, err)
			}
		}

		// A run reclaimed onto a fresh lease between the snapshot and
		// the recheck keeps its row: the generation fence refuses the
		// removal although the state still matches, and a later pass
		// removes it once it suspends.
		{
			clock := &evictClock{now: evictBase}
			runs := NewMemoryRuns(WithMemoryRunClock(clock.Now))
			startEvictRun(t, ctx, runs, "s1", "r1", "op-1")
			var reclaimed Lease
			removed, err := runs.EvictRuns(ctx, []string{"r1"}, func(_ context.Context, snap Run) (bool, error) {
				if snap.State != Running {
					t.Errorf("snapshot state = %v, want Running", snap.State)
				}
				// The lease lapses and another pod reclaims the run:
				// same state, new lease generation.
				clock.Step(LeaseTTL)
				lease, err := runs.Reclaim(ctx, snap, LeaseTTL)
				if err != nil {
					t.Errorf("reclaim inside predicate: %v", err)
					return true, nil
				}
				reclaimed = lease
				return true, nil
			})
			if err != nil {
				t.Fatalf("evict: %v", err)
			}
			if len(removed) != 0 {
				t.Fatalf("removed = %v, want none", removed)
			}
			if _, err := runs.ByID(ctx, "r1"); err != nil {
				t.Errorf("r1 row lost across reclaim: %v", err)
			}
			if err := runs.Suspend(ctx, reclaimed, types.ResumeToken("tok")); err != nil {
				t.Fatalf("suspend reclaimed run: %v", err)
			}
			removed, err = runs.EvictRuns(ctx, []string{"r1"}, func(_ context.Context, run Run) (bool, error) {
				return run.State == Suspended, nil
			})
			if err != nil {
				t.Fatalf("quiet pass: %v", err)
			}
			if !slices.Equal(removed, []string{"r1"}) {
				t.Fatalf("quiet pass removed = %v, want [r1]", removed)
			}
		}

		// A fresh run taking the session's live lease between the
		// snapshot and the recheck fences the terminal row; the fence
		// holds on a quiet pass and releases once that run finishes.
		{
			clock := &evictClock{now: evictBase}
			runs := NewMemoryRuns(WithMemoryRunClock(clock.Now))
			lease1 := startEvictRun(t, ctx, runs, "s1", "r1", "op-1")
			terminateEvictRun(t, ctx, runs, lease1, Finished)
			var lease2 Lease
			removed, err := runs.EvictRuns(ctx, []string{"r1"}, func(_ context.Context, snap Run) (bool, error) {
				if snap.State != Finished {
					t.Errorf("snapshot state = %v, want Finished", snap.State)
				}
				lease, err := runs.Start(ctx, Run{SessionID: "s1", RunID: "r2", OperationID: "op-2"}, LeaseTTL)
				if err != nil {
					t.Errorf("start inside predicate: %v", err)
					return true, nil
				}
				lease2 = lease
				return true, nil
			})
			if err != nil {
				t.Fatalf("evict: %v", err)
			}
			if len(removed) != 0 {
				t.Fatalf("removed = %v, want none", removed)
			}
			if _, err := runs.ByID(ctx, "r1"); err != nil {
				t.Errorf("r1 row lost across live lease: %v", err)
			}
			if removed, err = runs.EvictRuns(ctx, []string{"r1"}, approve); err != nil || len(removed) != 0 {
				t.Fatalf("fenced pass = %v, %v, want none", removed, err)
			}
			terminateEvictRun(t, ctx, runs, lease2, Finished)
			if removed, err = runs.EvictRuns(ctx, []string{"r1"}, approve); err != nil {
				t.Fatalf("released pass: %v", err)
			}
			if !slices.Equal(removed, []string{"r1"}) {
				t.Fatalf("released pass removed = %v, want [r1]", removed)
			}
		}
	})

	t.Run("stores.eviction-requires-event-cleanup", func(t *testing.T) {
		clock := &evictClock{now: evictBase}
		runs := NewMemoryRuns(WithMemoryRunClock(clock.Now))
		events := &flakyEvents{MemoryEventLog: NewMemoryEventLog(WithMemoryEventLogClock(clock.Now))}

		lease := startEvictRun(t, ctx, runs, "s1", "r1", "op-1")
		appendEvictEvents(t, ctx, events.MemoryEventLog, "r1", 2)
		accepted, err := events.AppendCompactionEvent(ctx, "pub-1", "r1", Event{Payload: types.Compacted{PublicationID: "pub-1"}})
		if err != nil || !accepted {
			t.Fatalf("compact r1 = %v, %v, want accepted", accepted, err)
		}
		replayed, err := events.AppendCompactionEvent(ctx, "pub-1", "r1", Event{Payload: types.Compacted{PublicationID: "pub-1"}})
		if err != nil || replayed {
			t.Fatalf("replayed publication before erasure = %v, %v, want no-op", replayed, err)
		}
		terminateEvictRun(t, ctx, runs, lease, Finished)

		removed, err := runs.EvictRuns(ctx, []string{"r1"}, approve)
		if err != nil {
			t.Fatalf("evict: %v", err)
		}
		if !slices.Equal(removed, []string{"r1"}) {
			t.Fatalf("removed = %v, want [r1]", removed)
		}

		// The cleanup fails: no completion follows, so the id stays
		// recoverable for the next pass although the row is gone.
		events.fail = errors.New("cleanup unavailable")
		if n, err := events.EraseRuns(ctx, removed); err == nil {
			t.Fatalf("cleanup unexpectedly succeeded: %d events", n)
		}
		live, err := runs.SessionRuns(ctx, "s1")
		if err != nil || len(live) != 0 {
			t.Fatalf("live rows after eviction = %d, %v, want none", len(live), err)
		}
		removed, err = runs.EvictRuns(ctx, []string{"r1"}, approve)
		if err != nil || !slices.Equal(removed, []string{"r1"}) {
			t.Fatalf("re-reported = %v, %v, want [r1]", removed, err)
		}
		if n, err := events.EraseRuns(ctx, removed); err == nil {
			t.Fatalf("second cleanup unexpectedly succeeded: %d events", n)
		}

		// Once the cleanup succeeds and the completion lands, the id is
		// released and the compaction fingerprint went with the erasure:
		// the publication is accepted as new.
		events.fail = nil
		n, err := events.EraseRuns(ctx, removed)
		if err != nil || n != 3 {
			t.Fatalf("cleanup = %d, %v, want 3", n, err)
		}
		// Erasure drops the sequence counter with the ring, so the
		// cursor reads legal and empty.
		seqs, err := readEvictSeqs(ctx, events.MemoryEventLog, "r1", 0)
		if err != nil || len(seqs) != 0 {
			t.Errorf("read r1 after cleanup = %v, %v, want empty", seqs, err)
		}
		if err := runs.CompleteRunEviction(ctx, removed); err != nil {
			t.Fatalf("complete eviction: %v", err)
		}
		if removed, err = runs.EvictRuns(ctx, []string{"r1"}, approve); err != nil || len(removed) != 0 {
			t.Fatalf("after completion = %v, %v, want none", removed, err)
		}
		accepted, err = events.AppendCompactionEvent(ctx, "pub-1", "r1", Event{Payload: types.Compacted{PublicationID: "pub-1"}})
		if err != nil || !accepted {
			t.Errorf("publication after erasure = %v, %v, want accepted as new", accepted, err)
		}
	})

	t.Run("stores.eviction-bounds-notices-and-aliases", func(t *testing.T) {
		clock := &evictClock{now: evictBase}
		runs := NewMemoryRuns(WithMemoryRunClock(clock.Now))

		lease1 := startEvictRun(t, ctx, runs, "s1", "r1", "op-1")
		terminateEvictRun(t, ctx, runs, lease1, Finished)
		lease2 := startEvictRun(t, ctx, runs, "s1", "r2", "op-2")
		terminateEvictRun(t, ctx, runs, lease2, Finished)
		// The same id restarting under another operation id leaves two
		// aliases on one row.
		lease2b := startEvictRun(t, ctx, runs, "s1", "r2", "op-3")
		terminateEvictRun(t, ctx, runs, lease2b, Failed)
		lease3 := startEvictRun(t, ctx, runs, "s2", "r3", "op-4")
		terminateEvictRun(t, ctx, runs, lease3, Finished)

		claimed, err := runs.Notices(ctx, 1)
		if err != nil || len(claimed) != 1 {
			t.Fatalf("claim = %d, %v, want 1", len(claimed), err)
		}

		removed, err := runs.EvictRuns(ctx, []string{"r2", "r1", "r2"}, approve)
		if err != nil || !slices.Equal(removed, []string{"r1", "r2"}) {
			t.Fatalf("removed = %v, %v, want [r1 r2]", removed, err)
		}
		for _, op := range []string{"op-1", "op-2", "op-3"} {
			if _, err := runs.ByOperation(ctx, "", op); !errors.Is(err, ErrRunNotFound) {
				t.Errorf("alias %s = %v, want ErrRunNotFound", op, err)
			}
		}
		if _, err := runs.ByOperation(ctx, "", "op-4"); err != nil {
			t.Errorf("s2 alias dropped with an s1 eviction: %v", err)
		}
		if _, err := runs.RunForSession(ctx, "s1"); !errors.Is(err, ErrRunNotFound) {
			t.Errorf("s1 on-session pointer = %v, want ErrRunNotFound", err)
		}
		live, err := runs.SessionRuns(ctx, "s1")
		if err != nil || len(live) != 0 {
			t.Errorf("s1 rows = %d, %v, want none", len(live), err)
		}
		left, err := runs.SessionRuns(ctx, "s2")
		if err != nil || len(left) != 1 || left[0].RunID != "r3" {
			t.Errorf("s2 rows = %v, %v, want [r3]", left, err)
		}
		// Eviction drops the runs' notices, claimed ones included; the
		// untouched session's notice survives.
		pending, err := runs.Notices(ctx, 10)
		if err != nil {
			t.Fatalf("notices: %v", err)
		}
		if len(pending) != 1 || pending[0].RunID != "r3" {
			t.Errorf("notices after eviction = %v, want r3 only", pending)
		}
		if err := runs.AckNotice(ctx, claimed[0].ID); err == nil {
			t.Errorf("claimed notice of an evicted run acked")
		}
	})
}
