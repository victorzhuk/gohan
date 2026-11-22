//go:build full

package postgres_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// TestPgCheckpointErrorsOmitToken binds the suspension requirement for the
// PostgreSQL store: sentinel and database failures keep the sentinel or the
// driver error in the chain and never echo the supplied token.
func TestPgCheckpointErrorsOmitToken(t *testing.T) {
	ctx := t.Context()
	db := newDB(t, "cp_err_leak")
	cps := newPgCheckpoints(t, db)

	probe := func(t *testing.T, name string, tok types.ResumeToken, err error, want ...error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: err = nil, want %v", name, want)
		}
		for _, w := range want {
			if !errors.Is(err, w) {
				t.Fatalf("%s: err = %v, want %v in chain", name, err, w)
			}
		}
		for e := err; e != nil; e = errors.Unwrap(e) {
			if strings.Contains(e.Error(), string(tok)) {
				t.Fatalf("%s: error %q leaks token %s", name, e, tok)
			}
		}
	}

	t.Run("mismatch", func(t *testing.T) {
		leak := types.ResumeToken("cp_pg_leakcanary_9f2b")
		_, err := cps.Consume(ctx, leak, stores.ResumeInput{})
		probe(t, "consume mismatch", leak, err, types.ErrTokenMismatch)
		_, err = cps.Peek(ctx, leak)
		probe(t, "peek mismatch", leak, err, types.ErrTokenMismatch)
		_, err = cps.ConsumeIf(ctx, leak, stores.Checkpoint{}, stores.ResumeInput{})
		probe(t, "consume if mismatch", leak, err, types.ErrTokenMismatch)
		err = cps.UpdatePending(ctx, leak, stores.Checkpoint{}, stores.Checkpoint{})
		probe(t, "update pending mismatch", leak, err, types.ErrTokenMismatch)
	})

	t.Run("consumed", func(t *testing.T) {
		tok, err := cps.Put(ctx, stores.Checkpoint{RunID: "run-leak", SessionID: "s-leak"})
		if err != nil {
			t.Fatalf("put: %v", err)
		}
		if _, err := cps.Consume(ctx, tok, stores.ResumeInput{}); err != nil {
			t.Fatalf("consume live: %v", err)
		}
		_, err = cps.Consume(ctx, tok, stores.ResumeInput{})
		probe(t, "consume consumed", tok, err, types.ErrTokenConsumed)
		_, err = cps.Peek(ctx, tok)
		probe(t, "peek consumed", tok, err, types.ErrTokenConsumed)
		_, err = cps.ConsumeIf(ctx, tok, stores.Checkpoint{}, stores.ResumeInput{})
		probe(t, "consume if consumed", tok, err, types.ErrTokenConsumed)
		err = cps.UpdatePending(ctx, tok, stores.Checkpoint{}, stores.Checkpoint{})
		probe(t, "update pending consumed", tok, err, types.ErrTokenConsumed)
	})

	t.Run("expired", func(t *testing.T) {
		tok, err := cps.Put(ctx, stores.Checkpoint{RunID: "run-leak-exp", SessionID: "s-leak-exp", ExpiresAt: time.Now().Add(-time.Minute)})
		if err != nil {
			t.Fatalf("put expired: %v", err)
		}
		_, err = cps.Consume(ctx, tok, stores.ResumeInput{})
		probe(t, "consume expired", tok, err, types.ErrTokenExpired)
		_, err = cps.Peek(ctx, tok)
		probe(t, "peek expired", tok, err, types.ErrTokenExpired)
		_, err = cps.ConsumeIf(ctx, tok, stores.Checkpoint{}, stores.ResumeInput{})
		probe(t, "consume if expired", tok, err, types.ErrTokenExpired)
		err = cps.UpdatePending(ctx, tok, stores.Checkpoint{}, stores.Checkpoint{})
		probe(t, "update pending expired", tok, err, types.ErrTokenExpired)
	})

	t.Run("database-failure", func(t *testing.T) {
		tok, err := cps.Put(ctx, stores.Checkpoint{RunID: "run-leak-db", SessionID: "s-leak-db"})
		if err != nil {
			t.Fatalf("put: %v", err)
		}
		cancelCtx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err = cps.Consume(cancelCtx, tok, stores.ResumeInput{})
		probe(t, "consume cancelled", tok, err, context.Canceled)
		_, err = cps.Peek(cancelCtx, tok)
		probe(t, "peek cancelled", tok, err, context.Canceled)
	})
}
