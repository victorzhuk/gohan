package std_test

import (
	"context"
	"fmt"
	"iter"
	"slices"
	"sync"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/hedge"
	"github.com/victorzhuk/gohan/std/route"
)

// scriptedNativeModel serves one scripted stream per provider entry; a
// missing script answers "late". The entry marker reports each provider
// invocation in order.
type scriptedNativeModel struct {
	mu      sync.Mutex
	name    string
	scripts []func(y func(types.ModelChunk, error) bool)
	entries []string
	ordinal int
}

func (m *scriptedNativeModel) Profile() types.ModelProfile {
	return types.ModelProfile{Name: m.name, MaxInFlight: 1, Caps: types.Caps{Streaming: true}}
}

func (m *scriptedNativeModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.mu.Lock()
		m.ordinal++
		i := m.ordinal
		m.mu.Unlock()
		m.note(fmt.Sprintf("%s/%d", m.name, i))
		var script func(y func(types.ModelChunk, error) bool)
		if i <= len(m.scripts) {
			script = m.scripts[i-1]
		}
		if script == nil {
			yield(types.ModelChunk{Kind: types.DeltaText, Delta: "late"}, nil)
			return
		}
		script(yield)
	}
}

func (m *scriptedNativeModel) note(mark string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries = append(m.entries, mark)
}

func (m *scriptedNativeModel) marks() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.entries...)
}

func assembleReq(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
	return types.ModelRequest{Messages: slices.Clone(in.History)}, nil
}

