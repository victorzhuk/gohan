package lispico

import (
	"context"
	"errors"
	"fmt"

	"github.com/victorzhuk/go-lispico/core"
	"github.com/victorzhuk/gohan/core/flowdef"
)

// ErrBudgetExceeded reports an evaluation that crossed the steps, bytes or
// duration bound of its expression budget.
var ErrBudgetExceeded = errors.New("lispico: expression budget exceeded")

// Expression is the restricted flowdef.ExprLang over the fail-closed
// go-lispico dialect: no special forms beyond the empty base and a
// vocabulary that admits no builtin, so every evaluation is a tree of
// literals, vectors, maps and declared variables only.
type Expression struct{}

// NewExpression returns the restricted expression language.
func NewExpression() Expression { return Expression{} }

// Name identifies the language to callers holding a Lang.
func (Expression) Name() string { return "lisp" }

// Capabilities reports the language capabilities: deterministic evaluation
// over a dialect with no host state and a bounded reduction and allocation
// budget for every evaluation.
func (Expression) Capabilities() flowdef.Capability {
	return flowdef.Deterministic | flowdef.StepLimit
}

// restricted is the fail-closed dialect. The non-nil empty vocabulary is
// what admits no builtin: a nil vocabulary would leave every registered
// builtin callable.
var restricted = mustDialect()

func mustDialect() core.Dialect {
	d, err := core.NewDialect(core.DialectSpec{Base: core.BaseEmpty, Vocab: map[string]string{}})
	if err != nil {
		panic(fmt.Sprintf("lispico: restricted dialect: %v", err))
	}
	return d
}

// Compile parses exactly one form over the restricted dialect and checks
// every symbol against the declared variables, so a host reference fails at
// Build instead of only at evaluation. Host functions are refused: v1
// admits none, and the dialect exposes no way to bind one.
func (Expression) Compile(src string, env flowdef.ExprEnv) (flowdef.Program, error) {
	if len(env.Funcs) > 0 {
		return nil, fmt.Errorf("lispico: function %q: host functions are not admitted", env.Funcs[0])
	}
	forms, err := restricted.Read(src)
	if err != nil {
		return nil, fmt.Errorf("lispico: compile: %w", err)
	}
	if len(forms) != 1 {
		return nil, fmt.Errorf("lispico: compile: want exactly one form, got %d", len(forms))
	}
	form := forms[0]
	if err := checkNames(form, env.Vars); err != nil {
		return nil, err
	}
	eval, err := core.NewEvaluatorWithDialect(restricted)
	if err != nil {
		return nil, fmt.Errorf("lispico: compile: %w", err)
	}
	return &program{eval: eval, form: form, cost: estimate(form)}, nil
}

// checkNames rejects every symbol outside the declared environment. Map
// keys and keywords are values, not names, and never reach a host.
func checkNames(v core.Value, vars map[string]string) error {
	switch t := v.(type) {
	case core.Symbol:
		if _, ok := vars[t.V]; !ok {
			return fmt.Errorf("lispico: name %q is not declared in the expression environment", t.V)
		}
	case core.List:
		for _, item := range t.ToSlice() {
			if err := checkNames(item, vars); err != nil {
				return err
			}
		}
	case core.Vector:
		for _, item := range t.ToSlice() {
			if err := checkNames(item, vars); err != nil {
				return err
			}
		}
	case *core.HashMap:
		var walkErr error
		t.Each(func(k, val core.Value) {
			if walkErr != nil {
				return
			}
			if err := checkNames(k, vars); err != nil {
				walkErr = err
				return
			}
			walkErr = checkNames(val, vars)
		})
		if walkErr != nil {
			return walkErr
		}
	}
	return nil
}

// estimate counts the nodes of the parsed form and its literal footprint:
// string lengths, eight bytes per number, one per bool or nil.
func estimate(v core.Value) flowdef.CostEstimate {
	var cost flowdef.CostEstimate
	var walk func(core.Value)
	walk = func(v core.Value) {
		cost.Steps++
		switch t := v.(type) {
		case core.String:
			cost.Bytes += len(t.V)
		case core.Int, core.Float:
			cost.Bytes += 8
		case core.Bool, core.Nil:
			cost.Bytes++
		case core.List:
			for _, item := range t.ToSlice() {
				walk(item)
			}
		case core.Vector:
			for _, item := range t.ToSlice() {
				walk(item)
			}
		case *core.HashMap:
			t.Each(func(k, val core.Value) {
				walk(k)
				walk(val)
			})
		}
	}
	walk(v)
	return cost
}

