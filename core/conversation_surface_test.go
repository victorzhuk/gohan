package gohan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// captureDefaultLogger redirects slog.Default into buf for the test's
// duration, so constructor warnings a nil-stack flow emits are observable.
func captureDefaultLogger(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func nilStackRuns() *stores.MemoryRuns {
	return stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(types.RunInfoFrom),
	)
}

// TestDetachedNilStackConstructorWarns pins the detached constructor
// warning on a nil stack: the notifier warning goes through the default
// logger instead of dereferencing the absent stack, and Send fails
// gracefully instead of panicking.
func TestDetachedNilStackConstructorWarns(t *testing.T) {
	buf := captureDefaultLogger(t)
	conv, err := NewConversation(nil, "chat", &convRT{},
		Detached(),
		WithConversationRuns(nilStackRuns()),
		WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
	)
	if err != nil {
		t.Fatalf("new detached conversation with nil stack: %v", err)
	}
	if !strings.Contains(buf.String(), "detached flow has no notifier") {
		t.Fatalf("constructor warning missing, logger recorded %q", buf.String())
	}
	res := collectStream(conv.Send(principalCtx(context.Background()), "sess-nil", userMsg("hi")))
	if res.err == nil {
		t.Fatal("send without a session log completed, want a graceful failure")
	}
}

// TestNilStackSendRunsTurn pins the nil-stack run path: lifecycleOptions
// builds without sandbox handles and the turn drives to completion.
func TestNilStackSendRunsTurn(t *testing.T) {
	rt := &convRT{steps: 1}
	conv, err := NewConversation(nil, "chat", rt,
		WithConversationRuns(nilStackRuns()),
		WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
	)
	if err != nil {
		t.Fatalf("new conversation: %v", err)
	}
	c := conv.(*conversation)
	c.log = stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	res := collectStream(conv.Send(principalCtx(context.Background()), "sess-nil-stack", userMsg("hi")))
	if res.err != nil {
		t.Fatalf("send on nil stack: %v", res.err)
	}
	done, ok := res.evs[len(res.evs)-1].(types.Done)
	if !ok || done.Reason != types.StopCompleted {
		t.Fatalf("last event %T %v, want Done{completed}", res.evs[len(res.evs)-1], res.evs[len(res.evs)-1])
	}
}

// surfaceRuns captures the Run struct every Start carries, so a test can
// assert the session id and mode a run recorded.
type surfaceRuns struct {
	*stores.MemoryRuns
	mu   sync.Mutex
	last stores.Run
}

func (f *surfaceRuns) Start(ctx context.Context, r stores.Run, ttl time.Duration) (stores.Lease, error) {
	l, err := f.MemoryRuns.Start(ctx, r, ttl)
	if err == nil {
		f.mu.Lock()
		f.last = r
		f.mu.Unlock()
	}
	return l, err
}

