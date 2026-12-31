package evals

import (
	"context"
	"errors"
	"iter"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// sinkAttempt is one recorded Ingest call with its context and records.
type sinkAttempt struct {
	ctx      context.Context
	recs     []types.ExportRecord
	returned chan struct{}
}

// blockingSink is a types.RecordSink whose Ingest records every attempt,
// then blocks until release closes; it ignores cancellation, so each call
// models a hung sink.
type blockingSink struct {
	mu       sync.Mutex
	attempts []*sinkAttempt
	entered  chan struct{}
	added    chan struct{}
	once     sync.Once
	release  chan struct{}
}

func newBlockingSink() *blockingSink {
	return &blockingSink{entered: make(chan struct{}), added: make(chan struct{}, 1), release: make(chan struct{})}
}

func (s *blockingSink) Ingest(ctx context.Context, dest string, recs []types.ExportRecord) error {
	a := &sinkAttempt{ctx: ctx, recs: recs, returned: make(chan struct{})}
	s.mu.Lock()
	s.attempts = append(s.attempts, a)
	s.mu.Unlock()
	select {
	case s.added <- struct{}{}:
	default:
	}
	s.once.Do(func() { close(s.entered) })
	<-s.release
	close(a.returned)
	return nil
}

func (s *blockingSink) Flush(ctx context.Context) (types.UnresolvedWork, error) {
	return types.UnresolvedWork{}, nil
}

func (s *blockingSink) Shutdown(ctx context.Context) (types.UnresolvedWork, error) {
	return types.UnresolvedWork{}, nil
}

func (s *blockingSink) snapshot() []*sinkAttempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*sinkAttempt(nil), s.attempts...)
}

func (s *blockingSink) open() { close(s.release) }

// waitAttempts waits until at least want ingest attempts are observable.
func (s *blockingSink) waitAttempts(t *testing.T, want int) []*sinkAttempt {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		if attempts := s.snapshot(); len(attempts) >= want {
			return attempts
		}
		select {
		case <-s.added:
		case <-deadline:
			t.Fatalf("%d ingest attempts observed; want %d", len(s.snapshot()), want)
		}
	}
}

// gatingScoreModel answers its first call with the score at once and
// blocks every later call on gate, honouring the call context. It reports
// no usage, so spend never arms the admission budget refusal.
type gatingScoreModel struct {
	score   string
	gate    chan struct{}
	blocked chan struct{}
	once    sync.Once

	mu    sync.Mutex
	calls int
}

func (m *gatingScoreModel) Profile() types.ModelProfile {
	return types.ModelProfile{Name: "gating-judge", Version: "judge-v1"}
}

func (m *gatingScoreModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.mu.Lock()
		m.calls++
		first := m.calls == 1
		m.mu.Unlock()
		if first {
			yield(types.ModelChunk{Kind: types.DeltaText, Delta: m.score, Finish: types.FinishStop}, nil)
			return
		}
		m.once.Do(func() { close(m.blocked) })
		select {
		case <-ctx.Done():
			yield(types.ModelChunk{}, ctx.Err())
			return
		case <-m.gate:
		}
		yield(types.ModelChunk{Kind: types.DeltaText, Delta: m.score, Finish: types.FinishStop}, nil)
	}
}

