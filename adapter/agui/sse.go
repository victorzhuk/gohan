package agui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
)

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
		afterSeq   int64
		runIDQuery string
	)
	if r.Method == http.MethodPost {
		var err error
		in, err = DecodeRunAgentInput(http.MaxBytesReader(w, r.Body, maxInputBytes))
		if err != nil {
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
			seq, err := strconv.ParseInt(v, 10, 64)
			if err != nil || seq < 0 {
				http.Error(w, "invalid Last-Event-ID", http.StatusBadRequest)
				return
			}
			afterSeq = seq
		}
	}

	var (
		st  *stream
		err error
	)
	if reconnect {
		st, err = s.reconnect(ctx, in.ThreadID, runIDQuery, afterSeq)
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
// session without an active run yields an empty stream.
func (s *Server) reconnect(ctx context.Context, threadID, runIDQuery string, afterSeq int64) (*stream, error) {
	conv, err := s.newConv(nil)
	if err != nil {
		return nil, fmt.Errorf("agui: build conversation: %w", err)
	}
	runID := ""
	if runIDQuery != "" {
		run, err := s.runs.ByOperation(ctx, s.principal.Tenant, operationKey(RunAgentInput{ThreadID: threadID, RunID: runIDQuery}))
		if err != nil {
			return nil, err
		}
		runID = run.RunID
	} else {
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
		runID = id
	}
	return s.live(ctx, conv, threadID, runID, "", afterSeq)
}

// writeSSE delivers the stream as SSE events. Only live events carry the
// id: line; Begin and close output are synthesized before the stream.
func (s *Server) writeSSE(ctx context.Context, w http.ResponseWriter, st *stream, reconnect bool, inputThreadID string) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	write := func(ev any, seq int64, withID bool) {
		data, err := Encode(ev)
		if err != nil {
			return
		}
		if withID {
			_, _ = fmt.Fprintf(w, "id: %d\n", seq)
		}
		_, _ = w.Write([]byte("data: "))
		_, _ = w.Write(data)
		_, _ = w.Write([]byte("\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
	}

	if st.mapper == nil {
		for _, err := range st.events {
			if errors.Is(err, errHandedOff) {
				write(Custom{Type: TypeCustom, Name: "gohan.handed_off"}, 0, false)
				continue
			}
			write(runErrorFrom(err), 0, false)
		}
		return
	}

	if !reconnect {
		for _, ev := range st.mapper.Begin(s.snapshotFor(ctx, st.threadID)) {
			write(s.withThreadMeta(ev, st, inputThreadID), 0, false)
		}
	}
	for _, ev := range st.initial {
		write(s.withThreadMeta(ev, st, inputThreadID), 0, false)
	}

	for e, err := range st.events {
		if err != nil {
			write(runErrorFrom(err), 0, false)
			return
		}
		terminal := false
		for _, ev := range st.mapper.Map(e.Payload, e.Meta) {
			switch ev.(type) {
			case RunFinished, RunError:
				terminal = true
			}
			write(s.withThreadMeta(ev, st, inputThreadID), e.Meta.Seq, true)
		}
		if terminal {
			return
		}
	}
	for _, ev := range st.mapper.Close() {
		write(s.withThreadMeta(ev, st, inputThreadID), 0, false)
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
