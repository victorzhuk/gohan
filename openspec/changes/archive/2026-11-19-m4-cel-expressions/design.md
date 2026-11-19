# Design

## Context

The `languages` spec fixes three language tiers (definitions, expressions, scripts) and one contract each. Expressions are routing and transforms over run `Data`, evaluated by an `ExprLang`, and the spec's tier table requires `Deterministic + StepLimit`, with `TypeCheck` preferred. `ADR-0085` makes the `Lang` port carry a declared capability set and makes `adapter/cel` the default `ExprLang`. `ADR-0080` fixes that no expression can call a tool, a model or `suspend`, so v1 expressions are non-Turing-complete and their cost is bounded and measurable.

The spec declares the port shapes (`Lang`, `ExprLang`, `Program`, `ExprEnv`, `CostEstimate`, `ExprBudget`) in `openspec/specs/languages/spec.md:24-78` and names the adapter at `:88`. No Go implementation exists. `m4-flowdef-core` ships the definition model and `Build`; this child ships the `ExprLang` that `Build` compiles with.

## Goals

- Implement the default `ExprLang` with the declared capability set, so `Build` admits it.
- Reject host calls and unknown names at compile, never at run time.
- Derive the cost estimate from the compiled program, and enforce the runtime budget through the expression language's own cost limits.

Non-Goals:

- Definitions, `flowdef` or `std/flow.Compile`; those belong to `m4-flowdef-core`.
- The Lisp front-end and its restricted `ExprLang`; those belong to `m4-lispico-frontend`.
- `MemoryAccounting`, `Hermetic`, `Snapshot` and `Continuations`; a script tier is later work (`ADR-0080`).

## Decisions

### Declared capabilities

`adapter/cel` declares exactly `Deterministic|StepLimit|TypeCheck`.

- `Deterministic` holds because CEL evaluation is a pure function of the compiled program and the run `Data`. No host call, clock, random source or I/O is reachable, so re-evaluating the same program over the same `Data` yields the same `Value` and replay over recorded results is reproducible.
- `StepLimit` holds because the language is non-Turing-complete: evaluation has a static cost upper bound and the runtime enforces a cost limit, so an expression always terminates within its budget. `Build` refuses an `ExprLang` without it (`openspec/specs/languages/spec.md:86`), which makes this bit mandatory rather than a preference.
- `TypeCheck` holds because the expression is checked against the declared `ExprEnv` and the step's `Data` schema at `Compile`; a name or type error surfaces at `Build`, not mid-run. The tier table marks it preferred; the adapter declares it because the checker is available and it turns the compile step into the validation step `Build` needs.

Not declared: `MemoryAccounting` (the adapter bounds work by cost, not by live allocation accounting), `Hermetic` (the `ScriptLang` capability for injected host functions; v1 admits none), `Snapshot` and `Continuations` (no suspension path exists).

### Host-call and unknown-name rejection at compile

`Compile(src string, env ExprEnv) (Program, error)` builds the expression against exactly the names in `env.Vars` and `env.Funcs`. A reference to a name or function outside that set fails compilation. Because `expr` values are evaluated by the `ExprLang` and cannot call a tool, a model or `suspend`, the rejection is structural: the environment never carries a host binding, so a host-call reference and an unknown name both fall out as the same compile-time error class, naming the offending identifier. This is what `languages.expression-cannot-escape` and `engines.expression-cannot-reach-a-host-call` assert.

### Cost source

`Cost() CostEstimate` derives from the compiled program's AST, never from an evaluation. `CostEstimate.Steps` is the compiled AST's node count, the same static measure the runtime cost accounting charges against. `CostEstimate.Bytes` is the compiled AST's constant-data footprint. The estimate is monotone in the expression source and stable across evaluations of the same program.

`Build` compares `Cost()` against the flow's `ExprBudget`. An expression whose `Cost()` exceeds the declared `ExprBudget` is rejected at `Build`.

### Runtime budget enforcement

`Program.Eval(ctx context.Context, data Data, budget ExprBudget) (Value, error)` enforces the budget through the expression language's own cost limits, not through a gohan-side counter:

- `ExprBudget.Steps` becomes the evaluation's cost limit. The runtime accounts the same units `CostEstimate.Steps` estimates, so an expression accepted at `Build` fits the limit its estimate fits.
- `ExprBudget.Duration` becomes the evaluation deadline on the context.
- `ExprBudget.Bytes` is a build-time comparison against `CostEstimate.Bytes`. The adapter does not declare `MemoryAccounting`, so it does not account live allocation at run time; the byte budget is refused at `Build` when the compiled footprint already exceeds it.

An expression that exceeds `Steps` or `Duration` fails the step `Permanent`, not as a retryable error: the failure is a property of the expression, and re-running it would exceed the budget the same way.

### External pin

`github.com/cel-expr/cel-go v0.33.2`. Re-verify against the module proxy at implementation admission and record the actual pin; no silent upgrade. Recorded at admission: the module is `cel.dev/cel-go v0.33.2` (repository `github.com/cel-expr/cel-go`); requiring the repository path fails because the published go.mod declares `cel.dev/cel-go`.

## Frozen contracts

**10. CEL (`m4-cel-expressions`).** `adapter/cel` over `github.com/cel-expr/cel-go v0.33.2`. It declares `Deterministic|StepLimit|TypeCheck`; `Cost()` derives from the compiled program's AST size, the runtime budget is enforced through CEL cost limits, and a reference to a host call is rejected at `Compile`.

The port shapes are the frozen declarations at `openspec/specs/languages/spec.md:24-78`; this child adds no field and changes no signature. Scenario ownership: `languages.expression-cannot-escape`, `languages.expression-budget`, `engines.expression-cannot-reach-a-host-call`. No new ids.

## Risks

- The AST-derived estimate and the runtime cost unit must be the same unit, or an accepted expression can exceed its limit. The implementation pins both to the language's own cost accounting and asserts the relation in a test.
- A cost limit can truncate a legitimate large expression just below the budget boundary; the failure must name the budget and the estimate, never a generic timeout.
- The pin is a snapshot; an upstream cost-accounting change between versions would move the estimate. The module pin is recorded and re-verified at admission.

## Migration Plan

Additive. The adapter is a new module; `core`, `std` and the shipped port shapes are untouched. The proposed scenarios are registered and the `languages` delta is synced at admission. `Build` begins admitting the default `ExprLang` once this adapter and `m4-flowdef-core` both land.
