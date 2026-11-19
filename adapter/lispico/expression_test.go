package lispico_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	lispico "github.com/victorzhuk/gohan/adapter/lispico"
	"github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/core/types"
)

func TestCompileRefusesHostFunctions(t *testing.T) {
	_, err := lispico.NewExpression().Compile("1", flowdef.ExprEnv{Funcs: []string{"tool"}})
	if err == nil || !strings.Contains(err.Error(), "tool") {
		t.Fatalf("Compile() err = %v, want failure naming tool", err)
	}
}

func TestCompileRefusesUnboundNames(t *testing.T) {
	for _, tc := range []struct{ src, ident string }{
		{`missing`, "missing"},
		{`(tool "x")`, "tool"},
		{`(model "x")`, "model"},
		{`(flow "x")`, "flow"},
		{`(suspend)`, "suspend"},
		{`(+ 1 2)`, "+"},
	} {
		_, err := lispico.NewExpression().Compile(tc.src, flowdef.ExprEnv{Vars: map[string]string{"data": "map"}})
		if err == nil {
			t.Fatalf("Compile(%q) err = nil, want failure", tc.src)
		}
		if !strings.Contains(err.Error(), tc.ident) {
			t.Fatalf("Compile(%q) err = %v, want %q named", tc.src, err, tc.ident)
		}
	}
}

func TestCompileRefusesExtraForms(t *testing.T) {
	_, err := lispico.NewExpression().Compile("1 2", flowdef.ExprEnv{})
	if err == nil || !strings.Contains(err.Error(), "exactly one form") {
		t.Fatalf("Compile() err = %v, want exactly-one-form failure", err)
	}
}

func TestEvalLiteralsVectorsMaps(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want flowdef.Value
	}{
		{`1`, int64(1)},
		{`"text"`, "text"},
		{`true`, true},
		{`[1 2 3]`, []any{int64(1), int64(2), int64(3)}},
		{`[1 [2 3]]`, []any{int64(1), []any{int64(2), int64(3)}}},
		{`{:k "v"}`, map[string]any{"k": "v"}},
	} {
		prog, err := lispico.NewExpression().Compile(tc.src, flowdef.ExprEnv{})
		if err != nil {
			t.Fatalf("Compile(%q) err = %v", tc.src, err)
		}
		out, err := prog.Eval(t.Context(), flowdef.Data{}, flowdef.ExprBudget{})
		if err != nil {
			t.Fatalf("Eval(%q) err = %v", tc.src, err)
		}
		if !reflect.DeepEqual(out, tc.want) {
			t.Fatalf("Eval(%q) = %#v, want %#v", tc.src, out, tc.want)
		}
	}
}

func TestEvalBoundVariables(t *testing.T) {
	prog, err := lispico.NewExpression().Compile("x", flowdef.ExprEnv{Vars: map[string]string{"x": "int"}})
	if err != nil {
		t.Fatalf("Compile() err = %v", err)
	}
	out, err := prog.Eval(t.Context(), flowdef.Data{"x": 41}, flowdef.ExprBudget{})
	if err != nil || out != int64(41) {
		t.Fatalf("Eval() = %v, %v; want 41, nil", out, err)
	}

	prog, err = lispico.NewExpression().Compile("data", flowdef.ExprEnv{Vars: map[string]string{"data": "map"}})
	if err != nil {
		t.Fatalf("Compile() err = %v", err)
	}
	out, err = prog.Eval(t.Context(), flowdef.Data{"data": map[string]any{"k": "v"}}, flowdef.ExprBudget{})
	if err != nil {
		t.Fatalf("Eval() err = %v", err)
	}
	want := map[string]any{"k": "v"}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("Eval() = %#v, want %#v", out, want)
	}
}

func TestCostStableAcrossEval(t *testing.T) {
	prog, err := lispico.NewExpression().Compile(`[1 2 3]`, flowdef.ExprEnv{})
	if err != nil {
		t.Fatalf("Compile() err = %v", err)
	}
	first := prog.Cost()
	if first.Steps == 0 || first.Bytes == 0 {
		t.Fatalf("Cost() = %+v, want a non-zero estimate", first)
	}
	if again := prog.Cost(); again != first {
		t.Fatalf("Cost() = %+v, want %+v", again, first)
	}
	if _, err := prog.Eval(t.Context(), flowdef.Data{}, flowdef.ExprBudget{}); err != nil {
		t.Fatalf("Eval() err = %v", err)
	}
	if after := prog.Cost(); after != first {
		t.Fatalf("Cost() after Eval = %+v, want %+v", after, first)
	}
}

