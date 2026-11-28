package agui

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/victorzhuk/gohan/core/types"
)

// StreamMapper converts one run's gohan events into AG-UI wire events. One
// mapper serves one run and is not safe for concurrent use.
type StreamMapper struct {
	threadID    string
	runID       string
	parentRunID string

	textOpen        map[string]bool
	reasonOpen      map[string]bool
	reasonStreamed  map[string]bool
	reasonEncrypted map[string]bool
	toolOpened      map[string]bool
	turnText        map[int]string
	turnReason      map[int]string
	children        []string
}

// NewStreamMapper creates the mapper for one run.
func NewStreamMapper(threadID, runID, parentRunID string) *StreamMapper {
	return &StreamMapper{
		threadID:        threadID,
		runID:           runID,
		parentRunID:     parentRunID,
		textOpen:        make(map[string]bool),
		reasonOpen:      make(map[string]bool),
		reasonStreamed:  make(map[string]bool),
		reasonEncrypted: make(map[string]bool),
		toolOpened:      make(map[string]bool),
		turnText:        make(map[int]string),
		turnReason:      make(map[int]string),
	}
}

// Begin returns RUN_STARTED and, when snapshot is non-empty, STATE_SNAPSHOT.
func (m *StreamMapper) Begin(snapshot json.RawMessage) []any {
	out := []any{RunStarted{
		Type:        TypeRunStarted,
		ThreadID:    m.threadID,
		RunID:       m.runID,
		ParentRunID: m.parentRunID,
	}}
	if len(snapshot) > 0 {
		out = append(out, StateSnapshot{Type: TypeStateSnapshot, Snapshot: snapshot})
	}
	return out
}

// Map converts one gohan event. meta gives the child-run identity.
func (m *StreamMapper) Map(ev types.Event, meta types.EventMeta) []any {
	out := m.rebracket(meta.ChildRunID)
	switch e := ev.(type) {
	case types.TextDelta:
		out = append(out, m.textContent(e.Turn, deltaID(e.MessageID, e.Turn), e.Delta)...)
	case types.ResultDelta:
		out = append(out, m.textContent(e.Turn, deltaID(e.MessageID, e.Turn), e.Delta)...)
	case types.ReasoningDelta:
		out = append(out, m.reasoningContent(e.Turn, deltaID(e.MessageID, e.Turn), e.Delta)...)
	case types.AssistantMessage:
		out = append(out, m.assistantMessage(e)...)
	case types.ToolArgsDelta:
		out = append(out, m.toolCallStart(e.CallID, e.Name)...)
		out = append(out, ToolCallArgs{Type: TypeToolCallArgs, ToolCallID: e.CallID, Delta: e.Delta})
	case types.ToolStarted:
		out = append(out, m.toolCallStart(e.Call.ID, e.Call.Name)...)
		out = append(out, ToolCallEnd{Type: TypeToolCallEnd, ToolCallID: e.Call.ID})
	case types.ToolFinished:
		out = append(out, m.toolResult(e.Result))
	case types.Suspended:
		out = append(out, m.suspended(e))
	case types.Done:
		out = append(out, RunFinished{
			Type:     TypeRunFinished,
			ThreadID: m.threadID,
			RunID:    m.runID,
			Outcome:  "success",
			Result:   e.Result,
			Metadata: map[string]any{"usage": e.Usage, "cost": e.Cost, "stop_reason": string(e.Reason)},
		})
	case types.StateChanged:
		ops := make([]PatchOp, len(e.Patch))
		for i, p := range e.Patch {
			v := p.Value
			if v == nil && (p.Op == "add" || p.Op == "replace") {
				// The wire op marks Value omitempty, so an add or replace
				// without a value needs a typed nil to survive as null.
				v = json.RawMessage(nil)
			}
			ops[i] = PatchOp{Op: p.Op, Path: p.Path, Value: v}
		}
		out = append(out, StateDelta{Type: TypeStateDelta, Delta: ops})
	case types.GuardBlocked:
		out = append(out, Custom{Type: TypeCustom, Name: "gohan.guard_blocked",
			Value: map[string]any{"stage": stageName(e.Stage), "reason": e.Reason}})
	case types.LimitWarning:
		out = append(out, Custom{Type: TypeCustom, Name: "gohan.limit_warning",
			Value: map[string]any{"limit": e.Limit, "ratio": e.Ratio}})
	case types.Compacted:
		out = append(out, Custom{Type: TypeCustom, Name: "gohan.compacted",
			Value: map[string]any{
				"fromVersion":  e.FromVersion,
				"toVersion":    e.ToVersion,
				"tokensBefore": e.TokensBefore,
				"tokensAfter":  e.TokensAfter,
				"policy":       e.Policy,
			}})
	case types.FeedbackRecorded:
		out = append(out, Custom{Type: TypeCustom, Name: "gohan.feedback_recorded",
			Value: map[string]any{"target": e.Target, "name": e.Name, "value": e.Value, "source": e.Source}})
	case types.SteerApplied:
		out = append(out, Custom{Type: TypeCustom, Name: "gohan.steer_applied",
			Value: map[string]any{"messageId": e.MessageID}})
	case types.TerminalError:
		out = append(out, RunError{
			Type:    TypeRunError,
			Code:    string(e.Problem.Code),
			Message: e.Problem.Title,
		})
	}
	return out
}

