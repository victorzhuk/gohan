package stores

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMemoryRunsStartIntegrity(t *testing.T) {
	t.Run("run id reuse on another session is refused", func(t *testing.T) {
		s := NewMemoryRuns()
		ctx := context.Background()
		lease, err := s.Start(ctx, Run{RunID: "run-dup", SessionID: "s-1"}, LeaseTTL)
		if err != nil {
			t.Fatalf("first Start: %v", err)
		}
		if err := s.Finish(ctx, lease, Finished, nil, ""); err != nil {
			t.Fatalf("Finish: %v", err)
		}
		if _, err := s.Start(ctx, Run{RunID: "run-dup", SessionID: "s-2"}, LeaseTTL); !errors.Is(err, ErrRunIDExists) {
			t.Fatalf("cross-session reuse err = %v, want ErrRunIDExists", err)
		}
		// The aliases still resolve to the original row.
		if _, err := s.ByID(ctx, "run-dup"); err != nil {
			t.Fatalf("ByID after the refused Start: %v", err)
		}
		// A restart on its own session refreshes the record in place.
		if _, err := s.Start(ctx, Run{RunID: "run-dup", SessionID: "s-1"}, LeaseTTL); err != nil {
			t.Fatalf("same-session restart: %v", err)
		}
	})

	t.Run("negative stale limit does not panic", func(t *testing.T) {
		s := NewMemoryRuns()
		if _, err := s.Stale(context.Background(), time.Minute, -1); err != nil {
			t.Fatalf("Stale with a negative limit: %v", err)
		}
	})

	t.Run("generation exhaustion is its own sentinel", func(t *testing.T) {
		s := NewMemoryRuns()
		s.generation = ^uint64(0)
		if _, err := s.nextGenerationLocked(); !errors.Is(err, ErrGenerationExhausted) {
			t.Fatalf("generation exhaustion err = %v, want ErrGenerationExhausted", err)
		}
	})
}
