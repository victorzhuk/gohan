# ADR-0235: Model steps apply to every call

Status: accepted · Origin: audit fixes (2026-12-03)

## Decision

`chains.ValidateModelChain` rejects a model chain whose step declares a
non-nil `Applies` with the error
`chains: model step %q declares Applies: model steps apply to every call`.
`Applies` filters tools by spec and stays a tool chain concern; a model step
governs every model call, and execution never consulted a model step's
predicate. `Build` rejects the flow through `ValidateModelChain`, so a flow
that carried the dead predicate fails `Build` and `Explain` only sees
admitted chains instead of rendering an `Applies` list execution would
ignore.

## Consequences

A model chain that carried `Applies` before fails `Build` with the new
error; the fix is to move the predicate to the tool chain step that needs
it or delete it. Tool chain steps keep admitting `Applies`, including the
`std` journaling and shielding steps. `openspec/specs/chains/spec.md`
carries the requirement and its scenario.
