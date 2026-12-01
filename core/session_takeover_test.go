package gohan

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// takeoverRT is a scripted runtime whose single Step blocks on a gate
// channel; every wait yields on a channel so synctest keeps working.
type takeoverRT struct {
	gate    chan struct{}
	entered chan struct{}
	once    sync.Once
	mu      sync.Mutex
	calls   int
}

func (r *takeoverRT) Name() string                         { return "takeover.test" }
func (r *takeoverRT) Granularity() runtime.StepGranularity { return runtime.GranularityTurn }

func (r *takeoverRT) Start(context.Context, runtime.AgentRun) (runtime.State, error) {
	return runtime.State{}, nil
}

func (r *takeoverRT) Step(_ context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
	if r.entered != nil {
		r.once.Do(func() { close(r.entered) })
	}
	if r.gate != nil {
		<-r.gate
	}
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	return st, nil, runtime.DoneStatus, nil
}

func (r *takeoverRT) modelCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

// takeoverLog serves history from the memory log and records control
// reads and writes.
type takeoverLog struct {
	*stores.MemorySessionLog
	mu      sync.Mutex
	control stores.SessionControl
	sets    []stores.SessionControl
}

func (l *takeoverLog) Control(context.Context, string) (stores.SessionControl, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.control, nil
}

func (l *takeoverLog) SetControl(_ context.Context, _ string, c stores.SessionControl) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.control = c
	l.sets = append(l.sets, c)
	return nil
}

func (l *takeoverLog) controlSets() []stores.SessionControl {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]stores.SessionControl(nil), l.sets...)
}

// takeoverExpirer records the tokens takeover resolved.
type takeoverExpirer struct {
	mu     sync.Mutex
	tokens []types.ResumeToken
}

func (e *takeoverExpirer) Expire(t types.ResumeToken) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tokens = append(e.tokens, t)
	return true
}

func (e *takeoverExpirer) expired() []types.ResumeToken {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]types.ResumeToken(nil), e.tokens...)
}

// controlReaderOnlyLog hides the control write of the wrapped log, so a
// SessionControlWriter assertion on it fails.
type controlReaderOnlyLog struct {
	stores.SessionLog
}

func (l controlReaderOnlyLog) Control(context.Context, string) (stores.SessionControl, error) {
	return stores.ControlAgent, nil
}

// controlWriterOnlyLog hides the control read of the wrapped log, so a
// SessionControlReader assertion on it fails.
type controlWriterOnlyLog struct {
	stores.SessionLog
}

func (l controlWriterOnlyLog) SetControl(context.Context, string, stores.SessionControl) error {
	return nil
}

type takeoverFixture struct {
	conv    *conversation
	rt      *takeoverRT
	log     *takeoverLog
	runs    *stores.MemoryRuns
	expirer *takeoverExpirer
	audit   *stores.MemoryAuditLog
}

func takeoverSetup(t *testing.T, rt *takeoverRT, log *takeoverLog) *takeoverFixture {
	t.Helper()
	runs := stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
			p, ok := types.PrincipalFrom(ctx)
			return types.RunInfo{Principal: p}, ok
		}),
	)
	return takeoverSetupWithRuns(t, rt, log, runs)
}

// takeoverSetupWithRuns binds a caller-supplied runs store, so the lease
// wait can be observed through a probe-recording wrapper.
func takeoverSetupWithRuns(t *testing.T, rt *takeoverRT, log *takeoverLog, runs stores.Runs) *takeoverFixture {
	t.Helper()
	stack, err := testBuild()
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	stack.stores = stores.Stores{SessionLog: log}
	expirer := &takeoverExpirer{}
	audit := stores.NewMemoryAuditLog()
	conv, err := NewConversation(stack, "chat", rt,
		WithConversationRuns(runs),
		WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
	)
	if err != nil {
		t.Fatalf("new conversation: %v", err)
	}
	c, ok := conv.(*conversation)
	if !ok {
		t.Fatalf("NewConversation returned %T, want *conversation", conv)
	}
	f := &takeoverFixture{conv: c, rt: rt, log: log, expirer: expirer, audit: audit}
	if mem, ok := runs.(*stores.MemoryRuns); ok {
		f.runs = mem
	}
	return f
}

