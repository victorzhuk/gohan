package gohan

import (
	"context"
	"errors"
	"iter"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/limit"
)

// nativeRecoverFixture builds a recovery fixture over a resolved native
// flow: the re-drive derives the native runtime, so the recovered turn
// charges the ledger and limits a live run charges.
type nativeRecoverFixture struct {
	stack *Stack
	gen   types.ModelFunc
	runs  *stores.MemoryRuns
	cps   *stores.MemoryCheckpoints
	log   stores.SessionLog
	jnl   stores.Journal
	now   time.Time
}

func (f *nativeRecoverFixture) reaperCtx() context.Context {
	return WithPrincipal(context.Background(), types.Principal{
		Subject: "reaper",
		Tenant:  "t1",
		Scopes:  []string{types.ScopeSessionRead},
	})
}

func (f *nativeRecoverFixture) expire() { f.now = f.now.Add(2 * stores.LeaseTTL) }

func newNativeRecoverFixture(t *testing.T, gen types.ModelFunc) *nativeRecoverFixture {
	t.Helper()
	f := &nativeRecoverFixture{now: time.Unix(0, 0), gen: gen}
	tick := func() time.Time { return f.now }
	f.runs = stores.NewMemoryRuns(stores.WithMemoryRunClock(tick))
	f.cps = stores.NewMemoryCheckpoints(
		stores.WithMemoryCheckpointClock(tick),
		stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
		stores.WithMemoryCheckpointRuns(f.runs),
	)
	f.log = stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	f.jnl = stores.NewMemoryJournal(stores.WithMemoryJournalClock(tick))
	return f
}

// build resolves the stack over the fixture stores; extra options arrive
// after the base wiring, so a replacement Runs store or lifecycle seam
// overrides it.
func (f *nativeRecoverFixture) build(t *testing.T, extra ...Option) {
	t.Helper()
	pure := func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
		var msgs []types.Message
		msgs = append(msgs, in.History...)
		msgs = append(msgs, in.Input...)
		return types.ModelRequest{Messages: msgs}, nil
	}
	opts := append([]Option{
		WithStores(stores.Stores{SessionLog: f.log, Runs: f.runs, Checkpoints: f.cps, Journal: f.jnl, Notes: stores.NewMemoryNotes()}),
		WithModels(&funcModel{fn: f.gen}),
		WithNativeAgent(NativeSpec{
			Request:      FlowRequest{Name: "chat"},
			Profile:      "native",
			Tools:        []types.Tool{noopTool{}},
			Assemble:     pure,
			Preview:      pure,
			MemoryPolicy: stores.MemoryPolicy{MaxEntries: 4},
		}),
		WithLimits("chat", testRunLimits),
		WithModelMiddleware(limit.Limits(testRunLimits, types.Pricing{})),
	}, extra...)
	st, err := testBuild(opts...)
	if err != nil {
		t.Fatal(err)
	}
	f.stack = st
}

func doneModel(text string) types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{Kind: types.DeltaText, Delta: text}, nil)
			yield(types.ModelChunk{Finish: types.FinishStop}, nil)
		}
	}
}

// recordingConsolidator records the RunInfo the Done consolidation
// receives and the session history the wiring loads.
type recordingConsolidator struct {
	wire    ConsolidationWiring
	mu      sync.Mutex
	runs    int
	info    types.RunInfo
	msgs    int
	loadErr error
}

func (r *recordingConsolidator) Run(ctx context.Context, ri types.RunInfo) error {
	r.mu.Lock()
	r.runs++
	r.info = ri
	r.mu.Unlock()
	h, err := r.wire.Sessions.Load(ctx, ri.SessionID)
	if err != nil {
		r.mu.Lock()
		r.loadErr = err
		r.mu.Unlock()
		return nil
	}
	r.mu.Lock()
	r.msgs = len(h.Messages)
	r.mu.Unlock()
	return nil
}

func (r *recordingConsolidator) state() (int, types.RunInfo, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runs, r.info, r.msgs
}

// recordingEvaluator records the completion the terminal evaluation seam
// receives and the history its loader serves.
type recordingEvaluator struct {
	mu    sync.Mutex
	evals int
	msgs  int
}

func (e *recordingEvaluator) Evaluate(ctx context.Context, c RunCompletion) error {
	e.mu.Lock()
	e.evals++
	e.mu.Unlock()
	if c.History == nil {
		return nil
	}
	h, err := c.History(ctx)
	if err != nil {
		return nil
	}
	e.mu.Lock()
	e.msgs = len(h.Messages)
	e.mu.Unlock()
	return nil
}

func (e *recordingEvaluator) state() (int, int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.evals, e.msgs
}

// endpointRuns records the notice endpoint each terminal write carries.
type endpointRuns struct {
	*stores.MemoryRuns
	mu       sync.Mutex
	calls    int
	endpoint string
}

func (r *endpointRuns) FinishWithEndpoint(ctx context.Context, l stores.Lease, state stores.RunState, uncertain []types.CallKey, resultRef string, reason types.StopReason, endpoint string) error {
	r.mu.Lock()
	r.calls++
	r.endpoint = endpoint
	r.mu.Unlock()
	return r.MemoryRuns.FinishWithEndpoint(ctx, l, state, uncertain, resultRef, reason, endpoint)
}

