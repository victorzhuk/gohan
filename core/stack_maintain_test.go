package gohan

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// maintainSessions wraps the memory session log so the tests record what
// the retention purge removed. Listing, lookup and purging run through the
// store's own retention surfaces.
type maintainSessions struct {
	*stores.MemorySessionLog

	mu    sync.Mutex
	purge []string
}

func newMaintainSessions(now func() time.Time) *maintainSessions {
	return &maintainSessions{MemorySessionLog: stores.NewMemorySessionLog(
		stores.WithMemorySessionClock(now),
		stores.WithSessionPrincipals(maintainPrincipal),
	)}
}

// maintainTenantKey carries the seeding principal's tenant in ctx.
type maintainTenantKey struct{}

func maintainPrincipal(ctx context.Context) (types.Principal, bool) {
	tenant, ok := ctx.Value(maintainTenantKey{}).(string)
	if !ok {
		return types.Principal{}, false
	}
	return types.Principal{
		Tenant:  tenant,
		Subject: "u1",
		Scopes:  []string{"session:read", "session:write", "session:hold"},
	}, true
}

func maintainCtx(tenant string) context.Context {
	return context.WithValue(context.Background(), maintainTenantKey{}, tenant)
}

// maintainSeedSession creates the session at instant at on the shared
// clock, so its LastActivity ages the way the sweep expects, then applies
// the patch. The clock is the test's captured variable, borrowed through
// the pointer and restored after the seed.
func maintainSeedSession(t *testing.T, log *maintainSessions, clock *time.Time, id, tenant string, at time.Time, patch func(*stores.SessionPatch)) {
	t.Helper()
	saved := *clock
	*clock = at
	defer func() { *clock = saved }()
	ctx := maintainCtx(tenant)
	if _, err := log.Append(ctx, id, 0, types.Message{Role: types.RoleUser}); err != nil {
		t.Fatalf("seed session %s: %v", id, err)
	}
	if patch != nil {
		p := stores.SessionPatch{}
		patch(&p)
		if err := log.UpdateSession(ctx, id, p); err != nil {
			t.Fatalf("patch session %s: %v", id, err)
		}
	}
}

func (f *maintainSessions) PurgeSession(ctx context.Context, tenant, sessionID string) (int, error) {
	n, err := f.MemorySessionLog.PurgeSession(ctx, tenant, sessionID)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.purge = append(f.purge, sessionID)
	}
	return n, nil
}

func (f *maintainSessions) has(sessionID string) bool {
	_, err := f.RetentionSession(context.Background(), sessionID)
	return err == nil
}

// maintainSessionsNoReader exposes the memory session log through the
// frozen v0.4.5 retention port: the ordinary log surface, tenant listing
// and purging, with no single read. The compile assertion pins the port a
// consumer implementer satisfies: eviction without the reader skips whole,
// while purges and expiry still run.
type maintainSessionsNoReader struct {
	stores.SessionLog
	stores.SessionRetentionPurger

	log *stores.MemorySessionLog

	mu    sync.Mutex
	purge []string
}

var _ stores.SessionRetentionLister = (*maintainSessionsNoReader)(nil)

func newMaintainSessionsNoReader(log *stores.MemorySessionLog) *maintainSessionsNoReader {
	return &maintainSessionsNoReader{
		SessionLog:             log,
		SessionRetentionPurger: log,
		log:                    log,
	}
}

func (f *maintainSessionsNoReader) RetentionSessions(ctx context.Context, tenant string) ([]stores.SessionMeta, error) {
	return f.log.RetentionSessions(ctx, tenant)
}

func (f *maintainSessionsNoReader) PurgeSession(ctx context.Context, tenant, sessionID string) (int, error) {
	n, err := f.SessionRetentionPurger.PurgeSession(ctx, tenant, sessionID)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.purge = append(f.purge, sessionID)
	}
	return n, nil
}

// maintainRuns wraps the memory runs store so the tests record which ids
// eviction removed; the eviction contract is the store's own.
type maintainRuns struct {
	*stores.MemoryRuns

	mu      sync.Mutex
	evicted []string
}

func newMaintainRuns(now func() time.Time) *maintainRuns {
	return &maintainRuns{MemoryRuns: stores.NewMemoryRuns(stores.WithMemoryRunClock(now))}
}

func (f *maintainRuns) EvictRuns(ctx context.Context, runIDs []string, stillEligible func(context.Context, stores.Run) (bool, error)) ([]string, error) {
	removed, err := f.MemoryRuns.EvictRuns(ctx, runIDs, stillEligible)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.evicted = append(f.evicted, removed...)
	return removed, nil
}

// pendingEviction probes the store's recovery contract for a run id whose
// row eviction already dropped: a cleanup not confirmed yet reports the id
// again. The always-true predicate is safe here because the row is gone.
func pendingEviction(t *testing.T, f *maintainRuns, runID string) bool {
	t.Helper()
	removed, err := f.EvictRuns(context.Background(), []string{runID},
		func(context.Context, stores.Run) (bool, error) { return true, nil })
	if err != nil {
		t.Fatalf("probe pending eviction %s: %v", runID, err)
	}
	return len(removed) == 1 && removed[0] == runID
}

// maintainEvents wraps the memory event log so a test can refuse the next
// erasure call and record the erasure batches; expiry runs through the
// store's own ExpireRuns.
type maintainEvents struct {
	*stores.MemoryEventLog

	mu       sync.Mutex
	erased   [][]string
	eraseErr error
}

func newMaintainEvents(now func() time.Time) *maintainEvents {
	return &maintainEvents{MemoryEventLog: stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(now))}
}

// seedEvents appends one event for the run, stamped at at so expiry can
// split the run's window around the tenant's cutoff.
func (f *maintainEvents) seedEvents(t *testing.T, runID string, at time.Time) {
	t.Helper()
	if err := f.Append(context.Background(), runID, stores.Event{
		Payload: types.LimitWarning{Limit: "tokens"},
		Meta:    types.EventMeta{Time: at},
	}); err != nil {
		t.Fatalf("seed event for %s: %v", runID, err)
	}
}

func (f *maintainEvents) EraseRuns(ctx context.Context, runIDs []string) (int, error) {
	f.mu.Lock()
	ids := slices.Clone(runIDs)
	f.erased = append(f.erased, ids)
	err := f.eraseErr
	f.mu.Unlock()
	if err != nil {
		return 0, err
	}
	return f.MemoryEventLog.EraseRuns(ctx, runIDs)
}

// maintainEventsNoEraser hides the memory log's erasure surface so the
// stack sees an event log without EventEraser.
type maintainEventsNoEraser struct {
	stores.EventLog
}

// maintainBackend records the backend maintenance hook calls.
type maintainBackend struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (b *maintainBackend) hook(context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	return b.err
}

