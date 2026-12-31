# Design

## Context

Eight independent adapter modules carry defects ranging from silently lost Langfuse `207` score events and unvalidated Jev schema bounds to Eino/ADK checkpoint corruption and unaudited graph exports. Grouping these non-overlapping modules into one Wave 4 change shares ADR-0258 for the two contract clarifications (`FromWorkflow`/`FromRunnable` audit enforcement and `ExprLang` adapter-side budget bounds).

**ADR reservation:** `ADR-0258`.

## Decisions

- **Audited graph export (`einoflow`, `adkflow`):** Track builder-owned component identity (pointer/token registry scoped to the graph instance rather than global name matching in ADK), inspect tool nodes as well as model nodes in Eino, and enforce `Check` inside `FromWorkflow`/`FromRunnable` (failing explicitly when introspection cannot prove governance per ADR-0258).
- **ADK & Eino runtime parity:** Serialize the assistant turn once in ADK checkpoints (bump checkpoint envelope version if required), clear `suspendErr` and `suspendPayload` atomically on `takeSuspend`, decode ADK tool args and bridge `FunctionCall.Args` with `UseNumber()`, propagate `withCheckpoint` marshal errors in both runtimes, map multimodal blocks with explicit fidelity errors in Eino `toSchemaMessages`, and use one canonical tool-result representation across live and replay paths. In `NewForeignModel`, gate tool-call emission on terminal reason, yield identity-only previews as deltas arrive, and wrap each `Stream` call in a child context canceled on consumer exit.
- **Expression budgets (`cel`, `lispico`):** Bound input/output conversion sizes before invoking the evaluator and check `ctx.Done()` during container materialization. Document in ADR-0258 that CEL byte accounting remains build-time cost estimation while duration/cancellation covers materialization.
- **Jev, Langfuse, OTel, OpenFeature:** Validate all emitted schema keywords (or reject unsupported keywords at construction) and require EOF after one bounded JSON doc in `decodeAnswer`. Track expected event IDs per record on Langfuse `207` responses (only marking accepted when every event ID succeeded), verify downloaded skill content SHA-256 against the pin (using one label resolution policy across `List` and `Load`), and disable redirects by default. Make OTel `claimName` atomic under mutex/CAS and roll back on invalid instrument names. Return default + zero `EvaluatedAt` in OpenFeature for `ERROR` or empty reason even when SDK error is nil.

## Verification

Run `-race` short tests inside each of the 8 modules (`adapter/eino`, `adapter/adkgo`, `adapter/cel`, `adapter/lispico`, `adapter/jev`, `adapter/openfeature`, `adapter/otel`, `adapter/langfuse`) with `timeout 2m` and `-p 2`, plus `just lint` and `just spec`.
