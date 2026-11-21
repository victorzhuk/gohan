package agui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// gatedModel replays scripted turns like modelFunc, but the first call
// pauses after pause chunks until the gate is released or the run context
// ends, so a test can act on the run while it is live.
type gatedModel struct {
	mu      sync.Mutex
	profile types.ModelProfile
	turns   []modelTurn
	calls   int
	pause   int
	gate    chan struct{}
}

func (m *gatedModel) Profile() types.ModelProfile { return m.profile }

func (m *gatedModel) Generate(ctx context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.mu.Lock()
		i := m.calls
		m.calls++
		m.mu.Unlock()
		if i >= len(m.turns) {
			yield(types.ModelChunk{}, errors.New("live fixture: no scripted turns left"))
			return
		}
		for j, chunk := range m.turns[i] {
			if ctx.Err() != nil {
				return
			}
			if i == 0 && j == m.pause {
				select {
				case <-m.gate:
				case <-ctx.Done():
					return
				}
			}
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

// newLiveFixture mirrors newFixtureWithTools but takes the model, so the
// subtests can gate it mid-run. The wiring is a verbatim copy.
func newLiveFixture(t *testing.T, model types.Model) *fixture {
	t.Helper()
	f := &fixture{
		sessions: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
		runs: stores.NewMemoryRuns(
			stores.WithMemoryRunClock(time.Now),
			stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
				p, ok := types.PrincipalFrom(ctx)
				return types.RunInfo{Principal: p}, ok
			}),
		),
		events:    stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now)),
		cps:       stores.NewMemoryCheckpoints(),
		principal: types.Principal{Subject: "u1", Tenant: "t1"},
	}
	f.model = model
	stack, err := gohan.Build(
		gohan.WithStores(stores.Stores{SessionLog: f.sessions, Checkpoints: f.cps}),
		gohan.WithModels(f.model),
		gohan.WithLimitBaseline(testRunLimits),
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
	f.stack = stack
	srv, err := NewServer(
		f.factory,
		WithEventLog(f.events),
		WithCheckpoints(f.cps),
		WithRuns(f.runs),
		WithSessionLog(f.sessions),
		WithPrincipal(f.principal),
	)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	f.server = srv
	f.http = httptest.NewServer(srv.Handler())
	t.Cleanup(f.http.Close)
	return f
}

// liveStream reads one open SSE stream in the background: waitFrames,
// waitHeaders and waitID observe partial progress while the body stays
// open, waitDone joins the reader after the terminal frame.
type liveStream struct {
	t      *testing.T
	mu     sync.Mutex
	frames []sseFrame
	err    error
	every  chan struct{}
	heads  chan struct{}
	done   chan struct{}
}

func (s *liveStream) changed() {
	select {
	case s.every <- struct{}{}:
	default:
	}
}

func (s *liveStream) fail(err error) {
	s.mu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.mu.Unlock()
	s.changed()
}

func (s *liveStream) pump(req *http.Request) {
	defer close(s.done)
	client := &http.Client{Timeout: 5 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		s.fail(fmt.Errorf("do %s %s: %w", req.Method, req.URL, err))
		return
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		s.fail(fmt.Errorf("%s %s status = %d, want 200", req.Method, req.URL, res.StatusCode))
		return
	}
	close(s.heads)
	s.changed()
	sc := bufio.NewScanner(res.Body)
	var cur sseFrame
	open := false
	flush := func() bool {
		if !open {
			return false
		}
		open = false
		s.mu.Lock()
		s.frames = append(s.frames, cur)
		s.mu.Unlock()
		s.changed()
		return cur.typ == TypeRunFinished || cur.typ == TypeRunError
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.TrimSpace(line) == "":
			if flush() {
				return
			}
		case strings.HasPrefix(line, "id:"):
			cur, open = sseFrame{}, true
			cur.id = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		case strings.HasPrefix(line, "data:"):
			if !open {
				cur, open = sseFrame{}, true
			}
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			cur.data = json.RawMessage(payload)
			var probe struct {
				Type EventType `json:"type"`
			}
			if err := json.Unmarshal(cur.data, &probe); err != nil {
				s.fail(fmt.Errorf("decode sse data %s: %w", payload, err))
				return
			}
			cur.typ = probe.Type
		}
	}
	flush()
	if err := sc.Err(); err != nil {
		s.fail(fmt.Errorf("scan sse: %w", err))
	}
}

