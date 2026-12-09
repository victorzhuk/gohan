package stores

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// cascadeFixture wires the memory session log, runs store and event log the
// way a host does: the runs store is the lease holder and a session
// dependent, and its cascade erases run events through the wired event log.
type cascadeFixture struct {
	log    *MemorySessionLog
	runs   *MemoryRuns
	events *MemoryEventLog
	now    *time.Time
}

func newCascadeFixture(base time.Time) *cascadeFixture {
	clock := base
	f := &cascadeFixture{now: &clock}
	now := func() time.Time { return *f.now }
	f.events = NewMemoryEventLog(WithMemoryEventLogClock(now))
	f.runs = NewMemoryRuns(WithMemoryRunClock(now), WithMemoryRunEvents(f.events))
	f.log = NewMemorySessionLog(
		WithMemorySessionClock(now),
		WithSessionPrincipals(principalFromTestCtx),
		WithSessionLeases(f.runs),
		WithSessionDependents(f.runs),
	)
	return f
}

func (f *cascadeFixture) seedSession(t *testing.T, ctx context.Context, id string) {
	t.Helper()
	if _, err := f.log.Append(ctx, id, 0, types.Message{Role: types.RoleUser}); err != nil {
		t.Fatalf("seed session %s: %v", id, err)
	}
}

func (f *cascadeFixture) seedRun(t *testing.T, ctx context.Context, sessionID, runID, operationID string) Lease {
	t.Helper()
	lease, err := f.runs.Start(ctx, Run{
		SessionID:   sessionID,
		RunID:       runID,
		OperationID: operationID,
	}, LeaseTTL)
	if err != nil {
		t.Fatalf("seed run %s: %v", runID, err)
	}
	return lease
}

func (f *cascadeFixture) finishRun(t *testing.T, ctx context.Context, lease Lease) {
	t.Helper()
	if err := f.runs.Finish(ctx, lease, Finished, nil, ""); err != nil {
		t.Fatalf("finish run %s: %v", lease.RunID, err)
	}
}

func (f *cascadeFixture) seedEvent(t *testing.T, runID string, at time.Time) {
	t.Helper()
	if err := f.events.Append(context.Background(), runID, Event{
		Payload: types.LimitWarning{Limit: "tokens"},
		Meta:    types.EventMeta{Time: at},
	}); err != nil {
		t.Fatalf("seed event for %s: %v", runID, err)
	}
}

func (f *cascadeFixture) exists(ctx context.Context, id string) bool {
	_, err := f.log.RetentionSession(ctx, id)
	return err == nil
}

