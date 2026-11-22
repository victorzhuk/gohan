package std

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"reflect"
	"strings"
	"testing"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

type countingJournal struct {
	stores.Journal
	reserves  int
	completes int
}

func (c *countingJournal) Reserve(ctx context.Context, k types.CallKey, tool string, fp stores.Fingerprint, args json.RawMessage) (stores.Entry, bool, error) {
	c.reserves++
	return c.Journal.Reserve(ctx, k, tool, fp, args)
}

func (c *countingJournal) Complete(ctx context.Context, k types.CallKey, res types.ToolResult) error {
	c.completes++
	return c.Journal.Complete(ctx, k, res)
}

func bookingSpecs() map[string]types.ToolSpec {
	return map[string]types.ToolSpec{
		"create_booking": {Name: "create_booking", Effect: types.SideEffect},
		"get_booking":    {Name: "get_booking", Effect: types.ReadOnly},
	}
}

func lookupOf(specs map[string]types.ToolSpec) SpecLookup {
	return func(name string) (types.ToolSpec, bool) {
		s, ok := specs[name]
		return s, ok
	}
}

type failReserve struct{ stores.Journal }

func newFailReserve() failReserve { return failReserve{stores.NewMemoryJournal()} }

func (failReserve) Reserve(context.Context, types.CallKey, string, stores.Fingerprint, json.RawMessage) (stores.Entry, bool, error) {
	return stores.Entry{}, false, stores.ErrJournalFingerprintMismatch
}

type failComplete struct{ stores.Journal }

func newFailComplete() failComplete { return failComplete{stores.NewMemoryJournal()} }

func (failComplete) Complete(context.Context, types.CallKey, types.ToolResult) error {
	return errors.New("complete write failed")
}

func toolCall(name, id, args string) types.ToolUse {
	return types.ToolUse{ID: id, Name: name, Args: jsontext.Value(args)}
}

