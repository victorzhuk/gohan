// Package storetest holds conformance suites for store ports. Each suite
// drives an implementation through an injected factory and asserts the
// port contract, not any one implementation. The suite never imports a
// concrete store; implementations are bound from external tests.
package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// JournalEntryState mirrors the port's entry states without naming a
// particular implementation's type.
type JournalEntryState int

const (
	JournalReserved JournalEntryState = iota
	JournalCompleted
)

// JournalEntry is the port-level shape of a journal record.
type JournalEntry struct {
	State       JournalEntryState
	Fingerprint string
	Key         string
	Result      types.ToolResult
}

// JournalStore is the Journal port as the conformance suite sees it.
type JournalStore interface {
	Reserve(ctx context.Context, k types.CallKey, tool string, fp string, args json.RawMessage) (JournalEntry, bool, error)
	Complete(ctx context.Context, k types.CallKey, res types.ToolResult) error
	ByFingerprint(ctx context.Context, sessionID string, fp string) ([]JournalEntry, error)
}

// JournalUnknownStore is the optional settlement listing surface.
type JournalUnknownStore interface {
	Unknown(ctx context.Context, sessionID string) ([]JournalEntry, error)
}

// JournalFactory returns a fresh, empty journal whose replay window is
// replayTTL, judged by the store's own clock.
type JournalFactory func(t *testing.T, replayTTL time.Duration) JournalStore

