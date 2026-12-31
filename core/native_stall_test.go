package gohan

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// stallBlockModel emits one text delta and then blocks on its gate, the
// way a slow provider keeps a run producing past the consumer's stall
// limit. Releasing the gate lets it finish.
type stallBlockModel struct {
	mu         sync.Mutex
	gate       chan struct{}
	count      int
	thirdYield func()
}

func newStallBlockModel() *stallBlockModel {
	return &stallBlockModel{gate: make(chan struct{}), count: 1}
}

func newStallBurstModel(count int) *stallBlockModel {
	return &stallBlockModel{gate: make(chan struct{}), count: count}
}

func (m *stallBlockModel) Profile() types.ModelProfile {
	return types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}}
}

func (m *stallBlockModel) Generate(ctx context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		for i := range m.count {
			ok := yield(types.ModelChunk{Kind: types.DeltaText, Delta: "one"}, nil)
			if i == 2 && m.thirdYield != nil {
				m.thirdYield()
			}
			if !ok {
				return
			}
		}
		select {
		case <-m.gate:
		case <-ctx.Done():
			return
		}
		yield(types.ModelChunk{Finish: types.FinishStop}, nil)
	}
}

func (m *stallBlockModel) release() {
	m.mu.Lock()
	defer m.mu.Unlock()
	close(m.gate)
}

func nativeStallLimits(stall time.Duration) types.RunLimits {
	l := nativeConvLimits(5)
	l.ConsumerStall = stall
	return l
}

// cancelingNativeTool cancels the caller context while the side effect runs,
// so the settled result and terminal writes must survive cancellation.
type cancelingNativeTool struct {
	cancel context.CancelFunc
}

func (t *cancelingNativeTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "push", Effect: types.Idempotent}
}

func (t *cancelingNativeTool) Call(context.Context, jsontext.Value) (types.ToolResult, error) {
	t.cancel()
	return types.ToolResult{Content: []types.Block{types.Text{Text: "pushed"}}, Outcome: types.Succeeded}, nil
}

func nativeStallStack(t *testing.T, model types.Model, limits types.RunLimits, convOpts ...ConversationOption) (*Stack, Conversation, *stallRuns) {
	t.Helper()
	return nativeStallStackTools(t, model, []types.Tool{&bookTool{}, &nrrNoteTool{}}, limits, convOpts...)
}

func nativeStallStackTools(t *testing.T, model types.Model, tools []types.Tool, limits types.RunLimits, convOpts ...ConversationOption) (*Stack, Conversation, *stallRuns) {
	t.Helper()
	runs := &stallRuns{MemoryRuns: stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
			p, ok := types.PrincipalFrom(ctx)
			return types.RunInfo{Principal: p}, ok
		}),
	)}
	stack, err := testBuild(
		WithStores(stores.Stores{
			SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
			Runs:        runs,
			Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(time.Now), stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom)),
		}),
		WithStreamBuffer(1),
		WithModels(model),
		WithLimits("chat", limits),
		WithNativeAgent(NativeSpec{
			Request: FlowRequest{Name: "chat"},
			Profile: "native",
			Tools:   tools,
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
			},
		}),
	)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	opts := append([]ConversationOption{
		WithConversationRuns(runs),
		WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
		WithConversationApprovalPolicy(nrrAllowPolicy{}),
	}, convOpts...)
	conv, err := NewNativeConversation(stack, "chat", opts...)
	if err != nil {
		t.Fatalf("new native conversation: %v", err)
	}
	return stack, conv, runs
}

