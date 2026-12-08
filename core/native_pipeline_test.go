package gohan

import (
	"context"
	"errors"
	"iter"
	"reflect"
	"sync"
	"testing"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/route"
)

// pipelineTrace records the witness events in entry order.
type pipelineTrace struct {
	mu     sync.Mutex
	events []string
}

func (t *pipelineTrace) add(event string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.events = append(t.events, event)
}

func (t *pipelineTrace) got() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.events...)
}

// witnessModel is one actual provider model: entering its stream records
// the candidate identity the attempt terminal builder selected.
type witnessModel struct {
	profile types.ModelProfile
	trace   *pipelineTrace
	fail    bool
}

func (m *witnessModel) Profile() types.ModelProfile { return m.profile }

func (m *witnessModel) Generate(_ context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.trace.add("provider " + m.profile.Name)
		if m.fail {
			yield(types.ModelChunk{}, &types.ModelError{Class: types.ClassTransient, Provider: m.profile.Name})
			return
		}
		yield(types.ModelChunk{Kind: types.DeltaText, Delta: m.profile.Name}, nil)
	}
}

// TestNativeModelPipeline is the core owner witness for
// chains.standard-chain-canonical-order: the resolved native flow keeps
// the registered chain order, the stack middleware wraps the composed
// chain outermost, and the run context carries the terminal builder the
// chain steps use to select and supervise actual models.
func TestNativeModelPipeline(t *testing.T) {
	t.Run("chains.standard-chain-canonical-order", func(t *testing.T) {
		tr := &pipelineTrace{}
		primary := &witnessModel{
			profile: profile("primary", true),
			trace:   tr,
			fail:    true,
		}
		secondary := &witnessModel{
			profile: profile("secondary", true),
			trace:   tr,
		}
		user := func(next types.ModelFunc) types.ModelFunc {
			return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					tr.add("user")
					for chunk, err := range next(ctx, req) {
						if !yield(chunk, err) {
							return
						}
					}
				}
			}
		}
		step := chains.Step[types.ModelMiddleware]{
			Name: "witness",
			Kind: chains.KindUser,
			Use: func(next types.ModelFunc) types.ModelFunc {
				return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
					return func(yield func(types.ModelChunk, error) bool) {
						tr.add("step")
						build, ok := chains.AttemptTerminalFrom(ctx)
						if !ok {
							t.Error("run context carries no attempt terminal builder")
							return
						}
						tr.add("select primary")
						for chunk, err := range build(primary)(ctx, req) {
							if err == nil {
								if !yield(chunk, err) {
									return
								}
								continue
							}
							tr.add("select secondary")
							for chunk, err := range build(secondary)(ctx, req) {
								if !yield(chunk, err) {
									return
								}
							}
							return
						}
					}
				}
			},
		}
		spec := nativeSpec("agent", "primary")
		spec.ModelChain = chains.ModelChain{step}
		s, err := testBuild(
			WithModels(primary, secondary),
			WithModelMiddleware(user),
			WithNativeAgent(spec),
		)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		cfg, ok := s.resolvedNative("agent")
		if !ok {
			t.Fatal("flow not resolved")
		}
		if len(cfg.modelChain) != 1 || cfg.modelChain[0].Name != "witness" || cfg.modelChain[0].Kind != chains.KindUser {
			t.Fatalf("model chain = %+v, want the registered witness step only", cfg.modelChain)
		}
		ex := s.Explain("agent")
		if len(ex.Steps) != 1 || ex.Steps[0].Name != "witness" {
			t.Fatalf("explain steps = %+v, want the registered witness step", ex.Steps)
		}

		tc := s.nativeTurnConfig(cfg)
		var chunks []types.ModelChunk
		for chunk, err := range tc.model(context.Background(), types.ModelRequest{}) {
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			chunks = append(chunks, chunk)
		}
		if len(chunks) != 1 || chunks[0].Delta != "secondary" {
			t.Fatalf("chunks = %v, want the second model's answer", chunks)
		}
		want := []string{"user", "step", "select primary", "provider primary", "select secondary", "provider secondary"}
		if got := tr.got(); !reflect.DeepEqual(got, want) {
			t.Fatalf("trace = %v, want %v", got, want)
		}
	})
}