// maintainSource overrides the retention policy for the tenants it names.
type maintainSource map[string]stores.RetentionPolicy

func (m maintainSource) Retention(_ context.Context, tenant string) (stores.RetentionPolicy, bool) {
	p, ok := m[tenant]
	return p, ok
}

func maintainSeedRun(t *testing.T, ctx context.Context, runs *maintainRuns, sessionID, runID string, state stores.RunState) {
	t.Helper()
	lease, err := runs.Start(ctx, stores.Run{
		SessionID: sessionID,
		RunID:     runID,
	}, stores.LeaseTTL)
	if err != nil {
		t.Fatalf("seed run %s: %v", runID, err)
	}
	switch state {
	case stores.Running:
	case stores.Suspended:
		if err := runs.Suspend(ctx, lease, types.ResumeToken("tok_"+runID)); err != nil {
			t.Fatalf("suspend run %s: %v", runID, err)
		}
	case stores.Finished, stores.Failed:
		if err := runs.Finish(ctx, lease, state, nil, ""); err != nil {
			t.Fatalf("finish run %s: %v", runID, err)
		}
	default:
		t.Fatalf("cannot seed run %s in state %v", runID, state)
	}
}

func maintainPurgeRecords(t *testing.T, audit stores.AuditLog) []stores.AuditRecord {
	t.Helper()
	var out []stores.AuditRecord
	for rec, err := range audit.Read(context.Background(), "") {
		if err != nil {
			t.Fatalf("read audit: %v", err)
		}
		if rec.Kind == stores.AuditPurge {
			out = append(out, rec)
		}
	}
	return out
}

// maintainReadEvents collects the events one run's public Read yields from
// cursor afterSeq, stopping at the first error.
func maintainReadEvents(t *testing.T, ctx context.Context, log *maintainEvents, runID string, afterSeq int64) ([]stores.Event, error) {
	t.Helper()
	var out []stores.Event
	for e, err := range log.Read(ctx, runID, afterSeq) {
		if err != nil {
			return out, err
		}
		out = append(out, e)
	}
	return out, nil
}

func assertIDs(t *testing.T, what string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("%s = %v, want %v", what, got, want)
		}
	}
}