var takeoverOperator = types.Principal{
	Tenant:  "t-a",
	Subject: "op-1",
	Scopes:  []string{types.ScopeSessionControl},
}

// seedSession creates the session row the takeover scope check requires
// before any store write.
func seedSession(t *testing.T, f *takeoverFixture, sid string) {
	t.Helper()
	ctx := principalCtx(context.Background())
	if _, err := f.log.Append(ctx, sid, 0, userMsg("seed")); err != nil {
		t.Fatalf("seed session: %v", err)
	}
}

func takeoverCtx(ctx context.Context, f *takeoverFixture) context.Context {
	ctx = WithDecisionAudit(ctx, f.audit)
	return WithApprovalExpiry(ctx, f.expirer)
}

func auditKinds(t *testing.T, f *takeoverFixture) []stores.AuditKind {
	t.Helper()
	var kinds []stores.AuditKind
	for r, err := range f.audit.Read(context.Background(), "sess-t") {
		if err != nil {
			t.Fatalf("audit read: %v", err)
		}
		kinds = append(kinds, r.Kind)
	}
	return kinds
}

func TestSessionTakeover(t *testing.T) {
	t.Run("flow.takeover-pauses-agent", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sid := "sess-t"
			rt := &takeoverRT{gate: make(chan struct{}), entered: make(chan struct{})}
			f := takeoverSetup(t, rt, &takeoverLog{MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))})
			ctx := takeoverCtx(principalCtx(context.Background()), f)

			streamDone := make(chan streamResult, 1)
			go func() {
				streamDone <- collectStream(f.conv.Send(ctx, sid, userMsg("run long")))
			}()
			<-rt.entered

			taken := make(chan error, 1)
			go func() {
				taken <- f.conv.TakeOver(ctx, sid, "tok-1", takeoverOperator)
			}()
			synctest.Wait()
			close(rt.gate)

			if err := <-taken; err != nil {
				t.Fatalf("TakeOver: %v", err)
			}
			res := <-streamDone
			if res.err != nil {
				t.Fatalf("stream: %v", res.err)
			}
			last := res.evs[len(res.evs)-1]
			done, ok := last.(types.Done)
			if !ok {
				t.Fatalf("last event %T, want Done", last)
			}
			if done.Reason != types.StopCancelled {
				t.Fatalf("reason = %q, want cancelled", done.Reason)
			}
			if ctrl, _ := f.log.Control(context.Background(), sid); ctrl != stores.ControlHuman {
				t.Fatalf("control = %v, want ControlHuman", ctrl)
			}
			if got := f.expirer.expired(); len(got) != 1 || got[0] != "tok-1" {
				t.Fatalf("expired = %v, want [tok-1]", got)
			}
			if f.runs.SessionLeaseActive(context.Background(), sid) {
				t.Fatal("run lease still live after takeover")
			}
		})
	})

	t.Run("flow.operator-send-origin", func(t *testing.T) {
		sid := "sess-t"
		rt := &takeoverRT{}
		f := takeoverSetup(t, rt, &takeoverLog{MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))})
		seedSession(t, f, sid)
		ctx := takeoverCtx(principalCtx(context.Background()), f)

		ev, err := f.conv.OperatorSend(ctx, sid, takeoverOperator, userMsg("try the other region"))
		if err != nil {
			t.Fatalf("OperatorSend: %v", err)
		}
		am, ok := ev.(types.AssistantMessage)
		if !ok {
			t.Fatalf("event %T, want AssistantMessage", ev)
		}
		if !am.Operator || am.Message.Role != types.RoleAssistant {
			t.Fatalf("operator=%v role=%q, want true assistant", am.Operator, am.Message.Role)
		}
		txt, ok := am.Message.Blocks[0].(types.Text)
		if !ok || txt.Origin != (types.Origin{Kind: types.OriginOperator, Name: "op-1"}) {
			t.Fatalf("block origin = %v, want OriginOperator{op-1}", am.Message.Blocks[0])
		}
		if n := rt.modelCalls(); n != 0 {
			t.Fatalf("model calls = %d, want 0", n)
		}
		h, err := f.log.Load(ctx, sid)
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if last := h.Messages[len(h.Messages)-1]; last.Role != types.RoleAssistant {
			t.Fatalf("recorded role = %q, want assistant", last.Role)
		}
	})

	t.Run("pending token expires on takeover", func(t *testing.T) {
		sid := "sess-t"
		rt := &takeoverRT{}
		f := takeoverSetup(t, rt, &takeoverLog{MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))})
		seedSession(t, f, sid)
		ctx := takeoverCtx(principalCtx(context.Background()), f)

		if err := f.conv.TakeOver(ctx, sid, "tok-9", takeoverOperator); err != nil {
			t.Fatalf("TakeOver: %v", err)
		}
		if got := f.expirer.expired(); len(got) != 1 || got[0] != "tok-9" {
			t.Fatalf("expired = %v, want [tok-9]", got)
		}
		if got := f.log.controlSets(); len(got) != 1 || got[0] != stores.ControlHuman {
			t.Fatalf("control sets = %v, want [ControlHuman]", got)
		}
	})

	t.Run("transition is audited", func(t *testing.T) {
		sid := "sess-t"
		rt := &takeoverRT{}
		f := takeoverSetup(t, rt, &takeoverLog{MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))})
		seedSession(t, f, sid)
		ctx := takeoverCtx(principalCtx(context.Background()), f)

		if err := f.conv.TakeOver(ctx, sid, "", takeoverOperator); err != nil {
			t.Fatalf("TakeOver: %v", err)
		}
		if err := f.conv.HandBack(ctx, sid, takeoverOperator); err != nil {
			t.Fatalf("HandBack: %v", err)
		}
		kinds := auditKinds(t, f)
		if len(kinds) != 2 || kinds[0] != auditHandoffAccepted || kinds[1] != auditHandback {
			t.Fatalf("audit kinds = %v, want [handoff_accepted handback]", kinds)
		}
		if got := f.log.controlSets(); len(got) != 2 || got[0] != stores.ControlHuman || got[1] != stores.ControlAgent {
			t.Fatalf("control sets = %v, want [ControlHuman ControlAgent]", got)
		}
		var approved []string
		for r, err := range f.audit.Read(context.Background(), sid) {
			if err != nil {
				t.Fatalf("audit read: %v", err)
			}
			approved = append(approved, r.Approver)
		}
		if len(approved) != 2 || approved[0] != "op-1" || approved[1] != "op-1" {
			t.Fatalf("approvers = %v, want [op-1 op-1]", approved)
		}
	})

	t.Run("an operator send issues no model call", func(t *testing.T) {
		sid := "sess-t"
		rt := &takeoverRT{}
		f := takeoverSetup(t, rt, &takeoverLog{MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))})
		seedSession(t, f, sid)
		ctx := takeoverCtx(principalCtx(context.Background()), f)

		for i := range 3 {
			if _, err := f.conv.OperatorSend(ctx, sid, takeoverOperator, userMsg("note")); err != nil {
				t.Fatalf("OperatorSend %d: %v", i, err)
			}
		}
		if n := rt.modelCalls(); n != 0 {
			t.Fatalf("model calls = %d, want 0", n)
		}
	})
}

