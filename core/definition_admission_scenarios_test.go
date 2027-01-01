package gohan

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/types"
)

// fakeLang is an expression language stub whose capabilities the admission
// scenarios control.
type fakeLang struct{ caps flowdef.Capability }

func (l fakeLang) Name() string                     { return "fake" }
func (l fakeLang) Capabilities() flowdef.Capability { return l.caps }
func (l fakeLang) Compile(string, flowdef.ExprEnv) (flowdef.Program, error) {
	return nil, errors.New("fakeLang: compile is not available")
}

// stubCompiler satisfies the definition compiler port: foreign
// registration needs a runtime factory, so the stub returns a fresh native
// backend runtime.
func stubCompiler(*Stack, flowdef.Definition) (CompiledDefinition, error) {
	return CompiledDefinition{
		NewRuntime: func() runtime.Runtime { return runtime.NewNative() },
	}, nil
}

func TestBuildDefinitionAdmission(t *testing.T) {
	t.Run("languages.unknown-call-rejected", func(t *testing.T) {
		_, err := testBuild(WithDefinitions(DefinitionSource{Def: flowdef.Definition{
			Name: "quote",
			Steps: []flowdef.Step{{
				ID:   "price",
				Kind: flowdef.StepCall,
				Call: &flowdef.CallStep{Kind: flowdef.CallFlow, Name: "pricing.v2"},
			}},
		}}))
		if err == nil {
			t.Fatalf("build accepted a call to an unregistered flow")
		}
		for _, part := range []string{"price", "pricing.v2"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("err %q misses %q", err, part)
			}
		}
	})

	t.Run("languages.schema-mismatch-rejected", func(t *testing.T) {
		_, err := testBuild(WithDefinitions(DefinitionSource{Def: flowdef.Definition{
			Name: "pipe",
			Steps: []flowdef.Step{
				{
					ID:   "fetch",
					Kind: flowdef.StepCall,
					Call: &flowdef.CallStep{
						Kind: flowdef.CallFlow,
						Name: "pipe",
						Out:  flowdef.Schema{Doc: json.RawMessage(`{"type":"object"}`)},
					},
				},
				{
					ID:   "charge",
					Kind: flowdef.StepCall,
					Call: &flowdef.CallStep{
						Kind: flowdef.CallFlow,
						Name: "pipe",
						In:   flowdef.Schema{Doc: json.RawMessage(`{"type":"string"}`)},
					},
				},
			},
		}}))
		if err == nil {
			t.Fatalf("build accepted mismatched adjacent schemas")
		}
		for _, part := range []string{"fetch", "charge"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("err %q misses %q", err, part)
			}
		}

		leaf := flowdef.Definition{
			Name:    "leaf",
			Version: "1",
			Steps: []flowdef.Step{{
				ID: "stop", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "leaf"},
			}},
		}
		matched := flowdef.Definition{
			Name:    "pipe",
			Version: "1",
			Steps: []flowdef.Step{
				{
					ID:   "fetch",
					Kind: flowdef.StepCall,
					Call: &flowdef.CallStep{
						Kind: flowdef.CallFlow,
						Name: "leaf",
						Out:  flowdef.Schema{Doc: json.RawMessage(`{"type":"object"}`)},
					},
				},
				{
					ID:   "charge",
					Kind: flowdef.StepCall,
					Call: &flowdef.CallStep{
						Kind: flowdef.CallFlow,
						Name: "leaf",
						In:   flowdef.Schema{Doc: json.RawMessage(`{"type":"object"}`)},
					},
				},
			},
		}
		if _, err := testBuild(
			WithModels(fakeModel{profile: testProfile("primary", "2026-10-01", true)}),
			WithDefinitions(DefinitionSource{Def: matched}, DefinitionSource{Def: leaf}),
			WithDefinitionCompiler(stubCompiler),
		); err != nil {
			t.Fatalf("matched build: %v", err)
		}
	})

	t.Run("languages.language-admission", func(t *testing.T) {
		_, err := testBuild(WithExprLang(fakeLang{caps: flowdef.Deterministic}))
		if !errors.Is(err, types.ErrLangNotAdmitted) {
			t.Fatalf("err = %v, want ErrLangNotAdmitted", err)
		}

		_, err = testBuild(WithScriptLang(fakeLang{}))
		if !errors.Is(err, types.ErrLangNotAdmitted) {
			t.Fatalf("script err = %v, want ErrLangNotAdmitted", err)
		}
	})

	t.Run("languages.unbounded-loop-rejected", func(t *testing.T) {
		unbounded := flowdef.Definition{
			Name: "walk",
			Steps: []flowdef.Step{{
				ID:   "walk",
				Kind: flowdef.StepFor,
				For:  &flowdef.ForStep{Max: 0},
			}},
		}
		_, err := testBuild(WithDefinitions(DefinitionSource{Def: unbounded}))
		if err == nil {
			t.Fatalf("build accepted a for step with max 0")
		}
		if !strings.Contains(err.Error(), "walk") {
			t.Errorf("err %q misses %q", err, "walk")
		}

		leaf := flowdef.Definition{
			Name:    "leaf",
			Version: "1",
			Steps: []flowdef.Step{{
				ID: "stop", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "leaf"},
			}},
		}
		bounded := flowdef.Definition{
			Name:    "walk",
			Version: "1",
			Steps: []flowdef.Step{{
				ID:   "walk",
				Kind: flowdef.StepFor,
				For: &flowdef.ForStep{
					Max: 2,
					Body: []flowdef.Step{{
						ID:   "tick",
						Kind: flowdef.StepCall,
						Call: &flowdef.CallStep{Kind: flowdef.CallFlow, Name: "leaf"},
					}},
				},
			}},
		}
		if _, err := testBuild(
			WithModels(fakeModel{profile: testProfile("primary", "2026-10-01", true)}),
			WithDefinitions(DefinitionSource{Def: bounded}, DefinitionSource{Def: leaf}),
			WithDefinitionCompiler(stubCompiler),
		); err != nil {
			t.Fatalf("bounded build: %v", err)
		}
	})
}
