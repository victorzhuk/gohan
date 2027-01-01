package agui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// maxRunInputBytes caps one RunAgentInput frame at the POST /run body limit.
const maxRunInputBytes = 1 << 20

// errRunBusy marks a steer that needs a fresh run while the connection
// already pumps one; it renders as the gohan.run_active problem.
var errRunBusy = fmt.Errorf("agui: another run is already live on this connection: %w", types.ErrRunActive)

// ServeWebSocket serves one AG-UI run over WebSocket. The first text frame
// carries the RunAgentInput; the run's mapped events follow as text frames,
// and later frames steer the active run.
func (s *Server) ServeWebSocket(w http.ResponseWriter, r *http.Request) {
	if s.principal == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	threadID := r.URL.Query().Get("threadId")
	if threadID == "" {
		http.Error(w, "missing threadId", http.StatusBadRequest)
		return
	}
	runIDQuery := r.URL.Query().Get("runId")
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = c.CloseNow() }()
	c.SetReadLimit(maxRunInputBytes)

	ctx := gohan.WithPrincipal(r.Context(), *s.principal)
	typ, data, err := c.Read(ctx)
	if err != nil {
		return
	}
	if typ != websocket.MessageText {
		_ = c.Close(websocket.StatusUnsupportedData, "expected text frame")
		return
	}
	in, err := DecodeRunAgentInput(bytes.NewReader(data))
	if err != nil {
		_ = c.Close(websocket.StatusInvalidFramePayloadData, "invalid run input")
		return
	}

	runs := newRunTracker(ctx)
	defer runs.close()

	var sendMu sync.Mutex
	send := func(evs ...any) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		return runs.write(c, evs...)
	}
	runs.render = func(err error) { _ = send(runErrorFrom(err)) }
	if err := authorizeTarget(in, threadID, runIDQuery); err != nil {
		_ = send(runErrorFrom(err))
		_ = c.Close(websocket.StatusNormalClosure, "")
		return
	}
	// pump maps one event through the stream's mapper, stamps fork
	// metadata and writes the frames; it reports the terminal marker.
	pump := func(st *stream, inputThreadID string, e stores.Event) (bool, error) {
		sendMu.Lock()
		defer sendMu.Unlock()
		terminal := false
		for _, ev := range st.mapper.Map(e.Payload, e.Meta) {
			switch ev.(type) {
			case RunFinished, RunError:
				terminal = true
			}
			if err := runs.write(c, s.withThreadMeta(ev, st, inputThreadID)); err != nil {
				return false, err
			}
		}
		return terminal, nil
	}
	// deliver drains one run's events into wire frames until the stream
	// errors or reaches its terminal marker.
	deliver := func(st *stream, inputThreadID string) {
		for e, err := range st.events {
			if err != nil {
				_ = send(runErrorFrom(err))
				return
			}
			terminal, err := pump(st, inputThreadID, e)
			if err != nil || terminal {
				return
			}
		}
		for _, ev := range st.mapper.Close() {
			_ = send(s.withThreadMeta(ev, st, inputThreadID))
		}
	}

	st, err := s.open(runs.ctx, in)
	if err != nil {
		_ = send(runErrorFrom(err))
		_ = c.Close(websocket.StatusNormalClosure, "")
		return
	}
	if st.mapper == nil {
		for _, err := range st.events {
			if errors.Is(err, errHandedOff) {
				_ = send(Custom{Type: TypeCustom, Name: "gohan.handed_off"})
				continue
			}
			_ = send(runErrorFrom(err))
		}
		_ = c.Close(websocket.StatusNormalClosure, "")
		return
	}
	if err := send(st.mapper.Begin(s.snapshotFor(ctx, st.threadID))...); err != nil {
		return
	}
	for _, ev := range st.initial {
		_ = send(s.withThreadMeta(ev, st, in.ThreadID))
	}

	runs.pump(func(_ context.Context) {
		defer func() { _ = c.Close(websocket.StatusNormalClosure, "") }()
		deliver(st, in.ThreadID)
	})

	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		next, err := DecodeRunAgentInput(bytes.NewReader(data))
		if err != nil {
			continue
		}
		if err := authorizeTarget(next, threadID, runIDQuery); err != nil {
			_ = send(runErrorFrom(err))
			continue
		}
		err = s.steer(ctx, st, next)
		if err == nil {
			continue
		}
		if !errors.Is(err, types.ErrRunNotActive) {
			_ = send(runErrorFrom(err))
			continue
		}
		if !runs.spawn(func(pctx context.Context) {
			fresh, err := s.open(pctx, next)
			if err != nil {
				_ = send(runErrorFrom(err))
				return
			}
			if fresh.mapper == nil {
				for _, err := range fresh.events {
					if errors.Is(err, errHandedOff) {
						_ = send(Custom{Type: TypeCustom, Name: "gohan.handed_off"})
						continue
					}
					_ = send(runErrorFrom(err))
				}
				return
			}
			if err := send(fresh.mapper.Begin(s.snapshotFor(pctx, fresh.threadID))...); err != nil {
				return
			}
			for _, ev := range fresh.initial {
				_ = send(s.withThreadMeta(ev, fresh, next.ThreadID))
			}
			deliver(fresh, next.ThreadID)
		}) {
			_ = send(runErrorFrom(errRunBusy))
		}
	}
}

