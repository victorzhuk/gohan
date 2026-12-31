package telemetry_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/telemetry"
)

type erasureDest struct {
	name string

	mu          sync.Mutex
	statuses    map[types.RecordID]types.OutcomeStatus
	defaultStat types.OutcomeStatus
	defaultErr  error
	onExport    func()
	attempts    [][]string
	records     [][]types.ExportRecord
}

func (d *erasureDest) Name() string { return d.name }

func (d *erasureDest) Capabilities() types.DestinationCapabilities {
	return types.DestinationCapabilities{
		Signals:     []types.ExportSignalKind{types.SignalSpan, types.SignalMetric, types.SignalEval},
		Replay:      types.ReplayDedupByID,
		Temporality: types.TemporalityCumulative,
	}
}

func (d *erasureDest) setOnExport(fn func()) {
	d.mu.Lock()
	d.onExport = fn
	d.mu.Unlock()
}

func (d *erasureDest) Export(_ context.Context, recs []types.ExportRecord) ([]types.RecordOutcome, error) {
	d.mu.Lock()
	ids := make([]string, 0, len(recs))
	out := make([]types.RecordOutcome, 0, len(recs))
	for _, rec := range recs {
		ids = append(ids, string(rec.ID))
		status := d.defaultStat
		if s, ok := d.statuses[rec.ID]; ok {
			status = s
		}
		if status == "" {
			status = types.OutcomeAccepted
		}
		out = append(out, types.RecordOutcome{ID: rec.ID, Status: status})
	}
	d.attempts = append(d.attempts, ids)
	d.records = append(d.records, append([]types.ExportRecord(nil), recs...))
	err := d.defaultErr
	fn := d.onExport
	d.mu.Unlock()
	if fn != nil {
		fn()
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (d *erasureDest) payloads() [][]types.ExportRecord {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([][]types.ExportRecord, len(d.records))
	for i, recs := range d.records {
		out[i] = append([]types.ExportRecord(nil), recs...)
	}
	return out
}

func setSpoolHook(s *telemetry.Spool, name string, hook any) {
	field := reflect.ValueOf(s).Elem().FieldByName(name)
	if !field.IsValid() {
		panic("telemetry_test: telemetry.Spool has no hook field " + name)
	}
	reflect.NewAt(field.Type(), field.Addr().UnsafePointer()).Elem().Set(reflect.ValueOf(hook))
}

type erasureHealthDiag struct {
	spool atomic.Pointer[telemetry.Spool]
	count atomic.Int64
}

func (d *erasureHealthDiag) Report(_ context.Context, _ types.ExportDiagnostic) {
	d.count.Add(1)
	if s := d.spool.Load(); s != nil {
		_ = s.Health()
	}
}

func erasureEvalRecord(id, session, run string) types.ExportRecord {
	now := time.Now().UTC()
	return types.ExportRecord{
		SchemaVersion: types.CurrentExportSchemaVersion,
		ID:            types.RecordID(id),
		Resource:      types.ResourceIdentity{Name: "gohan"},
		Signal:        types.SignalEval,
		Eval: &types.EvalRecord{
			EvaluationID: "eval-" + id,
			RunID:        run,
			SessionID:    session,
			Results:      []types.EvalDimensionResult{},
			StartedAt:    now,
			CompletedAt:  now,
		},
	}
}

func healthByName(h telemetry.SpoolHealth) map[string]telemetry.DestinationHealth {
	out := make(map[string]telemetry.DestinationHealth, len(h.Destinations))
	for _, d := range h.Destinations {
		out[d.Name] = d
	}
	return out
}

type healthRedactor struct {
	spool  atomic.Pointer[telemetry.Spool]
	calls  atomic.Int64
	health atomic.Bool
	err    error
}

func (r *healthRedactor) Redact(_ context.Context, blocks []types.Block, _ types.RedactionPolicy) ([]types.Block, types.RedactionMap, error) {
	r.calls.Add(1)
	if s := r.spool.Load(); s != nil {
		h := s.Health()
		if len(h.Destinations) == 1 && h.Destinations[0].Name == "wal" {
			r.health.Store(true)
		}
	}
	if r.err != nil {
		return nil, types.RedactionMap{}, r.err
	}
	if _, ok := blocks[0].(types.Text); !ok {
		return blocks, types.RedactionMap{}, nil
	}
	return []types.Block{types.Text{Text: "[REDACTED]"}}, types.RedactionMap{}, nil
}

func (r *healthRedactor) Rehydrate(_ context.Context, blocks []types.Block, _ types.RedactionMap) ([]types.Block, error) {
	return blocks, nil
}

type healthDiag struct {
	spool  atomic.Pointer[telemetry.Spool]
	calls  atomic.Int64
	health atomic.Bool
}

func (d *healthDiag) Report(_ context.Context, _ types.ExportDiagnostic) {
	d.calls.Add(1)
	if s := d.spool.Load(); s != nil {
		h := s.Health()
		if len(h.Destinations) == 1 && h.Destinations[0].Name == "wal" {
			d.health.Store(true)
		}
	}
}

func TestSpoolHealthReentry(t *testing.T) {
	for _, path := range spoolPaths {
		t.Run(path.name, func(t *testing.T) {
			t.Run("redactor", func(t *testing.T) {
				ctx := t.Context()
				dir := t.TempDir()
				red := &healthRedactor{}
				s, err := telemetry.OpenSpool(dir, []types.ExportDestination{walDest()}, walConfig(1<<20, 1<<20),
					telemetry.WithSpoolRedactor(red, types.RedactionPolicy{}))
				if err != nil {
					t.Fatalf("OpenSpool: %v", err)
				}
				red.spool.Store(s)
				rec := spanRec("h1", types.String("user.email", "alice@example.com"))
				if err := path.store(ctx, s, []types.ExportRecord{rec}); err != nil {
					t.Fatalf("store: %v", err)
				}
				if red.calls.Load() == 0 {
					t.Fatal("redactor was never invoked")
				}
				if !red.health.Load() {
					t.Fatal("Health was not readable from the redactor callback")
				}
				if _, err := s.Shutdown(ctx); err != nil {
					t.Fatalf("Shutdown: %v", err)
				}
				frames := readWalFrames(t, dir, "wal")
				if len(frames) != 1 || frames[0].rec.Span == nil {
					t.Fatalf("stored frames = %d, want the one span record", len(frames))
				}
				if attrs := attrsByKey(frames[0].rec.Span.Attrs); attrs["user.email"] != "[REDACTED]" {
					t.Fatalf("stored attrs = %v, want the email redacted", attrs)
				}
			})

			t.Run("diagnostics", func(t *testing.T) {
				ctx := t.Context()
				dir := t.TempDir()
				red := &healthRedactor{err: errors.New("redactor unavailable")}
				diag := &healthDiag{}
				s, err := telemetry.OpenSpool(dir, []types.ExportDestination{walDest()}, walConfig(1<<20, 1<<20),
					telemetry.WithSpoolRedactor(red, types.RedactionPolicy{}),
					telemetry.WithSpoolDiagnostics(diag))
				if err != nil {
					t.Fatalf("OpenSpool: %v", err)
				}
				red.spool.Store(s)
				diag.spool.Store(s)
				rec := spanRec("h2", types.String("user.email", "alice@example.com"))
				if err := path.store(ctx, s, []types.ExportRecord{rec}); err != nil {
					t.Fatalf("store: %v", err)
				}
				if diag.calls.Load() == 0 {
					t.Fatal("diagnostics callback was never invoked")
				}
				if !diag.health.Load() {
					t.Fatal("Health was not readable from the diagnostics callback")
				}
				if _, err := s.Shutdown(ctx); err != nil {
					t.Fatalf("Shutdown: %v", err)
				}
				frames := readWalFrames(t, dir, "wal")
				if len(frames) != 1 || frames[0].rec.Span == nil {
					t.Fatalf("stored frames = %d, want the one span record", len(frames))
				}
				if attrs := attrsByKey(frames[0].rec.Span.Attrs); len(attrs) != 0 {
					t.Fatalf("stored attrs = %v, want the refused attribute dropped", attrs)
				}
			})
		})
	}
}

func TestSpoolErasureRace(t *testing.T) {
	t.Run("telemetry.spool-no-deadlock-erasure", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		dir := t.TempDir()
		dest := &erasureDest{name: "wal"}
		diag := &erasureHealthDiag{}
		cfg := walConfig(16<<20, 4096)
		cfg.MaxPendingAge = time.Hour
		s, err := telemetry.OpenSpool(dir, []types.ExportDestination{dest}, cfg, telemetry.WithSpoolDiagnostics(diag))
		if err != nil {
			t.Fatalf("OpenSpool: %v", err)
		}
		diag.spool.Store(s)
		dest.setOnExport(func() { _ = s.Health() })

		errCh := make(chan error, 3)
		var wg sync.WaitGroup
		start := func(fn func() error) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := fn(); err != nil {
					errCh <- err
				}
			}()
		}
		start(func() error {
			for i := range 80 {
				if i%5 == 0 {
					ev := erasureEvalRecord(fmt.Sprintf("e-%d", i), "sess-race", "run-race")
					if err := s.Append(ctx, "wal", []types.ExportRecord{ev}); err != nil {
						return err
					}
				}
				val := "bob"
				where := 0
				if i%2 == 0 {
					val = "alice"
					where = 1
				}
				rec := walSubjectSpan(fmt.Sprintf("s-%d", i), "sub", val, where)
				if err := s.Append(ctx, "wal", []types.ExportRecord{rec}); err != nil {
					return err
				}
			}
			return nil
		})
		start(func() error {
			for range 30 {
				if _, err := s.Flush(ctx); err != nil {
					return err
				}
			}
			return nil
		})
		start(func() error {
			rules := []telemetry.SubjectErasure{
				{Attr: "sub", Values: []string{"alice"}},
				{Attr: types.KeySessionID, Values: []string{"sess-race"}},
			}
			for i := range 12 {
				if _, err := s.EraseSubjects(ctx, rules[i%len(rules)]); err != nil {
					return err
				}
			}
			return nil
		})

		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("concurrent spool erasure, append, flush and reclaim did not complete")
		}
		select {
		case err := <-errCh:
			t.Fatalf("concurrent spool operation: %v", err)
		default:
		}
		for _, rule := range []telemetry.SubjectErasure{
			{Attr: "sub", Values: []string{"alice"}},
			{Attr: types.KeySessionID, Values: []string{"sess-race"}},
		} {
			if _, err := s.EraseSubjects(ctx, rule); err != nil {
				t.Fatalf("final EraseSubjects(%s): %v", rule.Attr, err)
			}
		}
		for _, fr := range readWalFrames(t, dir, "wal") {
			if fr.rec.Span != nil {
				for _, a := range fr.rec.Span.Attrs {
					if a.Key == "sub" && fmt.Sprint(a.Value) == "alice" {
						t.Fatalf("erased span survived on disk: %+v", fr.rec)
					}
				}
			}
			if fr.rec.Eval != nil && (fr.rec.Eval.SessionID == "sess-race" || fr.rec.Eval.RunID == "run-race") {
				t.Fatalf("erased eval survived on disk: %+v", fr.rec)
			}
		}

		shutdown := make(chan error, 1)
		go func() {
			_, err := s.Shutdown(ctx)
			shutdown <- err
		}()
		select {
		case err := <-shutdown:
			if err != nil {
				t.Fatalf("Shutdown: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Shutdown did not complete after concurrent erasure")
		}
	})

	t.Run("telemetry.spool-erasure-complete", func(t *testing.T) {
		ctx := t.Context()
		dir := t.TempDir()
		const (
			attrSession = types.KeySessionID
			attrRun     = types.KeyRunID
		)
		ackedMatching := erasureEvalRecord("acked-match", "sess-erase", "run-keep")
		ackedOther := erasureEvalRecord("acked-other", "sess-keep", "run-keep")
		ackedKeep := erasureEvalRecord("acked-keep", "sess-keep", "run-keep")
		ackedFrames := append(append(walEncode(1, ackedMatching), walEncode(2, ackedOther)...), walEncode(3, ackedKeep)...)
		walWriteSeg(t, dir, "acked", "seg-00000000", ackedFrames)
		if err := os.WriteFile(filepath.Join(dir, "acked", "cursor.json"),
			walJSON(telemetry.DestinationCursor{Name: "acked", Acked: 2}), 0o600); err != nil {
			t.Fatalf("write cursor: %v", err)
		}

		parkedDest := &erasureDest{
			name: "parked",
			statuses: map[types.RecordID]types.OutcomeStatus{
				"parked-eval": types.OutcomePermanent,
			},
		}
		expiredDest := &erasureDest{name: "expired", defaultStat: types.OutcomeAmbiguous}
		ackedDest := &erasureDest{name: "acked", defaultStat: types.OutcomeAmbiguous}
		cfg := walConfig(8<<20, 1<<20)
		cfg.MaxPendingAge = 500 * time.Millisecond
		s := walOpenDests(t, dir, nil, cfg, parkedDest, expiredDest, ackedDest)

		parkedRec := erasureEvalRecord("parked-eval", "sess-erase", "run-keep")
		if err := s.Append(ctx, "parked", []types.ExportRecord{parkedRec}); err != nil {
			t.Fatalf("Append parked: %v", err)
		}
		if _, err := s.Flush(ctx); err != nil {
			t.Fatalf("Flush parked: %v", err)
		}
		h := healthByName(s.Health())
		if len(h["parked"].Parked) != 1 || h["parked"].Parked[0] != "parked-eval" {
			t.Fatalf("parked health = %+v, want parked-eval", h["parked"])
		}

		expiredRec := erasureEvalRecord("expired-eval", "sess-keep", "run-erase")
		if err := s.Append(ctx, "expired", []types.ExportRecord{expiredRec}); err != nil {
			t.Fatalf("Append expired: %v", err)
		}
		time.Sleep(650 * time.Millisecond)
		if _, err := s.Flush(ctx); err != nil {
			t.Fatalf("Flush expired: %v", err)
		}
		h = healthByName(s.Health())
		if h["expired"].Expired != 1 || h["expired"].Pending != 1 {
			t.Fatalf("expired health = %+v, want one expired pending record", h["expired"])
		}

		res, err := s.EraseSubjects(ctx, telemetry.SubjectErasure{Attr: attrSession, Values: []string{"sess-erase"}})
		if err != nil {
			t.Fatalf("EraseSubjects session: %v", err)
		}
		if res.Records != 2 {
			t.Fatalf("session erasure records = %d, want parked and acked matches", res.Records)
		}
		h = healthByName(s.Health())
		if len(h["parked"].Parked) != 0 || h["parked"].Pending != 0 {
			t.Fatalf("parked health after erasure = %+v, want cleared", h["parked"])
		}
		if h["expired"].Expired != 1 || h["expired"].Pending != 1 {
			t.Fatalf("expired health after session erasure = %+v, want unrelated record kept", h["expired"])
		}
		if got := readWalFrames(t, dir, "acked"); len(got) != 1 || got[0].rec.ID != "acked-keep" || got[0].seq != 3 {
			t.Fatalf("acked frames after erasure = %v, want only pending survivor acked-keep at seq 3", walIDs(got))
		}

		res, err = s.EraseSubjects(ctx, telemetry.SubjectErasure{Attr: attrRun, Values: []string{"run-erase"}})
		if err != nil {
			t.Fatalf("EraseSubjects run: %v", err)
		}
		if res.Records != 1 {
			t.Fatalf("run erasure records = %d, want expired match", res.Records)
		}
		h = healthByName(s.Health())
		if h["expired"].Expired != 0 || h["expired"].Pending != 0 {
			t.Fatalf("expired health after run erasure = %+v, want cleared", h["expired"])
		}
		if _, err := os.Stat(filepath.Join(dir, "erasure.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("erasure tombstone survived completion: %v", err)
		}
		if _, err := s.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	})

	t.Run("same-instance retry after unlink failure", func(t *testing.T) {
		ctx := t.Context()
		dir := t.TempDir()
		dest := &erasureDest{name: "wal", defaultStat: types.OutcomeAmbiguous}
		s := walOpenDests(t, dir, nil, walConfig(8<<20, 1<<20), dest)
		match := erasureEvalRecord("erase-me", "sess-erase", "run-keep")
		keep := erasureEvalRecord("keep-me", "sess-keep", "run-keep")
		if err := s.Append(ctx, "wal", []types.ExportRecord{match, keep}); err != nil {
			t.Fatalf("Append: %v", err)
		}
		var unlinked []string
		setSpoolHook(s, "failRemove", func(name string) error {
			unlinked = append(unlinked, name)
			return errors.New("injected unlink failure")
		})
		if _, err := s.EraseSubjects(ctx, telemetry.SubjectErasure{Attr: types.KeySessionID, Values: []string{"sess-erase"}}); err == nil {
			t.Fatal("EraseSubjects succeeded past the injected unlink failure")
		}
		if len(unlinked) == 0 {
			t.Fatal("failRemove never reached the unlink step")
		}
		setSpoolHook(s, "failRemove", (func(string) error)(nil))
		res, err := s.EraseSubjects(ctx, telemetry.SubjectErasure{Attr: types.KeySessionID, Values: []string{"sess-erase"}})
		if err != nil {
			t.Fatalf("same-instance retry: %v", err)
		}
		if res.Records != 1 {
			t.Fatalf("same-instance retry records = %d, want 1", res.Records)
		}
		frames := readWalFrames(t, dir, "wal")
		if len(frames) != 1 || frames[0].rec.ID != "keep-me" || frames[0].seq != 2 {
			t.Fatalf("frames after same-instance retry = %v, want survivor keep-me at seq 2", walIDs(frames))
		}
		if _, err := s.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
		s2 := walOpenDests(t, dir, nil, walConfig(8<<20, 1<<20), &erasureDest{name: "wal", defaultStat: types.OutcomeAmbiguous})
		frames = readWalFrames(t, dir, "wal")
		if len(frames) != 1 || frames[0].rec.ID != "keep-me" || frames[0].seq != 2 {
			t.Fatalf("frames after reopen = %v, want survivor keep-me at seq 2", walIDs(frames))
		}
		if h := healthByName(s2.Health()); h["wal"].Pending != 1 {
			t.Fatalf("pending after reopen = %d, want survivor only", h["wal"].Pending)
		}
		if _, err := s2.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown reopen: %v", err)
		}
	})

	t.Run("erasure after batch selection before handoff", func(t *testing.T) {
		ctx := t.Context()
		dir := t.TempDir()
		dest := &erasureDest{name: "wal"}
		s := walOpenDests(t, dir, nil, walConfig(8<<20, 1<<20), dest)
		erased := erasureEvalRecord("erased", "sess-erase", "run-keep")
		keep := erasureEvalRecord("kept", "sess-keep", "run-keep")
		if err := s.Append(ctx, "wal", []types.ExportRecord{erased, keep}); err != nil {
			t.Fatalf("Append: %v", err)
		}
		var (
			once     sync.Once
			eraseRes telemetry.ErasureResult
			eraseErr error
			calls    atomic.Int64
		)
		setSpoolHook(s, "beforeHandoff", func() {
			calls.Add(1)
			once.Do(func() {
				eraseRes, eraseErr = s.EraseSubjects(ctx, telemetry.SubjectErasure{Attr: types.KeySessionID, Values: []string{"sess-erase"}})
			})
		})
		if _, err := s.Flush(ctx); err != nil {
			t.Fatalf("Flush: %v", err)
		}
		if calls.Load() == 0 {
			t.Fatal("beforeHandoff hook never ran")
		}
		if eraseErr != nil {
			t.Fatalf("EraseSubjects at handoff: %v", eraseErr)
		}
		if eraseRes.Records != 1 {
			t.Fatalf("erased records = %d, want 1", eraseRes.Records)
		}
		payloads := dest.payloads()
		if len(payloads) != 1 || len(payloads[0]) != 1 || payloads[0][0].ID != "kept" {
			ids := make([][]string, 0, len(payloads))
			for _, batch := range payloads {
				batchIDs := make([]string, 0, len(batch))
				for _, rec := range batch {
					batchIDs = append(batchIDs, string(rec.ID))
				}
				ids = append(ids, batchIDs)
			}
			t.Fatalf("sink payload = %v, want [[kept]]", ids)
		}
		eval := payloads[0][0].Eval
		if eval == nil || eval.SessionID != "sess-keep" || eval.RunID != "run-keep" {
			t.Fatalf("sink payload eval = %+v, want the kept subject's record", eval)
		}
		if _, err := s.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	})
}
