//go:build full

package postgres_test

import (
	"errors"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/postgres"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// checkpointExpiresAt reads the stored expiry straight from the row, so the
// assertions observe the column the store wrote instead of the decoded
// payload Consume returns.
func checkpointExpiresAt(t *testing.T, db *postgres.DB, schema, token string) *time.Time {
	t.Helper()
	var exp *time.Time
	if err := db.Pool().QueryRow(t.Context(),
		`SELECT expires_at FROM `+schema+`.checkpoint_record WHERE token = $1`, token).Scan(&exp); err != nil {
		t.Fatalf("read checkpoint expiry: %v", err)
	}
	return exp
}

// TestCheckpointStoreClock keeps Put and Consume on the store clock under
// WithClock: the TTL derives from the injected instant, an explicit expiry
// overrides the TTL, a zero TTL never expires, and an expired token refuses
// with types.ErrTokenExpired.
func TestCheckpointStoreClock(t *testing.T) {
	ctx := t.Context()
	base := time.Unix(1_700_000_000, 0)

	t.Run("fixed clock with ttl", func(t *testing.T) {
		var clock time.Time
		db := newDB(t, bindSchema("cpclock1"),
			postgres.WithClock(func() time.Time { return clock }),
			postgres.WithCheckpointTTL(time.Minute))
		s := newPgCheckpoints(t, db)
		clock = base
		tok, err := s.Put(ctx, stores.Checkpoint{RunID: "run-clock", SessionID: "s-clock"})
		if err != nil {
			t.Fatal(err)
		}
		if got := checkpointExpiresAt(t, db, db.Schema(), string(tok)); !got.Equal(base.Add(time.Minute)) {
			t.Fatalf("stored expiry %v, want %v", got, base.Add(time.Minute))
		}
		clock = base.Add(59 * time.Second)
		if _, err := s.Consume(ctx, tok, stores.ResumeInput{}); err != nil {
			t.Fatalf("consume 59s in: %v", err)
		}
	})

	t.Run("explicit expiry overrides ttl", func(t *testing.T) {
		var clock time.Time
		db := newDB(t, bindSchema("cpclock2"),
			postgres.WithClock(func() time.Time { return clock }),
			postgres.WithCheckpointTTL(time.Minute))
		s := newPgCheckpoints(t, db)
		clock = base
		tok, err := s.Put(ctx, stores.Checkpoint{
			RunID:     "run-clock",
			SessionID: "s-clock",
			ExpiresAt: base.Add(10 * time.Minute),
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := checkpointExpiresAt(t, db, db.Schema(), string(tok)); !got.Equal(base.Add(10 * time.Minute)) {
			t.Fatalf("stored expiry %v, want %v", got, base.Add(10*time.Minute))
		}
	})

	t.Run("zero ttl keeps the checkpoint live", func(t *testing.T) {
		var clock time.Time
		db := newDB(t, bindSchema("cpclock3"), postgres.WithClock(func() time.Time { return clock }))
		s := newPgCheckpoints(t, db)
		clock = base
		tok, err := s.Put(ctx, stores.Checkpoint{RunID: "run-clock", SessionID: "s-clock"})
		if err != nil {
			t.Fatal(err)
		}
		if got := checkpointExpiresAt(t, db, db.Schema(), string(tok)); got != nil {
			t.Fatalf("stored expiry %v, want NULL", got.Format(time.RFC3339Nano))
		}
		clock = base.Add(365 * 24 * time.Hour)
		if _, err := s.Consume(ctx, tok, stores.ResumeInput{}); err != nil {
			t.Fatalf("consume after a year: %v", err)
		}
	})

	t.Run("refusal at expiry", func(t *testing.T) {
		var clock time.Time
		db := newDB(t, bindSchema("cpclock4"),
			postgres.WithClock(func() time.Time { return clock }),
			postgres.WithCheckpointTTL(time.Minute))
		s := newPgCheckpoints(t, db)
		clock = base
		tok, err := s.Put(ctx, stores.Checkpoint{RunID: "run-clock", SessionID: "s-clock"})
		if err != nil {
			t.Fatal(err)
		}
		clock = base.Add(time.Minute)
		if _, err := s.Consume(ctx, tok, stores.ResumeInput{}); !errors.Is(err, types.ErrTokenExpired) {
			t.Fatalf("consume at expiry: %v, want types.ErrTokenExpired", err)
		}
	})
}
