Risk depth: existing-service-strict.

## 1. Contracts

- [x] 1.1 Confirm the three owned scenario ids in `openspec/scenarios.json` and regenerate `docs/design/types.md`. All three already exist — `languages.expression-cannot-escape` (`origin: "R5w"`), `languages.expression-budget` (`origin: "R5w"`) and `engines.expression-cannot-reach-a-host-call` (`origin: "R5v"`) — each carrying `deferred_to: "M4"`. Keep their `origin`, drop `deferred_to` from a row once its exact-id subtest passes, and add no new id. Sync the `languages` delta. Verify `openspec validate m4-cel-expressions --strict` and `task spec:types`.
  Acceptance: no new id is registered; each owned row loses `deferred_to` only when its exact-id subtest is green in the same commit; strict validation passes and the types index regenerates without unrelated churn.
- [x] 1.2 Freeze the adapter shape: the declared capability set, the compile-time rejection site for host calls and unknown names, the AST-derived `Cost()` and the `ExprBudget` mapping to the language's cost limit, cost deadline and build-time byte comparison. Review against the port declarations at `openspec/specs/languages/spec.md:24-78`, ADR-0080 and ADR-0085.
  Acceptance: `adapter/cel` implements the shipped `Lang`, `ExprLang` and `Program` shapes with no field or signature change; the declared set is exactly `Deterministic|StepLimit|TypeCheck`; no port method is added.

## 2. Behavior

- [x] 2.1 Implement `Compile` against the declared `ExprEnv` and reject every reference outside it, naming the offending identifier. Cover both the unknown-name case and the host-call case, which share the compile-time error class.
  Acceptance: `languages.expression-cannot-escape` passes — WHEN an expression references a function not in the `ExprEnv` THEN compilation fails at `Build`. `engines.expression-cannot-reach-a-host-call` passes — WHEN a definition expression attempts to call a tool THEN `Build` rejects the definition; the same rejection holds for a model, a flow and `suspend`.
- [x] 2.2 Implement `Cost()` from the compiled program's AST and enforce `ExprBudget` at both ends. `Build` rejects an expression whose `Cost()` exceeds the flow's `ExprBudget`; runtime evaluation enforces `Steps` as the cost limit and `Duration` as the deadline, and compares `Bytes` against the compiled footprint at `Build`.
  Acceptance: `languages.expression-budget` passes — WHEN an expression's `Cost()` exceeds the flow's `ExprBudget` THEN `Build` rejects it; WHEN runtime evaluation exceeds the budget THEN the step fails `Permanent`, not as a retryable error.

## 3. Integration

- [x] 3.1 Run the three assigned scenarios through `Build` with the definition model from `m4-flowdef-core`, plus a compile of a definition whose expression references a host call and a race check on concurrent `Eval` of one compiled program.
  Acceptance: all three owned scenarios pass as exact-id public subtests; a host-call reference in a definition fails at `Build` and never reaches evaluation; `go test -race` is green on `adapter/cel` with bounded workers; concurrent evaluations of one `Program` are safe.
- [x] 3.2 Verify `task lint`, `task spec`, `task test` and `task api:check`, and add an `[Unreleased]` changelog entry.
  Acceptance: all four targets pass on the module; the changelog entry describes the default expression language, its admitted capability set and the budget enforcement.
  Status: `task lint` reports zero issues on all four steps, `task spec` regenerates the types index unchanged and gates at `M0.5` (`registered=836 subtests=3328 covered=831 missing=5 missing_in_scope=0 unregistered=0 failed_legs=0`), `task test` passes across the workspace, and `task api:check` reports the root module and `adapter/otel` compatible with their tags while every untagged module is skipped. The Docker leg passes because the trusted base image now ships `iptables` and `capsh` installed from a host APK cache in a network-less container, so setup installs nothing at run time and `sandbox.restored-startup-policy-first` is green. The three exact-id subtests `languages.expression-cannot-escape`, `engines.expression-cannot-reach-a-host-call` and `languages.expression-budget` pass as named subtests, and `go test -race` on `adapter/cel` is clean.