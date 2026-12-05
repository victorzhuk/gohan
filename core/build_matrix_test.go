package gohan

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

func testProfile(name, version string, constrained bool) types.ModelProfile {
	return types.ModelProfile{
		Name:    name,
		Version: version,
		Caps: types.Caps{
			Tools:         true,
			ParallelTools: true,
			Constrained:   constrained,
		},
	}
}

func matrixStack(t *testing.T, buf *bytes.Buffer) (*Stack, []matrixEntry) {
	t.Helper()
	s, err := testBuild(WithLogger(slog.New(slog.NewTextHandler(buf, nil))))
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	profiles := map[string]types.ModelProfile{
		"primary": testProfile("primary", "2026-10-01", true),
	}
	req := FlowRequest{Name: "assist", Structured: true}
	plan, err := s.ResolveStrategies(req, profiles, "primary")
	if err != nil {
		t.Fatalf("ResolveStrategies: %v", err)
	}
	entries := []matrixEntry{{
		Flow:             req.Name,
		Profile:          "primary",
		Structured:       entryName(plan.Structured),
		ParallelTools:    plan.ParallelTools,
		MaxParallelTools: plan.MaxParallelTools,
	}}
	return s, entries
}

func TestBuildResolvedMatrix(t *testing.T) {
	t.Run("one record per build", func(t *testing.T) {
		var buf bytes.Buffer
		_, err := testBuild(WithLogger(slog.New(slog.NewTextHandler(&buf, nil))))
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if got := strings.Count(buf.String(), "resolved strategy matrix"); got != 1 {
			t.Fatalf("want exactly one resolved-matrix record per build, got %d", got)
		}
	})

	t.Run("build.resolved-matrix", func(t *testing.T) {
		var buf bytes.Buffer
		_, entries := matrixStack(t, &buf)
		buf.Reset() // Build already logged its resolved-matrix record.
		logResolvedMatrix(slog.New(slog.NewTextHandler(&buf, nil)), entries)
		lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
		if len(lines) != 1 {
			t.Fatalf("want one record, got %d", len(lines))
		}
		for _, want := range []string{"assist", "primary", "constrained", "matrix"} {
			if !strings.Contains(lines[0], want) {
				t.Errorf("record %q lacks %q", lines[0], want)
			}
		}
	})

	t.Run("build.reason-first-strategy-removed", func(t *testing.T) {
		for strategy, want := range map[StructuredStrategy]string{
			StructuredAuto:        "none",
			StructuredConstrained: "constrained",
			StructuredToolSchema:  "tool_schema",
		} {
			if got := entryName(strategy); got != want {
				t.Errorf("entryName(%v) = %q, want %q", strategy, got, want)
			}
		}
		s, err := testBuild(
			WithModels(
				gohantest.NewScriptedModel(profile("capped", true), gohantest.Text("ok")),
				gohantest.NewScriptedModel(profile("plain", false), gohantest.Text("ok")),
			),
			WithNativeAgent(NativeSpec{Request: FlowRequest{Name: "a-plain-flow", Structured: true}, Profile: "plain"}),
			WithNativeAgent(NativeSpec{Request: FlowRequest{Name: "z-capped-flow", Structured: true}, Profile: "capped"}),
		)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		entries := nativeMatrixEntries(s.native)
		if len(entries) != 2 {
			t.Fatalf("matrix entries = %d, want one per structured flow", len(entries))
		}
		resolved := map[string]bool{}
		for _, e := range entries {
			if e.Structured != "constrained" && e.Structured != "tool_schema" {
				t.Errorf("matrix entry %+v names %q, want constrained or tool_schema only", e, e.Structured)
			}
			resolved[e.Structured] = true
		}
		if !resolved["constrained"] || !resolved["tool_schema"] {
			t.Fatalf("resolved matrix = %+v, want one constrained and one tool_schema entry", entries)
		}
	})

	t.Run("release.id-deterministic", func(t *testing.T) {
		prompts := chains.PromptSet{FenceOpen: "<fence>", Version: "v1"}
		build := func(ps chains.PromptSet, version string) *Stack {
			t.Helper()
			s, err := testBuild(
				WithModels(fakeModel{profile: testProfile("primary", version, true)}),
				WithPrompts(ps),
			)
			if err != nil {
				t.Fatalf("build: %v", err)
			}
			return s
		}
		idA := build(prompts, "2026-10-01").Manifest().ID()
		if idA == "" {
			t.Fatal("empty manifest ID")
		}
		if idB := build(prompts, "2026-10-01").Manifest().ID(); idA != idB {
			t.Fatalf("identical builds must yield identical IDs: %q vs %q", idA, idB)
		}

		changed := prompts
		changed.FenceOpen = "<changed>"
		if got := build(changed, "2026-10-01").Manifest().ID(); got == idA {
			t.Error("changing one prompt string must change the ID")
		}

		if got := build(prompts, "2026-11-01").Manifest().ID(); got == idA {
			t.Error("a changed profile version must change the ID")
		}
	})

	t.Run("manifest names absent sections", func(t *testing.T) {
		m := computeReleaseManifest(testProfiles(), chains.PromptSet{Version: "v1"}, nil)
		for _, section := range []string{"Skills", "Chains", "Definitions"} {
			if m.Models == nil || m.Prompts == nil || m.Tools == nil {
				t.Fatalf("manifest sections must be non-nil")
			}
			switch section {
			case "Skills":
				if len(m.Skills) != 0 {
					t.Errorf("Skills must be empty in M0, got %v", m.Skills)
				}
			case "Chains":
				if len(m.Chains) != 0 {
					t.Errorf("Chains must be empty in M0, got %v", m.Chains)
				}
			case "Definitions":
				if len(m.Definitions) != 0 {
					t.Errorf("Definitions must be empty when no definition is registered, got %v", m.Definitions)
				}
			}
		}
		if len(m.Prompts) == 0 {
			t.Error("Prompts must carry the prompt set hashes")
		}
		if id := m.ID(); len(id) != 64 {
			t.Errorf("ID must be a SHA-256 hex string, got %q", id)
		}
	})
}

