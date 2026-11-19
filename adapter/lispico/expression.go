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
// wraps the caller context with a deadline.
func (p *program) Eval(ctx context.Context, data flowdef.Data, budget flowdef.ExprBudget) (flowdef.Value, error) {
	env := core.NewEnv(nil)
	for k, v := range data {
		lv, err := core.FromGoValue(v)
		if err != nil {
			return nil, fmt.Errorf("lispico: eval: binding %q: %w", k, err)
		}
		if err := env.Set(k, lv); err != nil {
			return nil, fmt.Errorf("lispico: eval: binding %q: %w", k, err)
		}
	}
	parent := ctx
	ctx = core.WithEvalResourceLimits(ctx, budget.Steps, budget.Bytes)
	if budget.Duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, budget.Duration)
		defer cancel()
	}
	res, err := p.eval.Eval(ctx, p.form, env)
	if err != nil {
		return nil, evalError(parent, budget, err)
	}
	out, err := core.ToGoValue(res)
	if err != nil {
		return nil, fmt.Errorf("lispico: eval: %w", err)
	}
	return out, nil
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
