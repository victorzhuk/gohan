package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestScheduleContainsPanickingToolInParallelBatch(t *testing.T) {
	cfg := SchedulerConfig{Parallel: true, MaxParallel: 4}
	cfg.EffectOf = func(types.ToolUse) types.Effect { return types.ReadOnly }
	exec := func(_ context.Context, call types.ToolUse) (types.ToolResult, error) {
		if call.ID == "boom" {
			panic("detonate")
		}
		return types.ToolResult{ID: call.ID, Outcome: types.Succeeded}, nil
	}
	calls := []types.ToolUse{
		{ID: "boom", Name: "boom"},
		{ID: "ok1", Name: "ok1"},
		{ID: "ok2", Name: "ok2"},
	}
	res, err := Schedule(t.Context(), calls, exec, cfg)
	if err == nil {
		t.Fatal("Schedule: want error for the panicking call, got nil")
	}
	var step *types.StepError
	if !errors.As(err, &step) || step.Step != "boom" || !strings.Contains(step.Err.Error(), "detonate") {
		t.Fatalf("err = %v, want a step error naming boom and the panic value", err)
	}
	if res[0].ID != "boom" || res[0].Outcome != types.Failed || res[0].Error == nil || res[0].Error.Kind != types.Permanent {
		t.Fatalf("result 0 = %+v, want Failed(Permanent) for boom", res[0])
	}
	if !strings.Contains(res[0].Error.Message, "boom") || !strings.Contains(res[0].Error.Message, "detonate") {
		t.Fatalf("result 0 message = %q, want tool name and panic value", res[0].Error.Message)
	}
	for i, id := range []string{"ok1", "ok2"} {
		if res[i+1].ID != id || res[i+1].Outcome != types.Succeeded {
			t.Fatalf("result %d = %+v, want Succeeded for %s", i+1, res[i+1], id)
		}
	}
}

func TestScheduleContainsPanickingToolSequential(t *testing.T) {
	cfg := SchedulerConfig{}
	cfg.EffectOf = func(types.ToolUse) types.Effect { return types.SideEffect }
	exec := func(_ context.Context, call types.ToolUse) (types.ToolResult, error) {
		if call.ID == "boom" {
			panic("detonate")
		}
		return types.ToolResult{ID: call.ID, Outcome: types.Succeeded}, nil
	}
	calls := []types.ToolUse{{ID: "boom", Name: "boom"}, {ID: "ok", Name: "ok"}}
	res, err := Schedule(t.Context(), calls, exec, cfg)
	if err == nil {
		t.Fatal("Schedule: want error for the panicking call, got nil")
	}
	var step *types.StepError
	if !errors.As(err, &step) || step.Step != "boom" || !strings.Contains(step.Err.Error(), "detonate") {
		t.Fatalf("err = %v, want a step error naming boom and the panic value", err)
	}
	if res[0].ID != "boom" || res[0].Outcome != types.Failed || res[0].Error == nil || res[0].Error.Kind != types.Permanent {
		t.Fatalf("result 0 = %+v, want Failed(Permanent) for boom", res[0])
	}
	if res[1].ID != "ok" || res[1].Outcome != types.Succeeded {
		t.Fatalf("result 1 = %+v, want Succeeded for ok", res[1])
	}
}

func TestScheduleContainsPanickingSideEffectInParallelMode(t *testing.T) {
	cfg := SchedulerConfig{Parallel: true, MaxParallel: 4}
	effects := map[string]types.Effect{"read": types.ReadOnly, "boom": types.SideEffect}
	cfg.EffectOf = func(call types.ToolUse) types.Effect { return effects[call.Name] }
	exec := func(_ context.Context, call types.ToolUse) (types.ToolResult, error) {
		if call.ID == "boom" {
			panic("detonate")
		}
		return types.ToolResult{ID: call.ID, Outcome: types.Succeeded}, nil
	}
	calls := []types.ToolUse{{ID: "read", Name: "read"}, {ID: "boom", Name: "boom"}}
	res, err := Schedule(t.Context(), calls, exec, cfg)
	if err == nil {
		t.Fatal("Schedule: want error for the panicking call, got nil")
	}
	var step *types.StepError
	if !errors.As(err, &step) || step.Step != "boom" {
		t.Fatalf("err = %v, want a step error naming boom", err)
	}
	if res[0].ID != "read" || res[0].Outcome != types.Succeeded {
		t.Fatalf("result 0 = %+v, want Succeeded for read", res[0])
	}
	if res[1].ID != "boom" || res[1].Outcome != types.Failed || res[1].Error == nil || res[1].Error.Kind != types.Permanent {
		t.Fatalf("result 1 = %+v, want Failed(Permanent) for boom", res[1])
	}
}

