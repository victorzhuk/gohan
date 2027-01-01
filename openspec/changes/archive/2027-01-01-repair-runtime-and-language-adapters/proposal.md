# Proposal

## Why

The foreign runtime, language, decider, flags, telemetry, and Langfuse adapters contain 2 high and 15 medium/low defects at baseline `4356bc5`. Jev ignores numeric bounds, lengths, and patterns in schema validation and accepts trailing JSON bytes; Langfuse `207` acknowledges incomplete multi-event eval records, hashes version labels instead of skill content bytes, and follows redirects with replayable ingestion bodies; `einoflow`/`adkflow` tool builders omit governed call identity and skip `Check` on export (`backlog`); ADK duplicates the pending assistant turn in checkpoints, rounds exact integers through `float64`, and retains stale `suspendPayload` (`backlog`); Eino `NewForeignModel` emits staged calls on truncation/refusal and omits consumer-exit context cancellation; both foreign runtimes swallow checkpoint marshal errors (`backlog`); Eino drops multimodal blocks and diverges live vs replay tool results (`backlog`); OTel `claimName` races `MaxInstruments`; Lispico/CEL exclude adapter conversion/materialization work from `ExprBudget`; and OpenFeature returns provider values on `ERROR`/empty reason when SDK error is nil.

Findings owned here: `adp5-9`, `adp5-10`, `adp5-35`, `adp5-36`, `adp5-37`, `adp5-38`, `adp5-39`, `adp5-40`, `adp5-41`, `adp5-42`, `adp5-43`, `adp5-44`, `adp5-45`, `adp5-46`, `adp5-51`, `adp5-52`, `adp5-53` (see [review-2026-12-28-grill5-findings.md](../../../docs/design/review-2026-12-28-grill5-findings.md)).

Promotes 5 rows from `docs/backlog.md`: enforce governance audit on graph export, map multimodal messages in Eino history, align Eino live and replay tool results, report checkpoint marshal errors, and use the current ADK suspension payload.

## What Changes

- `adapter/eino/` and `adapter/adkgo/`:
  - Bind full `ToolUse` identity and validate target tool name in `einoflow/graph.go` and `adkflow/graph.go`.
  - Enforce governed node audit on `FromWorkflow`/`FromRunnable` using builder-owned component identity (ADR-0258, `backlog`).
  - Stop ADK checkpoint from duplicating the pending assistant turn and clear all per-pause fields together (`backlog`).
  - Preserve exact numeric lexemes (`UseNumber`) across ADK tool and message bridges.
  - Propagate checkpoint marshal errors and reject empty required backend bytes in both `withCheckpoint` paths (`backlog`).
  - Map multimodal blocks and unify live vs replay tool result shape in Eino (`backlog`).
  - Gate Eino `NewForeignModel` call emission on permitted terminal reasons, emit identity-only previews, and cancel a child context on consumer early exit.
- `adapter/cel/` and `adapter/lispico/`: bound input/output conversion work and check evaluation `ctx` during container materialization under `ExprBudget` (documenting CEL build-time vs runtime byte accounting per ADR-0258).
- `adapter/jev/`: enforce full JSON Schema constraints (`minimum`/`maximum`/`minLength`/`maxLength`/`pattern`) or reject unsupported keywords at construction, and require exactly one bounded JSON document in `decodeAnswer`.
- `adapter/openfeature/`: return caller default and zero evaluation time for `ERROR` or empty reason regardless of SDK error.
- `adapter/otel/`: make `MaxInstruments` check and insertion atomic in `claimName` and release failed reservations.
- `adapter/langfuse/`: track all expected score event IDs per record on HTTP `207` before acknowledging, hash and verify actual skill content bytes with one version policy across `List`/`Load`, and refuse redirects by default on the ingestion/API client.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `runtime`: audited graph export contract (`FromWorkflow`/`FromRunnable`) and introspection-unavailable behavior.
- `languages`: explicit adapter-owned conversion/materialization budget bounds and CEL runtime byte-accounting scope.

## Impact

- Reserves **ADR-0258**.
- Disjoint adapter module ownership; runs in parallel with other Wave 4 changes.
- Consumes 5 rows from `docs/backlog.md` upon archive.
