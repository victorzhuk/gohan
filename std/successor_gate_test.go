package std_test

import (
	"context"
	"errors"
	"iter"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/hedge"
	"github.com/victorzhuk/gohan/std/route"
)

type gateModel struct {
	prof    types.ModelProfile
	answer  string
	fail    error
	release chan struct{}
	signal  chan struct{}

	mu      sync.Mutex
	entries int
}

func (m *gateModel) Profile() types.ModelProfile { return m.prof }

func (m *gateModel) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.entries
}

func (m *gateModel) Generate(ctx context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.mu.Lock()
		m.entries++
		n := m.entries
		m.mu.Unlock()
		if n == 1 && m.signal != nil {
			close(m.signal)
		}
		if m.release != nil {
			<-m.release
		}
		if m.fail != nil {
			yield(types.ModelChunk{}, m.fail)
			return
		}
		yield(types.ModelChunk{Kind: types.DeltaText, Delta: m.answer}, nil)
	}
}

type claimResult struct {
	chunks []types.ModelChunk
	err    error
}

func collectClaim(seq iter.Seq2[types.ModelChunk, error]) <-chan claimResult {
	done := make(chan claimResult, 1)
	go func() {
		var out []types.ModelChunk
		var last error
		for c, e := range seq {
			if e != nil {
				last = e
				break
			}
			out = append(out, c)
		}
		done <- claimResult{chunks: out, err: last}
	}()
	return done
}

func composeChain(ch chains.ModelChain) types.ModelFunc {
	bypass := func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{}, errors.New("terminal bypass"))
		}
	}
	call := bypass
	for i := len(ch) - 1; i >= 0; i-- {
		if ch[i].Use != nil {
			call = ch[i].Use(call)
		}
	}
	return call
}

// TestRoutedClaimMasksFallback proves the endpoint claim, not an admission
// cap, keeps the hedged branches out of one endpoint: with the bulkhead
// caps disabled, the primary's failover toward b is refused while the
// secondary holds b, the refusal never surfaces, and the secondary stays
// the eligible winner.
func TestRoutedClaimMasksFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const (
			hedgeAfter    = 20 * time.Millisecond
			hedgeDeadline = 200 * time.Millisecond
		)
		timeoutCause := errors.New("hedged call deadline reached")
		profA := types.ModelProfile{Name: "a", Caps: types.Caps{Streaming: true}}
		profB := types.ModelProfile{Name: "b", Caps: types.Caps{Streaming: true}}
		releaseA := make(chan struct{})
		holdB := make(chan struct{})
		aSignal := make(chan struct{})
		bSignal := make(chan struct{})
		mA := &gateModel{prof: profA, release: releaseA, signal: aSignal,
			fail: &types.ModelError{Class: types.ClassRateLimited, Provider: "a"}}
		mB := &gateModel{prof: profB, answer: "b-ok", release: holdB, signal: bSignal}
		r, err := route.NewRouter([]types.Model{mA, mB})
		if err != nil {
			t.Fatal(err)
		}
		ch := std.ModelChain(r, std.WithHedgePolicy(hedge.HedgePolicy{After: hedgeAfter}))
		terminal := func(m types.Model) types.ModelFunc { return m.Generate }
		callFn := composeChain(ch)
		sink := &hedge.Sink{}
		ctx, cancel := context.WithTimeoutCause(
			hedge.WithSink(types.WithRunInfo(
				chains.WithAttemptTerminal(context.Background(), terminal),
				types.RunInfo{RunID: "r1"}), sink),
			hedgeDeadline, timeoutCause)
		defer cancel()

		done := collectClaim(callFn(ctx, types.ModelRequest{}))
		<-aSignal
		synctest.Wait()
		<-bSignal

		// The secondary holds b. The primary's a attempt now fails over:
		// the rate-limited failure releases a, and the fallback candidate
		// b must refuse on the claim alone — both caps are disabled.
		close(releaseA)
		synctest.Wait()
		if entered := mB.count(); entered != 1 {
			t.Fatalf("b entries = %d, want 1: the primary must not enter b while the secondary holds it", entered)
		}

		close(holdB)
		res := <-done
		if res.err != nil {
			t.Fatalf("hedged call err = %v, want nil: the refusal must stay internal", res.err)
		}
		if len(res.chunks) != 1 || res.chunks[0].Delta != "b-ok" {
			t.Fatalf("chunks = %v, want the secondary's b-ok answer", res.chunks)
		}
		if attempts, _ := sink.Outcome(); attempts != 2 {
			t.Fatalf("hedge sink attempts = %d, want 2", attempts)
		}
		if state := r.Breaker("b").State(); state != route.Closed {
			t.Fatalf("b breaker = %v, want closed after the winner succeeded", state)
		}
		if state := r.Breaker("a").State(); state != route.Closed {
			t.Fatalf("a breaker = %v, want closed: one rate-limited failure stays under the threshold", state)
		}
		if entered := mA.count(); entered != 1 {
			t.Fatalf("a entries = %d, want 1", entered)
		}
	})
}