// authorizeTarget binds one action to the thread and optional run the host
// authorized for this connection.
func authorizeTarget(in RunAgentInput, threadID, runID string) error {
	if in.ThreadID != threadID {
		return fmt.Errorf("agui: action thread %q is outside the authorized thread %q: %w", in.ThreadID, threadID, types.ErrSessionForbidden)
	}
	if runID != "" && in.RunID != runID {
		return fmt.Errorf("agui: action run %q is outside the authorized run %q: %w", in.RunID, runID, types.ErrSessionForbidden)
	}
	return nil
}

// wsWriteTimeout bounds each frame write so a client that stops reading
// cannot pin a pump longer than one frame.
const wsWriteTimeout = 30 * time.Second

// wsDeliveryBudget bounds the cumulative time one connection spends inside
// frame writes: a client that trickles reads is cut after a few stalls
// while healthy clients accumulate microseconds.
const wsDeliveryBudget = 2 * time.Minute

// write encodes one batch of wire events and sends each as a text frame.
// Every frame write is bounded by the per-frame timeout and by what is left
// of the connection's delivery budget; crossing either bound fails the
// write and closes the connection, so the handler's read loop ends and the
// pumps join.
func (t *runTracker) write(c *websocket.Conn, evs ...any) error {
	for _, ev := range evs {
		payload, err := Encode(ev)
		if err != nil {
			return fmt.Errorf("agui: encode event: %w", err)
		}
		t.mu.Lock()
		limit := min(wsWriteTimeout, t.deliveryLeft)
		t.mu.Unlock()
		// The library's frame lock selects among ready cases, so an
		// already-expired write context can lose to a free lock and still
		// write a frame. A cut connection must stay cut: check the bounds
		// here and close before entering that select.
		if limit <= 0 {
			_ = c.CloseNow()
			return fmt.Errorf("agui: delivery budget spent: %w", context.DeadlineExceeded)
		}
		if err := t.ctx.Err(); err != nil {
			_ = c.CloseNow()
			return err
		}
		start := time.Now()
		wctx, cancel := context.WithTimeout(t.ctx, limit)
		err = c.Write(wctx, websocket.MessageText, payload)
		cancel()
		t.mu.Lock()
		t.deliveryLeft -= time.Since(start)
		t.mu.Unlock()
		if err != nil {
			// A dead write means a dead connection: close so the
			// handler's read loop ends and the pumps join.
			_ = c.CloseNow()
			return err
		}
	}
	return nil
}

// runTracker owns the run pumps of one websocket connection. The pumps
// write on a connection context cancelled at close, every pump is joined
// before the handler returns, and a pump panic is rendered as a RUN_ERROR
// event instead of crashing the process. At most one spawned run is live:
// spawn reports false while one runs, and the caller renders errRunBusy.
// The tracker also owns the connection's delivery budget, the cumulative
// time left for frame writes before the connection is cut.
type runTracker struct {
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	render func(error)

	mu           sync.Mutex
	busy         bool
	deliveryLeft time.Duration
}

func newRunTracker(ctx context.Context) *runTracker {
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	return &runTracker{ctx: runCtx, cancel: cancel, deliveryLeft: wsDeliveryBudget}
}

// pump drives one run delivery on the connection context. A panic in the
// delivery is logged once and rendered as a RUN_ERROR event; the
// connection survives.
func (t *runTracker) pump(run func(ctx context.Context)) {
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			slog.Default().Warn("agui: run pump panic", "err", rec)
			t.render(fmt.Errorf("agui: run pump panic: %v", rec))
		}()
		run(t.ctx)
	}()
}

// spawn starts the run body unless a spawned run is already live. It
// reports false when the caller must render a busy error instead.
func (t *runTracker) spawn(run func(ctx context.Context)) bool {
	t.mu.Lock()
	if t.busy {
		t.mu.Unlock()
		return false
	}
	t.busy = true
	t.mu.Unlock()
	t.pump(func(ctx context.Context) {
		defer func() {
			t.mu.Lock()
			t.busy = false
			t.mu.Unlock()
		}()
		run(ctx)
	})
	return true
}

// liveSpawned reports how many spawned runs are live.
func (t *runTracker) liveSpawned() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.busy {
		return 1
	}
	return 0
}

// close cancels the connection context and joins every pump goroutine.
func (t *runTracker) close() {
	t.cancel()
	t.wg.Wait()
}
