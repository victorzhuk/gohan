# streams delta

## ADDED Requirements

### Requirement: Assistant event message identity

`types.AssistantMessage` MUST include `MessageID string` alongside `Turn`, `Message`, `Usage` and `Operator`. Its `MessageID` MUST equal the ID assigned to `Message` by `SessionLog.Append`. It MUST remain stable across replay and compaction. The event remains authoritative over advisory text deltas.

#### Scenario: message id stable
ID: `agui.message-id-stable`
- WHEN a session is replayed on another pod after compaction
- THEN every surviving message keeps its appended ID and each `AssistantMessage.MessageID` equals its appended message ID
