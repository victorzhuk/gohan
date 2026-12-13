package gohan

import (
	"context"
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
