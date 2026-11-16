package e2b

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"sync"

	"github.com/victorzhuk/gohan/core/types"
)

// errSpikePending marks the envd data-plane calls whose wire protocol
// is unknown until the live-provider spike.
var errSpikePending = errors.New("gohan/e2b: envd data plane is not established; blocked on the live-provider spike")

type workspace struct {
	c  *client
	id string

	mu   sync.Mutex
	env  map[string]string
	dead bool
}

func (w *workspace) Exec(ctx context.Context, req types.ExecRequest) (types.ExecResult, error) {
	return types.ExecResult{}, errSpikePending
}

func (w *workspace) Put(ctx context.Context, path string, r io.Reader) error {
	return errSpikePending
}

func (w *workspace) Get(ctx context.Context, path string) (io.ReadCloser, error) {
	return nil, errSpikePending
}

// SetEnv accumulates the environment under the mutex. The pending exec
// path consumes it; no provider call carries it yet.
func (w *workspace) SetEnv(ctx context.Context, env map[string]string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.env == nil {
		w.env = make(map[string]string, len(env))
	}
	maps.Copy(w.env, env)
	return nil
}

func (w *workspace) envSnapshot() map[string]string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make(map[string]string, len(w.env))
	maps.Copy(out, w.env)
	return out
}

func (w *workspace) Snapshot(ctx context.Context) (types.WorkspaceRef, error) {
	return "", errSpikePending
}

// Close kills the sandbox once. An already-killed sandbox is success.
// The network call happens outside the mutex.
func (w *workspace) Close(ctx context.Context) error {
	w.mu.Lock()
	if w.dead {
		w.mu.Unlock()
		return nil
	}
	w.dead = true
	w.mu.Unlock()

	if err := w.c.kill(ctx, w.id); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return fmt.Errorf("gohan/e2b: close sandbox: %w", err)
	}
	return nil
}

func (w *workspace) ResourceRef() types.WorkspaceRef {
	return types.WorkspaceRef(sandboxRefPrefix + w.id)
}