// TestRecoveredRunCarriesCheckpointBudget pins driver-1: the recovered
// native drive continues under the budget its checkpoint holds. The
// model stalls past the inherited wall clock, so the re-drive ends with
// the MaxWallClock refusal, and the ledger still starts from the
// checkpointed cost.
func TestRecoveredRunCarriesCheckpointBudget(t *testing.T) {
	u1 := types.Principal{Subject: "u1", Tenant: "t1"}
	observed := make(chan types.RunBudget, 4)
	costs := make(chan float64, 4)
	gen := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			if b, ok := types.RunBudgetFrom(ctx); ok {
				observed <- b
			}
			if st, ok := chains.LimitsStateFrom(ctx); ok {
				costs <- st.TreeCost()
			}
			time.Sleep(300 * time.Millisecond)
			yield(types.ModelChunk{Finish: types.FinishStop}, nil)
		}
	}
	f := newNativeRecoverFixture(t, gen)
	f.build(t)
	if _, err := f.log.Append(WithPrincipal(t.Context(), u1), "s1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "go"}}}); err != nil {
		t.Fatal(err)
	}
	lease, err := f.runs.Start(t.Context(), stores.Run{SessionID: "s1", RunID: "r1", Flow: "chat", Cost: 0.25, State: stores.Running}, stores.LeaseTTL)
	if err != nil {
		t.Fatal(err)
	}
	nrt := runtime.NewNative()
	phase, err := nrt.Start(t.Context(), runtime.AgentRun{})
	if err != nil {
		t.Fatal(err)
	}
	env := checkpointEnvelope{
		Run:        types.RunInfo{Flow: "chat", SessionID: "s1", RunID: "r1", Principal: u1},
		Generation: 1,
		State:      runtime.State{Turn: 1, HistoryVersion: 1, Backend: phase.Backend},
		Budget:     &envelopeBudget{WallClock: 100 * time.Millisecond, Cost: 0.5, Depth: 1},
	}
	data, err := encodeCheckpoint(env)
	if err != nil {
		t.Fatal(err)
	}
	tokCtx := types.WithRunInfo(WithPrincipal(t.Context(), u1), types.RunInfo{SessionID: "s1", RunID: "r1", Flow: "chat"})
	token, err := f.cps.Put(tokCtx, stores.Checkpoint{
		RunID:          "r1",
		SchemaVersion:  stores.CurrentSchemaVersion,
		SessionID:      "s1",
		Flow:           "chat",
		Backend:        nrt.Name(),
		BackendVersion: resumeBackendVersion(nrt),
		Originator:     u1,
		Data:           data,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.runs.Suspend(t.Context(), lease, token); err != nil {
		t.Fatal(err)
	}
	// The client consumed the token before its pod died: the consumed
	// pass re-drives the run from the checkpoint.
	if _, err := f.cps.Consume(t.Context(), token, stores.ResumeInput{}); err != nil {
		t.Fatal(err)
	}

	err = f.stack.Recover(f.reaperCtx(), 10)
	var limitErr *types.LimitExceededError
	if !errors.As(err, &limitErr) || limitErr.Limit != "MaxWallClock" {
		t.Fatalf("recover error = %v, want a MaxWallClock refusal", err)
	}
	select {
	case b := <-observed:
		want := types.RunBudget{WallClock: 100 * time.Millisecond, Cost: 0.5, Depth: 1}
		if b != want {
			t.Fatalf("model saw budget %+v, want %+v", b, want)
		}
	default:
		t.Fatal("the model never saw the checkpoint budget")
	}
	select {
	case c := <-costs:
		if c < 0.25 || c > 0.2501 {
			t.Fatalf("ledger cost = %v, want the checkpointed 0.25", c)
		}
	default:
		t.Fatal("the model never saw the run ledger")
	}
	final, err := f.runs.ByID(t.Context(), "r1")
	if err != nil {
		t.Fatal(err)
	}
	if final.State != stores.Failed {
		t.Fatalf("run state = %v, want Failed", final.State)
	}
}

// TestRecoveredRunLifecycleWiring pins driver-2 and driver-4: a recovered
// run gets the lifecycle wiring a live run gets — consolidation, terminal
// evaluation over the session history, the session index, the notice
// endpoint and the run's mode.
func TestRecoveredRunLifecycleWiring(t *testing.T) {
	u1 := types.Principal{Subject: "u1", Tenant: "t1"}
	var rec *recordingConsolidator
	ev := &recordingEvaluator{}
	f := newNativeRecoverFixture(t, doneModel("done"))
	if _, err := f.log.Append(WithPrincipal(t.Context(), u1), "s1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "go"}}}); err != nil {
		t.Fatal(err)
	}
	runs := &endpointRuns{MemoryRuns: f.runs}
	f.build(t,
		WithStores(stores.Stores{SessionLog: f.log, Runs: runs, Checkpoints: f.cps, Journal: f.jnl, Notes: stores.NewMemoryNotes()}),
		WithConsolidator(func(w ConsolidationWiring) MemoryConsolidator {
			rec = &recordingConsolidator{wire: w}
			return rec
		}),
		WithRunEvaluator(ev),
	)
	if _, err := runs.Start(t.Context(), stores.Run{
		SessionID: "s1", RunID: "r1", Flow: "chat", State: stores.Running,
		NoticeEndpoint: "https://notify.example/hook", Mode: types.Primary,
	}, stores.LeaseTTL); err != nil {
		t.Fatal(err)
	}
	f.expire()

	if err := f.stack.Recover(f.reaperCtx(), 10); err != nil {
		t.Fatalf("recover: %v", err)
	}
	runs.mu.Lock()
	gotCalls, gotEndpoint := runs.calls, runs.endpoint
	runs.mu.Unlock()
	if gotCalls != 1 || gotEndpoint != "https://notify.example/hook" {
		t.Fatalf("terminal writes = %d endpoint = %q, want 1 write carrying the run's notice endpoint", gotCalls, gotEndpoint)
	}
	consRuns, consInfo, consMsgs := rec.state()
	if consRuns != 1 {
		t.Fatalf("consolidations = %d, want 1", consRuns)
	}
	if consInfo.Mode != types.Primary || consInfo.SessionID != "s1" {
		t.Fatalf("consolidation RunInfo = %+v, want the recovered run's identity", consInfo)
	}
	if consMsgs < 2 {
		t.Fatalf("consolidation saw %d history messages, want the recovered turn appended", consMsgs)
	}
	evRuns, evMsgs := ev.state()
	if evRuns != 1 {
		t.Fatalf("evaluations = %d, want 1", evRuns)
	}
	if evMsgs < 2 {
		t.Fatalf("evaluation saw %d history messages, want the session history", evMsgs)
	}
	h, err := f.log.Load(f.reaperCtx(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	if h.Version < 2 {
		t.Fatalf("session version = %d, want the recovered drive appended", h.Version)
	}
	final, err := f.runs.ByID(t.Context(), "r1")
	if err != nil {
		t.Fatal(err)
	}
	if final.State != stores.Finished {
		t.Fatalf("run state = %v, want Finished", final.State)
	}
}

// noFinderRuns hides MemoryRuns' SessionRunFinder, standing in for a runs
// store that cannot name a session's run. It keeps the token-fenced resume
// surface and the lease holder the resume path narrows to.
type noFinderRuns struct {
	stores.Runs
	stores.CheckpointRuns
	stores.SessionLeaseHolder
	mu        sync.Mutex
	signalRun string
	signal    stores.Signal
	signalled chan struct{}
}

func (r *noFinderRuns) Signal(ctx context.Context, runID string, s stores.Signal) error {
	err := r.Runs.Signal(ctx, runID, s)
	r.mu.Lock()
	r.signalRun, r.signal = runID, s
	r.mu.Unlock()
	select {
	case <-r.signalled:
	default:
		close(r.signalled)
	}
	return err
}

// TestResumeTracksRunForCancel pins driver-3: a resumed run is tracked the
// way a sent run is, so Cancel reaches it on a runs store that cannot name
// a session's run, and the live entry clears when the drive ends.
func TestResumeTracksRunForCancel(t *testing.T) {
	h := newAuthHarness(t)
	token := h.token(t, 1)
	entered := make(chan struct{})
	release := make(chan struct{})
	h.rt.steps = []func(ctx context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error){
		func(ctx context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
			close(entered)
			<-release
			return st, nil, runtime.DoneStatus, nil
		},
	}
	wrapped := &noFinderRuns{
		Runs:               h.runs,
		CheckpointRuns:     h.runs,
		SessionLeaseHolder: h.runs,
		signalled:          make(chan struct{}),
	}
	conv := h.conv(t, &authPolicySource{}, &resumeCreds{})
	conv.(*conversation).runs = wrapped

	done := make(chan streamResult, 1)
	go func() {
		done <- collectStream(conv.Resume(types.WithPrincipal(context.Background(), authOp), token, Approve()))
	}()
	<-entered
	cancelErr := make(chan error, 1)
	go func() {
		cancelErr <- conv.Cancel(types.WithPrincipal(context.Background(), authOwner), "s1")
	}()
	select {
	case <-wrapped.signalled:
	case <-time.After(5 * time.Second):
		t.Fatal("Cancel never reached the resumed run")
	}
	wrapped.mu.Lock()
	runID, kind := wrapped.signalRun, wrapped.signal.Kind
	wrapped.mu.Unlock()
	if runID != "run-1" || kind != stores.SignalCancel {
		t.Fatalf("signal = %s/%v, want run-1/%v", runID, kind, stores.SignalCancel)
	}
	close(release)
	res := <-done
	if res.err != nil {
		t.Fatalf("resume: %v", res.err)
	}
	if err := <-cancelErr; err != nil {
		t.Fatalf("cancel: %v", err)
	}
	c := conv.(*conversation)
	c.mu.Lock()
	_, tracked := c.live["s1"]
	c.mu.Unlock()
	if tracked {
		t.Fatal("the resumed run stayed tracked after its drive ended")
	}
}
