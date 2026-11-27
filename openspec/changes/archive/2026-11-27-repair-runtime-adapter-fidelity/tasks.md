# Tasks

## 1. Contracts and decisions

- [x] 1.1 Apply the messages and AG-UI deltas. Register only the four new scenario IDs below with this change as origin and exactly one owner each.
- [x] 1.2 Record adapter boundaries in ADR-0216. Regenerate `docs/design/types.md` with `task spec:types` if the applied decisions change its inputs.

## 2. Eino model request

- [x] 2.1 Bind `messages.eino-runtime-carries-system-role` to `adapter/eino`. A model spy checks the system role in the default `Model.Generate` request.
- [x] 2.2 Bind `messages.eino-runtime-carries-attachments` to `adapter/eino`. A model spy checks image, audio and file blocks in the default request.
- [x] 2.3 Bind `messages.eino-runtime-keeps-tool-result-with-text` to `adapter/eino`. A model spy checks both blocks in the default request. For all three witnesses, check intact custom assembler input and unchanged forwarding of its returned request. Use both passthrough and deliberately transforming assemblers.
- [x] 2.4 Preserve the codec and runner contracts. If these requests already pass, retain regression tests without inventing an incompatibility refusal.

## 3. AG-UI and HTTP API

- [x] 3.1 Bind `agui.run-finished-carries-stop-reason` to `adapter/agui`. Check that a limit stop emits `"limit"` with existing usage and cost metadata.
- [x] 3.2 Coordinate pump channel closure and disable its receive after closure. Keep HTTP API and AG-UI polling local and tenant-scoped. Test early handoff, delayed row, tenant scope, cancellation and timeout for both adapters where applicable. Check HTTP nonrecorded terminals and problem mapping. Check AG-UI waits for the row except on errors and handed-off completion. Before a row exists, separately yield a `types.TerminalError` and a Go error. Assert the typed failure reaches terminal mapping without a timeout, and the Go error is returned.
- [x] 3.3 Make detached pump notification bounded and nonblocking. Test that each iterator completes after its caller stops waiting.
- [x] 3.4 Share only AG-UI terminal mapping. Test SSE sequence IDs and WebSocket batch locking, order and fork metadata. Preserve transport framing and existing regressions.

## 4. Closure

- [x] 4.1 Run the targeted adapter lanes named in `design.md`. Verify the four new IDs and their owners against the registry.
- [x] 4.2 Run the applicable integration gates. Keep this row open until they pass.