func TestSessionCascade(t *testing.T) {
	t.Run("stores.cascade-refuses-on-descendant", func(t *testing.T) {
		f := newCascadeFixture(time.Now())
		ctx := withTestPrincipal(context.Background(), ownerTenantA)
		f.seedSession(t, ctx, "parent")
		f.seedSession(t, ctx, "child")
		if err := f.log.Link(ctx, "parent", "child", SessionChild); err != nil {
			t.Fatalf("link child: %v", err)
		}
		olderThan := f.now.Add(-24 * time.Hour)

		hold := "case-42"
		holdCtx := withTestPrincipal(context.Background(), types.Principal{
			Tenant:  ownerTenantA.Tenant,
			Subject: ownerTenantA.Subject,
			Scopes:  []string{"session:hold", "session:write"},
		})
		if err := f.log.UpdateSession(holdCtx, "child", SessionPatch{Hold: &hold}); err != nil {
			t.Fatalf("hold child: %v", err)
		}
		if err := f.log.Delete(ctx, "parent"); !errors.Is(err, types.ErrSessionHeld) {
			t.Fatalf("delete parent = %v, want ErrSessionHeld for the held child", err)
		}
		if n, err := f.log.Purge(ctx, olderThan); err != nil || n != 0 {
			t.Fatalf("purge = %d, %v; want the held child to keep the whole candidate", n, err)
		}
		if n, err := f.log.PurgeSession(ctx, ownerTenantA.Tenant, "parent"); err != nil || n != 0 {
			t.Fatalf("retention purge = %d, %v; want the held child to keep the session", n, err)
		}
		if !f.exists(ctx, "parent") || !f.exists(ctx, "child") {
			t.Fatal("a held descendant must keep the whole subtree")
		}

		empty := ""
		if err := f.log.UpdateSession(holdCtx, "child", SessionPatch{Hold: &empty}); err != nil {
			t.Fatalf("clear hold: %v", err)
		}
		lease := f.seedRun(t, ctx, "child", "r-child", "op-child")
		if err := f.log.Delete(ctx, "parent"); !errors.Is(err, types.ErrRunActive) {
			t.Fatalf("delete parent = %v, want ErrRunActive for the leased child", err)
		}
		if n, err := f.log.Purge(ctx, olderThan); err != nil || n != 0 {
			t.Fatalf("purge = %d, %v; want the leased child to keep the whole candidate", n, err)
		}
		if n, err := f.log.PurgeSession(ctx, ownerTenantA.Tenant, "parent"); err != nil || n != 0 {
			t.Fatalf("retention purge = %d, %v; want the leased child to keep the session", n, err)
		}
		if !f.exists(ctx, "parent") || !f.exists(ctx, "child") {
			t.Fatal("a leased descendant must keep the whole subtree")
		}

		f.finishRun(t, ctx, lease)
		if err := f.log.Delete(ctx, "parent"); err != nil {
			t.Fatalf("delete parent after the lease cleared: %v", err)
		}
		if f.exists(ctx, "parent") || f.exists(ctx, "child") {
			t.Fatal("the subtree must leave the store with the parent")
		}
	})

	t.Run("stores.purge-cascades-events", func(t *testing.T) {
		f := newCascadeFixture(time.Now())
		ctx := withTestPrincipal(context.Background(), ownerTenantA)
		f.seedSession(t, ctx, "s1")
		lease := f.seedRun(t, ctx, "s1", "r1", "op-1")
		f.finishRun(t, ctx, lease)
		f.seedEvent(t, "r1", f.now.Add(-time.Hour))
		if _, err := f.events.AppendCompactionEvent(context.Background(), "pub-1", "r1",
			Event{Payload: types.Compacted{PublicationID: "pub-1"}}); err != nil {
			t.Fatalf("append compaction publication: %v", err)
		}

		// A second run is evicted first: its row and notices leave the
		// store, its events and eviction record wait behind the session
		// purge.
		lease2 := f.seedRun(t, ctx, "s1", "r2", "op-2")
		f.finishRun(t, ctx, lease2)
		f.seedEvent(t, "r2", f.now.Add(-2*time.Hour))
		removed, err := f.runs.EvictRuns(ctx, []string{"r2"},
			func(context.Context, Run) (bool, error) { return true, nil })
		if err != nil || len(removed) != 1 || removed[0] != "r2" {
			t.Fatalf("evict r2 = %v, %v; want [r2]", removed, err)
		}
		if ring := f.events.rings["r2"]; ring == nil || ring.count == 0 {
			t.Fatal("the evicted run's events must wait for the dependent cleanup")
		}

		n, err := f.log.PurgeSession(ctx, ownerTenantA.Tenant, "s1")
		if err != nil || n != 1 {
			t.Fatalf("retention purge = %d, %v; want 1", n, err)
		}
		if f.exists(ctx, "s1") {
			t.Fatal("session survived its retention purge")
		}
		if _, err := f.runs.ByID(ctx, "r1"); !errors.Is(err, ErrRunNotFound) {
			t.Fatalf("run row after purge = %v, want ErrRunNotFound", err)
		}
		if _, err := f.runs.ByOperation(ctx, "", "op-1"); !errors.Is(err, ErrRunNotFound) {
			t.Fatalf("operation alias after purge = %v, want ErrRunNotFound", err)
		}
		if len(f.runs.bySess) != 0 || len(f.runs.evictedRuns) != 0 {
			t.Fatalf("run aliases = %v, eviction records = %v; want both empty",
				f.runs.bySess, f.runs.evictedRuns)
		}
		if len(f.events.rings) != 0 || len(f.events.next) != 0 || len(f.events.compactionPubs) != 0 {
			t.Fatalf("events after purge: rings %d, sequences %d, publications %d; want all empty",
				len(f.events.rings), len(f.events.next), len(f.events.compactionPubs))
		}
	})

	t.Run("stores.notices-purged-with-session", func(t *testing.T) {
		f := newCascadeFixture(time.Now())
		ctx := withTestPrincipal(context.Background(), ownerTenantA)
		f.seedSession(t, ctx, "s1")
		lease := f.seedRun(t, ctx, "s1", "r1", "op-1")
		f.finishRun(t, ctx, lease)
		if len(f.runs.notices) != 1 {
			t.Fatalf("pending notices = %d, want the finished run's terminal notice", len(f.runs.notices))
		}
		if err := f.log.Delete(ctx, "s1"); err != nil {
			t.Fatalf("delete session: %v", err)
		}
		if len(f.runs.notices) != 0 {
			t.Fatalf("pending notices after delete = %d, want 0", len(f.runs.notices))
		}
		if _, err := f.runs.ByID(ctx, "r1"); !errors.Is(err, ErrRunNotFound) {
			t.Fatalf("run row after delete = %v, want ErrRunNotFound", err)
		}
	})
}