func TestNativeConsumerStallPreempts(t *testing.T) {
	const stall = 10 * time.Millisecond
	model := newStallBlockModel()
	_, conv, runs := nativeStallStack(t, model, nativeStallLimits(stall))
	m, ok := conv.(*conversation)
	if !ok || m.stall != stall {
		t.Fatalf("conversation stall limit = %v, want the resolved %v", m.stall, stall)
	}

	ctx := nrrCtx()
	streamDone := make(chan struct{})
	var got []types.Event
	go func() {
		defer close(streamDone)
		for ev, err := range conv.Send(ctx, "s1", nlUser("go")) {
			if err != nil {
				t.Errorf("send: %v", err)
				return
			}
			got = append(got, ev)
			if len(got) == 1 {
				// The consumer stops taking events past the stall limit:
				// the shipped guard preempts the run at its safe point.
				time.Sleep(4 * stall)
			}
		}
	}()
	<-streamDone

	if len(got) < 2 {
		t.Fatalf("delivered %d events, want at least the delta and the suspension", len(got))
	}
	if _, ok := got[0].(types.TextDelta); !ok {
		t.Fatalf("first event %T, want TextDelta", got[0])
	}
	for _, ev := range got[1 : len(got)-1] {
		if _, ok := ev.(types.Done); ok {
			t.Fatalf("Done delivered before the suspension: %v", ev)
		}
	}
	s, ok := got[len(got)-1].(types.Suspended)
	if !ok {
		t.Fatalf("last event %T, want Suspended", got[len(got)-1])
	}
	if s.Reason != types.Preempted || s.Token == "" {
		t.Fatalf("suspension reason %q token %q, want preempted with a token", s.Reason, s.Token)
	}
	runs.mu.Lock()
	suspended := len(runs.suspended)
	runs.mu.Unlock()
	if suspended != 1 {
		t.Fatalf("run suspended %d times, want 1", suspended)
	}
	if runs.SessionLeaseActive(ctx, "s1") {
		t.Fatal("lease still active after the preempted run suspended")
	}
	for ev, err := range conv.Attach(ctx, runs.runID, 0) {
		if err != nil {
			t.Fatalf("attach: %v", err)
		}
		if _, ok := ev.(types.Done); ok {
			t.Fatalf("log holds a Done for a preempted run: %v", ev)
		}
		if _, failed := ev.(types.TerminalError); failed {
			t.Fatalf("log holds a failure terminal for a preempted run: %v", ev)
		}
	}
}

func TestNativeConsumerStallDetaches(t *testing.T) {
	t.Run("runtime.full-buffer-stall-detaches", func(t *testing.T) {
		const stall = 10 * time.Millisecond
		model := newStallBurstModel(4)
		thirdYield := make(chan struct{})
		model.thirdYield = func() { close(thirdYield) }
		_, conv, runs := nativeStallStack(t, model, nativeStallLimits(stall), OnStall(StallDetach))

		ctx := nrrCtx()
		stalled := make(chan struct{})
		release := make(chan struct{})
		streamDone := make(chan struct{})
		var got []types.Event
		go func() {
			defer close(streamDone)
			for ev, err := range conv.Send(ctx, "s1", nlUser("go")) {
				if err != nil {
					t.Errorf("send: %v", err)
					return
				}
				got = append(got, ev)
				if len(got) == 1 {
					close(stalled)
					// The consumer stays blocked while the worker fills
					// the handoff and stalls.
					<-release
				}
			}
		}()
		<-stalled
		select {
		case <-thirdYield:
		case <-time.After(5 * time.Second):
			t.Fatal("third yield did not return after detach")
		}
		model.release()

		// The detached worker keeps going while the consumer is still
		// blocked, reaches its durable terminal row and releases the lease.
		stallWait(t, "run terminal", func() bool {
			runs.mu.Lock()
			runID := runs.runID
			runs.mu.Unlock()
			run, err := runs.ByID(ctx, runID)
			return err == nil && run.State == stores.Finished
		})
		if runs.SessionLeaseActive(ctx, "s1") {
			t.Fatal("lease active after the detached run finished")
		}
		runs.mu.Lock()
		runID := runs.runID
		suspended := len(runs.suspended)
		runs.mu.Unlock()
		if suspended != 0 {
			t.Fatalf("run suspended %d times, want 0", suspended)
		}

		close(release)
		<-streamDone
		if len(got) != 1 {
			t.Fatalf("delivery sent %d events, want only the first delta", len(got))
		}
		if _, ok := got[0].(types.TextDelta); !ok {
			t.Fatalf("first event %T, want TextDelta", got[0])
		}

		var missed []types.Event
		for ev, err := range conv.Attach(ctx, runID, 0) {
			if err != nil {
				t.Fatalf("attach: %v", err)
			}
			missed = append(missed, ev)
		}
		if len(missed) == 0 {
			t.Fatal("log holds no events")
		}
		if _, ok := missed[0].(types.TextDelta); !ok {
			t.Fatalf("first logged event %T, want TextDelta", missed[0])
		}
		var text strings.Builder
		assistants, dones := 0, 0
		for _, ev := range missed {
			switch e := ev.(type) {
			case types.TextDelta:
				text.WriteString(e.Delta)
			case types.AssistantMessage:
				assistants++
			case types.Done:
				dones++
			default:
				t.Fatalf("log holds unexpected event %T", ev)
			}
		}
		// The finish-only chunk carries the zero Kind, DeltaText, so the
		// log also holds its empty delta: the burst is checked by text.
		if want := strings.Repeat("one", 4); text.String() != want {
			t.Fatalf("logged text %q, want %q", text.String(), want)
		}
		if assistants != 1 {
			t.Fatalf("log holds %d AssistantMessage events, want 1", assistants)
		}
		if dones != 1 {
			t.Fatalf("log holds %d Done events, want 1", dones)
		}
	})

	t.Run("runtime.stall-detach-survives-caller-cancel", func(t *testing.T) {
		const stall = 10 * time.Millisecond
		model := newStallBurstModel(4)
		thirdYield := make(chan struct{})
		model.thirdYield = func() { close(thirdYield) }
		_, conv, runs := nativeStallStack(t, model, nativeStallLimits(stall), OnStall(StallDetach))

		ctx, cancel := context.WithCancel(nrrCtx())
		defer cancel()
		stalled := make(chan struct{})
		release := make(chan struct{})
		streamDone := make(chan struct{})
		var got []types.Event
		var streamErr error
		go func() {
			defer close(streamDone)
			for ev, err := range conv.Send(ctx, "s1", nlUser("go")) {
				if err != nil {
					streamErr = err
					continue
				}
				got = append(got, ev)
				if len(got) == 1 {
					close(stalled)
					<-release
				}
			}
		}()
		<-stalled
		cancel()
		select {
		case <-thirdYield:
		case <-time.After(5 * time.Second):
			t.Fatal("third yield did not return after caller cancellation")
		}
		model.release()
		stallWait(t, "run terminal", func() bool {
			runs.mu.Lock()
			runID := runs.runID
			runs.mu.Unlock()
			run, err := runs.ByID(nrrCtx(), runID)
			return err == nil && run.State == stores.Finished
		})
		if runs.SessionLeaseActive(nrrCtx(), "s1") {
			t.Fatal("lease active after the detached run finished")
		}
		close(release)
		<-streamDone
		if streamErr != nil {
			t.Fatalf("send: %v", streamErr)
		}
		if len(got) == 0 {
			t.Fatal("consumer received no events before detaching")
		}
	})

	t.Run("runtime.stall-detach-worker-deadline-wakes", func(t *testing.T) {
		limits := nativeStallLimits(time.Hour)
		limits.MaxWallClock = 200 * time.Millisecond
		model := newStallBurstModel(4)
		_, conv, runs := nativeStallStack(t, model, limits, OnStall(StallDetach))

		ctx := nrrCtx()
		stalled := make(chan struct{})
		release := make(chan struct{})
		streamDone := make(chan struct{})
		var streamErr error
		go func() {
			defer close(streamDone)
			n := 0
			for _, err := range conv.Send(ctx, "s1", nlUser("go")) {
				if err != nil {
					streamErr = err
					continue
				}
				n++
				if n == 1 {
					close(stalled)
					<-release
				}
			}
		}()
		<-stalled
		stallWait(t, "run terminal", func() bool {
			runs.mu.Lock()
			runID := runs.runID
			runs.mu.Unlock()
			run, err := runs.ByID(ctx, runID)
			return err == nil && run.State != stores.Running
		})
		if runs.SessionLeaseActive(ctx, "s1") {
			t.Fatal("lease active after the detached deadline ended")
		}
		close(release)
		<-streamDone
		if streamErr != nil && !errors.Is(streamErr, context.Canceled) && !errors.Is(streamErr, context.DeadlineExceeded) {
			t.Fatalf("send: %v", streamErr)
		}
	})
}

