//go:build full

package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/postgres"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestErase(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, "erase_subject")
	owner := types.Principal{Tenant: "t1", Subject: "u1",
		Scopes: []string{"session:read", "session:write", "session:hold"}}
	other := types.Principal{Tenant: "t1", Subject: "u2",
		Scopes: []string{"session:read", "session:write"}}
	who := owner
	log := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
		return who, true
	}))
	append := func(t *testing.T, session string) {
		t.Helper()
		if _, err := log.Append(ctx, session, 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
			t.Fatalf("append %s: %v", session, err)
		}
	}
	append(t, "s1")
	append(t, "s2")
	who = other
	append(t, "s3")
	who = owner

	hold := "case-42"
	if err := log.UpdateSession(ctx, "s2", stores.SessionPatch{Hold: &hold}); err != nil {
		t.Fatalf("set hold: %v", err)
	}

	runs := postgres.NewRuns(db)
	if _, err := runs.Start(ctx, stores.Run{RunID: "r1", SessionID: "s1", State: stores.Running}, time.Minute); err != nil {
		t.Fatalf("start run: %v", err)
	}
	events := postgres.NewEventLog(db)
	if err := events.Append(ctx, "r1", stores.Event{Payload: types.TextDelta{Delta: "hi"}}); err != nil {
		t.Fatalf("append event: %v", err)
	}

	checkpoints := postgres.NewCheckpoints(db)
	if _, err := checkpoints.Put(ctx, stores.Checkpoint{SessionID: "s1", RunID: "r1", Flow: "f"}); err != nil {
		t.Fatalf("put checkpoint: %v", err)
	}

	journal := postgres.NewJournal(db)
	if _, _, err := journal.Reserve(ctx, types.CallKey{SessionID: "s1", CallID: "c1"}, "book", "fp1", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("reserve: %v", err)
	}

	outputs := postgres.NewOutputs(db)
	ref1, err := outputs.Put(ctx, types.RunInfo{Principal: owner}, []types.Block{types.Text{Text: "one"}})
	if err != nil {
		t.Fatalf("put output: %v", err)
	}
	if _, err := outputs.Put(ctx, types.RunInfo{Principal: other}, []types.Block{types.Text{Text: "two"}}); err != nil {
		t.Fatalf("put other output: %v", err)
	}

	notes := postgres.NewNotes(db)
	if _, err := notes.Write(ctx, stores.NotesKey{Scope: stores.ScopeSubject, Tenant: "t1", Subject: "u1"}, 0, "remember"); err != nil {
		t.Fatalf("write subject notes: %v", err)
	}
	if _, err := notes.Write(ctx, stores.NotesKey{Scope: stores.ScopeSession, Tenant: "t1", Subject: "u1", Session: "s1"}, 0, "session"); err != nil {
		t.Fatalf("write session notes: %v", err)
	}

	redaction := postgres.NewRedactionMaps(db, postgres.WithRedactionRegion("eu"))
	if err := redaction.Put(ctx, "t1", "s1", types.RedactionMap{Entries: map[string]types.Entity{"tok": {Kind: "email"}}}); err != nil {
		t.Fatalf("put map: %v", err)
	}

	audit := postgres.NewAuditLog(db)
	if err := audit.Append(ctx, stores.AuditRecord{Kind: stores.AuditRunStarted, SessionID: "s1", Tenant: "t1"}); err != nil {
		t.Fatalf("append audit: %v", err)
	}

	st := &postgres.Stores{
		Sessions: log, Runs: runs, Events: events, Checkpoints: checkpoints,
		Journal: journal, Outputs: outputs, Notes: notes, Redaction: redaction,
		Audit: audit,
	}
	report, err := st.EraseSubject(ctx, "t1", "u1")
	if err != nil {
		t.Fatalf("erase subject: %v", err)
	}
	if report.Sessions != 1 || len(report.Held) != 1 || report.Held[0] != "s2" {
		t.Fatalf("report sessions = %d held = %v, want 1 and [s2]", report.Sessions, report.Held)
	}
	if report.Outputs != 1 {
		t.Fatalf("report outputs = %d, want 1", report.Outputs)
	}
	if report.Entries == 0 {
		t.Fatal("report entries = 0, want the journal and map entries counted")
	}

	if _, err := log.Load(ctx, "s1"); !errors.Is(err, stores.ErrSessionNotFound) {
		t.Fatalf("load erased session: %v, want ErrSessionNotFound", err)
	}
	if _, err := log.Load(ctx, "s2"); err != nil {
		t.Fatalf("held session was erased: %v", err)
	}
	if _, err := log.Load(ctx, "s3"); err != nil {
		t.Fatalf("another subject's session was erased: %v", err)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_subject.run_record`); got != 0 {
		t.Fatalf("run rows = %d, want 0", got)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_subject.event_record`); got != 0 {
		t.Fatalf("event rows = %d, want 0", got)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_subject.checkpoint_record`); got != 0 {
		t.Fatalf("checkpoint rows = %d, want 0", got)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_subject.journal_record`); got != 0 {
		t.Fatalf("journal rows = %d, want 0", got)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_subject.notes_record`); got != 0 {
		t.Fatalf("notes rows = %d, want 0", got)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_subject.redaction_map`); got != 0 {
		t.Fatalf("redaction rows = %d, want 0", got)
	}
	if _, err := outputs.Get(ctx, ref1); !errors.Is(err, stores.ErrOutputNotFound) {
		t.Fatalf("Get after erase = %v, want ErrOutputNotFound", err)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_subject.audit_record`); got != 3 {
		t.Fatalf("audit rows = %d, want the original record and one erasure record per session", got)
	}
}

func TestEraseRefusesLiveLease(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, "erase_lease")
	p := types.Principal{Tenant: "t1", Subject: "u1", Scopes: []string{"session:read", "session:write"}}
	log := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
		return p, true
	}))
	if _, err := log.Append(ctx, "s1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
		t.Fatalf("append: %v", err)
	}
	runs := postgres.NewRuns(db)
	log = postgres.NewSessionLog(db, postgres.WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
		return p, true
	}), postgres.WithSessionLeases(runs))
	if _, err := runs.Start(ctx, stores.Run{RunID: "r1", SessionID: "s1", State: stores.Running}, time.Minute); err != nil {
		t.Fatalf("start run: %v", err)
	}
	st := &postgres.Stores{Sessions: log, Runs: runs}
	if _, err := st.EraseSubject(ctx, "t1", "u1"); !errors.Is(err, types.ErrRunActive) {
		t.Fatalf("erase with live lease = %v, want ErrRunActive", err)
	}
	if _, err := log.Load(ctx, "s1"); err != nil {
		t.Fatalf("refused erasure removed the session: %v", err)
	}
}

func TestDeleteCascade(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, "delete_cascade")
	p := types.Principal{Tenant: "t1", Subject: "u1",
		Scopes: []string{"session:read", "session:write", "session:hold"}}
	log := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
		return p, true
	}))
	if _, err := log.Append(ctx, "p", 0,
		types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "one"}}},
		types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "two"}}}); err != nil {
		t.Fatalf("append parent: %v", err)
	}
	if _, err := log.Append(ctx, "child", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "child"}}}); err != nil {
		t.Fatalf("append child: %v", err)
	}
	if _, err := db.Pool().Exec(ctx,
		`UPDATE delete_cascade.session_record SET forked_from = '{"SessionID":"p"}'::jsonb, kind = $1 WHERE session_id = 'child'`,
		int(stores.SessionChild)); err != nil {
		t.Fatalf("link child: %v", err)
	}
	if _, err := log.Append(ctx, "grandchild", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "grandchild"}}}); err != nil {
		t.Fatalf("append grandchild: %v", err)
	}
	if _, err := db.Pool().Exec(ctx,
		`UPDATE delete_cascade.session_record SET forked_from = '{"SessionID":"child"}'::jsonb, kind = $1 WHERE session_id = 'grandchild'`,
		int(stores.SessionShadow)); err != nil {
		t.Fatalf("link grandchild: %v", err)
	}

	checkpoints := postgres.NewCheckpoints(db)
	notes := postgres.NewNotes(db)
	runs := postgres.NewRuns(db)
	seedFinishedRun(t, ctx, runs, "p", "rp-run", false)
	dependentLog := postgres.NewSessionLog(db,
		postgres.WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
			return p, true
		}),
		postgres.WithSessionDependents(
			dependentFunc(func(ctx context.Context, sessionID string) error {
				return checkpoints.DeleteSessionDependents(ctx, sessionID)
			}),
			dependentFunc(func(ctx context.Context, sessionID string) error {
				return notes.DeleteSessionDependents(ctx, sessionID)
			}),
			runs,
		))
	if _, err := checkpoints.Put(ctx, stores.Checkpoint{SessionID: "p", RunID: "rp", Flow: "f"}); err != nil {
		t.Fatalf("put checkpoint: %v", err)
	}
	if _, err := notes.Write(ctx, stores.NotesKey{Scope: stores.ScopeSession, Tenant: "t1", Subject: "u1", Session: "p"}, 0, "n"); err != nil {
		t.Fatalf("write notes: %v", err)
	}

	if err := dependentLog.Delete(ctx, "p"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := dependentLog.Load(ctx, "p"); !errors.Is(err, stores.ErrSessionNotFound) {
		t.Fatalf("load deleted parent: %v, want ErrSessionNotFound", err)
	}
	if _, err := dependentLog.Load(ctx, "child"); !errors.Is(err, stores.ErrSessionNotFound) {
		t.Fatalf("child survived the cascade: %v", err)
	}
	if got := count(t, db, `SELECT count(*) FROM delete_cascade.checkpoint_record WHERE session_id = 'p'`); got != 0 {
		t.Fatalf("checkpoint rows = %d, want 0", got)
	}
	if got := count(t, db, `SELECT count(*) FROM delete_cascade.notes_record WHERE session = 'p'`); got != 0 {
		t.Fatalf("notes rows = %d, want 0", got)
	}
	if _, err := dependentLog.Load(ctx, "forked"); !errors.Is(err, stores.ErrSessionNotFound) {
		t.Fatalf("grandchild survived the cascade: %v", err)
	}
	if got := count(t, db, `SELECT count(*) FROM delete_cascade.run_record`); got != 0 {
		t.Fatalf("run rows = %d, want 0", got)
	}
	if got := count(t, db, `SELECT count(*) FROM delete_cascade.run_erased`); got != 0 {
		t.Fatalf("run_erased rows = %d, want a plain delete to record nothing", got)
	}
	if got := count(t, db, `SELECT count(*) FROM delete_cascade.session_erased`); got != 0 {
		t.Fatalf("session_erased rows = %d, want a plain delete to record nothing", got)
	}
}

func TestDeleteRefusesHoldAndLease(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, "delete_refusals")
	p := types.Principal{Tenant: "t1", Subject: "u1",
		Scopes: []string{"session:read", "session:write", "session:hold"}}
	log := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
		return p, true
	}))
	if _, err := log.Append(ctx, "p", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "one"}}}); err != nil {
		t.Fatalf("append: %v", err)
	}
	hold := "case-42"
	if err := log.UpdateSession(ctx, "p", stores.SessionPatch{Hold: &hold}); err != nil {
		t.Fatalf("set hold: %v", err)
	}
	if err := log.Delete(ctx, "p"); !errors.Is(err, types.ErrSessionHeld) {
		t.Fatalf("delete held = %v, want ErrSessionHeld", err)
	}
	none := ""
	if err := log.UpdateSession(ctx, "p", stores.SessionPatch{Hold: &none}); err != nil {
		t.Fatalf("clear hold: %v", err)
	}
	runs := postgres.NewRuns(db)
	log = postgres.NewSessionLog(db, postgres.WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
		return p, true
	}), postgres.WithSessionLeases(runs))
	if _, err := runs.Start(ctx, stores.Run{RunID: "r1", SessionID: "p", State: stores.Running}, time.Minute); err != nil {
		t.Fatalf("start run: %v", err)
	}
	if err := log.Delete(ctx, "p"); !errors.Is(err, types.ErrRunActive) {
		t.Fatalf("delete leased = %v, want ErrRunActive", err)
	}
	if _, err := log.Load(ctx, "p"); err != nil {
		t.Fatalf("refused delete removed the session: %v", err)
	}
}

type dependentFunc func(ctx context.Context, sessionID string) error

func (f dependentFunc) DeleteSessionDependents(ctx context.Context, sessionID string) error {
	return f(ctx, sessionID)
}

func (dependentFunc) CopySessionDependents(context.Context, string, string) error { return nil }

func TestEraseResumesAfterFailure(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, "erase_resume")
	p := types.Principal{Tenant: "t1", Subject: "u1", Scopes: []string{"session:read", "session:write"}}
	log := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(func(context.Context) (types.Principal, bool) {
		return p, true
	}))
	if _, err := log.Append(ctx, "s1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{
		types.Image{Blob: types.Blob{Ref: "b1"}},
	}}); err != nil {
		t.Fatalf("append: %v", err)
	}
	cps := postgres.NewCheckpoints(db)
	if _, err := cps.Put(ctx, stores.Checkpoint{SessionID: "s1", RunID: "r1", Flow: "f"}); err != nil {
		t.Fatalf("put checkpoint: %v", err)
	}
	red := postgres.NewRedactionMaps(db)

	first, err := log.EraseSessions(ctx, "t1", "u1")
	if err != nil {
		t.Fatalf("erase: %v", err)
	}
	if !slices.Equal(first.Deleted, []string{"s1"}) || !slices.Equal(first.BlobRefs, []string{"b1"}) {
		t.Fatalf("first = %+v, want [s1] with [b1]", first)
	}
	second, err := log.EraseSessions(ctx, "t1", "u1")
	if err != nil {
		t.Fatalf("second erase: %v", err)
	}
	if !slices.Equal(second.Deleted, first.Deleted) || !slices.Equal(second.BlobRefs, first.BlobRefs) {
		t.Fatalf("second = %+v, want the pending record replayed (%+v)", second, first)
	}

	st := &postgres.Stores{Sessions: log, Checkpoints: cps, Redaction: red}
	if _, err := st.EraseSubject(ctx, "t1", "u1"); err != nil {
		t.Fatalf("subject erasure: %v", err)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_resume.checkpoint_record`); got != 0 {
		t.Fatalf("checkpoint rows = %d, want 0", got)
	}
	third, err := log.EraseSessions(ctx, "t1", "u1")
	if err != nil {
		t.Fatalf("third erase: %v", err)
	}
	if len(third.Deleted) != 0 {
		t.Fatalf("record not cleared: %v", third.Deleted)
	}
}

