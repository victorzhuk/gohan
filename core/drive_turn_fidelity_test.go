package gohan

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"iter"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

var errAppendFailed = errors.New("append storage unavailable")

// recAppender is a HistoryAppender over durable in-memory state: it
// assigns record ids, tracks the store version and can fail the nth
// append call to simulate a persistence outage.
type recAppender struct {
	msgs    []types.Message
	version int64
	seq     int
	calls   int
	failOn  func(call int) bool
}

func (a *recAppender) Append(_ context.Context, expected int64, msgs ...types.Message) (int64, error) {
	a.calls++
	if a.failOn != nil && a.failOn(a.calls) {
		return 0, errAppendFailed
	}
	if expected != a.version {
		return 0, fmt.Errorf("append at version %d: %w", expected, types.ErrVersionConflict)
	}
	for i := range msgs {
		a.seq++
		msgs[i].ID = fmt.Sprintf("m-%d", a.seq)
	}
	a.msgs = append(a.msgs, msgs...)
	a.version += int64(len(msgs))
	return a.version, nil
}

// stateCapture wraps a runtime and keeps the state its last successful
// Step returned, so a test reads the durable driver record the effects
// wrote without reaching into the lifecycle.
type stateCapture struct {
	runtime.Runtime
	last runtime.State
}

func (c *stateCapture) Step(ctx context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
	out, evs, status, err := c.Runtime.Step(ctx, st)
	c.last = out
	return out, evs, status, err
}

// fidelityDrive is the production driver helper: it binds a turnConfig
// into nativeRun, drives it through DriveLifecycle over a native runtime
// and keeps the durable seams a test asserts on.
type fidelityDrive struct {
	cfg     turnConfig
	history []types.Message
	app     *recAppender
	lc      *Lifecycle
	cap     *stateCapture
}

func newNativeDrive(cfg turnConfig, history []types.Message) *fidelityDrive {
	if cfg.limits == (types.RunLimits{}) {
		cfg.limits = types.InteractiveLimits
	}
	return &fidelityDrive{
		cfg:     cfg,
		history: history,
		cap:     &stateCapture{Runtime: runtime.NewNative()},
	}
}

func (d *fidelityDrive) withAppender(app *recAppender) *fidelityDrive {
	d.app = app
	return d
}

func (d *fidelityDrive) withLifecycle(lc *Lifecycle) *fidelityDrive {
	d.lc = lc
	return d
}

func (d *fidelityDrive) drive(ctx context.Context) ([]types.Event, error) {
	ag := nativeRun(d.cfg, d.history, nil)
	ag.Save = func(context.Context, stores.Checkpoint) (types.ResumeToken, error) {
		return types.ResumeToken("t"), nil
	}
	lc := d.lc
	if lc == nil && d.app != nil {
		lc = NewLifecycle(WithLifecycleAppender(d.app))
	}
	return driveTurnCollect(func(y func(types.Event, error) bool) {
		for ev, err := range DriveLifecycle(ctx, lc, d.cap, ag) {
			y(ev, err)
		}
	})
}

// resumeDrive re-drives a checkpoint state through DriveResume over a
// fresh env restored from the given history, the checkpoint-start path a
// crash recovery takes.
func resumeDrive(t *testing.T, ctx context.Context, cfg turnConfig, history []types.Message, st runtime.State, apps ...HistoryAppender) ([]types.Event, error) {
	t.Helper()
	if len(apps) > 0 {
		ctx = withHistoryAppender(ctx, apps[0])
	}
	ag := nativeRun(cfg, history, nil)
	cap := &stateCapture{Runtime: runtime.NewNative()}
	return driveTurnCollect(func(y func(types.Event, error) bool) {
		for ev, err := range DriveResume(ctx, cap, ag, st, stores.ResumeInput{}) {
			y(ev, err)
		}
	})
}

// truncRecorder counts the truncation decisions the driver consulted and
// records the attempt it asked about.
type truncRecorder struct {
	calls       int
	lastAttempt int
	allowance   int
}

func (tr *truncRecorder) decide(allowance int) func(types.ToolUse, types.FinishReason, int) (int, *types.ToolResult, error) {
	tr.allowance = allowance
	return func(tu types.ToolUse, _ types.FinishReason, attempt int) (int, *types.ToolResult, error) {
		tr.calls++
		tr.lastAttempt = attempt
		res := types.ToolResult{
			ID:      tu.ID,
			Content: []types.Block{types.Text{Text: "truncated"}},
			Outcome: types.Failed,
			Error:   &types.ToolError{Kind: types.Permanent, Message: "truncated"},
		}
		return tr.allowance, &res, nil
	}
}

// failTool is a SideEffect tool whose execution fails with an ordinary
// non-control error.
type failTool struct {
	ran int
}

func (t *failTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "fail_tool", Effect: types.SideEffect}
}

func (t *failTool) Call(_ context.Context, _ jsontext.Value) (types.ToolResult, error) {
	t.ran++
	return types.ToolResult{}, errors.New("boom")
}

func retryMetaCount(msgs []types.Message) int {
	n := 0
	for _, m := range msgs {
		if _, ok := m.Meta[metaRetry]; ok {
			n++
		}
	}
	return n
}

func retryMetaOf(t *testing.T, m types.Message) retryRecord {
	t.Helper()
	raw, ok := m.Meta[metaRetry]
	if !ok {
		t.Fatalf("message %s carries no retry meta", m.ID)
	}
	rec, ok := retryRecordFrom(raw)
	if !ok {
		t.Fatalf("message %s carries an undecodable retry meta", m.ID)
	}
	return rec
}

func backendRetryOf(t *testing.T, st runtime.State) *nativeRetry {
	t.Helper()
	b, err := decodeNativeBackend(st)
	if err != nil {
		t.Fatalf("decode backend: %v", err)
	}
	if b.Driver == nil {
		return nil
	}
	return b.Driver.Retry
}

func blockCounts(msgs []types.Message) (uses, results map[string]int) {
	uses = map[string]int{}
	results = map[string]int{}
	for _, m := range msgs {
		for _, b := range m.Blocks {
			switch blk := b.(type) {
			case types.ToolUse:
				uses[blk.ID]++
			case types.ToolResult:
				results[blk.ID]++
			}
		}
	}
	return uses, results
}