type cancelSensitiveEventLog struct {
	*stores.MemoryEventLog
	onAppend func(stores.Event)
}

func (l *cancelSensitiveEventLog) Append(ctx context.Context, runID string, e stores.Event) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := l.MemoryEventLog.Append(ctx, runID, e); err != nil {
		return err
	}
	if l.onAppend != nil {
		l.onAppend(e)
	}
	return nil
}

func TestNativeCallerCancelRecordsTerminal(t *testing.T) {
	model := newStallBlockModel()
	events := &cancelSensitiveEventLog{
		MemoryEventLog: stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now)),
	}
	_, conv, runs := nativeStallStack(t, model, nativeStallLimits(0), WithConversationEventLog(events))

	ctx, cancel := context.WithCancel(nrrCtx())
	defer cancel()
	var (
		sawDelta  bool
		streamErr error
	)
	for ev, err := range conv.Send(ctx, "s1", nlUser("go")) {
		if err != nil {
			streamErr = err
			continue
		}
		if _, ok := ev.(types.TextDelta); ok && !sawDelta {
			sawDelta = true
			cancel()
		}
	}
	if !sawDelta {
		t.Fatal("send delivered no delta before cancellation")
	}
	if !errors.Is(streamErr, context.Canceled) {
		t.Fatalf("send err = %v, want context.Canceled", streamErr)
	}

	runs.mu.Lock()
	runID := runs.runID
	runs.mu.Unlock()
	records := 0
	for ev, err := range events.Read(nrrCtx(), runID, 0) {
		if err != nil {
			t.Fatalf("read event log: %v", err)
		}
		if _, ok := ev.Payload.(types.TerminalError); ok {
			records++
		}
	}
	if records != 1 {
		t.Fatalf("event log holds %d TerminalError records, want 1", records)
	}
	row, err := runs.ByID(nrrCtx(), runID)
	if err != nil {
		t.Fatalf("run row: %v", err)
	}
	if row.State != stores.Finished && row.State != stores.Failed {
		t.Fatalf("run state = %v, want a terminal row", row.State)
	}
	if runs.SessionLeaseActive(nrrCtx(), "s1") {
		t.Fatal("lease still active after the cancelled run closed")
	}
}