type flakyEventEraser struct {
	stores.EventLog
	erase    stores.EventEraser
	failures int
}

func (f *flakyEventEraser) EraseRuns(ctx context.Context, runIDs []string) (int, error) {
	if f.failures > 0 {
		f.failures--
		return 0, errors.New("flaky event erasure")
	}
	return f.erase.EraseRuns(ctx, runIDs)
}

func seedFinishedRun(t *testing.T, ctx context.Context, runs *postgres.Runs, sessionID, runID string, signal bool) {
	t.Helper()
	l, err := runs.Start(ctx, stores.Run{RunID: runID, SessionID: sessionID, State: stores.Running}, time.Minute)
	if err != nil {
		t.Fatalf("start run %s: %v", runID, err)
	}
	if signal {
		if err := runs.Signal(ctx, runID, stores.Signal{Kind: stores.SignalCancel}); err != nil {
			t.Fatalf("signal run %s: %v", runID, err)
		}
	}
	if err := runs.Finish(ctx, l, stores.Finished, nil, ""); err != nil {
		t.Fatalf("finish run %s: %v", runID, err)
	}
}

func TestErasePairings(t *testing.T) {
	t.Run("stores.erasure-cascade-records-runs", func(t *testing.T) {
		type pairing struct {
			name        string
			schema      string
			memSessions bool
			dependent   bool
			memEvents   bool
		}
		pairings := []pairing{
			{name: "postgres-runs-dependent-postgres-events", schema: "erase_pairing_pg_runs_dep_pg_events", dependent: true},
			{name: "postgres-runs-postgres-events", schema: "erase_pairing_pg_runs_pg_events"},
			{name: "postgres-runs-dependent-memory-events", schema: "erase_pairing_pg_runs_dep_mem_events", dependent: true, memEvents: true},
			{name: "postgres-runs-memory-events", schema: "erase_pairing_pg_runs_mem_events", memEvents: true},
			{name: "memory-sessions-postgres-runs-dependent-postgres-events", schema: "erase_pairing_mem_s_pg_runs_dep_pg_events", memSessions: true, dependent: true},
			{name: "memory-sessions-postgres-runs-postgres-events", schema: "erase_pairing_mem_s_pg_runs_pg_events", memSessions: true},
			{name: "memory-sessions-postgres-runs-dependent-memory-events", schema: "erase_pairing_mem_s_pg_runs_dep_mem_events", memSessions: true, dependent: true, memEvents: true},
			{name: "memory-sessions-postgres-runs-memory-events", schema: "erase_pairing_mem_s_pg_runs_mem_events", memSessions: true, memEvents: true},
		}
		for _, tc := range pairings {
			t.Run(tc.name, func(t *testing.T) {
				ctx := context.Background()
				p := types.Principal{Tenant: "t1", Subject: "u1",
					Scopes: []string{"session:read", "session:write"}}
				pctx := types.WithPrincipal(ctx, p)
				db := newDB(t, tc.schema)
				runs := postgres.NewRuns(db)
				var eventLog stores.EventLog = postgres.NewEventLog(db)
				if tc.memEvents {
					eventLog = stores.NewMemoryEventLog()
				}
				var sessions stores.SessionLog
				switch {
				case tc.memSessions && tc.dependent:
					sessions = stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom), stores.WithSessionDependents(runs))
				case tc.memSessions:
					sessions = stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
				case tc.dependent:
					sessions = postgres.NewSessionLog(db, postgres.WithSessionPrincipals(types.PrincipalFrom), postgres.WithSessionDependents(runs))
				default:
					sessions = postgres.NewSessionLog(db, postgres.WithSessionPrincipals(types.PrincipalFrom))
				}
				flaky := &flakyEventEraser{EventLog: eventLog, erase: eventLog.(stores.EventEraser), failures: 1}
				stack, err := gohan.Build(gohan.WithStores(stores.Stores{
					SessionLog: sessions, Runs: runs, EventLog: flaky,
				}))
				if err != nil {
					t.Fatalf("build: %v", err)
				}
				if _, err := sessions.Append(pctx, "s1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
					t.Fatalf("append: %v", err)
				}
				seedFinishedRun(t, pctx, runs, "s1", "r1", true)
				seedFinishedRun(t, pctx, runs, "s1", "r2", false)
				if err := eventLog.Append(ctx, "r1", stores.Event{Payload: types.TextDelta{Delta: "hi"}}); err != nil {
					t.Fatalf("append event: %v", err)
				}
				if err := eventLog.Append(ctx, "r2", stores.Event{Payload: types.TextDelta{Delta: "hi"}}); err != nil {
					t.Fatalf("append event: %v", err)
				}

				if _, err := stack.EraseSubject(pctx, "t1", "u1"); err == nil || !strings.Contains(err.Error(), "erase events:") {
					t.Fatalf("interrupted erasure = %v, want the event erasure failure", err)
				}
				if _, err := stack.EraseSubject(pctx, "t1", "u1"); err != nil {
					t.Fatalf("retried erasure: %v", err)
				}
				for _, runID := range []string{"r1", "r2"} {
					for ev, err := range eventLog.Read(ctx, runID, 0) {
						if err != nil {
							t.Fatalf("read events of %s: %v", runID, err)
						}
						t.Fatalf("run %s kept an event: %+v", runID, ev)
					}
				}
				if got := count(t, db, `SELECT count(*) FROM `+tc.schema+`.run_erased`); got != 0 {
					t.Fatalf("run_erased rows = %d, want 0", got)
				}
				if !tc.memSessions {
					if got := count(t, db, `SELECT count(*) FROM `+tc.schema+`.session_erased`); got != 0 {
						t.Fatalf("session_erased rows = %d, want 0", got)
					}
				}
			})
		}
	})
}

