# ADR-0200: Lispico definition front-end and restricted expression admission

Date: 2026-11-17
Status: Proposed (m4-lispico-frontend)

## Context

The languages Contract splits embedded languages into three tiers, one contract each: definitions (a parser producing `flowdef.Definition`), expressions (an `ExprLang` declaring `Deterministic + StepLimit`, with `TypeCheck` preferred) and scripts (later, `Hermetic` plus a deterministic-replay, snapshot or continuation route). ADR-0085 owns the `Lang` port with its declared capability set and the two admission roles: `ExprLang` requires `Deterministic + StepLimit`, and front-ends for definitions need only a parser. ADR-0080 fixes the v1 tier: definitions compile at startup into `std/flow` compositions, and expressions do routing and transforms under step and time caps with no host calls, so no definition or expression can call a tool, a model or `suspend`.

The adapter list at `openspec/specs/languages/spec.md:88` names `adapter/lispico` as a definition front-end and as an `ExprLang` where its declaration allows a restricted evaluation mode. Whether such a mode exists was open question Q22: go-lispico needed to offer a step limit and no host bindings, or the adapter could not be admitted.

Verified on 2026-11-17 against `github.com/victorzhuk/go-lispico v0.18.0`: the module publishes a fail-closed dialect built with `core.NewDialect(core.DialectSpec{Base: core.BaseEmpty, Vocab: map[string]string{}})` (nil `Adapters`), attached to an engine with `runtime.WithDialect`, and evaluation resource limits (`core.WithEvalResourceLimits(ctx context.Context, maxReductions, maxAllocBytes int) context.Context`). `core.BaseEmpty` starts from an empty special-form table, but the non-nil empty `Vocab` is what admits no builtin, because a nil vocabulary leaves every registered builtin callable. The engine's default dialect is Common Lisp, so the restricted dialect is passed explicitly. A name outside the dialect fails closed instead of reaching a host, and the limits bound every evaluation.

## Decision

`adapter/lispico` ships as the second definition front-end and as a restricted `ExprLang`.

- The front-end implements `flowdef.DefinitionParser` and parses Lisp s-expressions into the same canonical `flowdef.Definition` the JSON/YAML front-end produces, so one flow has two spellings, one canonical encoding and one manifest hash (ADR-0081).
- The `ExprLang` evaluates over the fail-closed dialect with no host bindings and maps `ExprBudget.Steps` and `ExprBudget.Bytes` (both `int`) to the dialect's reduction and allocation limits; `core.WithEvalResourceLimits` takes both as `int`, so they pass through without conversion.
- The adapter declares `Deterministic|StepLimit`. It does not declare `TypeCheck` or `MemoryAccounting` in v1.
- `adapter/cel` remains the default `ExprLang`. The scripts tier is untouched: no `ScriptLang`, and Q21 stays open.

Q22 closes positively: the restricted evaluation mode exists at the pinned version, so `ExprLang` admission is available for `adapter/lispico`.

## Consequences

- One new requirement lands in the `languages` capability through the `m4-lispico-frontend` delta: the front-end, the `Deterministic|StepLimit` declaration and the empty-base evaluation mode.
- ADR-0085 carries an `Amended by ADR-0200` pointer: the `ExprLang` route it left conditional for `adapter/lispico` is now admitted.
- `languages.same-definition-two-front-ends` becomes reachable and is owned by `m4-lispico-frontend`, because it needs both front-ends.
- The admission depends on the empty-base constructor and the evaluation resource limits staying exported. A go-lispico release that removes either breaks admission and needs a new decision.
- The scripts tier and the `Hermetic`, `Snapshot` and `Continuations` capabilities stay out of v1, as ADR-0080 requires.

## References

- `openspec/specs/languages/spec.md:14-22` — the three tiers and their requirements.
- `openspec/specs/languages/spec.md:24-82` — the `Lang`, `ExprLang`, `Program`, `DefinitionParser`, `ExprEnv`, `ExprBudget` and `CostEstimate` shapes.
- `openspec/specs/languages/spec.md:86` — the `Build` order and the refusal of an `ExprLang` lacking `Deterministic + StepLimit`.
- `openspec/specs/languages/spec.md:88` — the adapter list and the conditional `adapter/lispico` `ExprLang` route.
- `openspec/specs/languages/spec.md:97-100` — the two-front-ends scenario the admission makes reachable.
- `docs/adr/0085-lang-port-with-a-declared-capability-set-deterministic.md` — the `Lang` port, the capability set and the two admission roles this record amends.
- `docs/adr/0080-embedded-languages-v1-flow-definitions-plus-bounded.md` — the v1 tier: definitions plus bounded expressions, no host calls.
- `docs/adr/0081-definitions-are-deployment-pinned-validated-at-build-hashed.md` — the manifest hash the front-end equivalence compares.
- `openspec/changes/archive/2026-11-20-m4/design.md` — milestone decision 11, the frozen lispico contract.
- `docs/overview.md:137,140` — Q21 (scripts tier, later) and Q22 (restricted evaluation mode, resolved here).
