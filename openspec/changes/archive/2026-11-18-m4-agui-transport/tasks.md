Risk depth: existing-service-strict.

## 1. Contracts

- [x] 1.1 Review scenario registration, sync both deltas, align the `streams` Contract event declaration with its new requirement, regenerate `docs/design/types.md`, and verify `openspec validate m4-agui-transport --strict` and `task spec:types`. The change proposes no new IDs. Preserve existing registry origins and M4 deferrals until their assertions pass.
  Acceptance: Both deltas sync, the `streams` Contract and types index include the event field, and both checks pass without unrelated changes.
- [x] 1.2 Freeze the event field, adapter-owned wire types and fork coordination against the frozen contracts and the existing store interface.
  Acceptance: `MessageID` equals the appended message ID. `ForkSession` wraps `stores.SessionForker.Fork`, with `Continue` for regeneration and `Send` for edits. No port method changes.

- [x] 1.3 Implement the two additive core seams: `NewNativeConversationWithTools` for per-request frontend tools and `EventMeta.ChildRunID` with nested-event attribution through the parent relay.
  Acceptance: a per-request tool set reaches assembly and execution without a port method change; a child run's sink-forwarded events carry `ChildRunID`, `ParentRunID` and `Depth` in the parent `EventLog`.

## 2. Behavior

- [x] 2.1 Implement message identity, reasoning and shared-state events and guards.
  Acceptance: `agui.message-id-stable`, `agui.reasoning-gated`, `agui.state-patch`, `agui.client-state-guarded` pass.
- [x] 2.2 Implement input steering, interrupts and token handling.
  Acceptance: `agui.input-on-live-run-steers`, `agui.interrupt-roundtrip`, `agui.consumed-token` pass.
- [x] 2.3 Implement frontend tool registration, guarded results and argument events.
  Acceptance: `agui.frontend-tool`, `agui.frontend-tool-effect`, `agui.tool-call-args-per-delta` pass.
- [x] 2.4 Implement child attribution, replay and error mapping.
  Acceptance: `agui.subagent-events`, `agui.reconnect-last-event-id`, `agui.run-error-code` pass.
- [x] 2.5 Implement fork-based regeneration and editing.
  Acceptance: `agui.regenerate-maps-to-fork` passes for both `Continue` and `Send` paths.

- [x] 2.6 Populate `AssistantMessage.MessageID` in every core producer: `core/drive_model_journal.go:88`, `core/drive_turn.go:720`, `core/flow.go:93` and `core/session_takeover.go:143`. Each producer MUST use the id `SessionLog.Append` assigned (`core/stores/session.go:26-31`); an unappended message MUST use that message's own id, never a newly generated one.
  Acceptance: every core-emitted `AssistantMessage` carries the appended message id, and `agui.message-id-stable` asserts the id on core-emitted events, not only adapter output.

## 3. Integration

- [x] 3.1 Run all assigned scenarios over SSE and WebSocket. Exercise concurrent replay and live delivery with a race check. Exercise reconnection after a server restart.
  Acceptance: All assigned scenarios pass. Event JSON matches across transports. Replay has no gap or duplicate after restart. The race check passes.
- [x] 3.2 Run `task lint`, `task spec`, `task test` and `task api:check`. Add an `[Unreleased]` changelog entry.
  Acceptance: All four checks pass and the changelog describes the transport and message ID field.
