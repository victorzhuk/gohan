//go:build full

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/postgres"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// pgFeedback counts store writes; no PostgreSQL feedback store exists, so
// admission is the behavior under test, not persistence.
type pgFeedback struct{ puts int }

func (s *pgFeedback) PutFeedback(_ context.Context, _ stores.Feedback) (int64, error) {
	s.puts++
	return 1, nil
}

func (s *pgFeedback) Feedback(context.Context, string) ([]stores.Feedback, error) {
	return nil, nil
}

var _ stores.FeedbackStore = (*pgFeedback)(nil)

// pgTelemetry counts metric emissions.
type pgTelemetry struct {
	counts  int
	records int
}

func (s *pgTelemetry) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (s *pgTelemetry) Count(context.Context, string, int64, ...types.Attr) { s.counts++ }

func (s *pgTelemetry) Record(context.Context, string, float64, ...types.Attr) { s.records++ }

var _ types.Telemetry = (*pgTelemetry)(nil)

// noHistorySession fails the test when the admission path reads history
// or session metadata instead of owner metadata alone.
type noHistorySession struct {
	*postgres.SessionLog
	t *testing.T
}

func (s *noHistorySession) Load(context.Context, string) (stores.History, error) {
	s.t.Errorf("admission read session history")
	return stores.History{}, nil
}

func (s *noHistorySession) Meta(context.Context, string) (stores.SessionMeta, error) {
	s.t.Errorf("admission read session metadata")
	return stores.SessionMeta{}, nil
}

var _ stores.SessionLog = (*noHistorySession)(nil)

// feedbackStack seeds s1 owned by t1/u1 and the run row r1 on a fresh
// schema, then builds a stack whose only writes flow through the counters.
func feedbackStack(t *testing.T) (*gohan.Stack, *pgFeedback, *stores.MemoryAuditLog, *stores.MemoryEventLog, *pgTelemetry) {
	t.Helper()
	db := newDB(t, bindSchema("feedback"))
	sessions := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(types.PrincipalFrom))
	if _, err := sessions.Append(principalCtx(bindPrincipal), "s1", 0, types.Message{Role: types.RoleUser}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	runs := postgres.NewRuns(db, postgres.WithRunInfo(func(context.Context) (types.RunInfo, bool) {
		return types.RunInfo{Principal: bindPrincipal}, true
	}))
	if _, err := runs.Start(context.Background(), stores.Run{SessionID: "s1", RunID: "r1", Flow: "support"}, stores.LeaseTTL); err != nil {
		t.Fatalf("seed run: %v", err)
	}

	sess := &noHistorySession{SessionLog: sessions, t: t}
	fb := &pgFeedback{}
	audit := stores.NewMemoryAuditLog()
	events := stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))
	sink := &pgTelemetry{}
	s, err := gohan.Build(gohan.WithStores(stores.Stores{
		SessionLog: sess, Runs: runs, Feedback: fb, Audit: audit, EventLog: events,
	}), gohan.WithTelemetry(sink))
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return s, fb, audit, events, sink
}

func callerCtx(p types.Principal) context.Context {
	return types.WithRunInfo(types.WithPrincipal(context.Background(), p), types.RunInfo{Flow: "support", SessionID: "s1", RunID: "r1"})
}

func feedbackCtx(p types.Principal, audit stores.AuditLog) context.Context {
	return gohan.WithDecisionAudit(callerCtx(p), audit)
}

func feedbackSignal() stores.Feedback {
	return stores.Feedback{
		Target: types.FeedbackTarget{SessionID: "s1", RunID: "r1", MessageID: "m3"},
		Name:   "thumbs",
		Value:  false,
		Source: types.Explicit,
	}
}

func auditRecords(t *testing.T, a stores.AuditLog, sessionID string) []stores.AuditRecord {
	t.Helper()
	var out []stores.AuditRecord
	for rec, err := range a.Read(context.Background(), sessionID) {
		if err != nil {
			t.Fatalf("audit read: %v", err)
		}
		out = append(out, rec)
	}
	return out
}

func eventRecords(t *testing.T, log stores.EventLog, runID string) []stores.Event {
	t.Helper()
	var out []stores.Event
	for ev, err := range log.Read(context.Background(), runID, 0) {
		if err != nil {
			t.Fatalf("event read: %v", err)
		}
		out = append(out, ev)
	}
	return out
}

