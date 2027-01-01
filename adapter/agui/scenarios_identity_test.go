package agui

import (
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestScenarios(t *testing.T) {
	t.Run("agui.message-id-stable", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t,
			types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
			modelTurn{
				{Kind: types.DeltaText, Delta: "hi"},
				{Finish: types.FinishStop},
			},
		)
		frames := f.post(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r1",
			Messages: []Message{{ID: "u1", Role: RoleUser, Content: "hello"}},
		})
		requireFinished(t, frames)

		ctx := types.WithPrincipal(t.Context(), f.principal)
		run, err := f.runs.ByOperation(ctx, f.principal.Tenant, operationKey(RunAgentInput{ThreadID: "s1", RunID: "r1"}))
		if err != nil {
			t.Fatalf("runs.ByOperation: %v", err)
		}
		evs := readEvents(t, ctx, f.events, run.RunID)
		var assts []types.AssistantMessage
		for _, ev := range evs {
			if a, ok := ev.Payload.(types.AssistantMessage); ok {
				assts = append(assts, a)
			}
		}
		if len(assts) == 0 {
			t.Fatal("no AssistantMessage event recorded for the run")
		}
		hist, err := f.sessions.Load(ctx, "s1")
		if err != nil {
			t.Fatalf("sessions.Load: %v", err)
		}
		var stored []string
		for _, m := range hist.Messages {
			if m.Role == types.RoleAssistant {
				stored = append(stored, m.ID)
			}
		}
		if len(stored) != len(assts) {
			t.Fatalf("stored assistant messages = %d, want %d", len(stored), len(assts))
		}
		for i, a := range assts {
			if a.MessageID == "" {
				t.Fatalf("assistant message %d has empty MessageID", i)
			}
			if a.MessageID != a.Message.ID {
				t.Fatalf("assistant message %d ids drift: MessageID %q, Message.ID %q", i, a.MessageID, a.Message.ID)
			}
			if stored[i] != a.MessageID {
				t.Fatalf("assistant message %d: stored id = %q, want %q", i, stored[i], a.MessageID)
			}
		}

		conv, err := f.factory(nil)
		if err != nil {
			t.Fatalf("second pod conversation: %v", err)
		}
		if _, err := conv.ActiveRun(ctx, "s1"); !errors.Is(err, types.ErrRunNotActive) {
			t.Fatalf("second pod ActiveRun err = %v, want ErrRunNotActive", err)
		}
		hist2, err := f.sessions.Load(ctx, "s1")
		if err != nil {
			t.Fatalf("second pod sessions.Load: %v", err)
		}
		reloaded := 0
		for _, m := range hist2.Messages {
			if m.Role != types.RoleAssistant {
				continue
			}
			if m.ID != assts[reloaded].MessageID {
				t.Fatalf("reloaded assistant message %d id = %q, want %q", reloaded, m.ID, assts[reloaded].MessageID)
			}
			reloaded++
		}
		if reloaded != len(assts) {
			t.Fatalf("reloaded assistant messages = %d, want %d", reloaded, len(assts))
		}
	})

	t.Run("agui.reasoning-gated", func(t *testing.T) {
		t.Parallel()

		const reasoning = "hidden thoughts"
		f := newFixture(t,
			types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true, ReasoningVisible: false}},
			modelTurn{
				{Kind: types.DeltaReasoning, Delta: reasoning},
				{Kind: types.DeltaText, Delta: "answer"},
				{Finish: types.FinishStop},
			},
		)
		frames := f.post(t, RunAgentInput{
			ThreadID: "s2",
			RunID:    "r2",
			Messages: []Message{{ID: "u1", Role: RoleUser, Content: "think then answer"}},
		})
		requireFinished(t, frames)

		for _, fr := range frames {
			if fr.typ == TypeReasoningMessageContent {
				t.Fatalf("got %s frame %s, want gated reasoning", fr.typ, fr.data)
			}
		}
		enc := decodeFrames[ReasoningEncryptedValue](t, frames, TypeReasoningEncryptedValue)
		if len(enc) != 1 {
			t.Fatalf("REASONING_ENCRYPTED_VALUE frames = %d, want 1", len(enc))
		}
		encIdx, lastContent := -1, -1
		for i, fr := range frames {
			switch fr.typ {
			case TypeReasoningEncryptedValue:
				encIdx = i
			case TypeTextMessageContent:
				lastContent = i
			}
		}
		if lastContent == -1 {
			t.Fatal("no TEXT_MESSAGE_CONTENT frame in the stream")
		}
		if encIdx == -1 || encIdx < lastContent {
			t.Fatalf("REASONING_ENCRYPTED_VALUE at %d, want after last TEXT_MESSAGE_CONTENT at %d", encIdx, lastContent)
		}
		adjacent := (encIdx+1 < len(frames) && frames[encIdx+1].typ == TypeTextMessageEnd) ||
			(encIdx > 0 && frames[encIdx-1].typ == TypeTextMessageEnd)
		if !adjacent {
			t.Fatalf("REASONING_ENCRYPTED_VALUE not adjacent to TEXT_MESSAGE_END: prev %s, next %s", frames[encIdx-1].typ, frames[encIdx+1].typ)
		}
		if enc[0].EncryptedValue != reasoning {
			t.Fatalf("encryptedValue = %q, want %q", enc[0].EncryptedValue, reasoning)
		}

		ctx := types.WithPrincipal(t.Context(), f.principal)
		run, err := f.runs.ByOperation(ctx, f.principal.Tenant, operationKey(RunAgentInput{ThreadID: "s2", RunID: "r2"}))
		if err != nil {
			t.Fatalf("runs.ByOperation: %v", err)
		}
		evs := readEvents(t, ctx, f.events, run.RunID)
		asst := firstAssistantMessage(t, evs)
		got, ok := asst.Message.Meta["reasoning"].(string)
		if !ok {
			t.Fatalf("assistant message meta reasoning = %v, want string %q", asst.Message.Meta["reasoning"], reasoning)
		}
		if got != reasoning {
			t.Fatalf("meta reasoning = %q, want %q", got, reasoning)
		}
	})

	t.Run("agui.frontend-tool-effect", func(t *testing.T) {
		t.Parallel()

		ft, err := NewFrontendTool(Tool{Name: "lookup"})
		if err != nil {
			t.Fatalf("NewFrontendTool: %v", err)
		}
		spec := ft.Spec()
		if spec.Effect != types.ReadOnly {
			t.Fatalf("effect = %v, want ReadOnly", spec.Effect)
		}
		if spec.Trust != types.Untrusted {
			t.Fatalf("trust = %v, want Untrusted", spec.Trust)
		}
		if spec.Deferred {
			t.Fatal("deferred = true, want false")
		}
		if !spec.Capabilities.Exfil {
			t.Fatal("capabilities.exfil = false, want true")
		}
	})
}