func TestEraseWithRunsDependent(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, "erase_runs_dependent")
	p := types.Principal{Tenant: "t1", Subject: "u1",
		Scopes: []string{"session:read", "session:write"}}
	who := p
	runs := postgres.NewRuns(db)
	log := postgres.NewSessionLog(db,
		postgres.WithSessionPrincipals(func(context.Context) (types.Principal, bool) {
			return who, true
		}),
		postgres.WithSessionDependents(runs),
		postgres.WithSessionLeases(runs),
	)
	if _, err := log.Append(ctx, "s1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
		t.Fatalf("append: %v", err)
	}
	seedFinishedRun(t, ctx, runs, "s1", "r1", true)
	events := postgres.NewEventLog(db)
	if err := events.Append(ctx, "r1", stores.Event{Payload: types.TextDelta{Delta: "hi"}}); err != nil {
		t.Fatalf("append event: %v", err)
	}

	st := &postgres.Stores{Sessions: log, Runs: runs, Events: events}
	if _, err := st.EraseSubject(ctx, "t1", "u1"); err != nil {
		t.Fatalf("erase subject: %v", err)
	}
	if _, err := log.Load(ctx, "s1"); !errors.Is(err, stores.ErrSessionNotFound) {
		t.Fatalf("load erased session: %v, want ErrSessionNotFound", err)
	}
	for _, table := range []string{"run_record", "run_signal", "event_record", "run_erased", "session_erased"} {
		if got := count(t, db, `SELECT count(*) FROM erase_runs_dependent.`+table); got != 0 {
			t.Fatalf("%s rows = %d, want 0", table, got)
		}
	}
}