func TestTurnLoopFidelity(t *testing.T) {
	t.Run("tools.governed-error-outcome-failed", func(t *testing.T) {
		tel := &fakeTelemetry{}
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "fail_tool"), {Finish: types.FinishToolUse}},
			{turnTextChunk("done")},
		}}
		tool := &failTool{}
		execCalls := 0
		cfg := turnConfig{
			model:    m.model(),
			assemble: turnAssemble(nil),
			tools:    turnToolset(tool),
			maxTurns: 6,
			exec: func(context.Context, types.ToolUse) (types.ToolResult, error) {
				execCalls++
				return types.ToolResult{}, errors.New("boom")
			},
		}
		app := &recAppender{}
		d := newNativeDrive(cfg, nil).withAppender(app)
		var sinkEvs []types.Event
		evs, err := d.drive(types.WithSink(types.WithTelemetry(runInfoCtx(), tel), sinkInto(&sinkEvs)))
		if err != nil {
			t.Fatalf("drive: %v", err)
		}
		var finished *types.ToolFinished
		for _, ev := range sinkEvs {
			if fin, ok := ev.(types.ToolFinished); ok && fin.Result.ID == "c1" {
				finished = &fin
			}
		}
		if finished == nil {
			t.Fatalf("no ToolFinished for c1 in %v", evs)
		}
		if finished.Result.Outcome != types.Failed {
			t.Fatalf("ToolFinished outcome = %v, want Failed", finished.Result.Outcome)
		}
		if finished.Result.Error == nil || finished.Result.Error.Kind != types.Permanent {
			t.Fatalf("ToolFinished error = %v, want Permanent", finished.Result.Error)
		}
		var histRes *types.ToolResult
		for _, msg := range app.msgs {
			for _, b := range msg.Blocks {
				if res, ok := b.(types.ToolResult); ok && res.ID == "c1" {
					histRes = &res
				}
			}
		}
		if histRes == nil {
			t.Fatalf("history holds no result for c1: %+v", app.msgs)
		}
		if histRes.Outcome != types.Failed || histRes.Error == nil || histRes.Error.Kind != types.Permanent {
			t.Fatalf("history result = %+v, want Failed(Permanent)", histRes)
		}
		if want := runtime.NotExecutedPrefix + "boom"; histRes.Error.Message != want {
			t.Fatalf("history error message = %q, want %q", histRes.Error.Message, want)
		}
		b, err := decodeNativeBackend(d.cap.last)
		if err != nil {
			t.Fatalf("decode backend: %v", err)
		}
		if b.Driver == nil || b.Driver.Batch == nil || len(b.Driver.Batch.Results) == 0 {
			t.Fatalf("backend record = %+v, want a settled batch", b)
		}
		if rec := b.Driver.Batch.Results[0]; rec.ID != "c1" || rec.Outcome != types.Failed {
			t.Fatalf("recorded result = %+v, want Failed for c1", rec)
		}
		span := tel.span(t, SpanTool)
		if got := tel.attr(t, span, types.KeyToolOutcome).Value; got != "failed:permanent" {
			t.Fatalf("tool span outcome = %v, want failed:permanent", got)
		}
		if !span.ended {
			t.Fatal("tool span never ended")
		}
		if execCalls != 1 {
			t.Fatalf("governed exec ran %d times, want 1", execCalls)
		}
	})

	t.Run("governed-control-error-propagates", func(t *testing.T) {
		env := &turnEnv{}
		call := types.ToolUse{ID: "c1", Name: "echo", Args: jsontext.Value(`{}`)}
		cases := []struct {
			name  string
			cause error
		}{
			{"suspend", &types.SuspendError{Token: types.ResumeToken("tok"), Reason: types.AwaitingControl}},
			{"guard", &types.GuardBlockedError{Stage: types.StageToolResult, Reason: "guard policy"}},
			{"canceled", context.Canceled},
		}
		for _, tc := range cases {
			exec := func(context.Context, types.ToolUse) (types.ToolResult, error) {
				return types.ToolResult{}, tc.cause
			}
			res, err := governedAskExec(context.Background(), env, exec, call)
			switch want := tc.cause.(type) {
			case *types.SuspendError:
				var got *types.SuspendError
				if !errors.As(err, &got) || got != want {
					t.Errorf("%s: err = %v, want the suspend error propagated unchanged", tc.name, err)
				}
			case *types.GuardBlockedError:
				var got *types.GuardBlockedError
				if !errors.As(err, &got) || got != want {
					t.Errorf("%s: err = %v, want the guard error propagated unchanged", tc.name, err)
				}
			default:
				if !errors.Is(err, tc.cause) {
					t.Errorf("%s: err = %v, want context.Canceled propagated unchanged", tc.name, err)
				}
			}
			if res.ID != "" || len(res.Content) != 0 || res.Error != nil || res.Outcome == types.Failed {
				t.Errorf("%s: result = %+v, want a zero result with no synthesized Failed(Permanent)", tc.name, res)
			}
		}
	})

	t.Run("runtime.provider-error-kept-on-append-failure", func(t *testing.T) {
		cause := &types.ModelError{Class: types.ClassPermanent, Provider: "test", Err: errors.New("provider blew up")}
		model := func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				if !yield(turnTextChunk("part"), nil) {
					return
				}
				yield(types.ModelChunk{}, cause)
			}
		}
		cfg := turnConfig{model: model, assemble: turnAssemble(nil), maxTurns: 6}

		app := &recAppender{failOn: func(int) bool { return true }}
		evs, err := newNativeDrive(cfg, nil).withAppender(app).drive(runInfoCtx())
		if err == nil {
			t.Fatal("drive: err = nil, want the joined failure")
		}
		var me *types.ModelError
		if !errors.As(err, &me) {
			t.Fatalf("err = %v, want the model error discoverable via errors.As", err)
		}
		if !errors.Is(err, cause.Err) {
			t.Fatalf("err = %v, want the provider cause via errors.Is", err)
		}
		if !errors.Is(err, errAppendFailed) {
			t.Fatalf("err = %v, want the append cause via errors.Is", err)
		}
		if !strings.Contains(err.Error(), "append failed partial turn") {
			t.Fatalf("err = %v, want the append failure named", err)
		}
		for _, ev := range evs {
			if _, ok := ev.(types.Done); ok {
				t.Fatalf("event %v, want no Done on a failed drive", ev)
			}
		}
		if app.version != 0 || len(app.msgs) != 0 {
			t.Fatalf("history version %d with %d messages, want the failed write refused", app.version, len(app.msgs))
		}

		// A working store persists the partial turn before the error
		// returns, and the append result's assigned id stays on the
		// working message.
		kept := &recAppender{}
		evs, err = newNativeDrive(cfg, nil).withAppender(kept).drive(runInfoCtx())
		if err == nil {
			t.Fatal("drive: err = nil, want the provider error")
		}
		if !errors.Is(err, cause.Err) || errors.Is(err, errAppendFailed) {
			t.Fatalf("err = %v, want only the provider cause", err)
		}
		if len(kept.msgs) != 1 {
			t.Fatalf("persisted %d partial messages, want 1", len(kept.msgs))
		}
		if kept.msgs[0].ID != "m-1" {
			t.Fatalf("partial message id %q, want the append-assigned m-1", kept.msgs[0].ID)
		}
		for _, ev := range evs {
			if _, ok := ev.(types.Done); ok {
				t.Fatalf("event %v, want no Done on a failed drive", ev)
			}
		}
	})

	t.Run("runtime.production-loop-witness", func(t *testing.T) {
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "push"), {Finish: types.FinishToolUse}},
			{turnTextChunk("done")},
		}}
		app := &recAppender{}
		var usesAtExec, resultsAtExec map[string]int
		cfg := turnConfig{
			model:    m.model(),
			assemble: turnAssemble(nil),
			maxTurns: 6,
			exec: func(_ context.Context, _ types.ToolUse) (types.ToolResult, error) {
				usesAtExec, resultsAtExec = blockCounts(app.msgs)
				return types.ToolResult{Content: []types.Block{types.Text{Text: "pushed"}}, Outcome: types.Succeeded}, nil
			},
		}
		evs, err := newNativeDrive(cfg, nil).withAppender(app).drive(context.Background())
		if err != nil {
			t.Fatalf("drive: %v", err)
		}
		if len(usesAtExec) != 1 || usesAtExec["c1"] != 1 || len(resultsAtExec) != 0 {
			t.Fatalf("at execution the history held uses %v and results %v, want the assistant message with the pending call appended before the batch ran", usesAtExec, resultsAtExec)
		}
		useAt, resultAt := -1, -1
		for i, msg := range app.msgs {
			for _, b := range msg.Blocks {
				switch blk := b.(type) {
				case types.ToolUse:
					if blk.ID == "c1" && useAt < 0 {
						useAt = i
					}
				case types.ToolResult:
					if blk.ID == "c1" && resultAt < 0 {
						resultAt = i
					}
				}
			}
		}
		if useAt < 0 || resultAt <= useAt {
			t.Fatalf("append order use@%d result@%d over %d records, want the pending call's record before the results record", useAt, resultAt, len(app.msgs))
		}
		finished := false
		dones := 0
		for _, ev := range evs {
			switch e := ev.(type) {
			case types.ToolFinished:
				if e.Result.ID == "c1" && e.Result.Outcome == types.Succeeded {
					finished = true
				}
			case types.Done:
				dones++
			}
		}
		if !finished {
			t.Fatalf("consumer saw no successful ToolFinished for c1 in %v", evs)
		}
		if dones != 1 {
			t.Fatalf("run yielded %d Done events in %v, want exactly one", dones, evs)
		}
		done, ok := evs[len(evs)-1].(types.Done)
		if !ok || done.Reason != types.StopCompleted {
			t.Fatalf("last event %v, want Done completed", evs[len(evs)-1])
		}
	})

	t.Run("base-journal-model-step-disabled", func(t *testing.T) {
		base := &baseOnlyJournal{Journal: stores.NewMemoryJournal()}
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{turnTextChunk("")},
			{turnTextChunk("done")},
		}}
		repairs := 0
		cfg := turnConfig{
			model:        m.model(),
			assemble:     turnAssemble(nil),
			maxTurns:     6,
			journal:      base,
			modelJournal: true,
			repair: func(_ string, attempt int) (types.Message, bool, error) {
				if attempt != 1 {
					return types.Message{}, false, nil
				}
				repairs++
				return types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "repair"}}}, true, nil
			},
		}
		app := &recAppender{}
		d := newNativeDrive(cfg, nil).withAppender(app)
		evs, err := d.drive(runInfoCtx())
		if err != nil {
			t.Fatalf("drive: %v", err)
		}
		if done, ok := evs[len(evs)-1].(types.Done); !ok || done.Reason != types.StopCompleted {
			t.Fatalf("last event %v, want Done completed", evs[len(evs)-1])
		}
		if base.reserves != 0 {
			t.Fatalf("base-only journal reserves = %d, want no model step reserve", base.reserves)
		}
		if repairs != 1 {
			t.Fatalf("repair decisions = %d, want 1", repairs)
		}
		if retryMetaCount(app.msgs) != 1 {
			t.Fatalf("retry meta records = %d, want the repair turn in %+v", retryMetaCount(app.msgs), app.msgs)
		}
	})
}

