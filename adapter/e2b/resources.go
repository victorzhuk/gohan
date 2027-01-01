package e2b

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/victorzhuk/gohan/core/types"
)

const sandboxRefPrefix = "gohan-e2b-sandbox:v1:"

// ErrUnknownRef reports a workspace ref the adapter does not own.
var ErrUnknownRef = errors.New("gohan/e2b: unknown workspace ref")

// Enumerate lists the durable running and paused sandboxes this adapter
// created, following the list cursor to exhaustion and filtering rows
// on the adapter marker. Snapshots are never listed.
const maxEnumeratePages = 1000

func (s *Sandbox) Enumerate(ctx context.Context) ([]types.WorkspaceRef, error) {
	var refs []types.WorkspaceRef
	for _, state := range []string{"running", "paused"} {
		token := ""
		seen := map[string]struct{}{}
		for page := 0; ; page++ {
			if page >= maxEnumeratePages {
				return nil, fmt.Errorf("gohan/e2b: enumerate sandboxes: pagination exceeded %d pages", maxEnumeratePages)
			}
			result, err := s.c.list(ctx, state, token)
			if err != nil {
				return nil, fmt.Errorf("gohan/e2b: enumerate sandboxes: %w", err)
			}
			for _, row := range result.Sandboxes {
				if row.Metadata[metadataAdapterKey] != metadataAdapterValue {
					continue
				}
				refs = append(refs, types.WorkspaceRef(sandboxRefPrefix+row.SandboxID))
			}
			if result.NextToken == "" {
				break
			}
			if _, ok := seen[result.NextToken]; ok {
				return nil, fmt.Errorf("gohan/e2b: enumerate sandboxes: pagination loop at token %q", result.NextToken)
			}
			seen[result.NextToken] = struct{}{}
			token = result.NextToken
		}
	}
	return refs, nil
}

// CloseByRef kills the sandbox behind a prefixed identity and tolerates
// an already-killed one. Snapshots are never deleted.
func (s *Sandbox) CloseByRef(ctx context.Context, ref types.WorkspaceRef) error {
	id, ok := strings.CutPrefix(string(ref), sandboxRefPrefix)
	if !ok {
		return fmt.Errorf("gohan/e2b: %w: %q", ErrUnknownRef, ref)
	}
	if err := s.c.kill(ctx, id); err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("gohan/e2b: close by ref %q: %w", ref, err)
	}
	return nil
}
