package gohan

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// reserveErrJournal refuses every reservation, emulating a journal store
// the drive cannot pin a model step in.
type reserveErrJournal struct {
	*stores.MemoryJournal
}

func (j reserveErrJournal) Reserve(context.Context, types.CallKey, string, stores.Fingerprint, json.RawMessage) (stores.Entry, bool, error) {
	return stores.Entry{}, false, errors.New("journal unavailable")
}

func chatSpans(tel *fakeTelemetry) []*spanRec {
	var chats []*spanRec
	for _, s := range tel.spans {
		if s.name == SpanChat {
			chats = append(chats, s)
		}
	}
	return chats
}

// assertClosedChats checks the drive's chat spans: one per count, each
// ended exactly once under the run span, with the run span ended once too.
func assertClosedChats(t *testing.T, tel *fakeTelemetry, want int) {
	t.Helper()
	chats := chatSpans(tel)
	if len(chats) != want {
		t.Fatalf("chat spans = %d, want %d in %v", len(chats), want, tel.spanNames())
	}
	for i, c := range chats {
		if c.ends != 1 {
			t.Fatalf("chat span %d ends = %d, want 1", i, c.ends)
		}
		if c.parent != SpanRun {
			t.Fatalf("chat span %d parent = %q, want %q", i, c.parent, SpanRun)
		}
	}
	run := tel.span(t, SpanRun)
	if run.ends != 1 {
		t.Fatalf("run span ends = %d, want 1", run.ends)
	}
}

// assertRetriedChats checks two attempts: the first chat span closes
// before the second opens, both under the one run span.
func assertRetriedChats(t *testing.T, tel *fakeTelemetry) {
	t.Helper()
	chats := chatSpans(tel)
	if len(chats) != 2 {
		t.Fatalf("chat spans = %d, want 2 in %v", len(chats), tel.spanNames())
	}
	for i, c := range chats {
		if c.ends != 1 {
			t.Fatalf("chat span %d ends = %d, want 1", i, c.ends)
		}
		if c.parent != SpanRun {
			t.Fatalf("chat span %d parent = %q, want %q", i, c.parent, SpanRun)
		}
	}
	if chats[0].closed >= chats[1].opened {
		t.Fatalf("attempt order broken: first closed at %d, second opened at %d", chats[0].closed, chats[1].opened)
	}
	run := tel.span(t, SpanRun)
	if run.ends != 1 {
		t.Fatalf("run span ends = %d, want 1", run.ends)
	}
}

func driveWithTelemetry(t *testing.T, cfg turnConfig, history []types.Message, tel *fakeTelemetry) ([]types.Event, error) {
	t.Helper()
	lc := NewLifecycle(WithLifecycleTelemetry(tel))
	return newNativeDrive(cfg, history).withLifecycle(lc).drive(withTelemetry(runInfoCtx(), tel))
}

