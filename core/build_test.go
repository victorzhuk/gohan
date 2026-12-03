package gohan

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestBuildStrategies(t *testing.T) {
	t.Run("build.impossible-combination", func(t *testing.T) {
		s, err := testBuild()
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		_, err = s.ResolveStrategies(FlowRequest{
			Name:     "extract",
			Strategy: StructuredConstrained,
		}, map[string]types.ModelProfile{"small": profile("small", false)}, "small")
		if !errors.Is(err, ErrStrategyUnsupported) {
			t.Fatalf("err = %v, want ErrStrategyUnsupported", err)
		}
		for _, part := range []string{"extract", "small", "constrained"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("err %q misses %q", err, part)
			}
		}
	})

	t.Run("build.provider-tool-unsupported", func(t *testing.T) {
		s, err := testBuild()
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		_, err = s.ResolveStrategies(FlowRequest{
			Name:  "browse",
			Tools: []types.ToolSpec{{Name: "code_exec", Executor: types.ByProvider}},
		}, map[string]types.ModelProfile{"small": profile("small", true)}, "small")
		if !errors.Is(err, ErrProviderToolUnsupported) {
			t.Fatalf("err = %v, want ErrProviderToolUnsupported", err)
		}
		for _, part := range []string{"browse", "small", "code_exec"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("err %q misses %q", err, part)
			}
		}
	})

	t.Run("model.incompatible-fallback-rejected-at-build", func(t *testing.T) {
		s, err := testBuild()
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		fallback := profile("fallback", true)
		fallback.Caps.Tools = false
		_, err = s.ResolveStrategies(FlowRequest{
			Name:     "agent",
			Tools:    []types.ToolSpec{{Name: "search", Executor: types.ByHarness}},
			Fallback: "fallback",
		}, map[string]types.ModelProfile{
			"primary":  profile("primary", true),
			"fallback": fallback,
		}, "primary")
		if !errors.Is(err, ErrFallbackIncompatible) {
			t.Fatalf("err = %v, want ErrFallbackIncompatible", err)
		}
		for _, part := range []string{"agent", "fallback", "tools"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("err %q misses %q", err, part)
			}
		}
	})

	t.Run("resolution-precedence", func(t *testing.T) {
		s, err := testBuild()
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		profiles := map[string]types.ModelProfile{"p": profile("p", true)}

		plan, err := s.ResolveStrategies(FlowRequest{Name: "f", Strategy: StructuredToolSchema}, profiles, "p")
		if err != nil {
			t.Fatalf("explicit tool schema: %v", err)
		}
		if plan.Structured != StructuredToolSchema {
			t.Errorf("flow request lost to caps: %v", plan.Structured)
		}

		plan, err = s.ResolveStrategies(FlowRequest{Name: "f", Structured: true}, profiles, "p")
		if err != nil {
			t.Fatalf("auto on constrained cap: %v", err)
		}
		if plan.Structured != StructuredConstrained {
			t.Errorf("caps default = %v, want constrained", plan.Structured)
		}

		noCaps := profile("plain", false)
		plan, err = s.ResolveStrategies(FlowRequest{Name: "f", Structured: true}, map[string]types.ModelProfile{"plain": noCaps}, "plain")
		if err != nil {
			t.Fatalf("auto without caps: %v", err)
		}
		if plan.Structured != StructuredToolSchema {
			t.Errorf("caps default = %v, want tool schema", plan.Structured)
		}
	})

	t.Run("minimal-build", func(t *testing.T) {
		s, err := testBuild()
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		if s.logger == nil {
			t.Error("nil default logger")
		}
	})

	t.Run("option-set", func(t *testing.T) {
		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, nil))
		model := fakeModel{profile: profile("m", true)}
		s, err := testBuild(
			WithModels(model),
			WithProviderKeys(fakeKeySource{}),
			WithModelMiddleware(func(next types.ModelFunc) types.ModelFunc {
				return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
					return next(ctx, req)
				}
			}),
			WithEstimator(fakeEstimator{}),
			WithLogger(log),
			WithPinnedManifest(types.PinnedManifest{Version: 1}),
			MaxParallelTools(3),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		if len(s.models) != 1 || s.models[0].Profile().Name != "m" {
			t.Errorf("models = %v, want one %q", s.models, "m")
		}
		if s.keys == nil {
			t.Error("key source not applied")
		}
		if s.estimator == nil {
			t.Error("estimator not applied")
		}
		if len(s.middleware) != 1 {
			t.Errorf("middleware count = %d, want 1", len(s.middleware))
		}
		if s.pinned == nil || s.pinned.Version != 1 {
			t.Errorf("pinned = %v, want version 1", s.pinned)
		}
		if s.maxParallelTools != 3 {
			t.Errorf("maxParallelTools = %d, want 3", s.maxParallelTools)
		}
		if s.logger != log {
			t.Error("logger not applied")
		}

		seq, err := testBuild(SequentialTools(), MaxParallelTools(4))
		if err != nil {
			t.Fatalf("sequential build: %v", err)
		}
		profiles := map[string]types.ModelProfile{"p": profile("p", true)}
		plan, err := seq.ResolveStrategies(FlowRequest{Name: "f"}, profiles, "p")
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if plan.ParallelTools {
			t.Error("SequentialTools did not disable parallel tools")
		}
		if plan.MaxParallelTools != 1 {
			t.Errorf("sequential max = %d, want 1", plan.MaxParallelTools)
		}

		if _, err := Build(MaxParallelTools(0)); !errors.Is(err, ErrNotPositive) {
			t.Errorf("MaxParallelTools(0) err = %v, want ErrNotPositive", err)
		}
		if _, err := testBuild(WithLogger(nil)); err == nil {
			t.Error("nil logger accepted")
		}
	})
}

