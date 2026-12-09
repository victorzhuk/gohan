package gohan

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

var (
	errAppendInputFailed = errors.New("session log unavailable")
	errFinalizeFailed    = errors.New("runs store terminal write failed")
)

// appendFailLog fails Append while armed, so a Send's input append fails
// after the run started.
type appendFailLog struct {
	stores.SessionLog
	mu   sync.Mutex
	fail bool
}

func (l *appendFailLog) setFail(fail bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fail = fail
}

func (l *appendFailLog) Append(ctx context.Context, sessionID string, expectedVersion int64, msgs ...types.Message) (int64, error) {
	l.mu.Lock()
	fail := l.fail
	l.mu.Unlock()
	if fail {
		return 0, errAppendInputFailed
	}
	return l.SessionLog.Append(ctx, sessionID, expectedVersion, msgs...)
}

// failFinalizeRuns refuses the terminal write, so the append failure's
// finalization fails too while the durable lease stays live.
type failFinalizeRuns struct {
	*runsFixture
}

func (f *failFinalizeRuns) Finish(context.Context, stores.Lease, stores.RunState, []types.CallKey, string) error {
	return errFinalizeFailed
}

func (f *failFinalizeRuns) FinishWithReason(context.Context, stores.Lease, stores.RunState, []types.CallKey, string, types.StopReason) error {
	return errFinalizeFailed
}

func untrackRuns(t *testing.T) *runsFixture {
	t.Helper()
	return &runsFixture{
		MemoryRuns: stores.NewMemoryRuns(
			stores.WithMemoryRunClock(time.Now),
			stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
				p, ok := types.PrincipalFrom(ctx)
				return types.RunInfo{Principal: p}, ok
			}),
		),
		onSess: map[string]string{},
	}
}

func untrackConv(t *testing.T, rt *convRT, log stores.SessionLog, runs stores.Runs) *conversation {
	t.Helper()
	stack, err := testBuild()
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	stack.stores = stores.Stores{SessionLog: log}
	events := stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))
	conv, err := NewConversation(stack, "chat", rt,
		WithConversationRuns(runs),
		WithConversationEventLog(events),
	)
	if err != nil {
		t.Fatalf("new conversation: %v", err)
	}
	return conv.(*conversation)
}

// TestSendInputFailureUntracks proves flow.send-input-failure-untracks: a
// failed input append clears the session's live entry before the error
// returns, and the next send is gated only by the durable run lease.
func TestSendInputFailureUntracks(t *testing.T) {
	t.Run("flow.send-input-failure-untracks", func(t *testing.T) {
		log := &appendFailLog{SessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))}
		runs := untrackRuns(t)
		conv := untrackConv(t, &convRT{}, log, runs)
		ctx := principalCtx(context.Background())

		log.setFail(true)
		first := collectStream(conv.Send(ctx, "s1", userMsg("hi")))
		if !errors.Is(first.err, errAppendInputFailed) {
			t.Fatalf("first send error = %v, want the append failure", first.err)
		}
		waitFor(t, "failed append untracked", func() bool { return liveRunID(conv, "s1") == "" })
		if row, err := runs.ByID(context.Background(), runs.onSess["s1"]); err != nil || row.State != stores.Failed {
			t.Fatalf("failed run state = %v, %v, want Failed", row.State, err)
		}

		log.setFail(false)
		second := collectStream(conv.Send(ctx, "s1", userMsg("again")))
		if second.err != nil {
			t.Fatalf("second send: %v", second.err)
		}
		if _, ok := second.evs[len(second.evs)-1].(Done); !ok {
			t.Fatalf("second send last event = %T, want Done", second.evs[len(second.evs)-1])
		}
		runs.mu.Lock()
		starts := runs.starts
		runs.mu.Unlock()
		if starts != 2 {
			t.Fatalf("runs started %d times, want a fresh run per send", starts)
		}
	})

	t.Run("flow.send-input-failure-untracks/failed-finalization-keeps-durable-lease", func(t *testing.T) {
		log := &appendFailLog{SessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))}
		runs := &failFinalizeRuns{runsFixture: untrackRuns(t)}
		conv := untrackConv(t, &convRT{}, log, runs)
		ctx := principalCtx(context.Background())

		log.setFail(true)
		first := collectStream(conv.Send(ctx, "s1", userMsg("hi")))
		if !errors.Is(first.err, errFinalizeFailed) {
			t.Fatalf("first send error = %v, want the finalization failure", first.err)
		}
		waitFor(t, "failed finalization untracked", func() bool { return liveRunID(conv, "s1") == "" })

		// The live entry is gone, but the durable lease still gates the
		// next send until it expires or Recover reclaims it.
		if row, err := runs.ByID(context.Background(), runs.onSess["s1"]); err != nil || row.State != stores.Running {
			t.Fatalf("unfinished run state = %v, %v, want Running", row.State, err)
		}
		second := collectStream(conv.Send(ctx, "s1", userMsg("again")))
		if !errors.Is(second.err, types.ErrRunActive) {
			t.Fatalf("second send error = %v, want ErrRunActive from the durable lease", second.err)
		}
	})
}