func TestNativeRoutedTailDispatch(t *testing.T) {
	t.Run("chains-downstream-step-runs-per-candidate", func(t *testing.T) {
		tr := &pipelineTrace{}
		first := &witnessModel{profile: profile("first", true), trace: tr, fail: true}
		second := &witnessModel{profile: profile("second", true), trace: tr}
		router, rerr := route.NewRouter([]types.Model{first, second})
		if rerr != nil {
			t.Fatalf("router: %v", rerr)
		}
		fallbackStep := chains.Step[types.ModelMiddleware]{
			Name: "route",
			Kind: chains.KindFallback,
			Use: func(next types.ModelFunc) types.ModelFunc {
				_ = next
				return route.Fallback(router, func(m types.Model) types.ModelFunc {
					return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
						build, ok := chains.AttemptTerminalFrom(ctx)
						if !ok {
							t.Error("run context carries no attempt terminal builder")
							return m.Generate(ctx, req)
						}
						tr.add("route " + m.Profile().Name)
						return build(m)(ctx, req)
					}
				})
			},
		}
		tail := chains.Step[types.ModelMiddleware]{
			Name: "tail",
			Kind: chains.KindUser,
			Use: func(next types.ModelFunc) types.ModelFunc {
				return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
					return func(yield func(types.ModelChunk, error) bool) {
						m, ok := chains.AttemptModelFrom(ctx)
						if !ok {
							t.Error("selected endpoint missing from the tail context")
						} else {
							tr.add("tail " + m.Profile().Name)
						}
						for c, err := range next(ctx, req) {
							if !yield(c, err) {
								return
							}
						}
					}
				}
			},
		}
		spec := nativeSpec("agent", "first")
		spec.ModelChain = chains.ModelChain{fallbackStep, tail}
		s, err := testBuild(WithModels(first, second), WithNativeAgent(spec))
		if err != nil {
			t.Fatalf("Build: %v", err)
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
		if len(chunks) != 1 || chunks[0].Delta != "second" {
			t.Fatalf("chunks = %v, want the second model's answer", chunks)
		}
		want := []string{"route first", "tail first", "provider first", "route second", "tail second", "provider second"}
		if got := tr.got(); !reflect.DeepEqual(got, want) {
			t.Fatalf("trace = %v, want %v", got, want)
		}
	})
}

func TestNativeAttemptHandles(t *testing.T) {
	t.Run("chains-handles-visible-from-outer-middleware", func(t *testing.T) {
		var (
			term    bool
			hooked  bool
			wrapped bool
		)
		outer := func(next types.ModelFunc) types.ModelFunc {
			return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				_, term = chains.AttemptTerminalFrom(ctx)
				_, hooked = chains.AttemptAdmissionFrom(ctx)
				_, wrapped = chains.AttemptSuccessorFrom(ctx)
				return next(ctx, req)
			}
		}
		hook := func(_ types.ModelProfile, _ string, next types.ModelFunc) types.ModelFunc {
			return next
		}
		m := &witnessModel{profile: profile("primary", true), trace: &pipelineTrace{}}
		spec := nativeSpec("agent", "primary")
		s, err := testBuild(WithModels(m), WithModelMiddleware(outer), WithAttemptAdmission(hook), WithNativeAgent(spec))
		if err != nil {
			t.Fatalf("Build: %v", err)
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
		if len(chunks) != 1 {
			t.Fatalf("chunks = %d, want one", len(chunks))
		}
		if !term || !hooked || !wrapped {
			t.Fatalf("handles = terminal %v admission %v successor %v, want all visible from the outer middleware", term, hooked, wrapped)
		}
		if _, ok := chains.AttemptAdmissionFrom(chains.WithAttemptAdmission(context.Background(), nil)); ok {
			t.Errorf("typed nil admission hook reported present")
		}
	})
}

func TestStackMiddlewareLazy(t *testing.T) {
	t.Run("chains-stack-middleware-lazy", func(t *testing.T) {
		composed := 0
		counting := func(next types.ModelFunc) types.ModelFunc {
			composed++
			return next
		}
		panicking := func(next types.ModelFunc) types.ModelFunc {
			panic("middleware boom")
		}
		m := &witnessModel{profile: profile("primary", true), trace: &pipelineTrace{}}
		spec := nativeSpec("agent", "primary")
		s, err := testBuild(WithModels(m), WithModelMiddleware(counting, nil, panicking), WithNativeAgent(spec))
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		cfg, ok := s.resolvedNative("agent")
		if !ok {
			t.Fatal("flow not resolved")
		}
		tc := s.nativeTurnConfig(cfg)
		var callErr error
		for _, err := range tc.model(context.Background(), types.ModelRequest{}) {
			if err != nil {
				callErr = err
			}
		}
		var se *types.StepError
		if !errors.As(callErr, &se) || se.Step != "model-middleware-2" {
			t.Fatalf("err = %v, want StepError{model-middleware-2}", callErr)
		}
		if composed != 1 {
			t.Fatalf("compositions = %d, want one per call", composed)
		}
		for _, err := range tc.model(context.Background(), types.ModelRequest{}) {
			_ = err
		}
		if composed != 2 {
			t.Fatalf("compositions = %d, want one construction per call", composed)
		}
	})
}
