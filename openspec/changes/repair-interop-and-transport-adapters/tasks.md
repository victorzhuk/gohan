# Tasks

## 1. Decision record

- [ ] 1.1 Write `docs/adr/0259-interop-and-transport-wire-contracts.md` specifying AG-UI WebSocket target authorization, frame-aware SSE reconnect cursors, explicit `EditArgs` resume encoding, HTTP run-ID-fenced `CancelRun`, OpenAPI security scheme integration, and MCP task capability scope. Verify numbering follows `0258`.

## 2. MCP client and server (`adapter/mcp/`)

- [ ] 2.1 Wire `WithCredentials` into connection/per-call auth and populate required `_meta` run attribution (`client.go:71,121,178`). Enforce manifest-drift revocation on issued handles at call and resume admission (`catalog.go:45,132`, `client.go:178`, `mrtr.go:131`).
- [ ] 2.2 Fix `PollResult` nil-map panic (`tasksclient.go:42,93,147`), poll `tasks/get` by task ID instead of reissuing `tools/call` (`tasksclient.go:126`, `mrtr.go:131`), and release wake/pending maps on settle/`Set.Close`.
- [ ] 2.3 Use wired `handler.launcher` in `taskResult` (`server.go:123,353,413`), persist detached task output before completion (`server.go:370`, `tasksserver.go:151,178`), wire task cancellation and ordered wire updates (`server.go:123,377`, `tasksserver.go:166`), validate resume data against checkpoint reason/schema (`server.go:286,432`), reject empty principals, sanitize auth failures without reading POST body, and map `MaxBytesError` to `413` (`server.go:185,206,231`). Verify with `timeout 2m go -C adapter/mcp test -timeout 2m -race -p 2 ./...`.

## 3. AG-UI transport (`adapter/agui/`)

- [ ] 3.1 Validate and persist `guards.Rewrite` output in `guardClientState` (`state.go:15`, `server.go:173`). Enforce target-scoped WebSocket authorization and nil `s.principal` guard (`ws.go:29,126`, `server.go:371`; `agui.websocket-target-authorized`).
- [ ] 3.2 Implement frame-aware SSE reconnect cursors (`map.go:176`, `sse.go:44,151`; `agui.sse-mid-event-reconnect`), add rolling write deadlines + abort on write/flush error (`sse.go:104`), require EOF after one JSON doc in `DecodeRunAgentInput` (`wire.go:240`, `sse.go:29`, `ws.go:35`), support explicit validated `EditArgs` resume actions (`input.go:12`, `server.go:233`; `agui.edit-args-resume`), and await pre-admission resume errors (`server.go:242`). Verify with `timeout 2m go -C adapter/agui test -timeout 2m -race -p 2 ./...`.

## 4. HTTP API and OpenAPI (`adapter/httpapi/`, `api/gohan.yaml`)

- [ ] 4.1 Add rolling write deadlines + flush error termination (`runs.go:276`), wait for pre-admission resume errors in wait/stream modes (`runs.go:487,503`), and fence `CancelRun` to exact URL `runID` (`runs.go:584`; `interop.cancel-run-fenced`).
- [ ] 4.2 Bump `adapter/httpapi/go.mod` root pin, add `grants` to `EraseReport` and map `rep.Grants` (`subjects.go:11`, `api/gohan.yaml:1212`), declare `413` on `sendRun`, `503 application/problem+json` on `/readyz`, and OpenAPI security scheme (`problem.go:29,81`, `api/gohan.yaml:46,1003,1015`), regenerate `adapter/httpapi/gen`, and verify with `timeout 10m go -C adapter/httpapi test -timeout 10m -race -p 2 ./...` and `just api-check`.

## 5. Integration check

- [ ] 5.1 Register new scenario IDs in `openspec/scenarios.json`, remove the 2 consumed rows from `docs/backlog.md` upon archive, and run `just lint`, `just spec`, `just api-check`, and `-race` tests across all three adapters.

Apply the [shared acceptance checks](../IMPLEMENTATION_ORDER.md#grill-5-acceptance) before closing any task.