func TestEraseReplaysCascadeRecord(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, "erase_cascade_replay")
	p := types.Principal{Tenant: "t1", Subject: "u1",
		Scopes: []string{"session:read", "session:write"}}
	runs := postgres.NewRuns(db)
	log := postgres.NewSessionLog(db,
		postgres.WithSessionPrincipals(func(context.Context) (types.Principal, bool) {
			return p, true
		}),
		postgres.WithSessionDependents(runs),
	)
	if _, err := log.Append(ctx, "s1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
		t.Fatalf("append: %v", err)
	}
	seedFinishedRun(t, ctx, runs, "s1", "r1", false)
	events := postgres.NewEventLog(db)
	if err := events.Append(ctx, "r1", stores.Event{Payload: types.TextDelta{Delta: "hi"}}); err != nil {
		t.Fatalf("append event: %v", err)
	}

	if _, err := log.EraseSessions(ctx, "t1", "u1"); err != nil {
		t.Fatalf("log erasure: %v", err)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_cascade_replay.run_record`); got != 0 {
		t.Fatalf("run rows = %d, want the cascade to remove them", got)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_cascade_replay.run_erased`); got != 1 {
		t.Fatalf("run_erased rows = %d, want the cascade to record the removal", got)
	}

	st := &postgres.Stores{Sessions: log, Runs: runs, Events: events}
	if _, err := st.EraseSubject(ctx, "t1", "u1"); err != nil {
		t.Fatalf("subject erasure: %v", err)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_cascade_replay.event_record`); got != 0 {
		t.Fatalf("event rows = %d, want 0", got)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_cascade_replay.run_erased`); got != 0 {
		t.Fatalf("run_erased rows = %d, want the completed ids cleared", got)
	}
}

