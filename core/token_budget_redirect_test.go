package gohan

import (
	"context"
	"iter"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/limit"
	"github.com/victorzhuk/gohan/std/route"
)

func tokenBudgetLimits(tokens int) types.RunLimits {
	return types.RunLimits{
		MaxTurns:            8,
		MaxToolCalls:        50,
		MaxWallClock:        time.Minute,
		SoftRatio:           0.8,
		MaxDepth:            2,
		MaxParallelChildren: 4,
		MaxParallelTools:    4,
		MaxTotalTokens:      tokens,
	}
}

type redirectOldModel struct{ calls atomic.Int64 }

func (m *redirectOldModel) Profile() types.ModelProfile {
	return types.ModelProfile{
		Name:      "native",
		Successor: "new",
		Pricing:   types.Pricing{Input: 1, Output: 1},
	}
}

func (m *redirectOldModel) Generate(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	m.calls.Add(1)
	return func(yield func(types.ModelChunk, error) bool) {
		yield(types.ModelChunk{}, &types.ModelError{Class: types.ClassDeprecated, Provider: "native"})
	}
}

type redirectNewModel struct {
	calls    atomic.Int64
	mu       sync.Mutex
	requests []types.ModelRequest
}

func (m *redirectNewModel) Profile() types.ModelProfile {
	return types.ModelProfile{
		Name:    "new",
		Pricing: types.Pricing{Input: 0.5, Output: 0.25},
	}
}

func (m *redirectNewModel) Generate(_ context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	m.calls.Add(1)
	m.mu.Lock()
	m.requests = append(m.requests, req)
	m.mu.Unlock()
	usage := types.Usage{InputTokens: 100, OutputTokens: 10}
	return func(yield func(types.ModelChunk, error) bool) {
		yield(types.ModelChunk{Kind: types.DeltaText, Delta: "served"}, nil)
		yield(types.ModelChunk{Finish: types.FinishStop, Usage: &usage}, nil)
	}
}

type redirectUsageProbe struct {
	mu      sync.Mutex
	records []chains.UsageRecord
}

func (p *redirectUsageProbe) RecordUsage(_ context.Context, r chains.UsageRecord) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.records = append(p.records, r)
}

func (p *redirectUsageProbe) charged() []chains.UsageRecord {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []chains.UsageRecord
	for _, r := range p.records {
		if r.Reported {
			out = append(out, r)
		}
	}
	return out
}