type claimSink struct {
	mu     sync.Mutex
	counts map[string]int64
}

func newClaimSink() *claimSink { return &claimSink{counts: make(map[string]int64)} }

func (s *claimSink) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (s *claimSink) Count(_ context.Context, name string, n int64, _ ...types.Attr) {
	s.mu.Lock()
	s.counts[name] += n
	s.mu.Unlock()
}

func (s *claimSink) Record(context.Context, string, float64, ...types.Attr) {}

func (s *claimSink) total(name string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts[name]
}

func buildSuccessorStack(t *testing.T, mA, mB types.Model, sink types.Telemetry, hook gohan.AttemptAdmission) (gohan.Conversation, *route.Router) {
	t.Helper()
	r, err := route.NewRouter([]types.Model{mA, mB})
	if err != nil {
		t.Fatalf("router: %v", err)
	}
	s, err := gohan.Build(
		gohan.AllowAnonymous(),
		gohan.WithModels(mA, mB),
		gohan.WithLimits("chat", types.InteractiveLimits),
		gohan.WithTelemetry(sink),
		gohan.WithAttemptAdmission(hook),
		gohan.WithNativeAgent(gohan.NativeSpec{
			Request: gohan.FlowRequest{Name: "chat"},
			Profile: "a",
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
			},
			ModelChain: std.ModelChain(r, std.WithHedgePolicy(
				hedge.HedgePolicy{After: 20 * time.Millisecond})),
		}),
		gohan.WithStores(stores.Stores{
			SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
			Runs:        stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now), stores.WithMemoryRunInfo(types.RunInfoFrom)),
			Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(time.Now), stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom)),
		}),
	)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	conv, err := gohan.NewNativeConversation(s, "chat",
		gohan.WithConversationRuns(stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now), stores.WithMemoryRunInfo(types.RunInfoFrom))),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
	)
	if err != nil {
		t.Fatalf("new conversation: %v", err)
	}
	return conv, r
}

// TestNativeSuccessorClaimOverlap drives the real native turn: a hedged
// call whose deprecated primary reroutes to its configured successor while
// the hedge secondary holds that successor. The claim, not a cap, refuses
// the reroute — the successor never enters the provider, and the secondary
// wins.
func TestNativeSuccessorClaimOverlap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		releaseA := make(chan struct{})
		holdB := make(chan struct{})
		aSignal := make(chan struct{})
		bSignal := make(chan struct{})
		mA := &gateModel{
			prof:    types.ModelProfile{Name: "a", Successor: "b", Caps: types.Caps{Streaming: true}},
			release: releaseA,
			signal:  aSignal,
			fail:    &types.ModelError{Class: types.ClassDeprecated, Provider: "a"},
		}
		mB := &gateModel{
			prof:    types.ModelProfile{Name: "b", MaxInFlight: 2, Caps: types.Caps{Streaming: true}},
			answer:  "b-ok",
			release: holdB,
			signal:  bSignal,
		}
		sink := newClaimSink()
		var (
			hookMu sync.Mutex
			grants = make(map[string]int)
			relA   sync.Once
			relB   sync.Once
		)
		t.Cleanup(func() {
			relA.Do(func() { close(releaseA) })
			relB.Do(func() { close(holdB) })
		})
		hook := func(p types.ModelProfile, _ string, next types.ModelFunc) types.ModelFunc {
			return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					hookMu.Lock()
					grants[p.Name]++
					hookMu.Unlock()
					for c, e := range next(ctx, req) {
						if !yield(c, e) {
							return
						}
					}
				}
			}
		}
		conv, _ := buildSuccessorStack(t, mA, mB, sink, hook)
		ctx := types.WithRunInfo(
			types.WithPrincipal(context.Background(), types.Principal{Tenant: "t1", Subject: "u1"}),
			types.RunInfo{Flow: "chat", SessionID: "s1", RunID: "r1", RootRunID: "r1"},
		)
		sendDone := make(chan error, 1)
		go func() {
			var serr error
			for _, e := range conv.Send(ctx, "s1", types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}) {
				if e != nil {
					serr = e
					break
				}
			}
			sendDone <- serr
		}()

		<-aSignal
		synctest.Wait()
		<-bSignal

		// The secondary holds b's claim. The deprecated primary reroutes
		// to successor b: its gate takes the hook's admission once and
		// then refuses on the claim — before the breaker, before the
		// provider, before the served attempt flips.
		relA.Do(func() { close(releaseA) })
		synctest.Wait()
		if entered := mB.count(); entered != 1 {
			t.Fatalf("b entries = %d, want 1: the successor must not enter b while the hedge holds it", entered)
		}
		hookMu.Lock()
		grantsA, grantsB := grants["a"], grants["b"]
		hookMu.Unlock()
		if grantsA != 1 {
			t.Fatalf("hook grants for a = %d, want 1: the deprecated primary admits once", grantsA)
		}
		if grantsB != 3 {
			t.Fatalf("hook grants for b = %d, want 3: the secondary, the refused successor reroute and the refused primary failover", grantsB)
		}
		if routed := sink.total("gohan.model.deprecated_routed"); routed != 1 {
			t.Fatalf("deprecated_routed = %d, want one emission for a->b", routed)
		}

		relB.Do(func() { close(holdB) })
		if err := <-sendDone; err != nil {
			t.Fatalf("send err = %v, want nil: the refusal must stay internal and the secondary must win", err)
		}
		if entered := mB.count(); entered != 1 {
			t.Fatalf("b entries = %d, want 1 after the call", entered)
		}
		if entered := mA.count(); entered != 1 {
			t.Fatalf("a entries = %d, want 1", entered)
		}
	})
}

