# Proposal

## Why

The flow spec lists composition recipes but restricts the recipe surface to three single-call recipes. Its `MapReduce` table entry also disagrees with the shipped constructor and omits `Fork`. Five composition recipes remain to be implemented. The context spec names `PromptSet.Compaction`, but the field does not exist.

## What Changes

- Add `Route`, `Pipeline`, `RAG`, `Judge` and bounded `Refine` with the agreed signatures.
- Reconcile the flow recipe surface and constructor table with the shipped `MapReduce` and `Fork`.
- Bind the shipped `Quarantine` origin behavior to an acceptance scenario.
- Add the compaction prompt to `chains.PromptSet` and an optional profile-specific summarize policy source.
- Preserve the existing compaction guard, audit and persistence rules.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `flow`: composition recipes, corrected recipe table and quarantine origin coverage.
- `context`: compaction prompt and summarize policy configuration.

## Impact

The change affects `std/flow`, `std/context`, `core/chains` and the default prompt set in `std`. Existing `Fork` and `MapReduce` signatures remain unchanged. ADR-0191 amends ADR-0070. The `flow` and `context` deltas describe the contract changes.
