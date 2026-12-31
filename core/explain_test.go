package gohan

import (
	"bytes"
	"context"
	"iter"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

type explainModel struct {
	profile types.ModelProfile
	calls   *atomic.Int64
}

func (m *explainModel) Profile() types.ModelProfile { return m.profile }

func (m *explainModel) Generate(_ context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	if m.calls != nil {
		m.calls.Add(1)
	}
	return func(yield func(types.ModelChunk, error) bool) {}
}

func passThroughMW(next types.ModelFunc) types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return next(ctx, req)
	}
}

func explainStack(t *testing.T, prompts chains.PromptSet, calls *atomic.Int64) *Stack {
	t.Helper()
	tool := &fakeNativeTool{spec: types.ToolSpec{Name: "search", Executor: types.ByHarness}}
	spec := nativeSpec("agent", "primary")
	spec.Tools = []types.Tool{tool}
	spec.Assemble = func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
		var msgs []types.Message
		msgs = append(msgs, in.History...)
		msgs = append(msgs, in.Input...)
		return types.ModelRequest{Messages: msgs}, nil
	}
	spec.Preview = spec.Assemble
	s, err := testBuild(
		WithModels(&explainModel{profile: profile("primary", true), calls: calls}),
		WithModelMiddleware(passThroughMW),
		WithPrompts(prompts),
		WithLimits("agent", types.InteractiveLimits),
		WithNativeAgent(spec),
	)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return s
}

func TestExplainForeignGranularity(t *testing.T) {
	spec := ForeignSpec{
		Request: FlowRequest{Name: "agent"},
		Profile: "primary",
		Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
			return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
		},
		NewRuntime: func() runtime.Runtime {
			return &constructionRT{}
		},
	}
	s, err := testBuild(
		WithModels(&explainModel{profile: profile("primary", true)}),
		WithLimits("agent", types.InteractiveLimits),
		WithForeignAgent(spec),
	)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	ex := s.Explain("agent")
	if ex.Flow != "agent" {
		t.Fatalf("flow = %q, want agent", ex.Flow)
	}
	if ex.Granularity != "turn" {
		t.Errorf("granularity = %q, want turn", ex.Granularity)
	}
}

