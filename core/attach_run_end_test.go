package gohan

import (
	"context"
	"errors"
	"iter"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestFinishedRunFeedbackReplay(t *testing.T) {
	conv := streamSetup(t, &detRT{})
	ctx := WithIdempotencyKey(principalCtx(t.Context()), "feedback-replay")
	conv.stack.stores.Runs = conv.runs
	conv.stack.stores.EventLog = conv.events
	conv.stack.stores.Feedback = stores.NewMemoryFeedback(
		stores.WithMemoryFeedbackPrincipals(types.PrincipalFrom),
		stores.WithFeedbackSessionOwner(sessionOwnerReader(conv.log).Owner),
	)
	first := collectStream(conv.Send(ctx, "s1", userMsg("hi")))
	if first.err != nil {
		t.Fatal(first.err)
	}
	run, err := conv.runs.ByOperation(ctx, "t-a", "feedback-replay")
	if err != nil {
		t.Fatal(err)
	}
	signal := feedbackSignal()
	signal.Target = types.FeedbackTarget{RunID: run.RunID}
	if err := conv.stack.Feedback(ctx, "s1", signal); err != nil {
		t.Fatal(err)
	}
	log := eventRecords(t, conv.events, run.RunID)
	if len(log) < 2 {
		t.Fatalf("expected Done and feedback, got %v", log)
	}
	if _, ok := log[len(log)-1].Payload.(types.FeedbackRecorded); !ok {
		t.Fatal("feedback absent from event log")
	}
	done := log[len(log)-2]
	if _, ok := done.Payload.(Done); !ok {
		t.Fatalf("event before feedback = %T, want Done", done.Payload)
	}
	retry := collectStream(conv.Send(ctx, "s1", userMsg("hi")))
	if retry.err != nil || len(retry.evs) != len(first.evs) {
		t.Errorf("retry = %v, %v, want original stream", retry.evs, retry.err)
	}
	late, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	evs, errs := drain(t, conv.AttachStream(late, run.RunID, done.Meta.Seq))
	if len(evs) != 0 || len(errs) != 0 {
		t.Fatalf("attach after Done = %v, %v, want empty stream", evs, errs)
	}
}

// TestAttachRunEnd proves flow.run-end-marker-released: once a run's last
// event is delivered and every attacher has stopped, the run leaves no
// waiting state behind and a late attach resolves the terminal outcome from
// the store instead of waiting.
func TestAttachRunEnd(t *testing.T) {
	t.Run("flow.run-end-marker-released", func(t *testing.T) {
		rt := &detRT{pre: 2, entered: make(chan struct{}), gate: make(chan struct{})}
		conv := streamSetup(t, rt)
		ctx := principalCtx(context.Background())
		start := make(chan streamResult, 1)
		go func() { start <- collectStream(conv.Send(ctx, "s1", userMsg("hi"))) }()
		<-rt.entered
		runID := liveRunID(conv, "s1")
		if runID == "" {
			t.Fatal("run id unknown")
		}

		// One attacher rides the live run; its stop must leave no waiters
		// behind once the run ends.
		type attached struct {
			evs  []stores.Event
			errs []error
		}
		live := make(chan attached, 1)
		liveCtx, cancelLive := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancelLive()
		go func() {
			var out attached
			for ev, err := range conv.AttachStream(principalCtx(liveCtx), runID, 0) {
				if err != nil {
					out.errs = append(out.errs, err)
					continue
				}
				out.evs = append(out.evs, ev)
			}
			live <- out
		}()
		waitFor(t, "attacher subscribed", func() bool {
			conv.mu.Lock()
			defer conv.mu.Unlock()
			return len(conv.waiters[runID]) > 0
		})
		close(rt.gate)
		select {
		case got := <-live:
			if len(got.errs) != 0 {
				t.Fatalf("live attach errors = %v, want none", got.errs)
			}
			if _, ok := got.evs[len(got.evs)-1].Payload.(Done); !ok {
				t.Fatalf("last live event = %T, want Done", got.evs[len(got.evs)-1].Payload)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("live attach did not end with the run")
		}
		got := <-start
		if got.err != nil {
			t.Fatalf("send: %v", got.err)
		}
		waitFor(t, "run finalized", func() bool {
			row, err := conv.runByID(context.Background(), runID)
			return err == nil && row.State == stores.Finished
		})
		waitFor(t, "session untracked", func() bool { return liveRunID(conv, "s1") == "" })
		waitFor(t, "run waiters dropped", func() bool {
			conv.mu.Lock()
			defer conv.mu.Unlock()
			return len(conv.waiters) == 0
		})

		// A late attach resolves the boundary from the store at every
		// cursor: before the terminal event it replays it; at or past it,
		// the stored row ends the sequence with nothing left to deliver.
		terminal := int64(0)
		total := 0
		for ev, err := range conv.events.Read(context.Background(), runID, 0) {
			if err != nil {
				t.Fatalf("read events: %v", err)
			}
			total++
			terminal = ev.Meta.Seq
		}
		if total == 0 || terminal == 0 {
			t.Fatalf("recorded events = %d, terminal seq = %d, want a terminal record", total, terminal)
		}
		for _, tc := range []struct {
			name  string
			after int64
			want  int
		}{
			{"before", 0, total},
			{"at", terminal, 0},
			{"past", terminal + 1, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				lateCtx, cancelLate := context.WithTimeout(context.Background(), time.Second)
				defer cancelLate()
				evs, errs := drain(t, conv.AttachStream(principalCtx(lateCtx), runID, tc.after))
				if len(errs) != 0 {
					t.Fatalf("late attach errors = %v, want it to end without waiting", errs)
				}
				if len(evs) != tc.want {
					t.Fatalf("attach after %d delivered %d events, want %d", tc.after, len(evs), tc.want)
				}
			})
		}
	})
}

type attachResult struct {
	evs  []stores.Event
	errs []error
}

func TestAttachRemoteRunEnd(t *testing.T) {
	t.Run("streams.remote-attach-terminates", func(t *testing.T) {
		prevWait := terminalPublicationWait
		terminalPublicationWait = 150 * time.Millisecond
		defer func() { terminalPublicationWait = prevWait }()

		_, observer := crossInstanceConvs(t, &detRT{})
		ctx := principalCtx(context.Background())
		if _, err := observer.log.Append(ctx, "s1", 0, userMsg("hi")); err != nil {
			t.Fatalf("seed session: %v", err)
		}
		lease, err := observer.runs.Start(context.Background(), stores.Run{
			SessionID: "s1", RunID: "r1", Flow: "chat",
		}, stores.LeaseTTL)
		if err != nil {
			t.Fatalf("seed run: %v", err)
		}
		attachCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		done := make(chan attachResult, 1)
		go func() {
			var out attachResult
			for ev, err := range observer.AttachStream(principalCtx(attachCtx), "r1", 0) {
				if err != nil {
					out.errs = append(out.errs, err)
					continue
				}
				out.evs = append(out.evs, ev)
			}
			done <- out
		}()
		waitFor(t, "observer subscribed", func() bool {
			observer.mu.Lock()
			defer observer.mu.Unlock()
			return len(observer.waiters["r1"]) > 0
		})
		if err := observer.runs.Finish(context.Background(), lease, stores.Finished, nil, ""); err != nil {
			t.Fatalf("finish run: %v", err)
		}
		var out attachResult
		select {
		case out = <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("remote attach did not terminate")
		}
		if len(out.evs) != 0 {
			t.Fatalf("remote attach delivered %v, want none", out.evs)
		}
		if len(out.errs) != 1 || !errors.Is(out.errs[0], types.ErrTerminalEventMissing) {
			t.Fatalf("remote attach errors = %v, want ErrTerminalEventMissing", out.errs)
		}
	})
}

func TestAttachRemoteLateCursor(t *testing.T) {
	conv := streamSetup(t, &detRT{})
	ctx := WithIdempotencyKey(principalCtx(context.Background()), "remote-attach")
	got := collectStream(conv.Send(ctx, "s1", userMsg("hi")))
	if got.err != nil {
		t.Fatalf("send: %v", got.err)
	}
	run, err := conv.runs.ByOperation(ctx, "t-a", "remote-attach")
	if err != nil {
		t.Fatalf("by operation: %v", err)
	}
	waitFor(t, "run finalized", func() bool {
		row, err := conv.runByID(context.Background(), run.RunID)
		return err == nil && row.State == stores.Finished
	})
	var last int64
	for ev, err := range conv.events.Read(context.Background(), run.RunID, 0) {
		if err != nil {
			t.Fatalf("read events: %v", err)
		}
		last = ev.Meta.Seq
	}
	lateCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	evs, errs := drain(t, conv.AttachStream(principalCtx(lateCtx), run.RunID, last))
	if len(errs) != 0 || len(evs) != 0 {
		t.Fatalf("remote attach = %v, %v, want empty end", evs, errs)
	}
}

// publishingLog blocks the terminal Done append until released and counts
// reads, so the test can hold publication open while an attach waits.
type publishingLog struct {
	*stores.MemoryEventLog
	release chan struct{}
	blocked chan struct{}
	once    sync.Once
	reads   atomic.Int64
}

func (l *publishingLog) Append(ctx context.Context, runID string, e stores.Event) error {
	if _, ok := e.Payload.(Done); ok {
		l.once.Do(func() { close(l.blocked) })
		select {
		case <-l.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return l.MemoryEventLog.Append(ctx, runID, e)
}

func (l *publishingLog) Read(ctx context.Context, runID string, afterSeq int64) iter.Seq2[stores.Event, error] {
	l.reads.Add(1)
	return l.MemoryEventLog.Read(ctx, runID, afterSeq)
}

func TestAttachTerminalPublicationGate(t *testing.T) {
	prevWait := terminalPublicationWait
	terminalPublicationWait = 2 * time.Second
	defer func() { terminalPublicationWait = prevWait }()

	log := &publishingLog{
		MemoryEventLog: stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now)),
		release:        make(chan struct{}),
		blocked:        make(chan struct{}),
	}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(log.release) }) }
	defer release()

	rt := &detRT{pre: 2, entered: make(chan struct{}), gate: make(chan struct{})}
	conv := streamSetup(t, rt, Detached(), WithConversationEventLog(log))
	ctx := principalCtx(context.Background())
	started := make(chan streamResult, 1)
	go func() { started <- collectStream(conv.Send(ctx, "s1", userMsg("hi"))) }()
	<-rt.entered
	runID := liveRunID(conv, "s1")
	if runID == "" {
		t.Fatal("run id unknown")
	}
	close(rt.gate)
	select {
	case <-log.blocked:
	case <-time.After(3 * time.Second):
		t.Fatal("Done append did not start")
	}
	row, err := conv.runByID(context.Background(), runID)
	if err != nil {
		t.Fatalf("run row: %v", err)
	}
	if row.State != stores.Finished {
		t.Fatalf("run state = %v, want Finished before Done publishes", row.State)
	}

	baseReads := log.reads.Load()
	attachCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	done := make(chan attachResult, 1)
	go func() {
		var out attachResult
		for ev, err := range conv.AttachStream(principalCtx(attachCtx), runID, 0) {
			if err != nil {
				out.errs = append(out.errs, err)
				continue
			}
			out.evs = append(out.evs, ev)
		}
		done <- out
	}()
	waitFor(t, "attach waiting for Done publication", func() bool {
		return log.reads.Load()-baseReads >= 3
	})
	release()
	var out attachResult
	select {
	case out = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("attach did not resolve after Done published")
	}
	if len(out.errs) != 0 {
		t.Fatalf("attach errors = %v, want none", out.errs)
	}
	if len(out.evs) == 0 {
		t.Fatal("attach delivered nothing")
	}
	if _, ok := out.evs[len(out.evs)-1].Payload.(Done); !ok {
		t.Fatalf("last event = %T, want Done", out.evs[len(out.evs)-1].Payload)
	}
	waitFor(t, "run worker finished", func() bool { return liveRunID(conv, "s1") == "" })
}

