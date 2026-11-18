# Proposal

## Why

The AG-UI contract specifies a browser transport, but `adapter/agui` does not exist. The AG-UI spec requires `AssistantMessage` to carry the appended message ID, while the streams declaration and the Go type omit that field. The conversation fork semantics also need an adapter seam over the existing optional store interface.

## What Changes

- Add `MessageID string` to `types.AssistantMessage` and assign the appended message ID.
- Provide the `ForkSession` seam in the adapter over `stores.SessionForker.Fork`, followed by `Continue` for regeneration or `Send` for an edit.
- Implement the AG-UI event mapping and input rules over SSE and WebSocket with identical event JSON.
- Align the `streams` event declaration with the AG-UI message ID requirement. The streams delta is necessary because its normative `AssistantMessage` declaration omits the field.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `agui`: transport, message identity and fork mapping.
- `streams`: authoritative assistant event message identity.

## Impact

Production changes are additive: `core/types/event.go` gains the field, the four assistant-message producers in `core` populate it from the id `SessionLog.Append` assigned, `core/types/event.go` gains `EventMeta.ChildRunID` and the parent relay carries nested-run identity, `core/native_conversation.go` gains `NewNativeConversationWithTools` for per-request frontend tools, and `adapter/agui` is new. The adapter owns the wire types and fork coordination. Existing store interfaces remain unchanged. ADR-0196 records the transport, the additive event field and the two registration seams. The fourteen existing AG-UI scenarios remain assigned to this change. No new scenario IDs are proposed.
