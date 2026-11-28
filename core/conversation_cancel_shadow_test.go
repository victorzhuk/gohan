package gohan

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

// cancelSignalRecord is one Signal call the probe observed.
type cancelSignalRecord struct {
	runID string
	kind  stores.SignalKind
}

// cancelProbeRuns wraps the memory runs store so a cancel's target and its
// lease wait are observable: every run Start is keyed by session, every
// Signal and lease poll — probe or bool holder — is recorded. leaseStub,
// when set, replaces the lease answer; leaseErr, when set, makes every
// SessionLease probe fail.
type cancelProbeRuns struct {
	*stores.MemoryRuns
	mu        sync.Mutex
	starts    map[string]string
	signals   []cancelSignalRecord
	leaseHits []string
	boolHits  []string
	leaseStub func(context.Context, string) bool
	leaseErr  error
}

var (
	_ stores.Runs              = (*cancelProbeRuns)(nil)
	_ stores.SessionLeaseProbe = (*cancelProbeRuns)(nil)
)

func newCancelProbe() *cancelProbeRuns {
	return &cancelProbeRuns{
		MemoryRuns: stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now)),
		starts:     map[string]string{},
	}
}

func (p *cancelProbeRuns) Start(ctx context.Context, r stores.Run, ttl time.Duration) (stores.Lease, error) {
	l, err := p.MemoryRuns.Start(ctx, r, ttl)
	if err == nil {
		p.mu.Lock()
		p.starts[r.SessionID] = r.RunID
		p.mu.Unlock()
	}
	return l, err
}

func (p *cancelProbeRuns) Signal(ctx context.Context, runID string, sig stores.Signal) error {
	p.mu.Lock()
	p.signals = append(p.signals, cancelSignalRecord{runID: runID, kind: sig.Kind})
	p.mu.Unlock()
	return p.MemoryRuns.Signal(ctx, runID, sig)
}

// SessionLease intercepts the probe the embedded MemoryRuns would
// otherwise promote, so the wait's polls land in the same record the bool
// holder kept.
func (p *cancelProbeRuns) SessionLease(ctx context.Context, sessionID string) (bool, error) {
	p.mu.Lock()
	p.leaseHits = append(p.leaseHits, sessionID)
	p.mu.Unlock()
	if p.leaseErr != nil {
		return false, p.leaseErr
	}
	if p.leaseStub != nil {
		return p.leaseStub(ctx, sessionID), nil
	}
	return p.MemoryRuns.SessionLease(ctx, sessionID)
}

func (p *cancelProbeRuns) SessionLeaseActive(ctx context.Context, sessionID string) bool {
	p.mu.Lock()
	p.leaseHits = append(p.leaseHits, sessionID)
	p.boolHits = append(p.boolHits, sessionID)
	p.mu.Unlock()
	if p.leaseStub != nil {
		return p.leaseStub(ctx, sessionID)
	}
	return p.MemoryRuns.SessionLeaseActive(ctx, sessionID)
}

func (p *cancelProbeRuns) runFor(session string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	runID, ok := p.starts[session]
	return runID, ok
}

func (p *cancelProbeRuns) shadowRunFor(session string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	prefix := session + "/shadow/"
	for sess, runID := range p.starts {
		if strings.HasPrefix(sess, prefix) {
			return runID, true
		}
	}
	return "", false
}

func (p *cancelProbeRuns) cancelSignals() []cancelSignalRecord {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]cancelSignalRecord(nil), p.signals...)
}

func (p *cancelProbeRuns) leasePolls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.leaseHits...)
}

func (p *cancelProbeRuns) boolPolls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.boolHits)
}

// cancelGateTool is a read-only tool whose Call blocks on gate, so a run
// stays live until the test releases it; entered closes on the first call.
type cancelGateTool struct {
	spec    types.ToolSpec
	once    sync.Once
	entered chan struct{}
	gate    chan struct{}
}

func (t *cancelGateTool) Spec() types.ToolSpec { return t.spec }

func (t *cancelGateTool) Call(context.Context, json.RawMessage) (types.ToolResult, error) {
	t.once.Do(func() { close(t.entered) })
	<-t.gate
	return types.ToolResult{ID: t.spec.Name + "-1", Outcome: types.Succeeded}, nil
}

// cancelPrimaryConversation mirrors convSetup with an injected runs store,
// so a primary run and a shadow run observe the same lease state.
func cancelPrimaryConversation(
	t *testing.T,
	rt *convRT,
	log stores.SessionLog,
	runs stores.Runs,
	events stores.EventLog,
) Conversation {
	t.Helper()
	stack, err := testBuild()
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	stack.stores = stores.Stores{SessionLog: log}
	conv, err := NewConversation(stack, "chat", rt,
		WithConversationRuns(runs),
		WithConversationEventLog(events),
	)
	if err != nil {
		t.Fatalf("new conversation: %v", err)
	}
	return conv
}