// bareStaleEventLog strips retained-floor detail from stores.ErrStaleCursor
// so the attach path relies only on the sentinel the EventLog port documents.
type bareStaleEventLog struct{ stores.EventLog }

func (l bareStaleEventLog) Read(ctx context.Context, runID string, afterSeq int64) iter.Seq2[stores.Event, error] {
	return func(yield func(stores.Event, error) bool) {
		for e, err := range l.EventLog.Read(ctx, runID, afterSeq) {
			if errors.Is(err, stores.ErrStaleCursor) {
				err = stores.ErrStaleCursor
			}
			if !yield(e, err) {
				return
			}
		}
	}
}

func TestAttachRetainedTerminalWindow(t *testing.T) {
	stack, err := testBuild()
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	log := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	events := bareStaleEventLog{EventLog: stores.NewMemoryEventLog(
		stores.WithMemoryEventLogClock(time.Now),
		stores.WithMemoryEventLogCapacity(3),
	)}
	runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now))
	stack.stores = stores.Stores{SessionLog: log}
	ctx := principalCtx(context.Background())
	if _, err := log.Append(ctx, "s1", 0, userMsg("hi")); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	lease, err := runs.Start(context.Background(), stores.Run{
		SessionID: "s1", RunID: "r1", Flow: "chat",
	}, stores.LeaseTTL)
	if err != nil {
		t.Fatalf("seed run: %v", err)
	}
	for _, payload := range []types.Event{
		types.TextDelta{Delta: "a"},
		types.TextDelta{Delta: "b"},
		types.TextDelta{Delta: "c"},
		types.Done{Reason: types.StopCompleted, Seq: 4},
		types.FeedbackRecorded{Target: types.FeedbackTarget{RunID: "r1"}, Name: "rating", Value: "good"},
	} {
		if err := events.Append(context.Background(), "r1", stores.Event{Payload: payload}); err != nil {
			t.Fatalf("append event: %v", err)
		}
	}
	if err := runs.Finish(context.Background(), lease, stores.Finished, nil, ""); err != nil {
		t.Fatalf("finish run: %v", err)
	}
	conv, err := NewConversation(stack, "chat", &detRT{},
		WithConversationRuns(runs),
		WithConversationEventLog(events),
	)
	if err != nil {
		t.Fatalf("new conversation: %v", err)
	}
	for _, tc := range []struct {
		name    string
		after   int64
		want    int
		wantErr error
	}{
		{"done at cursor", 4, 0, nil},
		{"feedback past cursor", 5, 0, nil},
		{"before done", 2, 2, nil},
		{"stale cursor", 1, 0, stores.ErrStaleCursor},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attachCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			evs, errs := drain(t, conv.(*conversation).AttachStream(principalCtx(attachCtx), "r1", tc.after))
			if tc.wantErr != nil {
				if len(errs) != 1 || !errors.Is(errs[0], tc.wantErr) {
					t.Fatalf("attach errors = %v, want %v", errs, tc.wantErr)
				}
			} else if len(errs) != 0 {
				t.Fatalf("attach errors = %v, want none", errs)
			}
			if len(evs) != tc.want {
				t.Fatalf("attach delivered %d events, want %d", len(evs), tc.want)
			}
		})
	}
}