// TestNativeSuccessorServesThroughGate proves the positive reroute: with
// no hedge contention, the deprecated primary's successor enters through
// the same gate — one hook admission, one provider entry — and serves the
// answer.
func TestNativeSuccessorServesThroughGate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mA := &gateModel{
			prof: types.ModelProfile{Name: "a", Successor: "b", Caps: types.Caps{Streaming: true}},
			fail: &types.ModelError{Class: types.ClassDeprecated, Provider: "a"},
		}
		mB := &gateModel{
			prof:   types.ModelProfile{Name: "b", Caps: types.Caps{Streaming: true}},
			answer: "b-ok",
		}
		sink := newClaimSink()
		var (
			hookMu sync.Mutex
			grants = make(map[string]int)
		)
		hook := func(p types.ModelProfile, _ string, next types.ModelFunc) types.ModelFunc {
			return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					hookMu.Lock()
					grants[p.Name]++
					hookMu.Unlock()
					for c, e := range next(ctx, req) {
						if !yield(c, e) {
							return
						}
					}
				}
			}
		}
		conv, r := buildSuccessorStack(t, mA, mB, sink, hook)
		ctx := types.WithRunInfo(
			types.WithPrincipal(context.Background(), types.Principal{Tenant: "t1", Subject: "u1"}),
			types.RunInfo{Flow: "chat", SessionID: "s1", RunID: "r1", RootRunID: "r1"},
		)
		var serr error
		for _, e := range conv.Send(ctx, "s1", types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}) {
			if e != nil {
				serr = e
				break
			}
		}
		if serr != nil {
			t.Fatalf("send err = %v, want the rerouted answer", serr)
		}
		if entered := mB.count(); entered != 1 {
			t.Fatalf("b entries = %d, want 1 through the successor gate", entered)
		}
		hookMu.Lock()
		grantsA, grantsB := grants["a"], grants["b"]
		hookMu.Unlock()
		if grantsA != 1 || grantsB != 1 {
			t.Fatalf("hook grants = a %d b %d, want one admission each", grantsA, grantsB)
		}
		if routed := sink.total("gohan.model.deprecated_routed"); routed != 1 {
			t.Fatalf("deprecated_routed = %d, want one emission for a->b", routed)
		}
		if state := r.Breaker("b").State(); state != route.Closed {
			t.Fatalf("b breaker = %v, want closed after the successor served", state)
		}
	})
}

// passThroughHook admits every attempt without accounting: the tests
// below seed and read the breakers directly.
func passThroughHook(_ types.ModelProfile, _ string, next types.ModelFunc) types.ModelFunc {
	return next
}

func seedThresholdMinusOne(r *route.Router) {
	for range 4 { // defaultOpenThreshold is 5: four failures stay closed
		r.Breaker("a").Record(&types.ModelError{Class: types.ClassRateLimited, Provider: "a"})
		r.Breaker("b").Record(&types.ModelError{Class: types.ClassRateLimited, Provider: "b"})
	}
}

