# ADR-0199: `adapter/cel` is the default `ExprLang`; cost comes from the compiled AST and the admitted capability set is `Deterministic|StepLimit|TypeCheck`

Date: 2026-11-17
Status: Proposed (m4-cel-expressions)

## Context

The `languages` spec fixes three language tiers and one contract each. Expressions do routing and transforms over run `Data` and are evaluated by an `ExprLang`; the tier table requires `Deterministic + StepLimit`, with `TypeCheck` preferred (`openspec/specs/languages/spec.md:21`). ADR-0085 makes the `Lang` port carry a declared capability set, requires `Deterministic + StepLimit` for the `ExprLang` admission role, and names `adapter/cel` the default `ExprLang`. ADR-0080 fixes that no definition or expression can call a tool, a model or `suspend`, so v1 expressions are non-Turing-complete.

`Build` compiles expressions with the configured `ExprLang`, rejects any referencing host calls, and refuses an `ExprLang` lacking `Deterministic + StepLimit` (`openspec/specs/languages/spec.md:86`). The spec names the adapter at `:88` but does not fix its cost source, its budget-enforcement mechanism or the exact capability bits it declares. Those three points decide whether `Build` can admit the adapter and whether an accepted expression can outrun its budget, so they are recorded here.

## Decision

`adapter/cel`, over `github.com/cel-expr/cel-go v0.33.2`, is the default `ExprLang`.

It declares exactly `Deterministic|StepLimit|TypeCheck`. `Deterministic` holds because evaluation is a pure function of the compiled program and the `Data`. `StepLimit` holds because the language is non-Turing-complete and evaluation is bounded by its own cost limit; the bit is mandatory for admission, not a preference. `TypeCheck` holds because the expression is checked against `ExprEnv` and the step's `Data` schema at `Compile`.

`Compile` rejects any reference to a name, function or host call outside the declared `ExprEnv`, naming the offending identifier. Because the environment carries no host binding, a host call and an unknown name fall out as the same compile-time error class; no expression reaches a tool, a model or `suspend`.

`Cost()` derives a `CostEstimate` from the compiled program's AST, never from an evaluation: `Steps` from the AST node count and `Bytes` from the compiled constant footprint. `Build` rejects an expression whose `Cost()` exceeds the flow's `ExprBudget`. At run time `Program.Eval` enforces `ExprBudget.Steps` through the expression language's own cost limit and `ExprBudget.Duration` through the evaluation deadline; exceeding either fails the step `Permanent`. `ExprBudget.Bytes` is compared against the compiled footprint at `Build`, because the adapter does not declare `MemoryAccounting`.

## Consequences

- `Build` admits the default `ExprLang` without an adapter-specific exemption: the declared set is exactly the set the spec requires.
- The pin recorded at implementation admission is the module `cel.dev/cel-go v0.33.2`, sourced from the repository `github.com/cel-expr/cel-go`. The module path is `cel.dev/cel-go`; a `require` of the repository path is rejected because the published go.mod declares the former.
- An expression accepted at `Build` fits the cost limit the language charges at run time, because the estimate and the runtime accounting use the same AST-derived unit.
- The estimate and the runtime unit must stay the same unit across upstream versions; the module pin is recorded and re-verified at implementation admission, and an upstream cost-accounting change moves the estimate.
- The adapter claims no more than it enforces: `MemoryAccounting`, `Hermetic`, `Snapshot` and `Continuations` stay undeclared, so a byte budget is a build-time bound and the script tier remains later work.
- No port shape, field or signature changes; the adapter implements the declarations already in the spec.

## References

- `openspec/specs/languages/spec.md:21` — the expressions tier and its capability requirement.
- `openspec/specs/languages/spec.md:86` — `Build` compiles expressions, rejects host-call references and refuses an `ExprLang` without `Deterministic + StepLimit`.
- `openspec/specs/languages/spec.md:88` — `adapter/cel` named the default `ExprLang`.
- `openspec/specs/languages/spec.md:112-123` — the `languages.expression-cannot-escape` and `languages.expression-budget` scenarios this decision implements.
- `openspec/specs/engines/spec.md:79` — the `engines.expression-cannot-reach-a-host-call` scenario, implemented at the same compile-time rejection site.
- ADR-0080, ADR-0085.