// shadowCancelConversation builds a shadow-mode native conversation over the
// shared session log and runs store, mirroring the shadow enforcement
// fixture's build; the scripted model replays canned turns, so the
// assembler only needs to carry system, tools and the turn's messages.
func shadowCancelConversation(
	t *testing.T,
	log stores.SessionLog,
	runs stores.Runs,
	model types.Model,
	tools []types.Tool,
) Conversation {
	t.Helper()
	events := stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))
	stack, err := testBuild(
		WithShadowMode(),
		WithStores(stores.Stores{
			SessionLog:  log,
			Runs:        runs,
			Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(time.Now)),
			Journal:     stores.NewMemoryJournal(stores.WithMemoryJournalClock(time.Now)),
			Audit:       stores.NewMemoryAuditLog(stores.WithMemoryAuditClock(time.Now)),
			EventLog:    events,
		}),
		WithModels(model),
		WithNativeAgent(NativeSpec{
			Request: FlowRequest{Name: "chat"},
			Profile: "primary",
			Tools:   tools,
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{
					System:   in.System,
					Tools:    in.Tools,
					Messages: append(slices.Clone(in.History), in.Input...),
				}, nil
			},
		}),
	)
	if err != nil {
		t.Fatalf("shadow build: %v", err)
	}
	conv, err := NewNativeConversation(stack, "chat",
		WithConversationRuns(runs),
		WithConversationEventLog(events),
	)
	if err != nil {
		t.Fatalf("new shadow conversation: %v", err)
	}
	return conv
}

// TestConversationCancelMode pins the run mode Cancel resolves: a shadow
// conversation's local run signals and returns without the primary
// session's lease wait, and a primary run keeps the wait until the lease
// drops.
func TestConversationCancelMode(t *testing.T) {
	t.Run("runtime.cancel-shadow-with-primary-active", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx := principalCtx(context.Background())
			sid := "sess-shadow-cancel"
			log := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
			probe := newCancelProbe()
			// The lease answer never drops, so any wait on the session
			// lease holds the cancel until the store's TTL elapses and
			// surfaces as a recorded poll.
			probe.leaseStub = func(context.Context, string) bool { return true }

			rt := &convRT{gate: make(chan struct{}), entered: make(chan struct{})}
			events := stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))
			primary := cancelPrimaryConversation(t, rt, log, probe, events)

			tool := &cancelGateTool{
				spec:    types.ToolSpec{Name: "read_thing", Description: "blocks until released", Effect: types.ReadOnly},
				entered: make(chan struct{}),
				gate:    make(chan struct{}),
			}
			model := gohantest.NewScriptedModel(types.ModelProfile{Name: "primary", Caps: types.Caps{Tools: true}},
				gohantest.ToolCall("read_thing", map[string]any{"id": "x"}),
				gohantest.Text("done"),
			)
			shadowConv := shadowCancelConversation(t, log, probe, model, []types.Tool{tool})

			primaryDone := make(chan streamResult, 1)
			go func() { primaryDone <- collectStream(primary.Send(ctx, sid, userMsg("hi"))) }()
			<-rt.entered

			shadowDone := make(chan streamResult, 1)
			go func() { shadowDone <- collectStream(shadowConv.Send(ctx, sid, userMsg("hi"))) }()
			<-tool.entered

			shadowRunID, ok := probe.shadowRunFor(sid)
			if !ok {
				t.Fatal("shadow run never started")
			}
			if _, ok := probe.runFor(sid); !ok {
				t.Fatal("primary run never started")
			}

			cancelDone := make(chan error, 1)
			go func() { cancelDone <- shadowConv.Cancel(ctx, sid) }()
			synctest.Wait()

			if err := <-cancelDone; err != nil {
				t.Fatalf("cancel: %v", err)
			}
			signals := probe.cancelSignals()
			if len(signals) != 1 || signals[0].runID != shadowRunID || signals[0].kind != stores.SignalCancel {
				t.Fatalf("signals = %+v, want one SignalCancel for the shadow run %s", signals, shadowRunID)
			}
			for _, sess := range probe.leasePolls() {
				if sess == sid {
					t.Fatalf("cancel polled the lease for %s; a shadow run must not wait on the primary session lease", sid)
				}
			}

			close(tool.gate)
			close(rt.gate)
			for name, ch := range map[string]<-chan streamResult{"shadow": shadowDone, "primary": primaryDone} {
				res := <-ch
				if res.err != nil {
					t.Fatalf("%s send: %v", name, res.err)
				}
				if _, ok := res.evs[len(res.evs)-1].(types.Done); !ok {
					t.Fatalf("%s send ended with %T, want Done", name, res.evs[len(res.evs)-1])
				}
			}
		})
	})

	t.Run("runtime.cancel-primary-waits-for-lease", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx := principalCtx(context.Background())
			sid := "sess-primary-cancel"
			log := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
			probe := newCancelProbe()
			rt := &convRT{gate: make(chan struct{}), entered: make(chan struct{})}
			events := stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))
			conv := cancelPrimaryConversation(t, rt, log, probe, events)

			streamDone := make(chan streamResult, 1)
			go func() { streamDone <- collectStream(conv.Send(ctx, sid, userMsg("hi"))) }()
			<-rt.entered

			runID, ok := probe.runFor(sid)
			if !ok {
				t.Fatal("run never started")
			}

			cancelDone := make(chan error, 1)
			go func() { cancelDone <- conv.Cancel(ctx, sid) }()
			synctest.Wait()

			if polls := len(probe.leasePolls()); polls == 0 {
				t.Fatal("cancel skipped the session lease wait for a primary run")
			}

			close(rt.gate)
			if err := <-cancelDone; err != nil {
				t.Fatalf("cancel: %v", err)
			}
			res := <-streamDone
			if res.err != nil {
				t.Fatalf("send: %v", res.err)
			}
			done, ok := res.evs[len(res.evs)-1].(types.Done)
			if !ok || done.Reason != types.StopCancelled {
				t.Fatalf("last event %T %v, want Done{cancelled}", res.evs[len(res.evs)-1], res.evs[len(res.evs)-1])
			}
			signals := probe.cancelSignals()
			if len(signals) != 1 || signals[0].runID != runID || signals[0].kind != stores.SignalCancel {
				t.Fatalf("signals = %+v, want one SignalCancel for %s", signals, runID)
			}
			if probe.SessionLeaseActive(ctx, sid) {
				t.Fatal("run still holds the lease after cancel")
			}
		})
	})
}