func TestCompleteRunErasureKeepsLaterIds(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, "erase_run_completion")
	p := types.Principal{Tenant: "t1", Subject: "u1",
		Scopes: []string{"session:read", "session:write"}}
	runs := postgres.NewRuns(db)
	log := postgres.NewSessionLog(db,
		postgres.WithSessionPrincipals(func(context.Context) (types.Principal, bool) {
			return p, true
		}),
		postgres.WithSessionDependents(runs),
	)
	msg := types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}
	if _, err := log.Append(ctx, "s1", 0, msg); err != nil {
		t.Fatalf("append: %v", err)
	}
	seedFinishedRun(t, ctx, runs, "s1", "r1", false)
	if _, err := log.EraseSessions(ctx, "t1", "u1"); err != nil {
		t.Fatalf("first erasure: %v", err)
	}
	if _, err := log.Append(ctx, "s1", 0, msg); err != nil {
		t.Fatalf("re-create session: %v", err)
	}
	seedFinishedRun(t, ctx, runs, "s1", "r2", false)
	if _, err := log.EraseSessions(ctx, "t1", "u1"); err != nil {
		t.Fatalf("second erasure: %v", err)
	}

	ids, err := runs.EraseSessions(ctx, []string{"s1"})
	if err != nil {
		t.Fatalf("erase runs: %v", err)
	}
	if !slices.Equal(ids, []string{"r1", "r2"}) {
		t.Fatalf("reported ids = %v, want [r1 r2]", ids)
	}
	if err := runs.CompleteRunErasure(ctx, []string{"r1"}); err != nil {
		t.Fatalf("complete run erasure: %v", err)
	}
	ids, err = runs.EraseSessions(ctx, []string{"s1"})
	if err != nil {
		t.Fatalf("second erase runs: %v", err)
	}
	if !slices.Equal(ids, []string{"r2"}) {
		t.Fatalf("reported ids = %v, want [r2]", ids)
	}
}