func (s *liveStream) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.frames)
}

func (s *liveStream) all() []sseFrame {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]sseFrame, len(s.frames))
	copy(out, s.frames)
	return out
}

// await blocks until cond holds over the frames seen so far, the stream
// fails, or five seconds pass.
func (s *liveStream) await(what string, cond func([]sseFrame) bool) {
	s.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		frames := append([]sseFrame(nil), s.frames...)
		gerr := s.err
		s.mu.Unlock()
		if gerr != nil {
			s.t.Fatalf("stream failed before %s: %v", what, gerr)
		}
		if cond(frames) {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("stream reached %d frames without %s", len(frames), what)
		}
		select {
		case <-s.every:
		case <-s.done:
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (s *liveStream) waitFrames(n int) {
	s.t.Helper()
	s.await(fmt.Sprintf("%d frames", n), func(frames []sseFrame) bool { return len(frames) >= n })
}

func (s *liveStream) waitID(id string) {
	s.t.Helper()
	s.await("frame id "+id, func(frames []sseFrame) bool {
		for _, fr := range frames {
			if fr.id == id {
				return true
			}
		}
		return false
	})
}

func (s *liveStream) waitHeaders() {
	s.t.Helper()
	select {
	case <-s.heads:
	case <-s.done:
	case <-time.After(5 * time.Second):
		s.t.Fatalf("stream headers did not arrive in time")
	}
	s.mu.Lock()
	gerr := s.err
	s.mu.Unlock()
	if gerr != nil {
		s.t.Fatalf("stream failed: %v", gerr)
	}
}

func (s *liveStream) waitDone() {
	s.t.Helper()
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		s.t.Fatalf("stream still open after 5s with %d frames", s.count())
	}
	s.mu.Lock()
	gerr := s.err
	s.mu.Unlock()
	if gerr != nil {
		s.t.Fatalf("stream failed: %v", gerr)
	}
}

// postLive starts one run input without waiting for the stream to end.
func (f *fixture) postLive(t *testing.T, in RunAgentInput) *liveStream {
	t.Helper()
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal run input: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, f.http.URL+"/run", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	return startStream(t, req)
}

// getLive opens the reconnect stream without waiting for it to end.
func (f *fixture) getLive(t *testing.T, path string, header http.Header) *liveStream {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, f.http.URL+path, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	return startStream(t, req)
}

func startStream(t *testing.T, req *http.Request) *liveStream {
	t.Helper()
	s := &liveStream{
		t:     t,
		every: make(chan struct{}, 1),
		heads: make(chan struct{}),
		done:  make(chan struct{}),
	}
	go s.pump(req)
	return s
}

func TestScenariosLive(t *testing.T) {
	t.Run("agui.input-on-live-run-steers", func(t *testing.T) {
		t.Parallel()

		model := &gatedModel{
			profile: types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
			turns: []modelTurn{
				{
					{Kind: types.DeltaText, Delta: "a"},
					{Kind: types.DeltaText, Delta: "b"},
					{Kind: types.DeltaText, Delta: "c"},
					{Finish: types.FinishStop},
				},
				{
					{Kind: types.DeltaText, Delta: "steered answer"},
					{Finish: types.FinishStop},
				},
				{
					{Kind: types.DeltaText, Delta: "fresh run"},
					{Finish: types.FinishStop},
				},
			},
			pause: 3,
			gate:  make(chan struct{}),
		}
		f := newLiveFixture(t, model)
		release := sync.OnceFunc(func() { close(model.gate) })
		t.Cleanup(release)

		first := f.postLive(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r1",
			Messages: []Message{{ID: "u1", Role: RoleUser, Content: "hello"}},
		})
		first.waitFrames(3)

		second := f.postLive(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r2",
			Messages: []Message{{ID: "u2", Role: RoleUser, Content: "steer: focus"}},
		})
		second.waitFrames(1)
		if got := second.all()[0].typ; got != TypeRunStarted {
			t.Fatalf("second stream first frame = %s, want RUN_STARTED; the run was not live to steer", got)
		}
		release()

		first.waitDone()
		second.waitDone()
		requireFinished(t, first.all())
		requireFinished(t, second.all())

		steered := false
		for _, c := range decodeFrames[Custom](t, second.all(), TypeCustom) {
			if c.Name == "gohan.steer_applied" {
				steered = true
			}
		}
		if !steered {
			t.Fatal("second stream carries no CUSTOM gohan.steer_applied frame")
		}

		snaps := decodeFrames[MessagesSnapshot](t, second.all(), TypeMessagesSnapshot)
		if len(snaps) == 0 {
			t.Fatal("second stream carries no MESSAGES_SNAPSHOT frame")
		}
		aligned := false
		for _, m := range snaps[0].Messages {
			if m.Role == RoleUser && m.Content == "steer: focus" {
				aligned = true
			}
		}
		if !aligned {
			t.Fatalf("MESSAGES_SNAPSHOT = %+v, want a user message with the steered content", snaps[0].Messages)
		}

		ctx := types.WithPrincipal(t.Context(), f.principal)
		hist, err := f.sessions.Load(ctx, "s1")
		if err != nil {
			t.Fatalf("load session: %v", err)
		}
		found := false
		for _, m := range hist.Messages {
			if m.Role == types.RoleUser && concatText(m.Blocks) == "steer: focus" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("session history misses the steered user message: %+v", hist.Messages)
		}

		third := f.postLive(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r3",
			Messages: []Message{{ID: "u3", Role: RoleUser, Content: "again"}},
		})
		third.waitDone()
		frames := third.all()
		if len(frames) == 0 || frames[0].typ != TypeRunStarted {
			t.Fatalf("third stream first frame = %+v, want a fresh RUN_STARTED from a new run", frames)
		}
		requireFinished(t, frames)
	})

	t.Run("agui.reconnect-last-event-id", func(t *testing.T) {
		t.Parallel()

		turn := make(modelTurn, 0, 26)
		for i := range 25 {
			turn = append(turn, types.ModelChunk{Kind: types.DeltaText, Delta: fmt.Sprintf("c%02d", i)})
		}
		turn = append(turn, types.ModelChunk{Finish: types.FinishStop})
		model := &gatedModel{
			profile: types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
			turns:   []modelTurn{turn},
			pause:   17,
			gate:    make(chan struct{}),
		}
		f := newLiveFixture(t, model)
		release := sync.OnceFunc(func() { close(model.gate) })
		t.Cleanup(release)

		first := f.postLive(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r1",
			Messages: []Message{{ID: "u1", Role: RoleUser, Content: "long answer"}},
		})
		first.waitID("17")

		reconn := f.getLive(t, "/events?threadId=s1", http.Header{"Last-Event-ID": []string{"17"}})
		reconn.waitHeaders()
		release()

		reconn.waitDone()
		first.waitDone()
		requireFinished(t, first.all())

		frames := reconn.all()
		if last := frames[len(frames)-1]; last.typ != TypeRunFinished {
			t.Fatalf("reconnect last frame = %s, want RUN_FINISHED", last.typ)
		}
		// One recorded event maps onto several SSE frames; continuation
		// frames repeat the event id, so compare one id per event.
		var prev int64
		events := 0
		for _, fr := range frames {
			if fr.id == "" {
				continue
			}
			v, err := strconv.ParseInt(fr.id, 10, 64)
			if err != nil {
				t.Fatalf("reconnect frame id %q: %v", fr.id, err)
			}
			if v <= 17 {
				t.Fatalf("reconnect id %d is not above the Last-Event-ID cursor 17", v)
			}
			if events > 0 {
				if v == prev {
					continue
				}
				if v != prev+1 {
					t.Fatalf("reconnect ids not contiguous: %d follows %d", v, prev)
				}
			}
			prev = v
			events++
		}
		if events == 0 {
			t.Fatal("reconnect stream carried no live events")
		}
	})
}