func TestBuildMatrix(t *testing.T) {
	t.Run("manifest pins definition identity", func(t *testing.T) {
		def := flowdef.Definition{
			Name:    "checkout",
			Version: "1",
			Steps: []flowdef.Step{{
				ID:    "deny",
				Kind:  flowdef.StepRaise,
				Raise: &flowdef.RaiseStep{Message: "checkout is not implemented"},
			}},
		}
		build := func(d flowdef.Definition) *Stack {
			t.Helper()
			s, err := testBuild(
				WithModels(fakeModel{profile: testProfile("primary", "2026-10-01", true)}),
				WithDefinitions(DefinitionSource{Def: d}),
				WithDefinitionCompiler(stubCompiler),
			)
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			return s
		}
		s := build(def)
		canonical, err := flowdef.CanonicalJSON(def)
		if err != nil {
			t.Fatalf("CanonicalJSON: %v", err)
		}
		sum := sha256.Sum256(canonical)
		if got, want := s.Manifest().Definitions["checkout@1"], hex.EncodeToString(sum[:]); got != want {
			t.Fatalf("Definitions[checkout@1] = %q, want %q", got, want)
		}

		changed := def
		changed.Steps = []flowdef.Step{{
			ID:    "deny",
			Kind:  flowdef.StepRaise,
			Raise: &flowdef.RaiseStep{Message: "checkout moved"},
		}}
		if build(changed).Manifest().ID() == s.Manifest().ID() {
			t.Error("changing one step must change the manifest ID")
		}
	})
}

func TestBuildOwnsCarriedDefinition(t *testing.T) {
	def := flowdef.Definition{
		Name:    "checkout",
		Version: "1",
		Steps: []flowdef.Step{{
			ID:    "deny",
			Kind:  flowdef.StepRaise,
			Raise: &flowdef.RaiseStep{Message: "checkout is not implemented"},
		}},
	}
	s, err := testBuild(
		WithModels(fakeModel{profile: testProfile("primary", "2026-10-01", true)}),
		WithDefinitions(DefinitionSource{Def: def}),
		WithDefinitionCompiler(stubCompiler),
	)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	retained := s.definitions["checkout"].versions["1"].def
	wantHash := s.Manifest().Definitions["checkout@1"]

	shared := def.Steps
	shared[0].ID = "tampered"
	shared[0].Raise = &flowdef.RaiseStep{Message: "tampered"}
	def.Steps = append(def.Steps, flowdef.Step{
		ID:    "extra",
		Kind:  flowdef.StepRaise,
		Raise: &flowdef.RaiseStep{Message: "extra"},
	})

	if len(retained.Steps) != 1 {
		t.Fatalf("admitted definition holds %d steps, want 1", len(retained.Steps))
	}
	if retained.Steps[0].ID != "deny" || retained.Steps[0].Raise.Message != "checkout is not implemented" {
		t.Fatalf("admitted definition followed the caller's edit: id %q message %q",
			retained.Steps[0].ID, retained.Steps[0].Raise.Message)
	}
	if got := s.Manifest().Definitions["checkout@1"]; got != wantHash {
		t.Fatalf("manifest hash changed after the caller edited its value: %q vs %q", got, wantHash)
	}
}

func testProfiles() map[string]types.ModelProfile {
	return map[string]types.ModelProfile{
		"primary": testProfile("primary", "2026-10-01", true),
	}
}
