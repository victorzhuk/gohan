package flow

import (
	"fmt"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/core/runtime"
)

// CompileOption configures the definition compiler.
type CompileOption func(*compileConfig)

// compileConfig holds the stack, expression language and environment a
// definition compiles with.
type compileConfig struct {
	stack    *gohan.Stack
	lang     flowdef.ExprLang
	env      flowdef.ExprEnv
	budget   flowdef.ExprBudget
	registry *executorRegistry
}

// OnStack binds the stack a compiled definition resolves recipes, child
// flows and runtimes through. Compile refuses without one.
func OnStack(s *gohan.Stack) CompileOption {
	return func(c *compileConfig) { c.stack = s }
}

// WithExprLang admits the language the definition's expressions compile
// with.
func WithExprLang(l flowdef.ExprLang) CompileOption {
	return func(c *compileConfig) { c.lang = l }
}

// WithExprEnv names the variables and functions the definition's
// expressions resolve against.
func WithExprEnv(env flowdef.ExprEnv) CompileOption {
	return func(c *compileConfig) { c.env = env }
}

// WithExprBudget bounds the definition's expressions at compile and at
// evaluation: the static cost must fit at compile, and evaluation honors
// the steps and duration fields.
func WithExprBudget(b flowdef.ExprBudget) CompileOption {
	return func(c *compileConfig) { c.budget = b }
}

// withRegistry binds the executor registry the compiled definitions
// resolve nested call flows through.
func withRegistry(r *executorRegistry) CompileOption {
	return func(c *compileConfig) { c.registry = r }
}

// Compile validates one definition and returns its in-process flow. Flow
// calls and the pure verbs run; tool and model calls refuse outside a
// governed run.
func Compile(def flowdef.Definition, opts ...CompileOption) (gohan.Flow[flowdef.Data, flowdef.Data], error) {
	f, _, err := compileDef(def, opts)
	return f, err
}

// Compiler returns the gohan.DefinitionCompiler admitted definitions
// compile with: it validates one definition against s and produces both
// the governed runtime constructor and the in-process flow.
func Compiler(opts ...CompileOption) gohan.DefinitionCompiler {
	// One registry per invocation: the compiled executors stay inside the
	// build that compiled them, so two stacks compiling the same name at
	// different versions never see each other's executor.
	opts = append(opts, withRegistry(&executorRegistry{}))
	return func(s *gohan.Stack, def flowdef.Definition) (gohan.CompiledDefinition, error) {
		var c compileConfig
		for _, opt := range opts {
			opt(&c)
		}
		all := make([]CompileOption, 0, len(opts)+3)
		all = append(all, OnStack(s))
		// Without an explicit language the compiled definition uses the
		// language, environment and budget Build admitted for this stack;
		// an explicit option still wins.
		all = append(all, WithExprBudget(s.ExprBudget()))
		if c.lang == nil {
			all = append(all, WithExprLang(s.ExprLang()), WithExprEnv(s.ExprEnv()))
		}
		all = append(all, opts...)
		f, ex, err := compileDef(def, all)
		if err != nil {
			return gohan.CompiledDefinition{}, err
		}
		return gohan.CompiledDefinition{
			NewRuntime: func() runtime.Runtime { return &defRuntime{exec: ex} },
			Flow:       f,
		}, nil
	}
}

// compileDef validates the definition and builds the executor the
// in-process flow and the governed runtime share. Every expression
// compiles here, so the executor never parses at run time.
func compileDef(def flowdef.Definition, opts []CompileOption) (gohan.Flow[flowdef.Data, flowdef.Data], *executor, error) {
	var c compileConfig
	for _, opt := range opts {
		opt(&c)
	}
	if err := flowdef.Validate(def); err != nil {
		return nil, nil, err
	}
	if c.stack == nil {
		return nil, nil, fmt.Errorf("flow.compile: %q: no stack", def.Name)
	}
	registry := c.registry
	if registry == nil {
		registry = &executorRegistry{}
	}
	ex := &executor{
		def:         def,
		stack:       c.stack,
		lang:        c.lang,
		env:         c.env,
		budget:      c.budget,
		registry:    registry,
		recipes:     make(map[string]gohan.RecipeCall),
		exprs:       make(map[string]flowdef.Program),
		resultExprs: make(map[string]flowdef.Program),
	}
	if err := ex.compileSteps(def.Steps); err != nil {
		return nil, nil, err
	}
	registry.store(def.Name, ex)
	f := gohan.FlowFunc("flowdef."+def.Name, ex.invoke)
	return f, ex, nil
}