// boolOnlyRuns exposes only the legacy bool lease holder: the embedded
// interface cannot promote MemoryRuns' SessionLease probe, so a wait on
// it must ride SessionLeaseActive.
type boolOnlyRuns struct {
	stores.Runs
	mem       *stores.MemoryRuns
	mu        sync.Mutex
	leaseHits []string
}

var (
	_ stores.Runs               = (*boolOnlyRuns)(nil)
	_ stores.SessionLeaseHolder = (*boolOnlyRuns)(nil)
)

func newBoolOnlyRuns() *boolOnlyRuns {
	mem := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now))
	return &boolOnlyRuns{Runs: mem, mem: mem}
}

func (b *boolOnlyRuns) SessionLeaseActive(ctx context.Context, sessionID string) bool {
	b.mu.Lock()
	b.leaseHits = append(b.leaseHits, sessionID)
	b.mu.Unlock()
	return b.mem.SessionLeaseActive(ctx, sessionID)
}

func (b *boolOnlyRuns) polls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.leaseHits)
}

func (b *boolOnlyRuns) held(ctx context.Context, sessionID string) bool {
	return b.mem.SessionLeaseActive(ctx, sessionID)
}

// noReaderRuns exposes neither lease reader: after one signal the wait must
// return without polling.
type noReaderRuns struct {
	stores.Runs
	mem     *stores.MemoryRuns
	mu      sync.Mutex
	signals int
}

var _ stores.Runs = (*noReaderRuns)(nil)

func newNoReaderRuns() *noReaderRuns {
	mem := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now))
	return &noReaderRuns{Runs: mem, mem: mem}
}

func (b *noReaderRuns) Signal(ctx context.Context, runID string, sig stores.Signal) error {
	b.mu.Lock()
	b.signals++
	b.mu.Unlock()
	return b.mem.Signal(ctx, runID, sig)
}

func (b *noReaderRuns) signalCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.signals
}

func (b *noReaderRuns) held(ctx context.Context, sessionID string) bool {
	return b.mem.SessionLeaseActive(ctx, sessionID)
}

