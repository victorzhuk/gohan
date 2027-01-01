// Package cel implements the flowdef.ExprLang port over cel-go: static
// compilation with type checking, a static cost estimate, and evaluation
// bounded by steps and duration.
package cel

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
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

// maxConversionBytes caps adapter-owned input measurement and output
// materialization. The expression budget's duration and caller
// cancellation also stop the walk at any container element.
const maxConversionBytes = 64 << 20

// maxMeasureDepth stops a cyclic Go value from recursing forever: a cycle
// ends as a fixed-cost leaf once the depth bound is reached.
const maxMeasureDepth = 64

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
// means no bound for that field. Input measurement and output
// materialization are adapter-owned and stop on cancellation, so they stay
// inside the budget's duration bound; the bytes field stays a build-time
// cost estimate.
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
	if err := checkInput(ctx, data, maxConversionBytes); err != nil {
		return nil, conversionError(parent, budget, err)
	}
	out, _, err := prg.ContextEval(ctx, map[string]any(data))
	if err != nil {
		return nil, evalError(parent, budget, err)
	}
	remaining := maxConversionBytes
	val, err := native(ctx, out, &remaining)
	if err != nil {
		return nil, conversionError(parent, budget, err)
	}
	return val, nil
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

// conversionError classifies an adapter-side conversion failure the same
// way evaluation failures are classified, keeping a size refusal as the
// budget error.
func conversionError(parent context.Context, budget flowdef.ExprBudget, err error) error {
	if errors.Is(err, ErrBudgetExceeded) {
		return err
	}
	return evalError(parent, budget, err)
}

// overConversion reports input or output conversion crossing the adapter
// ceiling.
func overConversion() error {
	return fmt.Errorf("%w: conversion exceeds %d bytes", ErrBudgetExceeded, maxConversionBytes)
}

// charge consumes n bytes from remaining and reports whether the ceiling
// allows them.
func charge(remaining *int, n int) bool {
	if n > *remaining {
		return false
	}
	*remaining -= n
	return true
}

// checkInput measures the activation before the evaluator adapts it,
// stopping on cancellation and capping the total footprint.
func checkInput(ctx context.Context, data flowdef.Data, limit int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	remaining := limit
	for k, v := range data {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !charge(&remaining, len(k)) {
			return overConversion()
		}
		if err := measureValue(ctx, reflect.ValueOf(v), &remaining, 0); err != nil {
			return err
		}
	}
	return nil
}

// measureValue accounts one Go value's footprint without copying it,
// checking ctx at every node so a large binding cannot outlast the
// evaluation deadline.
func measureValue(ctx context.Context, rv reflect.Value, remaining *int, depth int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !rv.IsValid() {
		if !charge(remaining, 1) {
			return overConversion()
		}
		return nil
	}
	if depth > maxMeasureDepth {
		if !charge(remaining, 8) {
			return overConversion()
		}
		return nil
	}
	switch rv.Kind() {
	case reflect.Interface, reflect.Pointer:
		if rv.IsNil() {
			if !charge(remaining, 1) {
				return overConversion()
			}
			return nil
		}
		return measureValue(ctx, rv.Elem(), remaining, depth+1)
	case reflect.String:
		if !charge(remaining, rv.Len()) {
			return overConversion()
		}
	case reflect.Bool:
		if !charge(remaining, 1) {
			return overConversion()
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Uintptr, reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128:
		if !charge(remaining, 8) {
			return overConversion()
		}
	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice && rv.IsNil() {
			if !charge(remaining, 1) {
				return overConversion()
			}
			return nil
		}
		if rv.Kind() == reflect.Slice && rv.Type().Elem().Kind() == reflect.Uint8 {
			if !charge(remaining, rv.Len()) {
				return overConversion()
			}
			return nil
		}
		if !charge(remaining, 16) {
			return overConversion()
		}
		for i := range rv.Len() {
			if err := measureValue(ctx, rv.Index(i), remaining, depth+1); err != nil {
				return err
			}
		}
	case reflect.Map:
		if rv.IsNil() {
			if !charge(remaining, 1) {
				return overConversion()
			}
			return nil
		}
		if !charge(remaining, 16) {
			return overConversion()
		}
		iter := rv.MapRange()
		for iter.Next() {
			if err := measureValue(ctx, iter.Key(), remaining, depth+1); err != nil {
				return err
			}
			if err := measureValue(ctx, iter.Value(), remaining, depth+1); err != nil {
				return err
			}
		}
	default:
		if !charge(remaining, 8) {
			return overConversion()
		}
	}
	return nil
}

// native converts a CEL value to its Go-native form: lists become []any
// and maps become map[string]any, recursively. The walk checks ctx and the
// byte ceiling at every container element.
func native(ctx context.Context, v ref.Val, remaining *int) (flowdef.Value, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch t := v.(type) {
	case traits.Lister:
		if !charge(remaining, 16) {
			return nil, overConversion()
		}
		var out []any
		it := t.Iterator()
		for it.HasNext() == celtypes.True {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			item, err := native(ctx, it.Next(), remaining)
			if err != nil {
				return nil, err
			}
			out = append(out, item)
		}
		return out, nil
	case traits.Mapper:
		if !charge(remaining, 16) {
			return nil, overConversion()
		}
		out := make(map[string]any)
		it := t.Iterator()
		for it.HasNext() == celtypes.True {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			k := it.Next()
			key := fmt.Sprint(k.Value())
			if !charge(remaining, len(key)+16) {
				return nil, overConversion()
			}
			item, err := native(ctx, t.Get(k), remaining)
			if err != nil {
				return nil, err
			}
			out[key] = item
		}
		return out, nil
	}
	return nativeScalar(ctx, v.Value(), remaining)
}

func nativeScalar(ctx context.Context, v any, remaining *int) (flowdef.Value, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n := 8
	switch t := v.(type) {
	case nil, bool:
		n = 1
	case string:
		n = len(t)
	case []byte:
		n = len(t)
	}
	if !charge(remaining, n) {
		return nil, overConversion()
	}
	return v, nil
}
