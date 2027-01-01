//go:build full

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/victorzhuk/gohan/adapter/postgres"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// sealedEventLog hides the adapter's erasure and per-run expiry surfaces
// behind the plain event port, so a stack's retention pass sees an event log
// that only appends, reads and expires by time.
type sealedEventLog struct{ stores.EventLog }

// retentionCtx carries the owner principal a seeded session is written
// under.
func retentionCtx(tenant, subject string) context.Context {
	return types.WithPrincipal(context.Background(), types.Principal{
		Tenant: tenant, Subject: subject,
		Scopes: []string{"session:read", "session:write"},
	})
}

// retentionFixture wires the postgres stores a stack's retention pass
// drives, with the runs store registered as a session dependent so the
// ordinary cascade reaches run rows.
type retentionFixture struct {
	db          *postgres.DB
	runs        *postgres.Runs
	events      *postgres.EventLog
	sessions    *postgres.SessionLog
	checkpoints *postgres.Checkpoints
	audit       *postgres.AuditLog
}

func newRetentionFixture(t *testing.T, schema string) *retentionFixture {
	t.Helper()
	db := newDB(t, schema)
	runs := postgres.NewRuns(db, postgres.WithRunInfo(types.RunInfoFrom))
	events := postgres.NewEventLog(db)
	owner := types.Principal{Tenant: "t1", Subject: "u1",
		Scopes: []string{"session:read", "session:write"}}
	return &retentionFixture{
		db:          db,
		runs:        runs,
		events:      events,
		sessions:    postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(owner)), postgres.WithSessionDependents(runs)),
		checkpoints: postgres.NewCheckpoints(db),
		audit:       postgres.NewAuditLog(db),
	}
}

func (f *retentionFixture) appendSession(t *testing.T, ctx context.Context, id string) {
	t.Helper()
	if _, err := f.sessions.Append(ctx, id, 0,
		types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
		t.Fatalf("append session %s: %v", id, err)
	}
}

// finishRun starts a run with the given operation id and finishes it in
// state, leaving the operation alias, the run row and (for Failed) its
// notice behind.
func (f *retentionFixture) finishRun(t *testing.T, ctx context.Context, runID, sessionID, operationID string, state stores.RunState) {
	t.Helper()
	l, err := f.runs.Start(ctx, stores.Run{
		RunID: runID, SessionID: sessionID, OperationID: operationID, State: stores.Running,
	}, stores.LeaseTTL)
	if err != nil {
		t.Fatalf("start run %s: %v", runID, err)
	}
	if err := f.runs.Finish(ctx, l, state, nil, ""); err != nil {
		t.Fatalf("finish run %s: %v", runID, err)
	}
}

// stack builds the core stack over the fixture, with a 24 hour conversation
// tier and the test clock.
func (f *retentionFixture) stack(t *testing.T, now func() time.Time, log stores.EventLog) *gohan.Stack {
	t.Helper()
	policy := stores.DefaultRetentionPolicy
	policy.Conversation = 24 * time.Hour
	stack, err := gohan.Build(
		gohan.WithTenant(types.Tenant{ID: "t1"}),
		gohan.WithStores(stores.Stores{
			SessionLog: f.sessions, Runs: f.runs, Checkpoints: f.checkpoints,
			EventLog: log, Audit: f.audit,
		}),
		gohan.WithRetention(policy),
		gohan.WithRetentionClock(now),
	)
	if err != nil {
		t.Fatalf("build stack: %v", err)
	}
	return stack
}