func TestEraseCascadeOnlyChildKeepsNoRecord(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, "erase_cascade_child")
	owner := types.Principal{Tenant: "t1", Subject: "u1",
		Scopes: []string{"session:read", "session:write"}}
	other := types.Principal{Tenant: "t1", Subject: "u2",
		Scopes: []string{"session:read", "session:write"}}
	who := owner
	runs := postgres.NewRuns(db)
	log := postgres.NewSessionLog(db,
		postgres.WithSessionPrincipals(func(context.Context) (types.Principal, bool) {
			return who, true
		}),
		postgres.WithSessionDependents(runs),
	)
	if _, err := log.Append(ctx, "s1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "root"}}}); err != nil {
		t.Fatalf("append root: %v", err)
	}
	who = other
	if _, err := log.Append(ctx, "c1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "child"}}}); err != nil {
		t.Fatalf("append child: %v", err)
	}
	who = owner
	if _, err := db.Pool().Exec(ctx,
		`UPDATE erase_cascade_child.session_record SET forked_from = '{"SessionID":"s1"}'::jsonb, kind = $1 WHERE session_id = 'c1'`,
		int(stores.SessionChild)); err != nil {
		t.Fatalf("link child: %v", err)
	}
	seedFinishedRun(t, ctx, runs, "c1", "rc", false)

	if _, err := log.EraseSessions(ctx, "t1", "u1"); err != nil {
		t.Fatalf("erasure: %v", err)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_cascade_child.run_record`); got != 0 {
		t.Fatalf("run rows = %d, want the cascade to remove them", got)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_cascade_child.run_erased`); got != 0 {
		t.Fatalf("run_erased rows = %d, want a cascade-only session to record nothing", got)
	}
}

