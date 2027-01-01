package agui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// fakeConv is a scripted conversation for the websocket lifecycle tests.
// The embedded interface panics on any method the transport must not call.
type fakeConv struct {
	gohan.Conversation
	h         *wsHarness
	script    convScript
	idx       int
	sessionID string
}

// runSession returns the forked session this conversation's run executes on.
// The harness seeds the parent thread in newWSHarness, so every run belongs
// to a real session lineage the server can verify.
func (c *fakeConv) runSession(ctx context.Context, threadID string) (string, error) {
	if c.sessionID != "" {
		return c.sessionID, nil
	}
	hist, err := c.h.sessions.Load(ctx, threadID)
	if err != nil {
		return "", err
	}
	if len(hist.Messages) == 0 {
		return "", errors.New("ws harness: authorized thread has no message to fork")
	}
	id, err := c.h.sessions.Fork(ctx, threadID, hist.Messages[0].ID)
	if err != nil {
		return "", err
	}
	c.sessionID = id
	return id, nil
}

// convScript drives one conversation instance: steerErr makes a run
// report inactive, send records the run row and feeds startStream's
// pump, attach drives the delivery pump the tracker owns.
type convScript struct {
	steerErr error
	send     func(c *fakeConv, ctx context.Context, sessionID string, yield func(types.Event, error) bool)
	attach   func(ctx context.Context, runID string, yield func(stores.Event, error) bool)
}

func (c *fakeConv) ActiveRun(ctx context.Context, threadID string) (string, error) {
	return "", types.ErrRunNotActive
}

func (c *fakeConv) Steer(ctx context.Context, threadID string, msg types.Message) error {
	if c.script.steerErr != nil {
		return c.script.steerErr
	}
	return nil
}

func (c *fakeConv) Send(ctx context.Context, sessionID string, msg types.Message) iter.Seq2[types.Event, error] {
	return func(yield func(types.Event, error) bool) {
		c.h.recordSend()
		key, _ := gohan.IdempotencyKey(ctx)
		sid, err := c.runSession(ctx, sessionID)
		if err != nil {
			yield(nil, err)
			return
		}
		_, err = c.h.runs.Start(ctx, stores.Run{
			SessionID:   sid,
			RunID:       fmt.Sprintf("wsr-%d", c.idx),
			OperationID: key,
		}, stores.LeaseTTL)
		if err != nil {
			yield(nil, err)
			return
		}
		if c.script.send != nil {
			c.script.send(c, ctx, sessionID, yield)
		}
	}
}

func (c *fakeConv) AttachStream(ctx context.Context, runID string, afterSeq int64) iter.Seq2[stores.Event, error] {
	if c.script.attach == nil {
		return emptySeq()
	}
	return func(yield func(stores.Event, error) bool) {
		c.script.attach(ctx, runID, yield)
	}
}

// wsHarness wires the stores and one AG-UI server over scripted
// conversations. Conversations are built in script order; sends counts
// every run the transport started.
type wsHarness struct {
	scripts     []convScript
	runs        *stores.MemoryRuns
	events      *stores.MemoryEventLog
	sessions    *stores.MemorySessionLog
	cps         *stores.MemoryCheckpoints
	http        *httptest.Server
	handlerDone chan struct{}

	mu    sync.Mutex
	convs []*fakeConv
	sends int
}

func (h *wsHarness) recordSend() {
	h.mu.Lock()
	h.sends++
	h.mu.Unlock()
}

func (h *wsHarness) sendCalls() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sends
}

// spawnedConvs reports how many conversations were built beyond the
// connection's first one.
func (h *wsHarness) spawnedConvs() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.convs) - 1
}

func (h *wsHarness) factory(tools []types.Tool) (gohan.Conversation, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	idx := len(h.convs)
	var script convScript
	if idx < len(h.scripts) {
		script = h.scripts[idx]
	}
	c := &fakeConv{h: h, script: script, idx: idx}
	h.convs = append(h.convs, c)
	return c, nil
}

