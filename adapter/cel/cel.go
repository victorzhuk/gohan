// Package cel implements the flowdef.ExprLang port over cel-go: static
// compilation with type checking, a static cost estimate, and evaluation
// bounded by steps and duration.
package cel

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	celgo "cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	celtypes "cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/common/types/traits"
	"cel.dev/cel-go/interpreter"

	"github.com/victorzhuk/gohan/core/flowdef"
)

// ErrBudgetExceeded reports an evaluation that crossed the steps or
// duration bound of its expression budget.
var ErrBudgetExceeded = errors.New("cel: expression budget exceeded")

// ErrInvalidBudget reports a negative expression budget: no field can run
// under a negative bound.
var ErrInvalidBudget = errors.New("cel: expression budget must not be negative")

// programCacheCap bounds the per-program plan cache; beyond it, plans are
// built transiently per evaluation.
const programCacheCap = 8

// Lang is the CEL expression language.
type Lang struct{}

// New returns the CEL expression language.
func New() Lang { return Lang{} }

// Name returns the language name.
func (Lang) Name() string { return "cel" }

// Capabilities returns the language capabilities: deterministic evaluation,
// a bounded step budget and static type checking.
func (Lang) Capabilities() flowdef.Capability {
	return flowdef.Deterministic | flowdef.StepLimit | flowdef.TypeCheck
}

// Compile parses and type-checks one expression over the declared
// variables. Host functions are refused: v1 admits none, and the adapter
// cannot bind implementations from names alone.
func (Lang) Compile(src string, env flowdef.ExprEnv) (flowdef.Program, error) {
	if len(env.Funcs) > 0 {
		return nil, fmt.Errorf("cel: function %q: host functions are not admitted", env.Funcs[0])
	}
	opts := make([]celgo.EnvOption, 0, len(env.Vars))
	for name, typ := range env.Vars {
		t, err := celType(name, typ)
		if err != nil {
			return nil, err
		}
		opts = append(opts, celgo.Variable(name, t))
	}
	celEnv, err := celgo.NewEnv(opts...)
	if err != nil {
		return nil, fmt.Errorf("cel: env: %w", err)
	}
	celAst, issues := celEnv.Compile(src)
	if err := issues.Err(); err != nil {
		return nil, fmt.Errorf("cel: compile: %w", err)
	}
	est, err := celEnv.EstimateCost(celAst, nil)
	if err != nil {
		return nil, fmt.Errorf("cel: estimate: %w", err)
	}
	return &compiledProgram{
		env: celEnv,
		ast: celAst,
		cost: flowdef.CostEstimate{
			Steps: clampSteps(est.Max),
			Bytes: literalBytes(celAst),
		},
		byBudget: make(map[flowdef.ExprBudget]celgo.Program),
	}, nil
}

// celType maps a declared type string to a CEL type.
func celType(name, typ string) (*celgo.Type, error) {
	switch typ {
	case "", "any":
		return celgo.DynType, nil
	case "string":
		return celgo.StringType, nil
	case "bytes":
		return celgo.BytesType, nil
	case "int":
		return celgo.IntType, nil
	case "uint":
		return celgo.UintType, nil
	case "double", "float", "number":
		return celgo.DoubleType, nil
	case "bool", "boolean":
		return celgo.BoolType, nil
	case "timestamp":
		return celgo.TimestampType, nil
	case "duration":
		return celgo.DurationType, nil
	case "list", "[]any":
		return celgo.ListType(celgo.DynType), nil
	case "map", "object", "data", "map[string]any":
		return celgo.MapType(celgo.StringType, celgo.DynType), nil
	}
	return nil, fmt.Errorf("cel: variable %q: unknown type %q", name, typ)
}

// clampSteps folds a static step bound that exceeds the platform int into
// MaxInt, so an unknown estimate keeps failing a budgeted build.
func clampSteps(max uint64) int {
	if max > math.MaxInt {
		return math.MaxInt
	}
	return int(max)
}

// literalBytes sums the constant-data footprint of the expression's
// literal nodes.
func literalBytes(celAst *celgo.Ast) int {
	total := 0
	ast.PostOrderVisit(celAst.NativeRep().Expr(), ast.NewExprVisitor(func(e ast.Expr) {
		if e.Kind() != ast.LiteralKind {
			return
		}
		switch v := e.AsLiteral().Value().(type) {
		case string:
			total += len(v)
		case []byte:
			total += len(v)
		case bool:
			total++
		case int64, uint64, float64:
			total += 8
		case time.Duration, time.Time:
			total += 8
		}
	}))
	return total
}

