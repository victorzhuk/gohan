package stores

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// TestCheckpointErrors binds the suspension requirement: store failures
// keep the sentinel in the chain and never echo the supplied token.
func TestCheckpointErrors(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	now := time.Unix(1_000_000, 0)

	probe := func(t *testing.T, name string, tok types.ResumeToken, err error, want error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: err = nil, want %v", name, want)
		}
		if !errors.Is(err, want) {
			t.Fatalf("%s: err = %v, want %v", name, err, want)
		}
		for e := err; e != nil; e = errors.Unwrap(e) {
			if strings.Contains(e.Error(), string(tok)) {
				t.Fatalf("%s: error %q leaks token %s", name, e, tok)
			}
		}
	}

	t.Run("suspension.token-absent-from-store-errors", func(t *testing.T) {
		t.Parallel()

		clock := now
		s := NewMemoryCheckpoints(WithMemoryCheckpointClock(func() time.Time { return clock }))
		leak := types.ResumeToken("cp_leakcanary_9f2b")

		_, err := s.Consume(ctx, leak, ResumeInput{})
		probe(t, "consume mismatch", leak, err, types.ErrTokenMismatch)
		_, err = s.Peek(ctx, leak)
		probe(t, "peek mismatch", leak, err, types.ErrTokenMismatch)
		_, err = s.ConsumeIf(ctx, leak, Checkpoint{}, ResumeInput{})
		probe(t, "consume if mismatch", leak, err, types.ErrTokenMismatch)
		err = s.UpdatePending(ctx, leak, Checkpoint{}, Checkpoint{})
		probe(t, "update pending mismatch", leak, err, types.ErrTokenMismatch)

		live, putErr := s.Put(ctx, Checkpoint{RunID: "run-leak", SessionID: "s-leak", ExpiresAt: now.Add(time.Minute)})
		if putErr != nil {
			t.Fatalf("put live: %v", putErr)
		}
		if _, err := s.Consume(ctx, live, ResumeInput{}); err != nil {
			t.Fatalf("consume live: %v", err)
		}
		_, err = s.Consume(ctx, live, ResumeInput{})
		probe(t, "consume consumed", live, err, types.ErrTokenConsumed)
		_, err = s.Peek(ctx, live)
		probe(t, "peek consumed", live, err, types.ErrTokenConsumed)
		_, err = s.ConsumeIf(ctx, live, Checkpoint{}, ResumeInput{})
		probe(t, "consume if consumed", live, err, types.ErrTokenConsumed)
		err = s.UpdatePending(ctx, live, Checkpoint{}, Checkpoint{})
		probe(t, "update pending consumed", live, err, types.ErrTokenConsumed)

		expired, putErr := s.Put(ctx, Checkpoint{RunID: "run-leak", SessionID: "s-leak", ExpiresAt: now.Add(time.Minute)})
		if putErr != nil {
			t.Fatalf("put expiring: %v", putErr)
		}
		clock = now.Add(2 * time.Minute)
		_, err = s.Consume(ctx, expired, ResumeInput{})
		probe(t, "consume expired", expired, err, types.ErrTokenExpired)
		_, err = s.Peek(ctx, expired)
		probe(t, "peek expired", expired, err, types.ErrTokenExpired)
		_, err = s.ConsumeIf(ctx, expired, Checkpoint{}, ResumeInput{})
		probe(t, "consume if expired", expired, err, types.ErrTokenExpired)
		err = s.UpdatePending(ctx, expired, Checkpoint{}, Checkpoint{})
		probe(t, "update pending expired", expired, err, types.ErrTokenExpired)
	})
}