func TestMaintain(t *testing.T) {
	ctx := context.Background()

	t.Run("subject memory expires at the earlier tenant or store cutoff", func(t *testing.T) {
		const day = 24 * time.Hour
		start := time.Now()
		clock := start
		now := func() time.Time { return clock }
		notes := stores.NewMemoryNotes(stores.WithMemoryNotesClock(now))
		short := stores.DefaultRetentionPolicy
		short.Working = 30 * day
		stack, err := testBuild(
			WithStores(stores.Stores{Notes: notes, SessionLog: newMaintainSessions(now)}),
			WithRetentionTenants(func(context.Context) ([]string, error) {
				return []string{"t1", "t2"}, nil
			}),
			WithRetentionSource(maintainSource{"t1": short}),
			WithRetentionClock(now),
		)
		if err != nil {
			t.Fatal(err)
		}
		first := stores.NotesKey{Scope: stores.ScopeSubject, Tenant: "t1", Subject: "u1"}
		second := first
		second.Tenant = "t2"
		for _, k := range []stores.NotesKey{first, second} {
			if err := notes.Put(ctx, k, stores.MemoryEntry{ID: "old"}); err != nil {
				t.Fatal(err)
			}
		}
		clock = start.Add(day)
		if err := notes.Put(ctx, first, stores.MemoryEntry{ID: "fresh"}); err != nil {
			t.Fatal(err)
		}
		sweep := func(age time.Duration, want int) {
			t.Helper()
			clock = start.Add(age)
			report, err := stack.Maintain(ctx)
			if err != nil || report.Purged["memory"] != want {
				t.Fatalf("at %v maintenance = (%+v, %v), want %d memory entries removed", age, report, err, want)
			}
		}
		sweep(short.Working, 1)
		if got, err := notes.Entries(ctx, first); err != nil || len(got) != 1 || got[0].ID != "fresh" || got[0].Version != 2 {
			t.Fatalf("short policy entries = (%v, %v), want fresh version 2", got, err)
		}
		if got, err := notes.Entries(ctx, second); err != nil || len(got) != 1 || got[0].ID != "old" {
			t.Fatalf("default policy entries = (%v, %v), want old", got, err)
		}
		sweep(short.Working, 0)
		sweep(short.Working+day, 1)
		sweep(stores.DefaultMemoryTTL, 1)
		sweep(stores.DefaultMemoryTTL, 0)
	})

	t.Run("working-state.notes-follow-working-retention", func(t *testing.T) {
		const day = 24 * time.Hour
		clock := time.Now()
		now := func() time.Time { return clock }
		notes := stores.NewMemoryNotes(stores.WithMemoryNotesClock(now))
		sessions := &maintainSessions{MemorySessionLog: stores.NewMemorySessionLog(
			stores.WithMemorySessionClock(now),
			stores.WithSessionPrincipals(maintainPrincipal),
			stores.WithSessionDependents(notes),
		)}
		stack, err := testBuild(
			WithTenant(types.Tenant{ID: "t1"}),
			WithStores(stores.Stores{SessionLog: sessions, Notes: notes}),
			WithRetentionClock(now),
		)
		if err != nil {
			t.Fatal(err)
		}
		maintainSeedSession(t, sessions, &clock, "old", "t1", clock, nil)
		maintainSeedSession(t, sessions, &clock, "held", "t1", clock, func(p *stores.SessionPatch) {
			p.Hold = new("case-42")
		})
		key := func(id string) stores.NotesKey {
			return stores.NotesKey{Scope: stores.ScopeSession, Tenant: "t1", Subject: "u1", Session: id}
		}
		other := key("other")
		other.Tenant = "t2"
		for _, k := range []stores.NotesKey{key("old"), key("held"), key("updated"), other} {
			if _, err := notes.Write(ctx, k, 0, "original"); err != nil {
				t.Fatal(err)
			}
		}
		check := func(k stores.NotesKey, want int64) {
			t.Helper()
			if _, version, err := notes.Read(ctx, k); err != nil || version != want {
				t.Errorf("notes %v version = %d, %v, want %d", k, version, err, want)
			}
		}
		clock = clock.Add(100 * day)
		if _, err := stack.Maintain(ctx); err != nil || sessions.has("old") {
			t.Fatalf("session should be purged after 100 days, err = %v", err)
		}
		check(key("old"), 1)
		maintainSeedSession(t, sessions, &clock, "old", "t2", clock, nil)
		reused := key("old")
		reused.Tenant = "t2"
		if _, err := notes.Write(ctx, reused, 0, "new owner"); err != nil {
			t.Fatal(err)
		}
		if err := sessions.Delete(maintainCtx("t2"), "old"); err != nil {
			t.Fatal(err)
		}
		check(reused, 0)
		check(key("old"), 1)
		if _, err := notes.Write(ctx, key("updated"), 1, "recent"); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(100 * day)
		report, err := stack.Maintain(ctx)
		if err != nil || report.Purged["notes"] != 1 || report.Held != 1 {
			t.Errorf("working sweep = %+v, %v, want one expired note and one hold", report, err)
		}
		check(key("old"), 0)
		check(key("held"), 1)
		check(other, 1)
		check(key("updated"), 2)
		if _, err := stack.EraseSubject(types.WithPrincipal(ctx, types.Principal{Tenant: "t1", Subject: "u1"}), "t1", "u1"); err != nil {
			t.Fatal(err)
		}
		check(key("held"), 1)
		check(other, 1)
		check(key("updated"), 0)
	})

	t.Run("stores.maintain-covers-runs-and-events", func(t *testing.T) {
		clock := time.Now()
		now := func() time.Time { return clock }
		policy := stores.DefaultRetentionPolicy

		sessions := newMaintainSessions(now)
		maintainSeedSession(t, sessions, &clock, "s-old", "t1", clock.Add(-120*24*time.Hour), nil)
		maintainSeedSession(t, sessions, &clock, "s-young", "t1", clock.Add(-10*24*time.Hour), nil)
		runs := newMaintainRuns(now)
		maintainSeedRun(t, ctx, runs, "s-old", "r-old", stores.Finished)
		maintainSeedRun(t, ctx, runs, "s-young", "r-young", stores.Finished)
		events := newMaintainEvents(now)
		events.seedEvents(t, "r-young", clock.Add(-100*24*time.Hour))
		events.seedEvents(t, "r-young", clock.Add(-10*24*time.Hour))

		backend := &maintainBackend{}
		audit := stores.NewMemoryAuditLog()
		stack, err := testBuild(
			WithTenant(types.Tenant{ID: "t1"}),
			WithStores(stores.Stores{
				SessionLog:  sessions,
				Runs:        runs,
				Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(now)),
				EventLog:    events,
				Audit:       audit,
			}),
			WithRetentionClock(now),
			WithBackendMaintain(backend.hook),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}

		report, err := stack.Maintain(ctx)
		if err != nil {
			t.Fatalf("maintain: %v", err)
		}

		assertIDs(t, "evicted runs", runs.evicted, []string{"r-old"})
		if pendingEviction(t, runs, "r-old") {
			t.Fatal("completed eviction still recorded as pending")
		}
		assertIDs(t, "purged sessions", sessions.purge, []string{"s-old"})
		if sessions.has("s-old") {
			t.Fatal("aging session survived its purge")
		}
		if !sessions.has("s-young") {
			t.Fatal("young session was purged before its cutoff")
		}
		young, err := runs.SessionRuns(ctx, "s-young")
		if err != nil {
			t.Fatalf("list young runs: %v", err)
		}
		if len(young) != 1 || young[0].RunID != "r-young" {
			t.Fatalf("young session runs = %+v, want [r-young] in place", young)
		}
		kept, err := maintainReadEvents(t, ctx, events, "r-young", 1)
		if err != nil || len(kept) != 1 || kept[0].Meta.Seq != 2 {
			t.Fatalf("young run events after expiry = %v (err %v), want the post-cutoff event kept", kept, err)
		}
		if got, err := maintainReadEvents(t, ctx, events, "r-old", 0); err != nil || len(got) != 0 {
			t.Fatalf("evicted run events = %v (err %v), want none", got, err)
		}
		for store, want := range map[string]int{"runs": 1, "events": 1, "sessions": 1} {
			if got := report.Purged[store]; got != want {
				t.Fatalf("report.Purged[%s] = %d, want %d", store, got, want)
			}
		}
		if report.Held != 0 {
			t.Fatalf("report.Held = %d, want 0", report.Held)
		}
		records := maintainPurgeRecords(t, audit)
		if len(records) != 1 {
			t.Fatalf("purge audit records = %d, want 1", len(records))
		}
		rec := records[0]
		if rec.Tenant != "t1" || rec.Kind != stores.AuditPurge {
			t.Fatalf("purge record = tenant %s kind %s, want t1 %s", rec.Tenant, rec.Kind, stores.AuditPurge)
		}
		want, err := json.Marshal(map[string]any{
			"policy": policy,
			"purged": map[string]int{"events": 1, "runs": 1, "sessions": 1},
			"held":   0,
		})
		if err != nil {
			t.Fatalf("marshal want: %v", err)
		}
		if rec.Decision != string(want) {
			t.Fatalf("purge detail = %s, want %s", rec.Decision, want)
		}
		if backend.calls != 1 {
			t.Fatalf("backend hook calls = %d, want 1", backend.calls)
		}
	})

	t.Run("stores.maintain-isolates-retention", func(t *testing.T) {
		clock := time.Now()
		now := func() time.Time { return clock }
		idle := clock.Add(-40 * 24 * time.Hour)

		sessions := newMaintainSessions(now)
		maintainSeedSession(t, sessions, &clock, "s-age", "t1", idle, nil)
		maintainSeedSession(t, sessions, &clock, "s-hold", "t1", idle, func(p *stores.SessionPatch) { hold := "case-42"; p.Hold = &hold })
		maintainSeedSession(t, sessions, &clock, "s-pin", "t1", idle, func(p *stores.SessionPatch) { yes := true; p.Pinned = &yes })
		maintainSeedSession(t, sessions, &clock, "s-live", "t1", idle, nil)
		maintainSeedSession(t, sessions, &clock, "s-cp", "t1", idle, nil)
		maintainSeedSession(t, sessions, &clock, "s-t2", "t2", idle, nil)
		runs := newMaintainRuns(now)
		maintainSeedRun(t, ctx, runs, "s-age", "r-age", stores.Finished)
		maintainSeedRun(t, ctx, runs, "s-hold", "r-hold", stores.Finished)
		maintainSeedRun(t, ctx, runs, "s-pin", "r-pin", stores.Finished)
		maintainSeedRun(t, ctx, runs, "s-live", "r-live", stores.Running)
		maintainSeedRun(t, ctx, runs, "s-cp", "r-cp", stores.Suspended)
		maintainSeedRun(t, ctx, runs, "s-t2", "r-t2", stores.Finished)

		checkpoints := stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(now))
		if _, err := checkpoints.Put(types.WithRunInfo(ctx, types.RunInfo{RunID: "r-cp"}), stores.Checkpoint{
			RunID:     "r-cp",
			SessionID: "s-cp",
			ExpiresAt: clock.Add(-time.Hour),
		}); err != nil {
			t.Fatalf("seed checkpoint: %v", err)
		}

		events := newMaintainEvents(now)
		events.seedEvents(t, "r-age", clock.Add(-100*24*time.Hour))
		events.seedEvents(t, "r-t2", clock.Add(-100*24*time.Hour))
		audit := stores.NewMemoryAuditLog()
		stack, err := testBuild(
			WithStores(stores.Stores{
				SessionLog:  sessions,
				Runs:        runs,
				Checkpoints: checkpoints,
				EventLog:    events,
				Audit:       audit,
			}),
			WithRetentionTenants(func(context.Context) ([]string, error) {
				return []string{"t1", "t2"}, nil
			}),
			WithRetentionSource(maintainSource{
				"t1": {Conversation: 30 * 24 * time.Hour, Audit: 365 * 24 * time.Hour},
			}),
			WithRetentionClock(now),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}

		report, err := stack.Maintain(ctx)
		if err != nil {
			t.Fatalf("maintain: %v", err)
		}

		assertIDs(t, "evicted runs", runs.evicted, []string{"r-age", "r-cp"})
		assertIDs(t, "purged sessions", sessions.purge, []string{"s-age", "s-cp"})
		for _, id := range []string{"s-hold", "s-pin", "s-live", "s-t2"} {
			if !sessions.has(id) {
				t.Fatalf("session %s did not survive maintenance", id)
			}
		}
		for sessionID, runID := range map[string]string{
			"s-hold": "r-hold", "s-pin": "r-pin", "s-live": "r-live", "s-t2": "r-t2",
		} {
			list, err := runs.SessionRuns(ctx, sessionID)
			if err != nil {
				t.Fatalf("list %s runs: %v", sessionID, err)
			}
			if len(list) != 1 || list[0].RunID != runID {
				t.Fatalf("%s runs = %+v, want [%s] in place", sessionID, list, runID)
			}
		}
		if report.Held != 1 {
			t.Fatalf("report.Held = %d, want 1", report.Held)
		}
		if report.Purged["runs"] != 2 || report.Purged["sessions"] != 2 {
			t.Fatalf("report.Purged = %v, want runs 2 and sessions 2", report.Purged)
		}
		if report.Purged["events"] != 1 {
			t.Fatalf("report.Purged[events] = %d, want 1", report.Purged["events"])
		}
		if got, err := maintainReadEvents(t, ctx, events, "r-t2", 1); err != nil || len(got) != 0 {
			t.Fatalf("t2 run events after expiry = %v (err %v), want the pre-cutoff event expired", got, err)
		}
		if _, err := maintainReadEvents(t, ctx, events, "r-t2", 0); !errors.Is(err, stores.ErrStaleCursor) {
			t.Fatalf("expired run cursor read = %v, want ErrStaleCursor with the sequence entry kept", err)
		}
		if got, err := maintainReadEvents(t, ctx, events, "r-age", 0); err != nil || len(got) != 0 {
			t.Fatalf("evicted run events = %v (err %v), want none", got, err)
		}
		records := maintainPurgeRecords(t, audit)
		if len(records) != 2 {
			t.Fatalf("purge audit records = %d, want 2", len(records))
		}
		slices.SortFunc(records, func(a, b stores.AuditRecord) int { return strings.Compare(a.Tenant, b.Tenant) })
		t1Detail, err := json.Marshal(map[string]any{
			"policy": stores.RetentionPolicy{Conversation: 30 * 24 * time.Hour, Audit: 365 * 24 * time.Hour},
			"purged": map[string]int{"runs": 2, "sessions": 2},
			"held":   1,
		})
		if err != nil {
			t.Fatalf("marshal t1 detail: %v", err)
		}
		if records[0].Tenant != "t1" || records[0].Decision != string(t1Detail) {
			t.Fatalf("t1 purge detail = %s/%s, want t1/%s", records[0].Tenant, records[0].Decision, t1Detail)
		}
		t2Detail, err := json.Marshal(map[string]any{
			"policy": stores.DefaultRetentionPolicy,
			"purged": map[string]int{"events": 1},
			"held":   0,
		})
		if err != nil {
			t.Fatalf("marshal t2 detail: %v", err)
		}
		if records[1].Tenant != "t2" || records[1].Decision != string(t2Detail) {
			t.Fatalf("t2 purge detail = %s/%s, want t2/%s", records[1].Tenant, records[1].Decision, t2Detail)
		}
	})

	t.Run("stores.eviction-requires-session-read", func(t *testing.T) {
		clock := time.Now()
		now := func() time.Time { return clock }

		memLog := stores.NewMemorySessionLog(
			stores.WithMemorySessionClock(now),
			stores.WithSessionPrincipals(maintainPrincipal),
		)
		sessions := newMaintainSessionsNoReader(memLog)
		seed := &maintainSessions{MemorySessionLog: memLog}
		maintainSeedSession(t, seed, &clock, "s-run", "t1", clock.Add(-120*24*time.Hour), nil)
		maintainSeedSession(t, seed, &clock, "s-young", "t1", clock.Add(-10*24*time.Hour), nil)
		maintainSeedSession(t, seed, &clock, "s-empty", "t1", clock.Add(-120*24*time.Hour), nil)
		runs := newMaintainRuns(now)
		maintainSeedRun(t, ctx, runs, "s-run", "r-run", stores.Finished)
		maintainSeedRun(t, ctx, runs, "s-young", "r-young", stores.Finished)
		events := newMaintainEvents(now)
		events.seedEvents(t, "r-young", clock.Add(-100*24*time.Hour))

		stack, err := testBuild(
			WithTenant(types.Tenant{ID: "t1"}),
			WithStores(stores.Stores{
				SessionLog:  sessions,
				Runs:        runs,
				Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(now)),
				EventLog:    events,
				Audit:       stores.NewMemoryAuditLog(),
			}),
			WithRetentionClock(now),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}

		report, err := stack.Maintain(ctx)
		if err != nil {
			t.Fatalf("maintain: %v", err)
		}

		if len(runs.evicted) != 0 {
			t.Fatalf("evicted = %v, want none while the session read is missing", runs.evicted)
		}
		list, err := runs.SessionRuns(ctx, "s-run")
		if err != nil {
			t.Fatalf("list s-run runs: %v", err)
		}
		if len(list) != 1 || list[0].RunID != "r-run" {
			t.Fatalf("s-run runs = %+v, want [r-run] in place", list)
		}
		if !seed.has("s-run") {
			t.Fatal("aging session purged although eviction is unwired")
		}
		young, err := runs.SessionRuns(ctx, "s-young")
		if err != nil {
			t.Fatalf("list s-young runs: %v", err)
		}
		if len(young) != 1 || young[0].RunID != "r-young" {
			t.Fatalf("s-young runs = %+v, want [r-young] in place", young)
		}
		if report.Purged["events"] != 1 {
			t.Fatalf("report.Purged[events] = %d, want the pre-cutoff event expired", report.Purged["events"])
		}
		assertIDs(t, "purged sessions", sessions.purge, []string{"s-empty"})
		if seed.has("s-empty") {
			t.Fatal("old empty session survived its purge")
		}
		if report.Purged["runs"] != 0 {
			t.Fatalf("report.Purged[runs] = %d, want 0", report.Purged["runs"])
		}
	})

	t.Run("missing event eraser keeps the aging session whole", func(t *testing.T) {
		clock := time.Now()
		now := func() time.Time { return clock }
		sessions := newMaintainSessions(now)
		maintainSeedSession(t, sessions, &clock, "s-old", "t1", clock.Add(-120*24*time.Hour), nil)
		runs := newMaintainRuns(now)
		maintainSeedRun(t, ctx, runs, "s-old", "r-old", stores.Finished)
		stack, err := testBuild(
			WithTenant(types.Tenant{ID: "t1"}),
			WithStores(stores.Stores{
				SessionLog:  sessions,
				Runs:        runs,
				Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(now)),
				EventLog:    &maintainEventsNoEraser{EventLog: stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(now))},
				Audit:       stores.NewMemoryAuditLog(),
			}),
			WithRetentionClock(now),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}

		report, err := stack.Maintain(ctx)
		if err != nil {
			t.Fatalf("maintain: %v", err)
		}
		if len(report.Purged) != 0 {
			t.Fatalf("report.Purged = %v, want empty", report.Purged)
		}
		if len(runs.evicted) != 0 {
			t.Fatalf("evicted = %v, want none", runs.evicted)
		}
		if !sessions.has("s-old") {
			t.Fatal("aging session purged while its event erasure surface is missing")
		}
		list, err := runs.SessionRuns(ctx, "s-old")
		if err != nil {
			t.Fatalf("list runs: %v", err)
		}
		if len(list) != 1 || list[0].RunID != "r-old" {
			t.Fatalf("runs = %+v, want [r-old] in place", list)
		}
	})

	t.Run("lease change at eviction keeps the session whole", func(t *testing.T) {
		clock := time.Now()
		now := func() time.Time { return clock }
		sessions := newMaintainSessions(now)
		maintainSeedSession(t, sessions, &clock, "s-live", "t1", clock.Add(-120*24*time.Hour), nil)
		runs := newMaintainRuns(now)
		maintainSeedRun(t, ctx, runs, "s-live", "r-live", stores.Running)
		clock = clock.Add(2 * stores.LeaseTTL)

		stack, err := testBuild(
			WithTenant(types.Tenant{ID: "t1"}),
			WithStores(stores.Stores{
				SessionLog:  sessions,
				Runs:        runs,
				Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(now)),
				EventLog:    newMaintainEvents(now),
				Audit:       stores.NewMemoryAuditLog(),
			}),
			WithRetentionClock(now),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}

		report, err := stack.Maintain(ctx)
		if err != nil {
			t.Fatalf("maintain: %v", err)
		}
		if report.Purged["sessions"] != 0 || len(sessions.purge) != 0 {
			t.Fatalf("purged sessions = %v, want none", sessions.purge)
		}
		if len(runs.evicted) != 0 {
			t.Fatalf("evicted = %v, want none", runs.evicted)
		}
		if !sessions.has("s-live") {
			t.Fatal("session purged although its run refused eviction")
		}
		list, err := runs.SessionRuns(ctx, "s-live")
		if err != nil {
			t.Fatalf("list runs: %v", err)
		}
		if len(list) != 1 || list[0].RunID != "r-live" {
			t.Fatalf("runs = %+v, want [r-live] in place", list)
		}
	})

	t.Run("failed event cleanup retries through the pending ids", func(t *testing.T) {
		clock := time.Now()
		now := func() time.Time { return clock }
		sessions := newMaintainSessions(now)
		maintainSeedSession(t, sessions, &clock, "s-old", "t1", clock.Add(-120*24*time.Hour), nil)
		runs := newMaintainRuns(now)
		maintainSeedRun(t, ctx, runs, "s-old", "r-old", stores.Finished)
		events := newMaintainEvents(now)
		events.eraseErr = errors.New("erase refused")
		stack, err := testBuild(
			WithTenant(types.Tenant{ID: "t1"}),
			WithStores(stores.Stores{
				SessionLog:  sessions,
				Runs:        runs,
				Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(now)),
				EventLog:    events,
				Audit:       stores.NewMemoryAuditLog(),
			}),
			WithRetentionClock(now),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}

		_, err = stack.Maintain(ctx)
		if err == nil || !errors.Is(err, events.eraseErr) {
			t.Fatalf("maintain = %v, want the erase refusal wrapped", err)
		}
		assertIDs(t, "evicted runs", runs.evicted, []string{"r-old"})
		if !pendingEviction(t, runs, "r-old") {
			t.Fatal("evicted run is not recoverable after the failed cleanup")
		}
		if !sessions.has("s-old") {
			t.Fatal("session purged while its event cleanup failed")
		}

		events.eraseErr = nil
		report, err := stack.Maintain(ctx)
		if err != nil {
			t.Fatalf("retry maintain: %v", err)
		}
		assertIDs(t, "purged sessions", sessions.purge, []string{"s-old"})
		if pendingEviction(t, runs, "r-old") {
			t.Fatal("completed eviction still recorded")
		}
		if report.Purged["runs"] != 0 {
			t.Fatalf("retry report runs = %d, want 0", report.Purged["runs"])
		}
		if len(events.erased) != 2 {
			t.Fatalf("erase calls = %d, want 2", len(events.erased))
		}
		assertIDs(t, "retry erase ids", events.erased[1], []string{"r-old"})
	})

	t.Run("no retention lister skips the sweep and runs the backend", func(t *testing.T) {
		backend := &maintainBackend{}
		stack, err := testBuild(
			WithTenant(types.Tenant{ID: "t1"}),
			WithStores(stores.Stores{SessionLog: stores.NewMemorySessionLog()}),
			WithBackendMaintain(backend.hook),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}

		report, err := stack.Maintain(ctx)
		if err != nil {
			t.Fatalf("maintain: %v", err)
		}
		if len(report.Purged) != 0 {
			t.Fatalf("report.Purged = %v, want empty", report.Purged)
		}
		if backend.calls != 1 {
			t.Fatalf("backend hook calls = %d, want 1", backend.calls)
		}
	})

	t.Run("backend failure wraps the cause", func(t *testing.T) {
		cause := errors.New("partition upkeep refused")
		stack, err := testBuild(
			WithTenant(types.Tenant{ID: "t1"}),
			WithStores(stores.Stores{SessionLog: stores.NewMemorySessionLog()}),
			WithBackendMaintain(func(context.Context) error { return cause }),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}

		_, err = stack.Maintain(ctx)
		if err == nil || !errors.Is(err, cause) {
			t.Fatalf("maintain = %v, want the cause wrapped", err)
		}
		if !strings.HasPrefix(err.Error(), "gohan: maintain backend: ") {
			t.Fatalf("maintain error = %q, want the backend wrap prefix", err)
		}
	})

	t.Run("tenant discovery without wiring fails", func(t *testing.T) {
		stack, err := testBuild(
			WithStores(stores.Stores{SessionLog: stores.NewMemorySessionLog()}),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}

		_, err = stack.Maintain(ctx)
		if err == nil || err.Error() != "gohan: maintain: tenant discovery is not wired" {
			t.Fatalf("maintain = %v, want the tenant discovery refusal", err)
		}
	})

	t.Run("retention policy validation at build", func(t *testing.T) {
		_, err := testBuild(WithRetention(stores.RetentionPolicy{Conversation: 30 * 24 * time.Hour}))
		if !errors.Is(err, stores.ErrRetentionAuditShort) {
			t.Fatalf("build = %v, want ErrRetentionAuditShort", err)
		}
	})
}