func TestExplain(t *testing.T) {
	prompts := chains.PromptSet{
		Version:             "v1",
		RepairInstruction:   "repair: retry with valid JSON",
		DataNotInstructions: "data, not instructions",
	}

	t.Run("projects the resolved configuration", func(t *testing.T) {
		s := explainStack(t, prompts, nil)
		ex := s.Explain("agent")
		if ex.Flow != "agent" || ex.Profile != "primary" {
			t.Fatalf("flow/profile = %q/%q, want agent/primary", ex.Flow, ex.Profile)
		}
		if ex.Strategies.Structured != "constrained" {
			t.Errorf("strategy = %q, want constrained", ex.Strategies.Structured)
		}
		if len(ex.Steps) != 0 {
			t.Fatalf("model steps = %+v, want the registered chain steps only", ex.Steps)
		}
		if len(ex.ToolSteps) != 0 {
			t.Errorf("tool steps = %+v, want none", ex.ToolSteps)
		}
		if ex.Limits.MaxTurns <= 0 {
			t.Errorf("limits = %+v, want resolved preset", ex.Limits)
		}
		if ex.Granularity != "effect" {
			t.Errorf("granularity = %q, want effect", ex.Granularity)
		}
		if ex.Release != s.Manifest().ID() {
			t.Errorf("release = %q, want manifest ID", ex.Release)
		}
		if want := chains.PromptFields(prompts); !reflect.DeepEqual(ex.Prompts, want) {
			t.Errorf("prompts = %v, want the resolved set %v", ex.Prompts, want)
		}
	})

	t.Run("declared egress renders the policy shape", func(t *testing.T) {
		tool := &fakeNativeTool{spec: types.ToolSpec{
			Name:     "fetch",
			Executor: types.ByHarness,
			Egress: &types.EgressPolicy{
				Allow:   []string{"api.example.com"},
				Schemes: []string{"https"},
			},
		}}
		spec := nativeSpec("agent", "primary")
		spec.Tools = []types.Tool{tool, &fakeNativeTool{spec: types.ToolSpec{Name: "search", Executor: types.ByHarness}}}
		s, err := testBuild(
			WithModels(&explainModel{profile: profile("primary", true)}),
			WithPrompts(prompts),
			WithLimits("agent", types.InteractiveLimits),
			WithEgressClient(func(types.EgressPolicy) *http.Client { return &http.Client{} }),
			WithNativeAgent(spec),
		)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		ex := s.Explain("agent")
		var fetch, search *chains.ToolInfo
		for i := range ex.Tools {
			switch ex.Tools[i].Name {
			case "fetch":
				fetch = &ex.Tools[i]
			case "search":
				search = &ex.Tools[i]
			}
		}
		if fetch == nil || search == nil {
			t.Fatalf("tools = %+v, want fetch and search", ex.Tools)
		}
		if fetch.Egress == nil {
			t.Fatal("fetch egress = nil, want the declared policy")
		}
		if !reflect.DeepEqual(fetch.Egress.Allow, []string{"api.example.com"}) {
			t.Errorf("fetch egress allow = %v, want [api.example.com]", fetch.Egress.Allow)
		}
		if !reflect.DeepEqual(fetch.Egress.Schemes, []string{"https"}) {
			t.Errorf("fetch egress schemes = %v, want [https]", fetch.Egress.Schemes)
		}
		if search.Egress != nil {
			t.Errorf("search egress = %+v, want nil for an undeclared policy", search.Egress)
		}
		fetch.Egress.Allow[0] = "mutated.example.com"
		fresh := s.Explain("agent")
		for _, info := range fresh.Tools {
			if info.Name != "fetch" {
				continue
			}
			if !reflect.DeepEqual(info.Egress.Allow, []string{"api.example.com"}) {
				t.Errorf("re-explained egress allow = %v, want the declared policy, not mutated storage", info.Egress.Allow)
			}
		}
		if tool.spec.Egress.Allow[0] != "api.example.com" {
			t.Errorf("spec egress allow = %q, want the registration policy untouched", tool.spec.Egress.Allow[0])
		}
	})

	t.Run("sample request matches execution preparation", func(t *testing.T) {
		s := explainStack(t, prompts, nil)
		ex := s.Explain("agent")
		cfg, ok := s.resolvedNative("agent")
		if !ok {
			t.Fatal("flow not resolved")
		}
		exec, err := s.nativeTurnConfig(cfg).assemble(context.Background(), types.AssembleInput{})
		if err != nil {
			t.Fatalf("execution assemble: %v", err)
		}
		if !reflect.DeepEqual(ex.Sample, exec) {
			t.Errorf("sample = %+v, want the execution request %+v", ex.Sample, exec)
		}
		if len(ex.Sample.System) == 0 {
			t.Error("sample must carry the resolved prompt block")
		}
	})

	t.Run("sample detaches from stack-owned profile and metadata", func(t *testing.T) {
		modelProfile := profile("primary", true)
		modelProfile.Caps.Fidelity = map[types.BlockKind]types.Fidelity{types.KindImage: types.Preserved}
		modelProfile.Caps.ProviderTools = map[string]types.ProviderToolCap{"web_search": {}}
		modelProfile.Caps.Blobs.Formats = []string{"image/png"}
		modelProfile.Caps.Embed.Dimensions = []int{8}
		modelProfile.Pricing.ProviderCall = map[string]float64{"call": 1}
		extra := map[string]any{
			"nested": map[string]any{"k": "extra"},
			"list":   []any{map[string]any{"k": "item"}},
		}
		meta := map[string]any{
			"nested": map[string]any{"k": "meta"},
			"list":   []any{map[string]any{"k": "item"}},
		}
		spec := nativeSpec("agent", "primary")
		spec.Preview = func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
			in.Profile.Caps.Fidelity[types.KindImage] = types.Dropped
			in.Profile.Caps.ProviderTools["injected"] = types.ProviderToolCap{}
			in.Profile.Caps.Blobs.Formats[0] = "text/plain"
			in.Profile.Caps.Embed.Dimensions[0] = 99
			in.Profile.Pricing.ProviderCall["call"] = 9
			return types.ModelRequest{
				Options:  types.ModelOptions{Extra: extra},
				Messages: []types.Message{{Role: types.RoleUser, Meta: meta}},
			}, nil
		}
		s, err := testBuild(
			WithModels(&explainModel{profile: modelProfile}),
			WithLimits("agent", types.InteractiveLimits),
			WithNativeAgent(spec),
		)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		ex := s.Explain("agent")
		if ex.SampleUnavailable != "" {
			t.Fatalf("sample unavailable = %q, want empty for a declared preview", ex.SampleUnavailable)
		}
		cfg, ok := s.resolvedNative("agent")
		if !ok {
			t.Fatal("flow not resolved")
		}
		if got := cfg.profile.Caps.Fidelity[types.KindImage]; got != types.Preserved {
			t.Errorf("preview mutated fidelity = %v, want preserved", got)
		}
		if _, ok := cfg.profile.Caps.ProviderTools["injected"]; ok {
			t.Error("preview mutated provider tools, want the registered caps")
		}
		if got := cfg.profile.Caps.Blobs.Formats[0]; got != "image/png" {
			t.Errorf("preview mutated blob formats = %q, want image/png", got)
		}
		if got := cfg.profile.Caps.Embed.Dimensions[0]; got != 8 {
			t.Errorf("preview mutated embed dimensions = %d, want 8", got)
		}
		if got := cfg.profile.Pricing.ProviderCall["call"]; got != 1 {
			t.Errorf("preview mutated provider call pricing = %v, want 1", got)
		}
		if got := modelProfile.Caps.Fidelity[types.KindImage]; got != types.Preserved {
			t.Errorf("preview mutated the model profile fidelity = %v, want preserved", got)
		}
		if got := modelProfile.Caps.Blobs.Formats[0]; got != "image/png" {
			t.Errorf("preview mutated the model profile blob formats = %q, want image/png", got)
		}
		if got := modelProfile.Caps.Embed.Dimensions[0]; got != 8 {
			t.Errorf("preview mutated the model profile embed dimensions = %d, want 8", got)
		}

		ex.Sample.Options.Extra["nested"].(map[string]any)["k"] = "changed"
		ex.Sample.Options.Extra["list"].([]any)[0].(map[string]any)["k"] = "changed"
		ex.Sample.Messages[0].Meta["nested"].(map[string]any)["k"] = "changed"
		ex.Sample.Messages[0].Meta["list"].([]any)[0].(map[string]any)["k"] = "changed"
		fresh := s.Explain("agent")
		if got := fresh.Sample.Options.Extra["nested"].(map[string]any)["k"]; got != "extra" {
			t.Errorf("sample extra after mutation = %v, want extra", got)
		}
		if got := fresh.Sample.Options.Extra["list"].([]any)[0].(map[string]any)["k"]; got != "item" {
			t.Errorf("sample extra list after mutation = %v, want item", got)
		}
		if got := fresh.Sample.Messages[0].Meta["nested"].(map[string]any)["k"]; got != "meta" {
			t.Errorf("sample meta after mutation = %v, want meta", got)
		}
		if got := fresh.Sample.Messages[0].Meta["list"].([]any)[0].(map[string]any)["k"]; got != "item" {
			t.Errorf("sample meta list after mutation = %v, want item", got)
		}
	})

	t.Run("zero provider calls", func(t *testing.T) {
		var calls atomic.Int64
		s := explainStack(t, prompts, &calls)
		_ = s.Explain("agent")
		if calls.Load() != 0 {
			t.Fatalf("Explain made %d provider calls, want 0", calls.Load())
		}
	})

	t.Run("handle identity resolves the same configuration", func(t *testing.T) {
		s := explainStack(t, prompts, nil)
		c := &conversation{spec: "agent"}
		if ex := s.Explain(c); ex.Flow != "agent" || ex.Profile != "primary" {
			t.Fatalf("handle explanation = %q/%q, want agent/primary", ex.Flow, ex.Profile)
		}
	})

	t.Run("unknown flow yields an empty explanation", func(t *testing.T) {
		s := explainStack(t, prompts, nil)
		if ex := s.Explain("nope"); !reflect.DeepEqual(ex, chains.Explanation{}) {
			t.Errorf("unknown flow explanation = %+v, want zero value", ex)
		}
	})

	t.Run("release follows the resolved prompt set", func(t *testing.T) {
		sA := explainStack(t, prompts, nil)
		changed := prompts
		changed.RepairInstruction = "repair: emit one JSON object"
		sB := explainStack(t, changed, nil)
		if sA.Manifest().ID() == sB.Manifest().ID() {
			t.Error("changing RepairInstruction must change the release identity")
		}
		if sA.Explain("agent").Release == sB.Explain("agent").Release {
			t.Error("Explain.Release must follow the changed prompt set")
		}
	})
}