func profile(name string, constrained bool) types.ModelProfile {
	return types.ModelProfile{
		Name: name,
		Caps: types.Caps{
			Tools:         true,
			ParallelTools: true,
			Constrained:   constrained,
			ProviderTools: map[string]types.ProviderToolCap{},
		},
	}
}

type fakeModel struct{ profile types.ModelProfile }

func (m fakeModel) Profile() types.ModelProfile { return m.profile }

func (m fakeModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {}
}

type fakeKeySource struct{}

func (fakeKeySource) ProviderKey(ctx context.Context, profile, tenant string) (types.ProviderCredential, error) {
	return types.ProviderCredential{}, nil
}

type fakeEstimator struct{}

func (fakeEstimator) Estimate(req types.ModelRequest, caps types.Caps) int { return 0 }

// toolSpecHash mirrors the frozen tool manifest algorithm so a drift
// between Build's manifest and the pinned-file hash cannot go unnoticed.
func toolSpecHash(spec types.ToolSpec) string {
	h := sha256.Sum256([]byte(strings.Join([]string{
		spec.Name,
		spec.Description,
		string(spec.Schema),
		fmt.Sprint(int(spec.Effect)),
		strings.Join(spec.RequiredScopes, ","),
		fmt.Sprint(int(spec.Trust)),
	}, "\n")))
	return hex.EncodeToString(h[:])
}

