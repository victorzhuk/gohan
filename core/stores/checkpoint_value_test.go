package stores

import (
	"context"
	"testing"
	"time"
)

func TestCheckpointValueEquality(t *testing.T) {
	exp := time.Now().Add(24 * time.Hour)
	base := func() Checkpoint {
		return Checkpoint{
			RunID:     "run-eq",
			SessionID: "s-1",
			Flow:      string(FlowAgent),
			Backend:   "scripted",
			Data:      []byte(`{"k":1}`),
			ExpiresAt: exp,
		}
	}

	t.Run("nil and empty data compare equal", func(t *testing.T) {
		a, b := base(), base()
		a.Data = nil
		b.Data = []byte{}
		if !checkpointEqual(a, b) {
			t.Fatal("nil and empty Data must compare equal")
		}
	})

	t.Run("nil and empty scopes compare equal", func(t *testing.T) {
		a, b := base(), base()
		a.Originator.Scopes = nil
		b.Originator.Scopes = []string{}
		if !checkpointEqual(a, b) {
			t.Fatal("nil and empty Scopes must compare equal")
		}
	})

	t.Run("spec-built zero schema version equals decoded one", func(t *testing.T) {
		a, b := base(), base()
		a.SchemaVersion = 0
		b.SchemaVersion = CurrentSchemaVersion
		if !checkpointEqual(a, b) {
			t.Fatal("zero SchemaVersion must compare equal to the current version")
		}
	})

	t.Run("clearing data via UpdatePending succeeds", func(t *testing.T) {
		s := NewMemoryCheckpoints()
		tok, err := s.Put(context.Background(), base())
		if err != nil {
			t.Fatalf("Put: %v", err)
		}
		stored, err := s.Peek(context.Background(), tok)
		if err != nil {
			t.Fatalf("Peek: %v", err)
		}
		cleared := stored
		cleared.Data = nil
		if err := s.UpdatePending(context.Background(), tok, stored, cleared); err != nil {
			t.Fatalf("UpdatePending clearing Data: %v", err)
		}
	})
}

func TestCheckpointTokenSweep(t *testing.T) {
	t.Run("put and consume cycles leave a bounded live map", func(t *testing.T) {
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		s := NewMemoryCheckpoints(
			WithMemoryCheckpointClock(func() time.Time { return now }),
			WithMemoryCheckpointTTL(time.Hour),
		)
		ctx := context.Background()
		for range 8 {
			tok, err := s.Put(ctx, Checkpoint{RunID: "run-sweep", SessionID: "s-1", Backend: "b"})
			if err != nil {
				t.Fatalf("Put: %v", err)
			}
			if _, err := s.Consume(ctx, tok, ResumeInput{}); err != nil {
				t.Fatalf("Consume: %v", err)
			}
			now = now.Add(time.Hour + time.Minute)
		}
		// One more Put sweeps every expired token; only the new one stays.
		if _, err := s.Put(ctx, Checkpoint{RunID: "run-sweep", SessionID: "s-1", Backend: "b"}); err != nil {
			t.Fatalf("Put: %v", err)
		}
		if len(s.toks) != 1 {
			t.Fatalf("live tokens = %d, want 1 after the sweep", len(s.toks))
		}
		if len(s.byRun) != 1 {
			t.Fatalf("live run aliases = %d, want 1 after the sweep", len(s.byRun))
		}
	})
}
