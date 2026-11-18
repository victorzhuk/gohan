# streams delta

## ADDED Requirements

### Requirement: Assistant event message identity

`types.AssistantMessage` MUST include `MessageID string` alongside `Turn`, `Message`, `Usage` and `Operator`. Its `MessageID` MUST equal the ID assigned to `Message` by `SessionLog.Append`. It MUST remain stable across replay and compaction. The event remains authoritative over advisory text deltas. The executable coverage is `agui.message-id-stable`.

#### Scenario: assistant message carries the appended id
- WHEN a session is replayed on another pod after compaction
- THEN every surviving message keeps its appended ID and each `AssistantMessage.MessageID` equals its appended message ID

### Requirement: Nested run event attribution

`EventMeta` MUST carry `ChildRunID` for a sink-forwarded event from a nested run, alongside `ParentRunID` and `Depth`; `RunID` remains the `EventLog` partition key. A parent relay MUST record the event with those fields on the parent's partition. Executable coverage is `subflows.child-events` and `agui.subagent-events`.

#### Scenario: nested event carries its child run
- WHEN a nested run emits an event through the parent's stream
- THEN the parent's log record carries `ChildRunID` equal to the child run ID, with `ParentRunID` and `Depth` set
