package agui

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestInput(t *testing.T) {
	t.Parallel()

	t.Run("last user message", func(t *testing.T) {
		t.Parallel()

		in := RunAgentInput{Messages: []Message{
			{ID: "m1", Role: RoleUser, Content: "first"},
			{ID: "m2", Role: RoleAssistant, Content: "reply"},
			{ID: "m3", Role: RoleUser, Content: "second"},
		}}
		msg, ok := lastUserMessage(in)
		if !ok || msg.ID != "m3" {
			t.Fatalf("lastUserMessage = %+v, %v; want m3", msg, ok)
		}
		want := types.Message{
			ID:     "m3",
			Role:   types.RoleUser,
			Blocks: []types.Block{types.Text{Text: "second"}},
		}
		if got := coreUserMessage(msg); !reflect.DeepEqual(got, want) {
			t.Fatalf("coreUserMessage = %+v, want %+v", got, want)
		}
	})

	t.Run("no user message", func(t *testing.T) {
		t.Parallel()

		in := RunAgentInput{Messages: []Message{
			{ID: "m1", Role: RoleSystem, Content: "be brief"},
			{ID: "m2", Role: RoleAssistant, Content: "ok"},
		}}
		if msg, ok := lastUserMessage(in); ok {
			t.Fatalf("lastUserMessage = %+v, %v; want ok false", msg, ok)
		}
	})

	t.Run("resume resolved delivers payload", func(t *testing.T) {
		t.Parallel()

		payload := json.RawMessage(`{"answer":"go"}`)
		in := RunAgentInput{Resume: &ResumeInput{InterruptID: "i1", Status: "resolved", Payload: payload}}
		token, decision, ok := resumeDecision(in)
		if !ok || token != types.ResumeToken("i1") {
			t.Fatalf("resumeDecision = %s, %+v, %v; want i1, ok", token, decision, ok)
		}
		if string(decision.Data) != string(payload) || decision.Reason != "" {
			t.Fatalf("decision = %+v, want Deliver(%s)", decision, payload)
		}
	})

	t.Run("resume other status rejects", func(t *testing.T) {
		t.Parallel()

		for _, status := range []string{"", "rejected", "cancelled"} {
			in := RunAgentInput{Resume: &ResumeInput{InterruptID: "i1", Status: status, Payload: json.RawMessage(`{}`)}}
			token, decision, ok := resumeDecision(in)
			if !ok || token != types.ResumeToken("i1") {
				t.Fatalf("resumeDecision(%q) = %s, %+v, %v; want i1, ok", status, token, decision, ok)
			}
			if decision.Reason != "cancelled" || len(decision.Data) != 0 {
				t.Fatalf("resumeDecision(%q) decision = %+v, want Reject(cancelled)", status, decision)
			}
		}
	})

	t.Run("resume absent reports false", func(t *testing.T) {
		t.Parallel()

		if token, decision, ok := resumeDecision(RunAgentInput{}); ok || token != "" || !reflect.DeepEqual(decision, stores.ResumeInput{}) {
			t.Fatalf("resumeDecision = %s, %+v, %v; want zero, false", token, decision, ok)
		}
		empty := &ResumeInput{Status: "resolved"}
		if token, _, ok := resumeDecision(RunAgentInput{Resume: empty}); ok || token != "" {
			t.Fatalf("resumeDecision = %s, %v; want empty token, false", token, ok)
		}
	})

	t.Run("operation key", func(t *testing.T) {
		t.Parallel()

		in := RunAgentInput{ThreadID: "t1", RunID: "r1"}
		if got := operationKey(in); got != "agui:t1:r1" {
			t.Fatalf("operationKey = %q, want agui:t1:r1", got)
		}
	})
}