func newWSHarness(t *testing.T, scripts ...convScript) *wsHarness {
	t.Helper()
	h := &wsHarness{scripts: scripts}
	h.sessions = stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	seedCtx := types.WithPrincipal(context.Background(), types.Principal{Subject: "u1", Tenant: "t1"})
	if _, err := h.sessions.Append(seedCtx, "t1", 0,
		types.Message{ID: "seed", Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "seed"}}}); err != nil {
		t.Fatalf("seed authorized thread: %v", err)
	}
	h.runs = stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
			p, ok := types.PrincipalFrom(ctx)
			return types.RunInfo{Principal: p}, ok
		}),
	)
	h.events = stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))
	h.cps = stores.NewMemoryCheckpoints()
	srv, err := NewServer(
		h.factory,
		WithEventLog(h.events),
		WithRuns(h.runs),
		WithCheckpoints(h.cps),
		WithSessionLog(h.sessions),
		WithPrincipal(types.Principal{Subject: "u1", Tenant: "t1"}),
	)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	// The wrapper reports the handler's return for teardown assertions.
	// It is installed before NewServer starts serving, so the serving
	// goroutine never races on Config.Handler.
	inner := srv.Handler()
	handlerDone := make(chan struct{})
	h.http = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		defer close(handlerDone)
		inner.ServeHTTP(rw, r)
	}))
	h.handlerDone = handlerDone
	return h
}

// wsFrame decodes the fields the lifecycle assertions read; every wire
// event carries type, errors add code and message.
type wsFrame struct {
	Type    EventType `json:"type"`
	Code    string    `json:"code"`
	Message string    `json:"message"`
}

// wsLive reads one live websocket connection in the background: send
// writes frames while await judges the decoded stream.
type wsLive struct {
	t      *testing.T
	c      *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	frames []wsFrame
	err    error
	every  chan struct{}
	done   chan struct{}
}

func dialWS(t *testing.T, base string) *wsLive {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	c, _, err := websocket.Dial(ctx, strings.Replace(base, "http", "ws", 1)+"/ws?threadId=t1", nil)
	if err != nil {
		cancel()
		t.Fatalf("dial ws: %v", err)
	}
	w := &wsLive{
		t: t, c: c, ctx: ctx, cancel: cancel,
		every: make(chan struct{}, 1),
		done:  make(chan struct{}),
	}
	go w.read()
	return w
}

func (w *wsLive) read() {
	defer w.cancel()
	defer close(w.done)
	for {
		_, data, err := w.c.Read(w.ctx)
		if err != nil {
			return
		}
		var f wsFrame
		if err := json.Unmarshal(data, &f); err != nil {
			w.fail(fmt.Errorf("decode frame: %w", err))
			return
		}
		w.mu.Lock()
		w.frames = append(w.frames, f)
		w.mu.Unlock()
		w.changed()
	}
}

func (w *wsLive) send(in RunAgentInput) {
	w.t.Helper()
	payload, err := json.Marshal(in)
	if err != nil {
		w.t.Fatalf("marshal input: %v", err)
	}
	if err := w.c.Write(w.ctx, websocket.MessageText, payload); err != nil {
		w.t.Fatalf("send frame: %v", err)
	}
}

func (w *wsLive) changed() {
	select {
	case w.every <- struct{}{}:
	default:
	}
}

func (w *wsLive) fail(err error) {
	w.mu.Lock()
	if w.err == nil {
		w.err = err
	}
	w.mu.Unlock()
	w.changed()
}

func (w *wsLive) all() []wsFrame {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]wsFrame(nil), w.frames...)
}

func (w *wsLive) readerErr() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

