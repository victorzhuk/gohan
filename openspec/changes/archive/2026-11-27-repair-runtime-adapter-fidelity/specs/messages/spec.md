## ADDED Requirements

### Requirement: Eino model requests preserve working history

Without a custom assembler, the Eino runtime SHALL pass working history to the model request without loss. With a custom assembler, the runtime SHALL pass intact working history as assembler input. The runtime SHALL forward the assembler's returned request to the model unchanged. The ADK orchestration view SHALL NOT replace the provider request.

#### Scenario: Carry the system role
ID: `messages.eino-runtime-carries-system-role`
- WHEN the history holds a system message and the default assembler constructs the request
- THEN the model receives a system turn

#### Scenario: Carry attachments
ID: `messages.eino-runtime-carries-attachments`
- WHEN a user message holds an image, audio or file block and the default assembler constructs the request
- THEN the model request carries it

#### Scenario: Keep text and tool results together
ID: `messages.eino-runtime-keeps-tool-result-with-text`
- WHEN a message holds text and a tool result and the default assembler constructs the request
- THEN both reach the model
