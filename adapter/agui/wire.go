package agui

import (
	"encoding/json"
	"io"
)

// EventType is the UPPER_SNAKE event discriminator carried in the "type" field.
type EventType string

const (
	TypeRunStarted              EventType = "RUN_STARTED"
	TypeRunFinished             EventType = "RUN_FINISHED"
	TypeRunError                EventType = "RUN_ERROR"
	TypeTextMessageStart        EventType = "TEXT_MESSAGE_START"
	TypeTextMessageContent      EventType = "TEXT_MESSAGE_CONTENT"
	TypeTextMessageEnd          EventType = "TEXT_MESSAGE_END"
	TypeReasoningMessageStart   EventType = "REASONING_MESSAGE_START"
	TypeReasoningMessageContent EventType = "REASONING_MESSAGE_CONTENT"
	TypeReasoningMessageEnd     EventType = "REASONING_MESSAGE_END"
	TypeReasoningEncryptedValue EventType = "REASONING_ENCRYPTED_VALUE"
	TypeToolCallStart           EventType = "TOOL_CALL_START"
	TypeToolCallArgs            EventType = "TOOL_CALL_ARGS"
	TypeToolCallEnd             EventType = "TOOL_CALL_END"
	TypeToolCallResult          EventType = "TOOL_CALL_RESULT"
	TypeStateSnapshot           EventType = "STATE_SNAPSHOT"
	TypeStateDelta              EventType = "STATE_DELTA"
	TypeCustom                  EventType = "CUSTOM"
	TypeSubagentStarted         EventType = "SUBAGENT_STARTED"
	TypeSubagentFinished        EventType = "SUBAGENT_FINISHED"
	TypeSubagentError           EventType = "SUBAGENT_ERROR"
	TypeMessagesSnapshot        EventType = "MESSAGES_SNAPSHOT"
)

// Role is the speaker role of a Message.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
	RoleSystem    Role = "system"
	RoleDeveloper Role = "developer"
	RoleActivity  Role = "activity"
	RoleReasoning Role = "reasoning"
)

type RunStarted struct {
	Type        EventType `json:"type"`
	ThreadID    string    `json:"threadId"`
	RunID       string    `json:"runId"`
	ParentRunID string    `json:"parentRunId,omitempty"`
}

type RunFinished struct {
	Type       EventType       `json:"type"`
	ThreadID   string          `json:"threadId"`
	RunID      string          `json:"runId"`
	Outcome    string          `json:"outcome,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	Interrupts []Interrupt     `json:"interrupts,omitempty"`
	Metadata   map[string]any  `json:"metadata,omitempty"`
}

type RunError struct {
	Type    EventType `json:"type"`
	Code    string    `json:"code"`
	Message string    `json:"message"`
}

// MessagesSnapshot carries the transcript alignment a steered run emits:
// the user message the run absorbed, so the client can align its history.
type MessagesSnapshot struct {
	Type     EventType `json:"type"`
	Messages []Message `json:"messages"`
}

type TextMessageStart struct {
	Type      EventType `json:"type"`
	MessageID string    `json:"messageId"`
	Role      string    `json:"role,omitempty"`
}

type TextMessageContent struct {
	Type      EventType `json:"type"`
	MessageID string    `json:"messageId"`
	Delta     string    `json:"delta"`
}

type TextMessageEnd struct {
	Type      EventType `json:"type"`
	MessageID string    `json:"messageId"`
}

type ReasoningMessageStart struct {
	Type      EventType `json:"type"`
	MessageID string    `json:"messageId"`
	Role      string    `json:"role,omitempty"`
}

type ReasoningMessageContent struct {
	Type      EventType `json:"type"`
	MessageID string    `json:"messageId"`
	Delta     string    `json:"delta"`
}

type ReasoningMessageEnd struct {
	Type      EventType `json:"type"`
	MessageID string    `json:"messageId"`
}

type ReasoningEncryptedValue struct {
	Type           EventType `json:"type"`
	Subtype        string    `json:"subtype"`
	EntityID       string    `json:"entityId"`
	EncryptedValue string    `json:"encryptedValue"`
}

type ToolCallStart struct {
	Type            EventType `json:"type"`
	ToolCallID      string    `json:"toolCallId"`
	ToolCallName    string    `json:"toolCallName"`
	ParentMessageID string    `json:"parentMessageId,omitempty"`
}

type ToolCallArgs struct {
	Type       EventType `json:"type"`
	ToolCallID string    `json:"toolCallId"`
	Delta      string    `json:"delta"`
}

type ToolCallEnd struct {
	Type       EventType `json:"type"`
	ToolCallID string    `json:"toolCallId"`
}

type ToolCallResult struct {
	Type       EventType `json:"type"`
	MessageID  string    `json:"messageId"`
	ToolCallID string    `json:"toolCallId"`
	Content    string    `json:"content"`
	Role       string    `json:"role,omitempty"`
}

type StateSnapshot struct {
	Type     EventType       `json:"type"`
	Snapshot json.RawMessage `json:"snapshot"`
}

type StateDelta struct {
	Type  EventType `json:"type"`
	Delta []PatchOp `json:"delta"`
}

type PatchOp struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value,omitempty"`
}

type Custom struct {
	Type  EventType `json:"type"`
	Name  string    `json:"name"`
	Value any       `json:"value,omitempty"`
}

type SubagentStarted struct {
	Type          EventType `json:"type"`
	SubagentRunID string    `json:"subagentRunId"`
}

type SubagentFinished struct {
	Type          EventType `json:"type"`
	SubagentRunID string    `json:"subagentRunId"`
}

type SubagentError struct {
	Type          EventType `json:"type"`
	SubagentRunID string    `json:"subagentRunId"`
	Code          string    `json:"code,omitempty"`
	Message       string    `json:"message,omitempty"`
}

type Interrupt struct {
	ID             string          `json:"id"`
	Reason         string          `json:"reason"`
	Message        string          `json:"message,omitempty"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	ResponseSchema json.RawMessage `json:"responseSchema,omitempty"`
}

type Message struct {
	ID         string     `json:"id"`
	Role       Role       `json:"role"`
	Content    string     `json:"content,omitempty"`
	Name       string     `json:"name,omitempty"`
	ToolCallID string     `json:"toolCallId,omitempty"`
	ToolCalls  []ToolCall `json:"toolCalls,omitempty"`
}

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type RunAgentInput struct {
	ThreadID       string          `json:"threadId"`
	RunID          string          `json:"runId"`
	ParentRunID    string          `json:"parentRunId,omitempty"`
	Messages       []Message       `json:"messages,omitempty"`
	Tools          []Tool          `json:"tools,omitempty"`
	State          json.RawMessage `json:"state,omitempty"`
	ForwardedProps json.RawMessage `json:"forwardedProps,omitempty"`
	Resume         *ResumeInput    `json:"resume,omitempty"`
}

type ResumeInput struct {
	InterruptID string          `json:"interruptId"`
	Action      string          `json:"action"`
	Payload     json.RawMessage `json:"payload,omitempty"`
}

// Encode serializes an event to its AG-UI wire representation.
func Encode(ev any) ([]byte, error) {
	return json.Marshal(ev)
}

// DecodeRunAgentInput reads one AG-UI run input document and requires EOF
// after it.
func DecodeRunAgentInput(r io.Reader) (RunAgentInput, error) {
	var in RunAgentInput
	dec := json.NewDecoder(r)
	if err := dec.Decode(&in); err != nil {
		return RunAgentInput{}, err
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return RunAgentInput{}, errTrailingInput
		}
		return RunAgentInput{}, err
	}
	return in, nil
}