// await blocks until cond holds over the frames seen so far, the reader
// fails, or five seconds pass.
func (w *wsLive) await(what string, cond func([]wsFrame) bool) {
	w.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		frames := w.all()
		if cond(frames) {
			return
		}
		if err := w.readerErr(); err != nil {
			w.t.Fatalf("%s: reader failed: %v", what, err)
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("%s: timeout; frames: %s", what, dumpFrames(frames))
		}
		select {
		case <-w.every:
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// close closes the client side and waits for the server to tear the
// connection down; the handler's cancel-and-join runs before this returns.
func (w *wsLive) close() {
	_ = w.c.Close(websocket.StatusNormalClosure, "test done")
	select {
	case <-w.done:
	case <-time.After(10 * time.Second):
		w.t.Fatal("connection did not close after client close")
	}
}

func dumpFrames(frames []wsFrame) string {
	var b strings.Builder
	for _, f := range frames {
		fmt.Fprintf(&b, "%s(code=%s) ", f.Type, f.Code)
	}
	return b.String()
}

func countFrames(frames []wsFrame, typ EventType) int {
	n := 0
	for _, f := range frames {
		if f.Type == typ {
			n++
		}
	}
	return n
}

// deadFirstRun scripts conversation one: steering always reports the run
// inactive while its attach stream stays open on the gate, so a steer
// reaches the spawn branch deterministically.
func deadFirstRun(gate chan struct{}) convScript {
	return convScript{
		steerErr: types.ErrRunNotActive,
		attach: func(ctx context.Context, runID string, yield func(stores.Event, error) bool) {
			select {
			case <-gate:
			case <-ctx.Done():
			}
		},
	}
}

// blockedRun scripts a spawned run whose attach stream stays open on the
// gate until released (then it completes with Done) or cancelled.
func blockedRun(gate chan struct{}) convScript {
	return convScript{
		attach: func(ctx context.Context, runID string, yield func(stores.Event, error) bool) {
			select {
			case <-gate:
			case <-ctx.Done():
				return
			}
			yield(stores.Event{Payload: types.Done{}}, nil)
		},
	}
}

// finishedRun scripts a spawned run whose attach stream ends with Done.
func finishedRun() convScript {
	return convScript{
		attach: func(ctx context.Context, runID string, yield func(stores.Event, error) bool) {
			yield(stores.Event{Payload: types.Done{}}, nil)
		},
	}
}

// panickingRun scripts a spawned run whose attach stream panics before
// any event is delivered.
func panickingRun() convScript {
	return convScript{
		attach: func(ctx context.Context, runID string, yield func(stores.Event, error) bool) {
			panic("attach exploded")
		},
	}
}

func runInput(threadID, runID string) RunAgentInput {
	return RunAgentInput{
		ThreadID: threadID,
		RunID:    runID,
		Messages: []Message{{ID: "m-" + runID, Role: RoleUser, Content: "hi"}},
	}
}

// TestWebSocketSteerSpam proves N rapid steers on an inactive run spawn
// exactly one run: the second and later steers get RUN_ERROR events while
// the spawned run is live.
func TestWebSocketSteerSpam(t *testing.T) {
	t.Parallel()
	gate1 := make(chan struct{})
	gate2 := make(chan struct{})
	h := newWSHarness(t, deadFirstRun(gate1), blockedRun(gate2))
	release := sync.OnceFunc(func() { close(gate2) })
	t.Cleanup(func() { close(gate1); release() })

	w := dialWS(t, h.http.URL)
	w.send(runInput("t1", "r1"))
	w.await("begin", func(fs []wsFrame) bool { return countFrames(fs, TypeRunStarted) == 1 })

	const steers = 6
	for i := range steers {
		w.send(runInput("t1", fmt.Sprintf("s%d", i)))
	}
	w.await("second run", func(fs []wsFrame) bool { return countFrames(fs, TypeRunStarted) == 2 })
	w.await("busy errors", func(fs []wsFrame) bool { return countFrames(fs, TypeRunError) == steers-1 })

	if got := h.spawnedConvs(); got != 1 {
		t.Fatalf("spawned conversations = %d, want 1", got)
	}
	if got := h.sendCalls(); got != 2 {
		t.Fatalf("started runs = %d, want 2", got)
	}
	for _, f := range w.all() {
		if f.Type == TypeRunError && f.Code != "gohan.run_active" {
			t.Fatalf("busy error code = %q, want gohan.run_active", f.Code)
		}
	}

	// The spawned run finishes without closing the connection: the first
	// run's attach still holds it open on gate1.
	release()
	w.await("finish", func(fs []wsFrame) bool { return countFrames(fs, TypeRunFinished) == 1 })

	w.close()
}

// TestWebSocketSpawnPanic proves a panic inside a spawned run becomes one
// RUN_ERROR event and the connection stays usable for a further steer.
func TestWebSocketSpawnPanic(t *testing.T) {
	t.Parallel()
	gate1 := make(chan struct{})
	h := newWSHarness(t, deadFirstRun(gate1), panickingRun(), finishedRun())
	t.Cleanup(func() { close(gate1) })

	w := dialWS(t, h.http.URL)
	defer w.close()
	w.send(runInput("t1", "r1"))
	w.await("begin", func(fs []wsFrame) bool { return countFrames(fs, TypeRunStarted) == 1 })

	w.send(runInput("t1", "r2"))
	w.await("panic error", func(fs []wsFrame) bool {
		return countFrames(fs, TypeRunStarted) == 2 && countFrames(fs, TypeRunError) == 1
	})

	// The connection survived: the next steer spawns a fresh run that
	// finishes cleanly.
	w.send(runInput("t1", "r3"))
	w.await("restart", func(fs []wsFrame) bool {
		return countFrames(fs, TypeRunStarted) == 3 && countFrames(fs, TypeRunFinished) == 1
	})
	if got := h.sendCalls(); got != 3 {
		t.Fatalf("started runs = %d, want 3", got)
	}
}

// TestWebSocketCloseJoinsSpawn proves close cancels the spawned run and
// joins both pumps before the connection tears down.
func TestWebSocketCloseJoinsSpawn(t *testing.T) {
	t.Parallel()
	gate1 := make(chan struct{})
	observe := make(chan struct{})
	var once sync.Once
	h := newWSHarness(t,
		deadFirstRun(gate1),
		convScript{
			attach: func(ctx context.Context, runID string, yield func(stores.Event, error) bool) {
				<-ctx.Done()
				once.Do(func() { close(observe) })
			},
		},
	)
	t.Cleanup(func() { close(gate1) })

	w := dialWS(t, h.http.URL)
	w.send(runInput("t1", "r1"))
	w.await("begin", func(fs []wsFrame) bool { return countFrames(fs, TypeRunStarted) == 1 })
	w.send(runInput("t1", "r2"))
	w.await("second run", func(fs []wsFrame) bool { return countFrames(fs, TypeRunStarted) == 2 })

	// close waits for the client reader to observe the teardown; waiting
	// for the handler return covers the tracker cancel-and-join, so the
	// spawned run must have observed cancellation by now.
	w.close()
	select {
	case <-h.handlerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("websocket handler did not return after client close")
	}
	select {
	case <-observe:
	default:
		t.Fatal("spawned run did not observe cancellation before close")
	}
}

// TestWebSocketWriteBounds proves a write against a cancelled connection
// context fails with the context error and closes the connection, so the
// peer's read loop ends instead of waiting on a dead writer.
func TestWebSocketWriteBounds(t *testing.T) {
	t.Parallel()
	h := newWSHarness(t)
	w := dialWS(t, h.http.URL)

	tr := newRunTracker(t.Context())
	tr.cancel()
	err := tr.write(w.c, RunStarted{Type: TypeRunStarted, ThreadID: "t1", RunID: "r1"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("write on a cancelled context: err = %v, want context.Canceled", err)
	}

	// handlerDone reports the peer handler's return; its read loop ends
	// only when the connection the writer closed also kills its Read.
	select {
	case <-h.handlerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("peer read did not fail after the failed write")
	}
}

// pipeListener hands the fixed pipe conn to one accept and refuses the
// rest, so a local http server serves the server end of net.Pipe without
// binding a port.
type pipeListener struct {
	conn net.Conn
	once sync.Once
	done chan struct{}
}

func newPipeListener(c net.Conn) *pipeListener {
	return &pipeListener{conn: c, done: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case <-l.done:
		return nil, net.ErrClosed
	default:
	}
	c := l.conn
	l.conn = nil
	if c == nil {
		<-l.done
		return nil, net.ErrClosed
	}
	return c, nil
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

// TestWebSocketStalledReader proves the delivery budget cuts a connection
// whose client stops reading: the bounded write fails, the server closes
// the pipe, and the client's read returns EOF.
func TestWebSocketStalledReader(t *testing.T) {
	t.Run("agui.websocket-delivery-bounded", func(t *testing.T) {
		client, server := net.Pipe()
		errCh := make(chan error, 1)
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = c.CloseNow() }()
			tr := newRunTracker(r.Context())
			tr.mu.Lock()
			tr.deliveryLeft = 200 * time.Millisecond
			tr.mu.Unlock()
			errCh <- tr.write(c, RunStarted{Type: TypeRunStarted, ThreadID: "t1", RunID: "r1"})
		}))
		srv.Listener = newPipeListener(server)
		srv.Start()
		t.Cleanup(srv.Close)
		t.Cleanup(func() { _ = client.Close() })

		// The client completes the upgrade, reads the response head, and
		// then never reads a frame.
		if _, err := client.Write([]byte("GET /run HTTP/1.1\r\nHost: gohan\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n")); err != nil {
			t.Fatalf("write upgrade request: %v", err)
		}
		head := make([]byte, 0, 256)
		buf := make([]byte, 1)
		for !bytes.HasSuffix(head, []byte("\r\n\r\n")) {
			n, err := client.Read(buf)
			if err != nil {
				t.Fatalf("read upgrade response: %v", err)
			}
			head = append(head, buf[:n]...)
			if len(head) > 4096 {
				t.Fatal("no upgrade response head")
			}
		}

		start := time.Now()
		select {
		case err := <-errCh:
			if elapsed := time.Since(start); elapsed > 2*time.Second {
				t.Fatalf("bounded write returned after %s", elapsed)
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("write against a stalled reader: err = %v, want context.DeadlineExceeded", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("write against a stalled reader did not fail within 2s")
		}
		if _, err := client.Read(make([]byte, 16)); !errors.Is(err, io.EOF) {
			t.Fatalf("client read after close = %v, want io.EOF", err)
		}
	})
}

// TestRunTracker covers the tracker contract directly: one spawned run at
// a time, a panic rendered as one error, close cancelling and joining.
func TestRunTracker(t *testing.T) {
	t.Run("spawns one at a time", func(t *testing.T) {
		tr := newRunTracker(t.Context())
		release := make(chan struct{})
		if !tr.spawn(func(context.Context) { <-release }) {
			t.Fatal("first spawn refused")
		}
		if got := tr.liveSpawned(); got != 1 {
			t.Fatalf("liveSpawned = %d, want 1", got)
		}
		for range 5 {
			if tr.spawn(func(context.Context) {}) {
				t.Fatal("spawn accepted while a spawned run is live")
			}
		}
		close(release)
		tr.close()
		if got := tr.liveSpawned(); got != 0 {
			t.Fatalf("liveSpawned after close = %d, want 0", got)
		}
	})

	t.Run("renders panic once", func(t *testing.T) {
		tr := newRunTracker(t.Context())
		rendered := make(chan error, 4)
		tr.render = func(err error) { rendered <- err }
		if !tr.spawn(func(context.Context) { panic("boom") }) {
			t.Fatal("spawn refused")
		}
		tr.close()
		select {
		case err := <-rendered:
			if !strings.Contains(err.Error(), "boom") {
				t.Fatalf("rendered error %q, want the panic value", err)
			}
		default:
			t.Fatal("no error rendered for the panicking run")
		}
		if got := tr.liveSpawned(); got != 0 {
			t.Fatalf("liveSpawned after panic = %d, want 0", got)
		}
	})

	t.Run("close cancels and joins", func(t *testing.T) {
		tr := newRunTracker(t.Context())
		tr.render = func(error) {}
		cancelled := make(chan struct{})
		var once sync.Once
		tr.spawn(func(ctx context.Context) {
			<-ctx.Done()
			once.Do(func() { close(cancelled) })
		})
		tr.close()
		select {
		case <-cancelled:
		default:
			t.Fatal("close did not cancel the spawned run")
		}
	})
}
