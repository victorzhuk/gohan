package std

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestShieldPreservesInnerErrorAndCause(t *testing.T) {
	specs := lookupOf(bookingSpecs())

	t.Run("inner-error-unchanged", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		cancel()
		innerErr := context.DeadlineExceeded
		tool := chains.ToolFunc(func(context.Context, types.ToolUse) (types.ToolResult, error) {
			return types.ToolResult{Outcome: types.Failed}, innerErr
		})
		res, err := Shield(specs)(tool)(ctx, toolCall("create_booking", "c1", `{}`))
		if !errors.Is(err, innerErr) {
			t.Fatalf("err = %v, want the inner error preserved", err)
		}
		if res.Outcome != types.Failed {
			t.Fatalf("outcome = %v, want the inner Failed result", res.Outcome)
		}
	})

	t.Run("context-cause-preserved", func(t *testing.T) {
		cause := errors.New("client disconnected")
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		cancel(cause)
		tool := chains.ToolFunc(func(context.Context, types.ToolUse) (types.ToolResult, error) {
			return types.ToolResult{Outcome: types.Succeeded}, nil
		})
		res, err := Shield(specs)(tool)(ctx, toolCall("create_booking", "c1", `{}`))
		if !errors.Is(err, cause) {
			t.Fatalf("err = %v, want the context cause", err)
		}
		if res.Outcome != types.Succeeded {
			t.Fatalf("outcome = %v, want the inner result", res.Outcome)
		}
	})
}

func TestJournalShieldDisconnectPersists(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome types.Outcome
	}{
		{"succeeded", types.Succeeded},
		{"failed", types.Failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := &countingJournal{Journal: stores.NewMemoryJournal()}
			specs := lookupOf(bookingSpecs())
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var innerCtxErr error
			tool := chains.ToolFunc(func(ctx context.Context, _ types.ToolUse) (types.ToolResult, error) {
				cancel()
				innerCtxErr = ctx.Err()
				return types.ToolResult{Outcome: tc.outcome}, nil
			})
			step := Journal(j, WithJournalSpecs(specs))(Shield(specs)(tool))
			res, err := step(ctx, toolCall("create_booking", "c1", `{}`))
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
			if innerCtxErr != nil {
				t.Fatalf("shielded tool saw cancellation: %v", innerCtxErr)
			}
			if res.Outcome != tc.outcome {
				t.Fatalf("outcome = %v, want %v", res.Outcome, tc.outcome)
			}
			if j.completes != 1 {
				t.Fatalf("journal completes = %d, want 1", j.completes)
			}
			entries, ferr := j.ByFingerprint(context.Background(), "", CanonicalFingerprint("create_booking", json.RawMessage(`{}`)))
			if ferr != nil {
				t.Fatalf("ByFingerprint: %v", ferr)
			}
			if len(entries) != 1 || entries[0].State != stores.Completed || entries[0].Result.Outcome != tc.outcome || entries[0].Result.ID != entries[0].Key {
				t.Fatalf("journal = %+v, want one Completed entry under the pinned key", entries)
			}
		})
	}
}

type failLookupJournal struct {
	stores.Journal
	err error
}

func (j failLookupJournal) ByFingerprint(context.Context, string, stores.Fingerprint) ([]stores.Entry, error) {
	return nil, j.err
}

func TestJournalLookupFailClosed(t *testing.T) {
	t.Run("lookup-error-stops-call", func(t *testing.T) {
		sentinel := errors.New("journal unavailable")
		j := failLookupJournal{Journal: stores.NewMemoryJournal(), err: sentinel}
		calls := 0
		tool := chains.ToolFunc(func(context.Context, types.ToolUse) (types.ToolResult, error) {
			calls++
			return types.ToolResult{Outcome: types.Succeeded}, nil
		})
		step := Journal(j, WithJournalSpecs(lookupOf(bookingSpecs())))(tool)
		_, err := step(context.Background(), toolCall("create_booking", "c1", `{"room":7}`))
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want the lookup failure", err)
		}
		if !strings.Contains(err.Error(), "journal lookup:") {
			t.Fatalf("err = %q, want the journal lookup prefix", err)
		}
		if calls != 0 {
			t.Fatalf("tool calls = %d, want 0", calls)
		}
	})
}

type orderedLegacyJournal struct {
	*stores.MemoryJournal
	legacy     stores.Fingerprint
	candidates []stores.Entry
}

func (j *orderedLegacyJournal) ByFingerprint(ctx context.Context, sessionID string, fp stores.Fingerprint) ([]stores.Entry, error) {
	if fp == j.legacy {
		return append([]stores.Entry(nil), j.candidates...), nil
	}
	return j.MemoryJournal.ByFingerprint(ctx, sessionID, fp)
}

