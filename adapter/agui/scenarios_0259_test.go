package agui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"iter"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestScenariosAGUI0259(t *testing.T) {
	t.Run("agui.websocket-target-authorized", func(t *testing.T) {
		t.Parallel()

		gate := make(chan struct{})
		release := sync.OnceFunc(func() { close(gate) })
		h := newWSHarness(t, blockedRun(gate))
		t.Cleanup(func() {
			release()
			h.http.Close()
		})
		w := dialWS(t, h.http.URL)
		defer w.close()

		w.send(runInput("t1", "r1"))
		w.await("first run started", func(fs []wsFrame) bool {
			return countFrames(fs, TypeRunStarted) == 1
		})
		w.send(runInput("t2", "forbidden"))
		w.await("cross-thread refusal", func(fs []wsFrame) bool {
			return countFrames(fs, TypeRunError) == 1
		})
		release()

		ctx := types.WithPrincipal(t.Context(), types.Principal{Subject: "u1", Tenant: "t1"})
		if _, err := h.runs.ByOperation(ctx, "t1", operationKey(runInput("t2", "forbidden"))); !errors.Is(err, stores.ErrRunNotFound) {
			t.Fatalf("cross-thread action recorded a run: %v", err)
		}
	})

	t.Run("agui.sse-mid-event-reconnect", func(t *testing.T) {
		t.Parallel()

		text := types.TextDelta{MessageID: "m1", Delta: "partial"}
		first := convScript{
			attach: func(ctx context.Context, _ string, yield func(stores.Event, error) bool) {
				yield(stores.Event{Payload: text, Meta: types.EventMeta{Seq: 5}}, nil)
				<-ctx.Done()
			},
		}
		reconnect := convScript{
			attach: func(_ context.Context, _ string, yield func(stores.Event, error) bool) {
				yield(stores.Event{Payload: text, Meta: types.EventMeta{Seq: 5}}, nil)
				yield(stores.Event{Payload: types.Done{Reason: types.StopCompleted}, Meta: types.EventMeta{Seq: 6}}, nil)
			},
		}
		h := newWSHarness(t, first, reconnect)
		t.Cleanup(h.http.Close)

		body, err := json.Marshal(runInput("t1", "r1"))
		if err != nil {
			t.Fatalf("marshal input: %v", err)
		}
		req, err := http.NewRequest(http.MethodPost, h.http.URL+"/run", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		initial := readSSEFrames(t, req, 2)
		if initial[0].typ != TypeRunStarted || initial[0].id != "" {
			t.Fatalf("initial frame = %s id %q, want RUN_STARTED without id", initial[0].typ, initial[0].id)
		}
		if initial[1].typ != TypeTextMessageStart || initial[1].id != "5:0" {
			t.Fatalf("mid-event frame = %s id %q, want TEXT_MESSAGE_START id 5:0", initial[1].typ, initial[1].id)
		}

		req, err = http.NewRequest(http.MethodGet, h.http.URL+"/events?threadId=t1&runId=r1", nil)
		if err != nil {
			t.Fatalf("new reconnect request: %v", err)
		}
		req.Header.Set("Last-Event-ID", "5:0")
		st := startStream(t, req)
		st.waitDone()

		frames := st.all()
		if len(frames) < 2 {
			t.Fatalf("reconnect carried %d frames, want content and terminal", len(frames))
		}
		if frames[0].typ != TypeTextMessageContent || frames[0].id != "5:1" {
			t.Fatalf("reconnect first frame = %s id %q, want TEXT_MESSAGE_CONTENT id 5:1", frames[0].typ, frames[0].id)
		}
		var content string
		for _, fr := range frames {
			if fr.typ == TypeTextMessageStart {
				t.Fatalf("reconnect replayed TEXT_MESSAGE_START: %v", frames)
			}
			if fr.typ == TypeTextMessageContent {
				var tc TextMessageContent
				if err := json.Unmarshal(fr.data, &tc); err != nil {
					t.Fatalf("decode content frame: %v", err)
				}
				content += tc.Delta
			}
		}
		if content != "partial" {
			t.Fatalf("reconnect content = %q, want partial", content)
		}
		if last := frames[len(frames)-1]; last.typ != TypeRunFinished {
			t.Fatalf("reconnect last frame = %s, want RUN_FINISHED", last.typ)
		}
	})

	t.Run("agui.edit-args-resume", func(t *testing.T) {
		t.Parallel()

		events := stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))
		runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now))
		cps := stores.NewMemoryCheckpoints()
		principal := types.Principal{Subject: "u1", Tenant: "t1"}
		rec := &recordingResumeConv{}
		resumeConv := func([]types.Tool) (gohan.Conversation, error) {
			return rec, nil
		}
		srv, err := NewServer(resumeConv,
			WithEventLog(events),
			WithRuns(runs),
			WithCheckpoints(cps),
			WithPrincipal(principal),
		)
		if err != nil {
			t.Fatalf("new server: %v", err)
		}
		ts := httptest.NewServer(srv.Handler())
		t.Cleanup(ts.Close)

		token, err := cps.Put(t.Context(), stores.Checkpoint{RunID: "r1", SessionID: "t1"})
		if err != nil {
			t.Fatalf("Put checkpoint: %v", err)
		}
		post := func(action string, payload json.RawMessage) []sseFrame {
			t.Helper()
			return postAt(t, ts.URL, RunAgentInput{
				ThreadID: "t1",
				RunID:    "r2",
				Resume:   &ResumeInput{InterruptID: string(token), Action: action, Payload: payload},
			})
		}

		unknown := post("bogus", nil)
		if len(unknown) != 1 || unknown[0].typ != TypeRunError || rec.callCount() != 0 {
			t.Fatalf("unknown action = %v calls %d, want one RUN_ERROR and no resume", streamDump(unknown), rec.callCount())
		}
		malformed := post("edit", json.RawMessage(`[1]`))
		if len(malformed) != 1 || malformed[0].typ != TypeRunError || rec.callCount() != 0 {
			t.Fatalf("malformed edit = %v calls %d, want one RUN_ERROR and no resume", streamDump(malformed), rec.callCount())
		}
		if _, err := cps.Peek(t.Context(), token); err != nil {
			t.Fatalf("refused action consumed the checkpoint: %v", err)
		}

		edited := json.RawMessage(`{"nights":3}`)
		frames := post("edit", edited)
		requireFinished(t, frames)
		calls, got, who := rec.snapshot()
		if calls != 1 {
			t.Fatalf("resume calls = %d, want 1", calls)
		}
		want := gohan.EditArgs(edited)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("resume input = %+v, want %+v", got, want)
		}
		if !reflect.DeepEqual(who, principal) {
			t.Fatalf("resume principal = %+v, want %+v", who, principal)
		}
	})

	t.Run("guard rewrite validation", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t, types.ModelProfile{Name: "native"},
			modelTurn{
				{Kind: types.DeltaText, Delta: "ok"},
				{Finish: types.FinishStop},
			},
		)
		ctx := types.WithPrincipal(t.Context(), f.principal)
		for _, id := range []string{"s1", "s2"} {
			if _, err := f.sessions.Append(ctx, id, 0,
				types.Message{ID: "seed-" + id, Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "seed"}}}); err != nil {
				t.Fatalf("seed %s: %v", id, err)
			}
		}
		build := func(guard rewriteGuard) *httptest.Server {
			t.Helper()
			srv, err := NewServer(f.factory,
				WithEventLog(f.events),
				WithRuns(f.runs),
				WithCheckpoints(f.cps),
				WithSessionLog(f.sessions),
				WithPrincipal(f.principal),
				WithGuard(guard),
			)
			if err != nil {
				t.Fatalf("new guarded server: %v", err)
			}
			ts := httptest.NewServer(srv.Handler())
			t.Cleanup(ts.Close)
			return ts
		}

		rewritten := `{"A":"rewritten"}`
		okTS := build(rewriteGuard{blocks: []types.Block{types.Text{Text: rewritten}}})
		requireFinished(t, postAt(t, okTS.URL, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r1",
			Messages: []Message{{ID: "u1", Role: RoleUser, Content: "hi"}},
			State:    json.RawMessage(`{"A":1}`),
		}))
		value, _, err := f.sessions.SharedStateMeta(ctx, "s1")
		if err != nil {
			t.Fatalf("SharedStateMeta s1: %v", err)
		}
		if string(value) != rewritten {
			t.Fatalf("persisted state = %s, want rewritten %s", value, rewritten)
		}

		badTS := build(rewriteGuard{blocks: []types.Block{types.Text{Text: "{bad"}}})
		bad := postAt(t, badTS.URL, RunAgentInput{
			ThreadID: "s2",
			RunID:    "r2",
			Messages: []Message{{ID: "u2", Role: RoleUser, Content: "hi"}},
			State:    json.RawMessage(`{"A":1}`),
		})
		if len(bad) != 1 || bad[0].typ != TypeRunError {
			t.Fatalf("invalid rewrite frames = %v, want one RUN_ERROR", streamDump(bad))
		}
		empty, _, err := f.sessions.SharedStateMeta(ctx, "s2")
		if err != nil {
			t.Fatalf("SharedStateMeta s2: %v", err)
		}
		if len(empty) != 0 {
			t.Fatalf("invalid rewrite mutated state to %s", empty)
		}
		if calls := f.model.(*modelFunc).calls; calls != 1 {
			t.Fatalf("model calls = %d, want only the valid run's 1", calls)
		}
	})
}