// waitEntry receives one provider entry marker within a fixed bound, so a
// regression fails fast instead of blocking until the package timeout.
func waitEntry(t *testing.T, ch <-chan string, want, what string) {
	t.Helper()
	select {
	case got := <-ch:
		if got != want {
			t.Fatalf("%s = %q, want %q", what, got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("%s never observed within the bound", what)
	}
}

// waitHook consumes one admission-hook entry signal within a fixed bound.
func waitHook(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("%s never entered the admission hook within the bound", what)
	}
}

// TestNativeRoutedHookShare drives the public native entry: the routed
// agent fails over a to the selected b, a direct RecipeModel("b") call
// queues on the same cap-one slot through the installed admission hook
// while the routed provider holds it, and every provider invocation owns
// the slot alone.
func TestNativeRoutedHookShare(t *testing.T) {
	t.Run("routed and recipe share one slot", func(t *testing.T) {
		var mu sync.Mutex
		live, maxLive, grants := 0, 0, 0
		var grantedIDs []string
		hookEntered := make(chan struct{}, 8)
		slot := make(chan struct{}, 1)
		hook := func(p types.ModelProfile, key string, next types.ModelFunc) types.ModelFunc {
			return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					mu.Lock()
					grantedIDs = append(grantedIDs, p.Name+"/"+key)
					mu.Unlock()
					hookEntered <- struct{}{}
					slot <- struct{}{}
					mu.Lock()
					grants++
					live++
					if live > maxLive {
						maxLive = live
					}
					mu.Unlock()
					defer func() {
						mu.Lock()
						live--
						mu.Unlock()
						<-slot
					}()
					for chunk, err := range next(ctx, req) {
						if !yield(chunk, err) {
							return
						}
					}
				}
			}
		}

		entered := make(chan string, 8)
		hold := make(chan struct{})
		rateLimited := &types.ModelError{Class: types.ClassRateLimited, Provider: "a"}
		am := &scriptedNativeModel{name: "a", scripts: []func(y func(types.ModelChunk, error) bool){
			func(y func(types.ModelChunk, error) bool) {
				entered <- "a"
				y(types.ModelChunk{}, rateLimited)
			},
		}}
		bm := &scriptedNativeModel{name: "b", scripts: []func(y func(types.ModelChunk, error) bool){
			func(y func(types.ModelChunk, error) bool) {
				entered <- "b-routed"
				<-hold
				y(types.ModelChunk{Kind: types.DeltaText, Delta: "routed-b"}, nil)
			},
			func(y func(types.ModelChunk, error) bool) {
				entered <- "b-recipe"
				y(types.ModelChunk{Kind: types.DeltaText, Delta: "recipe-b"}, nil)
			},
		}}

		r, err := route.NewRouter([]types.Model{am, bm})
		if err != nil {
			t.Fatalf("router: %v", err)
		}
		sessions := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
		s, err := testBuild(append(std.Defaults(),
			gohan.WithStores(stores.Stores{SessionLog: sessions}),
			gohan.WithModels(am, bm),
			gohan.WithAttemptAdmission(hook),
			gohan.WithNativeAgent(gohan.NativeSpec{
				Request:    gohan.FlowRequest{Name: "routed"},
				Profile:    "a",
				Assemble:   assembleReq,
				ModelChain: std.ModelChain(r, std.WithHedgePolicy(hedge.HedgePolicy{Disabled: true})),
			}),
		)...)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		conv, err := gohan.NewNativeConversation(s, "routed",
			gohan.WithConversationRuns(stores.NewMemoryRuns()),
			gohan.WithConversationEventLog(stores.NewMemoryEventLog()),
		)
		if err != nil {
			t.Fatalf("conversation: %v", err)
		}
		rc, err := s.RecipeModel("b")
		if err != nil {
			t.Fatalf("RecipeModel: %v", err)
		}

		ctx := types.WithPrincipal(context.Background(), types.Principal{
			Tenant:  "local",
			Subject: "tester",
			Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite},
		})

		type sendResult struct {
			deltas []string
			err    error
		}
		routedDone := make(chan sendResult, 1)
		go func() {
			var res sendResult
			for ev, err := range conv.Send(ctx, "routed", types.Message{
				Role:   types.RoleUser,
				Blocks: []types.Block{types.Text{Text: "go"}},
			}) {
				if err != nil {
					res.err = err
					break
				}
				if td, ok := ev.(types.TextDelta); ok {
					res.deltas = append(res.deltas, td.Delta)
				}
			}
			routedDone <- res
		}()
		waitEntry(t, entered, "a", "first provider entry")
		waitHook(t, hookEntered, "the failed a attempt")
		waitEntry(t, entered, "b-routed", "second provider entry")
		waitHook(t, hookEntered, "the routed selected b attempt")

		recipeDone := make(chan []string, 1)
		go func() {
			var deltas []string
			var callErr error
			for chunk, err := range rc.Call(ctx, types.ModelRequest{}) {
				if err != nil {
					callErr = err
					break
				}
				if chunk.Kind == types.DeltaText {
					deltas = append(deltas, chunk.Delta)
				}
			}
			if callErr != nil {
				deltas = append(deltas, "ERR")
			}
			recipeDone <- deltas
		}()
		// Every earlier hook entry is consumed, so the next signal is the
		// recipe's own: it entered the hook while the routed provider
		// alone held the cap-one slot and can acquire only after the
		// routed stream released.
		waitHook(t, hookEntered, "the direct recipe call")
		select {
		case got := <-recipeDone:
			t.Fatalf("recipe call completed while the routed provider held the slot: %v", got)
		case <-time.After(5 * time.Millisecond):
		}

		close(hold)
		var send sendResult
		select {
		case send = <-routedDone:
		case <-time.After(2 * time.Second):
			t.Fatal("routed send never settled within the bound")
		}
		if send.err != nil {
			t.Fatalf("routed send: %v", send.err)
		}
		if !slices.Contains(send.deltas, "routed-b") {
			t.Fatalf("routed deltas = %v, want the selected b answer", send.deltas)
		}
		var recipe []string
		select {
		case recipe = <-recipeDone:
		case <-time.After(2 * time.Second):
			t.Fatal("recipe call never settled within the bound")
		}
		if !slices.Equal(recipe, []string{"recipe-b"}) {
			t.Fatalf("recipe deltas = %v, want the direct b answer", recipe)
		}
		if got := bm.marks(); !slices.Equal(got, []string{"b/1", "b/2"}) {
			t.Fatalf("b provider marks = %v, want the routed attempt then the recipe attempt", got)
		}
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(grantedIDs, []string{"a/", "b/", "b/"}) {
			t.Fatalf("hook grants = %v, want one per provider invocation on the same anonymous key", grantedIDs)
		}
		if grants != 3 {
			t.Fatalf("hook grants = %d, want three provider invocations", grants)
		}
		if maxLive != 1 {
			t.Fatalf("max live slots = %d, want one cap-one slot shared with no overlap", maxLive)
		}
	})
}