func assertNoSideEffects(t *testing.T, fb *pgFeedback, audit *stores.MemoryAuditLog, events *stores.MemoryEventLog, sink *pgTelemetry) {
	t.Helper()
	if fb.puts != 0 {
		t.Errorf("feedback store wrote %d rows", fb.puts)
	}
	if recs := auditRecords(t, audit, "s1"); len(recs) != 0 {
		t.Errorf("audit recorded %d rows", len(recs))
	}
	if evs := eventRecords(t, events, "r1"); len(evs) != 0 {
		t.Errorf("event log recorded %d events", len(evs))
	}
	if sink.counts != 0 || sink.records != 0 {
		t.Errorf("telemetry emitted %d counts, %d records", sink.counts, sink.records)
	}
}

func TestStackFeedbackAdmission(t *testing.T) {
	t.Run("owner", func(t *testing.T) {
		s, fb, audit, events, sink := feedbackStack(t)
		if err := s.Feedback(feedbackCtx(bindPrincipal, audit), "s1", feedbackSignal()); err != nil {
			t.Fatalf("feedback: %v", err)
		}
		if fb.puts != 1 {
			t.Fatalf("feedback puts = %d, want 1", fb.puts)
		}
		recs := auditRecords(t, audit, "s1")
		if len(recs) != 1 {
			t.Fatalf("audit records = %d, want 1", len(recs))
		}
		if rec := recs[0]; rec.Kind != "feedback" || rec.SessionID != "s1" || rec.RunID != "r1" || rec.Tenant != "t1" || rec.Decision != "thumbs" {
			t.Errorf("audit record = %+v", rec)
		}
		evs := eventRecords(t, events, "r1")
		if len(evs) != 1 {
			t.Fatalf("events = %d, want 1", len(evs))
		}
		if _, ok := evs[0].Payload.(types.FeedbackRecorded); !ok {
			t.Errorf("event payload is %T, want FeedbackRecorded", evs[0].Payload)
		}
		if sink.counts+sink.records != 1 {
			t.Errorf("telemetry observations = %d/%d, want one", sink.counts, sink.records)
		}
	})

	t.Run("scoped writer", func(t *testing.T) {
		s, fb, audit, events, sink := feedbackStack(t)
		scoped := types.Principal{Tenant: "t1", Subject: "u2", Scopes: []string{types.ScopeSessionWrite}}
		if err := s.Feedback(feedbackCtx(scoped, audit), "s1", feedbackSignal()); err != nil {
			t.Fatalf("feedback: %v", err)
		}
		if fb.puts != 1 {
			t.Fatalf("feedback puts = %d, want 1", fb.puts)
		}
		recs := auditRecords(t, audit, "s1")
		if len(recs) != 1 || recs[0].Tenant != "t1" {
			t.Fatalf("audit records = %+v, want one t1 row", recs)
		}
		if evs := eventRecords(t, events, "r1"); len(evs) != 1 {
			t.Fatalf("events = %d, want 1", len(evs))
		}
		if sink.counts+sink.records != 1 {
			t.Errorf("telemetry observations = %d/%d, want one", sink.counts, sink.records)
		}
	})

	t.Run("missing principal", func(t *testing.T) {
		s, fb, audit, events, sink := feedbackStack(t)
		err := s.Feedback(context.Background(), "s1", feedbackSignal())
		if !errors.Is(err, types.ErrNoPrincipal) {
			t.Fatalf("feedback err = %v, want %v", err, types.ErrNoPrincipal)
		}
		assertNoSideEffects(t, fb, audit, events, sink)
	})

	t.Run("cross tenant", func(t *testing.T) {
		s, fb, audit, events, sink := feedbackStack(t)
		err := s.Feedback(feedbackCtx(types.Principal{Tenant: "t2", Subject: "u1"}, audit), "s1", feedbackSignal())
		if !errors.Is(err, types.ErrSessionForbidden) {
			t.Fatalf("feedback err = %v, want %v", err, types.ErrSessionForbidden)
		}
		assertNoSideEffects(t, fb, audit, events, sink)
	})

	t.Run("same tenant unscoped", func(t *testing.T) {
		s, fb, audit, events, sink := feedbackStack(t)
		err := s.Feedback(feedbackCtx(types.Principal{Tenant: "t1", Subject: "u2"}, audit), "s1", feedbackSignal())
		if !errors.Is(err, types.ErrSessionForbidden) {
			t.Fatalf("feedback err = %v, want %v", err, types.ErrSessionForbidden)
		}
		assertNoSideEffects(t, fb, audit, events, sink)
	})

	t.Run("owner lookup failure", func(t *testing.T) {
		s, fb, audit, events, sink := feedbackStack(t)
		sig := feedbackSignal()
		sig.Target.SessionID = "missing"
		err := s.Feedback(feedbackCtx(bindPrincipal, audit), "missing", sig)
		if !errors.Is(err, stores.ErrSessionNotFound) {
			t.Fatalf("feedback err = %v, want %v", err, stores.ErrSessionNotFound)
		}
		assertNoSideEffects(t, fb, audit, events, sink)
	})
}