func (f *surfaceRuns) started() stores.Run {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

// TestShadowContinueKeepsPrimaryFree pins Continue's shadow isolation: the
// run starts on the shadow session in Shadow mode, so the primary session
// keeps no lease and a real Send on it still works.
func TestShadowContinueKeepsPrimaryFree(t *testing.T) {
	owner := types.Principal{Tenant: "t-a", Subject: "u1"}
	ctx := types.WithPrincipal(context.Background(), owner)
	sid := "sess-shadow"
	log := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	if _, err := log.Append(ctx, sid, 0, userMsg("hi")); err != nil {
		t.Fatalf("seed history: %v", err)
	}
	rt := &convRT{entered: make(chan struct{}), gate: make(chan struct{}), steps: 1}
	runs := &surfaceRuns{MemoryRuns: nilStackRuns()}
	stack := &Stack{stores: stores.Stores{SessionLog: log}}
	conv, err := NewConversation(stack, "chat", rt,
		WithConversationRuns(runs),
		WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
	)
	if err != nil {
		t.Fatalf("new conversation: %v", err)
	}
	c := conv.(*conversation)
	c.shadow = true

	resc := make(chan streamResult, 1)
	go func() { resc <- collectStream(c.Continue(ctx, sid)) }()
	<-rt.entered
	if runs.SessionLeaseActive(ctx, sid) {
		t.Error("shadow continue holds the primary session lease")
	}
	close(rt.gate)
	res := <-resc
	if res.err != nil {
		t.Fatalf("continue: %v", res.err)
	}
	if done, ok := res.evs[len(res.evs)-1].(types.Done); !ok || done.Reason != types.StopCompleted {
		t.Fatalf("last event %T %v, want Done{completed}", res.evs[len(res.evs)-1], res.evs[len(res.evs)-1])
	}
	started := runs.started()
	if started.Mode != types.Shadow {
		t.Fatalf("continue recorded mode %v, want shadow", started.Mode)
	}
	if started.SessionID == sid {
		t.Fatal("continue started its run on the primary session id")
	}
	if !strings.HasPrefix(started.SessionID, sid+"/shadow/") {
		t.Fatalf("continue session id %q, want the %s/shadow/ namespace", started.SessionID, sid)
	}
}

// TestActiveRunAnonymousMatchesCancelRefusal pins the principal seam: an
// anonymous caller gets the same ErrNoPrincipal refusal from ActiveRun as
// from Cancel.
func TestActiveRunAnonymousMatchesCancelRefusal(t *testing.T) {
	owner := types.Principal{Tenant: "t-a", Subject: "u1"}
	log := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	if _, err := log.Append(types.WithPrincipal(context.Background(), owner), "sess-anon", 0, userMsg("hi")); err != nil {
		t.Fatalf("seed history: %v", err)
	}
	f := convSetup(t, &convRT{}, log)
	c := f.conv.(*conversation)
	cancelErr := c.Cancel(context.Background(), "sess-anon")
	_, activeErr := c.ActiveRun(context.Background(), "sess-anon")
	if !errors.Is(cancelErr, types.ErrNoPrincipal) {
		t.Fatalf("anonymous cancel: %v, want ErrNoPrincipal", cancelErr)
	}
	if !errors.Is(activeErr, types.ErrNoPrincipal) {
		t.Fatalf("anonymous active-run: %v, want ErrNoPrincipal", activeErr)
	}
}

// rawFinderRuns answers RunForSession with a caller-set row judged on the
// fixture's store clock, standing in for a finder that filters liveness on
// its own clock.
type rawFinderRuns struct {
	*stores.MemoryRuns
	mu  sync.Mutex
	now func() time.Time
	row stores.Run
}

func (f *rawFinderRuns) setRow(r stores.Run) {
	f.mu.Lock()
	f.row = r
	f.mu.Unlock()
}

func (f *rawFinderRuns) RunForSession(_ context.Context, sessionID string) (stores.Run, error) {
	f.mu.Lock()
	r, now := f.row, f.now()
	f.mu.Unlock()
	if !stores.RunActive(r, now) {
		return stores.Run{}, fmt.Errorf("%w: session %s", stores.ErrRunNotFound, sessionID)
	}
	r.SessionID = sessionID
	return r, nil
}

// TestActiveRunFinderJudgesLiveness pins the active check on the finder
// branch: a stored row the lease no longer covers never reports active,
// with or without the local live map naming it.
func TestActiveRunFinderJudgesLiveness(t *testing.T) {
	owner := types.Principal{Tenant: "t-a", Subject: "u1"}
	now := time.Now()
	log := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	if _, err := log.Append(types.WithPrincipal(context.Background(), owner), "sess-finder", 0, userMsg("hi")); err != nil {
		t.Fatalf("seed history: %v", err)
	}
	runs := &rawFinderRuns{
		MemoryRuns: stores.NewMemoryRuns(
			stores.WithMemoryRunClock(func() time.Time { return now }),
			stores.WithMemoryRunInfo(types.RunInfoFrom),
		),
		now: func() time.Time { return now },
	}
	stack := &Stack{stores: stores.Stores{SessionLog: log}}
	conv, err := NewConversation(stack, "chat", &convRT{},
		WithConversationRuns(runs),
		WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
	)
	if err != nil {
		t.Fatalf("new conversation: %v", err)
	}
	c := conv.(*conversation)
	c.track("sess-finder", "run-live")

	t.Run("stale finder entry is not active", func(t *testing.T) {
		runs.setRow(stores.Run{
			RunID:     "run-live",
			State:     stores.Running,
			StartedAt: now.Add(-2 * stores.LeaseTTL),
			Heartbeat: now.Add(-2 * stores.LeaseTTL),
		})
		id, err := c.ActiveRun(types.WithPrincipal(context.Background(), owner), "sess-finder")
		if id != "" {
			t.Fatalf("stale run reported id %q", id)
		}
		if !errors.Is(err, types.ErrRunNotActive) {
			t.Fatalf("stale run: %v, want ErrRunNotActive", err)
		}
	})

	t.Run("live finder entry stays active", func(t *testing.T) {
		runs.setRow(stores.Run{
			RunID:     "run-live",
			State:     stores.Running,
			StartedAt: now,
			Heartbeat: now,
		})
		id, err := c.ActiveRun(types.WithPrincipal(context.Background(), owner), "sess-finder")
		if err != nil {
			t.Fatalf("live run: %v", err)
		}
		if id != "run-live" {
			t.Fatalf("live run id = %q, want run-live", id)
		}
	})
}

// countingFinderRuns counts RunForSession calls over a caller-set row.
type countingFinderRuns struct {
	*rawFinderRuns
	calls atomic.Int32
}

func (f *countingFinderRuns) RunForSession(ctx context.Context, sessionID string) (stores.Run, error) {
	f.calls.Add(1)
	return f.rawFinderRuns.RunForSession(ctx, sessionID)
}

// byIDRuns hides the finder and the lease readers behind the embedded
// interface, leaving ByID as the only liveness witness for a local
// candidate.
type byIDRuns struct {
	stores.Runs
	byIDCalls atomic.Int32
}

func newByIDRuns(now func() time.Time) *byIDRuns {
	return &byIDRuns{Runs: stores.NewMemoryRuns(
		stores.WithMemoryRunClock(now),
		stores.WithMemoryRunInfo(types.RunInfoFrom),
	)}
}

func (b *byIDRuns) mem() *stores.MemoryRuns { return b.Runs.(*stores.MemoryRuns) }

func (b *byIDRuns) ByID(ctx context.Context, runID string) (stores.Run, error) {
	b.byIDCalls.Add(1)
	return b.mem().ByID(ctx, runID)
}

// TestActiveRunTrustsStoreClock pins the finder branch's clock contract:
// one RunForSession call decides, its live result is authoritative over
// the local live map, and a store without the finder answers a local
// candidate through ByID.
func TestActiveRunTrustsStoreClock(t *testing.T) {
	owner := types.Principal{Tenant: "t-a", Subject: "u1"}
	newConv := func(t *testing.T, runs stores.Runs) *conversation {
		t.Helper()
		log := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
		if _, err := log.Append(types.WithPrincipal(context.Background(), owner), "sess-clock", 0, userMsg("hi")); err != nil {
			t.Fatalf("seed history: %v", err)
		}
		stack := &Stack{stores: stores.Stores{SessionLog: log}}
		conv, err := NewConversation(stack, "chat", &convRT{},
			WithConversationRuns(runs),
			WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
		)
		if err != nil {
			t.Fatalf("new conversation: %v", err)
		}
		return conv.(*conversation)
	}
	newFinder := func(now time.Time) *countingFinderRuns {
		return &countingFinderRuns{rawFinderRuns: &rawFinderRuns{
			MemoryRuns: stores.NewMemoryRuns(
				stores.WithMemoryRunClock(func() time.Time { return now }),
				stores.WithMemoryRunInfo(types.RunInfoFrom),
			),
			now: func() time.Time { return now },
		}}
	}

	t.Run("finder live result is authoritative", func(t *testing.T) {
		now := time.Now()
		runs := newFinder(now)
		c := newConv(t, runs)
		c.track("sess-clock", "run-local")
		runs.setRow(stores.Run{RunID: "run-other", State: stores.Running, StartedAt: now, Heartbeat: now})

		id, err := c.ActiveRun(types.WithPrincipal(context.Background(), owner), "sess-clock")
		if err != nil {
			t.Fatalf("live finder run: %v", err)
		}
		if id != "run-other" {
			t.Fatalf("id = %q, want the finder's run-other; the differing local run-local candidate is not accepted", id)
		}
		if n := runs.calls.Load(); n != 1 {
			t.Fatalf("RunForSession calls = %d, want exactly one liveness check", n)
		}
	})

	t.Run("matching local candidate rides the same check", func(t *testing.T) {
		now := time.Now()
		runs := newFinder(now)
		c := newConv(t, runs)
		c.track("sess-clock", "run-live")
		runs.setRow(stores.Run{RunID: "run-live", State: stores.Running, StartedAt: now, Heartbeat: now})

		id, err := c.ActiveRun(types.WithPrincipal(context.Background(), owner), "sess-clock")
		if err != nil {
			t.Fatalf("live finder run: %v", err)
		}
		if id != "run-live" {
			t.Fatalf("id = %q, want run-live", id)
		}
		if n := runs.calls.Load(); n != 1 {
			t.Fatalf("RunForSession calls = %d, want exactly one liveness check", n)
		}
	})

	t.Run("dead finder row refuses a live local candidate", func(t *testing.T) {
		now := time.Now()
		runs := newFinder(now)
		c := newConv(t, runs)
		c.track("sess-clock", "run-live")
		runs.setRow(stores.Run{
			RunID:     "run-live",
			State:     stores.Running,
			StartedAt: now.Add(-2 * stores.LeaseTTL),
			Heartbeat: now.Add(-2 * stores.LeaseTTL),
		})

		id, err := c.ActiveRun(types.WithPrincipal(context.Background(), owner), "sess-clock")
		if id != "" {
			t.Fatalf("stale run reported id %q", id)
		}
		if !errors.Is(err, types.ErrRunNotActive) {
			t.Fatalf("stale run: %v, want ErrRunNotActive", err)
		}
	})

	t.Run("flow.active-run-trusts-store-clock", func(t *testing.T) {
		storeNow := time.Now().Add(-time.Hour)
		runs := &countingFinderRuns{rawFinderRuns: &rawFinderRuns{
			MemoryRuns: stores.NewMemoryRuns(
				stores.WithMemoryRunClock(func() time.Time { return storeNow }),
				stores.WithMemoryRunInfo(types.RunInfoFrom),
			),
			now: func() time.Time { return storeNow },
		}}
		c := newConv(t, runs)
		c.track("sess-clock", "run-local")
		runs.setRow(stores.Run{
			RunID:     "run-store",
			State:     stores.Running,
			StartedAt: storeNow,
			Heartbeat: storeNow,
		})

		id, err := c.ActiveRun(types.WithPrincipal(context.Background(), owner), "sess-clock")
		if err != nil {
			t.Fatalf("store-clock live run: %v", err)
		}
		if id != "run-store" {
			t.Fatalf("id = %q, want the finder's run-store; wall time rejects this heartbeat and the mismatched local run-local is not accepted", id)
		}
		if n := runs.calls.Load(); n != 1 {
			t.Fatalf("RunForSession calls = %d, want exactly one liveness check", n)
		}
	})

	t.Run("store without the finder answers through ByID", func(t *testing.T) {
		now := time.Now()
		runs := newByIDRuns(func() time.Time { return now })
		c := newConv(t, runs)
		ctx := types.WithPrincipal(context.Background(), owner)
		lease, err := runs.mem().Start(ctx, stores.Run{SessionID: "sess-clock", RunID: "run-live", Flow: "chat"}, stores.LeaseTTL)
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		c.track("sess-clock", "run-live")

		id, err := c.ActiveRun(ctx, "sess-clock")
		if err != nil {
			t.Fatalf("live local run: %v", err)
		}
		if id != "run-live" {
			t.Fatalf("id = %q, want run-live", id)
		}
		if runs.byIDCalls.Load() == 0 {
			t.Fatal("local candidate judged without ByID")
		}

		if err := runs.mem().Finish(ctx, lease, stores.Finished, nil, ""); err != nil {
			t.Fatalf("finish: %v", err)
		}
		id, err = c.ActiveRun(ctx, "sess-clock")
		if id != "" || !errors.Is(err, types.ErrRunNotActive) {
			t.Fatalf("finished run = (%q, %v), want ErrRunNotActive with no id", id, err)
		}
	})
}

// leaseProbe keeps the lease alive forever and counts every poll. The
// embedded interface cannot promote MemoryRuns' SessionLease probe, so
// the wait rides the legacy bool holder.
type leaseProbe struct {
	stores.Runs
	calls atomic.Int32
}

func newLeaseProbe() *leaseProbe {
	return &leaseProbe{Runs: stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now))}
}