func TestNativeCallerCancelPersistsSettledToolFinished(t *testing.T) {
	ctx, cancel := context.WithCancel(nrrCtx())
	defer cancel()
	tool := &cancelingNativeTool{cancel: cancel}
	events := &cancelSensitiveEventLog{
		MemoryEventLog: stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now)),
	}
	model := (&scriptTurns{turns: [][]types.ModelChunk{
		{toolCall("c1", "push"), {Finish: types.FinishToolUse}},
		{turnTextChunk("done"), {Finish: types.FinishStop}},
	}}).nativeModel()
	_, conv, runs := nativeStallStackTools(t, model, []types.Tool{tool}, nativeStallLimits(0), WithConversationEventLog(events))

	var streamErr error
	for _, err := range conv.Send(ctx, "s1", nlUser("go")) {
		if err != nil {
			streamErr = err
		}
	}
	if !errors.Is(streamErr, context.Canceled) {
		t.Fatalf("send err = %v, want context.Canceled", streamErr)
	}

	runs.mu.Lock()
	runID := runs.runID
	runs.mu.Unlock()
	finished, terminals := 0, 0
	for ev, err := range events.Read(nrrCtx(), runID, 0) {
		if err != nil {
			t.Fatalf("read event log: %v", err)
		}
		switch p := ev.Payload.(type) {
		case types.ToolFinished:
			if p.Result.ID == "c1" && p.Result.Outcome == types.Succeeded {
				finished++
			}
		case types.TerminalError, types.Done:
			terminals++
		}
	}
	if finished != 1 {
		t.Fatalf("event log holds %d settled ToolFinished for c1, want 1", finished)
	}
	if terminals != 1 {
		t.Fatalf("event log holds %d terminal records, want 1", terminals)
	}
	row, err := runs.ByID(nrrCtx(), runID)
	if err != nil {
		t.Fatalf("run row: %v", err)
	}
	if row.State != stores.Finished && row.State != stores.Failed {
		t.Fatalf("run state = %v, want a terminal row", row.State)
	}
	if runs.SessionLeaseActive(nrrCtx(), "s1") {
		t.Fatal("lease still active after the cancelled run closed")
	}
}

func TestNativeCallerCancelAfterDoneKeepsSingleTerminal(t *testing.T) {
	ctx, cancel := context.WithCancel(nrrCtx())
	defer cancel()
	events := &cancelSensitiveEventLog{
		MemoryEventLog: stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now)),
	}
	events.onAppend = func(e stores.Event) {
		if _, ok := e.Payload.(types.Done); ok {
			cancel()
		}
	}
	model := (&scriptTurns{turns: [][]types.ModelChunk{
		{turnTextChunk("hello"), {Finish: types.FinishStop}},
	}}).nativeModel()
	_, conv, runs := nativeStallStack(t, model, nativeStallLimits(0), WithConversationEventLog(events))

	var streamErr error
	for _, err := range conv.Send(ctx, "s1", nlUser("go")) {
		if err != nil {
			streamErr = err
		}
	}
	if streamErr != nil {
		t.Fatalf("send err after Done = %v, want nil", streamErr)
	}

	runs.mu.Lock()
	runID := runs.runID
	runs.mu.Unlock()
	terminals := 0
	for ev, err := range events.Read(nrrCtx(), runID, 0) {
		if err != nil {
			t.Fatalf("read event log: %v", err)
		}
		switch ev.Payload.(type) {
		case types.Done:
			terminals++
		case types.TerminalError:
			t.Fatalf("event log holds a TerminalError after Done: %+v", ev.Payload)
		}
	}
	if terminals != 1 {
		t.Fatalf("event log holds %d Done records, want 1", terminals)
	}
	row, err := runs.ByID(nrrCtx(), runID)
	if err != nil {
		t.Fatalf("run row: %v", err)
	}
	if row.State != stores.Finished {
		t.Fatalf("run state = %v, want Finished", row.State)
	}
	if runs.SessionLeaseActive(nrrCtx(), "s1") {
		t.Fatal("lease still active after the run closed")
	}
}
