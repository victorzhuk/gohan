package stores

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

func TestJournalUnknownListsReserved(t *testing.T) {
	t.Run("a reserved entry is listed until it completes", func(t *testing.T) {
		j := NewMemoryJournal()
		ctx := context.Background()
		k := types.CallKey{SessionID: "s-1", CallID: "c1"}
		reserved, _, err := j.Reserve(ctx, k, "create_booking", "fp", json.RawMessage(`{"id":7}`))
		if err != nil {
			t.Fatalf("Reserve: %v", err)
		}
		// An execution error leaves the entry Reserved with a zero result;
		// reconciliation must still see it.
		got, err := j.Unknown(ctx, "s-1")
		if err != nil {
			t.Fatalf("Unknown: %v", err)
		}
		if len(got) != 1 || got[0].Key != reserved.Key || got[0].Tool != "create_booking" {
			t.Fatalf("Unknown = %+v, want the reserved entry with its tool name", got)
		}
		if string(got[0].Args) != `{"id":7}` {
			t.Fatalf("Unknown args = %s, want the reserved arguments", got[0].Args)
		}
		if err := j.Complete(ctx, k, types.ToolResult{Outcome: types.Succeeded}); err != nil {
			t.Fatalf("Complete: %v", err)
		}
		if got, err = j.Unknown(ctx, "s-1"); err != nil || len(got) != 0 {
			t.Fatalf("Unknown after Complete = %+v (%v), want none", got, err)
		}
	})

	t.Run("expired entries stay unlisted", func(t *testing.T) {
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		j := NewMemoryJournal(
			WithMemoryJournalClock(func() time.Time { return now }),
			WithJournalTTL(time.Hour),
		)
		ctx := context.Background()
		if _, _, err := j.Reserve(ctx, types.CallKey{SessionID: "s-2", CallID: "c1"}, "tool", "fp", nil); err != nil {
			t.Fatalf("Reserve: %v", err)
		}
		now = now.Add(2 * time.Hour)
		if got, err := j.Unknown(ctx, "s-2"); err != nil || len(got) != 0 {
			t.Fatalf("Unknown = %+v (%v), want none after expiry", got, err)
		}
	})
}

func TestJournalSweepOnReserve(t *testing.T) {
	t.Run("expired entries are swept on the write path", func(t *testing.T) {
		now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		j := NewMemoryJournal(
			WithMemoryJournalClock(func() time.Time { return now }),
			WithJournalTTL(time.Hour),
		)
		ctx := context.Background()
		for i := range 8 {
			k := types.CallKey{SessionID: "s-1", CallID: fmt.Sprintf("c%d", i)}
			if _, _, err := j.Reserve(ctx, k, "tool", "fp", nil); err != nil {
				t.Fatalf("Reserve: %v", err)
			}
		}
		if len(j.byKey) != 8 {
			t.Fatalf("live entries = %d, want 8", len(j.byKey))
		}
		now = now.Add(2 * time.Hour)
		// One new Reserve sweeps every expired entry and keeps its own.
		if _, _, err := j.Reserve(ctx, types.CallKey{SessionID: "s-1", CallID: "fresh"}, "tool", "fp", nil); err != nil {
			t.Fatalf("Reserve after expiry: %v", err)
		}
		if len(j.byKey) != 1 {
			t.Fatalf("live entries after the sweep = %d, want 1", len(j.byKey))
		}
	})
}