func TestRetryTurnDurability(t *testing.T) {
	t.Run("runtime.retry-turn-persisted", func(t *testing.T) {
		trunc := &truncRecorder{}
		tool := &echoTool{}
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), {Finish: types.FinishMaxTokens}},
			{toolCall("c2", "ghost"), {Finish: types.FinishToolUse}},
		}}
		cfg := turnConfig{
			model:       m.model(),
			assemble:    turnAssemble(nil),
			tools:       turnToolset(tool),
			maxTurns:    6,
			maxTokens:   4096,
			onTruncated: trunc.decide(8192),
		}
		app := &recAppender{}
		d := newNativeDrive(cfg, nil).withAppender(app)
		_, err := d.drive(runInfoCtx())
		if err == nil || !strings.Contains(err.Error(), "script exhausted") {
			t.Fatalf("drive err = %v, want the crash after the retry turn", err)
		}
		if trunc.calls != 1 || trunc.lastAttempt != 1 {
			t.Fatalf("truncation decisions = %d (attempt %d), want one at attempt 1", trunc.calls, trunc.lastAttempt)
		}
		if retryMetaCount(app.msgs) != 1 {
			t.Fatalf("retry meta records = %d, want 1 in %+v", retryMetaCount(app.msgs), app.msgs)
		}
		rec := retryMetaOf(t, app.msgs[0])
		if rec.RunID != "r-1" || rec.Turn != 1 || rec.Truncated != 1 || rec.Repaired != 0 || rec.MaxTokens != 8192 {
			t.Fatalf("retry record = %+v, want r-1 turn 1 truncated 1 max_tokens 8192", rec)
		}
		if app.msgs[0].ID != "m-1" {
			t.Fatalf("retry turn id %q, want the append-assigned m-1", app.msgs[0].ID)
		}
		if got := m.reqs[1].Options.MaxTokens; got != 8192 {
			t.Fatalf("retry allowance %d, want 8192", got)
		}
		if retry := backendRetryOf(t, d.cap.last); retry == nil || retry.Truncated != 1 || retry.MaxTokens != 8192 {
			t.Fatalf("backend retry = %+v, want truncated 1 max_tokens 8192 carried through the batch write", retry)
		}

		// The durable record carries the retry progress; the seeded turn
		// decides how a re-drive re-enters. A stale re-issue replays the
		// recorded turn, a checkpoint seeded at the next turn continues
		// past it, and neither may re-decide or duplicate the durable turn.
		backend := mustEncodeBackend(t, nativeBackend{
			Phase: "model",
			Driver: &nativeProgress{
				Version:   nativeProgressVersion,
				ToolCalls: 1,
				Retry:     &nativeRetry{Truncated: 1, Repaired: 0, MaxTokens: 8192},
			},
		})

		// Stale re-issue: the re-drive re-enters at turn one. The durable
		// turn-one record dedupes the re-issued truncation, the restored
		// allowance holds through the replayed request, and the fresh
		// turn-two truncation is the only new decision.
		st := runtime.State{Turn: 0, HistoryVersion: app.version, Backend: backend}
		trunc2 := &truncRecorder{}
		m2 := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), {Finish: types.FinishMaxTokens}},
			{toolCall("c2", "echo"), {Finish: types.FinishMaxTokens}},
			{turnTextChunk("done")},
		}}
		cfg2 := turnConfig{
			model:       m2.model(),
			assemble:    turnAssemble(nil),
			tools:       turnToolset(tool),
			maxTurns:    6,
			maxTokens:   4096,
			onTruncated: trunc2.decide(16384),
		}
		evs, err := resumeDrive(t, runInfoCtx(), cfg2, app.msgs, st)
		if err != nil {
			t.Fatalf("resume drive: %v", err)
		}
		if done, ok := evs[len(evs)-1].(types.Done); !ok || done.Reason != types.StopCompleted {
			t.Fatalf("last event %v, want Done completed", evs[len(evs)-1])
		}
		if trunc2.calls != 1 || trunc2.lastAttempt != 2 {
			t.Fatalf("re-drive decisions = %d (attempt %d), want the durable turn deduped and one decision at attempt 2", trunc2.calls, trunc2.lastAttempt)
		}
		for _, i := range []int{0, 1} {
			if got := m2.reqs[i].Options.MaxTokens; got != 8192 {
				t.Fatalf("request %d allowance %d, want the stored 8192", i, got)
			}
		}
		if got := m2.reqs[2].Options.MaxTokens; got != 16384 {
			t.Fatalf("re-decided allowance %d, want 16384", got)
		}
		for _, i := range []int{0, 1, 2} {
			_, results := blockCounts(m2.reqs[i].Messages)
			if results["c1"] != 1 {
				t.Fatalf("request %d carries the turn-one truncation result %d times, want exactly once", i, results["c1"])
			}
		}

		// Checkpoint next turn: the drive resumes past the persisted turn,
		// so no decision is consulted, the stored allowance still applies
		// to the first request and the turn-one result travels once.
		st = runtime.State{Turn: 1, HistoryVersion: app.version, Backend: backend}
		trunc3 := &truncRecorder{}
		m3 := &scriptTurns{turns: [][]types.ModelChunk{
			{turnTextChunk("done")},
		}}
		cfg3 := turnConfig{
			model:       m3.model(),
			assemble:    turnAssemble(nil),
			tools:       turnToolset(tool),
			maxTurns:    6,
			maxTokens:   4096,
			onTruncated: trunc3.decide(16384),
		}
		evs, err = resumeDrive(t, runInfoCtx(), cfg3, app.msgs, st)
		if err != nil {
			t.Fatalf("checkpoint drive: %v", err)
		}
		if done, ok := evs[len(evs)-1].(types.Done); !ok || done.Reason != types.StopCompleted {
			t.Fatalf("last event %v, want Done completed", evs[len(evs)-1])
		}
		if trunc3.calls != 0 {
			t.Fatalf("decisions = %d, want none after the persisted turn", trunc3.calls)
		}
		if got := m3.reqs[0].Options.MaxTokens; got != 8192 {
			t.Fatalf("restored allowance %d, want the stored 8192", got)
		}
		_, results := blockCounts(m3.reqs[0].Messages)
		if results["c1"] != 1 {
			t.Fatalf("turn-one truncation result sent %d times, want exactly once", results["c1"])
		}
		if tool.ran != 0 {
			t.Fatalf("truncated tool ran %d times across the drive and both re-drives, want 0", tool.ran)
		}
	})

	t.Run("runtime.retry-turn-append-interrupted", func(t *testing.T) {
		trunc := &truncRecorder{}
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), {Finish: types.FinishMaxTokens}},
		}}
		cfg := turnConfig{
			model:       m.model(),
			assemble:    turnAssemble(nil),
			tools:       turnToolset(&echoTool{}),
			maxTurns:    6,
			maxTokens:   4096,
			onTruncated: trunc.decide(8192),
		}
		app := &recAppender{failOn: func(int) bool { return true }}
		tool := &echoTool{}
		cfg.tools = turnToolset(tool)
		d := newNativeDrive(cfg, nil).withAppender(app)
		_, err := d.drive(runInfoCtx())
		if !errors.Is(err, errAppendFailed) {
			t.Fatalf("drive err = %v, want the append failure", err)
		}
		if len(app.msgs) != 0 || app.version != 0 {
			t.Fatalf("history holds %+v at version %d, want no retry turn", app.msgs, app.version)
		}
		if retry := backendRetryOf(t, d.cap.last); retry != nil {
			t.Fatalf("backend retry = %+v, want no durable progress", retry)
		}

		// The re-drive starts from zero attempt state: the truncation is
		// decided again at attempt 1 and the truncated call never runs.
		trunc2 := &truncRecorder{}
		m2 := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), {Finish: types.FinishMaxTokens}},
			{turnTextChunk("done")},
		}}
		cfg2 := turnConfig{
			model:       m2.model(),
			assemble:    turnAssemble(nil),
			tools:       turnToolset(tool),
			maxTurns:    6,
			maxTokens:   4096,
			onTruncated: trunc2.decide(8192),
		}
		evs, err := newNativeDrive(cfg2, nil).drive(runInfoCtx())
		if err != nil {
			t.Fatalf("re-drive: %v", err)
		}
		if done, ok := evs[len(evs)-1].(types.Done); !ok || done.Reason != types.StopCompleted {
			t.Fatalf("last event %v, want Done completed", evs[len(evs)-1])
		}
		if trunc2.calls != 1 || trunc2.lastAttempt != 1 {
			t.Fatalf("re-drive decisions = %d (attempt %d), want one at attempt 1", trunc2.calls, trunc2.lastAttempt)
		}
		if tool.ran != 0 {
			t.Fatalf("truncated tool ran %d times, want 0", tool.ran)
		}

		// Journal-backed stale replay: the crash window above leaves the
		// model entry completed with the truncation finish and no retry
		// turn. The re-drive replays that entry from the same journal, so
		// the decision runs on the journalled response, the truncated call
		// never executes and the provider is never re-issued for the turn.
		jr := stores.NewMemoryJournal()
		truncJ := &truncRecorder{}
		toolJ := &failTool{}
		mJ := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "fail_tool"), {Finish: types.FinishMaxTokens}},
		}}
		cfgJ := turnConfig{
			model:        mJ.model(),
			assemble:     turnAssemble(nil),
			tools:        turnToolset(toolJ),
			maxTurns:     6,
			maxTokens:    4096,
			onTruncated:  truncJ.decide(8192),
			journal:      jr,
			modelJournal: true,
		}
		appJ := &recAppender{failOn: func(int) bool { return true }}
		dJ := newNativeDrive(cfgJ, nil).withAppender(appJ)
		_, err = dJ.drive(runInfoCtx())
		if !errors.Is(err, errAppendFailed) {
			t.Fatalf("journalled drive err = %v, want the append failure", err)
		}
		if truncJ.calls != 1 || truncJ.lastAttempt != 1 {
			t.Fatalf("journalled decisions = %d (attempt %d), want one at attempt 1", truncJ.calls, truncJ.lastAttempt)
		}
		if toolJ.ran != 0 {
			t.Fatalf("truncated tool ran %d times before the crash, want 0", toolJ.ran)
		}
		entry, created, jerr := jr.Reserve(runInfoCtx(), types.CallKey{SessionID: "s-1", CallID: "model/1"}, "model", modelFingerprint(1), nil)
		if jerr != nil || created {
			t.Fatalf("reserve journalled entry: created=%v err=%v", created, jerr)
		}
		if entry.State != stores.Completed || entry.Finish != types.FinishMaxTokens {
			t.Fatalf("journalled model entry state %v finish %q, want completed at max tokens", entry.State, entry.Finish)
		}

		truncJ2 := &truncRecorder{}
		mJ2 := &scriptTurns{turns: [][]types.ModelChunk{
			{turnTextChunk("done")},
		}}
		cfgJ2 := turnConfig{
			model:        mJ2.model(),
			assemble:     turnAssemble(nil),
			tools:        turnToolset(toolJ),
			maxTurns:     6,
			maxTokens:    4096,
			onTruncated:  truncJ2.decide(8192),
			journal:      jr,
			modelJournal: true,
		}
		appJ2 := &recAppender{}
		dJ2 := newNativeDrive(cfgJ2, nil).withAppender(appJ2)
		evs, err = dJ2.drive(runInfoCtx())
		if err != nil {
			t.Fatalf("journal re-drive: %v", err)
		}
		if done, ok := evs[len(evs)-1].(types.Done); !ok || done.Reason != types.StopCompleted {
			t.Fatalf("last event %v, want Done completed", evs[len(evs)-1])
		}
		if truncJ2.calls != 1 || truncJ2.lastAttempt != 1 {
			t.Fatalf("replay decisions = %d (attempt %d), want one at attempt 1", truncJ2.calls, truncJ2.lastAttempt)
		}
		if toolJ.ran != 0 {
			t.Fatalf("truncated tool ran %d times across the re-drive, want 0", toolJ.ran)
		}
		if len(mJ2.reqs) != 1 {
			t.Fatalf("re-drive issued %d provider calls, want only the post-retry turn", len(mJ2.reqs))
		}
		if got := mJ2.reqs[0].Options.MaxTokens; got != 8192 {
			t.Fatalf("post-retry allowance %d, want the granted 8192", got)
		}
		_, results := blockCounts(mJ2.reqs[0].Messages)
		if results["c1"] != 1 {
			t.Fatalf("post-retry request carries the turn-one truncation result %d times, want exactly once", results["c1"])
		}
		if retryMetaCount(appJ2.msgs) != 1 {
			t.Fatalf("retry meta records = %d, want exactly one appended retry turn", retryMetaCount(appJ2.msgs))
		}
		rec := retryMetaOf(t, appJ2.msgs[0])
		if rec.Turn != 1 || rec.Truncated != 1 || rec.MaxTokens != 8192 {
			t.Fatalf("retry record = %+v, want turn 1 truncated 1 max_tokens 8192", rec)
		}
		if retry := backendRetryOf(t, dJ2.cap.last); retry == nil || retry.Truncated != 1 || retry.MaxTokens != 8192 {
			t.Fatalf("backend retry = %+v, want the replay decision carried through the driver record", retry)
		}
	})

	t.Run("retry-record-version-refused", func(t *testing.T) {
		m := &scriptTurns{}
		cfg := turnConfig{model: m.model(), assemble: turnAssemble(nil), maxTurns: 6}
		v3 := mustEncodeBackend(t, nativeBackend{
			Phase:  "model",
			Driver: &nativeProgress{Version: 3},
		})
		if _, err := decodeNativeBackend(runtime.State{Backend: v3}); !errors.Is(err, types.ErrCheckpointIncompatible) {
			t.Fatalf("decode version 3: err = %v, want ErrCheckpointIncompatible", err)
		}
		v1Retry := mustEncodeBackend(t, nativeBackend{
			Phase:  "model",
			Driver: &nativeProgress{Version: 1, Retry: &nativeRetry{Truncated: 1, MaxTokens: 8192}},
		})
		if _, err := decodeNativeBackend(runtime.State{Backend: v1Retry}); !errors.Is(err, types.ErrCheckpointIncompatible) {
			t.Fatalf("decode version 1 with retry progress: err = %v, want ErrCheckpointIncompatible", err)
		}
		if _, err := resumeDrive(t, runInfoCtx(), cfg, nil, runtime.State{Backend: v3}); !errors.Is(err, types.ErrCheckpointIncompatible) {
			t.Fatalf("model seed over version 3: err = %v, want ErrCheckpointIncompatible", err)
		}
		if len(m.reqs) != 0 {
			t.Fatalf("model called %d times, want the refused record to fail the seed before the provider", len(m.reqs))
		}
	})

	t.Run("retry-repair-turn-carries-allowance", func(t *testing.T) {
		trunc := &truncRecorder{}
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), {Finish: types.FinishMaxTokens}},
			{turnTextChunk("")},
			{turnTextChunk("done")},
		}}
		cfg := turnConfig{
			model:       m.model(),
			assemble:    turnAssemble(nil),
			tools:       turnToolset(&echoTool{}),
			maxTurns:    6,
			maxTokens:   4096,
			onTruncated: trunc.decide(8192),
			repair: func(_ string, attempt int) (types.Message, bool, error) {
				return types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "repair"}}}, attempt == 1, nil
			},
		}
		app := &recAppender{}
		d := newNativeDrive(cfg, nil).withAppender(app)
		evs, err := d.drive(runInfoCtx())
		if err != nil {
			t.Fatalf("drive: %v", err)
		}
		if done, ok := evs[len(evs)-1].(types.Done); !ok || done.Reason != types.StopCompleted {
			t.Fatalf("last event %v, want Done completed", evs[len(evs)-1])
		}
		if retryMetaCount(app.msgs) != 2 {
			t.Fatalf("retry meta records = %d, want the truncation and the repair turn in %+v", retryMetaCount(app.msgs), app.msgs)
		}
		rec := retryMetaOf(t, app.msgs[2])
		if rec.Version != retryRecordVersion || rec.Turn != 2 || rec.Truncated != 1 || rec.Repaired != 1 || rec.MaxTokens != 8192 {
			t.Fatalf("repair record = %+v, want version %d turn 2 truncated 1 repaired 1 max_tokens 8192", rec, retryRecordVersion)
		}
		if retry := backendRetryOf(t, d.cap.last); retry == nil || retry.Truncated != 1 || retry.Repaired != 1 || retry.MaxTokens != 8192 {
			t.Fatalf("backend retry = %+v, want truncated 1 repaired 1 max_tokens 8192", retry)
		}

		// A fresh env restores the truncation allowance the repair turn
		// carried, from the durable driver record and from the newest
		// retry meta alone.
		backend := mustEncodeBackend(t, nativeBackend{
			Phase: "model",
			Driver: &nativeProgress{
				Version:   nativeProgressVersion,
				ToolCalls: 1,
				Retry:     &nativeRetry{Truncated: 1, Repaired: 1, MaxTokens: 8192},
			},
		})
		m2 := &scriptTurns{turns: [][]types.ModelChunk{{turnTextChunk("done")}}}
		cfg2 := turnConfig{model: m2.model(), assemble: turnAssemble(nil), maxTurns: 6, maxTokens: 4096}
		if _, err := resumeDrive(t, runInfoCtx(), cfg2, app.msgs, runtime.State{Turn: 2, HistoryVersion: app.version, Backend: backend}); err != nil {
			t.Fatalf("checkpoint drive: %v", err)
		}
		if got := m2.reqs[0].Options.MaxTokens; got != 8192 {
			t.Fatalf("restored allowance %d, want the stored 8192", got)
		}
		m3 := &scriptTurns{turns: [][]types.ModelChunk{{turnTextChunk("done")}}}
		cfg3 := turnConfig{model: m3.model(), assemble: turnAssemble(nil), maxTurns: 6, maxTokens: 4096}
		if _, err := resumeDrive(t, runInfoCtx(), cfg3, app.msgs, runtime.State{Turn: 2, HistoryVersion: app.version, Backend: mustEncodeBackend(t, nativeBackend{Phase: "model"})}); err != nil {
			t.Fatalf("meta drive: %v", err)
		}
		if got := m3.reqs[0].Options.MaxTokens; got != 8192 {
			t.Fatalf("meta restored allowance %d, want the repair record's 8192", got)
		}
	})

	t.Run("retry-record-version-gate", func(t *testing.T) {
		trunc := &truncRecorder{}
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), {Finish: types.FinishMaxTokens}},
		}}
		cfg := turnConfig{
			model:       m.model(),
			assemble:    turnAssemble(nil),
			tools:       turnToolset(&echoTool{}),
			maxTurns:    6,
			maxTokens:   4096,
			onTruncated: trunc.decide(8192),
		}
		app := &recAppender{}
		d := newNativeDrive(cfg, nil).withAppender(app)
		if _, err := d.drive(runInfoCtx()); err == nil || !strings.Contains(err.Error(), "script exhausted") {
			t.Fatalf("drive err = %v, want the crash after the retry turn", err)
		}
		if rec := retryMetaOf(t, app.msgs[0]); rec.Version != retryRecordVersion {
			t.Fatalf("record version %d, want %d", rec.Version, retryRecordVersion)
		}

		legacy := app.msgs
		legacy[0].Meta = map[string]any{metaRetry: map[string]any{"run_id": "r-1", "turn": 1, "truncated": 1, "max_tokens": 8192}}
		m2 := &scriptTurns{turns: [][]types.ModelChunk{{turnTextChunk("done")}}}
		cfg2 := turnConfig{model: m2.model(), assemble: turnAssemble(nil), tools: turnToolset(&echoTool{}), maxTurns: 6, maxTokens: 4096}
		if _, err := resumeDrive(t, runInfoCtx(), cfg2, legacy, runtime.State{Turn: 1, HistoryVersion: app.version, Backend: mustEncodeBackend(t, nativeBackend{Phase: "model"})}); err != nil {
			t.Fatalf("legacy drive: %v", err)
		}
		if got := m2.reqs[0].Options.MaxTokens; got != 8192 {
			t.Fatalf("legacy restored allowance %d, want 8192", got)
		}

		future := app.msgs
		future[0].Meta = map[string]any{metaRetry: map[string]any{"run_id": "r-1", "turn": 1, "truncated": 1, "max_tokens": 8192, "version": retryRecordVersion + 1}}
		trunc3 := &truncRecorder{}
		m3 := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), {Finish: types.FinishMaxTokens}},
		}}
		cfg3 := turnConfig{
			model:       m3.model(),
			assemble:    turnAssemble(nil),
			tools:       turnToolset(&echoTool{}),
			maxTurns:    6,
			maxTokens:   4096,
			onTruncated: trunc3.decide(8192),
		}
		if _, err := resumeDrive(t, runInfoCtx(), cfg3, future, runtime.State{Turn: 1, HistoryVersion: app.version, Backend: mustEncodeBackend(t, nativeBackend{Phase: "model"})}); !errors.Is(err, types.ErrCheckpointIncompatible) {
			t.Fatalf("future record drive err = %v, want ErrCheckpointIncompatible", err)
		}
		if trunc3.calls != 0 || len(m3.reqs) != 0 {
			t.Fatalf("re-decisions = %d with %d provider calls, want the refused record to fail the seed before any decision", trunc3.calls, len(m3.reqs))
		}
	})

	t.Run("retry-state-never-from-foreign-history", func(t *testing.T) {
		foreign := []types.Message{{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}},
			Meta: map[string]any{metaRetry: map[string]any{
				"version": retryRecordVersion, "run_id": "other", "turn": 3, "truncated": 2, "max_tokens": 16384,
			}}}}
		trunc := &truncRecorder{}
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), {Finish: types.FinishMaxTokens}},
			{turnTextChunk("done")},
		}}
		cfg := turnConfig{
			model:       m.model(),
			assemble:    turnAssemble(nil),
			tools:       turnToolset(&echoTool{}),
			maxTurns:    6,
			maxTokens:   4096,
			onTruncated: trunc.decide(8192),
		}
		_, err := resumeDrive(t, runInfoCtx(), cfg, foreign, runtime.State{Backend: mustEncodeBackend(t, nativeBackend{Phase: "model"})})
		if err != nil {
			t.Fatalf("drive: %v", err)
		}
		if trunc.calls != 1 || trunc.lastAttempt != 1 {
			t.Fatalf("truncation decisions = %d (attempt %d), want one at attempt 1: foreign history is not retry state", trunc.calls, trunc.lastAttempt)
		}
		if got := m.reqs[0].Options.MaxTokens; got != 4096 {
			t.Fatalf("first allowance %d, want the configured 4096, not the foreign record's", got)
		}
	})

	t.Run("retry-repair-crash-windows", func(t *testing.T) {
		promptOf := func() types.Message {
			return types.Message{ID: "repair-cw", Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "repair"}}}
		}
		decideRepair := func(decisions *int) func(string, int) (types.Message, bool, error) {
			return func(_ string, attempt int) (types.Message, bool, error) {
				if attempt != 1 {
					return types.Message{}, false, nil
				}
				*decisions++
				return promptOf(), true, nil
			}
		}

		// (a) The repair append crashes: the durable state keeps only the
		// truncation turn, and the re-drive re-decides the repair at
		// attempt 1 with the truncated call never executed.
		trunc := &truncRecorder{}
		repairs := 0
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), {Finish: types.FinishMaxTokens}},
			{turnTextChunk("")},
		}}
		cfg := turnConfig{
			model:       m.model(),
			assemble:    turnAssemble(nil),
			tools:       turnToolset(&echoTool{}),
			maxTurns:    6,
			maxTokens:   4096,
			onTruncated: trunc.decide(8192),
			repair:      decideRepair(&repairs),
		}
		app := &recAppender{failOn: func(n int) bool { return n == 2 }}
		d := newNativeDrive(cfg, nil).withAppender(app)
		_, err := d.drive(runInfoCtx())
		if !errors.Is(err, errAppendFailed) {
			t.Fatalf("drive err = %v, want the repair append failure", err)
		}
		if repairs != 1 {
			t.Fatalf("repair decisions = %d, want one at attempt 1", repairs)
		}
		if len(app.msgs) != 1 {
			t.Fatalf("history holds %d records, want only the truncation turn", len(app.msgs))
		}
		if rec := retryMetaOf(t, app.msgs[0]); rec.Turn != 1 || rec.Truncated != 1 || rec.Repaired != 0 {
			t.Fatalf("truncation record = %+v, want turn 1 truncated 1 repaired 0", rec)
		}
		if retry := backendRetryOf(t, d.cap.last); retry == nil || retry.Truncated != 1 || retry.Repaired != 0 || retry.MaxTokens != 8192 {
			t.Fatalf("backend retry = %+v, want only the persisted truncation progress", retry)
		}

		trunc2 := &truncRecorder{}
		repairs2 := 0
		m2 := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), {Finish: types.FinishMaxTokens}},
			{turnTextChunk("")},
			{turnTextChunk("done")},
		}}
		tool2 := &echoTool{}
		cfg2 := turnConfig{
			model:       m2.model(),
			assemble:    turnAssemble(nil),
			tools:       turnToolset(tool2),
			maxTurns:    6,
			maxTokens:   4096,
			onTruncated: trunc2.decide(8192),
			repair:      decideRepair(&repairs2),
		}
		evs, err := newNativeDrive(cfg2, nil).drive(runInfoCtx())
		if err != nil {
			t.Fatalf("re-drive: %v", err)
		}
		if done, ok := evs[len(evs)-1].(types.Done); !ok || done.Reason != types.StopCompleted {
			t.Fatalf("last event %v, want Done completed", evs[len(evs)-1])
		}
		if trunc2.calls != 1 || trunc2.lastAttempt != 1 {
			t.Fatalf("re-drive truncation decisions = %d (attempt %d), want one at attempt 1", trunc2.calls, trunc2.lastAttempt)
		}
		if repairs2 != 1 {
			t.Fatalf("re-drive repair decisions = %d, want the repair re-decided once at attempt 1", repairs2)
		}
		if tool2.ran != 0 {
			t.Fatalf("truncated tool ran %d times, want 0", tool2.ran)
		}

		// (b) A checkpoint resume past the durable repair turn makes no
		// new repair decision, carries the repair prompt exactly once and
		// keeps the repair record's counters and allowance.
		truncB := &truncRecorder{}
		repairsB := 0
		mB := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), {Finish: types.FinishMaxTokens}},
			{turnTextChunk("")},
			{turnTextChunk("done")},
		}}
		appB := &recAppender{}
		cfgB := turnConfig{
			model:       mB.model(),
			assemble:    turnAssemble(nil),
			tools:       turnToolset(&echoTool{}),
			maxTurns:    6,
			maxTokens:   4096,
			onTruncated: truncB.decide(8192),
			repair:      decideRepair(&repairsB),
		}
		dB := newNativeDrive(cfgB, nil).withAppender(appB)
		evs, err = dB.drive(runInfoCtx())
		if err != nil {
			t.Fatalf("drive: %v", err)
		}
		if done, ok := evs[len(evs)-1].(types.Done); !ok || done.Reason != types.StopCompleted {
			t.Fatalf("last event %v, want Done completed", evs[len(evs)-1])
		}
		if retryMetaCount(appB.msgs) != 2 {
			t.Fatalf("retry meta records = %d, want the truncation and the repair turn in %+v", retryMetaCount(appB.msgs), appB.msgs)
		}
		var repairRec retryRecord
		repairFound := false
		for _, msg := range appB.msgs {
			raw, ok := msg.Meta[metaRetry]
			if !ok {
				continue
			}
			if r, ok := retryRecordFrom(raw); ok && r.Repaired == 1 {
				repairRec, repairFound = r, true
			}
		}
		if !repairFound {
			t.Fatalf("history holds no repair record: %+v", appB.msgs)
		}

		truncR := &truncRecorder{}
		repairsR := 0
		mR := &scriptTurns{turns: [][]types.ModelChunk{{turnTextChunk("done")}}}
		cfgR := turnConfig{
			model:       mR.model(),
			assemble:    turnAssemble(nil),
			tools:       turnToolset(&echoTool{}),
			maxTurns:    6,
			maxTokens:   4096,
			onTruncated: truncR.decide(16384),
			repair:      decideRepair(&repairsR),
		}
		evs, err = resumeDrive(t, runInfoCtx(), cfgR, appB.msgs, runtime.State{Turn: 2, HistoryVersion: appB.version, Backend: mustEncodeBackend(t, nativeBackend{Phase: "model"})})
		if err != nil {
			t.Fatalf("checkpoint resume: %v", err)
		}
		if done, ok := evs[len(evs)-1].(types.Done); !ok || done.Reason != types.StopCompleted {
			t.Fatalf("last event %v, want Done completed", evs[len(evs)-1])
		}
		if repairsR != 0 {
			t.Fatalf("checkpoint repair decisions = %d, want none", repairsR)
		}
		prompts := 0
		for _, msg := range mR.reqs[0].Messages {
			if txt, ok := msg.Blocks[0].(types.Text); ok && txt.Text == "repair" {
				prompts++
			}
		}
		if prompts != 1 {
			t.Fatalf("repair prompt carried %d times in the resumed request, want exactly once", prompts)
		}
		if got := mR.reqs[0].Options.MaxTokens; got != 8192 {
			t.Fatalf("resume allowance %d, want the repair record's 8192", got)
		}
		if repairRec.Turn != 2 || repairRec.Truncated != 1 || repairRec.Repaired != 1 || repairRec.MaxTokens != 8192 {
			t.Fatalf("repair record = %+v, want turn 2 truncated 1 repaired 1 max_tokens 8192", repairRec)
		}

		// (c) Two restores over one durable session log: the seeded log
		// carries exactly one retry record, neither restore appends and
		// every counter holds.
		log := stores.NewMemorySessionLog(stores.WithSessionPrincipals(func(context.Context) (types.Principal, bool) {
			return types.Principal{Tenant: "acme", Subject: "u1"}, true
		}))
		sessionPort := AppendFunc(func(ctx context.Context, expected int64, msgs ...types.Message) (int64, error) {
			return log.Append(ctx, "s-1", expected, msgs...)
		})
		if _, err := sessionPort.Append(runInfoCtx(), 0, appB.msgs[2]); err != nil {
			t.Fatalf("seed session log: %v", err)
		}
		for restore := 1; restore <= 2; restore++ {
			hist, err := log.Load(runInfoCtx(), "s-1")
			if err != nil {
				t.Fatalf("restore %d load: %v", restore, err)
			}
			if retryMetaCount(hist.Messages) != 1 {
				t.Fatalf("restore %d history holds %d retry meta records, want exactly one", restore, retryMetaCount(hist.Messages))
			}
			truncC := &truncRecorder{}
			mC := &scriptTurns{}
			cfgC := turnConfig{
				model:       mC.model(),
				assemble:    turnAssemble(nil),
				maxTurns:    6,
				maxTokens:   4096,
				onTruncated: truncC.decide(16384),
			}
			_, err = resumeDrive(t, runInfoCtx(), cfgC, hist.Messages, runtime.State{Turn: 2, HistoryVersion: hist.Version, Backend: mustEncodeBackend(t, nativeBackend{Phase: "model"})}, sessionPort)
			if err == nil || !strings.Contains(err.Error(), "script exhausted") {
				t.Fatalf("restore %d err = %v, want the empty script to stop before any write", restore, err)
			}
			if truncC.calls != 0 {
				t.Fatalf("restore %d consulted the truncation decision %d times, want none", restore, truncC.calls)
			}
			if got := mC.reqs[0].Options.MaxTokens; got != 8192 {
				t.Fatalf("restore %d allowance %d, want the repair record's 8192", restore, got)
			}
			hist, err = log.Load(runInfoCtx(), "s-1")
			if err != nil {
				t.Fatalf("restore %d reload: %v", restore, err)
			}
			if hist.Version != 1 || len(hist.Messages) != 1 {
				t.Fatalf("restore %d left the log at version %d with %d records, want the seeded single record untouched", restore, hist.Version, len(hist.Messages))
			}
			if rec := retryMetaOf(t, hist.Messages[0]); rec.Turn != 2 || rec.Truncated != 1 || rec.Repaired != 1 || rec.MaxTokens != 8192 {
				t.Fatalf("restore %d repair record = %+v, want turn 2 truncated 1 repaired 1 max_tokens 8192 unchanged", restore, rec)
			}
		}
	})
}