// Close closes every open text, reasoning and subagent bracket in order.
func (m *StreamMapper) Close() []any {
	var out []any
	for _, id := range slices.Sorted(maps.Keys(m.reasonOpen)) {
		out = append(out, ReasoningMessageEnd{Type: TypeReasoningMessageEnd, MessageID: id})
	}
	for _, id := range slices.Sorted(maps.Keys(m.textOpen)) {
		out = append(out, TextMessageEnd{Type: TypeTextMessageEnd, MessageID: id})
	}
	out = append(out, m.popChildren()...)
	m.textOpen = make(map[string]bool)
	m.reasonOpen = make(map[string]bool)
	m.reasonStreamed = make(map[string]bool)
	m.reasonEncrypted = make(map[string]bool)
	m.toolOpened = make(map[string]bool)
	m.turnText = make(map[int]string)
	m.turnReason = make(map[int]string)
	return out
}

func (m *StreamMapper) rebracket(childRunID string) []any {
	var out []any
	switch {
	case childRunID == "":
		out = append(out, m.popChildren()...)
	case len(m.children) == 0 || m.children[len(m.children)-1] != childRunID:
		out = append(out, m.popChildren()...)
		out = append(out, SubagentStarted{Type: TypeSubagentStarted, SubagentRunID: childRunID})
		m.children = append(m.children, childRunID)
	}
	return out
}

func (m *StreamMapper) popChildren() []any {
	var out []any
	for i := len(m.children) - 1; i >= 0; i-- {
		out = append(out, SubagentFinished{Type: TypeSubagentFinished, SubagentRunID: m.children[i]})
	}
	m.children = m.children[:0]
	return out
}

func (m *StreamMapper) textContent(turn int, id, delta string) []any {
	var out []any
	if !m.textOpen[id] {
		out = append(out, TextMessageStart{Type: TypeTextMessageStart, MessageID: id, Role: string(RoleAssistant)})
		m.textOpen[id] = true
		m.turnText[turn] = id
	}
	out = append(out, TextMessageContent{Type: TypeTextMessageContent, MessageID: id, Delta: delta})
	return out
}

func (m *StreamMapper) reasoningContent(turn int, id, delta string) []any {
	var out []any
	if !m.reasonOpen[id] {
		out = append(out, ReasoningMessageStart{Type: TypeReasoningMessageStart, MessageID: id, Role: string(RoleReasoning)})
		m.reasonOpen[id] = true
		m.turnReason[turn] = id
	}
	m.reasonStreamed[id] = true
	out = append(out, ReasoningMessageContent{Type: TypeReasoningMessageContent, MessageID: id, Delta: delta})
	return out
}

