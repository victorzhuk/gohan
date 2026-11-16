package e2b

import (
	"context"

	"github.com/victorzhuk/gohan/core/types"
)

// Snapshot captures the sandbox as a template ref. The source sandbox
// keeps running; the ref is usable in Open's template position.
func (w *workspace) Snapshot(ctx context.Context) (types.WorkspaceRef, error) {
	info, err := w.c.snapshot(ctx, w.id)
	if err != nil {
		return "", err
	}
	return types.WorkspaceRef(info.SnapshotID), nil
}
