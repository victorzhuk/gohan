package agui

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// maxInputBytes bounds the POST /run body.
const maxInputBytes = 1 << 20

// errHandedOff marks a stream for a Send against a session under human
// control: the writer emits CUSTOM{gohan.handed_off} and no RUN_STARTED.
var errHandedOff = errors.New("agui: session is under human control")

var errNoMetaStream = errors.New("agui: conversation does not support meta streaming")

// ConversationFactory builds one conversation per run with the run's
// frontend tools registered.
type ConversationFactory func(tools []types.Tool) (gohan.Conversation, error)

// Server adapts AG-UI run inputs to gohan conversations and streams the
// resulting events over SSE and WebSocket. It holds only configuration;
// per-run state lives in the stores.
type Server struct {
	newConv   ConversationFactory
	events    stores.EventLog
	runs      stores.Runs
	cps       stores.Checkpoints
	sessions  stores.SessionLog
	stateMeta stores.SessionStateMeta
	forker    stores.SessionForker
	guard     guards.Guard
	principal *types.Principal
	toolOpts  map[string][]FrontendToolOption
}

// Option configures the server.
type Option func(*Server)

// WithEventLog sets the event log. Required.
func WithEventLog(el stores.EventLog) Option {
	return func(s *Server) { s.events = el }
}

// WithRuns sets the runs store. Required.
func WithRuns(r stores.Runs) Option {
	return func(s *Server) { s.runs = r }
}

// WithCheckpoints sets the checkpoint store a resume peeks to learn the run
// it continues. A store implementing CheckpointResumer supports resume.
func WithCheckpoints(c stores.Checkpoints) Option {
	return func(s *Server) { s.cps = c }
}

// WithSessionLog sets the session log. Optional; it also discovers the
// shared-state metadata and fork surfaces by type assertion.
func WithSessionLog(sl stores.SessionLog) Option {
	return func(s *Server) {
		s.sessions = sl
		if sm, ok := sl.(stores.SessionStateMeta); ok {
			s.stateMeta = sm
		}
		if f, ok := sl.(stores.SessionForker); ok {
			s.forker = f
		}
	}
}

// WithGuard sets the guard consulted on client-supplied state. Optional.
func WithGuard(g guards.Guard) Option {
	return func(s *Server) { s.guard = g }
}

// WithPrincipal sets the principal used for every run of that server
// instance. Required. The hosting application authenticates and authorizes
// every request before it reaches any AG-UI SSE or WebSocket handler, and
// authorizes the caller for this principal and the requested thread or run.
// The adapter never resolves a per-request principal; a host serving
// several principals needs separately scoped server instances.
func WithPrincipal(p types.Principal) Option {
	return func(s *Server) { s.principal = &p }
}

// WithFrontendToolOptions raises the declared effect or relaxes capabilities
// for one frontend tool name.
func WithFrontendToolOptions(name string, opts ...FrontendToolOption) Option {
	return func(s *Server) {
		s.toolOpts[name] = append(s.toolOpts[name], opts...)
	}
}

// NewServer builds the server. It requires a conversation factory, an event
// log and a runs store.
func NewServer(newConv ConversationFactory, opts ...Option) (*Server, error) {
	if newConv == nil {
		return nil, errors.New("agui: server needs a conversation factory")
	}
	s := &Server{newConv: newConv, toolOpts: map[string][]FrontendToolOption{}}
	for _, opt := range opts {
		opt(s)
	}
	if s.events == nil {
		return nil, errors.New("agui: server needs an event log")
	}
	if s.runs == nil {
		return nil, errors.New("agui: server needs a runs store")
	}
	if s.cps == nil {
		return nil, errors.New("agui: server needs a checkpoint store")
	}
	if s.principal == nil {
		return nil, errors.New("agui: server needs a principal")
	}
	return s, nil
}

// Handler routes POST /run and GET /events to the SSE transport and GET /ws
// to the WebSocket transport. It performs no authentication of its own: the
// hosting application must wrap it with middleware that authenticates and
// authorizes every request for the configured principal and the requested
// thread or run before the request reaches any SSE or WebSocket route.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /run", s.ServeSSE)
	mux.HandleFunc("GET /events", s.ServeSSE)
	mux.HandleFunc("GET /ws", s.ServeWebSocket)
	return mux
}