// seamExpirer is a tiny stateful expirer: the seeded token counts as
// pending until Expire removes it, so a refused takeover can assert the
// token stayed pending.
type seamExpirer struct {
	pending map[string]bool
	expired []types.ResumeToken
}

func (e *seamExpirer) Expire(t types.ResumeToken) bool {
	delete(e.pending, string(t))
	e.expired = append(e.expired, t)
	return true
}

// TestTakeOverWithoutControlSeam pins the takeover precondition: a log
// missing either control port refuses TakeOver before any effect — the
// pending token stays pending, with no expiry, cancel signal or control
// write behind it.
func TestTakeOverWithoutControlSeam(t *testing.T) {
	for _, tc := range []struct {
		name string
		wrap func(*takeoverLog) stores.SessionLog
		want error
	}{
		{"writer-absent", func(l *takeoverLog) stores.SessionLog { return controlReaderOnlyLog{SessionLog: l} }, errControlWriterMissing},
		{"reader-absent", func(l *takeoverLog) stores.SessionLog { return controlWriterOnlyLog{SessionLog: l} }, errControlReaderMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				sid := "sess-t"
				rt := &takeoverRT{gate: make(chan struct{}), entered: make(chan struct{})}
				probe := newCancelProbe()
				f := takeoverSetupWithRuns(t, rt, &takeoverLog{MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))}, probe)
				f.conv.log = tc.wrap(f.log)
				seedSession(t, f, sid)
				exp := &seamExpirer{pending: map[string]bool{"tok-1": true}}
				ctx := WithApprovalExpiry(principalCtx(context.Background()), exp)

				streamDone := make(chan streamResult, 1)
				go func() { streamDone <- collectStream(f.conv.Send(ctx, sid, userMsg("run long"))) }()
				<-rt.entered

				if err := f.conv.TakeOver(ctx, sid, "tok-1", takeoverOperator); !errors.Is(err, tc.want) {
					t.Fatalf("TakeOver = %v, want %v", err, tc.want)
				}
				if !exp.pending["tok-1"] {
					t.Fatal("token tok-1 no longer pending after the refused takeover")
				}
				if n := len(exp.expired); n != 0 {
					t.Fatalf("expiry calls = %d, want none", n)
				}
				if n := len(probe.cancelSignals()); n != 0 {
					t.Fatalf("cancel signals = %d, want none", n)
				}
				if got := f.log.controlSets(); len(got) != 0 {
					t.Fatalf("control writes = %v, want none", got)
				}

				close(rt.gate)
				if res := <-streamDone; res.err != nil {
					t.Fatalf("send: %v", res.err)
				}
			})
		})
	}
}

