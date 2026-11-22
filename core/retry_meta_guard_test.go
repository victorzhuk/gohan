package gohan

import (
	"encoding/json/jsontext"
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/types"
)

func TestRetryMetaGuard(t *testing.T) {
	t.Run("future-retry-meta-rejected", func(t *testing.T) {
		msgs := []types.Message{
			{ID: assistantID(1), Role: types.RoleAssistant, Meta: map[string]any{metaRetry: retryRecord{
				Version:   retryRecordVersion + 1,
				RunID:     "r-1",
				Turn:      1,
				Truncated: 1,
				MaxTokens: 8192,
			}}},
		}
		m := &scriptTurns{turns: [][]types.ModelChunk{{turnTextChunk("done")}}}
		cfg := turnConfig{model: m.model(), assemble: turnAssemble(nil), maxTurns: 6, maxTokens: 4096}
		env := &turnEnv{c: cfg, msgs: msgs}
		_, _, _, err := modelEffect(withTurnEnv(runInfoCtx(), env), runtime.State{Turn: 1})
		if !errors.Is(err, types.ErrCheckpointIncompatible) {
			t.Fatalf("model seed over retry meta version %d: err = %v, want ErrCheckpointIncompatible", retryRecordVersion+1, err)
		}
		if len(m.reqs) != 0 {
			t.Fatalf("model calls = %d, want the seed refused before any call", len(m.reqs))
		}
	})

	t.Run("bad-backend-not-masked-by-meta", func(t *testing.T) {
		backend := mustEncodeBackend(t, nativeBackend{
			Phase:  "model",
			Driver: &nativeProgress{Version: nativeProgressVersion + 1, ToolCalls: 1},
		})
		msgs := []types.Message{
			{ID: assistantID(1), Role: types.RoleAssistant, Meta: map[string]any{metaRetry: retryRecord{
				Version:   retryRecordVersion,
				RunID:     "r-1",
				Turn:      1,
				Truncated: 1,
				MaxTokens: 8192,
			}}},
		}
		m := &scriptTurns{turns: [][]types.ModelChunk{{turnTextChunk("done")}}}
		cfg := turnConfig{model: m.model(), assemble: turnAssemble(nil), maxTurns: 6, maxTokens: 4096}
		env := &turnEnv{c: cfg, msgs: msgs}
		_, _, _, err := modelEffect(withTurnEnv(runInfoCtx(), env), runtime.State{Turn: 1, Backend: backend})
		if !errors.Is(err, types.ErrCheckpointIncompatible) {
			t.Fatalf("model seed over driver record version %d: err = %v, want ErrCheckpointIncompatible", nativeProgressVersion+1, err)
		}
		if len(m.reqs) != 0 {
			t.Fatalf("model calls = %d, want the bad backend refused before any call", len(m.reqs))
		}
	})

	t.Run("durable-turn-discards-any-response", func(t *testing.T) {
		tool := &echoTool{}
		retryTurn := truncatedTurn(
			types.ToolUse{ID: "c1", Name: "echo", Args: jsontext.Value(`{}`)},
			types.ToolResult{ID: "c1", Content: []types.Block{types.Text{Text: "truncated"}}, Outcome: types.Failed},
			1,
		)
		retryTurn.Meta = map[string]any{metaRetry: retryRecord{
			Version:   retryRecordVersion,
			RunID:     "r-1",
			Turn:      1,
			Truncated: 1,
			MaxTokens: 8192,
		}}
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), {Finish: types.FinishToolUse}},
			{turnTextChunk("done")},
		}}
		cfg := turnConfig{
			model:     m.model(),
			assemble:  turnAssemble(nil),
			tools:     turnToolset(tool),
			maxTurns:  6,
			maxTokens: 4096,
		}
		app := &recAppender{}
		evs, err := newNativeDrive(cfg, []types.Message{
			{ID: "m-0", Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}},
			retryTurn,
		}).withAppender(app).drive(runInfoCtx())
		if err != nil {
			t.Fatalf("drive: %v", err)
		}
		if done, ok := evs[len(evs)-1].(types.Done); !ok || done.Reason != types.StopCompleted {
			t.Fatalf("last event %v, want Done completed", evs[len(evs)-1])
		}
		if len(m.reqs) != 2 {
			t.Fatalf("model calls = %d, want the discarded turn-one response followed by the turn-two request", len(m.reqs))
		}
		if tool.ran != 0 {
			t.Fatalf("re-issued call ran %d times, want the response discarded", tool.ran)
		}
		if len(app.msgs) != 1 {
			t.Fatalf("appended %d records (%+v), want only the turn-two assistant message", len(app.msgs), app.msgs)
		}
		if app.msgs[0].Role != types.RoleAssistant {
			t.Fatalf("appended role %v, want the turn-two assistant reply", app.msgs[0].Role)
		}
		uses, results := blockCounts(m.reqs[1].Messages)
		if uses["c1"] != 1 || results["c1"] != 1 {
			t.Fatalf("turn-two request carries call c1 %d times and result c1 %d times, want the durable turn exactly once", uses["c1"], results["c1"])
		}
	})
}