func deltaID(messageID string, turn int) string {
	if messageID != "" {
		return messageID
	}
	return fmt.Sprintf("assistant-%d", turn)
}

func (m *StreamMapper) assistantMessage(e types.AssistantMessage) []any {
	id := e.MessageID
	if id == "" {
		id = e.Message.ID
	}
	var out []any
	streamID, textStreaming := m.turnText[e.Turn]
	if !textStreaming {
		out = append(out, TextMessageStart{Type: TypeTextMessageStart, MessageID: id, Role: string(RoleAssistant)})
		if text := concatText(e.Message.Blocks); text != "" {
			out = append(out, TextMessageContent{Type: TypeTextMessageContent, MessageID: id, Delta: text})
		}
	}
	reasonID, haveReason := m.turnReason[e.Turn]
	if !haveReason && m.reasonOpen[id] {
		reasonID, haveReason = id, true
	}
	if haveReason {
		out = append(out, ReasoningMessageEnd{Type: TypeReasoningMessageEnd, MessageID: reasonID})
		delete(m.reasonOpen, reasonID)
		delete(m.turnReason, e.Turn)
	}
	entityID := id
	if haveReason {
		entityID = reasonID
	}
	if value, ok := e.Message.Meta["reasoning"].(string); ok && value != "" &&
		!m.reasonStreamed[entityID] && !m.reasonEncrypted[entityID] {
		out = append(out, ReasoningEncryptedValue{
			Type:           TypeReasoningEncryptedValue,
			Subtype:        "message",
			EntityID:       entityID,
			EncryptedValue: value,
		})
		m.reasonEncrypted[entityID] = true
	}
	if textStreaming {
		out = append(out, TextMessageEnd{Type: TypeTextMessageEnd, MessageID: streamID})
		delete(m.textOpen, streamID)
		delete(m.turnText, e.Turn)
	} else {
		out = append(out, TextMessageEnd{Type: TypeTextMessageEnd, MessageID: id})
		delete(m.textOpen, id)
	}
	return out
}

func (m *StreamMapper) toolCallStart(callID, name string) []any {
	if m.toolOpened[callID] {
		return nil
	}
	m.toolOpened[callID] = true
	return []any{ToolCallStart{Type: TypeToolCallStart, ToolCallID: callID, ToolCallName: name}}
}

func (m *StreamMapper) toolResult(r types.ToolResult) any {
	content := concatText(r.Content)
	if content == "" {
		if b, err := json.Marshal(r.Content); err == nil {
			content = string(b)
		}
	}
	return ToolCallResult{
		Type:       TypeToolCallResult,
		MessageID:  r.ID,
		ToolCallID: r.ID,
		Content:    content,
		Role:       string(RoleTool),
	}
}

func (m *StreamMapper) suspended(e types.Suspended) any {
	var payload json.RawMessage
	if raw, ok := e.Payload.(json.RawMessage); ok {
		payload = raw
	} else if b, err := json.Marshal(e.Payload); err == nil {
		payload = json.RawMessage(b)
	}
	return RunFinished{
		Type:       TypeRunFinished,
		ThreadID:   m.threadID,
		RunID:      m.runID,
		Outcome:    "interrupt",
		Interrupts: []Interrupt{{ID: string(e.Token), Reason: string(e.Reason), Payload: payload}},
	}
}

func stageName(s types.GuardStage) string {
	switch s {
	case types.StageInput:
		return "input"
	case types.StageToolResult:
		return "tool_result"
	case types.StageContext:
		return "context"
	case types.StageOutput:
		return "output"
	case types.StageProvider:
		return "provider"
	}
	return ""
}

func concatText(blocks []types.Block) string {
	var b strings.Builder
	for _, blk := range blocks {
		if t, ok := blk.(types.Text); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}