// program is one parsed form with its evaluator and static cost. The form
// tree is immutable, so concurrent Eval calls share it safely; all mutable
// evaluation state lives in the caller's context.
type program struct {
	eval core.Evaluator
	form core.Value
	cost flowdef.CostEstimate
}

// Cost returns the estimate computed once at compile time.
func (p *program) Cost() flowdef.CostEstimate { return p.cost }

// Eval evaluates the form over data under the budget. A zero Steps or
// Bytes field keeps the library's default ceiling; a positive Duration
// wraps the caller context with a deadline. Input binding conversion and
// output materialization are adapter-owned and bounded by the same bytes
// ceiling and by ctx cancellation.
func (p *program) Eval(ctx context.Context, data flowdef.Data, budget flowdef.ExprBudget) (flowdef.Value, error) {
	parent := ctx
	if budget.Duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, budget.Duration)
		defer cancel()
	}
	limit := budget.Bytes
	if limit <= 0 {
		limit = int(core.DefaultMaxAllocationBytes)
	}
	if err := ctx.Err(); err != nil {
		return nil, conversionFailure(parent, budget, err)
	}
	env := core.NewEnv(nil)
	remaining := limit
	for k, v := range data {
		if err := ctx.Err(); err != nil {
			return nil, conversionFailure(parent, budget, err)
		}
		if err := spendConversion(&remaining, limit, len(k)); err != nil {
			return nil, fmt.Errorf("%w: binding %q", err, k)
		}
		lv, err := fromGoValue(ctx, v, &remaining, limit)
		if err != nil {
			if errors.Is(err, ErrBudgetExceeded) {
				return nil, fmt.Errorf("%w: binding %q", err, k)
			}
			return nil, conversionFailure(parent, budget, err)
		}
		if err := env.Set(k, lv); err != nil {
			return nil, fmt.Errorf("lispico: eval: binding %q: %w", k, err)
		}
	}
	ctx = core.WithEvalResourceLimits(ctx, budget.Steps, budget.Bytes)
	res, err := p.eval.Eval(ctx, p.form, env)
	if err != nil {
		return nil, evalError(parent, budget, err)
	}
	remaining = limit
	out, err := toGoValue(ctx, res, &remaining, limit)
	if err != nil {
		return nil, conversionFailure(parent, budget, err)
	}
	return out, nil
}

// conversionFailure classifies a conversion failure the same way
// evaluation failures are classified, keeping a size refusal as the
// budget error.
func conversionFailure(parent context.Context, budget flowdef.ExprBudget, err error) error {
	if errors.Is(err, ErrBudgetExceeded) {
		return err
	}
	return evalError(parent, budget, err)
}

// spendConversion consumes n bytes from remaining against the conversion
// ceiling.
func spendConversion(remaining *int, limit, n int) error {
	if n > *remaining {
		return fmt.Errorf("%w: conversion exceeds %d bytes", ErrBudgetExceeded, limit)
	}
	*remaining -= n
	return nil
}

