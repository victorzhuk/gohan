package agui

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// pumpConv is a scripted conversation for the pump tests. The embedded
// interface panics on any method the transport must not call.
type pumpConv struct {
	gohan.Conversation
	send   func(ctx context.Context, yield func(types.Event, error) bool)
	attach func(ctx context.Context, runID string, yield func(stores.Event, error) bool)
}

func (c *pumpConv) ActiveRun(ctx context.Context, threadID string) (string, error) {
	return "", types.ErrRunNotActive
}

func (c *pumpConv) Send(ctx context.Context, sessionID string, msg types.Message) iter.Seq2[types.Event, error] {
	return func(yield func(types.Event, error) bool) {
		if c.send != nil {
			c.send(ctx, yield)
		}
	}
}

func (c *pumpConv) AttachStream(ctx context.Context, runID string, afterSeq int64) iter.Seq2[stores.Event, error] {
	if c.attach == nil {
		return emptySeq()
	}
	return func(yield func(stores.Event, error) bool) {
		c.attach(ctx, runID, yield)
	}
}

// spyRuns records the operation lookups the adapter makes so a leg can
// assert the tenant and key the lookup used.
type spyRuns struct {
	stores.Runs
	mu     sync.Mutex
	tenant string
	key    string
}

func (r *spyRuns) ByOperation(ctx context.Context, tenant, key string) (stores.Run, error) {
	r.mu.Lock()
	r.tenant, r.key = tenant, key
	r.mu.Unlock()
	return r.Runs.ByOperation(ctx, tenant, key)
}

func (r *spyRuns) lookup() (tenant, key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tenant, r.key
}

// pumpHarness wires memory stores and one AG-UI server over a scripted
// conversation. serveHTTP attaches the SSE transport for wire-level legs;
// direct legs against startStream and pump must not build one, so a
// synctest bubble stays free of real I/O.
type pumpHarness struct {
	runs   *spyRuns
	events *stores.MemoryEventLog
	conv   *pumpConv
	server *Server
	http   *httptest.Server
}

func newPumpCore(t *testing.T) *pumpHarness {
	t.Helper()
	h := &pumpHarness{
		runs: &spyRuns{Runs: stores.NewMemoryRuns(
			stores.WithMemoryRunClock(time.Now),
			stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
				p, ok := types.PrincipalFrom(ctx)
				return types.RunInfo{Principal: p}, ok
			}),
		)},
		events: stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now)),
		conv:   &pumpConv{},
	}
	srv, err := NewServer(
		func([]types.Tool) (gohan.Conversation, error) { return h.conv, nil },
		WithEventLog(h.events),
		WithRuns(h.runs),
		WithCheckpoints(stores.NewMemoryCheckpoints()),
		WithPrincipal(types.Principal{Subject: "u1", Tenant: "t1"}),
	)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	h.server = srv
	return h
}

func (h *pumpHarness) serveHTTP(t *testing.T) {
	t.Helper()
	h.http = httptest.NewServer(h.server.Handler())
	t.Cleanup(h.http.Close)
}

// recordRow records the run row a scripted send claims, keyed with the
// request's idempotency key.
func (h *pumpHarness) recordRow(ctx context.Context) error {
	key, _ := gohan.IdempotencyKey(ctx)
	_, err := h.runs.Start(ctx, stores.Run{
		SessionID:   "s1",
		RunID:       "r-run",
		OperationID: key,
	}, stores.LeaseTTL)
	return err
}

func requireSingleError(t *testing.T, frames []sseFrame, code, message string) {
	t.Helper()
	if len(frames) != 1 {
		t.Fatalf("frame count = %d, want one RUN_ERROR and nothing else", len(frames))
	}
	if frames[0].typ != TypeRunError {
		t.Fatalf("frame type = %s, want RUN_ERROR", frames[0].typ)
	}
	var re RunError
	if err := json.Unmarshal(frames[0].data, &re); err != nil {
		t.Fatalf("decode RUN_ERROR frame: %v", err)
	}
	if re.Code != code || re.Message != message {
		t.Fatalf("RUN_ERROR = %s/%s, want %s/%s", re.Code, re.Message, code, message)
	}
}

