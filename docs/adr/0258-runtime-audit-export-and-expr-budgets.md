# ADR-0258: Runtime audit export and expression budgets

Status: accepted

## Context

Eight independent adapter modules carry defects from lost Langfuse `207` score events and unvalidated Jev schema bounds to Eino/ADK checkpoint corruption and unaudited graph exports. Two contract clarifications group under this ADR: `FromWorkflow`/`FromRunnable` audit enforcement and `ExprLang` adapter-side budget bounds.

## Decision

1. **Audited graph export.** Track builder-owned component identity (a pointer/token registry scoped to the graph instance, not global name matching in ADK). Inspect tool nodes as well as model nodes in Eino. Enforce `Check` inside `FromWorkflow`/`FromRunnable`, failing explicitly when introspection cannot prove governance. Bind full `ToolUse` call identity, validate target tool name, and stamp result ID in the Eino runtime tool bridge.
2. **ADK and Eino runtime parity.** Serialize the assistant turn once in ADK checkpoints (bump the envelope version if required). Clear `suspendErr` and `suspendPayload` atomically on `takeSuspend`. Decode ADK tool args and bridge `FunctionCall.Args` with `UseNumber()`. Propagate `withCheckpoint` marshal errors in both runtimes; reject empty required backend checkpoint bytes while preserving valid backend-less start state. Preserve the live `agent.Context` on both resume paths (route replay through `withToolUse`/`governedCtx`). Map multimodal blocks with explicit fidelity errors in Eino; use one canonical tool-result representation across live and replay. Gate `NewForeignModel` tool-call emission on terminal reason, yield identity-only previews, cancel a child context on consumer early exit, reject negative token counts, and bound streamed-text retention plus aggregate tool staging.
3. **Expression budgets.** Bound input/output conversion sizes before invoking the evaluator and check `ctx.Done()` during container materialization (`cel`, `lispico`). CEL byte accounting remains build-time cost estimation; duration/cancellation covers materialization.
4. **Jev, Langfuse, OTel, OpenFeature.** Validate all emitted schema keywords (or reject unsupported keywords at construction); match numeric enums against `json.Number`; require EOF after one bounded JSON doc in `decodeAnswer`. Track all expected event IDs per Langfuse record on `207`; verify downloaded skill content SHA-256 against the pin with one label-resolution policy across `List`/`Load`; disable redirects by default; redact server-controlled ingestion error bodies. Make OTel `claimName` atomic and roll back on invalid instrument names. Return default + zero `EvaluatedAt` in OpenFeature for `ERROR` or empty reason even when the SDK error is nil.

## Consequences

- Both graph adapters reject unverifiable nodes and accept a fully governed graph.
- Checkpoint replay preserves principal context and exact numeric lexemes; imported tools no longer refuse with `ErrAdkContextRequired` on resume.
