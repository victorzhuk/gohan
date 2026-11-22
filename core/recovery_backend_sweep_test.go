package gohan

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

var (
	errSweepReclaim   = errors.New("reclaim refused")
	errSweepDiscovery = errors.New("resume ready refused")
)

type backendProbeRuntime struct {
	mu     sync.Mutex
	decode int
	starts int
	steps  int
}

func (p *backendProbeRuntime) Name() string {
	p.mu.Lock()
	p.decode++
	p.mu.Unlock()
	return "native"
}

func (p *backendProbeRuntime) Granularity() runtime.StepGranularity {
	return runtime.GranularityEffect
}

func (p *backendProbeRuntime) Start(context.Context, runtime.AgentRun) (runtime.State, error) {
	p.mu.Lock()
	p.starts++
	p.mu.Unlock()
	return runtime.State{}, nil
}

func (p *backendProbeRuntime) Step(_ context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
	p.mu.Lock()
	p.steps++
	p.mu.Unlock()
	return st, nil, runtime.DoneStatus, nil
}

func (p *backendProbeRuntime) probe() (decode, starts, steps int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.decode, p.starts, p.steps
}

type reclaimFailingRuns struct {
	*stores.MemoryRuns
	mu      sync.Mutex
	fail    string
	cause   error
	attempt []string
}

func (s *reclaimFailingRuns) Reclaim(ctx context.Context, r stores.Run, ttl time.Duration) (stores.Lease, error) {
	s.mu.Lock()
	s.attempt = append(s.attempt, r.RunID)
	s.mu.Unlock()
	if r.RunID == s.fail {
		return stores.Lease{}, s.cause
	}
	return s.MemoryRuns.Reclaim(ctx, r, ttl)
}

func (s *reclaimFailingRuns) attempts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.attempt...)
}

type reclaimCancellingRuns struct {
	*stores.MemoryRuns
	mu      sync.Mutex
	fail    string
	cause   error
	cancel  context.CancelFunc
	attempt []string
}

func (s *reclaimCancellingRuns) Reclaim(ctx context.Context, r stores.Run, ttl time.Duration) (stores.Lease, error) {
	s.mu.Lock()
	s.attempt = append(s.attempt, r.RunID)
	s.mu.Unlock()
	if r.RunID == s.fail {
		s.cancel()
		return stores.Lease{}, s.cause
	}
	return s.MemoryRuns.Reclaim(ctx, r, ttl)
}

func (s *reclaimCancellingRuns) attempts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.attempt...)
}

type resumeReadyFailingCheckpoints struct {
	*stores.MemoryCheckpoints
	cause error
}

func (s *resumeReadyFailingCheckpoints) ResumeReady(context.Context, int) ([]stores.Checkpoint, error) {
	return nil, s.cause
}

func sweepClock() (tick func() time.Time, bump func(), expire func()) {
	now := time.Unix(0, 0)
	return func() time.Time { return now },
		func() { now = now.Add(time.Second) },
		func() { now = now.Add(2 * stores.LeaseTTL) }
}

func sweepCheckpoints(tick func() time.Time, runs stores.CheckpointRuns) *stores.MemoryCheckpoints {
	return stores.NewMemoryCheckpoints(
		stores.WithMemoryCheckpointClock(tick),
		stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
		stores.WithMemoryCheckpointRuns(runs),
	)
}

func sweepStack(t *testing.T, runs stores.Runs, cps stores.Checkpoints, model types.Model, opts ...Option) *Stack {
	t.Helper()
	stack, err := testBuild(append([]Option{
		WithStores(stores.Stores{
			SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
			Runs:        runs,
			Checkpoints: cps,
		}),
		WithModels(model),
		WithNativeAgent(NativeSpec{
			Request: FlowRequest{Name: "chat"},
			Profile: "native",
			Tools:   []types.Tool{&bookTool{}, &nrrNoteTool{}},
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
			},
		}),
	}, opts...)...)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return stack
}

func seedSweepCandidate(t *testing.T, runs stores.Runs, log stores.SessionLog, sessionID, runID string) {
	t.Helper()
	ver := seedNativeHistory(t, log, sessionID, nlUser("go"))
	if _, err := runs.Start(nrrCtx(), stores.Run{
		SessionID: sessionID,
		RunID:     runID,
		Flow:      "chat",
		State:     stores.Running,
		Turn:      0,
		Seq:       ver,
	}, stores.LeaseTTL); err != nil {
		t.Fatal(err)
	}
}