func TestJournalLegacyCandidatesScanned(t *testing.T) {
	t.Run("non-proving-candidate-skipped", func(t *testing.T) {
		ctx := context.Background()
		mem := stores.NewMemoryJournal()
		legacy := legacyFingerprint("create_booking", json.RawMessage(`{"n":9007199254740993}`))
		first, _, err := mem.Reserve(ctx, types.CallKey{CallID: "c1"}, "create_booking", legacy, json.RawMessage(`{"n":9007199254740992}`))
		if err != nil {
			t.Fatalf("reserve first candidate: %v", err)
		}
		second, _, err := mem.Reserve(ctx, types.CallKey{CallID: "c2"}, "create_booking", legacy, json.RawMessage(`{"n":9007199254740993}`))
		if err != nil {
			t.Fatalf("reserve second candidate: %v", err)
		}
		j := &orderedLegacyJournal{
			MemoryJournal: mem,
			legacy:        legacy,
			candidates:    []stores.Entry{first, second},
		}
		calls := 0
		var key string
		tool := chains.ToolFunc(func(ctx context.Context, _ types.ToolUse) (types.ToolResult, error) {
			calls++
			key, _ = gohan.IdempotencyKey(ctx)
			return types.ToolResult{Outcome: types.Succeeded}, nil
		})
		step := Journal(j, WithJournalSpecs(lookupOf(bookingSpecs())))(tool)
		res, err := step(ctx, toolCall("create_booking", "c999", `{"n":9007199254740993}`))
		if err != nil {
			t.Fatalf("call: %v", err)
		}
		if calls != 1 || key != "c2" {
			t.Fatalf("tool calls = %d, key = %q, want one call pinned to c2", calls, key)
		}
		if res.ID != "c2" {
			t.Fatalf("result ID = %q, want the pinned c2 key", res.ID)
		}
		entries, err := mem.ByFingerprint(ctx, "", legacy)
		if err != nil {
			t.Fatalf("ByFingerprint: %v", err)
		}
		byKey := map[string]stores.Entry{}
		for _, e := range entries {
			byKey[e.Key] = e
		}
		if byKey["c1"].State != stores.Reserved {
			t.Fatalf("first candidate state = %v, want it left Reserved", byKey["c1"].State)
		}
		if byKey["c2"].State != stores.Completed || byKey["c2"].Result.Outcome != types.Succeeded {
			t.Fatalf("second candidate = %+v, want Completed Succeeded", byKey["c2"])
		}
	})
}

func TestUncertainKeysIncludesReserved(t *testing.T) {
	t.Run("reserved-entry-is-uncertain", func(t *testing.T) {
		entries := []stores.Entry{
			{Key: "c1", State: stores.Reserved, Result: types.ToolResult{Outcome: types.Succeeded}},
			{Key: "c2", State: stores.Completed, Result: types.ToolResult{Outcome: types.Unknown}},
			{Key: "c3", State: stores.Completed, Result: types.ToolResult{Outcome: types.Succeeded}},
			{Key: "c4", State: stores.Completed, Result: types.ToolResult{Outcome: types.Failed}},
		}
		keys := UncertainKeys("s1", entries)
		want := []types.CallKey{{SessionID: "s1", CallID: "c1"}, {SessionID: "s1", CallID: "c2"}}
		if !slices.Equal(keys, want) {
			t.Fatalf("keys = %v, want %v", keys, want)
		}
	})
}

func TestVerifyNilJournal(t *testing.T) {
	t.Run("missing-journal-rejected", func(t *testing.T) {
		specs := map[string]types.ToolSpec{
			"create_booking": {
				Name:   "create_booking",
				Effect: types.SideEffect,
				Verify: func(context.Context, json.RawMessage, types.ToolResult) (types.Outcome, error) {
					return types.Succeeded, nil
				},
			},
		}
		v := Verifier{Specs: lookupOf(specs)}
		_, reconciled, err := v.Reconcile(context.Background(), "create_booking", json.RawMessage(`{}`), types.CallKey{SessionID: "s1", CallID: "c1/verify"}, types.ToolResult{Outcome: types.Unknown})
		if err == nil || err.Error() != "gohan: verify needs a journal" {
			t.Fatalf("err = %v, want gohan: verify needs a journal", err)
		}
		if reconciled {
			t.Fatal("entry must not reconcile without a journal")
		}
	})
}