// TestTakeOverLeaseInspection pins the takeover wait's lease-inspection
// (stores.lease-status-unavailable-refuses): a probe error propagates
// after one signal while the expiry, control and audit effects stand, and
// a store with neither lease reader ends the takeover without polling.
func TestTakeOverLeaseInspection(t *testing.T) {
	t.Run("probe error propagates without undoing effects", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sid := "sess-t"
			rt := &takeoverRT{gate: make(chan struct{}), entered: make(chan struct{})}
			log := &takeoverLog{MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))}
			probe := newCancelProbe()
			probeErr := errors.New("gohan: lease inspection failed")
			probe.leaseErr = probeErr
			f := takeoverSetupWithRuns(t, rt, log, probe)
			ctx := takeoverCtx(principalCtx(context.Background()), f)

			streamDone := make(chan streamResult, 1)
			go func() { streamDone <- collectStream(f.conv.Send(ctx, sid, userMsg("run long"))) }()
			<-rt.entered

			taken := make(chan error, 1)
			go func() { taken <- f.conv.TakeOver(ctx, sid, "tok-1", takeoverOperator) }()
			if err := <-taken; !errors.Is(err, probeErr) {
				t.Fatalf("takeover = %v, want the probe error", err)
			}
			signals := probe.cancelSignals()
			if len(signals) != 1 || signals[0].kind != stores.SignalCancel {
				t.Fatalf("signals = %+v, want one SignalCancel", signals)
			}
			if probe.boolPolls() != 0 {
				t.Fatal("takeover fell back to the bool holder after a probe error")
			}
			if got := f.expirer.expired(); len(got) != 1 || got[0] != "tok-1" {
				t.Fatalf("expired = %v, want [tok-1]", got)
			}
			if got := log.controlSets(); len(got) != 1 || got[0] != stores.ControlHuman {
				t.Fatalf("control sets = %v, want [ControlHuman]", got)
			}
			if kinds := auditKinds(t, f); len(kinds) != 1 || kinds[0] != auditHandoffAccepted {
				t.Fatalf("audit kinds = %v, want [handoff_accepted]", kinds)
			}

			close(rt.gate)
			if res := <-streamDone; res.err != nil {
				t.Fatalf("send: %v", res.err)
			}
		})
	})

	t.Run("caller cancellation ends the wait without an inspection error", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sid := "sess-t"
			rt := &takeoverRT{gate: make(chan struct{}), entered: make(chan struct{})}
			log := &takeoverLog{MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))}
			probe := newCancelProbe()
			probe.leaseStub = func(context.Context, string) bool { return true }
			f := takeoverSetupWithRuns(t, rt, log, probe)
			ctx, cancel := context.WithCancel(takeoverCtx(principalCtx(context.Background()), f))

			streamDone := make(chan streamResult, 1)
			go func() { streamDone <- collectStream(f.conv.Send(ctx, sid, userMsg("run long"))) }()
			<-rt.entered

			taken := make(chan error, 1)
			go func() { taken <- f.conv.TakeOver(ctx, sid, "tok-1", takeoverOperator) }()
			synctest.Wait()
			cancel()

			if err := <-taken; err != nil {
				t.Fatalf("takeover = %v, want the caller cancellation to end the wait without an inspection error", err)
			}
			if polls := len(probe.leasePolls()); polls == 0 {
				t.Fatal("takeover never inspected the lease")
			}
			if n := len(probe.cancelSignals()); n != 1 {
				t.Fatalf("signals = %d, want one SignalCancel", n)
			}
			if got := log.controlSets(); len(got) != 1 || got[0] != stores.ControlHuman {
				t.Fatalf("control sets = %v, want [ControlHuman]", got)
			}

			close(rt.gate)
			if res := <-streamDone; res.err != nil {
				t.Fatalf("send: %v", res.err)
			}
		})
	})

	t.Run("probe-reported cancellation propagates", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sid := "sess-t"
			rt := &takeoverRT{gate: make(chan struct{}), entered: make(chan struct{})}
			log := &takeoverLog{MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))}
			probe := newCancelProbe()
			probe.leaseErr = context.Canceled
			f := takeoverSetupWithRuns(t, rt, log, probe)
			ctx := takeoverCtx(principalCtx(context.Background()), f)

			streamDone := make(chan streamResult, 1)
			go func() { streamDone <- collectStream(f.conv.Send(ctx, sid, userMsg("run long"))) }()
			<-rt.entered

			taken := make(chan error, 1)
			go func() { taken <- f.conv.TakeOver(ctx, sid, "tok-1", takeoverOperator) }()
			if err := <-taken; !errors.Is(err, context.Canceled) {
				t.Fatalf("takeover = %v, want the probe's cancellation error to propagate", err)
			}
			if probe.boolPolls() != 0 {
				t.Fatal("takeover fell back to the bool holder after a probe cancellation")
			}
			if got := log.controlSets(); len(got) != 1 || got[0] != stores.ControlHuman {
				t.Fatalf("control sets = %v, want [ControlHuman]", got)
			}

			close(rt.gate)
			if res := <-streamDone; res.err != nil {
				t.Fatalf("send: %v", res.err)
			}
		})
	})

	t.Run("neither lease reader does not poll", func(t *testing.T) {
		sid := "sess-t"
		rt := &takeoverRT{gate: make(chan struct{}), entered: make(chan struct{})}
		log := &takeoverLog{MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))}
		runs := newNoReaderRuns()
		f := takeoverSetupWithRuns(t, rt, log, runs)
		ctx := takeoverCtx(principalCtx(context.Background()), f)

		streamDone := make(chan streamResult, 1)
		go func() { streamDone <- collectStream(f.conv.Send(ctx, sid, userMsg("run long"))) }()
		<-rt.entered

		if err := f.conv.TakeOver(ctx, sid, "tok-1", takeoverOperator); err != nil {
			t.Fatalf("takeover: %v", err)
		}
		if n := runs.signalCount(); n != 1 {
			t.Fatalf("signals = %d, want one", n)
		}
		if !runs.held(ctx, sid) {
			t.Fatal("takeover returned only after the lease dropped; a store with neither lease reader must not wait")
		}
		if got := log.controlSets(); len(got) != 1 || got[0] != stores.ControlHuman {
			t.Fatalf("control sets = %v, want [ControlHuman]", got)
		}

		close(rt.gate)
		if res := <-streamDone; res.err != nil {
			t.Fatalf("send: %v", res.err)
		}
	})
}

