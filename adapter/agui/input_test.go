package agui

import (
	"encoding/json"
	"errors"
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

	t.Run("resume deliver carries payload", func(t *testing.T) {
		t.Parallel()

		payload := json.RawMessage(`{"answer":"go"}`)
		in := RunAgentInput{Resume: &ResumeInput{InterruptID: "i1", Action: "deliver", Payload: payload}}
		token, decision, ok, err := resumeDecision(in)
		if err != nil || !ok || token != types.ResumeToken("i1") {
			t.Fatalf("resumeDecision = %s, %+v, %v, %v; want i1, ok", token, decision, ok, err)
		}
		if string(decision.Data) != string(payload) || decision.Reason != "" || decision.Verdict != stores.VerdictApprove {
			t.Fatalf("decision = %+v, want Deliver(%s)", decision, payload)
		}
	})

	t.Run("resume approve rejects edit", func(t *testing.T) {
		t.Parallel()

		in := RunAgentInput{Resume: &ResumeInput{InterruptID: "i1", Action: "approve"}}
		token, decision, ok, err := resumeDecision(in)
		if err != nil || !ok || token != types.ResumeToken("i1") {
			t.Fatalf("resumeDecision = %s, %+v, %v, %v; want i1, ok", token, decision, ok, err)
		}
		if decision.Verdict != stores.VerdictApprove || len(decision.Args) != 0 || len(decision.Data) != 0 {
			t.Fatalf("decision = %+v, want Approve", decision)
		}
	})

	t.Run("resume reject maps cancelled", func(t *testing.T) {
		t.Parallel()

		in := RunAgentInput{Resume: &ResumeInput{InterruptID: "i1", Action: "reject"}}
		token, decision, ok, err := resumeDecision(in)
		if err != nil || !ok || token != types.ResumeToken("i1") {
			t.Fatalf("resumeDecision = %s, %+v, %v, %v; want i1, ok", token, decision, ok, err)
		}
		if decision.Verdict != stores.VerdictReject || decision.Reason != "cancelled" {
			t.Fatalf("decision = %+v, want Reject(cancelled)", decision)
		}
	})

	t.Run("resume edit carries arguments", func(t *testing.T) {
		t.Parallel()

		args := json.RawMessage(`{"q":"edited"}`)
		in := RunAgentInput{Resume: &ResumeInput{InterruptID: "i1", Action: "edit", Payload: args}}
		token, decision, ok, err := resumeDecision(in)
		if err != nil || !ok || token != types.ResumeToken("i1") {
			t.Fatalf("resumeDecision = %s, %+v, %v, %v; want i1, ok", token, decision, ok, err)
		}
		if decision.Verdict != stores.VerdictEdit || string(decision.Args) != string(args) {
			t.Fatalf("decision = %+v, want EditArgs(%s)", decision, args)
		}
	})

	t.Run("resume unknown action errors", func(t *testing.T) {
		t.Parallel()

		for _, action := range []string{"", "resolved", "cancelled", "unknown"} {
			in := RunAgentInput{Resume: &ResumeInput{InterruptID: "i1", Action: action, Payload: json.RawMessage(`{}`)}}
			if _, _, ok, err := resumeDecision(in); ok || !errors.Is(err, types.ErrInputInvalid) {
				t.Fatalf("resumeDecision(%q) ok=%v err=%v, want invalid input error", action, ok, err)
			}
		}
	})

	t.Run("resume malformed edit args errors", func(t *testing.T) {
		t.Parallel()

		for _, payload := range []json.RawMessage{nil, json.RawMessage(`{`), json.RawMessage(`"text"`), json.RawMessage(`[1]`)} {
			in := RunAgentInput{Resume: &ResumeInput{InterruptID: "i1", Action: "edit", Payload: payload}}
			if _, _, ok, err := resumeDecision(in); ok || !errors.Is(err, types.ErrInputInvalid) {
				t.Fatalf("resumeDecision edit %s ok=%v err=%v, want invalid input error", payload, ok, err)
			}
		}
	})

	t.Run("resume malformed deliver payload errors", func(t *testing.T) {
		t.Parallel()

		for _, payload := range []json.RawMessage{nil, json.RawMessage(`{`)} {
			in := RunAgentInput{Resume: &ResumeInput{InterruptID: "i1", Action: "deliver", Payload: payload}}
			if _, _, ok, err := resumeDecision(in); ok || !errors.Is(err, types.ErrInputInvalid) {
				t.Fatalf("resumeDecision deliver %s ok=%v err=%v, want invalid input error", payload, ok, err)
			}
		}
	})

	t.Run("resume absent reports false", func(t *testing.T) {
		t.Parallel()

		if token, decision, ok, err := resumeDecision(RunAgentInput{}); ok || err != nil || token != "" || !reflect.DeepEqual(decision, stores.ResumeInput{}) {
			t.Fatalf("resumeDecision = %s, %+v, %v, %v; want zero, false, nil", token, decision, ok, err)
		}
		empty := &ResumeInput{Action: "approve"}
		if token, _, ok, err := resumeDecision(RunAgentInput{Resume: empty}); ok || err != nil || token != "" {
			t.Fatalf("resumeDecision = %s, %v, %v; want empty token, false, nil", token, ok, err)
		}
	})

	t.Run("operation key prefixes thread length", func(t *testing.T) {
		t.Parallel()

		in := RunAgentInput{ThreadID: "t1", RunID: "r1"}
		if got := operationKey(in); got != "agui:2:t1:r1" {
			t.Fatalf("operationKey = %q, want agui:2:t1:r1", got)
		}
		a := operationKey(RunAgentInput{ThreadID: "a:b", RunID: "c"})
		b := operationKey(RunAgentInput{ThreadID: "a", RunID: "b:c"})
		if a == b {
			t.Fatalf("operationKey aliases distinct pairs: %q", a)
		}
	})
}