func TestVerifyUnknownOutcomeUnsettled(t *testing.T) {
	t.Run("unknown-outcome-not-settled", func(t *testing.T) {
		ctx := gohan.WithDecisionAudit(context.Background(), stores.NewMemoryAuditLog())
		j := &countingJournal{Journal: stores.NewMemoryJournal()}
		entry := reserveUnknown(t, j, "s1", "c1", "create_booking")
		j.completes = 0
		specs := map[string]types.ToolSpec{
			"create_booking": {
				Name:   "create_booking",
				Effect: types.SideEffect,
				Verify: func(context.Context, json.RawMessage, types.ToolResult) (types.Outcome, error) {
					return types.Unknown, nil
				},
			},
		}
		v := Verifier{Journal: j, Specs: lookupOf(specs)}
		res, reconciled, err := v.Reconcile(ctx, "create_booking", json.RawMessage(`{}`), types.CallKey{SessionID: "s1", CallID: "c1/verify"}, entry.Result)
		if err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if reconciled {
			t.Fatal("an Unknown verify outcome must not settle the entry")
		}
		if res.Outcome != types.Unknown {
			t.Fatalf("outcome = %v, want Unknown", res.Outcome)
		}
		if j.completes != 1 {
			t.Fatalf("journal completes = %d, want the verify entry only", j.completes)
		}
		entries, ferr := j.ByFingerprint(ctx, "s1", stores.Fingerprint("fp-c1"))
		if ferr != nil {
			t.Fatalf("ByFingerprint: %v", ferr)
		}
		if len(entries) != 1 || entries[0].Result.Outcome != types.Unknown {
			t.Fatalf("journal = %+v, want the original entry left Unknown", entries)
		}
	})

	t.Run("tools.verify-unknown-recheck", func(t *testing.T) {
		ctx := gohan.WithDecisionAudit(context.Background(), stores.NewMemoryAuditLog())
		j := &countingJournal{Journal: stores.NewMemoryJournal()}
		entry := reserveUnknown(t, j, "s1", "c1", "create_booking")
		calls := 0
		decisive := false
		specs := map[string]types.ToolSpec{
			"create_booking": {
				Name:   "create_booking",
				Effect: types.SideEffect,
				Verify: func(context.Context, json.RawMessage, types.ToolResult) (types.Outcome, error) {
					calls++
					if decisive {
						return types.Succeeded, nil
					}
					return types.Unknown, nil
				},
			},
		}
		v := Verifier{Journal: j, Specs: lookupOf(specs)}
		key := types.CallKey{SessionID: "s1", CallID: "c1/verify"}
		res, reconciled, err := v.Reconcile(ctx, "create_booking", json.RawMessage(`{}`), key, entry.Result)
		if err != nil {
			t.Fatalf("first Reconcile: %v", err)
		}
		if reconciled || res.Outcome != types.Unknown {
			t.Fatalf("first Reconcile = (%v, %v), want unsettled Unknown", res.Outcome, reconciled)
		}
		entries, ferr := j.ByFingerprint(ctx, "s1", stores.Fingerprint("fp-c1"))
		if ferr != nil {
			t.Fatalf("ByFingerprint: %v", ferr)
		}
		if keys := UncertainKeys("s1", entries); len(keys) != 1 || keys[0].CallID != "c1" {
			t.Fatalf("uncertain keys before settlement = %v, want c1", keys)
		}

		decisive = true
		res, reconciled, err = v.Reconcile(ctx, "create_booking", json.RawMessage(`{}`), key, entry.Result)
		if err != nil {
			t.Fatalf("second Reconcile: %v", err)
		}
		if !reconciled || res.Outcome != types.Succeeded {
			t.Fatalf("second Reconcile = (%v, %v), want settled Succeeded", res.Outcome, reconciled)
		}
		if calls != 2 {
			t.Fatalf("verify calls = %d, want 2 (recheck until settled)", calls)
		}
		entries, ferr = j.ByFingerprint(ctx, "s1", stores.Fingerprint("fp-c1"))
		if ferr != nil {
			t.Fatalf("ByFingerprint after settle: %v", ferr)
		}
		if len(entries) != 1 || entries[0].State != stores.Completed || entries[0].Result.Outcome != types.Succeeded {
			t.Fatalf("journal = %+v, want settled Succeeded", entries)
		}
		if keys := UncertainKeys("s1", entries); len(keys) != 0 {
			t.Fatalf("uncertain keys after settlement = %v, want none", keys)
		}
	})
}

type failAppendAudit struct {
	stores.AuditLog
}

func (failAppendAudit) Append(context.Context, stores.AuditRecord) error {
	return errors.New("audit unavailable")
}

func TestVerifyAuditBeforeComplete(t *testing.T) {
	t.Run("audit-failure-leaves-entry-unknown", func(t *testing.T) {
		audit := failAppendAudit{AuditLog: stores.NewMemoryAuditLog()}
		ctx := gohan.WithDecisionAudit(context.Background(), audit)
		mem := stores.NewMemoryJournal()
		entry := reserveUnknown(t, mem, "s1", "c1", "create_booking")
		specs := map[string]types.ToolSpec{
			"create_booking": {
				Name:   "create_booking",
				Effect: types.SideEffect,
				Verify: func(context.Context, json.RawMessage, types.ToolResult) (types.Outcome, error) {
					return types.Succeeded, nil
				},
			},
		}
		v := Verifier{Journal: mem, Specs: lookupOf(specs)}
		_, reconciled, err := v.Reconcile(ctx, "create_booking", json.RawMessage(`{}`), types.CallKey{SessionID: "s1", CallID: "c1/verify"}, entry.Result)
		if err == nil || !strings.Contains(err.Error(), "append verify audit") {
			t.Fatalf("err = %v, want the audit failure", err)
		}
		if reconciled {
			t.Fatal("entry must not reconcile when the audit append fails")
		}
		entries, ferr := mem.ByFingerprint(context.Background(), "s1", stores.Fingerprint("fp-c1"))
		if ferr != nil {
			t.Fatalf("ByFingerprint: %v", ferr)
		}
		if len(entries) != 1 || entries[0].Result.Outcome != types.Unknown {
			t.Fatalf("journal = %+v, want the original entry left Unknown", entries)
		}
	})
}
