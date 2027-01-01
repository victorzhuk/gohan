package httpapi

import (
	"context"
	"errors"
	"iter"
	"testing"
	"testing/synctest"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// pumpTestLimits is permissive: these stacks satisfy Build, they never
// exercise limits.
var pumpTestLimits = types.RunLimits{
	MaxTurns:            1 << 20,
	MaxToolCalls:        1 << 20,
	MaxCost:             1e9,
	MaxWallClock:        time.Hour,
	SoftRatio:           0.8,
	MaxDepth:            16,
	MaxParallelChildren: 64,
	MaxParallelTools:    16,
}

type pumpModel struct{}

func (m *pumpModel) Profile() types.ModelProfile {
	return types.ModelProfile{Name: "pump", Version: "v1"}
}

func (m *pumpModel) Generate(_ context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(_ func(types.ModelChunk, error) bool) {}
}

type pumpStack struct {
	runs  *stores.MemoryRuns
	stack *gohan.Stack
}

func newPumpStack(t *testing.T) *pumpStack {
	t.Helper()
	model := &pumpModel{}
	runs := stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
			p, ok := types.PrincipalFrom(ctx)
			return types.RunInfo{Principal: p}, ok
		}),
	)
	stack, err := gohan.Build(
		gohan.WithStores(stores.Stores{
			SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
			Runs:        runs,
			EventLog:    stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now)),
			Checkpoints: stores.NewMemoryCheckpoints(),
		}),
		gohan.WithModels(model),
		gohan.WithLimitBaseline(pumpTestLimits),
		gohan.WithNativeAgent(gohan.NativeSpec{
			Request: gohan.FlowRequest{Name: "chat"},
			Profile: model.Profile().Name,
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
			},
		}),
	)
	if err != nil {
		t.Fatalf("build stack: %v", err)
	}
	return &pumpStack{runs: runs, stack: stack}
}

func pumpContext(ctx context.Context, tenant string) context.Context {
	return gohan.WithIdempotencyKey(
		gohan.WithPrincipal(ctx, types.Principal{Subject: "u1", Tenant: tenant}),
		"op-1",
	)
}

func emptySeq(func(gohan.Event, error) bool) {}