func TestScheduleFailedSideEffectStaysReserved(t *testing.T) {
	j := stores.NewMemoryJournal()
	cfg := SchedulerConfig{
		EffectOf:    func(types.ToolUse) types.Effect { return types.SideEffect },
		Journal:     j,
		Key:         func(call types.ToolUse) types.CallKey { return types.CallKey{SessionID: "s", CallID: call.ID} },
		Fingerprint: func(types.ToolUse) stores.Fingerprint { return "fp" },
	}
	attempts := 0
	exec := func(_ context.Context, call types.ToolUse) (types.ToolResult, error) {
		if call.ID != "charge" {
			return types.ToolResult{ID: call.ID, Outcome: types.Succeeded}, nil
		}
		attempts++
		if attempts == 1 {
			return types.ToolResult{}, errors.New("context deadline exceeded")
		}
		return types.ToolResult{ID: call.ID, Outcome: types.Succeeded}, nil
	}
	calls := []types.ToolUse{{ID: "charge", Name: "charge"}, {ID: "note", Name: "note"}}

	res, err := Schedule(t.Context(), calls, exec, cfg)
	if err == nil {
		t.Fatal("first Schedule: want error for the failed call, got nil")
	}
	if attempts != 1 {
		t.Fatalf("charge attempts = %d, want 1", attempts)
	}
	if res[1].ID != "note" || res[1].Outcome != types.Succeeded {
		t.Fatalf("result for note = %+v, want Succeeded", res[1])
	}
	entries, ferr := j.ByFingerprint(t.Context(), "s", "fp")
	if ferr != nil {
		t.Fatal(ferr)
	}
	reserved, completed := false, false
	for _, e := range entries {
		if e.Key != "charge" {
			if e.Key == "note" && e.State == stores.Completed && e.Result.Outcome == types.Succeeded {
				completed = true
			}
			continue
		}
		if e.State == stores.Completed {
			t.Fatalf("failed call journaled a completed entry: %+v", e)
		}
		if e.State == stores.Reserved && e.Tool == "charge" {
			reserved = true
		}
	}
	if !reserved {
		t.Fatal("failed call left no Reserved journal entry")
	}
	if !completed {
		t.Fatal("successful call did not complete its journal entry")
	}

	// A re-drive re-executes the pinned call and completes it once.
	res, err = Schedule(t.Context(), calls, exec, cfg)
	if err != nil {
		t.Fatalf("re-drive: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("charge attempts after re-drive = %d, want 2", attempts)
	}
	if res[0].ID != "charge" || res[0].Outcome != types.Succeeded {
		t.Fatalf("re-driven result for charge = %+v, want Succeeded", res[0])
	}
	entries, ferr = j.ByFingerprint(t.Context(), "s", "fp")
	if ferr != nil {
		t.Fatal(ferr)
	}
	for _, e := range entries {
		if e.Key != "charge" {
			continue
		}
		if e.State != stores.Completed || e.Result.Outcome != types.Succeeded {
			t.Fatalf("charge entry after re-drive = %+v, want Completed(Succeeded)", e)
		}
	}
}

// portJournal mirrors the Journal port the resume path reconciles against:
// created=true for a new key, and Unknown lists the session's Reserved
// entries, the way the postgres journal implements it.
type portJournal struct {
	mu      sync.Mutex
	entries map[types.CallKey]stores.Entry
}

func newPortJournal() *portJournal {
	return &portJournal{entries: map[types.CallKey]stores.Entry{}}
}

func (j *portJournal) Reserve(_ context.Context, k types.CallKey, tool string, fp stores.Fingerprint, args json.RawMessage) (stores.Entry, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if e, ok := j.entries[k]; ok {
		return e, false, nil
	}
	e := stores.Entry{
		State:       stores.Reserved,
		Fingerprint: fp,
		Tool:        tool,
		Key:         k.CallID,
		Args:        append(json.RawMessage(nil), args...),
	}
	j.entries[k] = e
	return e, true, nil
}

func (j *portJournal) Complete(_ context.Context, k types.CallKey, res types.ToolResult) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	e, ok := j.entries[k]
	if !ok {
		return stores.ErrJournalCompleteMissed
	}
	e.State = stores.Completed
	e.Result = res
	j.entries[k] = e
	return nil
}

