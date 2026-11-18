package agui

import (
	"context"
	"encoding/json"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// guardClientState runs one client-supplied state through the StageInput
// guard. A nil guard passes; a block returns a *types.GuardBlockedError.
func guardClientState(ctx context.Context, g guards.Guard, state json.RawMessage) error {
	if g == nil || len(state) == 0 {
		return nil
	}
	d, err := gohan.ConsultGuard(ctx, g, guards.GuardInput{
		Stage:  types.StageInput,
		Blocks: []types.Block{types.Text{Text: string(state)}},
	})
	if err != nil {
		return err
	}
	if d.Value.Action == guards.Block {
		return &types.GuardBlockedError{Stage: types.StageInput, Reason: d.Value.Reason}
	}
	return nil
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
