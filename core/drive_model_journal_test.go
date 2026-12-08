package gohan

import (
	"context"
	"iter"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/hedge"
	"github.com/victorzhuk/gohan/std/route"
)

type journalSlowModel struct {
	profile types.ModelProfile
	delay   time.Duration

	mu    sync.Mutex
	calls int
}

func (m *journalSlowModel) Profile() types.ModelProfile { return m.profile }

func (m *journalSlowModel) callsMade() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func (m *journalSlowModel) Generate(ctx context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.mu.Lock()
		m.calls++
		m.mu.Unlock()
		if !yield(types.ModelChunk{Kind: types.DeltaReasoning, Delta: "thinking"}, nil) {
			return
		}
		select {
		case <-time.After(m.delay):
		case <-ctx.Done():
			yield(types.ModelChunk{}, ctx.Err())
			return
		}
		yield(types.ModelChunk{Kind: types.DeltaText, Delta: "slow answer"}, nil)
	}
}

type journalFastModel struct {
	profile types.ModelProfile

	mu    sync.Mutex
	calls int
}

func (m *journalFastModel) Profile() types.ModelProfile { return m.profile }

func (m *journalFastModel) callsMade() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func (m *journalFastModel) Generate(ctx context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.mu.Lock()
		m.calls++
		m.mu.Unlock()
		yield(types.ModelChunk{Kind: types.DeltaText, Delta: "fast answer"}, nil)
	}
}

func streamingProfile(name string) types.ModelProfile {
	return types.ModelProfile{
		Name: name,
		Caps: types.Caps{Streaming: true},
	}
}

func TestModelStepJournal(t *testing.T) {
	t.Run("chains.hedge-single-journal-step", func(t *testing.T) {
		slow := &journalSlowModel{profile: streamingProfile("primary"), delay: 150 * time.Millisecond}
		fast := &journalFastModel{profile: streamingProfile("fast")}
		journal := stores.NewMemoryJournal()
		spec := NativeSpec{
			Request: FlowRequest{Name: "chat"},
			Profile: "primary",
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
			},
		}
		router, rerr := route.NewRouter([]types.Model{slow, fast})
		if rerr != nil {
			t.Fatalf("router: %v", rerr)
		}
		fallback := route.Fallback(router, func(m types.Model) types.ModelFunc {
			return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				build, ok := chains.AttemptTerminalFrom(ctx)
				if !ok {
					return m.Generate(ctx, req)
				}
				return build(m)(ctx, req)
			}
		})
		fallbackMW := func(next types.ModelFunc) types.ModelFunc {
			_ = next
			return fallback
		}
		opts := []Option{
			AllowAnonymous(),
			WithModels(slow, fast),
			WithNativeAgent(spec),
			WithModelMiddleware(
				hedge.New(hedge.HedgePolicy{After: 20 * time.Millisecond, Targets: router.Eligible}),
				fallbackMW,
			),
			WithStores(stores.Stores{
				SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
				Runs:        stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now), stores.WithMemoryRunInfo(types.RunInfoFrom)),
				Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(time.Now), stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom)),
				Journal:     journal,
			}),
		}
		stack, err := testBuild(opts...)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		conv, err := NewNativeConversation(stack, "chat",
			WithConversationRuns(stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now), stores.WithMemoryRunInfo(types.RunInfoFrom))),
			WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
		)
		if err != nil {
			t.Fatalf("new conversation: %v", err)
		}
		ctx := types.WithRunInfo(
			types.WithPrincipal(context.Background(), types.Principal{Tenant: "t1", Subject: "u1"}),
			types.RunInfo{Flow: "chat", SessionID: "s1", RunID: "r1", RootRunID: "r1"},
		)
		for ev, serr := range conv.Send(ctx, "s1", types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}) {
			_ = ev
			if serr != nil {
				t.Fatalf("send: %v", serr)
			}
		}
		if got := slow.callsMade(); got != 1 {
			t.Fatalf("slow calls = %d, want 1", got)
		}
		if got := fast.callsMade(); got != 1 {
			t.Fatalf("fast calls = %d, want 1", got)
		}
		entries, err := journal.ByFingerprint(ctx, "s1", "model:1")
		if err != nil {
			t.Fatalf("by fingerprint: %v", err)
		}
		if len(entries) != 1 {
			t.Fatalf("journal entries = %d, want one model step", len(entries))
		}
		e := entries[0]
		if e.State != stores.Completed {
			t.Fatalf("entry state = %v, want completed", e.State)
		}
		if e.Attempts != 2 {
			t.Fatalf("attempts = %d, want 2 on a hedged pair", e.Attempts)
		}
		if e.Endpoint != "fast" {
			t.Fatalf("endpoint = %q, want the winner fast", e.Endpoint)
		}

		// A re-drive that finds the completed entry replays the winner's
		// response instead of re-issuing the pair.
		for ev, rerr := range conv.Send(ctx, "s1", types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "again"}}}) {
			_ = ev
			if rerr != nil {
				t.Fatalf("re-send: %v", rerr)
			}
		}
		if got := slow.callsMade(); got != 1 {
			t.Fatalf("slow calls after replay = %d, want still 1", got)
		}
		if got := fast.callsMade(); got != 1 {
			t.Fatalf("fast calls after replay = %d, want still 1", got)
		}
	})
}