// recordingResumeConv captures the dispatch Resume receives.
type recordingResumeConv struct {
	gohan.Conversation
	mu        sync.Mutex
	calls     int
	input     stores.ResumeInput
	principal types.Principal
}

func (c *recordingResumeConv) Resume(ctx context.Context, _ types.ResumeToken, in stores.ResumeInput) iter.Seq2[types.Event, error] {
	c.mu.Lock()
	c.calls++
	c.input = in
	c.principal, _ = types.PrincipalFrom(ctx)
	c.mu.Unlock()
	return func(yield func(types.Event, error) bool) {
		yield(types.Done{Reason: types.StopCompleted}, nil)
	}
}

func (c *recordingResumeConv) AttachStream(_ context.Context, _ string, afterSeq int64) iter.Seq2[stores.Event, error] {
	return func(yield func(stores.Event, error) bool) {
		yield(stores.Event{Payload: types.Done{Reason: types.StopCompleted}, Meta: types.EventMeta{Seq: afterSeq + 1}}, nil)
	}
}

func (c *recordingResumeConv) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func (c *recordingResumeConv) snapshot() (int, stores.ResumeInput, types.Principal) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls, c.input, c.principal
}

// readSSEFrames reads want frames from one SSE response and closes the body
// so the server observes a mid-stream disconnect.
func readSSEFrames(t *testing.T, req *http.Request, want int) []sseFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	res, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatalf("SSE request: %v", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", res.StatusCode)
	}
	var frames []sseFrame
	var cur sseFrame
	open := false
	flush := func() {
		if open {
			frames = append(frames, cur)
			cur, open = sseFrame{}, false
		}
	}
	sc := bufio.NewScanner(res.Body)
	for len(frames) < want && sc.Scan() {
		line := sc.Text()
		switch {
		case strings.TrimSpace(line) == "":
			flush()
		case strings.HasPrefix(line, "id:"):
			cur, open = sseFrame{}, true
			cur.id = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		case strings.HasPrefix(line, "data:"):
			if !open {
				cur, open = sseFrame{}, true
			}
			cur.data = json.RawMessage(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			var probe struct {
				Type EventType `json:"type"`
			}
			if err := json.Unmarshal(cur.data, &probe); err != nil {
				t.Fatalf("decode SSE data: %v", err)
			}
			cur.typ = probe.Type
		}
	}
	flush()
	if len(frames) < want {
		t.Fatalf("SSE stream produced %d frames before closing, want %d", len(frames), want)
	}
	return frames
}