// failingControlLog refuses the control write of the wrapped log, so a
// takeover past the audit record can assert the refused state.
type failingControlLog struct {
	*takeoverLog
	err error
}

func (l *failingControlLog) SetControl(context.Context, string, stores.SessionControl) error {
	return l.err
}

// signalFailRuns refuses every signal, so a takeover past the control
// write can assert the failed cancellation.
type signalFailRuns struct {
	*cancelProbeRuns
	err error
}

func (p *signalFailRuns) Signal(context.Context, string, stores.Signal) error {
	return p.err
}

// loadCountingLog counts the Load calls a takeover makes before it
// refuses, so a seam refusal can assert no store read happened.
type loadCountingLog struct {
	stores.SessionLog
	mu    sync.Mutex
	loads int
}

func (l *loadCountingLog) Load(ctx context.Context, sessionID string) (stores.History, error) {
	l.mu.Lock()
	l.loads++
	l.mu.Unlock()
	return l.SessionLog.Load(ctx, sessionID)
}

func (l *loadCountingLog) loadCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.loads
}

// TestTakeOverRefusedBeforeEffect pins the refusal order: a takeover
// without an expiry binding, with a failing audit append or with a
// failing control write returns that error while the live run is not
// signalled, the token stays pending and control is unchanged.
func TestTakeOverRefusedBeforeEffect(t *testing.T) {
	auditErr := errors.New("gohan: audit refused")
	controlErr := errors.New("gohan: control write refused")
	cases := []struct {
		name string
		ctx  func(t *testing.T, f *takeoverFixture, exp *seamExpirer) context.Context
		wrap func(f *takeoverFixture)
		want error
	}{
		{
			name: "token without expiry binding",
			ctx: func(t *testing.T, f *takeoverFixture, exp *seamExpirer) context.Context {
				return principalCtx(context.Background())
			},
			want: errApprovalExpiryNeeded,
		},
		{
			name: "audit append fails",
			ctx: func(t *testing.T, f *takeoverFixture, exp *seamExpirer) context.Context {
				return WithDecisionAudit(
					WithApprovalExpiry(principalCtx(context.Background()), exp), &dropAudit{err: auditErr})
			},
			want: auditErr,
		},
		{
			name: "control write fails",
			ctx: func(t *testing.T, f *takeoverFixture, exp *seamExpirer) context.Context {
				return WithDecisionAudit(
					WithApprovalExpiry(principalCtx(context.Background()), exp), f.audit)
			},
			wrap: func(f *takeoverFixture) { f.conv.log = &failingControlLog{takeoverLog: f.log, err: controlErr} },
			want: controlErr,
		},
	}
	t.Run("flow.takeover-refused-before-effect", func(t *testing.T) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					sid := "sess-t"
					rt := &takeoverRT{gate: make(chan struct{}), entered: make(chan struct{})}
					probe := newCancelProbe()
					f := takeoverSetupWithRuns(t, rt, &takeoverLog{MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))}, probe)
					exp := &seamExpirer{pending: map[string]bool{"tok-1": true}}
					if tc.wrap != nil {
						tc.wrap(f)
					}
					seedSession(t, f, sid)
					ctx := tc.ctx(t, f, exp)

					streamDone := make(chan streamResult, 1)
					go func() { streamDone <- collectStream(f.conv.Send(ctx, sid, userMsg("run long"))) }()
					<-rt.entered

					if err := f.conv.TakeOver(ctx, sid, "tok-1", takeoverOperator); !errors.Is(err, tc.want) {
						t.Fatalf("TakeOver = %v, want %v", err, tc.want)
					}
					if n := len(probe.cancelSignals()); n != 0 {
						t.Fatalf("cancel signals = %d, want none", n)
					}
					if !exp.pending["tok-1"] {
						t.Fatal("token tok-1 no longer pending after the refused takeover")
					}
					if n := len(exp.expired); n != 0 {
						t.Fatalf("expiry calls = %d, want none", n)
					}
					if got := f.log.controlSets(); len(got) != 0 {
						t.Fatalf("control writes = %v, want none", got)
					}

					close(rt.gate)
					if res := <-streamDone; res.err != nil {
						t.Fatalf("send: %v", res.err)
					}
				})
			})
		}
	})
}

