//go:build full

package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/victorzhuk/gohan/adapter/postgres"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestRedactionMapBatchErasure(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, "redaction_batch")
	r := postgres.NewRedactionMaps(db)
	put := func(session string, entries int) {
		t.Helper()
		m := types.RedactionMap{Entries: map[string]types.Entity{}}
		for i := range entries {
			m.Entries[fmt.Sprintf("t%d", i)] = types.Entity{Kind: "email", Value: "a@b.c"}
		}
		if err := r.Put(ctx, "t1", session, m); err != nil {
			t.Fatalf("put %s: %v", session, err)
		}
	}
	put("s1", 1)
	put("s2", 2)
	put("s3", 1)

	n, err := r.EraseSessions(ctx, "t1", []string{"s1", "s2"})
	if err != nil {
		t.Fatalf("batch erase: %v", err)
	}
	if n != 3 {
		t.Fatalf("erased %d entries, want 3", n)
	}
	for _, session := range []string{"s1", "s2"} {
		if _, err := r.Get(ctx, "t1", session); !errors.Is(err, stores.ErrRedactionMapNotFound) {
			t.Fatalf("map %s survived: %v", session, err)
		}
	}
	if _, err := r.Get(ctx, "t1", "s3"); err != nil {
		t.Fatalf("unlisted session's map removed: %v", err)
	}
}
