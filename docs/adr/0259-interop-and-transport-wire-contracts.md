# ADR-0259: Interop and transport wire contracts

Status: accepted

## Context

The three interop/transport adapters sit on network trust boundaries. High-severity defects allow missing auth/attribution (MCP), stale tool invocation past manifest drift (MCP), duplicate remote task execution (MCP), discarded guard rewrites (AG-UI), and cross-thread WebSocket steering (AG-UI). This ADR records the wire and authorization contracts.

## Decision

1. **MCP client/server integrity.** Inject credential resolution per connection/call and attach required `_meta` run attribution. Consult live catalog drift state inside `importedTool.Call` and `mrtr` resume before sending wire requests; a transient first catalog fetch failure must not latch the catalog empty. Replace `tools/call` re-invocation in `PollResult`/task resume with `tasks/get` polling by task ID; fix the nil-map panic; clean up `taskPendings`/`setWakes` on settle and `Set.Close`. Use `handler.launcher` in `taskResult` and propagate launch errors; persist detached task output before completion; renew or fence detached task leases; bind `tasks/get` to the authenticated owner and launch tenant; wire cancellation and ordered updates; validate resume data against the suspended checkpoint's reason/schema.
2. **AG-UI trust and wire contract.** Validate rewritten guard JSON before persisting `clientState`. Enforce host-bound target thread/run authorization on WebSocket and guard nil `s.principal`. Bind SSE resume/attach to the host-authorized thread. Encode frame-aware multi-event cursors so mid-event disconnects never skip content or replay duplicate starts. Compose operation keys from thread/run IDs without delimiter aliasing; verify thread lineage on start and reconnect. Add rolling write deadlines and exit on the first write/flush error. Enforce EOF after one JSON object in `DecodeRunAgentInput`. Map explicit validated resume actions (`approve`, `reject`, `edit`, `deliver`) with authenticated approver identity, rejecting unknown actions.
3. **HTTP API and OpenAPI.** Add rolling write deadlines and error termination. Wait for pre-admission resume errors in wait/stream modes. Verify the matched session before `ContinueSession` acknowledges a continuation. Fence `CancelRun` to the exact URL `runID`. Bump the `adapter/httpapi` root pin to match `EraseReport.Grants`, add `grants` to `EraseReport`, declare `413` on `sendRun`, `503 application/problem+json` on `/readyz` and `/healthz`, and the OpenAPI security scheme; regenerate `adapter/httpapi/gen`.
4. **MCP task capability scope.** Advertise task cancellation and result lifecycle parity only where implemented; otherwise restrict the advertised capability set. The normative MCP contract and scenarios must match the chosen scope.

## Consequences

- No transport steers a run outside its host-authorized thread/run.
- Reconnect cursors are frame-aware; a mid-event disconnect resumes without duplicate or skipped content.
- `just api-check` verifies the regenerated OpenAPI surface against the security scheme.
