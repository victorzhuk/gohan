# Design

## Context

The three interop/transport adapters sit directly on network trust boundaries. Five high-severity defects allow missing auth/attribution (`mcp`), stale tool invocation past manifest drift (`mcp`), duplicate remote task execution (`mcp`), discarded guard rewrites (`agui`), and cross-thread WebSocket steering (`agui`). Four changes define wire or authorization contracts and are grouped under ADR-0259: AG-UI WebSocket target authorization, AG-UI frame-aware SSE reconnect cursor, AG-UI `EditArgs` resume action encoding, and HTTP run-ID-fenced cancellation.

**ADR reservation:** `ADR-0259`.

## Decisions

- **MCP client/server integrity:** Inject credential resolution per connection/call and always attach required `_meta` attribution. Consult live catalog drift state inside `importedTool.Call` and `mrtr` resume before sending wire requests. Replace `tools/call` re-invocation in `PollResult`/task resume with real `tasks/get` polling by task ID, remove the unused nil `l.results` map, and clean up `taskPendings`/`setWakes` on settle and `Set.Close`. Switch `taskResult` to `handler.launcher`, persist detached task outputs before setting completion, wire cancellation + ordered updates (or explicitly restrict advertised capabilities), validate resume data against the suspended checkpoint's reason/schema, reject empty principals, sanitize auth failures before reading body, and return `413` on `MaxBytesError`.
- **AG-UI trust & wire contract:** Validate rewritten guard JSON before persisting `clientState`. On WebSocket, enforce host-bound target thread/run authorization (or per-frame host auth callback) and guard nil `s.principal`. Encode multi-frame event cursors (e.g. `<seq>:<frame>` or atomic complete-event acknowledgment) so mid-event disconnects never skip `TEXT_MESSAGE_CONTENT`. Add rolling write deadlines and exit on write/flush error. Enforce EOF after one JSON object in `DecodeRunAgentInput`. Map explicit validated resume actions (`approve`, `reject`, `edit`, `deliver`) with authenticated approver identity, rejecting unknown actions instead of defaulting to `Reject`. Await pre-admission resume errors before returning or streaming.
- **HTTP API & OpenAPI:** Add rolling write deadlines and error termination in `runs.go:276`. Wait for pre-admission resume errors in wait/stream modes. Fence `CancelRun` to the expected `runID` (optional run-scoped cancel surface in core or atomic lease check). Bump `adapter/httpapi/go.mod` root pin to match `EraseReport.Grants`, add `grants` to `EraseReport`, declare `413` on `sendRun`, `503 application/problem+json` on `/readyz`, and the OpenAPI security scheme (reconciling generated security handler with `Authenticator`), then regenerate `adapter/httpapi/gen`.

## Verification

Run `timeout 2m go -C adapter/mcp test -timeout 2m -race -p 2 ./...`, `timeout 2m go -C adapter/agui test -timeout 2m -race -p 2 ./...`, `timeout 10m go -C adapter/httpapi test -timeout 10m -race -p 2 ./...`, `just lint`, `just spec`, and `just api-check` (verifying `apigencheck` matches freshly generated `adapter/httpapi/gen`).
