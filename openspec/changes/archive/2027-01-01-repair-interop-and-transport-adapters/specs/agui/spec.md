## ADDED Requirements

### Requirement: WebSocket target authorization, frame-aware SSE cursors, and EditArgs resume encoding

AG-UI WebSocket handling MUST reject nil `principal` configurations and bind authorization to the target thread/run on every action (preventing cross-thread steering under a shared connection principal). SSE reconnect cursors MUST preserve multi-frame events across mid-event disconnects without dropping subsequent frames. Resume decoding MUST support explicit validated actions including `EditArgs` and reject unrecognized actions instead of silently treating them as `Reject`.

#### Scenario: WebSocket rejects cross-thread action
ID: `agui.websocket-target-authorized`
- **WHEN** a WebSocket connection authorized for thread `A` sends a steer frame targeting thread `B`
- **THEN** the adapter refuses the action without modifying thread `B`

#### Scenario: SSE reconnect resumes mid-event without dropping content
ID: `agui.sse-mid-event-reconnect`
- **WHEN** a `TextDelta` maps to `TEXT_MESSAGE_START` and `TEXT_MESSAGE_CONTENT` and the client disconnects after the first frame
- **THEN** reconnecting with the received cursor delivers `TEXT_MESSAGE_CONTENT` without skipping it

#### Scenario: EditArgs resume action routes validated arguments
ID: `agui.edit-args-resume`
- **WHEN** a client delivers an explicit `edit` resume action with edited arguments on a `HumanApproval` checkpoint
- **THEN** the adapter dispatches `EditArgs` with the authenticated approver identity
- **WHEN** a client sends an unknown action or malformed edited arguments
- **THEN** decoding fails before resume and leaves the checkpoint pending