func TestJournalIntent(t *testing.T) {
	t.Run("stores.late-commit", func(t *testing.T) {
		j := &countingJournal{Journal: stores.NewMemoryJournal()}
		calls := 0
		tool := chains.ToolFunc(func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			calls++
			if calls == 1 {
				return types.ToolResult{Outcome: types.Unknown, Error: &types.ToolError{Kind: types.OutcomeUnknown, Message: "timeout"}}, nil
			}
			return types.ToolResult{Outcome: types.Succeeded}, nil
		})
		step := Journal(j, WithJournalSpecs(lookupOf(bookingSpecs())))(tool)
		ctx := context.Background()
		first, err := step(ctx, toolCall("create_booking", "c1", `{"room":7}`))
		if err != nil {
			t.Fatalf("first call: %v", err)
		}
		if first.Outcome != types.Unknown {
			t.Fatalf("first result outcome = %v, want Unknown", first.Outcome)
		}
		second, err := step(ctx, toolCall("create_booking", "c2", `{"room":7}`))
		if err != nil {
			t.Fatalf("second call: %v", err)
		}
		if second.Outcome != types.Succeeded {
			t.Fatalf("second result outcome = %v, want Succeeded", second.Outcome)
		}
		if calls != 2 {
			t.Fatalf("tool calls = %d, want 2", calls)
		}
		entries, err := j.ByFingerprint(ctx, "", CanonicalFingerprint("create_booking", json.RawMessage(`{"room":7}`)))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 {
			t.Fatalf("entries = %d, want 1", len(entries))
		}
		if entries[0].Key != "c1" {
			t.Fatalf("pinned key = %q, want c1", entries[0].Key)
		}
		if entries[0].State != stores.Completed {
			t.Fatalf("entry state = %v, want Completed", entries[0].State)
		}
	})

	t.Run("stores.fingerprint-after-compaction", func(t *testing.T) {
		j := &countingJournal{Journal: stores.NewMemoryJournal()}
		calls := 0
		tool := chains.ToolFunc(func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			calls++
			return types.ToolResult{Outcome: types.Succeeded}, nil
		})
		step := Journal(j, WithJournalSpecs(lookupOf(bookingSpecs())))(tool)
		ctx := context.Background()
		if _, err := step(ctx, toolCall("create_booking", "c1", `{"room":7}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := step(ctx, toolCall("create_booking", "c2", `{"room":7}`)); err != nil {
			t.Fatal(err)
		}
		if calls != 2 {
			t.Fatalf("tool calls = %d, want 2 (completed side effect is not replayed)", calls)
		}
		entries, _ := j.ByFingerprint(ctx, "", CanonicalFingerprint("create_booking", json.RawMessage(`{"room":7}`)))
		if len(entries) != 2 {
			t.Fatalf("entries = %d, want 2 under distinct keys", len(entries))
		}
	})

	t.Run("stores.crash-window", func(t *testing.T) {
		mem := stores.NewMemoryJournal()
		j := &countingJournal{Journal: mem}
		ctx := context.Background()
		fp := CanonicalFingerprint("create_booking", json.RawMessage(`{"room":7}`))
		if _, _, err := mem.Reserve(ctx, types.CallKey{CallID: "c1"}, "create_booking", fp, nil); err != nil {
			t.Fatal(err)
		}
		var sawKey string
		tool := chains.ToolFunc(func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			k, ok := gohan.IdempotencyKey(ctx)
			if !ok {
				t.Error("idempotency key missing in retry ctx")
			}
			sawKey = k
			return types.ToolResult{Outcome: types.Succeeded}, nil
		})
		step := Journal(j, WithJournalSpecs(lookupOf(bookingSpecs())))(tool)
		if _, err := step(ctx, toolCall("create_booking", "c2", `{"room":7}`)); err != nil {
			t.Fatal(err)
		}
		if sawKey != "c1" {
			t.Fatalf("retry idempotency key = %q, want c1", sawKey)
		}
		entries, _ := mem.ByFingerprint(ctx, "", fp)
		if len(entries) != 1 || entries[0].Key != "c1" || entries[0].State != stores.Completed {
			t.Fatalf("entry = %+v, want c1 Completed", entries)
		}
	})

	t.Run("tools.initial-and-replay-key-stable", func(t *testing.T) {
		fc := newFailComplete()
		ctx := context.Background()
		calls := 0
		keys := map[string]string{}
		had := map[string]bool{}
		tool := chains.ToolFunc(func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			calls++
			keys[call.ID], had[call.ID] = gohan.IdempotencyKey(ctx)
			return types.ToolResult{Outcome: types.Succeeded}, nil
		})
		step := Journal(fc, WithJournalSpecs(lookupOf(bookingSpecs())))(tool)
		first, err := step(ctx, toolCall("create_booking", "c1", `{"room":7}`))
		if err != nil {
			t.Fatalf("initial call: %v", err)
		}
		if first.Outcome != types.Unknown {
			t.Fatalf("initial outcome = %v, want Unknown with the completion lost", first.Outcome)
		}
		recovery := Journal(fc.Journal, WithJournalSpecs(lookupOf(bookingSpecs())))(tool)
		second, err := recovery(ctx, toolCall("create_booking", "c2", `{"room":7}`))
		if err != nil {
			t.Fatalf("replay: %v", err)
		}
		if second.Outcome != types.Succeeded {
			t.Fatalf("replay outcome = %v, want Succeeded", second.Outcome)
		}
		if !had["c1"] || keys["c1"] == "" {
			t.Fatalf("initial call reached the downstream boundary with key %q (present=%v), want the reserved key", keys["c1"], had["c1"])
		}
		if !had["c2"] || keys["c2"] == "" {
			t.Fatalf("replay reached the downstream boundary with key %q (present=%v), want the reserved key", keys["c2"], had["c2"])
		}
		if keys["c2"] != keys["c1"] {
			t.Fatalf("replay key = %q, want the initial key %q", keys["c2"], keys["c1"])
		}
		fp := CanonicalFingerprint("create_booking", json.RawMessage(`{"room":7}`))
		entries, _ := fc.ByFingerprint(ctx, "", fp)
		if len(entries) != 1 || entries[0].Key != keys["c1"] || entries[0].State != stores.Completed {
			t.Fatalf("entries = %+v, want one %q Completed", entries, keys["c1"])
		}
		third, err := recovery(ctx, toolCall("create_booking", "c3", `{"room":7}`))
		if err != nil {
			t.Fatalf("new call: %v", err)
		}
		if third.Outcome != types.Succeeded {
			t.Fatalf("new call outcome = %v, want Succeeded", third.Outcome)
		}
		if calls != 3 {
			t.Fatalf("tool calls = %d, want 3 (a completed intent must not suppress a genuinely new call)", calls)
		}
	})

	t.Run("reserve fingerprint mismatch fails the call", func(t *testing.T) {
		calls := 0
		tool := chains.ToolFunc(func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			calls++
			return types.ToolResult{Outcome: types.Succeeded}, nil
		})
		step := Journal(newFailReserve(), WithJournalSpecs(lookupOf(bookingSpecs())))(tool)
		res, err := step(context.Background(), toolCall("create_booking", "c1", `{"room":7}`))
		if !errors.Is(err, stores.ErrJournalFingerprintMismatch) {
			t.Fatalf("err = %v, want ErrJournalFingerprintMismatch", err)
		}
		if !reflect.DeepEqual(res, types.ToolResult{}) {
			t.Fatalf("result = %+v, want zero result", res)
		}
		if calls != 0 {
			t.Fatalf("tool calls = %d, want 0", calls)
		}
	})

	t.Run("complete failure yields unknown outcome", func(t *testing.T) {
		journal := newFailComplete()
		calls := 0
		tool := chains.ToolFunc(func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			calls++
			return types.ToolResult{Outcome: types.Succeeded}, nil
		})
		step := Journal(journal, WithJournalSpecs(lookupOf(bookingSpecs())))(tool)
		res, err := step(context.Background(), toolCall("create_booking", "c1", `{"room":7}`))
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if res.Outcome != types.Unknown {
			t.Fatalf("outcome = %v, want Unknown", res.Outcome)
		}
		if calls != 1 {
			t.Fatalf("tool calls = %d, want 1", calls)
		}
	})

	t.Run("tools.governed-error-outcome-failed", func(t *testing.T) {
		j := &countingJournal{Journal: stores.NewMemoryJournal()}
		tool := chains.ToolFunc(func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			return types.ToolResult{}, errors.New("boom")
		})
		step := Journal(j, WithJournalSpecs(lookupOf(bookingSpecs())))(tool)
		ctx := context.Background()
		res, err := step(ctx, toolCall("create_booking", "c1", `{"room":7}`))
		if err == nil || err.Error() != "boom" {
			t.Fatalf("err = %v, want boom unchanged", err)
		}
		if !reflect.DeepEqual(res, types.ToolResult{}) {
			t.Fatalf("result = %+v, want zero result: the driver synthesizes the failed result", res)
		}
		if j.completes != 1 {
			t.Fatalf("journal completes = %d, want 1", j.completes)
		}
		entries, ferr := j.ByFingerprint(ctx, "", CanonicalFingerprint("create_booking", json.RawMessage(`{"room":7}`)))
		if ferr != nil {
			t.Fatal(ferr)
		}
		if len(entries) != 1 || entries[0].State != stores.Completed {
			t.Fatalf("entries = %+v, want one Completed entry", entries)
		}
		got := entries[0].Result
		if got.ID != entries[0].Key || got.Outcome != types.Failed {
			t.Fatalf("recorded result = %+v, want Failed under the pinned key %q", got, entries[0].Key)
		}
		if got.Error == nil || got.Error.Kind != types.Permanent || got.Error.Message != runtime.NotExecutedPrefix+"boom" {
			t.Fatalf("recorded error = %+v, want Permanent %q", got.Error, runtime.NotExecutedPrefix+"boom")
		}
	})

	t.Run("governed-control-errors-stay-reserved", func(t *testing.T) {
		control := []error{
			context.Canceled,
			&types.SuspendError{Reason: types.Preempted},
			&types.AbortError{Reason: "simulated mid-batch failure"},
			&types.HandoffError{Context: types.HandoffContext{Reason: "needs owner"}},
			&types.LimitExceededError{Limit: "MaxWallClock", Value: 12},
			&types.GuardBlockedError{Stage: types.StageToolResult, Reason: "disallowed"},
		}
		for _, cerr := range control {
			t.Run(cerr.Error(), func(t *testing.T) {
				j := &countingJournal{Journal: stores.NewMemoryJournal()}
				tool := chains.ToolFunc(func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
					return types.ToolResult{}, cerr
				})
				step := Journal(j, WithJournalSpecs(lookupOf(bookingSpecs())))(tool)
				ctx := context.Background()
				res, err := step(ctx, toolCall("create_booking", "c1", `{"room":7}`))
				if !errors.Is(err, cerr) {
					t.Fatalf("err = %v, want the control error unchanged", err)
				}
				if !reflect.DeepEqual(res, types.ToolResult{}) {
					t.Fatalf("result = %+v, want zero result", res)
				}
				if j.completes != 0 {
					t.Fatalf("journal completes = %d, want 0", j.completes)
				}
				entries, ferr := j.ByFingerprint(ctx, "", CanonicalFingerprint("create_booking", json.RawMessage(`{"room":7}`)))
				if ferr != nil {
					t.Fatal(ferr)
				}
				if len(entries) != 1 || entries[0].State != stores.Reserved {
					t.Fatalf("entries = %+v, want the reservation left open", entries)
				}
			})
		}
	})

	t.Run("governed-cancelled-run-stays-reserved", func(t *testing.T) {
		j := &countingJournal{Journal: stores.NewMemoryJournal()}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		tool := chains.ToolFunc(func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			cancel()
			return types.ToolResult{}, errors.New("boom")
		})
		step := Journal(j, WithJournalSpecs(lookupOf(bookingSpecs())))(tool)
		res, err := step(ctx, toolCall("create_booking", "c1", `{"room":7}`))
		if err == nil || err.Error() != "boom" {
			t.Fatalf("err = %v, want boom unchanged", err)
		}
		if !reflect.DeepEqual(res, types.ToolResult{}) {
			t.Fatalf("result = %+v, want zero result", res)
		}
		if j.completes != 0 {
			t.Fatalf("journal completes = %d, want 0", j.completes)
		}
		entries, ferr := j.ByFingerprint(context.Background(), "", CanonicalFingerprint("create_booking", json.RawMessage(`{"room":7}`)))
		if ferr != nil {
			t.Fatal(ferr)
		}
		if len(entries) != 1 || entries[0].State != stores.Reserved {
			t.Fatalf("entries = %+v, want the reservation left open", entries)
		}
	})

	t.Run("canonical fingerprint", func(t *testing.T) {
		a := CanonicalFingerprint("create_booking", json.RawMessage(`{"b":1,"a":2}`))
		b := CanonicalFingerprint("create_booking", json.RawMessage(`{"a":2, "b":1}`))
		if a != b {
			t.Fatalf("fingerprints differ across key order: %s vs %s", a, b)
		}
		if a == CanonicalFingerprint("create_booking", json.RawMessage(`{"a":3,"b":1}`)) {
			t.Fatal("different args produced the same fingerprint")
		}
		if !strings.HasPrefix(string(a), "exact-v1:") {
			t.Fatalf("fingerprint %q, want the exact-v1 version prefix", a)
		}
		n92 := CanonicalFingerprint("create_booking", json.RawMessage(`{"b":1,"a":9007199254740992}`))
		if n92 == CanonicalFingerprint("create_booking", json.RawMessage(`{"b":1,"a":9007199254740993}`)) {
			t.Fatal("adjacent integers produced the same fingerprint")
		}
		if e := CanonicalFingerprint("create_booking", json.RawMessage(`{"b":1,"a":1e2}`)); e != CanonicalFingerprint("create_booking", json.RawMessage(`{"b":1,"a":100.0}`)) {
			t.Fatalf("decimal-equivalent args produced different fingerprints: %s", e)
		}
	})
}
