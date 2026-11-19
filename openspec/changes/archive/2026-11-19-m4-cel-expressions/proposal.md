# Proposal

## Why

The `languages` spec names `adapter/cel` the default `ExprLang`, but no Cel adapter exists. Definitions cannot be compiled today: `Build` has no expression language to compile with, and the two expression scenarios in the spec have no implementation behind them. The definition front-end lands in `m4-flowdef-core`; without an admitted `ExprLang` its compile step has nothing to call.

## What Changes

- Add `adapter/cel` over `github.com/cel-expr/cel-go v0.33.2` implementing the `ExprLang` port: `Compile` rejects any reference to a host call, `Cost()` derives from the compiled program's AST, and runtime evaluation enforces its budget through the expression language's own cost limits.
- Declare the adapter's capability set as `Deterministic|StepLimit|TypeCheck`, the set `Build` requires of an `ExprLang`.
- Keep expressions non-Turing-complete: a definition or expression still cannot call a tool, a model or `suspend` (ADR-0080).

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `languages`: the CEL expression language contract — admitted capability set, host-call rejection at compile, the AST-derived cost source and the budget enforcement mechanism. No existing scenario text or requirement changes.

## Impact

The new adapter depends on `github.com/cel-expr/cel-go v0.33.2` and adds one module to the workspace. `core`, `std` and the frozen `Lang`, `ExprLang`, `Program`, `CostEstimate` and `ExprBudget` shapes are unchanged. The `engines` scenario `engines.expression-cannot-reach-a-host-call` gains its implementation here; no `engines` delta is needed because the requirement already exists. ADR-0199 records the default-language decision, the cost source and the admission capabilities.