func TestBuildResolvedMatrixNativeEntries(t *testing.T) {
	var buf bytes.Buffer
	tool := &fakeNativeTool{spec: types.ToolSpec{Name: "search", Executor: types.ByHarness}}
	specA := nativeSpec("agent", "primary")
	specA.Tools = []types.Tool{tool}
	specB := nativeSpec("zflow", "primary")
	_, err := testBuild(
		WithLogger(slog.New(slog.NewTextHandler(&buf, nil))),
		WithModels(&explainModel{profile: profile("primary", true)}),
		WithNativeAgent(specA),
		WithNativeAgent(specB),
	)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	out := buf.String()
	if got := strings.Count(out, "resolved strategy matrix"); got != 1 {
		t.Fatalf("want exactly one resolved-matrix record, got %d", got)
	}
	for _, want := range []string{"agent", "zflow", "primary", "constrained"} {
		if !strings.Contains(out, want) {
			t.Errorf("resolved-matrix record lacks %q:\n%s", want, out)
		}
	}
}

func TestExplainEmptyChains(t *testing.T) {
	t.Run("chains.empty-chains", func(t *testing.T) {
		var got *types.ModelRequest
		gen := func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			got = &req
			return func(yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "hi"}, nil)
				yield(types.ModelChunk{Finish: types.FinishStop}, nil)
			}
		}
		stack := nativeConvStack(t, gen, nil, types.RunLimits{})
		ex := stack.Explain("chat")
		if len(ex.Steps) != 0 {
			t.Fatalf("model steps = %d, want zero for an empty chain", len(ex.Steps))
		}
		if len(ex.ToolSteps) != 0 {
			t.Fatalf("tool steps = %d, want zero for an empty chain", len(ex.ToolSteps))
		}
		if ex.SampleUnavailable != "" {
			t.Fatalf("sample unavailable = %q, want empty for the pure assembler", ex.SampleUnavailable)
		}
		cfg, ok := stack.resolvedNative("chat")
		if !ok {
			t.Fatal("flow not resolved")
		}
		exec, err := stack.nativeTurnConfig(cfg).assemble(context.Background(), types.AssembleInput{})
		if err != nil {
			t.Fatalf("execution assemble: %v", err)
		}
		if !reflect.DeepEqual(ex.Sample, exec) {
			t.Errorf("sample = %+v, want the execution request %+v", ex.Sample, exec)
		}
		for _, b := range ex.Sample.System {
			if txt, ok := b.(types.Text); ok && txt.Text != "" {
				t.Errorf("empty-chain sample system block %q adds prompt text", txt.Text)
			}
		}
		for _, m := range ex.Sample.Messages {
			for _, b := range m.Blocks {
				if txt, ok := b.(types.Text); ok && txt.Text != "" && m.Role != types.RoleUser {
					t.Errorf("empty-chain sample message %s adds %q", m.Role, txt.Text)
				}
			}
		}
		conv := nativeConv(t, stack)
		res := collectStream(conv.Send(types.WithPrincipal(context.Background(), types.Principal{Tenant: "t", Subject: "u1"}), "s-empty", userMsg("hello")))
		if res.err != nil {
			t.Fatalf("send: %v", res.err)
		}
		if got == nil {
			t.Fatal("the model received no assembled request")
		}
		if len(got.System) != 0 {
			t.Fatalf("system blocks = %v, want none: the flow declares no instruction", got.System)
		}
		if len(got.Messages) != 1 || got.Messages[0].Role != types.RoleUser {
			t.Fatalf("messages = %v, want the user input alone", got.Messages)
		}
	})
}

