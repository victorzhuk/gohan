package agui

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestMap(t *testing.T) {
	tests := []struct {
		name string
		run  func(m *StreamMapper) []any
		want []any
	}{
		{
			name: "begin without snapshot",
			run: func(m *StreamMapper) []any {
				return m.Begin(nil)
			},
			want: []any{
				RunStarted{Type: TypeRunStarted, ThreadID: "t1", RunID: "r1", ParentRunID: "p1"},
			},
		},
		{
			name: "begin with snapshot",
			run: func(m *StreamMapper) []any {
				return m.Begin(json.RawMessage(`{"key":"value"}`))
			},
			want: []any{
				RunStarted{Type: TypeRunStarted, ThreadID: "t1", RunID: "r1", ParentRunID: "p1"},
				StateSnapshot{Type: TypeStateSnapshot, Snapshot: json.RawMessage(`{"key":"value"}`)},
			},
		},
		{
			name: "message id from AssistantMessage",
			run: func(m *StreamMapper) []any {
				return m.Map(types.AssistantMessage{
					MessageID: "m1",
					Message: types.Message{
						ID:     "history-1",
						Blocks: []types.Block{types.Text{Text: "hello"}},
					},
				}, types.EventMeta{})
			},
			want: []any{
				TextMessageStart{Type: TypeTextMessageStart, MessageID: "m1", Role: "assistant"},
				TextMessageContent{Type: TypeTextMessageContent, MessageID: "m1", Delta: "hello"},
				TextMessageEnd{Type: TypeTextMessageEnd, MessageID: "m1"},
			},
		},
		{
			name: "text delta and result delta share the text bracket",
			run: func(m *StreamMapper) []any {
				var got []any
				got = append(got, m.Map(types.TextDelta{MessageID: "m1", Delta: "a"}, types.EventMeta{})...)
				got = append(got, m.Map(types.ResultDelta{MessageID: "m1", Delta: "b"}, types.EventMeta{})...)
				return got
			},
			want: []any{
				TextMessageStart{Type: TypeTextMessageStart, MessageID: "m1", Role: "assistant"},
				TextMessageContent{Type: TypeTextMessageContent, MessageID: "m1", Delta: "a"},
				TextMessageContent{Type: TypeTextMessageContent, MessageID: "m1", Delta: "b"},
			},
		},
		{
			name: "reasoning visible start content end",
			run: func(m *StreamMapper) []any {
				var got []any
				got = append(got, m.Map(types.ReasoningDelta{MessageID: "m1", Delta: "think"}, types.EventMeta{})...)
				got = append(got, m.Map(types.AssistantMessage{MessageID: "m1"}, types.EventMeta{})...)
				return got
			},
			want: []any{
				ReasoningMessageStart{Type: TypeReasoningMessageStart, MessageID: "m1", Role: "reasoning"},
				ReasoningMessageContent{Type: TypeReasoningMessageContent, MessageID: "m1", Delta: "think"},
				TextMessageStart{Type: TypeTextMessageStart, MessageID: "m1", Role: "assistant"},
				ReasoningMessageEnd{Type: TypeReasoningMessageEnd, MessageID: "m1"},
				TextMessageEnd{Type: TypeTextMessageEnd, MessageID: "m1"},
			},
		},
		{
			name: "hidden reasoning becomes one encrypted value at end",
			run: func(m *StreamMapper) []any {
				msg := types.AssistantMessage{
					MessageID: "m1",
					Message: types.Message{
						ID:     "m1",
						Blocks: []types.Block{types.Text{Text: "answer"}},
						Meta:   map[string]any{"reasoning": "opaque-thoughts"},
					},
				}
				var got []any
				got = append(got, m.Map(msg, types.EventMeta{})...)
				got = append(got, m.Map(msg, types.EventMeta{})...)
				return got
			},
			want: []any{
				TextMessageStart{Type: TypeTextMessageStart, MessageID: "m1", Role: "assistant"},
				TextMessageContent{Type: TypeTextMessageContent, MessageID: "m1", Delta: "answer"},
				ReasoningEncryptedValue{Type: TypeReasoningEncryptedValue, Subtype: "message", EntityID: "m1", EncryptedValue: "opaque-thoughts"},
				TextMessageEnd{Type: TypeTextMessageEnd, MessageID: "m1"},
				TextMessageStart{Type: TypeTextMessageStart, MessageID: "m1", Role: "assistant"},
				TextMessageContent{Type: TypeTextMessageContent, MessageID: "m1", Delta: "answer"},
				TextMessageEnd{Type: TypeTextMessageEnd, MessageID: "m1"},
			},
		},
		{
			name: "empty streaming id falls back to turn id",
			run: func(m *StreamMapper) []any {
				var got []any
				got = append(got, m.Map(types.TextDelta{Turn: 3, Delta: "hi"}, types.EventMeta{})...)
				got = append(got, m.Map(types.AssistantMessage{
					Turn:      3,
					MessageID: "m-final",
					Message: types.Message{
						ID:     "m-final",
						Blocks: []types.Block{types.Text{Text: "hi"}},
					},
				}, types.EventMeta{})...)
				return got
			},
			want: []any{
				TextMessageStart{Type: TypeTextMessageStart, MessageID: "assistant-3", Role: "assistant"},
				TextMessageContent{Type: TypeTextMessageContent, MessageID: "assistant-3", Delta: "hi"},
				TextMessageEnd{Type: TypeTextMessageEnd, MessageID: "assistant-3"},
			},
		},
		{
			name: "empty reasoning id closes under turn id",
			run: func(m *StreamMapper) []any {
				var got []any
				got = append(got, m.Map(types.ReasoningDelta{Turn: 4, Delta: "think"}, types.EventMeta{})...)
				got = append(got, m.Map(types.AssistantMessage{
					Turn:      4,
					MessageID: "m9",
					Message: types.Message{
						ID:     "m9",
						Blocks: []types.Block{types.Text{Text: "answer"}},
						Meta:   map[string]any{"reasoning": "opaque"},
					},
				}, types.EventMeta{})...)
				return got
			},
			want: []any{
				ReasoningMessageStart{Type: TypeReasoningMessageStart, MessageID: "assistant-4", Role: "reasoning"},
				ReasoningMessageContent{Type: TypeReasoningMessageContent, MessageID: "assistant-4", Delta: "think"},
				TextMessageStart{Type: TypeTextMessageStart, MessageID: "m9", Role: "assistant"},
				TextMessageContent{Type: TypeTextMessageContent, MessageID: "m9", Delta: "answer"},
				ReasoningMessageEnd{Type: TypeReasoningMessageEnd, MessageID: "assistant-4"},
				TextMessageEnd{Type: TypeTextMessageEnd, MessageID: "m9"},
			},
		},
		{
			name: "state change is one delta with a replace op",
			run: func(m *StreamMapper) []any {
				return m.Map(types.StateChanged{
					Patch: []types.PatchOp{{Op: "replace", Path: "/count", Value: 7}},
				}, types.EventMeta{})
			},
			want: []any{
				StateDelta{Type: TypeStateDelta, Delta: []PatchOp{{Op: "replace", Path: "/count", Value: 7}}},
			},
		},
		{
			name: "four tool arg fragments start args end",
			run: func(m *StreamMapper) []any {
				var got []any
				for _, fragment := range []string{"{", `"q"`, ":", "1}"} {
					got = append(got, m.Map(types.ToolArgsDelta{
						CallID: "c1",
						Name:   "search",
						Delta:  fragment,
					}, types.EventMeta{})...)
				}
				got = append(got, m.Map(types.ToolStarted{
					Call: types.ToolUse{ID: "c1", Name: "search"},
				}, types.EventMeta{})...)
				return got
			},
			want: []any{
				ToolCallStart{Type: TypeToolCallStart, ToolCallID: "c1", ToolCallName: "search"},
				ToolCallArgs{Type: TypeToolCallArgs, ToolCallID: "c1", Delta: "{"},
				ToolCallArgs{Type: TypeToolCallArgs, ToolCallID: "c1", Delta: `"q"`},
				ToolCallArgs{Type: TypeToolCallArgs, ToolCallID: "c1", Delta: ":"},
				ToolCallArgs{Type: TypeToolCallArgs, ToolCallID: "c1", Delta: "1}"},
				ToolCallEnd{Type: TypeToolCallEnd, ToolCallID: "c1"},
			},
		},
		{
			name: "tool finished carries text result",
			run: func(m *StreamMapper) []any {
				return m.Map(types.ToolFinished{
					Result: types.ToolResult{
						ID:      "c1",
						Content: []types.Block{types.Text{Text: "ok"}},
					},
				}, types.EventMeta{})
			},
			want: []any{
				ToolCallResult{Type: TypeToolCallResult, MessageID: "c1", ToolCallID: "c1", Content: "ok", Role: "tool"},
			},
		},
		{
			name: "tool finished without text marshals content",
			run: func(m *StreamMapper) []any {
				return m.Map(types.ToolFinished{
					Result: types.ToolResult{ID: "c2"},
				}, types.EventMeta{})
			},
			want: []any{
				ToolCallResult{Type: TypeToolCallResult, MessageID: "c2", ToolCallID: "c2", Content: "null", Role: "tool"},
			},
		},
		{
			name: "subagent bracket with two children",
			run: func(m *StreamMapper) []any {
				var got []any
				got = append(got, m.Map(types.TextDelta{MessageID: "m1", Delta: "one"},
					types.EventMeta{ChildRunID: "child-a"})...)
				got = append(got, m.Map(types.TextDelta{MessageID: "m1", Delta: "two"},
					types.EventMeta{ChildRunID: "child-b"})...)
				got = append(got, m.Close()...)
				return got
			},
			want: []any{
				SubagentStarted{Type: TypeSubagentStarted, SubagentRunID: "child-a"},
				TextMessageStart{Type: TypeTextMessageStart, MessageID: "m1", Role: "assistant"},
				TextMessageContent{Type: TypeTextMessageContent, MessageID: "m1", Delta: "one"},
				SubagentFinished{Type: TypeSubagentFinished, SubagentRunID: "child-a"},
				SubagentStarted{Type: TypeSubagentStarted, SubagentRunID: "child-b"},
				TextMessageContent{Type: TypeTextMessageContent, MessageID: "m1", Delta: "two"},
				TextMessageEnd{Type: TypeTextMessageEnd, MessageID: "m1"},
				SubagentFinished{Type: TypeSubagentFinished, SubagentRunID: "child-b"},
			},
		},
		{
			name: "terminal error maps code and title",
			run: func(m *StreamMapper) []any {
				return m.Map(types.TerminalError{
					Problem: types.Problem{
						Code:  types.CodeInternal,
						Title: "internal failure",
					},
				}, types.EventMeta{})
			},
			want: []any{
				RunError{Type: TypeRunError, Code: "gohan.internal", Message: "internal failure"},
			},
		},
		{
			name: "done carries result and metadata",
			run: func(m *StreamMapper) []any {
				usage := types.Usage{InputTokens: 10, OutputTokens: 5}
				return m.Map(types.Done{
					Reason: types.StopCompleted,
					Usage:  usage,
					Cost:   1.5,
					Result: json.RawMessage(`{"text":"hi"}`),
				}, types.EventMeta{})
			},
			want: []any{
				RunFinished{
					Type:     TypeRunFinished,
					ThreadID: "t1",
					RunID:    "r1",
					Outcome:  "success",
					Result:   json.RawMessage(`{"text":"hi"}`),
					Metadata: map[string]any{
						"usage":       types.Usage{InputTokens: 10, OutputTokens: 5},
						"cost":        1.5,
						"stop_reason": "completed",
					},
				},
			},
		},
		{
			name: "close drains open messages and subagent",
			run: func(m *StreamMapper) []any {
				var got []any
				got = append(got, m.Map(types.TextDelta{MessageID: "b-msg", Delta: "x"}, types.EventMeta{})...)
				got = append(got, m.Map(types.ReasoningDelta{MessageID: "a-msg", Delta: "y"}, types.EventMeta{})...)
				got = append(got, m.Map(types.TextDelta{MessageID: "c-msg", Delta: "z"},
					types.EventMeta{ChildRunID: "child-1"})...)
				got = append(got, m.Close()...)
				return got
			},
			want: []any{
				TextMessageStart{Type: TypeTextMessageStart, MessageID: "b-msg", Role: "assistant"},
				TextMessageContent{Type: TypeTextMessageContent, MessageID: "b-msg", Delta: "x"},
				ReasoningMessageStart{Type: TypeReasoningMessageStart, MessageID: "a-msg", Role: "reasoning"},
				ReasoningMessageContent{Type: TypeReasoningMessageContent, MessageID: "a-msg", Delta: "y"},
				SubagentStarted{Type: TypeSubagentStarted, SubagentRunID: "child-1"},
				TextMessageStart{Type: TypeTextMessageStart, MessageID: "c-msg", Role: "assistant"},
				TextMessageContent{Type: TypeTextMessageContent, MessageID: "c-msg", Delta: "z"},
				ReasoningMessageEnd{Type: TypeReasoningMessageEnd, MessageID: "a-msg"},
				TextMessageEnd{Type: TypeTextMessageEnd, MessageID: "b-msg"},
				TextMessageEnd{Type: TypeTextMessageEnd, MessageID: "c-msg"},
				SubagentFinished{Type: TypeSubagentFinished, SubagentRunID: "child-1"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewStreamMapper("t1", "r1", "p1")
			got := tt.run(m)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("mapping mismatch\n got: %#v\nwant: %#v", got, tt.want)
			}
		})
	}
}