func mustEncodeBackend(t *testing.T, b nativeBackend) []byte {
	t.Helper()
	enc, err := encodeNativeBackend(b)
	if err != nil {
		t.Fatalf("encode backend: %v", err)
	}
	return enc
}

// baseOnlyJournal exposes a journal behind its base interface only, so a
// fixture can prove the fail-closed path for stores without CompleteModel.
type baseOnlyJournal struct {
	stores.Journal
	reserves int
}

func (b *baseOnlyJournal) Reserve(ctx context.Context, k types.CallKey, tool string, fp stores.Fingerprint, args json.RawMessage) (stores.Entry, bool, error) {
	b.reserves++
	return b.Journal.Reserve(ctx, k, tool, fp, args)
}

// failingRuns is a runs store whose Finish always fails, so a test can
// observe what the iterator yields when the terminal write breaks.
type failingRuns struct {
	stores.Runs
	err error
}

func (r *failingRuns) Finish(_ context.Context, _ stores.Lease, _ stores.RunState, _ []types.CallKey, _ string) error {
	return r.err
}

func TestDriveLifecycleTerminalCause(t *testing.T) {
	t.Run("retry-meta-reserved", func(t *testing.T) {
		err := rejectReservedMeta([]types.Message{{Role: types.RoleUser, Meta: map[string]any{metaRetry: retryRecord{}}}})
		if !errors.Is(err, types.ErrInputInvalid) {
			t.Fatalf("err = %v, want ErrInputInvalid for injected %s meta", err, metaRetry)
		}
	})
	t.Run("step-error-joins-terminal-cause", func(t *testing.T) {
		cause := errors.New("provider blew up")
		finishErr := errors.New("runs store unavailable")
		model := func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{}, cause)
			}
		}
		cfg := turnConfig{model: model, assemble: turnAssemble(nil), maxTurns: 6}
		lc := NewLifecycle(WithLifecycleRuns(&failingRuns{err: finishErr}, stores.Lease{RunID: "r-1"}))
		d := newNativeDrive(cfg, nil).withLifecycle(lc)
		_, err := d.drive(runInfoCtx())
		if err == nil {
			t.Fatal("drive: err = nil, want the joined failure")
		}
		if !errors.Is(err, cause) {
			t.Fatalf("err = %v, want the step cause via errors.Is", err)
		}
		if !errors.Is(err, finishErr) {
			t.Fatalf("err = %v, want the terminal-write cause via errors.Is", err)
		}
		if !strings.Contains(err.Error(), "failed terminal write") {
			t.Fatalf("err = %v, want the terminal write named", err)
		}
	})
}
