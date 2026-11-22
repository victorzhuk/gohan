package gohan

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/types"
)

func TestRetryRestore(t *testing.T) {
	t.Run("retry-restore-prefers-newest-meta", func(t *testing.T) {
		backend := mustEncodeBackend(t, nativeBackend{
			Phase: "model",
			Driver: &nativeProgress{
				Version:   nativeProgressVersion,
				ToolCalls: 1,
				Retry:     &nativeRetry{Truncated: 1, Repaired: 0, MaxTokens: 8192},
			},
		})
		meta := retryRecord{
			Version:   retryRecordVersion,
			RunID:     "r-1",
			Turn:      1,
			Truncated: 1,
			Repaired:  1,
			MaxTokens: 8192,
		}
		msgs := []types.Message{
			{ID: assistantID(1), Role: types.RoleAssistant, Meta: map[string]any{metaRetry: meta}},
		}
		m := &scriptTurns{turns: [][]types.ModelChunk{{turnTextChunk("done")}}}
		cfg := turnConfig{model: m.model(), assemble: turnAssemble(nil), maxTurns: 6, maxTokens: 4096}
		env := &turnEnv{c: cfg, msgs: msgs}
		st := runtime.State{Turn: 1, Backend: backend}
		if _, _, _, err := modelEffect(withTurnEnv(runInfoCtx(), env), st); err != nil {
			t.Fatalf("model seed: %v", err)
		}
		if env.truncated != 1 || env.repaired != 1 {
			t.Fatalf("restored counters = truncated %d repaired %d, want the meta record's 1/1 over the backend's 1/0", env.truncated, env.repaired)
		}
		if got := m.reqs[0].Options.MaxTokens; got != 8192 {
			t.Fatalf("restored allowance %d, want the meta record's 8192", got)
		}

		// A run whose history carries no retry meta restores from the
		// backend record alone.
		backendOnly := mustEncodeBackend(t, nativeBackend{
			Phase: "model",
			Driver: &nativeProgress{
				Version:   nativeProgressVersion,
				ToolCalls: 1,
				Retry:     &nativeRetry{Truncated: 2, Repaired: 1, MaxTokens: 16384},
			},
		})
		m2 := &scriptTurns{turns: [][]types.ModelChunk{{turnTextChunk("done")}}}
		cfg2 := turnConfig{model: m2.model(), assemble: turnAssemble(nil), maxTurns: 6, maxTokens: 4096}
		env2 := &turnEnv{c: cfg2, msgs: []types.Message{
			{ID: "m-0", Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}},
		}}
		st2 := runtime.State{Turn: 1, Backend: backendOnly}
		if _, _, _, err := modelEffect(withTurnEnv(runInfoCtx(), env2), st2); err != nil {
			t.Fatalf("backend seed: %v", err)
		}
		if env2.truncated != 2 || env2.repaired != 1 {
			t.Fatalf("backend restored counters = truncated %d repaired %d, want 2/1", env2.truncated, env2.repaired)
		}
		if got := m2.reqs[0].Options.MaxTokens; got != 16384 {
			t.Fatalf("backend restored allowance %d, want 16384", got)
		}
	})

	t.Run("batch-admission-refuses-bad-record", func(t *testing.T) {
		v3 := mustEncodeBackend(t, nativeBackend{
			Phase:  "batch",
			Driver: &nativeProgress{Version: 3, ToolCalls: 2},
		})
		env := &turnEnv{
			turn:  1,
			calls: []types.ToolUse{{ID: "c1", Name: "echo", Args: jsontext.Value(`{}`)}},
		}
		st := runtime.State{Backend: v3}
		got, _, _, err := batchEffect(withTurnEnv(runInfoCtx(), env), st)
		if !errors.Is(err, types.ErrCheckpointIncompatible) {
			t.Fatalf("batch admission over version 3: err = %v, want ErrCheckpointIncompatible", err)
		}
		if !bytes.Equal(got.Backend, v3) {
			t.Fatalf("backend after refusal = %s, want the refused record left unwritten", got.Backend)
		}
	})
}
