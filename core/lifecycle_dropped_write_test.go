package gohan

import (
	"bytes"
	"context"
	"errors"
	"iter"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

type dropTelSink struct {
	counts map[string]int64
}

func (s *dropTelSink) Count(_ context.Context, name string, n int64, _ ...types.Attr) {
	s.counts[name] += n
}

func (s *dropTelSink) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (s *dropTelSink) Record(context.Context, string, float64, ...types.Attr) {}

func captureDefaultWarn(t *testing.T) (*bytes.Buffer, *slog.Logger) {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf, prev
}

func wsLifecycleWithTelemetry(h *wsHandles, use *types.WorkspaceUse, runs stores.Runs, tel types.Telemetry) *Lifecycle {
	return NewLifecycle(
		WithLifecycleRuns(runs, stores.Lease{RunID: "run-1", Generation: 3}),
		WithLifecycleSession("s-1"),
		WithLifecycleSandboxHandles(h),
		WithLifecycleWorkspaceUse(use),
		WithLifecycleTelemetry(tel),
	)
}

func TestFinishRunReleaseFailureIsVisible(t *testing.T) {
	t.Run("release failure warns and counts without failing the close", func(t *testing.T) {
		buf, _ := captureDefaultWarn(t)
		tel := &dropTelSink{counts: map[string]int64{}}
		rec := &order{}
		h := &wsHandles{rec: rec, relErr: errors.New("release refused")}
		runs := &lcRuns{rec: rec}
		lc := wsLifecycleWithTelemetry(h, acquiredUse(), runs, tel)
		if err := lc.finishRun(context.Background(), runtime.State{}, stores.Finished, nil, types.StopCompleted); err != nil {
			t.Fatalf("finishRun: %v", err)
		}
		if tel.counts[droppedWriteMetric] != 1 {
			t.Fatalf("dropped-write metric = %d, want 1", tel.counts[droppedWriteMetric])
		}
		line := buf.String()
		if !strings.Contains(line, "gohan: durable write dropped") || !strings.Contains(line, "terminal workspace release") {
			t.Fatalf("warn line = %q, want the dropped-write op and ids", line)
		}
	})
}

// acquiredUse marks the tracker acquired, so the lifecycle treats the
// sandbox handle as live.
func acquiredUse() *types.WorkspaceUse {
	use := &types.WorkspaceUse{}
	use.MarkAcquired()
	return use
}

// hoSessions is the session index fake: it records the handoff step order
// and fails on demand.
type hoSessions struct {
	steps     []string
	setErr    error
	updateErr error
}

func (s *hoSessions) Sessions(context.Context, types.SessionOwner, stores.SessionQuery) ([]stores.SessionMeta, string, error) {
	return nil, "", nil
}

func (s *hoSessions) UpdateSession(_ context.Context, _ string, _ stores.SessionPatch) error {
	s.steps = append(s.steps, "update")
	return s.updateErr
}

func (s *hoSessions) SetControl(_ context.Context, _ string, _ stores.SessionControl) error {
	s.steps = append(s.steps, "control")
	return s.setErr
}

func TestHandoffTerminalAlwaysCloses(t *testing.T) {
	t.Run("step failure still finishes StopHandedOff and surfaces the error", func(t *testing.T) {
		rec := &order{}
		runs := &lcRuns{rec: rec}
		sess := &hoSessions{setErr: errors.New("control refused")}
		lc := NewLifecycle(
			WithLifecycleRuns(runs, stores.Lease{RunID: "run-1", Generation: 1}),
			WithLifecycleSession("s-1"),
			WithLifecycleSessions(sess),
		)
		closed, err := lc.handoffTerminal(context.Background(), runtime.State{}, types.HandoffContext{})
		if !closed {
			t.Fatal("handoffTerminal must close the run even when a step failed")
		}
		if err == nil || !strings.Contains(err.Error(), "set control") {
			t.Fatalf("err = %v, want the set-control step failure", err)
		}
		if runs.finished != 1 {
			t.Fatalf("Finish calls = %d, want 1: the run must not dangle", runs.finished)
		}
	})

	t.Run("steps run in the requestHandoff order and close clean", func(t *testing.T) {
		rec := &order{}
		runs := &lcRuns{rec: rec}
		sess := &hoSessions{}
		lc := NewLifecycle(
			WithLifecycleRuns(runs, stores.Lease{RunID: "run-1", Generation: 1}),
			WithLifecycleSession("s-1"),
			WithLifecycleSessions(sess),
		)
		closed, err := lc.handoffTerminal(context.Background(), runtime.State{}, types.HandoffContext{})
		if !closed || err != nil {
			t.Fatalf("handoffTerminal = (%v, %v), want (true, nil)", closed, err)
		}
		if len(sess.steps) != 2 || sess.steps[0] != "control" || sess.steps[1] != "update" {
			t.Fatalf("step order = %v, want control before update", sess.steps)
		}
		if runs.finished != 1 {
			t.Fatalf("Finish calls = %d, want 1", runs.finished)
		}
	})
}

// dropAudit is the audit fake whose append always fails.
type dropAudit struct{ err error }

func (a *dropAudit) Append(context.Context, stores.AuditRecord) error { return a.err }

func (a *dropAudit) Read(context.Context, string) iter.Seq2[stores.AuditRecord, error] {
	return func(func(stores.AuditRecord, error) bool) {}
}

func (a *dropAudit) Purge(context.Context, string, time.Time) (int, error) { return 0, nil }

func TestEgressDenialAuditDropIsVisible(t *testing.T) {
	t.Run("dropped denial audit warns with refusal facts only", func(t *testing.T) {
		buf, _ := captureDefaultWarn(t)
		tel := &dropTelSink{counts: map[string]int64{}}
		ctx := types.WithTelemetry(
			WithDecisionAudit(context.Background(), &dropAudit{err: errors.New("audit refused")}),
			tel,
		)
		recordEgressDenied(ctx, types.ToolSpec{Name: "search"},
			types.EgressDenied{URL: "http://10.0.0.9/x", Reason: "private address"})
		if tel.counts[droppedWriteMetric] != 1 {
			t.Fatalf("dropped-write metric = %d, want 1", tel.counts[droppedWriteMetric])
		}
		line := buf.String()
		if !strings.Contains(line, "egress denial audit") ||
			!strings.Contains(line, "tool=search") ||
			!strings.Contains(line, "reason=private address") {
			t.Fatalf("warn line = %q, want the tool name and the refusal reason", line)
		}
		if strings.Contains(line, "/x") {
			t.Fatalf("warn line = %q, must never carry argument bytes", line)
		}
	})
}

// startFailRuntime refuses Start, so DriveLifecycle takes the failed
// terminal transition.
type startFailRuntime struct {
	lcRuntime
	err error
}

func (s *startFailRuntime) Start(context.Context, runtime.AgentRun) (runtime.State, error) {
	return runtime.State{}, s.err
}

func TestStartFailureJoinsTerminalWrite(t *testing.T) {
	t.Run("failed terminal write joins the run error", func(t *testing.T) {
		startErr := errors.New("start refused")
		rec := &order{}
		// A pending steer refuses the Finish, forcing the failed terminal
		// write on the Start-error path.
		runs := &lcRuns{rec: rec, pendingSteers: []stores.Signal{{Kind: stores.SignalSteer}}}
		lc := NewLifecycle(
			WithLifecycleRuns(runs, stores.Lease{RunID: "run-1", Generation: 1}),
			WithLifecycleSession("s-1"),
		)
		rt := &startFailRuntime{err: startErr}
		var got error
		for _, err := range DriveLifecycle(context.Background(), lc, rt, runtime.AgentRun{}) {
			got = err
		}
		if !errors.Is(got, startErr) {
			t.Fatalf("drive err = %v, want the start failure", got)
		}
		if !errors.Is(got, types.ErrSignalsPending) {
			t.Fatalf("drive err = %v, want the joined failed terminal write", got)
		}
	})
}