// maintainRunsNoLister exposes the memory runs store through the frozen Runs
// surface plus eviction and listing, hiding durable pending discovery so the
// stack's in-memory fallback is exercised.
type maintainRunsNoLister struct {
	stores.Runs

	evictor   stores.RunEvictor
	completer stores.RunEvictionCompleter
	lister    stores.SessionRunLister
}

func newMaintainRunsNoLister(inner *maintainRuns) *maintainRunsNoLister {
	return &maintainRunsNoLister{
		Runs:      inner.MemoryRuns,
		evictor:   inner,
		completer: inner,
		lister:    inner,
	}
}

func (f *maintainRunsNoLister) EvictRuns(ctx context.Context, runIDs []string, stillEligible func(context.Context, stores.Run) (bool, error)) ([]string, error) {
	return f.evictor.EvictRuns(ctx, runIDs, stillEligible)
}

func (f *maintainRunsNoLister) CompleteRunEviction(ctx context.Context, runIDs []string) error {
	return f.completer.CompleteRunEviction(ctx, runIDs)
}

func (f *maintainRunsNoLister) SessionRuns(ctx context.Context, sessionID string) ([]stores.Run, error) {
	return f.lister.SessionRuns(ctx, sessionID)
}

// maintainRunsListerOnly exposes durable pending discovery but hides
// completion, so pending ids cannot be acknowledged; the stack must treat
// the capability as absent and keep its in-memory fallback.
type maintainRunsListerOnly struct {
	stores.Runs

	evictor stores.RunEvictor
	lister  stores.SessionRunLister
	pending stores.RunEvictionPendingLister
}