func TestRecoveryBackendAndSweep(t *testing.T) {
	t.Run("recovery.native-definition-drives-recovery", func(t *testing.T) {
		tick, _, expire := sweepClock()
		runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(tick))
		cps := sweepCheckpoints(tick, runs)
		model := &nrrModel{}
		stack := sweepStack(t, runs, cps, model)
		seedSweepCandidate(t, runs, stack.stores.SessionLog, "s1", "r1")
		expire()

		if err := stack.Recover(nrrCtx(), 10); err != nil {
			t.Fatalf("recover: %v", err)
		}
		if model.calls != 1 {
			t.Fatalf("model calls = %d, want the recovered drive", model.calls)
		}
		if st := runState(t, runs, "r1"); st != stores.Finished {
			t.Fatalf("run state = %v, want Finished", st)
		}
	})

	t.Run("recovery.explicit-backend-overrides-native", func(t *testing.T) {
		tick, _, expire := sweepClock()
		runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(tick))
		cps := sweepCheckpoints(tick, runs)
		probe := &backendProbeRuntime{}
		stack := sweepStack(t, runs, cps, &nrrModel{}, WithRecoveryRuntime("chat", probe))
		log := stack.stores.SessionLog
		ver := seedNativeHistory(t, log, "s1", nlUser("go"))
		lease, err := runs.Start(nrrCtx(), stores.Run{
			SessionID: "s1",
			RunID:     "r1",
			Flow:      "chat",
			State:     stores.Running,
			Turn:      1,
			Seq:       ver,
		}, stores.LeaseTTL)
		if err != nil {
			t.Fatal(err)
		}
		env, err := encodeCheckpoint(checkpointEnvelope{
			Run:        types.RunInfo{SessionID: "s1", RunID: "r1", Flow: "chat"},
			Generation: 1,
			State:      runtime.State{Turn: 1, HistoryVersion: ver},
		})
		if err != nil {
			t.Fatal(err)
		}
		tokCtx := types.WithRunInfo(nrrCtx(), types.RunInfo{RunID: "r1"})
		token, err := cps.Put(WithPrincipal(tokCtx, nrrOwner), stores.Checkpoint{
			RunID:      "r1",
			SessionID:  "s1",
			Flow:       "chat",
			Backend:    "native",
			Originator: nrrOwner,
			Data:       env,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := runs.Suspend(nrrCtx(), lease, token); err != nil {
			t.Fatal(err)
		}
		if _, err := runs.Resuming(nrrCtx(), "r1", stores.LeaseTTL); err != nil {
			t.Fatal(err)
		}
		if _, err := cps.Consume(nrrCtx(), token, stores.ResumeInput{}); err != nil {
			t.Fatal(err)
		}
		expire()

		if err := stack.Recover(nrrCtx(), 10); err != nil {
			t.Fatalf("recover: %v", err)
		}
		decode, starts, steps := probe.probe()
		if decode == 0 {
			t.Fatal("decorator did not decode the checkpoint")
		}
		if starts == 0 || steps == 0 {
			t.Fatalf("decorator drive = start %d step %d, want both", starts, steps)
		}
		if st := runState(t, runs, "r1"); st != stores.Finished {
			t.Fatalf("run state = %v, want Finished", st)
		}
	})

	t.Run("recovery.sweep-continues-after-error", func(t *testing.T) {
		tick, bump, expire := sweepClock()
		runs := &reclaimFailingRuns{
			MemoryRuns: stores.NewMemoryRuns(stores.WithMemoryRunClock(tick)),
			fail:       "r1",
			cause:      errSweepReclaim,
		}
		cps := sweepCheckpoints(tick, runs)
		stack := sweepStack(t, runs, cps, &nrrModel{})
		seedSweepCandidate(t, runs, stack.stores.SessionLog, "s1", "r1")
		bump()
		seedSweepCandidate(t, runs, stack.stores.SessionLog, "s2", "r2")
		expire()

		err := stack.Recover(nrrCtx(), 10)
		if !errors.Is(err, errSweepReclaim) {
			t.Fatalf("recover error = %v, want the reclaim cause", err)
		}
		if got := runs.attempts(); len(got) != 2 || got[0] != "r1" || got[1] != "r2" {
			t.Fatalf("reclaim attempts = %v, want r1 then r2", got)
		}
		if st := runState(t, runs, "r2"); st != stores.Finished {
			t.Fatalf("r2 state = %v, want Finished", st)
		}
	})

	t.Run("recovery.reclaim-error-counted", func(t *testing.T) {
		tick, _, expire := sweepClock()
		runs := &reclaimFailingRuns{
			MemoryRuns: stores.NewMemoryRuns(stores.WithMemoryRunClock(tick)),
			fail:       "r1",
			cause:      errSweepReclaim,
		}
		cps := sweepCheckpoints(tick, runs)
		tel := &fakeTelemetry{}
		stack := sweepStack(t, runs, cps, &nrrModel{}, WithTelemetry(tel))
		seedSweepCandidate(t, runs, stack.stores.SessionLog, "s1", "r1")
		expire()

		err := stack.Recover(nrrCtx(), 10)
		if !errors.Is(err, errSweepReclaim) {
			t.Fatalf("recover error = %v, want the reclaim cause", err)
		}
		var failed []countRec
		for _, c := range tel.counts {
			if c.name == metricRecoveryFailed {
				failed = append(failed, c)
			}
		}
		if len(failed) != 1 || failed[0].n != 1 {
			t.Fatalf("counts = %v, want exactly one %s = 1", tel.counts, metricRecoveryFailed)
		}
		rec := &spanRec{attrs: failed[0].attrs}
		if got := tel.attr(t, rec, types.KeyFlow); got.Value != "chat" {
			t.Fatalf("flow attr = %v, want chat", got.Value)
		}
		if got := tel.attr(t, rec, keyRecoveryOp); got.Value != opReclaim {
			t.Fatalf("op attr = %v, want reclaim", got.Value)
		}
	})

	t.Run("recovery.sweep-joins-discovery-failure", func(t *testing.T) {
		tick, _, expire := sweepClock()
		runs := &reclaimFailingRuns{
			MemoryRuns: stores.NewMemoryRuns(stores.WithMemoryRunClock(tick)),
			fail:       "r1",
			cause:      errSweepReclaim,
		}
		cps := &resumeReadyFailingCheckpoints{
			MemoryCheckpoints: sweepCheckpoints(tick, runs),
			cause:             errSweepDiscovery,
		}
		stack := sweepStack(t, runs, cps, &nrrModel{})
		seedSweepCandidate(t, runs, stack.stores.SessionLog, "s1", "r1")
		expire()

		err := stack.Recover(nrrCtx(), 10)
		if !errors.Is(err, errSweepReclaim) || !errors.Is(err, errSweepDiscovery) {
			t.Fatalf("recover error = %v, want both the reclaim and the discovery causes", err)
		}
	})

	t.Run("recovery.sweep-cancellation", func(t *testing.T) {
		tick, bump, expire := sweepClock()
		ctx, cancel := context.WithCancel(nrrCtx())
		defer cancel()
		runs := &reclaimCancellingRuns{
			MemoryRuns: stores.NewMemoryRuns(stores.WithMemoryRunClock(tick)),
			fail:       "r1",
			cause:      errSweepReclaim,
			cancel:     cancel,
		}
		cps := sweepCheckpoints(tick, runs)
		stack := sweepStack(t, runs, cps, &nrrModel{})
		seedSweepCandidate(t, runs, stack.stores.SessionLog, "s1", "r1")
		bump()
		seedSweepCandidate(t, runs, stack.stores.SessionLog, "s2", "r2")
		expire()

		err := stack.Recover(ctx, 10)
		if !errors.Is(err, errSweepReclaim) || !errors.Is(err, context.Canceled) {
			t.Fatalf("recover error = %v, want the reclaim cause and context.Canceled", err)
		}
		if got := runs.attempts(); len(got) != 1 || got[0] != "r1" {
			t.Fatalf("reclaim attempts = %v, want only r1", got)
		}
	})
}