// compileSteps walks one body's steps, resolving every expression and
// every model recipe before the definition admits.
func (e *executor) compileSteps(steps []flowdef.Step) error {
	for i := range steps {
		if err := e.compileStep(steps[i]); err != nil {
			return err
		}
	}
	return nil
}

func (e *executor) compileStep(s flowdef.Step) error {
	if s.Input != "" {
		if err := e.compileExpr(s.ID, s.Input, e.env, e.exprs); err != nil {
			return err
		}
	}
	if s.Output != "" {
		if err := e.compileExpr(s.ID, s.Output, e.resultEnv(), e.resultExprs); err != nil {
			return err
		}
	}
	switch s.Kind {
	case flowdef.StepDo:
		return e.compileSteps(s.Do)
	case flowdef.StepFor:
		return e.compileSteps(s.For.Body)
	case flowdef.StepFork:
		return e.compileSteps(s.Fork.Body)
	case flowdef.StepSwitch:
		sw := s.Switch
		if sw.Expr != "" {
			if err := e.compileExpr(s.ID, sw.Expr, e.env, e.exprs); err != nil {
				return err
			}
		}
		if cl := sw.Classify; cl != nil {
			if len(cl.Labels) == 0 {
				return fmt.Errorf("flow.compile: %q: step %q: classify labels must not be empty", e.def.Name, s.ID)
			}
			if cl.Profile == "" {
				return fmt.Errorf("flow.compile: %q: step %q: classify profile is empty", e.def.Name, s.ID)
			}
			if _, err := e.stack.RecipeModel(cl.Profile); err != nil {
				return fmt.Errorf("flow.compile: %q: step %q: classify profile %q: %w", e.def.Name, s.ID, cl.Profile, err)
			}
		}
		for _, c := range sw.Cases {
			if err := e.compileSteps(c.Body); err != nil {
				return err
			}
		}
		return nil
	case flowdef.StepTry:
		if err := e.compileSteps(s.Try.Body); err != nil {
			return err
		}
		return e.compileSteps(s.Try.Catch)
	case flowdef.StepSet:
		return e.compileExpr(s.ID, s.Set.Expr, e.env, e.exprs)
	case flowdef.StepCall:
		return e.compileCall(s)
	}
	return nil
}

// compileCall resolves call model profiles at compile time. Flow names
// resolve through s.DefinitionFlow at run time and tool names resolve
// through the governed run, so neither checks here.
func (e *executor) compileCall(s flowdef.Step) error {
	if s.Call.Kind != flowdef.CallModel {
		return nil
	}
	rc, err := e.stack.RecipeModel(s.Call.Name)
	if err != nil {
		return fmt.Errorf("flow.compile: %q: step %q: call model %q: %w", e.def.Name, s.ID, s.Call.Name, err)
	}
	e.recipes[s.Call.Name] = rc
	return nil
}

func (e *executor) compileExpr(stepID, src string, env flowdef.ExprEnv, into map[string]flowdef.Program) error {
	if e.lang == nil {
		return fmt.Errorf("flow.compile: %q: step %q: expression needs an expression language", e.def.Name, stepID)
	}
	prog, err := e.lang.Compile(src, env)
	if err != nil {
		return fmt.Errorf("flow.compile: %q: step %q: compile expression: %w", e.def.Name, stepID, err)
	}
	cost := prog.Cost()
	if e.budget.Steps > 0 && cost.Steps > e.budget.Steps {
		return fmt.Errorf("flow.compile: %q: step %q: expression cost %d exceeds budget %d", e.def.Name, stepID, cost.Steps, e.budget.Steps)
	}
	if e.budget.Bytes > 0 && cost.Bytes > e.budget.Bytes {
		return fmt.Errorf("flow.compile: %q: step %q: expression bytes %d exceed budget %d", e.def.Name, stepID, cost.Bytes, e.budget.Bytes)
	}
	into[src] = prog
	return nil
}

// resultEnv widens the expression environment with the step result under
// the name an output expression resolves it by.
func (e *executor) resultEnv() flowdef.ExprEnv {
	vars := make(map[string]string, len(e.env.Vars)+1)
	for k, v := range e.env.Vars {
		vars[k] = v
	}
	vars["result"] = "any"
	return flowdef.ExprEnv{Vars: vars, Funcs: e.env.Funcs}
}