func newMaintainRunsListerOnly(inner *maintainRuns) *maintainRunsListerOnly {
	return &maintainRunsListerOnly{
		Runs:    inner.MemoryRuns,
		evictor: inner,
		lister:  inner,
		pending: inner,
	}
}

func (f *maintainRunsListerOnly) EvictRuns(ctx context.Context, runIDs []string, stillEligible func(context.Context, stores.Run) (bool, error)) ([]string, error) {
	return f.evictor.EvictRuns(ctx, runIDs, stillEligible)
}

func (f *maintainRunsListerOnly) SessionRuns(ctx context.Context, sessionID string) ([]stores.Run, error) {
	return f.lister.SessionRuns(ctx, sessionID)
}

func (f *maintainRunsListerOnly) PendingEvictions(ctx context.Context) ([]string, error) {
	return f.pending.PendingEvictions(ctx)
}

func TestStackMaintain(t *testing.T) {
	ctx := context.Background()

	t.Run("stores.eviction-retry-survives-restart", func(t *testing.T) {
		clock := time.Now()
		now := func() time.Time { return clock }
		sessions := newMaintainSessions(now)
		maintainSeedSession(t, sessions, &clock, "s-old", "t1", clock.Add(-120*24*time.Hour), nil)
		runs := newMaintainRuns(now)
		maintainSeedRun(t, ctx, runs, "s-old", "r-old", stores.Finished)
		events := newMaintainEvents(now)
		events.seedEvents(t, "r-old", clock.Add(-120*24*time.Hour))
		cause := errors.New("erase refused")
		events.eraseErr = cause

		buildStack := func() *Stack {
			t.Helper()
			stack, err := testBuild(
				WithTenant(types.Tenant{ID: "t1"}),
				WithStores(stores.Stores{
					SessionLog:  sessions,
					Runs:        runs,
					Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(now)),
					EventLog:    events,
					Audit:       stores.NewMemoryAuditLog(),
				}),
				WithRetentionClock(now),
			)
			if err != nil {
				t.Fatalf("build stack: %v", err)
			}
			return stack
		}

		first := buildStack()
		if _, err := first.Maintain(ctx); !errors.Is(err, cause) {
			t.Fatalf("first maintain = %v, want the erase refusal", err)
		}
		pending, err := runs.PendingEvictions(ctx)
		if err != nil {
			t.Fatalf("pending evictions: %v", err)
		}
		assertIDs(t, "pending after failed cleanup", pending, []string{"r-old"})

		second := buildStack()
		if _, err := second.Maintain(ctx); !errors.Is(err, cause) {
			t.Fatalf("restart maintain = %v, want the erase refusal", err)
		}
		if len(events.erased) != 2 {
			t.Fatalf("erase calls = %d, want the restart retry to attempt cleanup", len(events.erased))
		}
		pending, err = runs.PendingEvictions(ctx)
		if err != nil {
			t.Fatalf("pending evictions after restart: %v", err)
		}
		assertIDs(t, "pending after repeated failure", pending, []string{"r-old"})

		events.eraseErr = nil
		third := buildStack()
		if _, err := third.Maintain(ctx); err != nil {
			t.Fatalf("restart maintain after recovery: %v", err)
		}
		pending, err = runs.PendingEvictions(ctx)
		if err != nil {
			t.Fatalf("pending evictions after cleanup: %v", err)
		}
		assertIDs(t, "pending after confirmed cleanup", pending, nil)
		if got, err := maintainReadEvents(t, ctx, events, "r-old", 0); err != nil || len(got) != 0 {
			t.Fatalf("evicted run events = %v (err %v), want none", got, err)
		}
		assertIDs(t, "purged sessions", sessions.purge, []string{"s-old"})
		for _, batch := range events.erased {
			assertIDs(t, "erase batch", batch, []string{"r-old"})
		}
		erasures := len(events.erased)
		if _, err := third.Maintain(ctx); err != nil {
			t.Fatalf("next sweep: %v", err)
		}
		pending, err = runs.PendingEvictions(ctx)
		if err != nil || len(pending) != 0 {
			t.Fatalf("pending after next sweep = %v (err %v), want none", pending, err)
		}
		if len(events.erased) != erasures {
			t.Fatalf("next sweep erased %d more batch(es), want none", len(events.erased)-erasures)
		}
	})

	t.Run("discovery without completion keeps the local fallback", func(t *testing.T) {
		clock := time.Now()
		now := func() time.Time { return clock }
		sessions := newMaintainSessions(now)
		maintainSeedSession(t, sessions, &clock, "s-old", "t1", clock.Add(-120*24*time.Hour), nil)
		inner := newMaintainRuns(now)
		maintainSeedRun(t, ctx, inner, "s-old", "r-old", stores.Finished)
		runs := newMaintainRunsListerOnly(inner)
		events := newMaintainEvents(now)
		cause := errors.New("erase refused")
		events.eraseErr = cause

		stack, err := testBuild(
			WithTenant(types.Tenant{ID: "t1"}),
			WithStores(stores.Stores{
				SessionLog:  sessions,
				Runs:        runs,
				Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(now)),
				EventLog:    events,
				Audit:       stores.NewMemoryAuditLog(),
			}),
			WithRetentionClock(now),
		)
		if err != nil {
			t.Fatalf("build stack: %v", err)
		}
		if _, err := stack.Maintain(ctx); !errors.Is(err, cause) {
			t.Fatalf("first maintain = %v, want the erase refusal", err)
		}
		assertIDs(t, "local pending after failed cleanup", stack.pendingEvictions("s-old"), []string{"r-old"})
		events.eraseErr = nil
		if _, err := stack.Maintain(ctx); err != nil {
			t.Fatalf("retry maintain: %v", err)
		}
		assertIDs(t, "purged sessions", sessions.purge, []string{"s-old"})
		if len(events.erased) != 2 {
			t.Fatalf("erase calls = %d, want 2", len(events.erased))
		}
		if _, err := stack.Maintain(ctx); err != nil {
			t.Fatalf("next maintain: %v", err)
		}
		if len(events.erased) != 2 {
			t.Fatalf("erase calls after next maintain = %d, want 2", len(events.erased))
		}
	})

	t.Run("in-memory fallback retries without durable discovery", func(t *testing.T) {
		clock := time.Now()
		now := func() time.Time { return clock }
		sessions := newMaintainSessions(now)
		maintainSeedSession(t, sessions, &clock, "s-old", "t1", clock.Add(-120*24*time.Hour), nil)
		inner := newMaintainRuns(now)
		maintainSeedRun(t, ctx, inner, "s-old", "r-old", stores.Finished)
		runs := newMaintainRunsNoLister(inner)
		events := newMaintainEvents(now)
		cause := errors.New("erase refused")
		events.eraseErr = cause

		stack, err := testBuild(
			WithTenant(types.Tenant{ID: "t1"}),
			WithStores(stores.Stores{
				SessionLog:  sessions,
				Runs:        runs,
				Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(now)),
				EventLog:    events,
				Audit:       stores.NewMemoryAuditLog(),
			}),
			WithRetentionClock(now),
		)
		if err != nil {
			t.Fatalf("build stack: %v", err)
		}
		if _, err := stack.Maintain(ctx); !errors.Is(err, cause) {
			t.Fatalf("first maintain = %v, want the erase refusal", err)
		}
		if !pendingEviction(t, inner, "r-old") {
			t.Fatal("store lost the pending eviction record")
		}
		events.eraseErr = nil
		if _, err := stack.Maintain(ctx); err != nil {
			t.Fatalf("retry maintain: %v", err)
		}
		if pendingEviction(t, inner, "r-old") {
			t.Fatal("completed eviction still recorded")
		}
		assertIDs(t, "purged sessions", sessions.purge, []string{"s-old"})
		if len(events.erased) != 2 {
			t.Fatalf("erase calls = %d, want 2", len(events.erased))
		}
		assertIDs(t, "retry erase ids", events.erased[1], []string{"r-old"})
	})
}