// TestTakeOverSignalFailureKeepsControl pins the commit point: a failed
// cancel signal returns with control already on the operator and the
// audit record standing, while the token expiry has not run yet.
func TestTakeOverSignalFailureKeepsControl(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sid := "sess-t"
		rt := &takeoverRT{gate: make(chan struct{}), entered: make(chan struct{})}
		probe := newCancelProbe()
		signalErr := errors.New("gohan: signal refused")
		f := takeoverSetupWithRuns(t, rt, &takeoverLog{MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))}, &signalFailRuns{cancelProbeRuns: probe, err: signalErr})
		seedSession(t, f, sid)
		exp := &seamExpirer{pending: map[string]bool{"tok-1": true}}
		ctx := WithDecisionAudit(WithApprovalExpiry(principalCtx(context.Background()), exp), f.audit)

		streamDone := make(chan streamResult, 1)
		go func() { streamDone <- collectStream(f.conv.Send(ctx, sid, userMsg("run long"))) }()
		<-rt.entered

		if err := f.conv.TakeOver(ctx, sid, "tok-1", takeoverOperator); !errors.Is(err, signalErr) {
			t.Fatalf("TakeOver = %v, want the signal error", err)
		}
		if got := f.log.controlSets(); len(got) != 1 || got[0] != stores.ControlHuman {
			t.Fatalf("control sets = %v, want [ControlHuman]", got)
		}
		if !exp.pending["tok-1"] {
			t.Fatal("token tok-1 expired after a failed signal, want it pending")
		}
		if n := len(exp.expired); n != 0 {
			t.Fatalf("expiry calls = %d, want none", n)
		}
		if kinds := auditKinds(t, f); len(kinds) != 1 || kinds[0] != auditHandoffAccepted {
			t.Fatalf("audit kinds = %v, want [handoff_accepted]", kinds)
		}

		close(rt.gate)
		if res := <-streamDone; res.err != nil {
			t.Fatalf("send: %v", res.err)
		}
	})
}

