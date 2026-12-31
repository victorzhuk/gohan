package stores

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

func TestRunProgress(t *testing.T) {
	ctx := context.Background()
	runs := NewMemoryRuns(WithMemoryRunClock(time.Now))
	lease, err := runs.Start(ctx, Run{SessionID: "s1", RunID: "r1", Flow: "chat"}, LeaseTTL)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	progress := RunProgress{Turn: 2, Cost: 1.25, Tokens: 42, AdmittedCalls: []string{"c1", "c2"}}
	if err := runs.RecordProgress(ctx, lease, progress); err != nil {
		t.Fatalf("record progress: %v", err)
	}
	progress.AdmittedCalls[0] = "mutated"
	row, err := runs.ByID(ctx, "r1")
	if err != nil {
		t.Fatalf("by id: %v", err)
	}
	if row.Turn != 2 || row.Cost != 1.25 || row.Tokens != 42 || !slices.Equal(row.AdmittedCalls, []string{"c1", "c2"}) {
		t.Fatalf("row = %+v, want recorded progress", row)
	}
	if err := runs.RecordProgress(ctx, lease, RunProgress{Turn: 3, Cost: 0.5, Tokens: 7}); err != nil {
		t.Fatalf("replace progress: %v", err)
	}
	row, err = runs.ByID(ctx, "r1")
	if err != nil {
		t.Fatalf("by id: %v", err)
	}
	if row.Turn != 3 || row.Cost != 0.5 || row.Tokens != 7 || row.AdmittedCalls != nil {
		t.Fatalf("row = %+v, want absolute replacement", row)
	}
	stale := Lease{RunID: "r1", Generation: lease.Generation + 1}
	if err := runs.RecordProgress(ctx, stale, RunProgress{Turn: 9}); !errors.Is(err, types.ErrRunNotActive) {
		t.Fatalf("stale lease error = %v, want ErrRunNotActive", err)
	}
}

// A fresh row carries no admitted-call record; RecordProgress with an explicit
// empty list records it as non-nil, while a nil list records unknown.
func TestRunProgressAdmittedPresence(t *testing.T) {
	ctx := context.Background()
	runs := NewMemoryRuns(WithMemoryRunClock(time.Now))
	lease, err := runs.Start(ctx, Run{SessionID: "s1", RunID: "r1", Flow: "chat"}, LeaseTTL)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	row, err := runs.ByID(ctx, "r1")
	if err != nil {
		t.Fatalf("by id: %v", err)
	}
	if row.AdmittedCalls != nil {
		t.Fatalf("fresh row admitted = %#v, want nil (no record)", row.AdmittedCalls)
	}
	if err := runs.RecordProgress(ctx, lease, RunProgress{Turn: 1, AdmittedCalls: []string{}}); err != nil {
		t.Fatalf("record progress: %v", err)
	}
	row, err = runs.ByID(ctx, "r1")
	if err != nil {
		t.Fatalf("by id: %v", err)
	}
	if row.AdmittedCalls == nil || len(row.AdmittedCalls) != 0 {
		t.Fatalf("recorded row admitted = %#v, want a non-nil empty list", row.AdmittedCalls)
	}
	rows, err := runs.SessionRuns(ctx, "s1")
	if err != nil {
		t.Fatalf("session runs: %v", err)
	}
	if len(rows) != 1 || rows[0].AdmittedCalls == nil || len(rows[0].AdmittedCalls) != 0 {
		t.Fatalf("cloned rows = %+v, want a recorded empty admitted list", rows)
	}
	if err := runs.RecordProgress(ctx, lease, RunProgress{Turn: 2, AdmittedCalls: []string{"c1", "c2"}}); err != nil {
		t.Fatalf("record prior ids: %v", err)
	}
	if err := runs.RecordProgress(ctx, lease, RunProgress{Turn: 3}); err != nil {
		t.Fatalf("record nil admissions: %v", err)
	}
	row, err = runs.ByID(ctx, "r1")
	if err != nil {
		t.Fatalf("by id: %v", err)
	}
	if row.AdmittedCalls != nil {
		t.Fatalf("row admitted = %#v, want nil after nil replacement", row.AdmittedCalls)
	}
	rows, err = runs.SessionRuns(ctx, "s1")
	if err != nil {
		t.Fatalf("session runs: %v", err)
	}
	if len(rows) != 1 || rows[0].AdmittedCalls != nil {
		t.Fatalf("cloned rows = %+v, want nil admitted list after nil replacement", rows)
	}
}
