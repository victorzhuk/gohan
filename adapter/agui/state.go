package agui

import (
	"context"
	"encoding/json"
	"fmt"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// guardClientState runs one client-supplied state through the StageInput
// guard and returns the state to persist. A nil guard passes; a block
// returns a *types.GuardBlockedError; a rewrite must carry valid JSON text.
func guardClientState(ctx context.Context, g guards.Guard, state json.RawMessage) (json.RawMessage, error) {
	if g == nil || len(state) == 0 {
		return state, nil
	}
	d, err := gohan.ConsultGuard(ctx, g, guards.GuardInput{
		Stage:  types.StageInput,
		Blocks: []types.Block{types.Text{Text: string(state)}},
	})
	if err != nil {
		return nil, err
	}
	if guards.Undecided(d) {
		d.Value.Action = guards.Block
		d.Value.Reason = "undecided guard verdict"
	}
	switch d.Value.Action {
	case guards.Block:
		return nil, &types.GuardBlockedError{Stage: types.StageInput, Reason: d.Value.Reason}
	case guards.Rewrite:
		for _, blk := range d.Value.Blocks {
			if _, ok := blk.(types.Text); !ok {
				return nil, fmt.Errorf("agui: guard rewrite returned %T, want text: %w", blk, types.ErrInputInvalid)
			}
		}
		text := concatText(d.Value.Blocks)
		if !json.Valid([]byte(text)) {
			return nil, fmt.Errorf("agui: guard rewrite is not valid JSON: %w", types.ErrInputInvalid)
		}
		return json.RawMessage(text), nil
	default:
		return state, nil
	}
}

// clientState reads the persisted shared state and its version.
func clientState(ctx context.Context, meta stores.SessionStateMeta, threadID string) (json.RawMessage, int64, error) {
	return meta.SharedStateMeta(ctx, threadID)
}

// replaceClientState writes the client state under the current version and
// returns the new version. An empty state is a no-op returning the current
// version.
func replaceClientState(ctx context.Context, meta stores.SessionStateMeta, threadID string, state json.RawMessage) (int64, error) {
	if meta == nil {
		return 0, nil
	}
	_, version, err := meta.SharedStateMeta(ctx, threadID)
	if err != nil {
		return 0, err
	}
	if len(state) == 0 {
		return version, nil
	}
	return meta.SetSharedStateMeta(ctx, threadID, version, state)
}