// vectorOf renders n integer literals inside one vector literal, so
// evaluating it pays real reduction and allocation cost.
func vectorOf(n int) string {
	var b strings.Builder
	b.WriteByte('[')
	for i := range n {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%d", i)
	}
	b.WriteByte(']')
	return b.String()
}

func TestStepsBudget(t *testing.T) {
	prog, err := lispico.NewExpression().Compile(vectorOf(256), flowdef.ExprEnv{})
	if err != nil {
		t.Fatalf("Compile() err = %v", err)
	}
	if _, err := prog.Eval(t.Context(), flowdef.Data{}, flowdef.ExprBudget{}); err != nil {
		t.Fatalf("Eval() under default budget err = %v, want success", err)
	}
	_, err = prog.Eval(t.Context(), flowdef.Data{}, flowdef.ExprBudget{Steps: 1})
	if !errors.Is(err, lispico.ErrBudgetExceeded) {
		t.Fatalf("Eval() err = %v, want ErrBudgetExceeded", err)
	}
	if got := types.ProblemOf(err).Kind; got != types.Permanent {
		t.Fatalf("ProblemOf(err).Kind = %v, want %v", got, types.Permanent)
	}
}

func TestBytesBudget(t *testing.T) {
	prog, err := lispico.NewExpression().Compile(`[1 2 3]`, flowdef.ExprEnv{})
	if err != nil {
		t.Fatalf("Compile() err = %v", err)
	}
	_, err = prog.Eval(t.Context(), flowdef.Data{}, flowdef.ExprBudget{Bytes: 1})
	if !errors.Is(err, lispico.ErrBudgetExceeded) {
		t.Fatalf("Eval() err = %v, want ErrBudgetExceeded", err)
	}
	if got := types.ProblemOf(err).Kind; got != types.Permanent {
		t.Fatalf("ProblemOf(err).Kind = %v, want %v", got, types.Permanent)
	}
}

func TestDurationBudget(t *testing.T) {
	prog, err := lispico.NewExpression().Compile(vectorOf(256), flowdef.ExprEnv{})
	if err != nil {
		t.Fatalf("Compile() err = %v", err)
	}
	_, err = prog.Eval(t.Context(), flowdef.Data{}, flowdef.ExprBudget{Duration: time.Nanosecond})
	if !errors.Is(err, lispico.ErrBudgetExceeded) {
		t.Fatalf("Eval() err = %v, want ErrBudgetExceeded", err)
	}
	if got := types.ProblemOf(err).Kind; got != types.Permanent {
		t.Fatalf("ProblemOf(err).Kind = %v, want %v", got, types.Permanent)
	}
}

func TestCallerCancelStaysContextError(t *testing.T) {
	prog, err := lispico.NewExpression().Compile(vectorOf(256), flowdef.ExprEnv{})
	if err != nil {
		t.Fatalf("Compile() err = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = prog.Eval(ctx, flowdef.Data{}, flowdef.ExprBudget{Steps: 1, Duration: time.Minute})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Eval() err = %v, want the caller's cancellation", err)
	}
}

func TestConcurrentEval(t *testing.T) {
	prog, err := lispico.NewExpression().Compile(`[1 2 3]`, flowdef.ExprEnv{})
	if err != nil {
		t.Fatalf("Compile() err = %v", err)
	}
	budget := flowdef.ExprBudget{Steps: 1000}
	want := []any{int64(1), int64(2), int64(3)}
	errs := make(chan error, 16*20)
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				out, err := prog.Eval(t.Context(), flowdef.Data{}, budget)
				if err != nil {
					errs <- err
					continue
				}
				if !reflect.DeepEqual(out, want) {
					errs <- fmt.Errorf("Eval() = %#v, want %#v", out, want)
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
