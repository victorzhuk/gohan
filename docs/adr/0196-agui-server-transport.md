# ADR-0196: AG-UI server transport

Date: 2026-11-17
Status: Proposed (m4-agui-transport)

## Context

The AG-UI contract specifies server event mappings and input rules. The streams contract declares an `AssistantMessage` without the `MessageID` field that AG-UI requires. The session log exposes an optional `SessionForker` rather than a `ForkSession` method. ADR-0095 removes `HandedOff` from the event set.

## Decision

`adapter/agui` serves SSE and WebSocket over `net/http` and owns the AG-UI wire types. Both transports emit identical event JSON. The adapter implements the event catalog, input guards, frontend tools, interrupts and replay rules in the AG-UI contract. No third-party AG-UI Go package is pinned. The adapter owns the protocol boundary instead of adopting an unselected package as a shared contract.

`types.AssistantMessage` gains `MessageID string`. Core populates it with the ID `SessionLog.Append` assigned, on every assistant message it emits: `core/drive_model_journal.go:88`, `core/drive_turn.go:720`, `core/flow.go:93` and `core/session_takeover.go:143`. The adapter reads the field and never generates an ID. The streams declaration must agree with the AG-UI requirement.

The adapter's `ForkSession` seam wraps `stores.SessionForker.Fork` at the last common message. Regeneration calls `Continue` on the fork. Editing calls `Send` with the edited message on the fork. Run metadata returns the new thread ID.

Frontend tools are registered per request through `NewNativeConversationWithTools`: it clones the resolved native configuration and appends the client tools and their specs. The adapter takes a conversation factory, so no port method changes.

A nested run's sink-forwarded events reach the parent's `EventLog` with `EventMeta.ChildRunID` set from the emitting run, alongside `ParentRunID` and `Depth`. `RunID` remains the partition key. The AG-UI adapter maps `ChildRunID` to `subagentRunId`.

## Consequences

- The additive event field makes assistant message identity explicit. Existing port method sets do not change.
- The adapter maintains its wire types and maps both transports to the same event JSON.
- A store without the optional fork interface cannot satisfy fork requests.
- `HandedOff` stays absent from the event set. `StopHandedOff` remains a stop reason.

## References

- `openspec/specs/agui/spec.md:14-18` - message identity and reasoning.
- `openspec/specs/agui/spec.md:35-60` - event mapping and transport rules.
- `openspec/specs/agui/spec.md:133-136` - regeneration and editing.
- `openspec/specs/streams/spec.md:30-36,81` - event declaration and appended message ID.
- `openspec/specs/flow/spec.md:113` - fork, regenerate and edit semantics.
- `core/stores/session.go:26-31` - message IDs assigned at append.
- `core/stores/session.go:36-41` - optional fork interface.
- `docs/adr/0095-agui-transport.md:5-7` - AG-UI mapping and removal of `HandedOff`.
