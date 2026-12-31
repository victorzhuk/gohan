package evals

import (
	"context"
	"errors"
	"iter"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/redact"
)

// releaseModel blocks configured Generate calls on gates, then answers
// every call with the score and optional usage.
type releaseModel struct {
	delta   string
	usage   *types.Usage
	gate    chan struct{}   // blocks the first call when gates is nil
	gates   []chan struct{} // per-call gates, first entry is call 1
	entered chan struct{}   // closed when the first call enters
	once    sync.Once

	mu    sync.Mutex
	calls int
}

func (m *releaseModel) Profile() types.ModelProfile {
	return types.ModelProfile{Name: "release-judge", Version: "judge-v1"}
}

func (m *releaseModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.mu.Lock()
		m.calls++
		call := m.calls
		m.mu.Unlock()
		if call == 1 && m.entered != nil {
			m.once.Do(func() { close(m.entered) })
		}
		gate := m.gate
		if m.gates != nil {
			gate = nil
			if call <= len(m.gates) {
				gate = m.gates[call-1]
			}
		}
		if gate != nil {
			select {
			case <-ctx.Done():
				yield(types.ModelChunk{}, ctx.Err())
				return
			case <-gate:
			}
		}
		chunk := types.ModelChunk{Kind: types.DeltaText, Delta: m.delta, Finish: types.FinishStop}
		if m.usage != nil {
			chunk.Usage = m.usage
		}
		yield(chunk, nil)
	}
}

// captureModel records the messages it is asked to judge.
type captureModel struct {
	mu       sync.Mutex
	messages [][]types.Message
}

func (m *captureModel) Profile() types.ModelProfile {
	return types.ModelProfile{Name: "capture-judge", Version: "judge-v1"}
}

func (m *captureModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.mu.Lock()
		m.messages = append(m.messages, append([]types.Message(nil), req.Messages...))
		m.mu.Unlock()
		yield(types.ModelChunk{Kind: types.DeltaText, Delta: "0.8", Finish: types.FinishStop}, nil)
	}
}

func (m *captureModel) captured() [][]types.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([][]types.Message(nil), m.messages...)
}

type releaseSink struct {
	mu      sync.Mutex
	records []types.ExportRecord
	settled chan struct{}
}

func (s *releaseSink) Ingest(ctx context.Context, dest string, recs []types.ExportRecord) error {
	s.mu.Lock()
	s.records = append(s.records, recs...)
	s.mu.Unlock()
	s.settled <- struct{}{}
	return nil
}

func (s *releaseSink) Flush(ctx context.Context) (types.UnresolvedWork, error) {
	return types.UnresolvedWork{}, nil
}

func (s *releaseSink) Shutdown(ctx context.Context) (types.UnresolvedWork, error) {
	return types.UnresolvedWork{}, nil
}

func (s *releaseSink) snapshot() []types.ExportRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]types.ExportRecord(nil), s.records...)
}

type failingReleaseSink struct {
	err   error
	mu    sync.Mutex
	ctxs  []context.Context
	calls int
}

func (s *failingReleaseSink) Ingest(ctx context.Context, dest string, recs []types.ExportRecord) error {
	s.mu.Lock()
	s.ctxs = append(s.ctxs, ctx)
	s.calls++
	s.mu.Unlock()
	return s.err
}

func (s *failingReleaseSink) Flush(ctx context.Context) (types.UnresolvedWork, error) {
	return types.UnresolvedWork{}, nil
}

func (s *failingReleaseSink) Shutdown(ctx context.Context) (types.UnresolvedWork, error) {
	return types.UnresolvedWork{}, nil
}

func onlineInflight(o *Online) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.inflight
}

func waitSettled(t *testing.T, s *releaseSink) {
	t.Helper()
	select {
	case <-s.settled:
	case <-time.After(5 * time.Second):
		t.Fatal("eval export never settled")
	}
}