func TestBuildToolManifest(t *testing.T) {
	searchSpec := func(desc string) types.ToolSpec {
		return types.ToolSpec{
			Name:           "search",
			Description:    desc,
			Effect:         types.ReadOnly,
			RequiredScopes: []string{"catalog:read"},
		}
	}
	toolFlow := func(name, desc string) NativeSpec {
		spec := nativeSpec(name, "primary")
		spec.Tools = []types.Tool{&fakeNativeTool{spec: searchSpec(desc)}}
		return spec
	}
	build := func(extra ...Option) (*Stack, error) {
		return testBuild(append([]Option{
			WithModels(fakeModel{profile: profile("primary", true)}),
			WithLimits("agent", types.InteractiveLimits),
			WithNativeAgent(toolFlow("agent", "Searches the catalog")),
		}, extra...)...)
	}

	t.Run("no pin hashes admitted tools", func(t *testing.T) {
		s, err := build()
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		if got, want := s.Manifest().Tools["search"], toolSpecHash(searchSpec("Searches the catalog")); got != want {
			t.Fatalf("manifest hash = %q, want admitted-spec hash %q", got, want)
		}
	})

	t.Run("pinned hash drift refuses the build", func(t *testing.T) {
		pin := types.PinnedManifest{Version: 1, Tools: []types.PinnedTool{{Name: "search", Hash: "stale"}}}
		_, err := build(WithPinnedManifest(pin))
		var drift types.ErrManifestDrift
		if !errors.As(err, &drift) {
			t.Fatalf("err = %v, want ErrManifestDrift", err)
		}
		if drift.Tool != "search" {
			t.Fatalf("tool = %q, want search", drift.Tool)
		}
	})

	t.Run("unadmitted pinned tool refuses the build", func(t *testing.T) {
		pin := types.PinnedManifest{Version: 1, Tools: []types.PinnedTool{{Name: "ghost", Hash: "abc"}}}
		_, err := build(WithPinnedManifest(pin))
		var drift types.ErrManifestDrift
		if !errors.As(err, &drift) || drift.Tool != "ghost" {
			t.Fatalf("err = %v, want ErrManifestDrift for ghost", err)
		}
	})

	t.Run("two flows admitting one name with different specs refuse the build", func(t *testing.T) {
		_, err := testBuild(
			WithModels(fakeModel{profile: profile("primary", true)}),
			WithLimits("agent1", types.InteractiveLimits),
			WithLimits("agent2", types.InteractiveLimits),
			WithNativeAgent(toolFlow("agent1", "Searches the catalog")),
			WithNativeAgent(toolFlow("agent2", "Searches something else")),
		)
		var drift types.ErrManifestDrift
		if !errors.As(err, &drift) || drift.Tool != "search" {
			t.Fatalf("err = %v, want ErrManifestDrift for search", err)
		}
	})
}

func TestManifestCopiesAreIsolated(t *testing.T) {
	s, err := testBuild()
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	id := s.Manifest().ID()
	m := s.Manifest()
	m.Models["polluted"] = "x"
	m.Prompts["polluted"] = "y"
	m.Tools["polluted"] = "z"
	m.Skills["polluted"] = "a"
	m.Chains["polluted"] = "b"
	m.Definitions["polluted"] = "c"
	second := s.Manifest()
	if second.ID() != id {
		t.Fatalf("ID = %q after caller mutation, want %q", second.ID(), id)
	}
	for _, section := range []struct {
		name string
		got  map[string]string
	}{
		{"Models", second.Models},
		{"Prompts", second.Prompts},
		{"Tools", second.Tools},
		{"Skills", second.Skills},
		{"Chains", second.Chains},
		{"Definitions", second.Definitions},
	} {
		if _, ok := section.got["polluted"]; ok {
			t.Errorf("%s carries the caller's mutation", section.name)
		}
	}
}

func TestBuildOwnsProfileMaps(t *testing.T) {
	providerTools := map[string]types.ProviderToolCap{"code_exec": {}}
	providerCall := map[string]float64{"code_exec": 0.5}
	p := profile("primary", true)
	p.Caps.ProviderTools = providerTools
	p.Pricing.ProviderCall = providerCall
	spec := nativeSpec("agent", "primary")
	spec.Request.Tools = []types.ToolSpec{{Name: "code_exec", Executor: types.ByProvider}}
	s, err := testBuild(
		WithModels(fakeModel{profile: p}),
		WithLimits("agent", types.InteractiveLimits),
		WithNativeAgent(spec),
	)
	if err != nil {
		t.Fatalf("build: %v", err)
	}

	providerTools["polluted"] = types.ProviderToolCap{}
	delete(providerTools, "code_exec")
	providerCall["code_exec"] = 99

	cfg, ok := s.resolvedNative("agent")
	if !ok {
		t.Fatal("flow not resolved")
	}
	if _, ok := cfg.profile.Caps.ProviderTools["code_exec"]; !ok {
		t.Fatal("caller mutation dropped the build-time provider tool admission")
	}
	if _, ok := cfg.profile.Caps.ProviderTools["polluted"]; ok {
		t.Fatal("caller mutation reached the resolved profile")
	}
	if got := chains.UsageCost(types.Usage{ProviderToolCalls: map[string]int{"code_exec": 1}}, cfg.profile.Pricing); got != 0.5 {
		t.Fatalf("usage cost = %v, want build-time 0.5", got)
	}
	if _, err := s.ResolveStrategies(spec.Request, map[string]types.ModelProfile{"primary": cfg.profile}, "primary"); err != nil {
		t.Fatalf("build-time admission no longer resolves: %v", err)
	}
}