type explainPromptSource struct {
	prompt types.Prompt
	err    error
	calls  *atomic.Int64
}

func (s explainPromptSource) Prompt(context.Context, string, string) (types.Prompt, error) {
	if s.calls != nil {
		s.calls.Add(1)
	}
	return s.prompt, s.err
}

type explainProjection struct{}

func (explainProjection) Project(_ context.Context, h stores.History, _ types.ModelProfile) (stores.History, error) {
	return h, nil
}

type explainDetector struct{}

func (explainDetector) Detect(context.Context, []types.Block) ([]types.Span, error) {
	return nil, nil
}

func explainBoundPromptStack(t *testing.T, src types.PromptSource) *Stack {
	t.Helper()
	spec := nativeSpec("agent", "primary")
	spec.PromptRef = &PromptRef{Name: "assist", Label: "production"}
	pure := func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
		return types.ModelRequest{System: in.System}, nil
	}
	spec.Assemble = pure
	spec.Preview = pure
	s, err := testBuild(
		WithModels(&explainModel{profile: profile("primary", true)}),
		WithPrompts(chains.PromptSet{Version: "v1", RepairInstruction: "repair: retry with valid JSON"}),
		WithPromptSource(src),
		WithLimits("agent", types.InteractiveLimits),
		WithNativeAgent(spec),
	)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return s
}

