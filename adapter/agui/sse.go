package agui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
)

// sseWriteTimeout bounds one SSE frame write so a stalled client cannot pin
// the handler; every frame rolls the deadline forward.
const sseWriteTimeout = 30 * time.Second

// sseCursor is one parsed Last-Event-ID: after the named frame of event seq
// was delivered. hasFrame false means the whole event was delivered.
type sseCursor struct {
	seq      int64
	frame    int
	hasFrame bool
}

func parseSSECursor(v string) (sseCursor, error) {
	seqPart, framePart, hasFrame := strings.Cut(v, ":")
	seq, err := strconv.ParseInt(seqPart, 10, 64)
	if err != nil || seq < 0 {
		return sseCursor{}, errors.New("agui: invalid Last-Event-ID")
	}
	c := sseCursor{seq: seq}
	if hasFrame {
		frame, err := strconv.Atoi(framePart)
		if err != nil || frame < 0 {
			return sseCursor{}, errors.New("agui: invalid Last-Event-ID")
		}
		c.frame = frame
		c.hasFrame = true
	}
	return c, nil
}

// ServeSSE serves POST /run and GET /events over Server-Sent Events.
func (s *Server) ServeSSE(w http.ResponseWriter, r *http.Request) {
	if s.principal == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ctx := gohan.WithPrincipal(r.Context(), *s.principal)

	var (
		in         RunAgentInput
		reconnect  bool
		cursor     sseCursor
		runIDQuery string
	)
	if r.Method == http.MethodPost {
		var err error
		in, err = DecodeRunAgentInput(http.MaxBytesReader(w, r.Body, maxInputBytes))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				http.Error(w, "input too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "invalid input", http.StatusBadRequest)
			return
		}
	} else {
		reconnect = true
		in.ThreadID = r.URL.Query().Get("threadId")
		if in.ThreadID == "" {
			http.Error(w, "missing threadId", http.StatusBadRequest)
			return
		}
		runIDQuery = r.URL.Query().Get("runId")
		if v := r.Header.Get("Last-Event-ID"); v != "" {
			c, err := parseSSECursor(v)
			if err != nil {
				http.Error(w, "invalid Last-Event-ID", http.StatusBadRequest)
				return
			}
			cursor = c
		}
	}

	var (
		st  *stream
		err error
	)
	if reconnect {
		st, err = s.reconnect(ctx, in.ThreadID, runIDQuery, cursor)
	} else {
		st, err = s.open(ctx, in)
	}
	if err != nil {
		st = &stream{threadID: in.ThreadID, events: errorSeq(err)}
	}
	s.writeSSE(ctx, w, st, reconnect, in.ThreadID)
}

// reconnect resolves the run a Last-Event-ID reattach continues. A runId
// query resolves through the operation key, so a terminal run still replays
// its retained log; without one the active run is the fallback, and a
// session without an active run yields an empty stream. The run row must
// belong to the authorized thread, and its mapper replays the state of the
// events at or before the cursor before delivery starts.
func (s *Server) reconnect(ctx context.Context, threadID, runIDQuery string, cursor sseCursor) (*stream, error) {
	conv, err := s.newConv(nil)
	if err != nil {
		return nil, fmt.Errorf("agui: build conversation: %w", err)
	}
	if runIDQuery != "" {
		run, err := s.runs.ByOperation(ctx, s.principal.Tenant, operationKey(RunAgentInput{ThreadID: threadID, RunID: runIDQuery}))
		if err != nil {
			return nil, err
		}
		if err := s.checkRunThread(ctx, run, threadID); err != nil {
			return nil, err
		}
		return s.liveCursor(ctx, conv, run.SessionID, run.RunID, run.ParentRunID, cursor)
	}
	id, err := conv.ActiveRun(ctx, threadID)
	if errors.Is(err, types.ErrRunNotActive) {
		return &stream{
			threadID: threadID,
			mapper:   NewStreamMapper(threadID, "", ""),
			events:   emptySeq(),
		}, nil
	}
	if err != nil {
		return nil, err
	}
	return s.liveCursor(ctx, conv, threadID, id, "", cursor)
}

// liveCursor attaches after the cursor and replays the mapper state of the
// events up to it. A frame cursor reattaches at its own event so the frames
// after the delivered one are generated from the same mapper state.
func (s *Server) liveCursor(
	ctx context.Context,
	conv gohan.Conversation,
	threadID, runID, parentRunID string,
	cursor sseCursor,
) (*stream, error) {
	afterSeq := cursor.seq
	warmThrough := cursor.seq
	skip := false
	if cursor.hasFrame {
		afterSeq = cursor.seq - 1
		if afterSeq < 0 {
			afterSeq = 0
		}
		warmThrough = cursor.seq - 1
		skip = cursor.seq > 0
	}
	st, err := s.live(ctx, conv, threadID, runID, parentRunID, afterSeq)
	if err != nil {
		return nil, err
	}
	if warmThrough > 0 {
		if err := s.warmMapper(ctx, st.mapper, runID, warmThrough); err != nil {
			return nil, err
		}
	}
	if skip {
		st.skip = true
		st.skipSeq = cursor.seq
		st.skipFrame = cursor.frame
	}
	return st, nil
}