func (p *leaseProbe) SessionLeaseActive(context.Context, string) bool {
	p.calls.Add(1)
	return true
}

// TestWaitLeaseDropStopsOnContextCancel pins the bounded wait: a cancelled
// caller returns before the first poll instead of spinning out the lease
// TTL.
func TestWaitLeaseDropStopsOnContextCancel(t *testing.T) {
	p := newLeaseProbe()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if err := waitLeaseDrop(ctx, p, "sess-wait"); err != nil {
		t.Fatalf("waitLeaseDrop = %v, want a caller cancellation without an inspection error", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("waitLeaseDrop took %v after cancel, want an immediate return", elapsed)
	}
	if n := p.calls.Load(); n != 0 {
		t.Fatalf("polled %d times after cancel, want no poll on an already-cancelled caller", n)
	}
}

// prepFailRT suspends once with an async-tool ask, then finishes.
type prepFailRT struct{ stepped int }

func (r *prepFailRT) Name() string                         { return "prep.test" }
func (r *prepFailRT) Granularity() runtime.StepGranularity { return runtime.GranularityTurn }

func (r *prepFailRT) Start(context.Context, runtime.AgentRun) (runtime.State, error) {
	return runtime.State{}, nil
}

func (r *prepFailRT) Step(_ context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
	r.stepped++
	if r.stepped == 1 {
		pending := runtime.State{
			Pending: []types.ToolUse{{ID: "call-1", Name: "book", Args: json.RawMessage(`{}`)}},
		}
		return pending, nil, runtime.Continue, &types.SuspendError{Reason: types.AwaitingTool, Payload: "job-1"}
	}
	return st, nil, runtime.DoneStatus, nil
}

// failingAppendLog passes loads through and fails every append, so the
// resume's decision append fails during preparation.
type failingAppendLog struct {
	*stores.MemorySessionLog
	appendErr error
}

func (l *failingAppendLog) Append(context.Context, string, int64, ...types.Message) (int64, error) {
	return 0, l.appendErr
}

// prepRuns maps session ids to the run ids their starts minted.
type prepRuns struct {
	*stores.MemoryRuns
	mu     sync.Mutex
	bySess map[string]string
}

func (f *prepRuns) Start(ctx context.Context, r stores.Run, ttl time.Duration) (stores.Lease, error) {
	l, err := f.MemoryRuns.Start(ctx, r, ttl)
	if err == nil {
		f.mu.Lock()
		if f.bySess == nil {
			f.bySess = map[string]string{}
		}
		f.bySess[r.SessionID] = r.RunID
		f.mu.Unlock()
	}
	return l, err
}

func (f *prepRuns) runFor(sessionID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bySess[sessionID]
}

// TestResumePrepFailureRecordsStopFailed pins the durable failure record:
// a preparation failure past the resume lease finishes the run Failed with
// the StopFailed reason instead of an unexplained close.
func TestResumePrepFailureRecordsStopFailed(t *testing.T) {
	owner := types.Principal{Tenant: "t-a", Subject: "u1"}
	op := types.Principal{
		Tenant:  "t-a",
		Subject: "op",
		Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite},
	}
	sid := "sess-prep"
	log := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	if _, err := log.Append(types.WithPrincipal(context.Background(), owner), sid, 0, userMsg("hi")); err != nil {
		t.Fatalf("seed history: %v", err)
	}
	cps := stores.NewMemoryCheckpoints()
	runs := &prepRuns{MemoryRuns: stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(types.RunInfoFrom),
	)}
	stack := &Stack{stores: stores.Stores{SessionLog: log}}
	conv, err := NewConversation(stack, "chat", &prepFailRT{},
		WithConversationRuns(runs),
		WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
		WithConversationCheckpoints(cps),
	)
	if err != nil {
		t.Fatalf("new conversation: %v", err)
	}
	var token types.ResumeToken
	for ev, err := range conv.Send(types.WithPrincipal(context.Background(), owner), sid, userMsg("go")) {
		if err != nil {
			t.Fatalf("send: %v", err)
		}
		if s, ok := ev.(types.Suspended); ok {
			token = s.Token
		}
	}
	if token == "" {
		t.Fatal("send produced no suspension")
	}
	runID := runs.runFor(sid)
	if runID == "" {
		t.Fatal("no run id recorded for the send")
	}

	failLog := &failingAppendLog{MemorySessionLog: log, appendErr: errors.New("log unavailable")}
	resumeStack := &Stack{stores: stores.Stores{SessionLog: failLog}}
	resumeConv, err := NewConversation(resumeStack, "chat", &prepFailRT{},
		WithConversationRuns(runs),
		WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
		WithConversationCheckpoints(cps),
	)
	if err != nil {
		t.Fatalf("new resume conversation: %v", err)
	}
	var resumeErr error
	for ev, err := range resumeConv.Resume(types.WithPrincipal(context.Background(), op), token, Deliver(json.RawMessage(`{"ok":true}`))) {
		if err != nil {
			resumeErr = err
			break
		}
		_ = ev
	}
	if resumeErr == nil {
		t.Fatal("resume over a failing log completed, want a preparation failure")
	}
	row, err := runs.ByID(context.Background(), runID)
	if err != nil {
		t.Fatalf("by id: %v", err)
	}
	if row.State != stores.Failed {
		t.Fatalf("run state = %v, want failed", row.State)
	}
	notices, err := runs.Notices(context.Background(), 10)
	if err != nil {
		t.Fatalf("notices: %v", err)
	}
	for _, n := range notices {
		if n.RunID == runID && n.Kind == types.NoticeFailed && n.Reason == string(types.StopFailed) {
			return
		}
	}
	t.Fatalf("no failed notice with reason %q for run %s in %d notices", types.StopFailed, runID, len(notices))
}
