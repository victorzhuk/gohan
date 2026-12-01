package cel_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/cel"
	"github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/core/types"
)

func TestCapabilities(t *testing.T) {
	lang := cel.New()
	if got := lang.Name(); got != "cel" {
		t.Fatalf("Name() = %q, want %q", got, "cel")
	}
	want := flowdef.Deterministic | flowdef.StepLimit | flowdef.TypeCheck
	if got := lang.Capabilities(); got != want {
		t.Fatalf("Capabilities() = %d, want %d", got, want)
	}
}

func TestCompileRefusesHostFunctions(t *testing.T) {
	_, err := cel.New().Compile(`tool("x")`, flowdef.ExprEnv{Funcs: []string{"tool"}})
	if err == nil || !strings.Contains(err.Error(), "tool") {
		t.Fatalf("Compile() err = %v, want failure naming tool", err)
	}
}

func TestCompileRefusesUnboundNames(t *testing.T) {
	for _, tc := range []struct{ src, ident string }{
		{`missing + 1`, "missing"},
		{`tool("x")`, "tool"},
		{`model("x")`, "model"},
		{`flow("x")`, "flow"},
		{`suspend()`, "suspend"},
	} {
		_, err := cel.New().Compile(tc.src, flowdef.ExprEnv{Vars: map[string]string{"data": "map"}})
		if err == nil {
			t.Fatalf("Compile(%q) err = nil, want failure", tc.src)
		}
		if !strings.Contains(err.Error(), tc.ident) {
			t.Fatalf("Compile(%q) err = %v, want %q named", tc.src, err, tc.ident)
		}
	}
}

func TestCompileRefusesUnknownVariableType(t *testing.T) {
	_, err := cel.New().Compile("data.x", flowdef.ExprEnv{Vars: map[string]string{"data": "set"}})
	if err == nil || !strings.Contains(err.Error(), "set") || !strings.Contains(err.Error(), "data") {
		t.Fatalf("Compile() err = %v, want failure naming variable and type", err)
	}
}

func TestCompoundLiteralEval(t *testing.T) {
	prog, err := cel.New().Compile(`[{"a": [true, "b"], "n": 1}]`, flowdef.ExprEnv{})
	if err != nil {
		t.Fatalf("Compile() err = %v", err)
	}
	out, err := prog.Eval(t.Context(), flowdef.Data{}, flowdef.ExprBudget{})
	if err != nil {
		t.Fatalf("Eval() err = %v", err)
	}
	want := []any{map[string]any{"a": []any{true, "b"}, "n": int64(1)}}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("Eval() = %#v, want %#v", out, want)
	}
}

func TestCostStableAcrossEval(t *testing.T) {
	prog, err := cel.New().Compile(`data.name + "!"`, flowdef.ExprEnv{Vars: map[string]string{"data": "map"}})
	if err != nil {
		t.Fatalf("Compile() err = %v", err)
	}
	first := prog.Cost()
	if first.Steps == 0 && first.Bytes == 0 {
		t.Fatalf("Cost() = %+v, want a non-zero estimate", first)
	}
	if again := prog.Cost(); again != first {
		t.Fatalf("Cost() = %+v, want %+v", again, first)
	}
	if _, err := prog.Eval(t.Context(), flowdef.Data{"data": map[string]any{"name": "ledger"}}, flowdef.ExprBudget{}); err != nil {
		t.Fatalf("Eval() err = %v", err)
	}
	if after := prog.Cost(); after != first {
		t.Fatalf("Cost() after Eval = %+v, want %+v", after, first)
	}
}

func TestRuntimeStepsBudget(t *testing.T) {
	prog, err := cel.New().Compile("1 + 2 + 3", flowdef.ExprEnv{})
	if err != nil {
		t.Fatalf("Compile() err = %v", err)
	}
	out, err := prog.Eval(t.Context(), flowdef.Data{}, flowdef.ExprBudget{})
	if err != nil || out != int64(6) {
		t.Fatalf("Eval() = %v, %v; want 6, nil", out, err)
	}
	_, err = prog.Eval(t.Context(), flowdef.Data{}, flowdef.ExprBudget{Steps: 1})
	if !errors.Is(err, cel.ErrBudgetExceeded) {
		t.Fatalf("Eval() err = %v, want ErrBudgetExceeded", err)
	}
	if got := types.ProblemOf(err).Kind; got != types.Permanent {
		t.Fatalf("ProblemOf(err).Kind = %v, want %v", got, types.Permanent)
	}
}

