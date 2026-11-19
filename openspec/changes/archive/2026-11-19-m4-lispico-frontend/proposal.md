# Proposal

## Why

The languages spec names `adapter/lispico` as a definition front-end and a possible `ExprLang`, but no parser exists and the restricted evaluation mode is unproven. Open question Q22 asks whether go-lispico can expose a step-limited evaluation mode with no host bindings, which `ExprLang` admission requires. Without the second front-end, `languages.same-definition-two-front-ends` is unreachable: the scenario writes one flow twice and asserts one canonical definition and one manifest hash.

## What Changes

- Add `adapter/lispico`: a definition front-end that parses Lisp s-expressions into the same canonical `flowdef.Definition` the JSON/YAML front-end produces, through the `DefinitionParser` port.
- Admit the restricted `ExprLang`: a fail-closed empty-base dialect with no host bindings, whose `ExprBudget.Steps` and `ExprBudget.Bytes` map onto evaluation resource limits.
- Declare `Deterministic|StepLimit` for the adapter; `adapter/cel` stays the default `ExprLang` and its behavior is unchanged.
- Leave the scripts tier out: Q21 stays open and `ScriptLang` stays unadmitted.

The change owns one existing registry row, `languages.same-definition-two-front-ends`, and registers no new scenario id.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `languages`: the Lisp definition front-end and the restricted expression evaluation mode.

## Impact

A new adapter module, `adapter/lispico`, pinned to `github.com/victorzhuk/go-lispico v0.18.0`. No `core` or `std` behavior changes: the `Lang`, `ExprLang`, `Program` and `DefinitionParser` ports and the canonical `Definition` model stay in `core/flowdef` with `m4-flowdef-core`, and the canonical encoder is not duplicated. The `languages` delta adds one requirement; no existing requirement text and no shipped signature changes. ADR-0200 records the decision, amends ADR-0085 and closes Q22. No CEL behavior changes or moves into this change.