func sendOnce(t *testing.T, conv gohan.Conversation) error {
	t.Helper()
	ctx := types.WithRunInfo(
		types.WithPrincipal(context.Background(), types.Principal{Tenant: "t1", Subject: "u1"}),
		types.RunInfo{Flow: "chat", SessionID: "s1", RunID: "r1", RootRunID: "r1"},
	)
	var serr error
	for _, e := range conv.Send(ctx, "s1", types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}) {
		if e != nil {
			serr = e
			break
		}
	}
	return serr
}

// TestNativeSuccessorSuccessBreakerHistory proves the positive control on
// a successful reroute: the success lands on the successor's breaker
// history, never on the deprecated primary's. Both breakers carry
// threshold-minus-one seeded failures, so a success recorded on the
// primary — or on neither — flips an assertion.
func TestNativeSuccessorSuccessBreakerHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mA := &gateModel{
			prof: types.ModelProfile{Name: "a", Successor: "b", Caps: types.Caps{Streaming: true}},
			fail: &types.ModelError{Class: types.ClassDeprecated, Provider: "a"},
		}
		mB := &gateModel{
			prof:   types.ModelProfile{Name: "b", Caps: types.Caps{Streaming: true}},
			answer: "b-ok",
		}
		conv, r := buildSuccessorStack(t, mA, mB, newClaimSink(), passThroughHook)
		seedThresholdMinusOne(r)
		if serr := sendOnce(t, conv); serr != nil {
			t.Fatalf("send err = %v, want the rerouted answer", serr)
		}
		if entered := mB.count(); entered != 1 {
			t.Fatalf("b entries = %d, want 1 through the successor gate", entered)
		}
		// The successor served: its seeded history reset to closed.
		if state := r.Breaker("b").State(); state != route.Closed {
			t.Fatalf("b breaker = %v, want closed after the successor served", state)
		}
		// Positive controls. The primary kept its seeded failures, so one
		// more eligible failure opens it — a success recorded on a would
		// have reset the count and left it closed. The successor's reset
		// history absorbs its control failure and stays closed.
		r.Breaker("a").Record(&types.ModelError{Class: types.ClassRateLimited, Provider: "a"})
		if state := r.Breaker("a").State(); state != route.Open {
			t.Fatalf("a breaker = %v, want open: the reroute must not reset the primary's history", state)
		}
		r.Breaker("b").Record(&types.ModelError{Class: types.ClassRateLimited, Provider: "b"})
		if state := r.Breaker("b").State(); state != route.Closed {
			t.Fatalf("b breaker = %v, want closed: the success must land on the successor's history", state)
		}
	})
}

// TestNativeSuccessorFailureBreakerHistory proves the counterpart: a
// genuine successor failure after the reroute settles the successor's
// breaker, never the deprecated primary's. Both breakers carry
// threshold-minus-one seeded failures, so the failure recorded on the
// primary — or on neither — flips an assertion.
func TestNativeSuccessorFailureBreakerHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mA := &gateModel{
			prof: types.ModelProfile{Name: "a", Successor: "b", Caps: types.Caps{Streaming: true}},
			fail: &types.ModelError{Class: types.ClassDeprecated, Provider: "a"},
		}
		mB := &gateModel{
			prof: types.ModelProfile{Name: "b", Caps: types.Caps{Streaming: true}},
			fail: &types.ModelError{Class: types.ClassTransient, Provider: "b"},
		}
		conv, r := buildSuccessorStack(t, mA, mB, newClaimSink(), passThroughHook)
		seedThresholdMinusOne(r)
		serr := sendOnce(t, conv)
		if serr == nil {
			t.Fatal("send err = nil, want the surfaced failure")
		}
		var me *types.ModelError
		if errors.As(serr, &me) && me.Class == types.ClassDeprecated {
			t.Fatalf("send err = %v, want the successor's transient failure, not the deprecated one", serr)
		}
		if entered := mB.count(); entered != 1 {
			t.Fatalf("b entries = %d, want 1: the reroute entered the successor once", entered)
		}
		// The genuine failure settled the successor's history past the
		// threshold; the deprecated primary's seeded history stayed.
		if state := r.Breaker("b").State(); state != route.Open {
			t.Fatalf("b breaker = %v, want open: the failure must settle the successor's history", state)
		}
		if state := r.Breaker("a").State(); state != route.Closed {
			t.Fatalf("a breaker = %v, want closed: the reroute must not settle the primary's history", state)
		}
	})
}