// TestConversationCancelLeaseInspection pins the lease wait's reader
// choice and error contract: the probe wins over the bool holder and its
// error refuses without a second signal or a bool fallback, a caller
// cancellation ends the wait without an inspection error, a cancellation
// the probe itself reports propagates, the bool-only holder keeps its
// live-to-absent wait, and a store with neither reader does not poll
// (flow.cancel-wait-ends-on-context,
// stores.lease-status-unavailable-refuses).
func TestConversationCancelLeaseInspection(t *testing.T) {
	startPrimary := func(t *testing.T, sid string, runs stores.Runs) (*convRT, Conversation, chan streamResult, context.Context) {
		t.Helper()
		ctx := principalCtx(context.Background())
		log := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
		rt := &convRT{gate: make(chan struct{}), entered: make(chan struct{})}
		events := stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))
		conv := cancelPrimaryConversation(t, rt, log, runs, events)
		streamDone := make(chan streamResult, 1)
		go func() { streamDone <- collectStream(conv.Send(ctx, sid, userMsg("hi"))) }()
		<-rt.entered
		return rt, conv, streamDone, ctx
	}

	t.Run("stores.lease-status-unavailable-refuses", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sid := "sess-probe-fail"
			probe := newCancelProbe()
			probeErr := errors.New("gohan: lease inspection failed")
			probe.leaseErr = probeErr
			rt, conv, streamDone, ctx := startPrimary(t, sid, probe)

			cancelDone := make(chan error, 1)
			go func() { cancelDone <- conv.Cancel(ctx, sid) }()
			if err := <-cancelDone; !errors.Is(err, probeErr) {
				t.Fatalf("cancel = %v, want the probe error without a lease release", err)
			}
			signals := probe.cancelSignals()
			if len(signals) != 1 || signals[0].kind != stores.SignalCancel {
				t.Fatalf("signals = %+v, want one SignalCancel before the failed wait", signals)
			}
			if polls := len(probe.leasePolls()); polls == 0 {
				t.Fatal("cancel never inspected the lease")
			}
			if bools := probe.boolPolls(); bools != 0 {
				t.Fatalf("bool holder polled %d times after a probe error, want no fallback", bools)
			}

			close(rt.gate)
			if res := <-streamDone; res.err != nil {
				t.Fatalf("send: %v", res.err)
			}
		})
	})

	t.Run("flow.cancel-wait-ends-on-context", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sid := "sess-cancel-wait"
			probe := newCancelProbe()
			probe.leaseStub = func(context.Context, string) bool { return true }
			rt, conv, streamDone, ctx := startPrimary(t, sid, probe)
			ctx, cancel := context.WithCancel(ctx)

			cancelDone := make(chan error, 1)
			go func() { cancelDone <- conv.Cancel(ctx, sid) }()
			synctest.Wait()
			cancel()

			if err := <-cancelDone; err != nil {
				t.Fatalf("cancel = %v, want the caller cancellation to end the wait without an inspection error", err)
			}
			if polls := len(probe.leasePolls()); polls == 0 {
				t.Fatal("cancel never inspected the lease")
			}
			if n := len(probe.cancelSignals()); n != 1 {
				t.Fatalf("signals = %d, want one", n)
			}

			close(rt.gate)
			if res := <-streamDone; res.err != nil {
				t.Fatalf("send: %v", res.err)
			}
		})

		synctest.Test(t, func(t *testing.T) {
			sid := "sess-probe-canceled"
			probe := newCancelProbe()
			probe.leaseErr = context.Canceled
			rt, conv, streamDone, ctx := startPrimary(t, sid, probe)

			cancelDone := make(chan error, 1)
			go func() { cancelDone <- conv.Cancel(ctx, sid) }()
			if err := <-cancelDone; !errors.Is(err, context.Canceled) {
				t.Fatalf("cancel = %v, want the probe's cancellation error to propagate", err)
			}
			if n := len(probe.cancelSignals()); n != 1 {
				t.Fatalf("signals = %d, want one", n)
			}

			close(rt.gate)
			if res := <-streamDone; res.err != nil {
				t.Fatalf("send: %v", res.err)
			}
		})
	})

	t.Run("bool-only holder waits live-to-absent", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sid := "sess-bool-cancel"
			runs := newBoolOnlyRuns()
			rt, conv, streamDone, ctx := startPrimary(t, sid, runs)

			cancelDone := make(chan error, 1)
			go func() { cancelDone <- conv.Cancel(ctx, sid) }()
			synctest.Wait()
			if runs.polls() == 0 {
				t.Fatal("cancel skipped the bool-only lease wait")
			}

			close(rt.gate)
			if err := <-cancelDone; err != nil {
				t.Fatalf("cancel: %v", err)
			}
			if runs.held(ctx, sid) {
				t.Fatal("run still holds the lease after cancel")
			}
			if res := <-streamDone; res.err != nil {
				t.Fatalf("send: %v", res.err)
			}
		})
	})

	t.Run("neither lease reader does not poll", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sid := "sess-bare-cancel"
			runs := newNoReaderRuns()
			rt, conv, streamDone, ctx := startPrimary(t, sid, runs)

			if err := conv.Cancel(ctx, sid); err != nil {
				t.Fatalf("cancel: %v", err)
			}
			if n := runs.signalCount(); n != 1 {
				t.Fatalf("signals = %d, want one", n)
			}
			if !runs.held(ctx, sid) {
				t.Fatal("cancel returned only after the lease dropped; a store with neither lease reader must not wait")
			}

			close(rt.gate)
			if res := <-streamDone; res.err != nil {
				t.Fatalf("send: %v", res.err)
			}
		})
	})
}
