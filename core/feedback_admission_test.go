package gohan

import (
	"context"
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// admissionStack builds a feedback stack from fresh stores, replacing any
// single store through override, with a counting telemetry sink.
func admissionStack(t *testing.T, override func(*stores.Stores), opts ...Option) (*Stack, *countingFeedback, *sessionGuard, *stores.MemoryRuns, *stores.MemoryAuditLog, *stores.MemoryEventLog, *feedbackSink) {
	t.Helper()
	fb, log, runs := feedbackStores(t)
	audit := stores.NewMemoryAuditLog()
	events := stores.NewMemoryEventLog()
	st := stores.Stores{Feedback: fb, SessionLog: log, Runs: runs, Audit: audit, EventLog: events}
	if override != nil {
		override(&st)
	}
	all := append([]Option{}, opts...)
	all = append(all, WithStores(st))
	s, err := testBuild(all...)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	sink := &feedbackSink{}
	s.telemetry = sink
	return s, fb, log, runs, audit, events, sink
}

// admissionCallerCtx binds a principal to the run info and decision audit
// context a feedback caller carries.
func admissionCallerCtx(p types.Principal, audit stores.AuditLog) context.Context {
	ctx := types.WithRunInfo(types.WithPrincipal(context.Background(), p), types.RunInfo{Flow: "support", SessionID: "s1", RunID: "r1"})
	return WithDecisionAudit(ctx, audit)
}

// noSideEffects asserts a refused feedback call left nothing behind.
func noSideEffects(t *testing.T, fb *countingFeedback, audit stores.AuditLog, events stores.EventLog, sink *feedbackSink, log *sessionGuard) {
	t.Helper()
	if fb.puts != 0 {
		t.Fatalf("feedback store wrote %d rows, want none", fb.puts)
	}
	if recs := auditRecords(t, audit, "s1"); len(recs) != 0 {
		t.Fatalf("audit records = %+v, want none", recs)
	}
	if evs := eventRecords(t, events, "r1"); len(evs) != 0 {
		t.Fatalf("events = %+v, want none", evs)
	}
	if len(sink.counts)+len(sink.records) != 0 {
		t.Fatalf("telemetry = %+v/%+v, want none", sink.counts, sink.records)
	}
	if log.loads != 0 {
		t.Fatalf("session log history reads = %d, want none", log.loads)
	}
}

// assertAuthorizedFeedback asserts the side effects one admitted feedback
// call must leave, owner or scoped writer alike: one store row, one audit
// record carrying the caller's tenant and the signal identity, one
// FeedbackRecorded event, one telemetry emission.
func assertAuthorizedFeedback(t *testing.T, fb *countingFeedback, audit stores.AuditLog, events stores.EventLog, sink *feedbackSink) {
	t.Helper()
	if fb.puts != 1 {
		t.Fatalf("feedback writes = %d, want one", fb.puts)
	}
	recs := auditRecords(t, audit, "s1")
	if len(recs) != 1 {
		t.Fatalf("audit records = %+v, want one", recs)
	}
	if rec := recs[0]; rec.Kind != auditFeedback || rec.SessionID != "s1" || rec.RunID != "r1" || rec.Tenant != "t-a" || rec.Decision != "thumbs" {
		t.Fatalf("audit record = %+v, want the feedback identity", rec)
	}
	var recorded int
	for _, ev := range eventRecords(t, events, "r1") {
		if _, ok := ev.Payload.(types.FeedbackRecorded); ok {
			recorded++
		}
	}
	if recorded != 1 {
		t.Fatalf("FeedbackRecorded events = %d, want one", recorded)
	}
	if n := len(sink.counts) + len(sink.records); n != 1 {
		t.Fatalf("telemetry observations = %d, want one", n)
	}
}

func TestFeedbackAdmission(t *testing.T) {
	t.Run("identity.feedback-requires-owner", func(t *testing.T) {
		t.Run("owner", func(t *testing.T) {
			s, fb, _, _, audit, events, sink := admissionStack(t, nil)
			if err := s.Feedback(feedbackCtx(audit), "s1", feedbackSignal()); err != nil {
				t.Fatalf("feedback: %v", err)
			}
			assertAuthorizedFeedback(t, fb, audit, events, sink)
		})

		t.Run("scoped writer", func(t *testing.T) {
			s, fb, _, _, audit, events, sink := admissionStack(t, nil)
			p := types.Principal{Tenant: "t-a", Subject: "u2", Scopes: []string{types.ScopeSessionWrite}}
			if err := s.Feedback(admissionCallerCtx(p, audit), "s1", feedbackSignal()); err != nil {
				t.Fatalf("scoped feedback: %v", err)
			}
			assertAuthorizedFeedback(t, fb, audit, events, sink)
		})

		t.Run("audit needs a configured sink", func(t *testing.T) {
			s, fb, _, _, audit, _, _ := admissionStack(t, nil)
			ctx := types.WithRunInfo(feedbackOwnerCtx(), types.RunInfo{Flow: "support", SessionID: "s1", RunID: "r1"})
			if err := s.Feedback(ctx, "s1", feedbackSignal()); err != nil {
				t.Fatalf("feedback without an audit sink: %v", err)
			}
			if fb.puts != 1 {
				t.Fatalf("feedback writes = %d, want one", fb.puts)
			}
			if recs := auditRecords(t, audit, "s1"); len(recs) != 0 {
				t.Fatalf("audit records = %+v, want none", recs)
			}
		})

		t.Run("absent principal", func(t *testing.T) {
			s, fb, log, _, audit, events, sink := admissionStack(t, nil)
			if err := s.Feedback(context.Background(), "s1", feedbackSignal()); !errors.Is(err, types.ErrNoPrincipal) {
				t.Fatalf("feedback without a principal err = %v, want ErrNoPrincipal", err)
			}
			noSideEffects(t, fb, audit, events, sink, log)
		})

		t.Run("anonymous grants nothing", func(t *testing.T) {
			s, fb, log, _, audit, events, sink := admissionStack(t, nil, AllowAnonymous())
			if err := s.Feedback(context.Background(), "s1", feedbackSignal()); !errors.Is(err, types.ErrNoPrincipal) {
				t.Fatalf("anonymous feedback err = %v, want ErrNoPrincipal", err)
			}
			noSideEffects(t, fb, audit, events, sink, log)
		})

		t.Run("cross-tenant", func(t *testing.T) {
			s, fb, log, _, audit, events, sink := admissionStack(t, nil)
			err := s.Feedback(admissionCallerCtx(types.Principal{Tenant: "t-b", Subject: "u2"}, audit), "s1", feedbackSignal())
			if !errors.Is(err, types.ErrSessionForbidden) {
				t.Fatalf("cross-tenant feedback err = %v, want ErrSessionForbidden", err)
			}
			noSideEffects(t, fb, audit, events, sink, log)
		})

		t.Run("same-tenant unscoped", func(t *testing.T) {
			s, fb, log, _, audit, events, sink := admissionStack(t, nil)
			err := s.Feedback(admissionCallerCtx(types.Principal{Tenant: "t-a", Subject: "u2"}, audit), "s1", feedbackSignal())
			if !errors.Is(err, types.ErrSessionForbidden) {
				t.Fatalf("same-tenant nonowner feedback err = %v, want ErrSessionForbidden", err)
			}
			noSideEffects(t, fb, audit, events, sink, log)
		})

		t.Run("owner lookup fails", func(t *testing.T) {
			s, fb, log, _, audit, events, sink := admissionStack(t, nil)
			sig := feedbackSignal()
			sig.Target.SessionID = "missing"
			err := s.Feedback(feedbackCtx(audit), "missing", sig)
			if !errors.Is(err, stores.ErrSessionNotFound) {
				t.Fatalf("feedback on an unknown session err = %v, want ErrSessionNotFound", err)
			}
			noSideEffects(t, fb, audit, events, sink, log)
		})

		t.Run("owner read not wired", func(t *testing.T) {
			s, fb, log, _, audit, events, sink := admissionStack(t, func(st *stores.Stores) {
				st.SessionLog = logNoOwner{st.SessionLog}
			})
			err := s.Feedback(feedbackCtx(audit), "s1", feedbackSignal())
			if !errors.Is(err, types.ErrSessionForbidden) {
				t.Fatalf("feedback without an owner read err = %v, want ErrSessionForbidden", err)
			}
			noSideEffects(t, fb, audit, events, sink, log)
		})

		t.Run("no session log", func(t *testing.T) {
			s, fb, _, _, audit, _, _ := admissionStack(t, func(st *stores.Stores) {
				st.SessionLog = nil
			})
			if err := s.Feedback(feedbackCtx(audit), "s1", feedbackSignal()); !errors.Is(err, types.ErrSessionForbidden) {
				t.Fatalf("feedback without a session log err = %v, want ErrSessionForbidden", err)
			}
			if fb.puts != 0 {
				t.Fatalf("feedback writes = %d, want none", fb.puts)
			}
		})
	})

	t.Run("flow.feedback-target-session-consistent", func(t *testing.T) {
		t.Run("empty target normalizes", func(t *testing.T) {
			s, fb, log, _, audit, _, _ := admissionStack(t, nil)
			sig := feedbackSignal()
			sig.Target.SessionID = ""
			if err := s.Feedback(feedbackCtx(audit), "s1", sig); err != nil {
				t.Fatalf("feedback with an empty target: %v", err)
			}
			if log.owner != "s1" {
				t.Fatalf("owner lookup resolved %q, want s1", log.owner)
			}
			rows := feedbackRows(t, fb)
			if len(rows) != 1 || rows[0].Target.SessionID != "s1" {
				t.Fatalf("rows = %+v, want one targeted at s1", rows)
			}
			recs := auditRecords(t, audit, "s1")
			if len(recs) != 1 || recs[0].SessionID != "s1" {
				t.Fatalf("audit records = %+v, want one for s1", recs)
			}
		})

		t.Run("contradictory ids", func(t *testing.T) {
			s, fb, log, _, audit, events, sink := admissionStack(t, nil)
			err := s.Feedback(feedbackCtx(audit), "s2", feedbackSignal())
			if !errors.Is(err, errFeedbackTargetMismatch) {
				t.Fatalf("contradictory feedback err = %v, want errFeedbackTargetMismatch", err)
			}
			noSideEffects(t, fb, audit, events, sink, log)
		})

		t.Run("empty argument under a target", func(t *testing.T) {
			s, fb, log, _, audit, events, sink := admissionStack(t, nil)
			err := s.Feedback(feedbackCtx(audit), "", feedbackSignal())
			if !errors.Is(err, errFeedbackTargetMismatch) {
				t.Fatalf("empty session argument err = %v, want errFeedbackTargetMismatch", err)
			}
			noSideEffects(t, fb, audit, events, sink, log)
		})

		t.Run("both empty", func(t *testing.T) {
			s, fb, log, _, audit, events, sink := admissionStack(t, nil)
			sig := feedbackSignal()
			sig.Target.SessionID = ""
			err := s.Feedback(feedbackCtx(audit), "", sig)
			if !errors.Is(err, types.ErrSessionForbidden) {
				t.Fatalf("empty feedback target err = %v, want ErrSessionForbidden", err)
			}
			noSideEffects(t, fb, audit, events, sink, log)
		})

		t.Run("run of another session", func(t *testing.T) {
			s, fb, log, runs, audit, events, sink := admissionStack(t, nil)
			if _, err := runs.Start(context.Background(), stores.Run{SessionID: "s2", RunID: "r2", Flow: "support"}, stores.LeaseTTL); err != nil {
				t.Fatalf("seed run r2: %v", err)
			}
			sig := feedbackSignal()
			sig.Target = types.FeedbackTarget{SessionID: "s1", RunID: "r2"}
			err := s.Feedback(feedbackCtx(audit), "s1", sig)
			if !errors.Is(err, types.ErrSessionForbidden) {
				t.Fatalf("cross-session run feedback err = %v, want ErrSessionForbidden", err)
			}
			noSideEffects(t, fb, audit, events, sink, log)
		})

		t.Run("run lookup fails", func(t *testing.T) {
			s, fb, log, _, audit, events, sink := admissionStack(t, nil)
			sig := feedbackSignal()
			sig.Target.RunID = "no-such-run"
			err := s.Feedback(feedbackCtx(audit), "s1", sig)
			if !errors.Is(err, stores.ErrRunNotFound) {
				t.Fatalf("feedback on an unknown run err = %v, want ErrRunNotFound", err)
			}
			noSideEffects(t, fb, audit, events, sink, log)
		})

		t.Run("run read not wired", func(t *testing.T) {
			s, fb, log, _, audit, events, sink := admissionStack(t, func(st *stores.Stores) {
				st.Runs = runsNoByID{st.Runs}
			})
			err := s.Feedback(feedbackCtx(audit), "s1", feedbackSignal())
			if !errors.Is(err, types.ErrSessionForbidden) {
				t.Fatalf("feedback without a run read err = %v, want ErrSessionForbidden", err)
			}
			noSideEffects(t, fb, audit, events, sink, log)
		})

		t.Run("no runs store", func(t *testing.T) {
			s, fb, _, _, audit, _, _ := admissionStack(t, func(st *stores.Stores) {
				st.Runs = nil
			})
			if err := s.Feedback(feedbackCtx(audit), "s1", feedbackSignal()); !errors.Is(err, types.ErrSessionForbidden) {
				t.Fatalf("feedback without a runs store err = %v, want ErrSessionForbidden", err)
			}
			if fb.puts != 0 {
				t.Fatalf("feedback writes = %d, want none", fb.puts)
			}
		})
	})
}