// stalePendingRuns returns a stale pending id after another pass completed
// the eviction and a replacement reused the id.
type stalePendingRuns struct {
	*maintainRuns
	once      sync.Once
	onPending func(context.Context)
}

func (f *stalePendingRuns) PendingEvictions(ctx context.Context) ([]string, error) {
	ids, err := f.maintainRuns.PendingEvictions(ctx)
	if err != nil {
		return nil, err
	}
	f.once.Do(func() { f.onPending(ctx) })
	return ids, err
}

func TestMaintainEvictionFence(t *testing.T) {
	ctx := context.Background()

	t.Run("pending eviction fences run id reuse", func(t *testing.T) {
		clock := time.Now()
		now := func() time.Time { return clock }
		sessions := newMaintainSessions(now)
		maintainSeedSession(t, sessions, &clock, "s-old", "t1", clock.Add(-120*24*time.Hour), nil)
		maintainSeedSession(t, sessions, &clock, "s-fresh", "t1", clock.Add(-time.Hour), nil)
		runs := newMaintainRuns(now)
		maintainSeedRun(t, ctx, runs, "s-old", "r-old", stores.Finished)
		maintainSeedRun(t, ctx, runs, "s-fresh", "r-keep", stores.Finished)
		events := newMaintainEvents(now)
		events.seedEvents(t, "r-old", clock.Add(-120*24*time.Hour))
		events.seedEvents(t, "r-keep", clock)
		cause := errors.New("erase refused")
		events.eraseErr = cause

		buildStack := func() *Stack {
			t.Helper()
			stack, err := testBuild(
				WithTenant(types.Tenant{ID: "t1"}),
				WithStores(stores.Stores{
					SessionLog:  sessions,
					Runs:        runs,
					Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(now)),
					EventLog:    events,
					Audit:       stores.NewMemoryAuditLog(),
				}),
				WithRetentionClock(now),
			)
			if err != nil {
				t.Fatalf("build stack: %v", err)
			}
			return stack
		}

		if _, err := buildStack().Maintain(ctx); !errors.Is(err, cause) {
			t.Fatalf("first maintain = %v, want the erase refusal", err)
		}
		for _, sessionID := range []string{"s-old", "s-new"} {
			if _, err := runs.Start(ctx, stores.Run{
				SessionID:   sessionID,
				RunID:       "r-old",
				OperationID: "op-" + sessionID,
			}, stores.LeaseTTL); !errors.Is(err, stores.ErrRunIDExists) {
				t.Fatalf("reuse pending run id on %s = %v, want ErrRunIDExists", sessionID, err)
			}
		}

		events.eraseErr = nil
		if _, err := buildStack().Maintain(ctx); err != nil {
			t.Fatalf("cleanup maintain: %v", err)
		}
		if got, err := maintainReadEvents(t, ctx, events, "r-old", 0); err != nil || len(got) != 0 {
			t.Fatalf("evicted run events = %v (err %v), want none", got, err)
		}
		lease, err := runs.Start(ctx, stores.Run{
			SessionID:   "s-old",
			RunID:       "r-old",
			OperationID: "op-replace",
		}, stores.LeaseTTL)
		if err != nil {
			t.Fatalf("start replacement after cleanup: %v", err)
		}
		_ = lease
		events.seedEvents(t, "r-old", clock)
		if _, err := buildStack().Maintain(ctx); err != nil {
			t.Fatalf("later maintain: %v", err)
		}
		if got, err := maintainReadEvents(t, ctx, events, "r-old", 0); err != nil || len(got) != 1 {
			t.Fatalf("replacement events = %v (err %v), want one survivor", got, err)
		}
		if got, err := maintainReadEvents(t, ctx, events, "r-keep", 0); err != nil || len(got) != 1 {
			t.Fatalf("survivor events = %v (err %v), want one survivor", got, err)
		}
	})

	t.Run("stale discovery spares replacement and survivor events", func(t *testing.T) {
		clock := time.Now()
		now := func() time.Time { return clock }
		sessions := newMaintainSessions(now)
		maintainSeedSession(t, sessions, &clock, "s-old", "t1", clock.Add(-120*24*time.Hour), nil)
		maintainSeedSession(t, sessions, &clock, "s-fresh", "t1", clock.Add(-time.Hour), nil)
		inner := newMaintainRuns(now)
		maintainSeedRun(t, ctx, inner, "s-old", "r-old", stores.Finished)
		maintainSeedRun(t, ctx, inner, "s-fresh", "r-keep", stores.Finished)
		events := newMaintainEvents(now)
		events.seedEvents(t, "r-old", clock.Add(-120*24*time.Hour))
		events.seedEvents(t, "r-keep", clock)
		removed, err := inner.EvictRuns(ctx, []string{"r-old"}, func(context.Context, stores.Run) (bool, error) {
			return true, nil
		})
		if err != nil || !slices.Equal(removed, []string{"r-old"}) {
			t.Fatalf("evict r-old = %v, %v, want [r-old]", removed, err)
		}

		started := false
		runs := &stalePendingRuns{
			maintainRuns: inner,
			onPending: func(c context.Context) {
				if err := inner.CompleteRunEviction(c, []string{"r-old"}); err != nil {
					t.Errorf("complete eviction before reuse: %v", err)
					return
				}
				if _, err := inner.Start(c, stores.Run{SessionID: "s-old", RunID: "r-old"}, stores.LeaseTTL); err != nil {
					t.Errorf("start replacement: %v", err)
					return
				}
				events.seedEvents(t, "r-old", clock)
				started = true
			},
		}
		stack, err := testBuild(
			WithTenant(types.Tenant{ID: "t1"}),
			WithStores(stores.Stores{
				SessionLog:  sessions,
				Runs:        runs,
				Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(now)),
				EventLog:    events,
				Audit:       stores.NewMemoryAuditLog(),
			}),
			WithRetentionClock(now),
		)
		if err != nil {
			t.Fatalf("build stack: %v", err)
		}
		if _, err := stack.Maintain(ctx); err != nil {
			t.Fatalf("maintain with stale pending id: %v", err)
		}
		if !started {
			t.Fatal("stale pending hook did not run")
		}
		if len(events.erased) != 0 {
			t.Fatalf("stale cleanup erased %v, want no erasure", events.erased)
		}
		if got, err := maintainReadEvents(t, ctx, events, "r-old", 0); err != nil || len(got) != 2 {
			t.Fatalf("replacement events = %v (err %v), want old and replacement events kept", got, err)
		}
		if got, err := maintainReadEvents(t, ctx, events, "r-keep", 0); err != nil || len(got) != 1 {
			t.Fatalf("survivor events = %v (err %v), want one survivor", got, err)
		}
	})
}

