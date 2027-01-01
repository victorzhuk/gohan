package agui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// TestSSESequenceIDs proves the SSE writer sequences live frames by their
// source record: every frame of one record repeats that record's Meta.Seq
// as the SSE id, distinct records get strictly increasing ids, and the
// synthesized Begin and Close frames carry no id at all.
func TestSSESequenceIDs(t *testing.T) {
	t.Parallel()

	t.Run("live frames carry their record sequence", func(t *testing.T) {
		t.Parallel()
		turn := modelTurn{
			{Kind: types.DeltaText, Delta: "he"},
			{Kind: types.DeltaText, Delta: "llo"},
			{Finish: types.FinishStop},
		}
		f := newFixture(t, types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}}, turn)
		in := runInput("s1", "r1")
		frames := f.post(t, in)
		requireFinished(t, frames)
		if frames[0].typ != TypeRunStarted {
			t.Fatalf("first frame type = %s, want RUN_STARTED", frames[0].typ)
		}
		if frames[0].id != "" {
			t.Fatalf("synthesized RUN_STARTED carried id %q, want none", frames[0].id)
		}

		ctx := types.WithPrincipal(t.Context(), f.principal)
		run, err := f.runs.ByOperation(ctx, f.principal.Tenant, operationKey(in))
		if err != nil {
			t.Fatalf("find recorded run: %v", err)
		}
		records := readEvents(t, ctx, f.events, run.RunID)
		if len(records) == 0 {
			t.Fatal("run recorded no events")
		}

		// The writer emits one frame per mapped wire event under the
		// record's id; an identical fresh mapper replays the same records
		// to pin the frame count and order each record owes the stream.
		replay := NewStreamMapper(run.SessionID, run.RunID, run.ParentRunID)
		live := frames[1:]
		pos := 0
		prev := int64(0)
		for _, rec := range records {
			mapped := replay.Map(rec.Payload, rec.Meta)
			if len(mapped) == 0 {
				continue
			}
			terminal := false
			for _, ev := range mapped {
				switch ev.(type) {
				case RunFinished, RunError:
					terminal = true
				}
			}
			if pos+len(mapped) > len(live) {
				t.Fatalf("stream ended after %d live frames; record seq %d still owes %d more",
					len(live), rec.Meta.Seq, len(mapped))
			}
			for _, fr := range live[pos : pos+len(mapped)] {
				if fr.id == "" {
					t.Fatalf("live frame %s carries no id; it belongs to record seq %d", fr.typ, rec.Meta.Seq)
				}
				seqPart, _, _ := strings.Cut(fr.id, ":")
				v, err := strconv.ParseInt(seqPart, 10, 64)
				if err != nil {
					t.Fatalf("live frame id %q: %v", fr.id, err)
				}
				if v != rec.Meta.Seq {
					t.Fatalf("live frame id %d does not match its record seq %d", v, rec.Meta.Seq)
				}
				if v <= prev {
					t.Fatalf("record seq %d follows seq %d: ids are not strictly increasing", v, prev)
				}
			}
			prev = rec.Meta.Seq
			pos += len(mapped)
			if terminal {
				break
			}
		}
		if pos != len(live) {
			t.Fatalf("stream carried %d live frames, the records account for %d", len(live), pos)
		}
		if last := frames[len(frames)-1]; last.typ != TypeRunFinished || last.id == "" {
			t.Fatalf("terminal frame = %s id %q, want RUN_FINISHED under the Done record's id", last.typ, last.id)
		}
	})

	t.Run("close frames carry no id", func(t *testing.T) {
		t.Parallel()
		script := convScript{
			attach: func(ctx context.Context, runID string, yield func(stores.Event, error) bool) {
				// One recorded event opens a text bracket, then the attach
				// stream exhausts without a terminal record, so the writer
				// synthesizes the closing bracket itself.
				yield(stores.Event{
					Payload: types.TextDelta{MessageID: "m1", Delta: "partial"},
					Meta:    types.EventMeta{Seq: 1},
				}, nil)
			},
		}
		h := newWSHarness(t, script)
		t.Cleanup(h.http.Close)
		frames := postAt(t, h.http.URL, runInput("t1", "r1"))
		if frames[0].typ != TypeRunStarted || frames[0].id != "" {
			t.Fatalf("first frame = %s id %q, want RUN_STARTED without id", frames[0].typ, frames[0].id)
		}
		if len(frames) != 4 {
			t.Fatalf("stream carried %d frames, want RUN_STARTED, one record's two frames and the synthesized close", len(frames))
		}
		if frames[1].typ != TypeTextMessageStart || frames[2].typ != TypeTextMessageContent {
			t.Fatalf("record seq 1 mapped to %s then %s, want TEXT_MESSAGE_START then TEXT_MESSAGE_CONTENT",
				frames[1].typ, frames[2].typ)
		}
		if frames[1].id != "1:0" || frames[2].id != "1:1" {
			t.Fatalf("one record produced ids %q and %q, want 1:0 then 1:1", frames[1].id, frames[2].id)
		}
		last := frames[3]
		if last.typ != TypeTextMessageEnd {
			t.Fatalf("synthesized close frame type = %s, want TEXT_MESSAGE_END", last.typ)
		}
		if last.id != "" {
			t.Fatalf("synthesized close frame carried id %q, want none", last.id)
		}
	})
}