func TestAttachRefreshLookupError(t *testing.T) {
	stack, err := testBuild()
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	log := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	events := stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))
	runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now))
	stack.stores = stores.Stores{SessionLog: log}
	ctx := principalCtx(context.Background())
	if _, err := log.Append(ctx, "s1", 0, userMsg("hi")); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := runs.Start(context.Background(), stores.Run{
		SessionID: "s1", RunID: "r1", Flow: "chat",
	}, stores.LeaseTTL); err != nil {
		t.Fatalf("seed run: %v", err)
	}
	var calls atomic.Int64
	wrapped := runsByIDFunc{Runs: runs, byID: func(ctx context.Context, runID string) (stores.Run, error) {
		if calls.Add(1) == 1 {
			return runs.ByID(ctx, runID)
		}
		return stores.Run{}, errBoom
	}}
	conv, err := NewConversation(stack, "chat", &detRT{},
		WithConversationRuns(wrapped),
		WithConversationEventLog(events),
	)
	if err != nil {
		t.Fatalf("new conversation: %v", err)
	}
	evs, errs := drain(t, conv.(*conversation).AttachStream(principalCtx(context.Background()), "r1", 0))
	if len(evs) != 0 {
		t.Fatalf("attach delivered %v, want none", evs)
	}
	if len(errs) != 1 || !errors.Is(errs[0], errBoom) {
		t.Fatalf("attach errors = %v, want errBoom", errs)
	}
}