// compiledProgram is one type-checked expression with its static cost and
// a per-budget plan cache shared by concurrent evaluations.
type compiledProgram struct {
	env  *celgo.Env
	ast  *celgo.Ast
	cost flowdef.CostEstimate

	mu       sync.Mutex
	byBudget map[flowdef.ExprBudget]celgo.Program
}

// Cost returns the static cost estimate computed at compile time.
func (p *compiledProgram) Cost() flowdef.CostEstimate { return p.cost }

// Eval evaluates the expression over data under the budget. A zero field
// means no bound for that field.
func (p *compiledProgram) Eval(ctx context.Context, data flowdef.Data, budget flowdef.ExprBudget) (flowdef.Value, error) {
	if budget.Steps < 0 || budget.Bytes < 0 || budget.Duration < 0 {
		return nil, fmt.Errorf("%w: steps %d, bytes %d, duration %s", ErrInvalidBudget, budget.Steps, budget.Bytes, budget.Duration)
	}
	prg, err := p.plan(budget)
	if err != nil {
		return nil, err
	}
	parent := ctx
	if budget.Duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, budget.Duration)
		defer cancel()
	}
	out, _, err := prg.ContextEval(ctx, map[string]any(data))
	if err != nil {
		return nil, evalError(parent, budget, err)
	}
	return native(out)
}

// plan returns the plan for the budget, caching it for reuse across
// evaluations.
func (p *compiledProgram) plan(budget flowdef.ExprBudget) (celgo.Program, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if prg, ok := p.byBudget[budget]; ok {
		return prg, nil
	}
	opts := []celgo.ProgramOption{celgo.InterruptCheckFrequency(100)}
	if budget.Steps > 0 {
		opts = append(opts, celgo.CostLimit(uint64(budget.Steps)))
	}
	prg, err := p.env.Program(p.ast, opts...)
	if err != nil {
		return nil, fmt.Errorf("cel: plan: %w", err)
	}
	if len(p.byBudget) < programCacheCap {
		p.byBudget[budget] = prg
	}
	return prg, nil
}

// expired reports whether ctx carries a deadline that has already passed,
// so a caller deadline is not mistaken for a budget deadline.
func expired(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()
	return ok && !deadline.After(time.Now())
}

// evalError maps an evaluation failure onto the budget error when the
// budget caused it, keeps caller cancellation as the context error and
// wraps everything else. parent is the caller's context: only it tells a
// budget deadline from a deadline the caller brought.
func evalError(parent context.Context, budget flowdef.ExprBudget, err error) error {
	var cancelled interpreter.EvalCancelledError
	if errors.As(err, &cancelled) && cancelled.Cause == interpreter.CostLimitExceeded {
		return fmt.Errorf("%w: steps %d", ErrBudgetExceeded, budget.Steps)
	}
	// A budget deadline reports as a budget overrun even when the caller
	// cancels in the same instant; only a caller deadline that has passed
	// reports cancellation.
	if errors.Is(err, context.DeadlineExceeded) && budget.Duration > 0 && !expired(parent) {
		return fmt.Errorf("%w: duration %s", ErrBudgetExceeded, budget.Duration)
	}
	if cerr := parent.Err(); cerr != nil {
		return cerr
	}
	return fmt.Errorf("cel: eval: %w", err)
}

// native converts a CEL value to its Go-native form: lists become []any
// and maps become map[string]any, recursively.
func native(v ref.Val) (flowdef.Value, error) {
	switch t := v.(type) {
	case traits.Lister:
		var out []any
		it := t.Iterator()
		for it.HasNext() == celtypes.True {
			item, err := native(it.Next())
			if err != nil {
				return nil, err
			}
			out = append(out, item)
		}
		return out, nil
	case traits.Mapper:
		out := make(map[string]any)
		it := t.Iterator()
		for it.HasNext() == celtypes.True {
			k := it.Next()
			item, err := native(t.Get(k))
			if err != nil {
				return nil, err
			}
			out[fmt.Sprint(k.Value())] = item
		}
		return out, nil
	}
	return v.Value(), nil
}
