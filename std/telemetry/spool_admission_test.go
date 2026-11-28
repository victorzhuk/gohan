package telemetry_test

import (
	"context"
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/telemetry"
)

// failingRedactor refuses every redaction.
type failingRedactor struct{}

func (failingRedactor) Redact(ctx context.Context, blocks []types.Block, p types.RedactionPolicy) ([]types.Block, types.RedactionMap, error) {
	return nil, types.RedactionMap{}, errors.New("redactor unavailable")
}

func (failingRedactor) Rehydrate(ctx context.Context, blocks []types.Block, m types.RedactionMap) ([]types.Block, error) {
	return blocks, nil
}

// spoolPaths are the two storage entry points that run admission before
// a record reaches the WAL.
var spoolPaths = []struct {
	name  string
	store func(context.Context, *telemetry.Spool, []types.ExportRecord) error
}{
	{"append", func(ctx context.Context, s *telemetry.Spool, recs []types.ExportRecord) error {
		return s.Append(ctx, "wal", recs)
	}},
	{"admit", func(ctx context.Context, s *telemetry.Spool, recs []types.ExportRecord) error {
		if err := s.Admit(ctx, "wal", recs); err != nil {
			return err
		}
		// Admit only queues; Flush syncs the queue to the WAL. Its error
		// is the failing destination's, not admission's.
		_, _ = s.Flush(ctx)
		return nil
	}},
}

// spoolStored runs recs through one storage path with opts, shuts the
// spool down and returns the records persisted in the WAL and the
// diagnostics the spool reported.
func spoolStored(t *testing.T, store func(context.Context, *telemetry.Spool, []types.ExportRecord) error, opts []telemetry.SpoolOption, recs ...types.ExportRecord) ([]types.ExportRecord, *spoolDiags) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	diag := &spoolDiags{}
	s, err := telemetry.OpenSpool(dir, []types.ExportDestination{walDest()}, walConfig(1<<20, 1<<20),
		append([]telemetry.SpoolOption{telemetry.WithSpoolDiagnostics(diag)}, opts...)...)
	if err != nil {
		t.Fatalf("OpenSpool: %v", err)
	}
	if err := store(ctx, s, recs); err != nil {
		_, _ = s.Shutdown(ctx)
		t.Fatalf("store: %v", err)
	}
	if _, err := s.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	frames := readWalFrames(t, dir, "wal")
	stored := make([]types.ExportRecord, 0, len(frames))
	for _, f := range frames {
		stored = append(stored, f.rec)
	}
	return stored, diag
}

func attrsByKey(attrs []types.Attr) map[string]any {
	m := make(map[string]any, len(attrs))
	for _, a := range attrs {
		m[a.Key] = a.Value
	}
	return m
}

func TestSpoolAdmission(t *testing.T) {
	for _, path := range spoolPaths {
		t.Run(path.name, func(t *testing.T) {
			t.Run("redaction precedes storage", func(t *testing.T) {
				red := &stubRedactor{}
				stored, diag := spoolStored(t, path.store,
					[]telemetry.SpoolOption{telemetry.WithSpoolRedactor(red, types.RedactionPolicy{})},
					spanRec("s1", types.String("user.email", "alice@example.com")))
				if len(stored) != 1 || stored[0].Span == nil {
					t.Fatalf("stored = %+v; want the one span record", stored)
				}
				if attrs := attrsByKey(stored[0].Span.Attrs); attrs["user.email"] != "[REDACTED]" {
					t.Fatalf("stored attrs = %v; want the email redacted", attrs)
				}
				red.mu.Lock()
				called := red.called
				red.mu.Unlock()
				if !called {
					t.Fatal("redactor was never invoked")
				}
				if got := diag.ofKind(types.DiagAdmissionRejected); len(got) != 0 {
					t.Fatalf("admission diagnostics = %+v; want none", got)
				}
			})

			t.Run("forbidden dimensions dropped", func(t *testing.T) {
				stored, diag := spoolStored(t, path.store, nil,
					metricRec("m1", types.String("session_id", "sess-42"), types.String("gohan.session_id", "sess-42"), types.String("flow", "chat")))
				if len(stored) != 1 || stored[0].Metric == nil {
					t.Fatalf("stored = %+v; want the one metric record", stored)
				}
				if dims := attrsByKey(stored[0].Metric.Dimensions); len(dims) != 1 || dims["flow"] != "chat" {
					t.Fatalf("stored dimensions = %v; want only flow", dims)
				}
				if got := diag.ofKind(types.DiagAdmissionRejected); len(got) != 0 {
					t.Fatalf("admission diagnostics = %+v; forbidden dimensions drop silently", got)
				}
			})

			t.Run("redaction failure fails closed", func(t *testing.T) {
				stored, diag := spoolStored(t, path.store,
					[]telemetry.SpoolOption{telemetry.WithSpoolRedactor(failingRedactor{}, types.RedactionPolicy{})},
					spanRec("s2", types.String("user.email", "alice@example.com")))
				if len(stored) != 1 || stored[0].Span == nil {
					t.Fatalf("stored = %+v; want the one span record", stored)
				}
				if attrs := attrsByKey(stored[0].Span.Attrs); len(attrs) != 0 {
					t.Fatalf("stored attrs = %v; a refused redaction drops the attribute and never stores it raw", attrs)
				}
				got := diag.ofKind(types.DiagAdmissionRejected)
				if len(got) != 1 || got[0].Name != "user.email" || got[0].Err == nil {
					t.Fatalf("admission diagnostics = %+v; want one rejection naming user.email with its cause", got)
				}
			})

			t.Run("content keys follow the capture mapping", func(t *testing.T) {
				stored, diag := spoolStored(t, path.store, nil,
					spanRec("s3", types.String("gohan.content.input", "hunter2-secret"), types.String("flow", "chat")))
				if len(stored) != 1 || stored[0].Span == nil {
					t.Fatalf("stored = %+v; want the one span record", stored)
				}
				attrs := attrsByKey(stored[0].Span.Attrs)
				if _, ok := attrs["gohan.content.input"]; ok || attrs["flow"] != "chat" {
					t.Fatalf("stored attrs = %v; want the content key dropped and flow kept", attrs)
				}
				got := diag.ofKind(types.DiagAdmissionRejected)
				if len(got) != 1 || got[0].Name != "gohan.content.input" || got[0].Err != nil {
					t.Fatalf("admission diagnostics = %+v; want one rejection naming gohan.content.input without a cause", got)
				}

				stored, _ = spoolStored(t, path.store,
					[]telemetry.SpoolOption{telemetry.WithSpoolContentCapture(telemetry.ContentRedacted)},
					spanRec("s4", types.String("gohan.content.input", "hunter2-secret")))
				if len(stored) != 1 || stored[0].Span == nil {
					t.Fatalf("stored = %+v; want the one span record", stored)
				}
				if attrs := attrsByKey(stored[0].Span.Attrs); attrs["gohan.content.input"] != "[redacted]" {
					t.Fatalf("stored attrs = %v; want the content value replaced", attrs)
				}
			})
		})
	}
}
