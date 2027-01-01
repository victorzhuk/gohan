package agui

import (
	"strings"
	"testing"
)

func TestWire(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		event    any
		want     string
		wantSubs []string
	}{
		{
			name:  "run started",
			event: RunStarted{Type: TypeRunStarted, ThreadID: "t1", RunID: "r1"},
			want:  `{"type":"RUN_STARTED","threadId":"t1","runId":"r1"}`,
		},
		{
			name: "run finished with interrupt",
			event: RunFinished{
				Type:       TypeRunFinished,
				ThreadID:   "t1",
				RunID:      "r1",
				Outcome:    "interrupt",
				Interrupts: []Interrupt{{ID: "tok", Reason: "human_approval"}},
			},
			wantSubs: []string{
				`"outcome":"interrupt"`,
				`"interrupts":[{"id":"tok","reason":"human_approval"}]`,
			},
		},
		{
			name:  "tool call result",
			event: ToolCallResult{Type: TypeToolCallResult, MessageID: "m1", ToolCallID: "tc1", Content: "42"},
			want:  `{"type":"TOOL_CALL_RESULT","messageId":"m1","toolCallId":"tc1","content":"42"}`,
		},
		{
			name:  "state delta",
			event: StateDelta{Type: TypeStateDelta, Delta: []PatchOp{{Op: "replace", Path: "/a", Value: "x"}}},
			want:  `{"type":"STATE_DELTA","delta":[{"op":"replace","path":"/a","value":"x"}]}`,
		},
		{
			name:  "run error",
			event: RunError{Type: TypeRunError, Code: "gohan.session_forbidden", Message: "Session forbidden"},
			want:  `{"type":"RUN_ERROR","code":"gohan.session_forbidden","message":"Session forbidden"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			b, err := Encode(tt.event)
			if err != nil {
				t.Fatalf("Encode(%s): %v", tt.name, err)
			}
			if tt.want != "" && string(b) != tt.want {
				t.Fatalf("Encode(%s)\ngot:  %s\nwant: %s", tt.name, b, tt.want)
			}
			for _, sub := range tt.wantSubs {
				if !strings.Contains(string(b), sub) {
					t.Fatalf("Encode(%s) = %s, missing %q", tt.name, b, sub)
				}
			}
		})
	}

	const input = `{
		"threadId": "t1",
		"runId": "r2",
		"messages": [
			{"id": "m1", "role": "user", "content": "hi"},
			{"id": "m2", "role": "assistant", "toolCalls": [{"id": "tc1", "type": "function", "function": {"name": "get_weather", "arguments": "{\"city\":\"berlin\"}"}}]}
		],
		"tools": [{"name": "get_weather", "description": "Get weather", "parameters": {"type":"object"}}],
		"state": {"k":"v"},
		"resume": {"interruptId": "tok", "action": "deliver", "payload": {"answer":42}}
	}`
	got, err := DecodeRunAgentInput(strings.NewReader(input))
	if err != nil {
		t.Fatalf("DecodeRunAgentInput: %v", err)
	}
	if got.ThreadID != "t1" || got.RunID != "r2" {
		t.Fatalf("thread/run ids = %q/%q, want t1/r2", got.ThreadID, got.RunID)
	}
	if len(got.Messages) != 2 {
		t.Fatalf("len(messages) = %d, want 2", len(got.Messages))
	}
	m1, m2 := got.Messages[0], got.Messages[1]
	if m1.ID != "m1" || m1.Role != RoleUser || m1.Content != "hi" {
		t.Fatalf("messages[0] = %+v, want user message m1", m1)
	}
	if m2.ID != "m2" || m2.Role != RoleAssistant || len(m2.ToolCalls) != 1 {
		t.Fatalf("messages[1] = %+v, want assistant message with one tool call", m2)
	}
	tc := m2.ToolCalls[0]
	if tc.ID != "tc1" || tc.Type != "function" || tc.Function.Name != "get_weather" || tc.Function.Arguments != `{"city":"berlin"}` {
		t.Fatalf("tool call = %+v, want get_weather call tc1", tc)
	}
	if len(got.Tools) != 1 || got.Tools[0].Name != "get_weather" || got.Tools[0].Description != "Get weather" || string(got.Tools[0].Parameters) != `{"type":"object"}` {
		t.Fatalf("tools = %+v, want one get_weather tool", got.Tools)
	}
	if string(got.State) != `{"k":"v"}` {
		t.Fatalf("state = %s, want {\"k\":\"v\"}", got.State)
	}
	if got.Resume == nil {
		t.Fatal("resume = nil, want decoded resume input")
	}
	if got.Resume.InterruptID != "tok" || got.Resume.Action != "deliver" || string(got.Resume.Payload) != `{"answer":42}` {
		t.Fatalf("resume = %+v, want interrupt tok with deliver action", got.Resume)
	}
}