func TestEraseRefusesHeldDescendant(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, "erase_held_child")
	p := types.Principal{Tenant: "t1", Subject: "u1",
		Scopes: []string{"session:read", "session:write", "session:hold"}}
	log := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(func(context.Context) (types.Principal, bool) {
		return p, true
	}))
	for _, id := range []string{"parent", "child"} {
		if _, err := log.Append(ctx, id, 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: id}}}); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}
	if _, err := db.Pool().Exec(ctx,
		`UPDATE erase_held_child.session_record SET forked_from = '{"SessionID":"parent"}'::jsonb, kind = $1 WHERE session_id = 'child'`,
		int(stores.SessionChild)); err != nil {
		t.Fatalf("link child: %v", err)
	}
	hold := "case-7"
	if err := log.UpdateSession(ctx, "child", stores.SessionPatch{Hold: &hold}); err != nil {
		t.Fatalf("set hold: %v", err)
	}

	if _, err := log.EraseSessions(ctx, "t1", "u1"); !errors.Is(err, types.ErrSessionHeld) {
		t.Fatalf("erase with held descendant = %v, want ErrSessionHeld", err)
	}
	for _, id := range []string{"parent", "child"} {
		if _, err := log.Load(ctx, id); err != nil {
			t.Fatalf("load %s after refused erase: %v", id, err)
		}
	}
	if got := count(t, db, `SELECT count(*) FROM erase_held_child.session_erased`); got != 0 {
		t.Fatalf("session_erased rows = %d, want 0", got)
	}
}