func TestRunPump(t *testing.T) {
	t.Run("early handoff", func(t *testing.T) {
		h := newPumpCore(t)
		h.serveHTTP(t)
		h.conv.send = func(ctx context.Context, yield func(types.Event, error) bool) {
			yield(types.Done{Reason: types.StopHandedOff}, nil)
		}
		frames := postAt(t, h.http.URL, runInput("s1", "r1"))
		if len(frames) != 1 {
			t.Fatalf("frame count = %d, want one CUSTOM frame", len(frames))
		}
		if frames[0].typ != TypeCustom {
			t.Fatalf("frame type = %s, want CUSTOM", frames[0].typ)
		}
		var c Custom
		if err := json.Unmarshal(frames[0].data, &c); err != nil {
			t.Fatalf("decode CUSTOM frame: %v", err)
		}
		if c.Name != "gohan.handed_off" {
			t.Fatalf("custom name = %q, want gohan.handed_off", c.Name)
		}
	})

	t.Run("delayed row", func(t *testing.T) {
		h := newPumpCore(t)
		h.serveHTTP(t)
		h.conv.send = func(ctx context.Context, yield func(types.Event, error) bool) {
			time.Sleep(20 * time.Millisecond)
			if err := h.recordRow(ctx); err != nil {
				yield(nil, err)
				return
			}
			yield(types.Done{Reason: types.StopCompleted}, nil)
		}
		h.conv.attach = func(ctx context.Context, runID string, yield func(stores.Event, error) bool) {
			yield(stores.Event{Payload: types.Done{Reason: types.StopCompleted}, Meta: types.EventMeta{Seq: 1}}, nil)
		}
		frames := postAt(t, h.http.URL, runInput("s1", "r1"))
		if frames[0].typ != TypeRunStarted {
			t.Fatalf("first frame type = %s, want RUN_STARTED", frames[0].typ)
		}
		requireFinished(t, frames)
	})

	t.Run("tenant scope", func(t *testing.T) {
		h := newPumpCore(t)
		h.serveHTTP(t)
		h.conv.send = func(ctx context.Context, yield func(types.Event, error) bool) {
			if err := h.recordRow(ctx); err != nil {
				yield(nil, err)
				return
			}
			yield(types.Done{Reason: types.StopCompleted}, nil)
		}
		h.conv.attach = func(ctx context.Context, runID string, yield func(stores.Event, error) bool) {
			yield(stores.Event{Payload: types.Done{Reason: types.StopCompleted}, Meta: types.EventMeta{Seq: 1}}, nil)
		}
		in := runInput("s1", "r1")
		frames := postAt(t, h.http.URL, in)
		requireFinished(t, frames)
		tenant, key := h.runs.lookup()
		if tenant != "t1" {
			t.Fatalf("operation lookup tenant = %q, want t1", tenant)
		}
		if want := operationKey(in); key != want {
			t.Fatalf("operation lookup key = %q, want %q", key, want)
		}
	})

	t.Run("cancellation", func(t *testing.T) {
		h := newPumpCore(t)
		in := runInput("s1", "r1")
		key := operationKey(in)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ctx = gohan.WithIdempotencyKey(ctx, key)
		exited := make(chan struct{})
		seq := func(yield func(types.Event, error) bool) {
			defer close(exited)
			<-ctx.Done()
		}
		go func() {
			time.Sleep(10 * time.Millisecond)
			cancel()
		}()
		_, err := h.server.startStream(ctx, h.conv, in, key, func() iter.Seq2[types.Event, error] { return seq })
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("startStream err = %v, want context.Canceled", err)
		}
		select {
		case <-exited:
		case <-time.After(2 * time.Second):
			t.Fatal("pump did not exit after cancellation")
		}
	})

	t.Run("timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := newPumpCore(t)
			in := runInput("s1", "r1")
			key := operationKey(in)
			ctx := gohan.WithIdempotencyKey(context.Background(), key)
			seq := func(yield func(types.Event, error) bool) {}
			_, err := h.server.startStream(ctx, h.conv, in, key, func() iter.Seq2[types.Event, error] { return seq })
			if err == nil || err.Error() != "agui: run did not record its operation in time" {
				t.Fatalf("startStream err = %v, want the deadline error", err)
			}
		})
	})

	t.Run("pre-row terminal error", func(t *testing.T) {
		h := newPumpCore(t)
		h.serveHTTP(t)
		h.conv.send = func(ctx context.Context, yield func(types.Event, error) bool) {
			yield(types.TerminalError{Problem: types.Problem{Code: types.CodeRunActive, Title: "Run active"}}, nil)
		}
		start := time.Now()
		frames := postAt(t, h.http.URL, runInput("s1", "r1"))
		if elapsed := time.Since(start); elapsed >= time.Second {
			t.Fatalf("terminal error took %v, want it well before the 2s deadline", elapsed)
		}
		requireSingleError(t, frames, "gohan.run_active", "Run active")
	})

	t.Run("pre-row go error", func(t *testing.T) {
		h := newPumpCore(t)
		h.serveHTTP(t)
		h.conv.send = func(ctx context.Context, yield func(types.Event, error) bool) {
			yield(nil, errors.New("fixture: boom"))
		}
		in := runInput("s1", "r1")
		key := operationKey(in)
		ctx := gohan.WithIdempotencyKey(context.Background(), key)
		st, err := h.server.startStream(ctx, h.conv, in, key, func() iter.Seq2[types.Event, error] {
			return h.conv.Send(ctx, "s1", types.Message{})
		})
		if st != nil {
			t.Fatal("startStream returned a stream for a Go error")
		}
		if err == nil || err.Error() != "fixture: boom" {
			t.Fatalf("startStream err = %v, want fixture: boom", err)
		}
		frames := postAt(t, h.http.URL, runInput("s1", "r1"))
		requireSingleError(t, frames, "gohan.internal", "Internal error")
	})

	t.Run("pump drains after caller stops", func(t *testing.T) {
		out := make(chan pumpTuple, 4)
		count := 0
		seq := func(yield func(types.Event, error) bool) {
			for i := range 6 {
				count++
				var ev types.Event
				if i == 0 {
					ev = types.Done{Reason: types.StopCompleted}
				} else {
					ev = types.TextDelta{MessageID: "m1", Delta: "a"}
				}
				if !yield(ev, nil) {
					return
				}
			}
		}
		pump(seq, out)
		if count != 6 {
			t.Fatalf("iterator consumed %d of 6 events", count)
		}
		if _, ok := <-out; !ok {
			t.Fatal("channel closed before the terminal tuple was readable")
		}
		if _, ok := <-out; ok {
			t.Fatal("channel stayed open after the iterator ended")
		}
	})

	t.Run("pump nonblocking", func(t *testing.T) {
		out := make(chan pumpTuple)
		count := 0
		seq := func(yield func(types.Event, error) bool) {
			for i := range 4 {
				count++
				var ev types.Event
				if i == 0 {
					ev = types.Done{Reason: types.StopCompleted}
				} else {
					ev = types.TextDelta{MessageID: "m1", Delta: "a"}
				}
				if !yield(ev, nil) {
					return
				}
			}
		}
		pump(seq, out)
		if count != 4 {
			t.Fatalf("iterator consumed %d of 4 events", count)
		}
		if _, ok := <-out; ok {
			t.Fatal("dropped notification became readable on a receiver-less channel")
		}
	})
}
