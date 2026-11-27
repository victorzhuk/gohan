# ADR-0216: Runtime adapter fidelity boundaries

Date: 2026-11-27
Status: Accepted (repair-runtime-adapter-fidelity)

## Context

Eino's ADK message view can lose details present in working history. AG-UI omitted the stop reason and could time out after receiving a typed error before a run row existed. A detached iterator could block when its caller stopped receiving notifications.

## Decision

- **Eino provider request.** `turnModel.call` builds the request through `assemble`. Without `run.Assemble` it uses `rt.msgs` directly. With it, the callback receives intact `rt.msgs` as `History` and its returned request reaches `Model.Generate` unchanged. The ADK `[]*schema.Message` is an orchestration view. The exported bridge codecs stay. `EncodeMessages(provider, msgs)` is not a one-argument ADK conversion.
- **AG-UI terminal metadata.** `RunFinished.Metadata` includes `"stop_reason": string(e.Reason)`. `types.StopLimit` yields `"limit"`. Usage, cost and fork metadata stay. `StreamMapper.Map`, `runErrorFrom` and `withThreadMeta` share terminal mapping within AG-UI, without a generic byte-writer API. SSE keeps the recorded sequence ID on each live event. WebSocket holds its write lock across each mapped batch.
- **Adapter-local run lookup.** Both transports call `ByOperation` with the explicit principal tenant and operation key. HTTP API returns nonrecorded terminals and maps `TerminalError` to a problem. AG-UI waits for the run row unless it sees a Go error, a pre-row `types.TerminalError` or a handed-off completion. A pre-row typed error reaches terminal mapping without a timeout.
- **Detached pump lifecycle.** The pump closes its notification channel when the iterator ends. Receivers disable that select case on closure by setting `tuples = nil`. A bounded, nonblocking notification lets the iterator finish even when the caller stops waiting. Existing timeouts and cancellation behavior stay.

## Consequences

- The model sees the working history or the assembler's replacement, without conversion through the ADK message view.
- AG-UI clients can distinguish a limit stop from normal completion. Clients still receive the same transport framing.
- Run notification cannot hold a detached iterator open.

## References

- `adapter/eino/runtime.go` - provider request construction.
- `adapter/agui/map.go`, `adapter/agui/server.go` - terminal mapping and run lookup.
- `adapter/agui/sse.go`, `adapter/agui/ws.go` - transport framing and batch writes.
- `adapter/httpapi/runs.go` - HTTP API run lookup and pump lifecycle.
- `openspec/specs/messages/spec.md`, `openspec/specs/agui/spec.md` - synced requirements.