func TestEraseRefusesLeasedDescendant(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, "erase_leased_child")
	p := types.Principal{Tenant: "t1", Subject: "u1",
		Scopes: []string{"session:read", "session:write"}}
	runs := postgres.NewRuns(db)
	log := postgres.NewSessionLog(db,
		postgres.WithSessionPrincipals(func(context.Context) (types.Principal, bool) {
			return p, true
		}),
		postgres.WithSessionDependents(runs),
		postgres.WithSessionLeases(runs),
	)
	for _, id := range []string{"parent", "child"} {
		if _, err := log.Append(ctx, id, 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: id}}}); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}
	if _, err := db.Pool().Exec(ctx,
		`UPDATE erase_leased_child.session_record SET forked_from = '{"SessionID":"parent"}'::jsonb, kind = $1 WHERE session_id = 'child'`,
		int(stores.SessionChild)); err != nil {
		t.Fatalf("link child: %v", err)
	}
	if _, err := runs.Start(ctx, stores.Run{RunID: "r-child", SessionID: "child", State: stores.Running}, time.Minute); err != nil {
		t.Fatalf("start child run: %v", err)
	}

	if _, err := log.EraseSessions(ctx, "t1", "u1"); !errors.Is(err, types.ErrRunActive) {
		t.Fatalf("erase with leased descendant = %v, want ErrRunActive", err)
	}
	for _, id := range []string{"parent", "child"} {
		if _, err := log.Load(ctx, id); err != nil {
			t.Fatalf("load %s after refused erase: %v", id, err)
		}
	}
	if got := count(t, db, `SELECT count(*) FROM erase_leased_child.run_record WHERE run_id = 'r-child'`); got != 1 {
		t.Fatalf("child run rows = %d, want 1", got)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_leased_child.session_erased`); got != 0 {
		t.Fatalf("session_erased rows = %d, want 0", got)
	}
}

func TestEraseCrossOwnerChildNotRecorded(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, "erase_cross_owner_child")
	owner := types.Principal{Tenant: "t1", Subject: "u1",
		Scopes: []string{"session:read", "session:write"}}
	other := types.Principal{Tenant: "t1", Subject: "u2",
		Scopes: []string{"session:read", "session:write"}}
	who := owner
	log := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(func(context.Context) (types.Principal, bool) {
		return who, true
	}))
	if _, err := log.Append(ctx, "parent", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "root"}}}); err != nil {
		t.Fatalf("append parent: %v", err)
	}
	who = other
	if _, err := log.Append(ctx, "child", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "child"}}}); err != nil {
		t.Fatalf("append child: %v", err)
	}
	who = owner
	if _, err := db.Pool().Exec(ctx,
		`UPDATE erase_cross_owner_child.session_record SET forked_from = '{"SessionID":"parent"}'::jsonb, kind = $1 WHERE session_id = 'child'`,
		int(stores.SessionChild)); err != nil {
		t.Fatalf("link child: %v", err)
	}

	out, err := log.EraseSessions(ctx, "t1", "u1")
	if err != nil {
		t.Fatalf("erasure: %v", err)
	}
	if !slices.Equal(out.Deleted, []string{"parent"}) {
		t.Fatalf("deleted = %v, want [parent]", out.Deleted)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_cross_owner_child.session_record WHERE session_id = 'child'`); got != 0 {
		t.Fatalf("cross-owner child rows = %d, want the cascade to remove it", got)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_cross_owner_child.session_erased WHERE session_id = 'child'`); got != 0 {
		t.Fatalf("child record rows = %d, want a cross-owner cascade child absent from the record", got)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_cross_owner_child.session_erased WHERE session_id = 'parent'`); got != 1 {
		t.Fatalf("parent record rows = %d, want 1", got)
	}
}

func TestPurgeWritesNoRecord(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, "erase_purge_plain")
	p := types.Principal{Tenant: "t1", Subject: "u1",
		Scopes: []string{"session:read", "session:write"}}
	runs := postgres.NewRuns(db)
	log := postgres.NewSessionLog(db,
		postgres.WithSessionPrincipals(func(context.Context) (types.Principal, bool) {
			return p, true
		}),
		postgres.WithSessionDependents(runs),
	)
	if _, err := log.Append(ctx, "s1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
		t.Fatalf("append: %v", err)
	}
	seedFinishedRun(t, ctx, runs, "s1", "r1", false)

	n, err := log.Purge(ctx, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("purge: %v", err)
	}
	if n != 1 {
		t.Fatalf("purged = %d, want 1", n)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_purge_plain.run_record`); got != 0 {
		t.Fatalf("run rows = %d, want 0", got)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_purge_plain.run_erased`); got != 0 {
		t.Fatalf("run_erased rows = %d, want a purge to record nothing", got)
	}
	if got := count(t, db, `SELECT count(*) FROM erase_purge_plain.session_erased`); got != 0 {
		t.Fatalf("session_erased rows = %d, want a purge to record nothing", got)
	}
}