// rawFrame keeps one websocket frame's decoded discriminator and its
// untouched payload so assertions can read wire fields the lifecycle
// helper does not decode.
type rawFrame struct {
	typ EventType
	raw json.RawMessage
}

func decodeRaw[T any](t *testing.T, f rawFrame) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(f.raw, &v); err != nil {
		t.Fatalf("decode %s frame: %v", f.typ, err)
	}
	return v
}

// rawWS reads one live websocket connection in the background while the
// test goroutine sends through the same connection, the
// TestWebSocketSteerSpam shape.
type rawWS struct {
	t      *testing.T
	c      *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu     sync.Mutex
	frames []rawFrame
	err    error
}

func dialRawWS(t *testing.T, base string) *rawWS {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	c, _, err := websocket.Dial(ctx, strings.Replace(base, "http", "ws", 1)+"/ws?threadId=t1", nil)
	if err != nil {
		cancel()
		t.Fatalf("dial ws: %v", err)
	}
	r := &rawWS{t: t, c: c, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	go r.read()
	return r
}

func (r *rawWS) read() {
	defer r.cancel()
	defer close(r.done)
	for {
		_, data, err := r.c.Read(r.ctx)
		if err != nil {
			return
		}
		var probe struct {
			Type EventType `json:"type"`
		}
		if err := json.Unmarshal(data, &probe); err != nil {
			r.fail(fmt.Errorf("decode frame: %w", err))
			return
		}
		r.mu.Lock()
		r.frames = append(r.frames, rawFrame{typ: probe.Type, raw: append(json.RawMessage(nil), data...)})
		r.mu.Unlock()
	}
}

func (r *rawWS) fail(err error) {
	r.mu.Lock()
	if r.err == nil {
		r.err = err
	}
	r.mu.Unlock()
}

func (r *rawWS) all() []rawFrame {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]rawFrame(nil), r.frames...)
}

func (r *rawWS) readErr() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

