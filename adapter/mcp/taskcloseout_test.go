package mcp

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

type finishFailingRuns struct {
	stores.Runs
	finishErr error
}

func (f finishFailingRuns) Finish(ctx context.Context, l stores.Lease, state stores.RunState, uncertain []types.CallKey, resultRef string) error {
	return f.finishErr
}

type logCapture struct {
	mu      sync.Mutex
	records []slog.Record
}

func (c *logCapture) Enabled(context.Context, slog.Level) bool { return true }

func (c *logCapture) Handle(_ context.Context, r slog.Record) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = append(c.records, r.Clone())
	return nil
}

func (c *logCapture) WithAttrs([]slog.Attr) slog.Handler { return c }

func (c *logCapture) WithGroup(string) slog.Handler { return c }

// find reports whether one record carries the message with attr key=val.
func (c *logCapture) find(msg, key, val string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.records {
		if r.Message != msg {
			continue
		}
		found := false
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == key && a.Value.String() == val {
				found = true
				return false
			}
			return true
		})
		if found {
			return true
		}
	}
	return false
}

func TestTaskCloseOutDeletesLeaseAndLogsFailedFinish(t *testing.T) {
	capture := &logCapture{}
	prev := slog.Default()
	slog.SetDefault(slog.New(capture))
	t.Cleanup(func() { slog.SetDefault(prev) })

	runs := finishFailingRuns{
		Runs:      stores.NewMemoryRuns(),
		finishErr: errors.New("store unavailable"),
	}
	impl := newTaskLauncher(runs, stores.NewMemoryEventLog())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ref, err := impl.launch(ctx, "flow.func", &types.SuspendError{
		Token:  types.ResumeToken("tok-close"),
		Reason: types.AwaitingExternal,
	})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}

	impl.mu.Lock()
	_, leased := impl.leases[ref.RunID]
	impl.mu.Unlock()
	if !leased {
		t.Fatal("launch recorded no lease")
	}

	impl.closeOut(errors.New("flow failed"), ref.RunID, "flow.func")

	impl.mu.Lock()
	_, leased = impl.leases[ref.RunID]
	impl.mu.Unlock()
	if leased {
		t.Fatal("closeOut left the lease in the map")
	}
	if !capture.find("mcp: task run not finished", "run", ref.RunID) {
		t.Fatal("failed finish not logged with the run id")
	}
}