func TestRuntimeDurationBudget(t *testing.T) {
	prog, err := cel.New().Compile(literalList(400)+".map(i, i + 1)", flowdef.ExprEnv{})
	if err != nil {
		t.Fatalf("Compile() err = %v", err)
	}
	_, err = prog.Eval(t.Context(), flowdef.Data{}, flowdef.ExprBudget{Duration: time.Nanosecond})
	if !errors.Is(err, cel.ErrBudgetExceeded) {
		t.Fatalf("Eval() err = %v, want ErrBudgetExceeded", err)
	}
}

func TestCallerDeadlineNotBudget(t *testing.T) {
	prog, err := cel.New().Compile(literalList(400)+".map(i, i + 1)", flowdef.ExprEnv{})
	if err != nil {
		t.Fatalf("Compile() err = %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Nanosecond)
	defer cancel()
	time.Sleep(time.Millisecond)
	_, err = prog.Eval(ctx, flowdef.Data{}, flowdef.ExprBudget{Duration: time.Second})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Eval() err = %v, want context.DeadlineExceeded", err)
	}
	if errors.Is(err, cel.ErrBudgetExceeded) {
		t.Fatalf("Eval() err = %v, want no ErrBudgetExceeded", err)
	}
}

func TestConcurrentEval(t *testing.T) {
	prog, err := cel.New().Compile(`data.a + data.b`, flowdef.ExprEnv{Vars: map[string]string{"data": "map"}})
	if err != nil {
		t.Fatalf("Compile() err = %v", err)
	}
	in := flowdef.Data{"data": map[string]any{"a": int64(1), "b": int64(2)}}
	budget := flowdef.ExprBudget{Steps: 1000}
	errs := make(chan error, 16*20)
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				out, err := prog.Eval(t.Context(), in, budget)
				if err != nil {
					errs <- err
					continue
				}
				if out != int64(3) {
					errs <- fmt.Errorf("Eval() = %v, want 3", out)
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent eval: %v", err)
	}
}

func TestNegativeBudgetRefused(t *testing.T) {
	t.Run("languages.negative-budget-refused", func(t *testing.T) {
		prog, err := cel.New().Compile("1 + 2", flowdef.ExprEnv{})
		if err != nil {
			t.Fatalf("Compile() err = %v", err)
		}
		for _, tt := range []struct {
			name   string
			budget flowdef.ExprBudget
		}{
			{"steps", flowdef.ExprBudget{Steps: -1}},
			{"bytes", flowdef.ExprBudget{Bytes: -1}},
			{"duration", flowdef.ExprBudget{Duration: -1}},
		} {
			t.Run(tt.name, func(t *testing.T) {
				_, err := prog.Eval(t.Context(), flowdef.Data{}, tt.budget)
				if !errors.Is(err, cel.ErrInvalidBudget) {
					t.Fatalf("Eval(%+v) err = %v, want ErrInvalidBudget", tt.budget, err)
				}
			})
		}
	})
}

// cancelledContext reports a cancellation the caller provoked without
// carrying a deadline, so only the eval error tells the cause apart.
type cancelledContext struct{ context.Context }

func (cancelledContext) Deadline() (time.Time, bool) { return time.Time{}, false }

func (cancelledContext) Err() error { return context.Canceled }

func TestBudgetOverrunClassification(t *testing.T) {
	t.Run("languages.budget-overrun-classified", func(t *testing.T) {
		prog, err := cel.New().Compile(literalList(400)+".map(i, i + 1)", flowdef.ExprEnv{})
		if err != nil {
			t.Fatalf("Compile() err = %v", err)
		}
		_, err = prog.Eval(cancelledContext{context.Background()}, flowdef.Data{}, flowdef.ExprBudget{Duration: time.Nanosecond})
		if !errors.Is(err, cel.ErrBudgetExceeded) {
			t.Fatalf("Eval() err = %v, want ErrBudgetExceeded", err)
		}
		if errors.Is(err, context.Canceled) {
			t.Fatalf("Eval() err = %v, want no context.Canceled", err)
		}
	})
}

// literalList renders n comma-separated integer literals inside one list
// literal, so a comprehension over it pays real evaluation cost.
func literalList(n int) string {
	var b strings.Builder
	b.WriteByte('[')
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%d", i)
	}
	b.WriteByte(']')
	return b.String()
}
