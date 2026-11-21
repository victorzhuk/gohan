package cel_test

import (
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/cel"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/core/types"
	flow "github.com/victorzhuk/gohan/std/flow"
)

// TestCELScenarios drives expression admission and budget enforcement
// through the public Build and Compile wiring.
func TestCELScenarios(t *testing.T) {
	t.Run("languages.expression-cannot-escape", func(t *testing.T) {
		for _, tc := range []struct{ src, ident string }{
			{`tool("ledger.read")`, "tool"},
			{`model("q")`, "model"},
			{`flow("child")`, "flow"},
			{`suspend()`, "suspend"},
			{`missing + 1`, "missing"},
		} {
			err := buildScenario(t, tc.src, flowdef.ExprBudget{})
			if err == nil {
				t.Errorf("%q: Build() = nil error, want rejection naming %q", tc.src, tc.ident)
				continue
			}
			if !strings.Contains(err.Error(), tc.ident) {
				t.Errorf("%q: Build() err = %v, want %q named", tc.src, err, tc.ident)
			}
		}
	})

	t.Run("engines.expression-cannot-reach-a-host-call", func(t *testing.T) {
		if err := buildScenario(t, `tool("ledger.read")`, flowdef.ExprBudget{}); err == nil {
			t.Fatal("Build() = nil error, want compile-time rejection before any evaluation")
		}
	})

	t.Run("languages.expression-budget", func(t *testing.T) {
		_, err := gohan.Build(
			gohan.WithExprLang(cel.New()),
			gohan.WithExprEnv(scenarioEnv()),
			gohan.WithExprBudget(flowdef.ExprBudget{Steps: 1}),
			gohan.WithLimitBaseline(testRunLimits),
			gohan.WithDefinitions(gohan.DefinitionSource{Def: budgetDef("cost", "1 + 2 + 3")}),
			gohan.WithDefinitionCompiler(flow.Compiler()),
		)
		if err == nil || !strings.Contains(err.Error(), "exceeds budget 1") {
			t.Fatalf("Build() err = %v, want expression cost exceeding budget 1", err)
		}

		src := `"` + strings.Repeat("x", 100) + `"`
		_, err = gohan.Build(
			gohan.WithExprLang(cel.New()),
			gohan.WithExprEnv(scenarioEnv()),
			gohan.WithExprBudget(flowdef.ExprBudget{Bytes: 10}),
			gohan.WithLimitBaseline(testRunLimits),
			gohan.WithDefinitions(gohan.DefinitionSource{Def: budgetDef("bytes", src)}),
			gohan.WithDefinitionCompiler(flow.Compiler()),
		)
		if err == nil || !strings.Contains(err.Error(), "exceed budget 10") {
			t.Fatalf("Build() err = %v, want expression bytes exceeding budget 10", err)
		}

		s, err := gohan.Build()
		if err != nil {
			t.Fatalf("Build() err = %v", err)
		}
		f, err := flow.Compile(
			budgetDef("timeout", literalList(400)+".map(i, i + 1)"),
			flow.OnStack(s),
			flow.WithExprLang(cel.New()),
			flow.WithExprEnv(scenarioEnv()),
			flow.WithExprBudget(flowdef.ExprBudget{Duration: time.Nanosecond}),
		)
		if err != nil {
			t.Fatalf("Compile() err = %v", err)
		}
		_, err = f.Invoke(t.Context(), flowdef.Data{})
		if err == nil {
			t.Fatal("Invoke() = nil error, want duration budget failure")
		}
		if got := types.ProblemOf(err).Kind; got != types.Permanent {
			t.Fatalf("ProblemOf(err).Kind = %v, want %v", got, types.Permanent)
		}
	})
}

// testRunLimits is permissive: stacks that do not exercise limits keep
// their previous unbounded behavior.
var testRunLimits = types.RunLimits{
	MaxTurns:            1 << 20,
	MaxToolCalls:        1 << 20,
	MaxCost:             1e9,
	MaxWallClock:        time.Hour,
	SoftRatio:           0.8,
	MaxDepth:            16,
	MaxParallelChildren: 64,
	MaxParallelTools:    16,
}

// buildScenario Builds one stack whose set step compiles src and returns
// the build error.
func buildScenario(t *testing.T, src string, budget flowdef.ExprBudget) error {
	t.Helper()
	_, err := gohan.Build(
		gohan.WithExprLang(cel.New()),
		gohan.WithExprEnv(scenarioEnv()),
		gohan.WithExprBudget(budget),
		gohan.WithLimitBaseline(testRunLimits),
		gohan.WithDefinitions(gohan.DefinitionSource{Def: budgetDef("escape", src)}),
		gohan.WithDefinitionCompiler(flow.Compiler()),
	)
	return err
}

// scenarioEnv names the variable definition expressions resolve against.
func scenarioEnv() flowdef.ExprEnv {
	return flowdef.ExprEnv{Vars: map[string]string{"data": "map"}}
}

// budgetDef wraps one set-step expression into an admitted definition.
func budgetDef(name, src string) flowdef.Definition {
	return flowdef.Definition{
		Name:    name,
		Version: "1",
		Steps:   []flowdef.Step{{ID: "route", Kind: flowdef.StepSet, Set: &flowdef.SetStep{Expr: src}}},
	}
}
