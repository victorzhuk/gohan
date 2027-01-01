package main

import (
	"context"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func collectEvents(t *testing.T, input string) []types.Event {
	t.Helper()
	evs, err := Run(context.Background(), input)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return evs
}

func TestQuickstartOffline(t *testing.T) {
	t.Run("native turn with memory stores", func(t *testing.T) {
		evs := collectEvents(t, "Say hello.")
		if len(evs) != 4 {
			t.Fatalf("got %d events (%v), want 4: two deltas, one assistant message, one Done", len(evs), evs)
		}
		var deltas []string
		var am types.AssistantMessage
		done := false
		for _, ev := range evs {
			switch e := ev.(type) {
			case types.TextDelta:
				deltas = append(deltas, e.Delta)
			case types.AssistantMessage:
				if am.Message.Blocks != nil {
					t.Fatalf("second assistant message %v in one send", e.Message)
				}
				am = e
			case types.Done:
				if done {
					t.Fatal("second Done event in one send")
				}
				done = true
			}
		}
		if got := strings.Join(deltas, ""); got != "Hello, quickstart!" {
			t.Fatalf("streamed %q, want %q", got, "Hello, quickstart!")
		}
		if len(am.Message.Blocks) != 1 {
			t.Fatalf("assistant message %v, want one block", am.Message)
		}
		tb, ok := am.Message.Blocks[0].(types.Text)
		if !ok || tb.Text != "Hello, quickstart!" {
			t.Fatalf("assistant block %v, want Text %q", am.Message.Blocks[0], "Hello, quickstart!")
		}
		if !done {
			t.Fatal("no types.Done event")
		}
	})

	t.Run("scripted model receives session history", func(t *testing.T) {
		m := &scriptedModel{chunks: []types.ModelChunk{{Kind: types.DeltaText, Delta: "ok"}}}
		req, err := assemble(context.Background(), types.AssembleInput{
			History: []types.Message{{Role: types.RoleUser}},
		})
		if err != nil {
			t.Fatalf("assemble: %v", err)
		}
		for _, err := range m.Generate(context.Background(), req) {
			if err != nil {
				t.Fatalf("generate: %v", err)
			}
		}
		if len(m.req.Messages) != 1 || m.req.Messages[0].Role != types.RoleUser {
			t.Fatalf("model request %+v, want the assembled history", m.req.Messages)
		}
	})

	t.Run("governed send appends the user and assistant messages", func(t *testing.T) {
		_, sessions, err := runWithLog(context.Background(), "Say hello.")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		ctx := types.WithPrincipal(context.Background(), types.Principal{
			Tenant:  "local",
			Subject: "reader",
			Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite},
		})
		hist, err := sessions.Load(ctx, "quickstart")
		if err != nil {
			t.Fatalf("load session: %v", err)
		}
		if len(hist.Messages) != 2 {
			t.Fatalf("session history %+v, want the user message and the assistant reply", hist.Messages)
		}
		if hist.Messages[0].Role != types.RoleUser {
			t.Fatalf("first message %+v, want the user message", hist.Messages[0])
		}
		ub, ok := hist.Messages[0].Blocks[0].(types.Text)
		if !ok || ub.Text != "Say hello." {
			t.Fatalf("persisted block %v, want Text %q", hist.Messages[0].Blocks[0], "Say hello.")
		}
		if hist.Messages[1].Role != types.RoleAssistant {
			t.Fatalf("second message %+v, want the assistant reply", hist.Messages[1])
		}
		ab, ok := hist.Messages[1].Blocks[0].(types.Text)
		if !ok || ab.Text != "Hello, quickstart!" {
			t.Fatalf("persisted reply %v, want Text %q", hist.Messages[1].Blocks[0], "Hello, quickstart!")
		}
	})
}
