# Design

## Context

`openspec/specs/agui/spec.md` specifies the event mapping, input rules and fourteen deferred scenarios. `openspec/specs/streams/spec.md:34` and `core/types/event.go:44-49` omit the `AssistantMessage.MessageID` field that AG-UI requires. `stores.SessionForker.Fork` is an optional store surface. The flow contract specifies regeneration and editing through a fork.

## Goals

- Deliver the complete AG-UI mapping over SSE and WebSocket.
- Preserve appended message identity across event delivery and replay.
- Coordinate regeneration and editing without adding store port methods.
- Preserve input guards, tool trust, authorization, interrupt handling and replay semantics.

## Decisions

The adapter owns its AG-UI wire types. SSE and WebSocket serialize the same event JSON. SSE exposes `Seq` as `id:`. Reattachment reads from `EventLog` after the supplied cursor and follows live events without a gap or duplicate. The adapter retains no state between requests.

The `ForkSession` seam belongs in `adapter/agui`. It invokes the optional `stores.SessionForker.Fork` at the last common message. Regeneration calls `Continue` on the fork. Editing calls `Send` with the edited message on the fork. The response metadata returns the new thread ID. An unavailable optional fork surface must not be treated as a successful fork.

The streams delta names the additive field in a requirement because the normative event declaration omits it. `types.AssistantMessage` gains `MessageID string`. Core sets it to the id `SessionLog.Append` assigned (`core/stores/session.go:26-31`) on every assistant message it emits: `core/drive_model_journal.go:88`, `core/drive_turn.go:720`, `core/flow.go:93` and `core/session_takeover.go:143`. The adapter reads the field and never derives an id of its own. The authoritative event must not obtain a new independently generated ID.

No new scenario IDs are proposed. The existing assigned scenarios cover these cases:

- `agui.message-id-stable`: WHEN replay follows compaction THEN surviving message IDs remain stable.
- `agui.reasoning-gated`: WHEN reasoning is hidden THEN no reasoning delta appears and one encrypted value appears at message end.
- `agui.state-patch`: WHEN one state field changes THEN one patch and one version increment result.
- `agui.client-state-guarded`: WHEN the input guard rejects client state THEN the run does not start and a guard error is sent.
- `agui.input-on-live-run-steers`: WHEN new input reaches a running thread THEN it steers, or starts a run after `ErrRunNotActive`.
- `agui.interrupt-roundtrip`: WHEN approval suspends a run THEN the answer resumes that run with the transport principal as approver.
- `agui.consumed-token`: WHEN a consumed token is presented THEN the adapter returns a token error and runs no component.
- `agui.frontend-tool`: WHEN a frontend tool is called THEN its result resumes the suspended run through the tool-result guard.
- `agui.frontend-tool-effect`: WHEN no server-side raise exists THEN the tool is `Untrusted` and `ReadOnly`.
- `agui.tool-call-args-per-delta`: WHEN four argument fragments arrive THEN four argument events appear between start and end.
- `agui.subagent-events`: WHEN a child runs THEN child events carry its run ID within start and finish events.
- `agui.reconnect-last-event-id`: WHEN a client reconnects after sequence 17 THEN replay precedes live delivery without gaps or duplicates.
- `agui.run-error-code`: WHEN session authorization fails THEN the error exposes the specified code and title only.
- `agui.regenerate-maps-to-fork`: WHEN history is edited or regenerated THEN the fork uses the last common message and the appropriate call path.

## Frozen contracts

**7. AG-UI (`m4-agui-transport`).**

- `types.AssistantMessage` (`core/types/event.go:44`) gains `MessageID string`, assigned from the appended message id.
- `ForkSession` lands as the spec-named conversation seam: it wraps the shipped `stores.SessionForker.Fork` with `Continue` (regenerate) and `Send` (edit), the semantics `openspec/specs/flow/spec.md:113` already describes. The name stays as `openspec/specs/agui/spec.md:135` uses it.
- The adapter implements the full event catalog and rules at `openspec/specs/agui/spec.md:35-60` over `net/http` SSE and WebSocket. No third-party AG-UI Go package is pinned; the wire types are adapter-owned and ADR-0196 records them.

`HandedOff` remains removed from the event set. The existing `StopHandedOff` stop reason is distinct. No frozen port method changes.

## Risks

- Appended IDs must reach authoritative assistant events without generating replacement IDs.
- Concurrent replay and live delivery must not lose or duplicate events.
- Frontend tool results and client state must cross their existing guards. Error responses must not reveal session data.
- A log without `SessionForker` cannot perform regeneration or editing through a fork.

## Migration Plan

Add the field and adapter without changing existing port method sets. Sync both deltas and regenerate the types index. Bind the existing scenarios to acceptance tests. No scenario registration is needed for this change.