func TestRunFinishedStopReason(t *testing.T) {
	t.Run("agui.run-finished-carries-stop-reason", func(t *testing.T) {
		m := NewStreamMapper("t1", "r1", "")
		got := m.Map(types.Done{
			Reason: types.StopLimit,
			Usage:  types.Usage{InputTokens: 10, OutputTokens: 5},
			Cost:   1.5,
		}, types.EventMeta{})
		if len(got) != 1 {
			t.Fatalf("expected one event, got %d", len(got))
		}
		finished, ok := got[0].(RunFinished)
		if !ok {
			t.Fatalf("expected RunFinished, got %T", got[0])
		}
		if finished.Metadata["stop_reason"] != "limit" {
			t.Fatalf("stop_reason = %v, want limit", finished.Metadata["stop_reason"])
		}
		usage, ok := finished.Metadata["usage"].(types.Usage)
		if !ok || !reflect.DeepEqual(usage, types.Usage{InputTokens: 10, OutputTokens: 5}) {
			t.Fatalf("usage = %v, want %v", finished.Metadata["usage"], types.Usage{InputTokens: 10, OutputTokens: 5})
		}
		if finished.Metadata["cost"] != 1.5 {
			t.Fatalf("cost = %v, want 1.5", finished.Metadata["cost"])
		}
	})
}

func TestMapStateDeltaWire(t *testing.T) {
	m := NewStreamMapper("t1", "r1", "")
	got := m.Map(types.StateChanged{
		Patch: []types.PatchOp{
			{Op: "replace", Path: "/count"},
			{Op: "add", Path: "/note"},
			{Op: "remove", Path: "/gone"},
			{Op: "replace", Path: "/title", Value: 7},
		},
	}, types.EventMeta{})
	if len(got) != 1 {
		t.Fatalf("expected one event, got %d", len(got))
	}
	delta, ok := got[0].(StateDelta)
	if !ok {
		t.Fatalf("expected StateDelta, got %T", got[0])
	}
	b, err := Encode(delta)
	if err != nil {
		t.Fatalf("Encode(StateDelta): %v", err)
	}
	want := `{"type":"STATE_DELTA","delta":[{"op":"replace","path":"/count","value":null},{"op":"add","path":"/note","value":null},{"op":"remove","path":"/gone"},{"op":"replace","path":"/title","value":7}]}`
	if string(b) != want {
		t.Fatalf("Encode(StateDelta)\ngot:  %s\nwant: %s", b, want)
	}
}