type releaseRunModel struct{ profile types.ModelProfile }

func (m *releaseRunModel) Profile() types.ModelProfile { return m.profile }

func (m *releaseRunModel) Generate(_ context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		yield(types.ModelChunk{Kind: types.DeltaText, Delta: "ok", Usage: &types.Usage{InputTokens: 1}}, nil)
	}
}

func TestRunReportsReleaseIdentity(t *testing.T) {
	run := func(t *testing.T, extra ...Option) (*Stack, types.RunInfo) {
		t.Helper()
		var captured atomic.Pointer[types.RunInfo]
		mw := func(next types.ModelFunc) types.ModelFunc {
			return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				if info, ok := types.RunInfoFrom(ctx); ok {
					captured.Store(&info)
				}
				return next(ctx, req)
			}
		}
		runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now), stores.WithMemoryRunInfo(types.RunInfoFrom))
		sessions := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
		cps := stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(time.Now), stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom))
		events := stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))
		spec := nativeSpec("chat", "primary")
		spec.Assemble = func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
			return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
		}
		s, err := testBuild(append([]Option{
			WithModels(&releaseRunModel{profile: profile("primary", true)}),
			WithModelMiddleware(mw),
			WithLimits("chat", types.InteractiveLimits),
			WithNativeAgent(spec),
			WithStores(stores.Stores{
				SessionLog:  sessions,
				Runs:        runs,
				Checkpoints: cps,
				Audit:       stores.NewMemoryAuditLog(),
				EventLog:    events,
			}),
		}, extra...)...)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		conv, err := NewNativeConversation(s, "chat", WithConversationRuns(runs), WithConversationEventLog(events))
		if err != nil {
			t.Fatalf("new conversation: %v", err)
		}
		ctx := types.WithPrincipal(context.Background(), types.Principal{Tenant: "t1", Subject: "u1"})
		for _, sendErr := range conv.Send(ctx, "s1", types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}) {
			if sendErr != nil {
				t.Fatalf("send: %v", sendErr)
			}
		}
		info := captured.Load()
		if info == nil {
			t.Fatal("model was never invoked")
		}
		return s, *info
	}

	t.Run("default release identity is the manifest id", func(t *testing.T) {
		s, info := run(t)
		id := s.Manifest().ID()
		if id == "" {
			t.Fatal("empty manifest ID")
		}
		if s.releaseID != id {
			t.Fatalf("stack release id = %q, want manifest ID %q", s.releaseID, id)
		}
		if got := s.Explain("chat").Release; got != id {
			t.Fatalf("Explain release = %q, want manifest ID %q", got, id)
		}
		if info.ReleaseID != id {
			t.Fatalf("RunInfo.ReleaseID = %q, want manifest ID %q", info.ReleaseID, id)
		}
	})

	t.Run("explicit release identity wins", func(t *testing.T) {
		s, info := run(t, WithReleaseIdentity("rel-x", "", ""))
		if s.releaseID != "rel-x" {
			t.Fatalf("stack release id = %q, want rel-x", s.releaseID)
		}
		if info.ReleaseID != "rel-x" {
			t.Fatalf("RunInfo.ReleaseID = %q, want rel-x", info.ReleaseID)
		}
	})
}