func (j *portJournal) ByFingerprint(_ context.Context, sessionID string, fp stores.Fingerprint) ([]stores.Entry, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []stores.Entry
	for k, e := range j.entries {
		if k.SessionID == sessionID && e.Fingerprint == fp {
			out = append(out, e)
		}
	}
	return out, nil
}

func (j *portJournal) Unknown(_ context.Context, sessionID string) ([]stores.Entry, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []stores.Entry
	for k, e := range j.entries {
		if k.SessionID == sessionID && e.State == stores.Reserved {
			out = append(out, e)
		}
	}
	return out, nil
}

type verifyFunc func(ctx context.Context, tool string, args json.RawMessage, key types.CallKey, res types.ToolResult) (types.ToolResult, bool, error)

func (f verifyFunc) Reconcile(ctx context.Context, tool string, args json.RawMessage, key types.CallKey, res types.ToolResult) (types.ToolResult, bool, error) {
	return f(ctx, tool, args, key, res)
}

func TestScheduleReservedEntryReconcilesOnResume(t *testing.T) {
	j := newPortJournal()
	cfg := SchedulerConfig{
		EffectOf:    func(types.ToolUse) types.Effect { return types.SideEffect },
		Journal:     j,
		Key:         func(call types.ToolUse) types.CallKey { return types.CallKey{SessionID: "s", CallID: call.ID} },
		Fingerprint: func(types.ToolUse) stores.Fingerprint { return "fp" },
	}
	exec := func(_ context.Context, call types.ToolUse) (types.ToolResult, error) {
		return types.ToolResult{}, errors.New("connection reset before the response")
	}
	calls := []types.ToolUse{{ID: "charge", Name: "charge", Args: json.RawMessage(`{"amount":1}`)}}
	if _, err := Schedule(t.Context(), calls, exec, cfg); err == nil {
		t.Fatal("Schedule: want error for the failed call, got nil")
	}

	// The resume path enumerates the session's Reserved entries and
	// settles each through Verify; the reconciled outcome is the
	// verifier's answer, never the zero result the entry carries.
	unknowns, uerr := j.Unknown(t.Context(), "s")
	if uerr != nil {
		t.Fatal(uerr)
	}
	if len(unknowns) != 1 || unknowns[0].State != stores.Reserved || unknowns[0].Tool != "charge" {
		t.Fatalf("unknown set = %+v, want the Reserved charge entry", unknowns)
	}
	e := unknowns[0]
	settled := false
	v := verifyFunc(func(_ context.Context, tool string, args json.RawMessage, key types.CallKey, res types.ToolResult) (types.ToolResult, bool, error) {
		if tool != "charge" || string(args) != `{"amount":1}` {
			return types.ToolResult{}, false, nil
		}
		if res.ID != "" || res.Error != nil {
			t.Errorf("verify saw %+v, want the entry's untouched zero result", res)
		}
		settled = true
		return types.ToolResult{ID: "charge", Outcome: types.Succeeded}, true, nil
	})
	verified, ok, rerr := v.Reconcile(t.Context(), e.Tool, e.Args, types.CallKey{SessionID: "s", CallID: e.Key + "/verify"}, e.Result)
	if rerr != nil || !ok || !settled {
		t.Fatalf("reconcile: ok=%v settled=%v err=%v", ok, settled, rerr)
	}
	if verified.Outcome != types.Succeeded || verified.ID != "charge" {
		t.Fatalf("reconciled result = %+v, want the verified success", verified)
	}

	// A later attempt against the same key replays the completed entry
	// without executing.
	if cerr := j.Complete(t.Context(), types.CallKey{SessionID: "s", CallID: "charge"}, verified); cerr != nil {
		t.Fatalf("complete: %v", cerr)
	}
	noExec := func(context.Context, types.ToolUse) (types.ToolResult, error) {
		t.Error("completed entry re-executed")
		return types.ToolResult{}, nil
	}
	res, err := Schedule(t.Context(), calls, noExec, cfg)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if res[0].Outcome != types.Succeeded || res[0].ID != "charge" {
		t.Fatalf("replayed result = %+v, want the recorded success", res[0])
	}
}