func TestEvictCleanupOverlap(t *testing.T) {
	ctx := context.Background()
	now := time.Now
	runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(now))
	approve := func(context.Context, stores.Run) (bool, error) { return true, nil }

	lease, err := runs.Start(ctx, stores.Run{SessionID: "s-old", RunID: "r-old"}, stores.LeaseTTL)
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	if err := runs.Finish(ctx, lease, stores.Finished, nil, ""); err != nil {
		t.Fatalf("finish run: %v", err)
	}
	removed, err := runs.EvictRuns(ctx, []string{"r-old"}, approve)
	if err != nil || !slices.Equal(removed, []string{"r-old"}) {
		t.Fatalf("evict run = %v, %v, want [r-old]", removed, err)
	}

	cause := errors.New("erase refused")
	var overlapped []string
	err = runs.CleanupEvictions(ctx, []string{"r-old"}, func(c context.Context, ids []string) (int, error) {
		if !slices.Equal(ids, []string{"r-old"}) {
			t.Errorf("first cleanup ids = %v, want [r-old]", ids)
		}
		if _, err := runs.Start(c, stores.Run{SessionID: "s-old", RunID: "r-old"}, stores.LeaseTTL); !errors.Is(err, stores.ErrRunIDExists) {
			t.Errorf("reuse while cleanup pinned = %v, want ErrRunIDExists", err)
		}
		if err := runs.CleanupEvictions(c, []string{"r-old"}, func(_ context.Context, ids []string) (int, error) {
			overlapped = append(overlapped, ids...)
			return 0, nil
		}); err != nil {
			t.Errorf("overlapping cleanup: %v", err)
		}
		if err := runs.CompleteRunEviction(c, []string{"r-old"}); err != nil {
			t.Errorf("legacy completion while pinned: %v", err)
		}
		return 0, cause
	})
	if !errors.Is(err, cause) {
		t.Fatalf("first cleanup = %v, want %v", err, cause)
	}
	if len(overlapped) != 0 {
		t.Fatalf("overlapping cleanup erased %v, want the pinned id skipped", overlapped)
	}
	if pending, err := runs.PendingEvictions(ctx); err != nil || !slices.Equal(pending, []string{"r-old"}) {
		t.Fatalf("pending after failed cleanup = %v, %v, want [r-old]", pending, err)
	}
	if err := runs.CleanupEvictions(ctx, []string{"r-old", "r-old"}, func(c context.Context, ids []string) (int, error) {
		if !slices.Equal(ids, []string{"r-old"}) {
			t.Errorf("second cleanup ids = %v, want [r-old]", ids)
		}
		if _, err := runs.Start(c, stores.Run{SessionID: "s-old", RunID: "r-old"}, stores.LeaseTTL); !errors.Is(err, stores.ErrRunIDExists) {
			t.Errorf("reuse while second cleanup pinned = %v, want ErrRunIDExists", err)
		}
		return 1, nil
	}); err != nil {
		t.Fatalf("second cleanup: %v", err)
	}
	if pending, err := runs.PendingEvictions(ctx); err != nil || len(pending) != 0 {
		t.Fatalf("pending after confirmed cleanup = %v, %v, want none", pending, err)
	}
	if _, err := runs.Start(ctx, stores.Run{SessionID: "s-old", RunID: "r-old"}, stores.LeaseTTL); err != nil {
		t.Fatalf("start replacement after cleanup: %v", err)
	}
}