func TestRecipeAttemptHandles(t *testing.T) {
	t.Run("chains-recipe-handles-visible-from-outer-middleware", func(t *testing.T) {
		fast := &journalFastModel{profile: streamingProfile("fast")}
		var (
			term   bool
			hooked bool
			wrap   bool
		)
		outer := func(next types.ModelFunc) types.ModelFunc {
			return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				_, term = chains.AttemptTerminalFrom(ctx)
				_, hooked = chains.AttemptAdmissionFrom(ctx)
				_, wrap = chains.AttemptSuccessorFrom(ctx)
				return next(ctx, req)
			}
		}
		hook := func(_ types.ModelProfile, _ string, next types.ModelFunc) types.ModelFunc {
			return next
		}
		s, err := testBuild(WithModels(fast), WithModelMiddleware(outer), WithAttemptAdmission(hook))
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		rc, err := s.RecipeModel("fast")
		if err != nil {
			t.Fatalf("RecipeModel: %v", err)
		}
		for _, err := range rc.Call(context.Background(), types.ModelRequest{}) {
			if err != nil {
				t.Fatalf("recipe call: %v", err)
			}
		}
		if !term || !hooked || !wrap {
			t.Fatalf("handles = terminal %v admission %v successor %v, want all visible from the outer middleware", term, hooked, wrap)
		}
	})
}

func TestRoutedSuccessorSlotRelease(t *testing.T) {
	t.Run("chains-routed-successor-dispatch", func(t *testing.T) {
		var (
			mu    sync.Mutex
			event []string
		)
		note := func(line string) {
			mu.Lock()
			defer mu.Unlock()
			event = append(event, line)
		}
		deprecatedErr := &types.ModelError{Class: types.ClassDeprecated, Provider: "a"}
		old := &supervisionModel{
			profile: types.ModelProfile{Name: "a", Successor: "s"},
			gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				note("enter a")
				return yield(types.ModelChunk{}, deprecatedErr)
			},
		}
		succ := &supervisionModel{
			profile: types.ModelProfile{Name: "s"},
			gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				note("enter s")
				return yield(types.ModelChunk{Kind: types.DeltaText, Delta: "s-answer"}, nil)
			},
		}
		spare := &supervisionModel{
			profile: types.ModelProfile{Name: "b"},
			gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
				note("enter b")
				return yield(types.ModelChunk{Kind: types.DeltaText, Delta: "b-answer"}, nil)
			},
		}
		router, rerr := route.NewRouter([]types.Model{old, spare})
		if rerr != nil {
			t.Fatalf("router: %v", rerr)
		}
		fallbackStep := chains.Step[types.ModelMiddleware]{
			Name: "route",
			Kind: chains.KindFallback,
			Use: func(next types.ModelFunc) types.ModelFunc {
				_ = next
				return route.Fallback(router, gateAttempt(t, note))
			},
		}
		sink := &sunsetSink{}
		hook := func(profile types.ModelProfile, _ string, next types.ModelFunc) types.ModelFunc {
			note("admit " + profile.Name)
			return next
		}
		spec := nativeSpec("agent", "a")
		spec.ModelChain = chains.ModelChain{fallbackStep}
		s, err := testBuild(WithModels(old, succ, spare), WithTelemetry(sink), WithAttemptAdmission(hook), WithNativeAgent(spec))
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		cfg, ok := s.resolvedNative("agent")
		if !ok {
			t.Fatal("flow not resolved")
		}
		tc := s.nativeTurnConfig(cfg)
		var chunks []types.ModelChunk
		for c, err := range tc.model(context.Background(), types.ModelRequest{}) {
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			chunks = append(chunks, c)
		}
		if len(chunks) != 1 || chunks[0].Delta != "s-answer" {
			t.Fatalf("chunks = %v, want the successor's answer", chunks)
		}
		if got := old.entries(); got != 1 {
			t.Fatalf("primary entries = %d, want 1", got)
		}
		if got := succ.entries(); got != 1 {
			t.Fatalf("successor entries = %d, want 1", got)
		}
		if got := spare.entries(); got != 0 {
			t.Fatalf("spare entries = %d, want 0", got)
		}
		want := []string{"slot a", "admit a", "enter a", "release a", "admit s", "enter s"}
		mu.Lock()
		got := append([]string(nil), event...)
		mu.Unlock()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("events = %v, want %v", got, want)
		}
		counts := deprecationCounts(sink)
		routed, ok := counts[metricDeprecatedRoute]
		if !ok || len(routed) != 1 ||
			!profileHasAttr(routed[0], types.KeyModelProfile, "a") ||
			!profileHasAttr(routed[0], "successor", "s") {
			t.Fatalf("deprecated_routed = %+v, want one emission for a->s", routed)
		}
	})
}

// gateAttempt emulates the per-endpoint gate: it applies the context
// successor wrapper outside the slot, acquires one admission through the
// context hook and drops the hook for the terminal inside the slot.
func gateAttempt(t *testing.T, note func(string)) func(types.Model) types.ModelFunc {
	t.Helper()
	return func(m types.Model) types.ModelFunc {
		return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			build, ok := chains.AttemptTerminalFrom(ctx)
			if !ok {
				t.Error("run context carries no attempt terminal builder")
				return m.Generate(ctx, req)
			}
			hook, hasHook := chains.AttemptAdmissionFrom(ctx)
			gate := func(c context.Context, r types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					note("slot " + m.Profile().Name)
					defer note("release " + m.Profile().Name)
					run := build(m)
					if hasHook {
						run = hook(m.Profile(), providerKeyID(m), func(sc context.Context, sr types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
							return build(m)(chains.WithAttemptAdmission(sc, nil), sr)
						})
					}
					for c, err := range run(c, r) {
						if !yield(c, err) {
							return
						}
					}
				}
			}
			attempt := gate
			if wrap, ok := chains.AttemptSuccessorFrom(ctx); ok {
				attempt = wrap(m, gate, nil)
			}
			return attempt(ctx, req)
		}
	}
}