func TestOnlineRelease(t *testing.T) {
	t.Run("release.online-eval-redaction-identity", func(t *testing.T) {
		const entity = "anna@example.com"
		var (
			tenant   string
			keyInfo  types.RunInfo
			haveInfo bool
		)
		red := redact.New(redact.KeyFunc(func(ctx context.Context, t string) ([]byte, error) {
			tenant = t
			keyInfo, haveInfo = types.RunInfoFrom(ctx)
			return []byte("release-key"), nil
		}))
		m := &captureModel{}
		judge := NewJudge(types.EvalQuality, m, "judge-v1",
			Rubric{Version: "rub-v1", Instruction: "score quality"}, WithRepeat(1))
		sink := &releaseSink{settled: make(chan struct{}, 2)}
		eng, err := activatedOnline(t, 1, []Judge{judge}, WithSink(sink, "dest-eval"),
			WithRedactor(red, types.RedactionPolicy{}))
		if err != nil {
			t.Fatalf("activatedOnline: %v", err)
		}
		comp := evalCompletion("redaction-identity")
		comp.Info.Principal = types.Principal{Tenant: "tenant-a"}
		comp.History = func(context.Context) (stores.History, error) {
			return stores.History{
				Messages: []types.Message{
					evalMessage(types.RoleUser, types.OriginUser, "Contact "+entity+" about the deploy."),
					evalMessage(types.RoleAssistant, types.OriginModel, "Done."),
				},
				Version: 7,
			}, nil
		}
		if err := eng.Evaluate(context.Background(), comp); err != nil {
			t.Fatalf("Evaluate: %v", err)
		}
		if err := eng.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
		if tenant != "tenant-a" {
			t.Errorf("redactor key tenant = %q; want the job RunInfo tenant", tenant)
		}
		if !haveInfo {
			t.Fatal("redactor key lookup context carries no RunInfo")
		}
		if keyInfo.SessionID != comp.Info.SessionID || keyInfo.RunID != comp.Info.RunID {
			t.Errorf("redactor key lookup identity = session %q run %q; want session %q run %q",
				keyInfo.SessionID, keyInfo.RunID, comp.Info.SessionID, comp.Info.RunID)
		}
		records := sink.snapshot()
		if len(records) != 1 {
			t.Fatalf("records = %d; want one settled job", len(records))
		}
		res := records[0].Eval.Results[0]
		if res.Status != types.EvalScored || res.Score != 0.8 {
			t.Fatalf("result = %+v; want scored 0.8 without a redaction error", res)
		}
		if got := records[0].Eval.RunID; got != comp.Info.RunID {
			t.Errorf("record run id = %q; want %q", got, comp.Info.RunID)
		}
		seen := m.captured()
		if len(seen) != 1 {
			t.Fatalf("judge calls captured = %d; want one", len(seen))
		}
		var text strings.Builder
		for _, msg := range seen[0] {
			for _, block := range msg.Blocks {
				if b, ok := block.(types.Text); ok {
					text.WriteString(b.Text)
				}
			}
		}
		if strings.Contains(text.String(), entity) {
			t.Error("judge received the raw entity; evidence was not redacted")
		}
		if !strings.Contains(text.String(), "<gohan:") {
			t.Errorf("judge evidence = %q; want a redaction token", text.String())
		}
	})

	t.Run("release.online-window-roll-unknown-safe", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			{
				gateA := make(chan struct{})
				gateB := make(chan struct{})
				gateD := make(chan struct{})
				m := &releaseModel{delta: "0.8", gates: []chan struct{}{gateA, gateB, gateD}}
				judge := NewJudge(types.EvalQuality, m, "judge-v1",
					Rubric{Version: "rub-v1", Instruction: "score quality"}, WithRepeat(1))
				sink := &releaseSink{settled: make(chan struct{}, 4)}
				eng, err := activatedOnline(t, 1, []Judge{judge}, WithSink(sink, "dest-eval"),
					WithRedactor(passRedactor{}, types.RedactionPolicy{}))
				if err != nil {
					t.Fatalf("activatedOnline: %v", err)
				}
				eng.Window = 200 * time.Millisecond
				eng.Limits = OnlineLimits{Workers: 1, QueueCapacity: 1, JobDeadline: 5 * time.Second}
				if err := eng.Evaluate(context.Background(), evalCompletion("roll-a")); err != nil {
					t.Fatalf("Evaluate A: %v", err)
				}
				synctest.Wait()
				if err := eng.Evaluate(context.Background(), evalCompletion("roll-b")); err != nil {
					t.Fatalf("Evaluate B: %v", err)
				}
				if got := eng.Rates().Unknown; got != 2 {
					t.Fatalf("Rates().Unknown = %d; want 2 admitted jobs", got)
				}
				time.Sleep(2 * eng.Window)
				if err := eng.Evaluate(context.Background(), evalCompletion("roll-c")); err != nil {
					t.Fatalf("Evaluate C: %v", err)
				}
				rates := eng.Rates()
				if rates.Unknown != 0 || rates.Eligible != 1 || rates.Skipped != 1 || onlineInflight(eng) != 2 {
					t.Fatalf("after rollover cap refusal: %+v inflight=%d; want Unknown 0, Eligible 1, Skipped 1, inflight 2", rates, onlineInflight(eng))
				}
				close(gateA)
				waitSettled(t, sink)
				synctest.Wait()
				if rates := eng.Rates(); rates.Unknown != 0 {
					t.Fatalf("Rates().Unknown = %d after a prior-window settlement; must never go negative", rates.Unknown)
				}
				if n := onlineInflight(eng); n != 1 {
					t.Fatalf("inflight = %d after job A settled; want job B still in flight", n)
				}
				if err := eng.Evaluate(context.Background(), evalCompletion("roll-d")); err != nil {
					t.Fatalf("Evaluate D: %v", err)
				}
				rates = eng.Rates()
				if rates.Unknown != 1 || rates.Eligible != 2 || onlineInflight(eng) != 2 {
					t.Fatalf("after admitting a current-window job: %+v inflight=%d; want Unknown 1, Eligible 2, inflight 2", rates, onlineInflight(eng))
				}
				close(gateB)
				waitSettled(t, sink)
				synctest.Wait()
				rates = eng.Rates()
				if rates.Unknown != 1 || rates.Evaluated != 0 || rates.Failed != 0 {
					t.Fatalf("prior-window completion changed current-window counts: %+v; want Unknown 1, Evaluated 0, Failed 0", rates)
				}
				close(gateD)
				waitSettled(t, sink)
				synctest.Wait()
				rates = eng.Rates()
				if rates.Unknown != 0 || rates.Evaluated != 1 || onlineInflight(eng) != 0 {
					t.Fatalf("after current-window settlement: %+v inflight=%d; want Unknown 0, Evaluated 1, inflight 0", rates, onlineInflight(eng))
				}
				if err := eng.Shutdown(context.Background()); err != nil {
					t.Fatalf("Shutdown: %v", err)
				}
			}

			{
				gate := make(chan struct{})
				m := &releaseModel{delta: "0.8", usage: &types.Usage{InputTokens: 10, OutputTokens: 20},
					gates: []chan struct{}{gate}}
				judge := NewJudge(types.EvalQuality, m, "judge-v1",
					Rubric{Version: "rub-v1", Instruction: "score quality"}, WithRepeat(1))
				sink := &releaseSink{settled: make(chan struct{}, 4)}
				eng, err := activatedOnline(t, 1, []Judge{judge}, WithSink(sink, "dest-eval"),
					WithRedactor(passRedactor{}, types.RedactionPolicy{}))
				if err != nil {
					t.Fatalf("activatedOnline: %v", err)
				}
				eng.Window = 500 * time.Millisecond
				eng.Limits = OnlineLimits{Workers: 2, QueueCapacity: 2, JobDeadline: 5 * time.Second,
					TokenBudget: 1_000_000, CostBudget: 1e9}
				if err := eng.Evaluate(context.Background(), evalCompletion("over-a")); err != nil {
					t.Fatalf("Evaluate A: %v", err)
				}
				synctest.Wait()
				time.Sleep(2 * eng.Window)
				if err := eng.Evaluate(context.Background(), evalCompletion("over-b")); err != nil {
					t.Fatalf("Evaluate B: %v", err)
				}
				waitSettled(t, sink)
				synctest.Wait()
				if n := onlineInflight(eng); n != 1 {
					t.Fatalf("inflight = %d; want job A still in flight", n)
				}
				if err := eng.Evaluate(context.Background(), evalCompletion("over-c")); err != nil {
					t.Fatalf("Evaluate C: %v", err)
				}
				rates := eng.Rates()
				if rates.Skipped != 1 || rates.Unknown != 0 || onlineInflight(eng) != 1 {
					t.Fatalf("Rates() = %+v inflight=%d; want overshoot refusal (Skipped 1, Unknown 0, inflight 1)", rates, onlineInflight(eng))
				}
				close(gate)
				waitSettled(t, sink)
				synctest.Wait()
				if rates := eng.Rates(); rates.Unknown != 0 {
					t.Errorf("Rates().Unknown = %d after the prior-window job settled; want 0", rates.Unknown)
				}
				if err := eng.Shutdown(context.Background()); err != nil {
					t.Fatalf("Shutdown: %v", err)
				}
			}
		})
	})

	t.Run("calibration-gate-parity", func(t *testing.T) {
		newEngine := func() *Online {
			judge := NewJudge(types.EvalQuality, &fixedModel{version: "judge-v1", delta: "0.8"}, "judge-v1",
				Rubric{Version: "rub-v1", Instruction: "score quality"}, WithRepeat(1))
			eng, err := NewOnline(1, []Judge{judge}, WithSink(&releaseSink{settled: make(chan struct{}, 1)}, "dest-eval"),
				WithRedactor(passRedactor{}, types.RedactionPolicy{}))
			if err != nil {
				t.Fatalf("NewOnline: %v", err)
			}
			return eng
		}
		explicit := newEngine()
		startErr := explicit.Start()
		lazy := newEngine()
		evalErr := lazy.Evaluate(context.Background(), evalCompletion("lazy-gate"))
		for name, err := range map[string]error{"Start": startErr, "Evaluate": evalErr} {
			if !errors.Is(err, ErrCalibrationRequired) {
				t.Fatalf("%s err = %v; want ErrCalibrationRequired", name, err)
			}
		}
		if startErr.Error() != evalErr.Error() {
			t.Errorf("Start err = %q; Evaluate err = %q; want the same calibration gate error", startErr, evalErr)
		}
		if err := explicit.Shutdown(context.Background()); err != nil {
			t.Errorf("Shutdown explicit: %v", err)
		}
		if err := lazy.Shutdown(context.Background()); err != nil {
			t.Errorf("Shutdown lazy: %v", err)
		}
	})

	t.Run("sync-sink-error-unresolved", func(t *testing.T) {
		gate := make(chan struct{})
		m := &releaseModel{delta: "0.8", gate: gate, entered: make(chan struct{})}
		judge := NewJudge(types.EvalQuality, m, "judge-v1",
			Rubric{Version: "rub-v1", Instruction: "score quality"}, WithRepeat(1))
		sink := &failingReleaseSink{err: errors.New("sink down")}
		eng, err := activatedOnline(t, 1, []Judge{judge}, WithSink(sink, "dest-eval"),
			WithRedactor(passRedactor{}, types.RedactionPolicy{}))
		if err != nil {
			t.Fatalf("activatedOnline: %v", err)
		}
		eng.Limits = OnlineLimits{Workers: 1, QueueCapacity: 1, JobDeadline: 5 * time.Second}
		comp := evalCompletion("sink-failure")
		if err := eng.Evaluate(context.Background(), comp); err != nil {
			t.Fatalf("Evaluate: %v", err)
		}
		select {
		case <-m.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("the judge never started the job")
		}
		done := make(chan error, 1)
		go func() { done <- eng.Shutdown(context.Background()) }()
		deadline := time.Now().Add(5 * time.Second)
		for eng.shutdownContext() == nil {
			if time.Now().After(deadline) {
				t.Fatal("Shutdown never stored its context")
			}
			time.Sleep(time.Millisecond)
		}
		close(gate)
		var shutErr error
		select {
		case shutErr = <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("Shutdown did not return")
		}
		var uerr *UnresolvedRecordsError
		if !errors.As(shutErr, &uerr) {
			t.Fatalf("Shutdown err = %v; want *UnresolvedRecordsError for the failed ingest", shutErr)
		}
		if uerr.Records != 1 {
			t.Errorf("unresolved records = %d; want the synchronous sink failure counted once", uerr.Records)
		}
		sink.mu.Lock()
		calls := sink.calls
		var gotCtx context.Context
		if len(sink.ctxs) > 0 {
			gotCtx = sink.ctxs[0]
		}
		sink.mu.Unlock()
		if calls != 1 {
			t.Errorf("ingest calls = %d; want 1", calls)
		}
		info, ok := types.RunInfoFrom(gotCtx)
		if !ok || info.RunID != comp.Info.RunID || info.SessionID != comp.Info.SessionID {
			t.Errorf("shutdown export ctx RunInfo = %+v ok=%v; want job identity", info, ok)
		}
	})
}