func TestRetention(t *testing.T) {
	ctx := context.Background()

	t.Run("stores.maintain-partition-upkeep-tenant-safe", func(t *testing.T) {
		const schema = "maint_swept"
		db := newDB(t, schema)
		dropPartitions(t, db, schema, "journal_record", "audit_record", "event_record")
		past := time.Now().UTC().AddDate(0, 0, -40)
		seed := postgres.MaintainOptions{Schema: schema, Now: func() time.Time { return past }}
		if _, err := postgres.Maintain(ctx, db.Pool(), seed); err != nil {
			t.Fatalf("seed old window: %v", err)
		}
		events := postgres.NewEventLog(db)
		for _, runID := range []string{"run-30d", "run-2y", "run-hold"} {
			if err := events.Append(ctx, runID, stores.Event{
				Payload: types.TextDelta{Delta: "hi"},
				Meta:    types.EventMeta{Time: past},
			}); err != nil {
				t.Fatalf("append event %s: %v", runID, err)
			}
		}
		older := past.AddDate(0, 0, -5)
		olderDay := older.Format("20060102")
		olderName := fmt.Sprintf("event_record_p%s", olderDay)
		if _, err := db.Pool().Exec(ctx, fmt.Sprintf(
			`CREATE TABLE %s.%s PARTITION OF %s.event_record FOR VALUES FROM ('%s') TO ('%s')`,
			schema, olderName, schema, olderDay, older.AddDate(0, 0, 1).Format("20060102"))); err != nil {
			t.Fatalf("create empty expired partition: %v", err)
		}
		runs := postgres.NewRuns(db, postgres.WithRunInfo(types.RunInfoFrom))
		seedFinishedRun(t, ctx, runs, "s-reap", "r-reap", false)
		if _, err := db.Pool().Exec(ctx,
			`UPDATE `+schema+`.run_record SET heartbeat_at = $1 WHERE run_id = 'r-reap'`,
			time.Now().UTC().AddDate(0, 0, -90)); err != nil {
			t.Fatalf("age dead run heartbeat: %v", err)
		}

		swept := postgres.MaintainOptions{Schema: schema, Retention: 30 * 24 * time.Hour, Swept: true}
		report, err := postgres.Maintain(ctx, db.Pool(), swept)
		if err != nil {
			t.Fatalf("swept maintain: %v", err)
		}
		if !slices.Contains(report.Dropped, olderName) {
			t.Fatalf("dropped %v, want the empty expired partition %s", report.Dropped, olderName)
		}
		occupied := fmt.Sprintf("event_record_p%s", past.Format("20060102"))
		if slices.Contains(report.Dropped, occupied) {
			t.Fatalf("dropped occupied partition %s: %v", occupied, report.Dropped)
		}
		if !toRegclass(t, db, schema+"."+occupied) {
			t.Fatalf("occupied expired partition %s is gone", occupied)
		}
		if n := count(t, db, `SELECT count(*) FROM `+schema+`.event_record`); n != 3 {
			t.Fatalf("event rows = %d, want 3 kept", n)
		}
		if report.Reaped != 0 {
			t.Fatalf("reaped = %d, want 0 after a sweep", report.Reaped)
		}
		if n := count(t, db, `SELECT count(*) FROM `+schema+`.run_record WHERE run_id = 'r-reap'`); n != 1 {
			t.Fatalf("dead run rows = %d, want 1 left to the sweep", n)
		}

		again, err := postgres.Maintain(ctx, db.Pool(), swept)
		if err != nil {
			t.Fatalf("second swept maintain: %v", err)
		}
		if len(again.Dropped) != 0 {
			t.Fatalf("second pass dropped %v, want none", again.Dropped)
		}
	})

	t.Run("stores.maintain-evicts-finished-runs", func(t *testing.T) {
		const schema = "ret_evict"
		f := newRetentionFixture(t, schema)
		pctx := retentionCtx("t1", "u1")
		f.appendSession(t, pctx, "s1")
		f.finishRun(t, pctx, "r1", "s1", "op-1", stores.Finished)
		f.finishRun(t, pctx, "r2", "s1", "", stores.Failed)
		if err := f.events.Append(pctx, "r1", stores.Event{Payload: types.TextDelta{Delta: "hi"}}); err != nil {
			t.Fatalf("append event: %v", err)
		}
		clock := time.Now().UTC().Add(48 * time.Hour)
		stack := f.stack(t, func() time.Time { return clock }, f.events)

		report, err := stack.Maintain(ctx)
		if err != nil {
			t.Fatalf("maintain: %v", err)
		}
		if report.Purged["runs"] != 2 || report.Purged["sessions"] != 1 || report.Held != 0 {
			t.Fatalf("purged = %v held = %d, want runs 2, sessions 1, held 0", report.Purged, report.Held)
		}
		for _, table := range []string{"run_record", "run_notice", "run_signal", "event_record", "event_seq"} {
			if n := count(t, f.db, `SELECT count(*) FROM `+schema+`.`+table); n != 0 {
				t.Fatalf("%s rows = %d, want 0", table, n)
			}
		}
		if _, err := f.runs.ByOperation(ctx, "t1", "op-1"); !errors.Is(err, stores.ErrRunNotFound) {
			t.Fatalf("operation alias survived eviction: %v", err)
		}
		if _, err := f.sessions.RetentionSession(ctx, "s1"); !errors.Is(err, stores.ErrSessionNotFound) {
			t.Fatalf("session survived its purge: %v", err)
		}
		if n := count(t, f.db, `SELECT count(*) FROM `+schema+`.audit_record`); n == 0 {
			t.Fatal("no retention audit record written")
		}
	})

	t.Run("stores.eviction-rechecks-at-mutation", func(t *testing.T) {
		const schema = "ret_recheck"
		f := newRetentionFixture(t, schema)
		pctx := retentionCtx("t1", "u1")
		f.finishRun(t, pctx, "r1", "s1", "", stores.Finished)
		// A running run whose lease already lapsed: a renewal mid-pass is
		// what the recheck must catch.
		if _, err := f.runs.Start(pctx,
			stores.Run{RunID: "r2", SessionID: "s1", State: stores.Running}, stores.LeaseTTL); err != nil {
			t.Fatalf("start r2: %v", err)
		}
		if _, err := f.db.Pool().Exec(ctx,
			`UPDATE `+schema+`.run_record SET lease_expires = $1 WHERE run_id = 'r2'`,
			time.Now().UTC().Add(-time.Hour)); err != nil {
			t.Fatalf("age r2 lease: %v", err)
		}

		renewed := false
		removed, err := f.runs.EvictRuns(ctx, []string{"r1"}, func(ctx context.Context, r stores.Run) (bool, error) {
			if !renewed {
				renewed = true
				// Renew r2's lease from outside the pass: the store's
				// recheck must still see it through its own transaction.
				if _, err := f.db.Pool().Exec(ctx,
					`UPDATE `+schema+`.run_record SET lease_expires = $1 WHERE run_id = 'r2'`,
					time.Now().UTC().Add(time.Hour)); err != nil {
					return false, err
				}
			}
			return true, nil
		})
		if err != nil {
			t.Fatalf("evict under renewed lease: %v", err)
		}
		if len(removed) != 0 {
			t.Fatalf("removed %v while a lease renewed mid-pass", removed)
		}
		if _, err := f.runs.ByID(ctx, "r1"); err != nil {
			t.Fatalf("r1 gone though its session held a live lease: %v", err)
		}

		if _, err := f.db.Pool().Exec(ctx,
			`UPDATE `+schema+`.run_record SET lease_expires = $1 WHERE run_id = 'r2'`,
			time.Now().UTC().Add(-2*time.Hour)); err != nil {
			t.Fatalf("age r2 lease again: %v", err)
		}
		removed, err = f.runs.EvictRuns(ctx, []string{"r1"}, func(context.Context, stores.Run) (bool, error) {
			return true, nil
		})
		if err != nil {
			t.Fatalf("evict after lease lapse: %v", err)
		}
		if !slices.Equal(removed, []string{"r1"}) {
			t.Fatalf("removed %v, want [r1]", removed)
		}

		// A suspended run whose pending checkpoint renews mid-pass stays:
		// the predicate reads the renewal through the pass's transaction.
		l3, err := f.runs.Start(pctx, stores.Run{RunID: "r3", SessionID: "s2", State: stores.Running}, stores.LeaseTTL)
		if err != nil {
			t.Fatalf("start r3: %v", err)
		}
		if err := f.runs.Suspend(pctx, l3, types.ResumeToken("tok-r3")); err != nil {
			t.Fatalf("suspend r3: %v", err)
		}
		if _, err := f.checkpoints.Put(pctx, stores.Checkpoint{
			RunID: "r3", SessionID: "s2",
			ExpiresAt: time.Now().UTC().Add(-time.Hour),
		}); err != nil {
			t.Fatalf("seed checkpoint: %v", err)
		}
		cpRenewed := false
		removed, err = f.runs.EvictRuns(ctx, []string{"r3"}, func(ctx context.Context, r stores.Run) (bool, error) {
			if !cpRenewed {
				cpRenewed = true
				// Put a fresh, live checkpoint from outside the pass: the
				// predicate must still see it through the pass's own
				// transaction, newest row first.
				if _, err := f.checkpoints.Put(pctx, stores.Checkpoint{
					RunID: "r3", SessionID: "s2",
					ExpiresAt: time.Now().UTC().Add(time.Hour),
				}); err != nil {
					return false, err
				}
			}
			cp, _, err := f.checkpoints.PendingInput(ctx, r.RunID)
			if errors.Is(err, stores.ErrCheckpointNotFound) {
				return true, nil
			}
			if err != nil {
				return false, err
			}
			if !cp.ExpiresAt.IsZero() && cp.ExpiresAt.After(time.Now().UTC()) {
				return false, nil
			}
			return true, nil
		})
		if err != nil {
			t.Fatalf("evict renewed checkpoint: %v", err)
		}
		if len(removed) != 0 {
			t.Fatalf("removed %v though the checkpoint renewed mid-pass", removed)
		}
		got, err := f.runs.ByID(ctx, "r3")
		if err != nil {
			t.Fatalf("r3 gone though its checkpoint renewed: %v", err)
		}
		if got.State != stores.Suspended {
			t.Fatalf("r3 state = %v, want Suspended", got.State)
		}

		if _, err := f.db.Pool().Exec(ctx,
			`DELETE FROM `+schema+`.checkpoint_record WHERE run_id = 'r3'`); err != nil {
			t.Fatalf("drop r3 checkpoint: %v", err)
		}
		removed, err = f.runs.EvictRuns(ctx, []string{"r3"}, func(ctx context.Context, r stores.Run) (bool, error) {
			cp, _, err := f.checkpoints.PendingInput(ctx, r.RunID)
			if errors.Is(err, stores.ErrCheckpointNotFound) {
				return true, nil
			}
			if err != nil {
				return false, err
			}
			if !cp.ExpiresAt.IsZero() && cp.ExpiresAt.After(time.Now().UTC()) {
				return false, nil
			}
			return true, nil
		})
		if err != nil {
			t.Fatalf("evict suspended run: %v", err)
		}
		if !slices.Equal(removed, []string{"r3"}) {
			t.Fatalf("removed %v, want [r3]", removed)
		}
		if n := count(t, f.db, `SELECT count(*) FROM `+schema+`.checkpoint_record WHERE run_id = 'r3'`); n != 0 {
			t.Fatalf("checkpoint rows = %d, want 0 after eviction", n)
		}

		// One pool connection serves the whole pass: the selection, the
		// transaction, the predicate's transaction-aware reads and the
		// deletes never need a second connection.
		cfg, err := pgxpool.ParseConfig(dsn(t))
		if err != nil {
			t.Fatalf("parse dsn: %v", err)
		}
		cfg.MaxConns = 1
		one := newDB(t, schema+"one", postgres.WithPool(cfg))
		owner := types.Principal{Tenant: "t1", Subject: "u1",
			Scopes: []string{"session:read", "session:write"}}
		oneRuns := postgres.NewRuns(one, postgres.WithRunInfo(types.RunInfoFrom))
		oneSessions := postgres.NewSessionLog(one,
			postgres.WithSessionPrincipals(fixedPrincipal(owner)),
			postgres.WithSessionDependents(oneRuns))
		oneEvents := postgres.NewEventLog(one)
		octx := retentionCtx("t1", "u1")
		if _, err := oneSessions.Append(octx, "s-one", 0,
			types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
			t.Fatalf("append session s-one: %v", err)
		}
		l4, err := oneRuns.Start(octx, stores.Run{RunID: "r4", SessionID: "s-one", State: stores.Running}, stores.LeaseTTL)
		if err != nil {
			t.Fatalf("start r4: %v", err)
		}
		if err := oneRuns.Finish(octx, l4, stores.Finished, nil, ""); err != nil {
			t.Fatalf("finish r4: %v", err)
		}
		if err := oneEvents.Append(octx, "r4", stores.Event{Payload: types.TextDelta{Delta: "hi"}}); err != nil {
			t.Fatalf("append event: %v", err)
		}
		removedOne, err := oneRuns.EvictRuns(octx, []string{"r4"}, func(ctx context.Context, r stores.Run) (bool, error) {
			meta, err := oneSessions.RetentionSession(ctx, r.SessionID)
			if err != nil {
				return false, err
			}
			return meta.Hold == "" && !meta.Pinned && !meta.Archived, nil
		})
		if err != nil {
			t.Fatalf("evict on one connection: %v", err)
		}
		if !slices.Equal(removedOne, []string{"r4"}) {
			t.Fatalf("removed %v, want [r4] on one connection", removedOne)
		}
		if n := count(t, one, `SELECT count(*) FROM `+schema+"one"+`.event_record WHERE run_id = 'r4'`); n != 0 {
			t.Fatalf("event rows = %d, want the one-transaction eviction to drop them", n)
		}
	})

	t.Run("stores.purge-cascades-events", func(t *testing.T) {
		const schema = "ret_purge"
		f := newRetentionFixture(t, schema)
		pctx := retentionCtx("t1", "u1")
		f.appendSession(t, pctx, "s1")
		f.finishRun(t, pctx, "r1", "s1", "op-1", stores.Finished)
		f.finishRun(t, pctx, "r2", "s1", "", stores.Failed)
		for _, runID := range []string{"r1", "r2"} {
			if err := f.events.Append(pctx, runID, stores.Event{Payload: types.TextDelta{Delta: runID}}); err != nil {
				t.Fatalf("append event %s: %v", runID, err)
			}
		}

		removed, err := f.runs.EvictRuns(ctx, []string{"r2"}, func(context.Context, stores.Run) (bool, error) {
			return true, nil
		})
		if err != nil {
			t.Fatalf("evict r2: %v", err)
		}
		if !slices.Equal(removed, []string{"r2"}) {
			t.Fatalf("removed %v, want [r2]", removed)
		}
		if n := count(t, f.db, `SELECT count(*) FROM `+schema+`.run_record WHERE run_id = 'r2'`); n != 0 {
			t.Fatalf("evicted run rows = %d, want 0", n)
		}
		if n := count(t, f.db, `SELECT count(*) FROM `+schema+`.event_record WHERE run_id = 'r2'`); n != 0 {
			t.Fatalf("evicted run events = %d, want the transaction to drop them", n)
		}
		// The run and its events are gone with the one transaction; the
		// recovery record stays until the caller confirms the event cleanup,
		// so the id is reported again meanwhile.
		readded, err := f.runs.EvictRuns(ctx, []string{"r2"}, func(context.Context, stores.Run) (bool, error) {
			return true, nil
		})
		if err != nil {
			t.Fatalf("re-check evicted id: %v", err)
		}
		if !slices.Equal(readded, []string{"r2"}) {
			t.Fatalf("re-reported %v, want [r2] while cleanup is unconfirmed", readded)
		}
		if err := f.runs.CompleteRunEviction(ctx, []string{"r2"}); err != nil {
			t.Fatalf("complete eviction: %v", err)
		}
		readded, err = f.runs.EvictRuns(ctx, []string{"r2"}, func(context.Context, stores.Run) (bool, error) {
			return true, nil
		})
		if err != nil {
			t.Fatalf("re-check completed eviction: %v", err)
		}
		if len(readded) != 0 {
			t.Fatalf("re-reported %v, want none once cleanup is confirmed", readded)
		}

		purged, err := f.sessions.PurgeSession(ctx, "t1", "s1")
		if err != nil {
			t.Fatalf("purge session: %v", err)
		}
		if purged != 1 {
			t.Fatalf("purge reported %d, want 1", purged)
		}
		for _, table := range []string{"run_record", "run_notice", "event_record", "event_seq"} {
			if n := count(t, f.db, `SELECT count(*) FROM `+schema+`.`+table); n != 0 {
				t.Fatalf("%s rows = %d, want 0 after the cascade", table, n)
			}
		}
		if _, err := f.runs.ByID(ctx, "r1"); !errors.Is(err, stores.ErrRunNotFound) {
			t.Fatalf("run row survived the cascade: %v", err)
		}
		if _, err := f.runs.ByOperation(ctx, "t1", "op-1"); !errors.Is(err, stores.ErrRunNotFound) {
			t.Fatalf("operation alias survived the cascade: %v", err)
		}
		again, err := f.sessions.PurgeSession(ctx, "t1", "s1")
		if err != nil {
			t.Fatalf("second purge: %v", err)
		}
		if again != 0 {
			t.Fatalf("second purge reported %d, want 0", again)
		}
	})

	t.Run("stores.notices-purged-with-session", func(t *testing.T) {
		const schema = "ret_notices"
		f := newRetentionFixture(t, schema)
		pctx := retentionCtx("t1", "u1")
		f.appendSession(t, pctx, "s-notice-a")
		f.appendSession(t, pctx, "s-notice-b")
		writeNotices(t, ctx, f.runs, 2)
		if n := count(t, f.db, `SELECT count(*) FROM `+schema+`.run_notice WHERE session_id = 's-notice-a'`); n == 0 {
			t.Fatal("no notice seeded for s-notice-a")
		}
		if err := f.sessions.Delete(pctx, "s-notice-a"); err != nil {
			t.Fatalf("delete session: %v", err)
		}
		if n := count(t, f.db, `SELECT count(*) FROM `+schema+`.run_notice WHERE session_id = 's-notice-a'`); n != 0 {
			t.Fatalf("notices of the deleted session = %d, want 0", n)
		}
		if n := count(t, f.db, `SELECT count(*) FROM `+schema+`.run_notice WHERE session_id = 's-notice-b'`); n != 1 {
			t.Fatalf("notices of the kept session = %d, want 1", n)
		}
		if n := count(t, f.db, `SELECT count(*) FROM `+schema+`.run_record WHERE session_id = 's-notice-a'`); n != 0 {
			t.Fatalf("run rows of the deleted session = %d, want 0", n)
		}
	})

	t.Run("stores.eviction-requires-event-cleanup", func(t *testing.T) {
		const schema = "ret_noerase"
		f := newRetentionFixture(t, schema)
		pctx := retentionCtx("t1", "u1")
		f.appendSession(t, pctx, "s1")
		f.finishRun(t, pctx, "r1", "s1", "", stores.Finished)
		if err := f.events.Append(pctx, "r1", stores.Event{Payload: types.TextDelta{Delta: "hi"}}); err != nil {
			t.Fatalf("append event: %v", err)
		}
		clock := time.Now().UTC().Add(48 * time.Hour)
		stack := f.stack(t, func() time.Time { return clock }, sealedEventLog{EventLog: f.events})

		report, err := stack.Maintain(ctx)
		if err != nil {
			t.Fatalf("maintain: %v", err)
		}
		if report.Purged["runs"] != 0 || report.Purged["sessions"] != 0 {
			t.Fatalf("purged = %v, want nothing evicted without an event erasure surface", report.Purged)
		}
		if n := count(t, f.db, `SELECT count(*) FROM `+schema+`.run_record WHERE session_id = 's1'`); n != 1 {
			t.Fatalf("run rows = %d, want the run kept", n)
		}
		if n := count(t, f.db, `SELECT count(*) FROM `+schema+`.event_record WHERE run_id = 'r1'`); n != 1 {
			t.Fatalf("event rows = %d, want the kept run's events intact", n)
		}
		if _, err := f.sessions.RetentionSession(ctx, "s1"); err != nil {
			t.Fatalf("session gone though its runs could not be evicted: %v", err)
		}
	})
}