func TestTelemetryChatSpanLifecycle(t *testing.T) {
	t.Run("telemetry.chat-span-closes-on-error", func(t *testing.T) {
		t.Run("journal-reserve-failure", func(t *testing.T) {
			tel := &fakeTelemetry{}
			m := &scriptTurns{turns: [][]types.ModelChunk{{turnTextChunk("hi")}}}
			cfg := turnConfig{
				model:        m.model(),
				assemble:     turnAssemble(nil),
				maxTurns:     4,
				journal:      reserveErrJournal{MemoryJournal: stores.NewMemoryJournal()},
				modelJournal: true,
			}
			_, err := driveWithTelemetry(t, cfg, nil, tel)
			if err == nil {
				t.Fatal("drive err = nil, want the reserve failure")
			}
			if m.n != 0 {
				t.Fatalf("model calls = %d, want 0", m.n)
			}
			assertClosedChats(t, tel, 1)
		})

		t.Run("completed-step-replay", func(t *testing.T) {
			tel := &fakeTelemetry{}
			base := turnConfig{
				assemble:     turnAssemble(nil),
				maxTurns:     4,
				journal:      stores.NewMemoryJournal(),
				modelJournal: true,
			}
			first := &scriptTurns{turns: [][]types.ModelChunk{{turnTextChunk("recorded")}}}
			cfg := base
			cfg.model = first.model()
			if _, err := driveWithTelemetry(t, cfg, nil, tel); err != nil {
				t.Fatalf("first drive: %v", err)
			}
			if first.n != 1 {
				t.Fatalf("first drive model calls = %d, want 1", first.n)
			}
			assertClosedChats(t, tel, 1)
			second := &scriptTurns{turns: [][]types.ModelChunk{{turnTextChunk("fresh")}}}
			cfg = base
			cfg.model = second.model()
			if _, err := driveWithTelemetry(t, cfg, nil, tel); err != nil {
				t.Fatalf("second drive: %v", err)
			}
			if second.n != 0 {
				t.Fatalf("second drive model calls = %d, want 0, the journal replays the step", second.n)
			}
			assertClosedChats(t, tel, 2)
		})

		t.Run("reconciliation-refusal", func(t *testing.T) {
			tel := &fakeTelemetry{}
			m := &scriptTurns{turns: [][]types.ModelChunk{{turnTextChunk("hi")}}}
			cfg := turnConfig{
				model:    m.model(),
				assemble: turnAssemble(nil),
				maxTurns: 4,
			}
			history := []types.Message{{
				ID:     "m-1",
				Role:   types.RoleAssistant,
				Blocks: []types.Block{types.Text{Text: "summary"}},
				Meta:   map[string]any{stores.MetadataPayloadKey: "not-a-publication"},
			}}
			_, err := driveWithTelemetry(t, cfg, history, tel)
			if err == nil {
				t.Fatal("drive err = nil, want the reconciliation refusal")
			}
			if m.n != 0 {
				t.Fatalf("model calls = %d, want 0", m.n)
			}
			assertClosedChats(t, tel, 1)
		})
	})

	t.Run("telemetry.chat-span-closes-on-every-outcome", func(t *testing.T) {
		t.Run("success", func(t *testing.T) {
			tel := &fakeTelemetry{}
			m := &scriptTurns{turns: [][]types.ModelChunk{{turnTextChunk("done")}}}
			cfg := turnConfig{model: m.model(), assemble: turnAssemble(nil), maxTurns: 4}
			if _, err := driveWithTelemetry(t, cfg, nil, tel); err != nil {
				t.Fatalf("drive: %v", err)
			}
			assertClosedChats(t, tel, 1)
		})

		t.Run("provider-error", func(t *testing.T) {
			tel := &fakeTelemetry{}
			boom := &types.ModelError{Class: types.ClassPermanent, Provider: "p", Err: errors.New("provider down")}
			m := &scriptedOverflowModel{
				turns: [][]types.ModelChunk{{turnTextChunk("done")}},
				errs:  map[int]error{0: boom},
			}
			cfg := turnConfig{model: m.model(), assemble: turnAssemble(nil), maxTurns: 4}
			_, err := driveWithTelemetry(t, cfg, nil, tel)
			if err == nil {
				t.Fatal("drive err = nil, want the provider error")
			}
			var me *types.ModelError
			if !errors.As(err, &me) || me.Class != types.ClassPermanent {
				t.Fatalf("err = %v, want the ClassPermanent model error", err)
			}
			assertClosedChats(t, tel, 1)
		})

		t.Run("context-cancellation", func(t *testing.T) {
			tel := &fakeTelemetry{}
			ctx, cancel := context.WithCancel(runInfoCtx())
			defer cancel()
			model := func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					cancel()
					yield(types.ModelChunk{}, context.Canceled)
				}
			}
			cfg := turnConfig{model: model, assemble: turnAssemble(nil), maxTurns: 4}
			_, err := newNativeDrive(cfg, nil).withLifecycle(NewLifecycle(WithLifecycleTelemetry(tel))).drive(withTelemetry(ctx, tel))
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want the run cancellation", err)
			}
			assertClosedChats(t, tel, 1)
		})

		t.Run("overflow-then-success", func(t *testing.T) {
			ctx := stageContext(context.Background())
			m := &scriptedOverflowModel{
				turns: [][]types.ModelChunk{{turnTextChunk("ignored")}, {turnTextChunk("ok")}},
				errs: map[int]error{
					0: &types.ModelError{Class: types.ClassContextOverflow, Provider: "overflow-test", Err: errors.New("prompt too long")},
				},
			}
			cfg, msgs, _, _ := overflowStageConfig(t, ctx, m.model())
			tel := &fakeTelemetry{}
			if _, err := newNativeDrive(cfg, msgs).withLifecycle(NewLifecycle(WithLifecycleTelemetry(tel))).drive(withTelemetry(ctx, tel)); err != nil {
				t.Fatalf("drive: %v", err)
			}
			assertRetriedChats(t, tel)
		})

		t.Run("overflow-twice", func(t *testing.T) {
			ctx := stageContext(context.Background())
			m := &scriptedOverflowModel{
				turns: [][]types.ModelChunk{{turnTextChunk("ok")}},
				errs: map[int]error{
					0: &types.ModelError{Class: types.ClassContextOverflow, Provider: "overflow-test", Err: errors.New("prompt too long")},
					1: &types.ModelError{Class: types.ClassContextOverflow, Provider: "overflow-test", Err: errors.New("prompt too long")},
				},
			}
			cfg, msgs, _, _ := overflowStageConfig(t, ctx, m.model())
			tel := &fakeTelemetry{}
			_, err := newNativeDrive(cfg, msgs).withLifecycle(NewLifecycle(WithLifecycleTelemetry(tel))).drive(withTelemetry(ctx, tel))
			if err == nil {
				t.Fatal("drive err = nil, want the second overflow to fail the turn")
			}
			var me *types.ModelError
			if !errors.As(err, &me) || me.Class != types.ClassPermanent {
				t.Fatalf("err = %v, want a ClassPermanent model error after two attempts", err)
			}
			assertRetriedChats(t, tel)
		})
	})
}