func TestRunPump(t *testing.T) {
	t.Run("early handoff", func(t *testing.T) {
		a := &api{stack: newPumpStack(t).stack}
		seq := func(yield func(gohan.Event, error) bool) {
			yield(types.Done{Reason: types.StopHandedOff}, nil)
		}
		ref, terminal, err := a.startRun(pumpContext(context.Background(), "t1"), "s1", seq)
		if err != nil {
			t.Fatalf("startRun: %v", err)
		}
		if ref != (runRef{}) {
			t.Fatalf("ref = %+v, want zero", ref)
		}
		done, ok := terminal.(types.Done)
		if !ok || done.Reason != types.StopHandedOff {
			t.Fatalf("terminal = %#v, want Done with StopHandedOff", terminal)
		}
	})

	t.Run("delayed row", func(t *testing.T) {
		f := newPumpStack(t)
		a := &api{stack: f.stack}
		recorded := make(chan struct{})
		startErr := make(chan error, 1)
		go func() {
			time.Sleep(20 * time.Millisecond)
			_, err := f.runs.Start(pumpContext(context.Background(), "t1"),
				stores.Run{SessionID: "s1", RunID: "r1", Flow: "chat", OperationID: "op-1"},
				stores.LeaseTTL)
			startErr <- err
			close(recorded)
		}()
		returned := make(chan struct{})
		seq := func(yield func(gohan.Event, error) bool) {
			<-recorded
			<-returned
			yield(types.Done{Reason: types.StopCompleted}, nil)
		}
		ref, terminal, err := a.startRun(pumpContext(context.Background(), "t1"), "s1", seq)
		close(returned)
		if err := <-startErr; err != nil {
			t.Fatalf("record row: %v", err)
		}
		if err != nil {
			t.Fatalf("startRun: %v", err)
		}
		if terminal != nil {
			t.Fatalf("terminal = %#v, want nil", terminal)
		}
		if want := (runRef{runID: "r1", sessionID: "s1", flow: "chat"}); ref != want {
			t.Fatalf("ref = %+v, want %+v", ref, want)
		}
	})

	t.Run("tenant scope", func(t *testing.T) {
		f := newPumpStack(t)
		a := &api{stack: f.stack}
		foreign := pumpContext(context.Background(), "t2")
		if _, err := f.runs.Start(foreign,
			stores.Run{SessionID: "s2", RunID: "r2", Flow: "chat", OperationID: "op-1"},
			stores.LeaseTTL); err != nil {
			t.Fatalf("record foreign row: %v", err)
		}
		synctest.Test(t, func(t *testing.T) {
			_, _, err := a.startRun(pumpContext(context.Background(), "t1"), "s1", emptySeq)
			if err == nil || err.Error() != "httpapi: run did not record its operation in time" {
				t.Fatalf("err = %v, want run-record timeout", err)
			}
		})
		if _, err := f.runs.Start(pumpContext(context.Background(), "t1"),
			stores.Run{SessionID: "s1", RunID: "r1", Flow: "chat", OperationID: "op-1"},
			stores.LeaseTTL); err != nil {
			t.Fatalf("record own row: %v", err)
		}
		ref, terminal, err := a.startRun(pumpContext(context.Background(), "t1"), "s1", emptySeq)
		if err != nil {
			t.Fatalf("startRun: %v", err)
		}
		if terminal != nil {
			t.Fatalf("terminal = %#v, want nil", terminal)
		}
		if want := (runRef{runID: "r1", sessionID: "s1", flow: "chat"}); ref != want {
			t.Fatalf("ref = %+v, want %+v", ref, want)
		}
	})

	t.Run("cancellation", func(t *testing.T) {
		a := &api{stack: newPumpStack(t).stack}
		ctx, cancel := context.WithCancel(pumpContext(context.Background(), "t1"))
		defer cancel()
		seq := func(func(gohan.Event, error) bool) {
			<-ctx.Done()
		}
		time.AfterFunc(10*time.Millisecond, cancel)
		if _, _, err := a.startRun(ctx, "s1", seq); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := &api{stack: newPumpStack(t).stack}
			_, _, err := a.startRun(pumpContext(context.Background(), "t1"), "s1", emptySeq)
			if err == nil || err.Error() != "httpapi: run did not record its operation in time" {
				t.Fatalf("err = %v, want run-record timeout", err)
			}
		})
	})

	t.Run("nonrecorded terminal problem", func(t *testing.T) {
		a := &api{stack: newPumpStack(t).stack}
		seq := func(yield func(gohan.Event, error) bool) {
			yield(types.TerminalError{Problem: types.Problem{Code: types.CodeRunActive, Title: "Run active"}}, nil)
		}
		_, _, err := a.startRun(pumpContext(context.Background(), "t1"), "s1", seq)
		var pe problemError
		if !errors.As(err, &pe) {
			t.Fatalf("err = %v, want problemError", err)
		}
		if pe.problem.Code != types.CodeRunActive {
			t.Fatalf("code = %q, want %q", pe.problem.Code, types.CodeRunActive)
		}
	})

	t.Run("admission ignores closed channel", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a := &api{stack: newPumpStack(t).stack}
			tuples := make(chan pumpTuple)
			close(tuples)
			err := a.awaitAdmission(pumpContext(context.Background(), "t1"), runRef{runID: "r-none"}, tuples)
			if err == nil || err.Error() != "httpapi: resume was not admitted in time" {
				t.Fatalf("err = %v, want admission timeout", err)
			}
		})
	})

	t.Run("pump drains after caller stops", func(t *testing.T) {
		out := make(chan pumpTuple, 4)
		yields := 0
		seq := func(yield func(gohan.Event, error) bool) {
			for range 6 {
				yields++
				if yields == 1 {
					yield(types.Done{Reason: types.StopCompleted}, nil)
					continue
				}
				yield(types.TextDelta{Turn: 1, MessageID: "m1", Delta: "x"}, nil)
			}
		}
		pump(seq, out)
		if yields != 6 {
			t.Fatalf("yields = %d, want 6", yields)
		}
		tup := <-out
		if _, ok := tup.ev.(types.Done); !ok {
			t.Fatalf("first tuple = %#v, want the Done", tup)
		}
		if _, ok := <-out; ok {
			t.Fatal("pump channel still open after iterator end")
		}
	})

	t.Run("pump nonblocking", func(t *testing.T) {
		out := make(chan pumpTuple)
		yields := 0
		seq := func(yield func(gohan.Event, error) bool) {
			for range 4 {
				yields++
				if yields == 1 {
					yield(types.Done{Reason: types.StopCompleted}, nil)
					continue
				}
				yield(types.TextDelta{Turn: 1, MessageID: "m1", Delta: "x"}, nil)
			}
		}
		pump(seq, out)
		if yields != 4 {
			t.Fatalf("yields = %d, want 4", yields)
		}
		if _, ok := <-out; ok {
			t.Fatal("pump channel still open after iterator end")
		}
	})
}
