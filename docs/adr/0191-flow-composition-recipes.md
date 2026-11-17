# ADR-0191: Flow composition recipes

Date: 2026-11-17
Status: Proposed (m4-flow-recipes)

## Context

The flow spec lists composition recipes in its implementation table but limits the recipe surface to `Extract`, `Classify` and `Quarantine` in its requirement. The table describes a `MapReduce` constructor that differs from the shipped constructor and omits the shipped `Fork`. The context spec names `PromptSet.Compaction`, but the field is absent. ADR-0070 includes composition recipes but describes every recipe as returning a flow, while `Judge` returns a decider under the frozen contract.

## Decision

The governed single-call recipes are `Extract`, `Classify` and `Quarantine`. The composition recipes are `Route`, `Pipeline`, `MapReduce`, `Fork`, `RAG`, `Judge` and `Refine`. `Judge` returns a typed decider. `Refine` requires an explicit positive iteration cap.

Correct the `MapReduce` table entry to `MapReduce[In, Mid, Out](child, reduce, opts...)` and add `Fork[In, Out](child, opts...)`. The shipped signatures do not change. Specify the retriever as `types.Tool` and govern it as a `ReadOnly` tool.

Add `Compaction` to `chains.PromptSet` and supply `PromptSummaries` as the prompt-backed summary source. Add an optional profile-specific summarize policy source. A nil policy source preserves caller-driven behavior. A nil summary source still causes `Compact` to return an error. Existing compaction guard and audit rules remain in force.

## Consequences

- The flow surface includes composition without changing shipped fan-out signatures.
- ADR-0070's recipe return-type statement is amended for `Judge`.
- Prompt accounting includes the compaction instruction. Policy selection does not replace compaction safety rules.

## References

- `openspec/specs/flow/spec.md:96-103` and `:128-135`: implementation table and recipe surface amended by this decision.
- `openspec/specs/context/spec.md:48-59`: compaction instruction, safety and audit rules.
- `openspec/specs/subflows/spec.md:62`: mandatory refinement iteration cap.
- `std/flow/mapreduce.go:14` and `std/flow/fork.go:57`: shipped fan-out signatures.
- `docs/adr/0070-std-flow-ships-recipes-whose-shape-is-defined-by-types-and.md:7` and `docs/adr/0090-context-management.md:7`.