// fromGoValue converts one native Go value to its Lisp form without
// copying past the conversion ceiling and stops on ctx cancellation.
func fromGoValue(ctx context.Context, v any, remaining *int, limit int) (core.Value, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch val := v.(type) {
	case nil:
		return core.Nil{}, spendConversion(remaining, limit, 1)
	case bool:
		return core.Bool{V: val}, spendConversion(remaining, limit, 1)
	case int:
		return core.Int{V: int64(val)}, spendConversion(remaining, limit, 8)
	case int64:
		return core.Int{V: val}, spendConversion(remaining, limit, 8)
	case float64:
		return core.Float{V: val}, spendConversion(remaining, limit, 8)
	case string:
		return core.String{V: val}, spendConversion(remaining, limit, len(val))
	case []any:
		if err := spendConversion(remaining, limit, 16); err != nil {
			return nil, err
		}
		items := make([]core.Value, len(val))
		for i, item := range val {
			lv, err := fromGoValue(ctx, item, remaining, limit)
			if err != nil {
				return nil, err
			}
			items[i] = lv
		}
		return core.NewVector(items), nil
	case map[string]any:
		if err := spendConversion(remaining, limit, 16); err != nil {
			return nil, err
		}
		m := core.NewHashMap()
		var err error
		for k, item := range val {
			if err := spendConversion(remaining, limit, len(k)+16); err != nil {
				return nil, err
			}
			value, ferr := fromGoValue(ctx, item, remaining, limit)
			if ferr != nil {
				return nil, ferr
			}
			m, _, err = m.Assoc(core.Keyword{V: k}, value)
			if err != nil {
				return nil, err
			}
		}
		return m, nil
	default:
		return nil, fmt.Errorf("unsupported Go type: %T", v)
	}
}

// toGoValue materializes one Lisp value into its native Go form under the
// conversion ceiling, checking ctx at every container element.
func toGoValue(ctx context.Context, v core.Value, remaining *int, limit int) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch val := v.(type) {
	case core.Nil:
		return nil, spendConversion(remaining, limit, 1)
	case core.Bool:
		return val.V, spendConversion(remaining, limit, 1)
	case core.Int:
		return val.V, spendConversion(remaining, limit, 8)
	case core.Float:
		return val.V, spendConversion(remaining, limit, 8)
	case core.String:
		return val.V, spendConversion(remaining, limit, len(val.V))
	case core.Keyword:
		return val.V, spendConversion(remaining, limit, len(val.V))
	case core.Symbol:
		return val.V, spendConversion(remaining, limit, len(val.V))
	case core.Vector:
		return toGoSlice(ctx, val.Len(), val.At, remaining, limit)
	case core.List:
		return toGoSlice(ctx, val.Len(), val.At, remaining, limit)
	case *core.HashMap:
		if err := spendConversion(remaining, limit, 16); err != nil {
			return nil, err
		}
		result := make(map[string]any)
		var convErr error
		val.Each(func(k, item core.Value) {
			if convErr != nil {
				return
			}
			if err := ctx.Err(); err != nil {
				convErr = err
				return
			}
			keyVal, err := toGoValue(ctx, k, remaining, limit)
			if err != nil {
				convErr = err
				return
			}
			keyStr, ok := keyVal.(string)
			if !ok {
				convErr = fmt.Errorf("map key must convert to string, got %T", keyVal)
				return
			}
			value, err := toGoValue(ctx, item, remaining, limit)
			if err != nil {
				convErr = err
				return
			}
			result[keyStr] = value
		})
		if convErr != nil {
			return nil, convErr
		}
		return result, nil
	default:
		return nil, fmt.Errorf("unsupported Lisp type: %T", v)
	}
}

func toGoSlice(ctx context.Context, n int, at func(int) core.Value, remaining *int, limit int) (any, error) {
	if err := spendConversion(remaining, limit, 16); err != nil {
		return nil, err
	}
	result := make([]any, n)
	for i := range n {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		item, err := toGoValue(ctx, at(i), remaining, limit)
		if err != nil {
			return nil, err
		}
		result[i] = item
	}
	return result, nil
}

// evalError maps an evaluation failure onto the budget error when the
// budget caused it, keeps caller cancellation as the context error and
// wraps everything else. parent is the caller's context: only it tells a
// budget deadline from a deadline the caller brought.
func evalError(parent context.Context, budget flowdef.ExprBudget, err error) error {
	var lerr *core.LispicoError
	if errors.As(err, &lerr) && lerr.Code == core.CodeResourceLimit {
		return fmt.Errorf("%w: steps %d bytes %d", ErrBudgetExceeded, budget.Steps, budget.Bytes)
	}
	if errors.Is(err, context.DeadlineExceeded) && budget.Duration > 0 && parent.Err() == nil {
		return fmt.Errorf("%w: duration %s", ErrBudgetExceeded, budget.Duration)
	}
	if cerr := parent.Err(); cerr != nil {
		return cerr
	}
	return fmt.Errorf("lispico: eval: %w", err)
}