// await blocks until cond holds over the frames seen so far, the reader
// fails, or five seconds pass.
func (r *rawWS) await(what string, cond func([]rawFrame) bool) {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		frames := r.all()
		if cond(frames) {
			return
		}
		if err := r.readErr(); err != nil {
			r.t.Fatalf("%s: reader failed: %v", what, err)
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("%s: timeout after %d frames: %s", what, len(frames), rawSequence(frames))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (r *rawWS) send(in RunAgentInput) {
	r.t.Helper()
	payload, err := json.Marshal(in)
	if err != nil {
		r.t.Fatalf("marshal input: %v", err)
	}
	if err := r.c.Write(r.ctx, websocket.MessageText, payload); err != nil {
		r.t.Fatalf("send frame: %v", err)
	}
}

func (r *rawWS) close() {
	_ = r.c.Close(websocket.StatusNormalClosure, "test done")
	select {
	case <-r.done:
	case <-time.After(10 * time.Second):
		r.t.Fatal("connection did not close after client close")
	}
}

func countRaw(frames []rawFrame, typ EventType) int {
	n := 0
	for _, f := range frames {
		if f.typ == typ {
			n++
		}
	}
	return n
}

func rawIndexOf(frames []rawFrame, typ EventType) int {
	for i, f := range frames {
		if f.typ == typ {
			return i
		}
	}
	return -1
}

// rawSequence renders the wire's frame types in order for failure output.
func rawSequence(frames []rawFrame) string {
	names := make([]string, len(frames))
	for i, f := range frames {
		names[i] = string(f.typ)
	}
	return strings.Join(names, " ")
}

// gatedValue holds json.Marshal of the STATE_DELTA frame until the test
// closes its gate, freezing the websocket pump inside one mapped batch
// while another sender contends for the connection.
type gatedValue struct{ gate chan struct{} }

func (g gatedValue) MarshalJSON() ([]byte, error) {
	<-g.gate
	return []byte(`{"unlocked":true}`), nil
}

// TestWebSocketBatchOrderAndFork proves the websocket pump keeps one
// mapped event batch contiguous under a genuine mid-batch contention
// window: a steer is processed and its run row recorded while the
// batch's STATE_DELTA frame is still stuck inside json.Marshal, and the
// steer's frames can only reach the wire after that batch completes and
// while the first run is still live. Removing the pump's batch lock
// splits the batch at exactly this point. The test also pins the
// streamed text order (a then b across the state batch, the initial
// finish trailing b) and the fork metadata (forked thread from the
// recorded row, stop reason) on the finished event.
func TestWebSocketBatchOrderAndFork(t *testing.T) {
	t.Parallel()
	marshalGate := make(chan struct{})
	attachGate := make(chan struct{})
	first := convScript{
		steerErr: types.ErrRunNotActive,
		attach: func(ctx context.Context, runID string, yield func(stores.Event, error) bool) {
			yield(stores.Event{
				Payload: types.TextDelta{MessageID: "m1", Delta: "a"},
				Meta:    types.EventMeta{Seq: 1},
			}, nil)
			yield(stores.Event{
				Payload: types.StateChanged{Version: 2, Patch: []types.PatchOp{{
					Op:    "replace",
					Path:  "/plan",
					Value: gatedValue{gate: marshalGate},
				}}},
				Meta: types.EventMeta{Seq: 2, ChildRunID: "child-1"},
			}, nil)
			yield(stores.Event{
				Payload: types.TextDelta{MessageID: "m1", Delta: "b"},
				Meta:    types.EventMeta{Seq: 3},
			}, nil)
			// Hold the primary run open: its Done closes the connection,
			// so delivery must not reach it until the steer fully
			// contended and landed.
			select {
			case <-attachGate:
			case <-ctx.Done():
				return
			}
			yield(stores.Event{
				Payload: types.Done{Reason: types.StopCompleted},
				Meta:    types.EventMeta{Seq: 4},
			}, nil)
		},
	}
	h := newWSHarness(t, first, finishedRun())
	t.Cleanup(h.http.Close)

	in := runInput("t1", "r1")
	w := dialRawWS(t, h.http.URL)
	releaseMarshal := sync.OnceFunc(func() { close(marshalGate) })
	releaseAttach := sync.OnceFunc(func() { close(attachGate) })
	defer w.close()
	defer releaseAttach()
	defer releaseMarshal()

	w.send(in)
	w.await("first text batch", func(fs []rawFrame) bool {
		return countRaw(fs, TypeTextMessageContent) == 1
	})

	ctx := types.WithPrincipal(t.Context(), types.Principal{Subject: "u1", Tenant: "t1"})
	firstRow, err := h.runs.ByOperation(ctx, "t1", operationKey(in))
	if err != nil {
		t.Fatalf("find first run row: %v", err)
	}

	// The child-marked state change maps to SUBAGENT_STARTED followed by
	// STATE_DELTA in one mapped batch; the delta's value blocks inside
	// json.Marshal while the pump holds the write lock for the batch.
	w.await("child bracket opened", func(fs []rawFrame) bool {
		return countRaw(fs, TypeSubagentStarted) == 1
	})

	// Steer while the second frame is stuck in its marshal. The transport
	// reports the run inactive, so the steer spawns a fresh run whose row
	// is recorded before any of its frames can contend for the wire.
	steer := runInput("t1", "steer-0")
	w.send(steer)
	rowDeadline := time.Now().Add(5 * time.Second)
	var steerRow stores.Run
	for {
		row, err := h.runs.ByOperation(ctx, "t1", operationKey(steer))
		if err == nil {
			steerRow = row
			break
		}
		if !errors.Is(err, stores.ErrRunNotFound) {
			t.Fatalf("find steer run row: %v", err)
		}
		if time.Now().After(rowDeadline) {
			t.Fatal("steer run row was not recorded while the batch marshal held the wire")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if steerRow.SessionID == firstRow.SessionID || steerRow.RunID != "wsr-1" {
		t.Fatalf("steer row = session %q run %q, want a distinct forked session and wsr-1 (first %q)",
			steerRow.SessionID, steerRow.RunID, firstRow.SessionID)
	}

	// Contention window: the steer row exists, so the spawned run is
	// already contending while the delta marshal is still gated. With the
	// batch lock intact no other frame can be written here; give a broken
	// ordering a bounded window to show itself.
	splitDeadline := time.Now().Add(250 * time.Millisecond)
	for {
		frames := w.all()
		if idx := rawIndexOf(frames, TypeSubagentStarted); idx >= 0 && idx+1 < len(frames) && frames[idx+1].typ != TypeStateDelta {
			t.Fatalf("batch split while STATE_DELTA was stuck in marshal: %s", rawSequence(frames))
		}
		if time.Now().After(splitDeadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Open the marshal gate: STATE_DELTA completes the batch and the
	// contending steer's frames follow it while the first run's attach
	// stream stays parked, so the primary run is still live.
	releaseMarshal()
	w.await("steer frames after the batch", func(fs []rawFrame) bool {
		return countRaw(fs, TypeRunStarted) == 2 && countRaw(fs, TypeRunFinished) == 1
	})

	// Only then let the first run finish: its Done closes the connection,
	// so the steer must have fully contended before this point.
	releaseAttach()
	w.await("both runs finished", func(fs []rawFrame) bool {
		return countRaw(fs, TypeRunFinished) == 2
	})

	frames := w.all()
	if err := w.readErr(); err != nil {
		t.Fatalf("reader failed: %v", err)
	}
	if frames[0].typ != TypeRunStarted {
		t.Fatalf("first frame type = %s, want RUN_STARTED", frames[0].typ)
	}
	started := decodeRaw[RunStarted](t, frames[0])
	if started.ThreadID != firstRow.SessionID {
		t.Fatalf("first RUN_STARTED threadId %q, want the recorded row session %q",
			started.ThreadID, firstRow.SessionID)
	}

	startIdx := rawIndexOf(frames, TypeTextMessageStart)
	if startIdx < 0 {
		t.Fatalf("no TEXT_MESSAGE_START frame for the streamed text; wire: %s", rawSequence(frames))
	}
	if frames[startIdx+1].typ != TypeTextMessageContent {
		t.Fatalf("frame after TEXT_MESSAGE_START = %s, want the same batch's TEXT_MESSAGE_CONTENT", frames[startIdx+1].typ)
	}
	contents := decodeRaw[TextMessageContent](t, frames[startIdx+1])
	if contents.MessageID != "m1" || contents.Delta != "a" {
		t.Fatalf("first text batch = %s %q, want m1 delta a", contents.MessageID, contents.Delta)
	}
	var deltas []string
	secondContentIdx := -1
	for i, f := range frames {
		if f.typ != TypeTextMessageContent {
			continue
		}
		deltas = append(deltas, decodeRaw[TextMessageContent](t, f).Delta)
		if len(deltas) == 2 {
			secondContentIdx = i
		}
	}
	if len(deltas) != 2 || deltas[0] != "a" || deltas[1] != "b" {
		t.Fatalf("text contents in wire order %v, want a then b", deltas)
	}

	childIdx := rawIndexOf(frames, TypeSubagentStarted)
	if childIdx < 0 {
		t.Fatalf("no SUBAGENT_STARTED frame for the child-marked state change; wire: %s", rawSequence(frames))
	}
	if frames[childIdx+1].typ != TypeStateDelta {
		t.Fatalf("frame after SUBAGENT_STARTED = %s, want the same batch's STATE_DELTA; wire: %s",
			frames[childIdx+1].typ, rawSequence(frames))
	}
	delta := decodeRaw[StateDelta](t, frames[childIdx+1])
	if len(delta.Delta) != 1 || delta.Delta[0].Path != "/plan" {
		t.Fatalf("STATE_DELTA patch = %+v, want one replace on /plan", delta.Delta)
	}
	if got, marshalErr := json.Marshal(delta.Delta[0].Value); marshalErr != nil || string(got) != `{"unlocked":true}` {
		t.Fatalf("STATE_DELTA value = %s (%v), want the gated payload", got, marshalErr)
	}

	// The contending steer reached the wire, and only after the batch it
	// contended with.
	steerIdx := -1
	for i, f := range frames {
		if f.typ == TypeRunStarted && i != 0 {
			steerIdx = i
			break
		}
	}
	if steerIdx < 0 {
		t.Fatalf("no RUN_STARTED for the steered run; wire: %s", rawSequence(frames))
	}
	if steerIdx <= childIdx+1 {
		t.Fatalf("steer RUN_STARTED at frame %d did not trail the batch ending at frame %d; wire: %s",
			steerIdx, childIdx+1, rawSequence(frames))
	}

	var finished RunFinished
	finishedIdx := -1
	for i, f := range frames {
		if f.typ != TypeRunFinished {
			continue
		}
		rf := decodeRaw[RunFinished](t, f)
		if rf.ThreadID == started.ThreadID {
			finished, finishedIdx = rf, i
		}
	}
	if finishedIdx < 0 {
		t.Fatalf("no RUN_FINISHED for the forked first run; wire: %s", rawSequence(frames))
	}
	if finishedIdx < secondContentIdx {
		t.Fatalf("initial RUN_FINISHED at frame %d did not follow the second content at frame %d; wire: %s",
			finishedIdx, secondContentIdx, rawSequence(frames))
	}
	if got := finished.Metadata["threadId"]; got != firstRow.SessionID {
		t.Fatalf("RUN_FINISHED metadata.threadId = %v, want the recorded row session %q",
			got, firstRow.SessionID)
	}
	if got := finished.Metadata["stop_reason"]; got != "completed" {
		t.Fatalf("RUN_FINISHED metadata.stop_reason = %v, want completed", got)
	}
	if n := countRaw(frames, TypeRunError); n != 0 {
		t.Fatalf("saw %d RUN_ERROR frames, want none", n)
	}
}
