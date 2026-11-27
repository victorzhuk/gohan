# Design

## Eino history

`turnModel.call` invokes `assemble`. Without `run.Assemble`, the request carries `rt.msgs` directly. With `run.Assemble`, the callback receives intact `rt.msgs` as `History`, and its returned request reaches `Model.Generate` unchanged. The ADK `[]*schema.Message` is an orchestration view, not the provider request.

Use a model spy for system messages, attachments, and mixed text and tool-result history. Check the default request and the custom assembler input for each case. A passthrough assembler checks the returned request. A transforming assembler changes the request, and the spy checks that its changes reach the model unchanged. If these boundaries already pass, retain regression coverage without changing the runner or rejecting supported history.

Keep the exported bridge codecs. `EncodeMessages` takes a provider name and a message slice. It is not a one-argument replacement for the ADK conversion.

## AG-UI terminal events

Add `"stop_reason": string(e.Reason)` to `RunFinished.Metadata` in `adapter/agui/map.go`. `types.StopLimit` serializes as `"limit"`. Preserve usage, cost and fork metadata. Share terminal mapping only inside AG-UI. Do not introduce a generic byte-writer API.

SSE preserves the recorded sequence ID on every mapped live event. WebSocket holds its write lock across each complete mapped event batch, including fork metadata. Preserve framing, event order, synthesized events and transport-specific error handling.

## Run-record polling

Keep HTTP API and AG-UI polling adapter-local. Both look up `ByOperation` with the explicit principal tenant and operation key. HTTP returns nonrecorded terminal events and maps `TerminalError` to a problem. AG-UI waits for the row except on an error or handed-off completion. A pre-row `types.TerminalError` reaches AG-UI terminal mapping without becoming a timeout. A yielded Go error is returned as an error.

The current AG-UI pump does not close its notification channel. Coordinate closure when the pump ends, and disable the receive after closure. Do not repeatedly select a closed channel. Preserve each adapter's existing timeout and cancellation behavior.

Detached pumps drive their iterator to completion even when the caller stops waiting. Terminal notification is bounded and nonblocking. Exercise early handoff, delayed row, tenant scope, cancellation, error and timeout at each applicable boundary.

## Verification

Run targeted Eino, AG-UI and HTTP API tests for the changed behavior. Use the existing HTTP API 10-minute timeout. Preserve existing adapter regressions and verify each new scenario has one registry owner.
