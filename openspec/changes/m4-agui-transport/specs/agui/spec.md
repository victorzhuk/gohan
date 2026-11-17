# agui delta

## MODIFIED Requirements

### Requirement: Core additions

The adapter MUST deliver message IDs, reasoning deltas and typed shared state losslessly over the AG-UI event protocol. `types.AssistantMessage` MUST carry `MessageID string` equal to the ID assigned to its message by `SessionLog.Append`. Message IDs MUST remain stable across replay and compaction. Reasoning deltas MUST follow the profile's visibility policy. Client state MUST pass `StageInput` before it replaces shared state.

#### Scenario: input on live run steers
ID: `agui.input-on-live-run-steers`
- WHEN a `RunAgentInput` with one new user message arrives for a thread whose run is `Running`
- THEN the adapter calls `Steer` and the message appears in the stream as a user message after the current tool results; when `Steer` returns `ErrRunNotActive` the adapter starts a new run instead

#### Scenario: message id stable
ID: `agui.message-id-stable`
- WHEN a session is replayed on another pod after compaction
- THEN every surviving message keeps the `ID` it had at append and each `AssistantMessage.MessageID` equals its appended message ID

#### Scenario: reasoning gated
ID: `agui.reasoning-gated`
- WHEN the profile has `ReasoningVisible: false`
- THEN no `ReasoningDelta` is emitted and the assistant message end carries the encrypted value once

#### Scenario: state patch
ID: `agui.state-patch`
- WHEN a flow calls `SetSharedState` changing one field of a three-field struct
- THEN one `StateChanged` is emitted whose patch has a single `replace` op and the version increments by one

#### Scenario: client state guarded
ID: `agui.client-state-guarded`
- WHEN run input carries `state` that the `StageInput` guard rejects
- THEN the run does not start and `RUN_ERROR{code: "guard"}` is sent

### Requirement: Mapping

The adapter MUST map gohan run events onto the AG-UI protocol according to the mapping table and rules in the Contract. For a changed or removed last assistant message after a strict history prefix, the adapter MUST use `ForkSession` at the last common message. This adapter-owned seam MUST wrap `stores.SessionForker.Fork`. Regeneration MUST call `Continue` on the fork. Editing MUST call `Send` on the fork with the edited message. The run metadata MUST return the new thread ID.

#### Scenario: interrupt round-trip
ID: `agui.interrupt-roundtrip`
- WHEN a run suspends for `HumanApproval`
- THEN the client receives `RUN_FINISHED{outcome: interrupt}` with the token, and a following input with an approval resumes the same run with `Approver` set

#### Scenario: frontend tool
ID: `agui.frontend-tool`
- WHEN the model calls a tool that came from `RunAgentInput.tools`
- THEN the stream carries `TOOL_CALL_START/ARGS/END`, the run suspends `AwaitingTool`, and the client's `TOOL_CALL_RESULT` resumes it with the content as a guarded tool result

#### Scenario: frontend tool effect capped
ID: `agui.frontend-tool-effect`
- WHEN a frontend tool is registered without a server-side raise
- THEN its effect is `ReadOnly` and it is `Untrusted`

#### Scenario: subagent attribution
ID: `agui.subagent-events`
- WHEN a `FlowAsTool` child runs
- THEN `SUBAGENT_STARTED`/`SUBAGENT_FINISHED` bracket its events and each carries `subagentRunId == child RunID`

#### Scenario: reconnect
ID: `agui.reconnect-last-event-id`
- WHEN a client reconnects with `Last-Event-ID: 17`
- THEN events with `Seq > 17` are replayed from `EventLog` before live events, with no gap or duplicate

#### Scenario: run error carries code
ID: `agui.run-error-code`
- WHEN a run fails with `ErrSessionForbidden`
- THEN the client receives `RUN_ERROR{code: "gohan.session_forbidden", message: <title>}` and nothing else about the session

#### Scenario: tool call args per delta
ID: `agui.tool-call-args-per-delta`
- WHEN the model streams four argument fragments
- THEN the client receives `TOOL_CALL_START`, four `TOOL_CALL_ARGS` and one `TOOL_CALL_END` for the call

#### Scenario: regenerate maps to fork
ID: `agui.regenerate-maps-to-fork`
- WHEN `RunAgentInput.messages` is a strict prefix of the thread's history followed by a changed or removed last assistant message
- THEN the adapter calls `ForkSession` at the last common message and `Continue` (regenerate) or `Send` (edit), and the new `threadId` is returned in the run's metadata

#### Scenario: consumed token
ID: `agui.consumed-token`
- WHEN an input answers an interrupt whose token was already consumed
- THEN the adapter returns `RUN_ERROR{code: "token"}` and no component runs

## ADDED Requirements

### Requirement: AG-UI server transports

`adapter/agui` MUST serve SSE and WebSocket over `net/http` with adapter-owned wire types. Both transports MUST emit identical event JSON. The adapter MUST map run, text, reasoning, tool argument and result, structured result, suspension, child-run, state and custom events onto the AG-UI catalog. SSE MUST expose `Seq` as `id:`. Reconnection MUST replay through `EventLog` before live events, without a gap or duplicate.

#### Scenario: reconnect
ID: `agui.reconnect-last-event-id`
- WHEN a client reconnects with `Last-Event-ID: 17`
- THEN events with `Seq > 17` are replayed from `EventLog` before live events, with no gap or duplicate
