# Proposal

## Why

The interop and client-transport adapters (`adapter/mcp`, `adapter/agui`, `adapter/httpapi`, and `api/gohan.yaml`) contain 5 high and 16 medium/low security, lifecycle, and protocol defects at baseline `4356bc5`. MCP ignores `WithCredentials` and omits `_meta` run attribution, leaves drifted tool handles callable, panics in `PollResult` (`l.results == nil`) and reissues `tools/call` instead of polling `tasks/get`, reads unwired `h.cfg.launcher` (returning task handles with no task row), loses completed detached task outputs, omits task cancellation/wire updates, validates resume data against the original tool schema, admits empty principals, leaks resolver errors, and mis-maps `MaxBytesError`. AG-UI discards `guards.Rewrite` output on client state, authorizes WebSocket upgrades before `ThreadID`/run is known, loses frames on mid-event SSE reconnect, lacks SSE write deadlines, accepts trailing JSON bytes, cannot express `EditArgs`, and swallows pre-admission resume errors. HTTP API lacks SSE write deadlines, swallows pre-admission resume errors in wait/stream modes, races successor runs in `CancelRun`, omits `grants` from `EraseReport` (`backlog`), omits `413` and `503 application/problem+json` response declarations, and declares no OpenAPI security scheme (`backlog`).

Findings owned here: `adp5-4`, `adp5-5`, `adp5-6`, `adp5-7`, `adp5-8`, `adp5-11`, `adp5-12`, `adp5-13`, `adp5-14`, `adp5-15`, `adp5-16`, `adp5-17`, `adp5-18`, `adp5-19`, `adp5-20`, `adp5-21`, `adp5-22`, `adp5-23`, `adp5-24`, `adp5-50`, `spec5-17` (`httpapi` pin side) (see [review-2026-12-28-grill5-findings.md](../../../docs/design/review-2026-12-28-grill5-findings.md)).

Promotes 2 rows from `docs/backlog.md`: model authentication in OpenAPI, and report grants in HTTP erasure.

## What Changes

- `adapter/mcp/`:
  - Wire `WithCredentials` into connection and per-call auth and populate required `_meta` run attribution.
  - Enforce manifest-drift revocation at call and resume admission on issued handles.
  - Remove nil-map panic in `PollResult`, poll real `tasks/get` by task ID instead of reissuing `tools/call`, and release wake/pending maps on settle or `Set.Close`.
  - Use wired `handler.launcher` in `taskResult` and propagate launch failures; persist completed detached task output before completion; wire task cancellation and ordered wire updates (or narrow negotiated capabilities per ADR-0259).
  - Resolve checkpoint reason and schema before validating/mapping resume payloads.
  - Reject empty principals, return sanitized auth denials without reading POST bodies, and map `MaxBytesError` to HTTP `413`.
- `adapter/agui/`:
  - Validate and persist `guards.Rewrite` output in `guardClientState` (reject if rewritten output is invalid JSON).
  - Bind WebSocket connections to host-authorized target scope or authorize every frame before dispatch (ADR-0259), and add SSE's nil `s.principal` guard to `ServeWebSocket`.
  - Preserve frame ordering across mid-event SSE reconnects via frame-aware replay cursor (ADR-0259).
  - Add rolling write deadlines and abort delivery on first write/flush error in SSE.
  - Require EOF after one JSON document in `DecodeRunAgentInput` and surface SSE size errors cleanly.
  - Support explicit validated resume actions including `EditArgs` (ADR-0259), and wait for pre-admission resume errors.
- `adapter/httpapi/` and `api/gohan.yaml`:
  - Add rolling write deadlines and abort delivery on first write/flush error on SSE.
  - Wait for pre-admission resume errors across wait/stream modes.
  - Fence `CancelRun` to the exact URL `runID` at the mutation boundary (ADR-0259).
  - Bump `adapter/httpapi` root pin, add `grants` to `EraseReport` and map `rep.Grants` (`backlog`), declare `413` on `sendRun` and `503 application/problem+json` on `/readyz`, model the OpenAPI security scheme (`backlog`), regenerate `adapter/httpapi/gen`, and verify `just api-check`.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `agui`: target-scoped WebSocket authorization boundary, frame-aware SSE reconnect cursor, and explicit wire encoding for `EditArgs` resume actions.
- `interop`: run-ID-fenced HTTP `CancelRun` semantics and MCP task cancellation/result lifecycle parity.

## Impact

- Reserves **ADR-0259**.
- Disjoint adapter module ownership (`adapter/mcp/`, `adapter/agui/`, `adapter/httpapi/`, `api/gohan.yaml`); runs in parallel with other Wave 4 changes.
- **API / OpenAPI:** adds `grants` to `EraseReport`, adds `413` and `503 application/problem+json` responses, adds OpenAPI security scheme, and regenerates `adapter/httpapi/gen` via `ogen`.
- Consumes 2 rows from `docs/backlog.md` upon archive.
