# Proposal

## Why

The `languages` capability declares three tiers (definitions compiled by `std/flow.Compile`, expressions evaluated by an `ExprLang`, and scripts deferred past v1), and only the specification exists. No package implements the definition model: `core/flowdef`, `std/flowdef` and `std/flow.Compile` are absent, `std` ships no front-end, and the Build paragraph names `stack.RegisterFlow(name, flow)`, a surface no shipped package declares. The shipped registration surface is `WithNativeAgent(NativeSpec)`, with `WithForeignAgent(ForeignSpec)` for externally driven flows and every flow and tool resolved by name at `Build`.

Six registered scenario ids carry `deferred_to: M4` and nothing asserts them: `languages.unknown-call-rejected`, `languages.schema-mismatch-rejected`, `languages.language-admission`, `languages.unbounded-loop-rejected`, `languages.approval-on-a-definition-step` and `engines.definition-pinned-across-deploy`. The expression language and the Lisp front-end have nothing to parse into until the model, the canonical front-end and `Compile` exist.

## What Changes

- `core/flowdef` gains the definition model and the `Lang`, `ExprLang`, `Program` and `DefinitionParser` ports the `languages` Contract declares.
- `std/flowdef` gains the canonical JSON and YAML front-end on the standard library only, reading YAML through the restricted parser the skills package shares in `std/internal/yamlmini`.
- `std/flow.Compile` maps a definition onto the `std/flow` recipes and the agent flow and returns `gohan.Flow[flowdef.Data, flowdef.Data]`.
- `Build` validates every `call` against the shipped definition registry, compiles expressions with the configured `ExprLang`, rejects an expression that reaches a host call, refuses an `ExprLang` without `Deterministic + StepLimit` and refuses the script role in v1, both with `ErrLangNotAdmitted`.
- The `languages` delta replaces the spec's `stack.RegisterFlow(name, flow)` reference with the shipped registration surface.
- The `messages` error catalog records `ErrLangNotAdmitted` in the `gohan.configuration` row.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `languages`: the definition model, the canonical JSON and YAML front-end, compilation onto the recipes, and Build admission.
- `messages`: the catalog entry for the language-admission sentinel.

## Impact

New packages `core/flowdef`, `std/flowdef` and `std/internal/yamlmini`, one compilation function in `std/flow`, and one added sentinel in `core/types`. `std` stays on the standard library; the change adds no third-party dependency. No frozen port method changes and no new scenario id: the six asserted ids are already registered with `deferred_to: M4`, and the remaining `languages` ids belong to the expression change (`languages.expression-cannot-escape`, `languages.expression-budget`) and to the Lisp front-end change (`languages.same-definition-two-front-ends`, which needs two front-ends). The `languages` and `messages` deltas sync together, because the sentinel the catalog names is declared by the `languages` delta.