func TestExplainBoundPromptUnavailable(t *testing.T) {
	var calls atomic.Int64
	src := explainPromptSource{prompt: types.Prompt{Name: "assist", Label: "production", Version: "3", Text: "production prompt body"}, calls: &calls}
	s := explainBoundPromptStack(t, src)
	ex := s.Explain("agent")
	if !strings.Contains(ex.SampleUnavailable, "assist") || !strings.Contains(ex.SampleUnavailable, "production") {
		t.Fatalf("sample unavailable = %q, want the bound prompt assist/production named", ex.SampleUnavailable)
	}
	if !reflect.DeepEqual(ex.Sample, types.ModelRequest{}) {
		t.Errorf("sample = %+v, want the zero request", ex.Sample)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("prompt source calls = %d, want 0: Explain must not call the prompt source", n)
	}
}

func TestExplainProjectionsSkipSample(t *testing.T) {
	spec := nativeSpec("agent", "primary")
	spec.ContextPolicy = stores.ContextPolicy{Projections: []stores.Projection{explainProjection{}}}
	pure := func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
		return types.ModelRequest{System: in.System}, nil
	}
	spec.Assemble = pure
	spec.Preview = pure
	s, err := testBuild(
		WithModels(&explainModel{profile: profile("primary", true)}),
		WithPrompts(chains.PromptSet{Version: "v1", RepairInstruction: "repair: retry with valid JSON"}),
		WithLimits("agent", types.InteractiveLimits),
		WithNativeAgent(spec),
	)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	ex := s.Explain("agent")
	if ex.SampleUnavailable == "" || !strings.Contains(ex.SampleUnavailable, "explainProjection") {
		t.Fatalf("sample unavailable = %q, want the declared projections named", ex.SampleUnavailable)
	}
	if !reflect.DeepEqual(ex.Sample, types.ModelRequest{}) {
		t.Errorf("sample = %+v, want no sample through declared projections", ex.Sample)
	}
}