func TestOnlineShutdown(t *testing.T) {
	t.Run("release.online-shutdown-bounded", func(t *testing.T) {
		sink := newBlockingSink()
		m := &fixedModel{version: "judge-v1", delta: "0.8"}
		judge := NewJudge(types.EvalQuality, m, "judge-v1",
			Rubric{Version: "rub-v1", Instruction: "score"}, WithRepeat(1))
		eng, err := activatedOnline(t, 1, []Judge{judge}, WithSink(sink, "dest-eval"),
			WithRedactor(passRedactor{}, types.RedactionPolicy{}))
		if err != nil {
			t.Fatalf("NewOnline: %v", err)
		}
		eng.Limits = OnlineLimits{Workers: 1, QueueCapacity: 4, JobDeadline: time.Hour}

		if err := eng.Evaluate(context.Background(), evalCompletion("sx1")); err != nil {
			t.Fatalf("Evaluate: %v", err)
		}
		select {
		case <-sink.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("export never reached the sink")
		}

		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		start := time.Now()
		shutdownErr := eng.Shutdown(ctx)
		if elapsed := time.Since(start); elapsed < 200*time.Millisecond {
			t.Errorf("Shutdown returned in %v; the blocked sink must hold it until the deadline", elapsed)
		} else if elapsed > 2*time.Second {
			t.Fatalf("Shutdown returned in %v; want it bounded inside 2s", elapsed)
		}

		var uerr *UnresolvedRecordsError
		if !errors.As(shutdownErr, &uerr) {
			t.Fatalf("Shutdown err = %v; want *UnresolvedRecordsError for the abandoned export", shutdownErr)
		}
		if !errors.Is(shutdownErr, ErrRecordsUnresolved) {
			t.Errorf("Shutdown err = %v; want errors.Is ErrRecordsUnresolved", shutdownErr)
		}
		if uerr.Records != 1 {
			t.Errorf("unresolved records = %d; want the one abandoned export", uerr.Records)
		}

		attempts := sink.snapshot()
		if len(attempts) != 1 {
			t.Fatalf("%d ingest attempts; want exactly one with no retry", len(attempts))
		}
		sink.open()
		select {
		case <-attempts[0].returned:
		case <-time.After(5 * time.Second):
			t.Fatal("the abandoned ingest call never returned after release")
		}
		if attempts[0].ctx.Err() == nil {
			t.Error("the abandoned ingest ran on a live context; want a cancelled one")
		}
	})

	t.Run("release.online-shutdown-closure-dispositions", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			closure      ClosurePolicy
			wantRecords  int // unresolved record count reported by Shutdown
			wantAttempts int // total ingest attempts observable in the sink
		}{
			{name: "unscored", closure: CloseUnscored, wantRecords: 3, wantAttempts: 3},
			{name: "skipped", closure: CloseSkipped, wantRecords: 1, wantAttempts: 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				sink := newBlockingSink()
				m := &gatingScoreModel{score: "0.8", gate: make(chan struct{}), blocked: make(chan struct{})}
				judge := NewJudge(types.EvalQuality, m, "judge-v1",
					Rubric{Version: "rub-v1", Instruction: "score"}, WithRepeat(1))
				eng, err := activatedOnline(t, 1, []Judge{judge}, WithSink(sink, "dest-eval"),
					WithRedactor(passRedactor{}, types.RedactionPolicy{}))
				if err != nil {
					t.Fatalf("NewOnline: %v", err)
				}
				eng.Closure = tc.closure
				eng.Limits = OnlineLimits{Workers: 2, QueueCapacity: 4, JobDeadline: time.Hour}

				// Job A: judged at once, its export blocks in the sink.
				if err := eng.Evaluate(context.Background(), evalCompletion("sh-a")); err != nil {
					t.Fatalf("Evaluate A: %v", err)
				}
				select {
				case <-sink.entered:
				case <-time.After(5 * time.Second):
					t.Fatal("job A's export never reached the sink")
				}

				// Job B: its judge call blocks on the gate.
				if err := eng.Evaluate(context.Background(), evalCompletion("sh-b")); err != nil {
					t.Fatalf("Evaluate B: %v", err)
				}
				select {
				case <-m.blocked:
				case <-time.After(5 * time.Second):
					t.Fatal("job B's judge never blocked")
				}

				// Job C: admitted, stays queued behind both workers.
				if err := eng.Evaluate(context.Background(), evalCompletion("sh-c")); err != nil {
					t.Fatalf("Evaluate C: %v", err)
				}

				ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
				defer cancel()
				start := time.Now()
				shutdownErr := eng.Shutdown(ctx)
				if elapsed := time.Since(start); elapsed > 2*time.Second {
					t.Fatalf("Shutdown returned in %v; want it bounded inside 2s", elapsed)
				}

				rates := eng.Rates()
				attempts := sink.waitAttempts(t, tc.wantAttempts)
				if len(attempts) != tc.wantAttempts {
					t.Fatalf("%d ingest attempts; want %d", len(attempts), tc.wantAttempts)
				}
				var uerr *UnresolvedRecordsError
				if !errors.As(shutdownErr, &uerr) {
					t.Fatalf("Shutdown err = %v; want *UnresolvedRecordsError", shutdownErr)
				}
				if uerr.Records != tc.wantRecords {
					t.Errorf("unresolved records = %d; want %d", uerr.Records, tc.wantRecords)
				}

				if got := attempts[0].recs; len(got) != 1 {
					t.Fatalf("job A's export carried %d records; want the one settled job", len(got))
				} else {
					res := got[0].Eval.Results[0]
					if res.Status != types.EvalScored || res.Score != 0.8 {
						t.Errorf("job A's result = %+v; want the scored 0.8 settled before closure", res)
					}
				}
				for i, a := range attempts[1:] {
					for _, rec := range a.recs {
						for _, res := range rec.Eval.Results {
							switch tc.closure {
							case CloseUnscored:
								if res.Status != types.EvalUnscored || res.ErrorCategory != types.EvalErrTimeout {
									t.Errorf("drained result %d = %+v; want unscored timeout under CloseUnscored", i, res)
								}
							case CloseSkipped:
								t.Errorf("drained job exported under CloseSkipped: result %+v; want no export attempt", res)
							}
						}
					}
				}

				switch tc.closure {
				case CloseUnscored:
					if rates.Evaluated != 1 || rates.Failed != 2 || rates.Skipped != 0 || rates.Unknown != 0 {
						t.Errorf("Rates() = %+v; want Evaluated 1, Failed 2, Skipped 0, Unknown 0", rates)
					}
				case CloseSkipped:
					if rates.Evaluated != 1 || rates.Failed != 0 || rates.Skipped != 2 || rates.Unknown != 0 {
						t.Errorf("Rates() = %+v; want Evaluated 1, Failed 0, Skipped 2, Unknown 0", rates)
					}
				}

				// Release every blocked goroutine; closure must not shift.
				sink.open()
				close(m.gate)
				for i, a := range attempts {
					select {
					case <-a.returned:
					case <-time.After(5 * time.Second):
						t.Fatalf("ingest attempt %d never returned after release", i)
					}
				}
				if after := eng.Rates(); after != rates {
					t.Errorf("Rates() after release = %+v; want %+v unchanged", after, rates)
				}
				if after := sink.snapshot(); len(after) != len(attempts) {
					t.Errorf("%d ingest attempts after release; want %d unchanged", len(after), len(attempts))
				}
			})
		}
	})
}