// warmMapper feeds the persisted events through the mapper so a reconnect
// resumes with the same open brackets and streamed message state.
func (s *Server) warmMapper(ctx context.Context, m *StreamMapper, runID string, through int64) error {
	if s.events == nil || runID == "" || through <= 0 {
		return nil
	}
	for e, err := range s.events.Read(ctx, runID, 0) {
		if err != nil {
			return err
		}
		if e.Meta.Seq > through {
			return nil
		}
		m.Map(e.Payload, e.Meta)
	}
	return nil
}

// sseWriter writes one SSE frame under a rolling write deadline and reports
// the first write or flush failure.
type sseWriter struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

func (s *sseWriter) rollDeadline() bool {
	if err := s.rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return false
	}
	return true
}

func (s *sseWriter) frame(ev any, seq int64, frame int, withID bool) bool {
	data, err := Encode(ev)
	if err != nil {
		return false
	}
	var buf bytes.Buffer
	if withID {
		fmt.Fprintf(&buf, "id: %d:%d\n", seq, frame)
	}
	buf.WriteString("data: ")
	buf.Write(data)
	buf.WriteString("\n\n")
	if !s.rollDeadline() {
		return false
	}
	if _, err := s.w.Write(buf.Bytes()); err != nil {
		return false
	}
	if err := s.rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return false
	}
	return true
}

// writeSSE delivers the stream as SSE events. Only live events carry the
// id: line; Begin and close output are synthesized before the stream.
func (s *Server) writeSSE(ctx context.Context, w http.ResponseWriter, st *stream, reconnect bool, inputThreadID string) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	sw := &sseWriter{w: w, rc: http.NewResponseController(w)}
	_ = sw.rollDeadline()
	w.WriteHeader(http.StatusOK)
	if err := sw.rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return
	}

	if st.mapper == nil {
		for _, err := range st.events {
			if errors.Is(err, errHandedOff) {
				if !sw.frame(Custom{Type: TypeCustom, Name: "gohan.handed_off"}, 0, 0, false) {
					return
				}
				continue
			}
			if !sw.frame(runErrorFrom(err), 0, 0, false) {
				return
			}
		}
		return
	}

	if !reconnect {
		for _, ev := range st.mapper.Begin(s.snapshotFor(ctx, st.threadID)) {
			if !sw.frame(s.withThreadMeta(ev, st, inputThreadID), 0, 0, false) {
				return
			}
		}
	}
	for _, ev := range st.initial {
		if !sw.frame(s.withThreadMeta(ev, st, inputThreadID), 0, 0, false) {
			return
		}
	}

	for e, err := range st.events {
		if err != nil {
			sw.frame(runErrorFrom(err), 0, 0, false)
			return
		}
		terminal := false
		for i, ev := range st.mapper.Map(e.Payload, e.Meta) {
			switch ev.(type) {
			case RunFinished, RunError:
				terminal = true
			}
			if st.skip && e.Meta.Seq == st.skipSeq && i <= st.skipFrame {
				continue
			}
			if !sw.frame(s.withThreadMeta(ev, st, inputThreadID), e.Meta.Seq, i, true) {
				return
			}
		}
		if terminal {
			return
		}
	}
	for _, ev := range st.mapper.Close() {
		if !sw.frame(s.withThreadMeta(ev, st, inputThreadID), 0, 0, false) {
			return
		}
	}
}

// withThreadMeta stamps the forked thread id onto the finished event so the
// client learns the conversation moved to a new thread.
func (s *Server) withThreadMeta(ev any, st *stream, inputThreadID string) any {
	if st.threadID == "" || st.threadID == inputThreadID {
		return ev
	}
	rf, ok := ev.(RunFinished)
	if !ok || rf.Type != TypeRunFinished {
		return ev
	}
	if rf.Metadata == nil {
		rf.Metadata = map[string]any{}
	}
	if _, ok := rf.Metadata["threadId"]; !ok {
		rf.Metadata["threadId"] = st.threadID
	}
	return rf
}

// snapshotFor reads the current shared state for the opening snapshot.
func (s *Server) snapshotFor(ctx context.Context, threadID string) json.RawMessage {
	if s.stateMeta == nil {
		return nil
	}
	value, _, err := s.stateMeta.SharedStateMeta(ctx, threadID)
	if err != nil {
		return nil
	}
	return value
}