// Journal runs the Journal conformance suite against the implementation
// produced by newJournal. It covers stores.concurrent-reserve,
// stores.journal-ttl and stores.replay-returns-recorded-result.
func Journal(t *testing.T, newJournal JournalFactory) {
	t.Run("stores.concurrent-reserve", func(t *testing.T) {
		j := newJournal(t, time.Hour)
		k := types.CallKey{SessionID: "s1", CallID: "c1"}

		const n = 10
		var (
			wg      sync.WaitGroup
			mu      sync.Mutex
			created int
			errs    int
		)
		for range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, ok, err := j.Reserve(context.Background(), k, "create_booking", "fp", nil)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					errs++
					return
				}
				if ok {
					created++
				}
			}()
		}
		wg.Wait()

		if errs != 0 {
			t.Fatalf("reserve errors: %d", errs)
		}
		if created != 1 {
			t.Fatalf("created=%d, want exactly 1", created)
		}
	})

	t.Run("stores.replay-returns-recorded-result", func(t *testing.T) {
		ctx := context.Background()
		j := newJournal(t, time.Hour)
		k := types.CallKey{SessionID: "s1", CallID: "c1"}

		e, created, err := j.Reserve(ctx, k, "create_booking", "fp", nil)
		if err != nil {
			t.Fatalf("Reserve: %v", err)
		}
		if !created {
			t.Fatal("first Reserve: created=false, want true")
		}
		if e.State != JournalReserved {
			t.Fatalf("first Reserve state=%v, want Reserved", e.State)
		}
		if e.Fingerprint != "fp" {
			t.Fatalf("first Reserve fingerprint=%q, want %q", e.Fingerprint, "fp")
		}

		res := types.ToolResult{ID: "r1", Content: []types.Block{
			types.Text{Text: "ok"},
		}}
		if err := j.Complete(ctx, k, res); err != nil {
			t.Fatalf("Complete: %v", err)
		}
		// A caller-side mutation after Complete must not leak into the
		// stored result: replay returns what was recorded.
		res.Content[0] = types.Text{Text: "mutated"}

		e, created, err = j.Reserve(ctx, k, "create_booking", "fp", nil)
		if err != nil {
			t.Fatalf("second Reserve: %v", err)
		}
		if created {
			t.Fatal("second Reserve: created=true, recorded result would be lost")
		}
		if e.State != JournalCompleted {
			t.Fatalf("replayed state=%v, want Completed", e.State)
		}
		if len(e.Result.Content) != 1 {
			t.Fatalf("replayed result = %+v, want one recorded block", e.Result)
		}
		txt, ok := e.Result.Content[0].(types.Text)
		if !ok || txt.Text != "ok" {
			t.Fatalf("replayed result = %+v, want the recorded one", e.Result)
		}
	})

	t.Run("stores.journal-ttl", func(t *testing.T) {
		ctx := context.Background()
		const ttl = 50 * time.Millisecond
		j := newJournal(t, ttl)
		k := types.CallKey{SessionID: "s1", CallID: "c1"}

		if _, _, err := j.Reserve(ctx, k, "create_booking", "fp", nil); err != nil {
			t.Fatalf("Reserve: %v", err)
		}
		if err := j.Complete(ctx, k, types.ToolResult{ID: "r1"}); err != nil {
			t.Fatalf("Complete: %v", err)
		}
		time.Sleep(2 * ttl)

		e, created, err := j.Reserve(ctx, k, "create_booking", "fp", nil)
		if err != nil {
			t.Fatalf("Reserve after expiry: %v", err)
		}
		if !created {
			t.Fatal("Reserve after expiry: created=false, want a fresh entry")
		}
		if e.State != JournalReserved {
			t.Fatalf("state after expiry=%v, want Reserved", e.State)
		}

		entries, err := j.ByFingerprint(ctx, "s1", "fp")
		if err != nil {
			t.Fatalf("ByFingerprint: %v", err)
		}
		for _, en := range entries {
			if en.State == JournalCompleted && en.Key == k.CallID {
				t.Fatalf("expired entry still listed: %+v", en)
			}
		}
	})

	t.Run("stores.reserve-fingerprint-mismatch", func(t *testing.T) {
		ctx := context.Background()
		j := newJournal(t, time.Hour)
		k := types.CallKey{SessionID: "s1", CallID: "c1"}

		if _, _, err := j.Reserve(ctx, k, "create_booking", "fp", nil); err != nil {
			t.Fatalf("first Reserve: %v", err)
		}
		e, created, err := j.Reserve(ctx, k, "create_booking", "fp2", nil)
		if err == nil {
			t.Fatal("mismatched Reserve: err=nil, want a fingerprint refusal")
		}
		if created {
			t.Fatal("mismatched Reserve: created=true, want no new entry")
		}
		if e.Fingerprint != "" {
			t.Fatalf("mismatched Reserve returned entry fingerprint=%q, want none", e.Fingerprint)
		}

		// The stored entry survives the refusal for its own fingerprint.
		e, created, err = j.Reserve(ctx, k, "create_booking", "fp", nil)
		if err != nil || created {
			t.Fatalf("Reserve with original fingerprint: created=%v err=%v", created, err)
		}
		if e.Fingerprint != "fp" {
			t.Fatalf("stored entry fingerprint=%q, want %q", e.Fingerprint, "fp")
		}
	})

	t.Run("stores.complete-without-reservation", func(t *testing.T) {
		ctx := context.Background()
		j := newJournal(t, time.Hour)
		k := types.CallKey{SessionID: "s1", CallID: "c1"}

		if err := j.Complete(ctx, k, types.ToolResult{ID: "r1"}); err == nil {
			t.Fatal("Complete without Reserve: err=nil, want a missed-reservation refusal")
		}
	})

	t.Run("stores.complete-refuses-settled-entry", func(t *testing.T) {
		ctx := context.Background()
		j := newJournal(t, time.Hour)
		k := types.CallKey{SessionID: "s1", CallID: "c1"}

		if _, _, err := j.Reserve(ctx, k, "create_booking", "fp", nil); err != nil {
			t.Fatalf("Reserve: %v", err)
		}
		if err := j.Complete(ctx, k, types.ToolResult{ID: "r1", Outcome: types.Succeeded}); err != nil {
			t.Fatalf("first Complete: %v", err)
		}
		if err := j.Complete(ctx, k, types.ToolResult{ID: "r2", Outcome: types.Failed}); !errors.Is(err, stores.ErrJournalCompleteMissed) {
			t.Fatalf("second Complete error = %v, want ErrJournalCompleteMissed", err)
		}
		e, created, err := j.Reserve(ctx, k, "create_booking", "fp", nil)
		if err != nil || created {
			t.Fatalf("Reserve after refused completion: created=%v err=%v", created, err)
		}
		if e.Result.ID != "r1" {
			t.Fatalf("stored result = %q, want the first completion r1", e.Result.ID)
		}
	})

	t.Run("stores.unknown-outcome-settles", func(t *testing.T) {
		ctx := context.Background()
		j := newJournal(t, time.Hour)
		k := types.CallKey{SessionID: "s1", CallID: "c2"}

		if _, _, err := j.Reserve(ctx, k, "create_booking", "fp", nil); err != nil {
			t.Fatalf("Reserve: %v", err)
		}
		if err := j.Complete(ctx, k, types.ToolResult{ID: "r-unknown", Outcome: types.Unknown}); err != nil {
			t.Fatalf("provisional Complete: %v", err)
		}
		if u, ok := j.(JournalUnknownStore); ok {
			entries, err := u.Unknown(ctx, "s1")
			if err != nil {
				t.Fatalf("Unknown: %v", err)
			}
			if len(entries) != 1 || entries[0].Key != k.CallID || entries[0].Result.Outcome != types.Unknown {
				t.Fatalf("Unknown returned %+v, want the provisional entry %q", entries, k.CallID)
			}
		}
		if err := j.Complete(ctx, k, types.ToolResult{ID: "r-settled", Outcome: types.Succeeded}); err != nil {
			t.Fatalf("settling Complete after Unknown: %v", err)
		}
		if err := j.Complete(ctx, k, types.ToolResult{ID: "r-late", Outcome: types.Succeeded}); !errors.Is(err, stores.ErrJournalCompleteMissed) {
			t.Fatalf("Complete after settlement error = %v, want ErrJournalCompleteMissed", err)
		}
		if u, ok := j.(JournalUnknownStore); ok {
			entries, err := u.Unknown(ctx, "s1")
			if err != nil {
				t.Fatalf("Unknown after settlement: %v", err)
			}
			if len(entries) != 0 {
				t.Fatalf("Unknown returned %+v after settlement, want none", entries)
			}
		}
		e, created, err := j.Reserve(ctx, k, "create_booking", "fp", nil)
		if err != nil || created {
			t.Fatalf("Reserve after settlement: created=%v err=%v", created, err)
		}
		if e.Result.ID != "r-settled" || e.Result.Outcome != types.Succeeded {
			t.Fatalf("settled result = %+v, want r-settled succeeded", e.Result)
		}
	})

	t.Run("by-fingerprint-scopes-to-session", func(t *testing.T) {
		ctx := context.Background()
		j := newJournal(t, time.Hour)
		k := types.CallKey{SessionID: "s1", CallID: "c1"}

		if _, _, err := j.Reserve(ctx, k, "create_booking", "fp", nil); err != nil {
			t.Fatalf("Reserve: %v", err)
		}
		if err := j.Complete(ctx, k, types.ToolResult{ID: "r1"}); err != nil {
			t.Fatalf("Complete: %v", err)
		}

		entries, err := j.ByFingerprint(ctx, "s1", "fp")
		if err != nil {
			t.Fatalf("ByFingerprint: %v", err)
		}
		if len(entries) != 1 {
			t.Fatalf("len(entries)=%d, want 1", len(entries))
		}
		if entries[0].State != JournalCompleted || entries[0].Fingerprint != "fp" {
			t.Fatalf("entry = %+v, want the completed fp entry", entries[0])
		}

		entries, err = j.ByFingerprint(ctx, "s2", "fp")
		if err != nil {
			t.Fatalf("ByFingerprint other session: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("other session saw %d entries, want 0", len(entries))
		}
	})
}