// stream is one open run delivery: the mapper is nil exactly when the
// stream carries no run — its events then yield a single terminal error
// before any event, and writers must skip Begin.
type stream struct {
	conv     gohan.Conversation
	threadID string
	runID    string
	mapper   *StreamMapper
	events   iter.Seq2[stores.Event, error]
	// initial carries synthesized events a writer emits right after Begin
	// and before any live event: a steered run puts its user message here
	// so the client can align its transcript.
	initial []any
	// skip marks a frame-aware reconnect cursor: frames of event skipSeq
	// up to and including skipFrame were already delivered.
	skip      bool
	skipSeq   int64
	skipFrame int
}

// open resolves the run action for the input, starts the conversation and
// returns the delivery stream. A returned error is a pre-run failure the
// writer renders as one RUN_ERROR event.
func (s *Server) open(ctx context.Context, in RunAgentInput) (*stream, error) {
	ctx = gohan.WithPrincipal(ctx, *s.principal)

	frontend, err := s.frontendTools(in.Tools)
	if err != nil {
		return nil, err
	}
	conv, err := s.newConv(frontend)
	if err != nil {
		return nil, fmt.Errorf("agui: build conversation: %w", err)
	}

	key := operationKey(in)
	ctx = gohan.WithIdempotencyKey(ctx, key)

	if len(in.State) > 0 {
		state, err := guardClientState(ctx, s.guard, in.State)
		if err != nil {
			return &stream{threadID: in.ThreadID, runID: in.RunID, events: errorSeq(err)}, nil
		}
		if _, err := replaceClientState(ctx, s.stateMeta, in.ThreadID, state); err != nil {
			return nil, err
		}
	}

	if in.Resume != nil {
		return s.resume(ctx, conv, in)
	}

	plan, forked, err := s.planFork(ctx, in)
	if err != nil {
		return nil, err
	}
	if forked {
		if plan.cont {
			return s.startStream(ctx, conv, in, key, func() iter.Seq2[types.Event, error] {
				return conv.Continue(ctx, plan.threadID)
			})
		}
		return s.startStream(ctx, conv, in, key, func() iter.Seq2[types.Event, error] {
			return conv.Send(ctx, plan.threadID, plan.msg)
		})
	}

	raw, ok := lastUserMessage(in)
	if !ok {
		return nil, types.ErrInputInvalid
	}
	msg := coreUserMessage(raw)

	runID, err := conv.ActiveRun(ctx, in.ThreadID)
	if err != nil && !errors.Is(err, types.ErrRunNotActive) {
		return nil, err
	}
	if runID != "" {
		steerErr := conv.Steer(ctx, in.ThreadID, msg)
		if steerErr != nil && !errors.Is(steerErr, types.ErrRunNotActive) {
			return nil, steerErr
		}
		if steerErr == nil {
			st, err := s.live(ctx, conv, in.ThreadID, runID, "", 0)
			if err != nil {
				return nil, err
			}
			st.initial = []any{messagesSnapshot(raw)}
			return st, nil
		}
	}
	return s.startStream(ctx, conv, in, key, func() iter.Seq2[types.Event, error] {
		return conv.Send(ctx, in.ThreadID, msg)
	})
}