func TestTokenBudgetRedirectScenarios(t *testing.T) {
	t.Run("limits.token-budget-redirect-pricing", func(t *testing.T) {
		old := &redirectOldModel{}
		succ := &redirectNewModel{}
		named := tokenBudgetLimits(150)

		var settledTokens atomic.Int64
		var sawLedger atomic.Bool
		observe := func(next types.ModelFunc) types.ModelFunc {
			return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					st, hasLedger := chains.LimitsStateFrom(ctx)
					for chunk, err := range next(ctx, req) {
						if !yield(chunk, err) {
							return
						}
					}
					if hasLedger {
						sawLedger.Store(true)
						settledTokens.Store(st.TreeTokens())
					}
				}
			}
		}
		_, conv := nrrStack(t, old, &bookTool{}, &nrrNoteTool{}, nil, nil,
			WithModelMiddleware(observe, limit.Limits(types.RunLimits{}, types.Pricing{Input: 1, Output: 1})),
			WithModels(succ),
			WithLimits("chat", named),
		)

		var (
			done    types.Done
			doneOK  bool
			sendErr error
		)
		for ev, err := range conv.Send(nrrCtx(), "s1", nlUser("go")) {
			if err != nil {
				sendErr = err
				break
			}
			if d, ok := ev.(types.Done); ok {
				done, doneOK = d, true
			}
		}
		if sendErr != nil {
			t.Fatalf("send: %v", sendErr)
		}
		if !doneOK || done.Reason != types.StopCompleted {
			t.Fatalf("done = %+v ok=%v, want the completed run", done, doneOK)
		}
		if math.Abs(done.Cost-52.5) > 1e-9 {
			t.Fatalf("done cost = %g, want the successor-priced 52.5", done.Cost)
		}
		if calls := old.calls.Load(); calls != 1 {
			t.Fatalf("old provider calls = %d, want 1", calls)
		}
		if calls := succ.calls.Load(); calls != 1 {
			t.Fatalf("successor provider calls = %d, want 1", calls)
		}
		if !sawLedger.Load() {
			t.Fatal("the run carried no ledger, the settled-token check read nothing")
		}
		if got := settledTokens.Load(); got != 110 {
			t.Fatalf("settled tokens = %d, want exactly the successor's 110", got)
		}
	})

	t.Run("limits.recipe-redirect-governed", func(t *testing.T) {
		old := &redirectOldModel{}
		succ := &redirectNewModel{}
		named := tokenBudgetLimits(150)

		var (
			seenMu   sync.Mutex
			profiles []string
		)
		observe := func(next types.ModelFunc) types.ModelFunc {
			return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					defer func() {
						if a, ok := chains.AttemptFrom(ctx); ok {
							if p, ok := a.Served(); ok {
								seenMu.Lock()
								profiles = append(profiles, p.Name)
								seenMu.Unlock()
							}
						}
					}()
					for chunk, err := range next(ctx, req) {
						if !yield(chunk, err) {
							return
						}
					}
				}
			}
		}
		govern := func(next types.ModelFunc) types.ModelFunc {
			return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				req.System = append(append([]types.Block(nil), req.System...),
					types.Text{Text: "per-attempt-governance"})
				return next(ctx, req)
			}
		}
		flowGovern := func(next types.ModelFunc) types.ModelFunc {
			return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				req.System = append(append([]types.Block(nil), req.System...),
					types.Text{Text: "flow-attempt-governance"})
				return next(ctx, req)
			}
		}
		runs := stores.NewMemoryRuns(
			stores.WithMemoryRunClock(time.Now),
			stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
				p, ok := types.PrincipalFrom(ctx)
				return types.RunInfo{Principal: p}, ok
			}),
		)
		stack, err := testBuild(
			WithStores(stores.Stores{
				SessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
				Runs:       runs,
				Checkpoints: stores.NewMemoryCheckpoints(
					stores.WithMemoryCheckpointClock(time.Now),
					stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
					stores.WithMemoryCheckpointRuns(runs),
				),
			}),
			WithModels(old),
			WithNativeAgent(NativeSpec{
				Request: FlowRequest{Name: "chat"},
				Profile: "native",
				Tools:   []types.Tool{&bookTool{}, &nrrNoteTool{}},
				Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
					return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
				},
				ModelChain: chains.ModelChain{{
					Name: "flow-governance",
					Kind: chains.KindUser,
					Use:  flowGovern,
				}},
			}),
			WithModelMiddleware(govern, limit.Limits(types.RunLimits{}, types.Pricing{Input: 1, Output: 1}), observe),
			WithModels(succ),
			WithLimits("chat", named),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		rc, err := stack.RecipeModelFor("native", "chat")
		if err != nil {
			t.Fatalf("RecipeModelFor: %v", err)
		}
		st := chains.NewLimitsState()
		probe := &redirectUsageProbe{}
		ctx := chains.WithUsageRecorder(
			chains.WithLimitsState(chains.WithRunLimits(context.Background(), named), st), probe)
		for _, callErr := range rc.Call(ctx, types.ModelRequest{}) {
			if callErr != nil {
				t.Fatalf("call: %v", callErr)
			}
		}

		seenMu.Lock()
		gotProfiles := append([]string(nil), profiles...)
		seenMu.Unlock()
		if len(gotProfiles) != 2 || gotProfiles[0] != "native" || gotProfiles[1] != "new" {
			t.Fatalf("middleware observed profiles = %v, want native then new", gotProfiles)
		}
		if got := old.calls.Load(); got != 1 {
			t.Fatalf("old provider calls = %d, want 1", got)
		}
		if got := succ.calls.Load(); got != 1 {
			t.Fatalf("successor provider calls = %d, want 1", got)
		}
		succ.mu.Lock()
		reqs := append([]types.ModelRequest(nil), succ.requests...)
		succ.mu.Unlock()
		if len(reqs) != 1 {
			t.Fatalf("successor requests = %d, want 1", len(reqs))
		}
		markers := map[string]int{}
		for _, blk := range reqs[0].System {
			if text, ok := blk.(types.Text); ok {
				markers[text.Text]++
			}
		}
		if markers["per-attempt-governance"] != 1 {
			t.Fatalf("successor request system = %v, want one stack middleware marker", reqs[0].System)
		}
		if markers["flow-attempt-governance"] != 1 {
			t.Fatalf("successor request system = %v, want one flow middleware marker", reqs[0].System)
		}
		if math.Abs(st.Cost()-52.5) > 1e-9 {
			t.Fatalf("ledger cost = %g, want the successor-priced 52.5", st.Cost())
		}
		if got := st.TreeTokens(); got != 110 {
			t.Fatalf("ledger tokens = %d, want exactly the successor's 110", got)
		}
		charged := probe.charged()
		if len(charged) != 1 {
			t.Fatalf("charged settlements = %d (%+v), want exactly one", len(charged), charged)
		}
		if charged[0].Profile != "new" || math.Abs(charged[0].Cost-52.5) > 1e-9 {
			t.Fatalf("charged settlement = %+v, want the successor at 52.5", charged[0])
		}
		if got := charged[0].Usage.InputTokens + charged[0].Usage.OutputTokens; got != 110 {
			t.Fatalf("charged tokens = %d, want 110", got)
		}
	})

	t.Run("routed recipe uses selected model and pricing", func(t *testing.T) {
		base := &supervisionModel{
			profile: types.ModelProfile{Name: "base", Pricing: types.Pricing{Input: 1, Output: 1}},
			gen: func(_ context.Context, yield func(types.ModelChunk, error) bool) bool {
				return yield(types.ModelChunk{Kind: types.DeltaText, Delta: "base"}, nil)
			},
		}
		selected := &redirectNewModel{}
		router, err := route.NewRouter([]types.Model{selected})
		if err != nil {
			t.Fatalf("router: %v", err)
		}
		fallback := chains.Step[types.ModelMiddleware]{
			Name: "route",
			Kind: chains.KindFallback,
			Use: func(next types.ModelFunc) types.ModelFunc {
				_ = next
				return route.Fallback(router, func(m types.Model) types.ModelFunc {
					return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
						build, ok := chains.AttemptTerminalFrom(ctx)
						if !ok {
							return m.Generate(ctx, req)
						}
						return build(m)(ctx, req)
					}
				})
			},
		}
		var admitted []string
		admit := func(profile types.ModelProfile, key string, next types.ModelFunc) types.ModelFunc {
			admitted = append(admitted, profile.Name+"/"+key)
			return next
		}
		named := tokenBudgetLimits(150)
		stack, err := testBuild(
			WithModels(base, selected),
			WithNativeAgent(NativeSpec{
				Request:     FlowRequest{Name: "chat"},
				Profile:     "base",
				Instruction: []types.Block{types.Text{Text: "recipe-flow"}},
				ModelChain:  chains.ModelChain{fallback},
			}),
			WithModelMiddleware(limit.Limits(types.RunLimits{}, types.Pricing{Input: 1, Output: 1})),
			WithAttemptAdmission(admit),
			WithLimits("chat", named),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		rc, err := stack.RecipeModelFor("base", "chat")
		if err != nil {
			t.Fatalf("RecipeModelFor: %v", err)
		}
		st := chains.NewLimitsState()
		probe := &redirectUsageProbe{}
		ctx := chains.WithUsageRecorder(
			chains.WithLimitsState(chains.WithRunLimits(context.Background(), named), st), probe)
		for _, callErr := range rc.Call(ctx, types.ModelRequest{}) {
			if callErr != nil {
				t.Fatalf("call: %v", callErr)
			}
		}
		if got := base.entries(); got != 0 {
			t.Fatalf("default model calls = %d, want the routed selection only", got)
		}
		if got := selected.calls.Load(); got != 1 {
			t.Fatalf("selected model calls = %d, want 1", got)
		}
		if len(admitted) != 1 || admitted[0] != "new/" {
			t.Fatalf("admissions = %v, want exactly one for the selected profile", admitted)
		}
		selected.mu.Lock()
		reqs := append([]types.ModelRequest(nil), selected.requests...)
		selected.mu.Unlock()
		if len(reqs) != 1 || len(reqs[0].System) != 1 || reqs[0].System[0].(types.Text).Text != "recipe-flow" {
			t.Fatalf("selected request = %+v, want the flow instruction", reqs)
		}
		if math.Abs(st.Cost()-52.5) > 1e-9 {
			t.Fatalf("ledger cost = %g, want the selected profile's 52.5", st.Cost())
		}
		charged := probe.charged()
		if len(charged) != 1 || charged[0].Profile != "new" || math.Abs(charged[0].Cost-52.5) > 1e-9 {
			t.Fatalf("charged settlement = %+v, want the selected profile at 52.5", charged)
		}
	})
}
