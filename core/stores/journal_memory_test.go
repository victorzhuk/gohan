package stores

import (
	"context"
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestJournalCompleteSettlement(t *testing.T) {
	ctx := context.Background()

	t.Run("unknown entry settles once", func(t *testing.T) {
		j := NewMemoryJournal()
		k := types.CallKey{SessionID: "s1", CallID: "c1"}
		if _, created, err := j.Reserve(ctx, k, "create_booking", "fp", nil); err != nil || !created {
			t.Fatalf("Reserve: created=%v err=%v", created, err)
		}
		if err := j.Complete(ctx, k, types.ToolResult{ID: "c1", Outcome: types.Unknown}); err != nil {
			t.Fatalf("Complete unknown: %v", err)
		}
		if err := j.Complete(ctx, k, types.ToolResult{ID: "c1", Outcome: types.Succeeded}); err != nil {
			t.Fatalf("settle unknown entry: %v", err)
		}
		entries, err := j.ByFingerprint(ctx, "s1", "fp")
		if err != nil || len(entries) != 1 {
			t.Fatalf("ByFingerprint: %d entries, err=%v", len(entries), err)
		}
		if entries[0].State != Completed || entries[0].Result.Outcome != types.Succeeded {
			t.Fatalf("entry = %+v, want Completed Succeeded", entries[0])
		}
		if err := j.Complete(ctx, k, types.ToolResult{ID: "c1", Outcome: types.Failed}); !errors.Is(err, ErrJournalCompleteMissed) {
			t.Fatalf("second settlement err = %v, want ErrJournalCompleteMissed", err)
		}
		entries, err = j.ByFingerprint(ctx, "s1", "fp")
		if err != nil || len(entries) != 1 {
			t.Fatalf("ByFingerprint after refusal: %d entries, err=%v", len(entries), err)
		}
		if entries[0].Result.Outcome != types.Succeeded {
			t.Fatalf("outcome = %v, want the settled outcome preserved", entries[0].Result.Outcome)
		}
	})
}