// resume answers one interrupt. The pump drives the resumed run on a
// detached context while delivery reattaches past the recorded suspension,
// so the client is not handed the old interrupt again.
func (s *Server) resume(ctx context.Context, conv gohan.Conversation, in RunAgentInput) (*stream, error) {
	token, ri, ok, err := resumeDecision(in)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, types.ErrInputInvalid
	}
	resumer, ok := s.cps.(stores.CheckpointResumer)
	if !ok {
		return nil, errors.New("agui: resume needs a checkpoint store implementing stores.CheckpointResumer")
	}
	cp, err := resumer.Peek(ctx, token)
	if err != nil {
		return nil, err
	}
	if cp.SessionID != in.ThreadID {
		return nil, fmt.Errorf("agui: resume thread %q does not match checkpoint session %q: %w", in.ThreadID, cp.SessionID, types.ErrSessionForbidden)
	}
	var afterSeq int64
	for ev, err := range s.events.Read(ctx, cp.RunID, 0) {
		if err != nil {
			break
		}
		if _, isSuspend := ev.Payload.(types.Suspended); isSuspend {
			afterSeq = ev.Meta.Seq
		}
	}
	tuples := make(chan pumpTuple, 4)
	admitted := make(chan struct{})
	pumpCtx := context.WithoutCancel(ctx)
	go pump(admitOnEvent(conv.Resume(pumpCtx, token, ri), admitted), tuples)
	// Wait until the resume is admitted or fails before admission, so a
	// refused resume surfaces as a RUN_ERROR instead of a stale stream.
	select {
	case <-admitted:
	case t, ok := <-tuples:
		if ok && t.err != nil {
			return nil, t.err
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return s.live(ctx, conv, cp.SessionID, cp.RunID, "", afterSeq)
}

// admitOnEvent closes admitted on the first successful event or on a clean
// iterator end; a failed resume yields its error without closing it so the
// caller observes the failure through the pump.
func admitOnEvent(seq iter.Seq2[types.Event, error], admitted chan<- struct{}) iter.Seq2[types.Event, error] {
	return func(yield func(types.Event, error) bool) {
		signalled := false
		failed := false
		defer func() {
			if !failed && !signalled {
				close(admitted)
			}
		}()
		for ev, err := range seq {
			if err != nil {
				failed = true
				yield(ev, err)
				return
			}
			if !signalled {
				signalled = true
				close(admitted)
			}
			if !yield(ev, err) {
				return
			}
		}
	}
}

// startStream pumps the run iterator while the run row appears, then hands
// delivery to the live attach stream.
func (s *Server) startStream(
	ctx context.Context,
	conv gohan.Conversation,
	in RunAgentInput,
	key string,
	start func() iter.Seq2[types.Event, error],
) (*stream, error) {
	tuples := make(chan pumpTuple, 4)
	go pump(start(), tuples)

	deadline := time.Now().Add(2 * time.Second)
	for {
		run, err := s.runs.ByOperation(ctx, s.principal.Tenant, key)
		if err == nil {
			if lerr := s.checkRunThread(ctx, run, in.ThreadID); lerr != nil {
				return nil, lerr
			}
			return s.live(ctx, conv, run.SessionID, run.RunID, run.ParentRunID, 0)
		}
		if !errors.Is(err, stores.ErrRunNotFound) {
			return nil, err
		}
		select {
		case t, ok := <-tuples:
			if !ok {
				// pump closed the channel with no run recorded; selecting
				// on the closed channel would spin until the deadline.
				tuples = nil
			} else if t.err != nil {
				return nil, t.err
			} else if te, isTe := t.ev.(types.TerminalError); isTe {
				return &stream{threadID: in.ThreadID, events: errorSeq(problemError{te.Problem})}, nil
			} else if d, isDone := t.ev.(types.Done); isDone && d.Reason == types.StopHandedOff {
				return &stream{threadID: in.ThreadID, events: errorSeq(errHandedOff)}, nil
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return nil, errors.New("agui: run did not record its operation in time")
		}
	}
}

// pumpTuple is one terminal signal from the run iterator.
type pumpTuple struct {
	ev  types.Event
	err error
}

// checkRunThread verifies a run executes on thread or on a session forked
// from it, so an aliased or stale lookup can never attach outside the
// authorized thread.
func (s *Server) checkRunThread(ctx context.Context, run stores.Run, threadID string) error {
	if run.SessionID == threadID {
		return nil
	}
	if s.sessions != nil {
		cur := run.SessionID
		for range 64 {
			hist, err := s.sessions.Load(ctx, cur)
			if err != nil || hist.ForkedFrom == nil {
				break
			}
			if hist.ForkedFrom.SessionID == threadID {
				return nil
			}
			cur = hist.ForkedFrom.SessionID
		}
	}
	return fmt.Errorf("agui: run %s is outside thread %q: %w", run.RunID, threadID, types.ErrSessionForbidden)
}

// pump consumes the run iterator to completion so the run is always driven,
// discarding payloads and forwarding only the terminal error or the first
// terminal event. It closes the channel at iterator end, and a full buffer
// drops the notification instead of blocking the iterator.
func pump(seq iter.Seq2[types.Event, error], out chan<- pumpTuple) {
	defer close(out)
	sent := false
	for ev, err := range seq {
		if err != nil {
			select {
			case out <- pumpTuple{err: err}:
			default:
			}
			return
		}
		if !sent {
			switch ev.(type) {
			case types.Done, types.Suspended, types.TerminalError:
				select {
				case out <- pumpTuple{ev: ev}:
				default:
				}
				sent = true
			}
		}
	}
}

// live resolves the meta-preserving attach surface and returns the stream.
func (s *Server) live(
	ctx context.Context,
	conv gohan.Conversation,
	threadID, runID, parentRunID string,
	afterSeq int64,
) (*stream, error) {
	ms, ok := conv.(gohan.MetaStream)
	if !ok {
		return nil, errNoMetaStream
	}
	return &stream{
		conv:     conv,
		threadID: threadID,
		runID:    runID,
		mapper:   NewStreamMapper(threadID, runID, parentRunID),
		events:   ms.AttachStream(ctx, runID, afterSeq),
	}, nil
}

// steer applies one new user input to the stream's live run. It reports
// whether the run accepted the message; ErrRunNotActive means the caller
// must start a new run.
func (s *Server) steer(ctx context.Context, st *stream, in RunAgentInput) error {
	raw, ok := lastUserMessage(in)
	if !ok {
		return types.ErrInputInvalid
	}
	return st.conv.Steer(ctx, in.ThreadID, coreUserMessage(raw))
}

// messagesSnapshot is the transcript alignment event a steered run emits:
// the user message the run absorbed.
func messagesSnapshot(raw Message) MessagesSnapshot {
	return MessagesSnapshot{
		Type:     TypeMessagesSnapshot,
		Messages: []Message{{ID: raw.ID, Role: RoleUser, Content: raw.Content}},
	}
}

// frontendTools converts the input tool declarations, applying per-name
// options. *FrontendTool satisfies types.Tool directly.
func (s *Server) frontendTools(in []Tool) ([]types.Tool, error) {
	if len(in) == 0 {
		return nil, nil
	}
	tools := make([]types.Tool, 0, len(in))
	for _, t := range in {
		ft, err := NewFrontendTool(t, s.toolOpts[t.Name]...)
		if err != nil {
			return nil, err
		}
		tools = append(tools, ft)
	}
	return tools, nil
}

// lastUserMessage finds the last user message of the input.
func lastUserMessage(in RunAgentInput) (Message, bool) {
	for i := len(in.Messages) - 1; i >= 0; i-- {
		if in.Messages[i].Role == RoleUser {
			return in.Messages[i], true
		}
	}
	return Message{}, false
}

// coreUserMessage converts one wire message to the core form.
func coreUserMessage(m Message) types.Message {
	return types.Message{
		ID:     m.ID,
		Role:   types.RoleUser,
		Blocks: []types.Block{types.Text{Text: m.Content}},
	}
}

// errorSeq yields one terminal error.
func errorSeq(err error) iter.Seq2[stores.Event, error] {
	return func(yield func(stores.Event, error) bool) {
		yield(stores.Event{}, err)
	}
}

// emptySeq yields nothing; it backs an empty reconnect stream.
func emptySeq() iter.Seq2[stores.Event, error] {
	return func(func(stores.Event, error) bool) {}
}

// problemError carries a pre-run Problem terminal so runErrorFrom renders
// the recorded code and title unchanged.
type problemError struct{ problem types.Problem }

func (e problemError) Error() string { return e.problem.Title }

// runErrorFrom maps a Go error to the wire RUN_ERROR event. Guard
// rejections report code "guard", consumed tokens code "token", a stale
// cursor the interrupted-stream code, everything else the Problem catalog.
func runErrorFrom(err error) RunError {
	var pe problemError
	if errors.As(err, &pe) {
		return RunError{Type: TypeRunError, Code: string(pe.problem.Code), Message: pe.problem.Title}
	}
	var gb *types.GuardBlockedError
	if errors.As(err, &gb) {
		return RunError{Type: TypeRunError, Code: "guard", Message: gb.Reason}
	}
	if errors.Is(err, stores.ErrStaleCursor) {
		return RunError{
			Type:    TypeRunError,
			Code:    string(types.CodeStreamInterrupted),
			Message: "event stream no longer retains events before the requested sequence",
		}
	}
	switch {
	case errors.Is(err, types.ErrTokenConsumed),
		errors.Is(err, types.ErrTokenExpired),
		errors.Is(err, types.ErrTokenMismatch):
		return RunError{Type: TypeRunError, Code: "token", Message: types.ProblemOf(err).Title}
	}
	p := types.ProblemOf(err)
	return RunError{Type: TypeRunError, Code: string(p.Code), Message: p.Title}
}