// TestTakeOverSeamBeforeLookup pins the seam preflight: a foreign-tenant
// operator of a port-less log is refused by the seam before any store
// read, so the refusal names the missing port, not the session.
func TestTakeOverSeamBeforeLookup(t *testing.T) {
	sid := "sess-t"
	rt := &takeoverRT{}
	f := takeoverSetup(t, rt, &takeoverLog{MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))})
	seedSession(t, f, sid)
	counting := &loadCountingLog{SessionLog: f.log}
	f.conv.log = controlReaderOnlyLog{SessionLog: counting}
	ctx := principalCtx(context.Background())

	foreign := types.Principal{Tenant: "t-b", Subject: "x", Scopes: []string{types.ScopeSessionControl}}
	if err := f.conv.TakeOver(ctx, sid, "", foreign); !errors.Is(err, errControlWriterMissing) {
		t.Fatalf("TakeOver = %v, want %v", err, errControlWriterMissing)
	}
	if n := counting.loadCount(); n != 0 {
		t.Fatalf("loads before refusal = %d, want 0", n)
	}
}

// TestTakeOverAuditSink pins the audit sink: a stack with an audit log
// records the transition without a context binding.
func TestTakeOverAuditSink(t *testing.T) {
	sid := "sess-t"
	rt := &takeoverRT{}
	f := takeoverSetup(t, rt, &takeoverLog{MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))})
	seedSession(t, f, sid)
	f.conv.stack.stores.Audit = f.audit
	ctx := WithApprovalExpiry(principalCtx(context.Background()), f.expirer)

	if err := f.conv.TakeOver(ctx, sid, "", takeoverOperator); err != nil {
		t.Fatalf("TakeOver: %v", err)
	}
	if kinds := auditKinds(t, f); len(kinds) != 1 || kinds[0] != auditHandoffAccepted {
		t.Fatalf("audit kinds = %v, want [handoff_accepted]", kinds)
	}
}
