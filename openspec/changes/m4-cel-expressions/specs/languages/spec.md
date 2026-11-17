# languages delta

## ADDED Requirements

### Requirement: CEL expression language

`adapter/cel` MUST implement the `ExprLang` port over `github.com/cel-expr/cel-go v0.33.2` and declare exactly `Deterministic|StepLimit|TypeCheck`. `Compile` MUST reject any reference outside the declared `ExprEnv`. `Cost()` MUST derive a `CostEstimate` from the compiled program's AST. `Build` MUST reject an expression whose `Cost()` exceeds the flow's `ExprBudget`. `Program.Eval` MUST enforce `ExprBudget` through the expression language's own cost limit and deadline.

#### Scenario: expression cannot escape
ID: `languages.expression-cannot-escape`
- WHEN an expression references a function not in the `ExprEnv`, or attempts to call a tool, a model or `suspend`
- THEN compilation fails at `Build`, naming the offending identifier

#### Scenario: expression budget
ID: `languages.expression-budget`
- WHEN an expression's `Cost()` — `Steps` from the compiled AST node count, `Bytes` from its constant footprint — exceeds the flow's `ExprBudget`
- THEN `Build` rejects it, and a `Bytes` budget is compared at `Build` because the adapter declares no `MemoryAccounting`
- WHEN runtime evaluation exceeds `ExprBudget.Steps` or `ExprBudget.Duration`
- THEN the step fails `Permanent`, not as a retryable error
