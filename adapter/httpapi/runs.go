package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"time"

	"github.com/victorzhuk/gohan/adapter/httpapi/gen"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/egress"
)

const (
	runRecordTimeout    = 2 * time.Second
	runPollEvery        = 5 * time.Millisecond
	noticeResolveBudget = 2 * time.Second
	// sseWriteTimeout bounds one SSE frame write so a stalled client cannot
	// pin the handler; every frame rolls the deadline forward.
	sseWriteTimeout = 30 * time.Second
)

type pumpTuple struct {
	ev  gohan.Event
	err error
}

// pump consumes the run iterator to completion so the run is always driven;
// it forwards only the first terminal tuple and closes the channel at
// iterator end. A send onto a channel no receiver drains drops the tuple
// instead of blocking the iterator.
func pump(seq iter.Seq2[gohan.Event, error], out chan<- pumpTuple) {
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

// startRun resolves the run recorded for the request's operation key,
// waiting while the store catches up. A terminal tuple that lands before any
// run record — the human-control hand-off path ends Done without recording
// a run — is returned as terminal for the caller to render.
func (a *api) startRun(ctx context.Context, sessionID string, seq iter.Seq2[gohan.Event, error]) (runRef, gohan.Event, error) {
	tuples := make(chan pumpTuple, 4)
	go pump(seq, tuples)
	p, _ := gohan.PrincipalFrom(ctx)
	key, _ := gohan.IdempotencyKey(ctx)
	deadline := time.Now().Add(runRecordTimeout)
	for {
		run, err := a.stack.Stores().Runs.ByOperation(ctx, p.Tenant, key)
		if err == nil {
			if run.SessionID != sessionID {
				return runRef{}, nil, fmt.Errorf("operation %s names run %s on session %s: %w", key, run.RunID, run.SessionID, types.ErrSessionForbidden)
			}
			return runRef{runID: run.RunID, sessionID: run.SessionID, flow: run.Flow}, nil, nil
		}
		if !errors.Is(err, stores.ErrRunNotFound) {
			return runRef{}, nil, err
		}
		select {
		case t, ok := <-tuples:
			if !ok {
				// pump closed the channel with no run recorded; selecting
				// on the closed channel would spin until the deadline.
				tuples = nil
			} else if t.err != nil {
				return runRef{}, nil, t.err
			} else if te, isTe := t.ev.(types.TerminalError); isTe {
				return runRef{}, nil, problemError{te.Problem}
			} else {
				return runRef{}, t.ev, nil
			}
		case <-ctx.Done():
			return runRef{}, nil, ctx.Err()
		case <-time.After(runPollEvery):
		}
		if time.Now().After(deadline) {
			return runRef{}, nil, errors.New("httpapi: run did not record its operation in time")
		}
	}
}

func (a *api) startConversation(ctx context.Context, flow, notice string) (gohan.Conversation, error) {
	opts := []gohan.ConversationOption{gohan.Detached()}
	if notice != "" {
		opts = append(opts, gohan.WithNoticeEndpoint(notice))
	}
	return a.stack.Conversation(flow, opts...)
}

func retryAfter(hb time.Time) time.Duration {
	s := int64(math.Ceil(time.Until(hb.Add(stores.LeaseTTL)).Seconds()))
	if s < 1 {
		s = 1
	}
	return time.Duration(s) * time.Second
}

func (a *api) runActiveProblem(ctx context.Context, live string) error {
	p := types.ProblemOf(types.ErrRunActive)
	if view, err := a.stack.Inspect(ctx, live); err == nil {
		p.RetryAfter = retryAfter(view.Heartbeat)
	}
	return problemError{p}
}

func (a *api) deliver(ctx context.Context, w http.ResponseWriter, conv gohan.Conversation, ref runRef, mode string, after int64) error {
	switch mode {
	case "background":
		writeJSON(w, http.StatusAccepted, gen.RunAccepted{RunID: ref.runID, SessionID: ref.sessionID})
		return nil
	case "stream":
		return a.streamEvents(ctx, w, conv, ref, after)
	default:
		res, err := a.waitResult(ctx, conv, ref, after)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, res)
		return nil
	}
}

// renderNoRun writes the outcome of an operation that finished without
// recording a run — the human-control hand-off path. No run id exists to
// attach to or accept, so stream mode closes with one unnumbered frame and
// the JSON modes carry the terminal reason.
func (a *api) renderNoRun(w http.ResponseWriter, sessionID, flow, mode string, terminal gohan.Event) error {
	done, ok := terminal.(types.Done)
	if !ok {
		return fmt.Errorf("httpapi: operation ended without a run and a %T event", terminal)
	}
	if mode == "stream" {
		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache")
		h.Set("Connection", "keep-alive")
		rc := http.NewResponseController(w)
		if err := setSSEDeadline(rc); err != nil {
			return err
		}
		w.WriteHeader(http.StatusOK)
		if err := writeUnnumberedFrame(w, runRef{sessionID: sessionID, flow: flow}, done); err != nil {
			return nil
		}
		_ = flushSSE(rc)
		return nil
	}
	writeJSON(w, http.StatusOK, gen.RunResult{
		SessionID: sessionID,
		Reason:    string(done.Reason),
		Result:    rawJSON(done.Result),
	})
	return nil
}

// noticeLanePolicy is the webhook override lane's egress policy: the
// server fetches the endpoint itself, so the lane denies by resolved
// address under DenyPrivate and carries no host allowlist a tenant could
// widen.
var noticeLanePolicy = types.EgressPolicy{
	Schemes:       []string{"http", "https"},
	PrivateRanges: types.DenyPrivate,
	MaxRedirects:  0,
}

// noticeEndpointAllowed gates the webhook override: the server fetches the
// endpoint itself, so an absolute http(s) URL is required and every
// address the endpoint's host resolves to must pass the notice lane's
// egress policy — loopback, private, CGNAT, link-local, unspecified and
// multicast addresses are refused, not only IP literals. Resolution runs
// under its own deadline, so a hostile resolver cannot pin the request.
func noticeEndpointAllowed(ctx context.Context, notice string) error {
	u, err := url.Parse(notice)
	if err != nil {
		return fmt.Errorf("parse notice endpoint: %w", err)
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("notice endpoint without a host")
	}
	if host == "169.254.169.254" {
		return errors.New("notice endpoint reaches the cloud metadata address")
	}
	ctx, cancel := context.WithTimeout(ctx, noticeResolveBudget)
	defer cancel()
	if err := egress.CheckURL(ctx, noticeLanePolicy, u); err != nil {
		return fmt.Errorf("notice endpoint %s: %w", host, err)
	}
	return nil
}

// replayRun resolves an operation the request's idempotency key already
// recorded; the caller delivers its events instead of sending a second run.
// A recorded operation outside the caller's session or ownership is invalid
// input.
func (a *api) replayRun(ctx context.Context, sessionID string) (runRef, bool, error) {
	key, ok := gohan.IdempotencyKey(ctx)
	if !ok || key == "" {
		return runRef{}, false, nil
	}
	p, _ := gohan.PrincipalFrom(ctx)
	run, err := a.stack.Stores().Runs.ByOperation(ctx, p.Tenant, key)
	if errors.Is(err, stores.ErrRunNotFound) {
		return runRef{}, false, nil
	}
	if err != nil {
		return runRef{}, false, err
	}
	if _, err := a.stack.Inspect(ctx, run.RunID); err != nil {
		return runRef{}, false, types.ErrInputInvalid
	}
	if run.SessionID != sessionID {
		return runRef{}, false, types.ErrInputInvalid
	}
	return runRef{runID: run.RunID, sessionID: run.SessionID, flow: run.Flow}, true, nil
}

func (a *api) metaStream(conv gohan.Conversation) (gohan.MetaStream, error) {
	ms, ok := conv.(gohan.MetaStream)
	if !ok {
		return nil, errors.New("httpapi: flow does not expose a meta stream")
	}
	return ms, nil
}

func (a *api) waitResult(ctx context.Context, conv gohan.Conversation, ref runRef, after int64) (gen.RunResult, error) {
	ms, err := a.metaStream(conv)
	if err != nil {
		return gen.RunResult{}, err
	}
	res := gen.RunResult{RunID: ref.runID, SessionID: ref.sessionID, Result: rawJSON(nil)}
	var last int64
	terminal := false
	for ev, err := range ms.AttachStream(ctx, ref.runID, after) {
		if err != nil {
			return res, err
		}
		last = ev.Meta.Seq
		switch v := ev.Payload.(type) {
		case types.Done:
			res.Reason = string(v.Reason)
			res.Result = rawJSON(v.Result)
			terminal = true
		case types.Suspended:
			res.Reason = string(types.StopSuspended)
			res.Token = string(v.Token)
			res.SuspendReason = string(v.Reason)
			terminal = true
		case types.TerminalError:
			return res, problemError{v.Problem}
		}
	}
	if !terminal {
		// The attach ended without a terminal record: the run boundary was
		// reached through a lost tail, not a Done or a failure.
		return res, problemError{types.InterruptedStream(last + 1).Problem}
	}
	return res, nil
}

func (a *api) streamEvents(ctx context.Context, w http.ResponseWriter, conv gohan.Conversation, ref runRef, after int64) error {
	ms, err := a.metaStream(conv)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	// The generated server wraps the writer in a recorder that hides
	// http.Flusher, so the flush goes through the response controller,
	// which unwraps to the underlying writer. Without it the headers stay
	// in the server's buffer and a client waits for them until the
	// handler returns.
	rc := http.NewResponseController(w)
	if err := setSSEDeadline(rc); err != nil {
		return err
	}
	w.WriteHeader(http.StatusOK)
	if err := flushSSE(rc); err != nil {
		return nil
	}
	var last int64
	// Once the headers are sent the error handler would append problem JSON
	// mid-stream, so every failure closes with one unnumbered terminal
	// frame. A write or flush error ends delivery at once.
	fail := func(cause error) {
		if err := setSSEDeadline(rc); err != nil {
			return
		}
		if err := writeUnnumberedFrame(w, ref, types.TerminalFailure(cause, ref.runID, last+1)); err != nil {
			return
		}
		_ = flushSSE(rc)
	}
	for ev, err := range ms.AttachStream(ctx, ref.runID, after) {
		if err != nil {
			fail(err)
			return nil
		}
		if err := setSSEDeadline(rc); err != nil {
			return nil
		}
		if ferr := writeFrame(w, ev.Meta, ev.Payload); ferr != nil {
			return nil
		}
		last = ev.Meta.Seq
		if err := flushSSE(rc); err != nil {
			return nil
		}
		switch ev.Payload.(type) {
		case types.Done, types.Suspended, types.TerminalError:
			return nil
		}
	}
	// The attach ended without a terminal record: the run boundary was
	// reached through a lost tail, not a Done or a failure.
	if err := setSSEDeadline(rc); err != nil {
		return nil
	}
	if err := writeUnnumberedFrame(w, ref, types.InterruptedStream(last+1)); err != nil {
		return nil
	}
	_ = flushSSE(rc)
	return nil
}

// setSSEDeadline arms one rolling write deadline for the next SSE frame.
func setSSEDeadline(rc *http.ResponseController) error {
	if err := rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return fmt.Errorf("httpapi: set SSE write deadline: %w", err)
	}
	return nil
}

func flushSSE(rc *http.ResponseController) error {
	if err := rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

// writeUnnumberedFrame emits one SSE frame with no id line. It is for
// events that were never recorded in the run's log — a transport failure or
// an operation that ended without a run — so the client is never handed a
// fabricated Last-Event-ID position.
func writeUnnumberedFrame(w http.ResponseWriter, ref runRef, payload types.Event) error {
	name := reflect.TypeOf(payload).Name()
	data, err := json.Marshal(eventFrame{
		Type:      name,
		RunID:     ref.runID,
		SessionID: ref.sessionID,
		Flow:      ref.flow,
		Time:      time.Now(),
		Payload:   payload,
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data)
	return err
}

func sendMode(o gen.OptSendRunMode) string {
	if v, ok := o.Get(); ok {
		return string(v)
	}
	return "wait"
}

func continueMode(o gen.OptContinueSessionMode) string {
	if v, ok := o.Get(); ok {
		return string(v)
	}
	return "wait"
}

func resumeMode(o gen.OptResumeRunMode) string {
	if v, ok := o.Get(); ok {
		return string(v)
	}
	return "wait"
}

func (a *api) SendRun(ctx context.Context, req *gen.SendRunReq, params gen.SendRunParams, w http.ResponseWriter) error {
	flow, err := a.resolveSessionFlow(ctx, params.ID, req.Flow.Or(""))
	if err != nil {
		return err
	}
	mode := sendMode(params.Mode)
	notice := ""
	if wh, ok := req.Webhook.Get(); ok {
		if mode != "background" {
			return types.ErrInputInvalid
		}
		if err := noticeEndpointAllowed(ctx, wh); err != nil {
			return types.ErrInputInvalid
		}
		notice = wh
	}
	conv, err := a.startConversation(ctx, flow, notice)
	if err != nil {
		return err
	}
	msg, err := decodeMessage(req.Message)
	if err != nil {
		return err
	}
	if ref, recorded, err := a.replayRun(ctx, params.ID); err != nil {
		return err
	} else if recorded {
		// The operation key already names a run: deliver its events instead
		// of sending a second run, including while the first is still live.
		return a.deliver(ctx, w, conv, ref, mode, 0)
	}
	if mt, ok := params.XGohanMultitask.Get(); ok {
		switch mt {
		case "steer":
			if live, lerr := conv.ActiveRun(ctx, params.ID); lerr == nil {
				if serr := conv.Steer(ctx, params.ID, msg); serr != nil {
					if !errors.Is(serr, types.ErrRunNotActive) {
						return serr
					}
					// The active run ended between the check and the steer;
					// fall through to a normal send.
				} else {
					writeJSON(w, http.StatusAccepted, gen.RunAccepted{RunID: live, SessionID: params.ID})
					return nil
				}
			}
		case "interrupt":
			if live, lerr := conv.ActiveRun(ctx, params.ID); lerr == nil {
				if cerr := conv.Cancel(ctx, params.ID); cerr != nil {
					return cerr
				}
				_ = live
			}
		default:
			return types.ErrInputInvalid
		}
	} else if live, lerr := conv.ActiveRun(ctx, params.ID); lerr == nil {
		return a.runActiveProblem(ctx, live)
	}
	ref, noRun, err := a.startRun(ctx, params.ID, conv.Send(ctx, params.ID, msg))
	if err != nil {
		if errors.Is(err, types.ErrRunActive) {
			// Another run won the session between the check and the send;
			// report it with the now-active run's retry hint.
			if live, lerr := conv.ActiveRun(ctx, params.ID); lerr == nil {
				return a.runActiveProblem(ctx, live)
			}
		}
		return err
	}
	if noRun != nil {
		return a.renderNoRun(w, params.ID, flow, mode, noRun)
	}
	return a.deliver(ctx, w, conv, ref, mode, 0)
}

func (a *api) ContinueSession(ctx context.Context, params gen.ContinueSessionParams, w http.ResponseWriter) error {
	flow, err := a.resolveSessionFlow(ctx, params.ID, "")
	if err != nil {
		return err
	}
	conv, err := a.startConversation(ctx, flow, "")
	if err != nil {
		return err
	}
	ref, noRun, err := a.startRun(ctx, params.ID, conv.Continue(ctx, params.ID))
	if err != nil {
		return err
	}
	mode := continueMode(params.Mode)
	if noRun != nil {
		return a.renderNoRun(w, params.ID, flow, mode, noRun)
	}
	return a.deliver(ctx, w, conv, ref, mode, 0)
}

func (a *api) ResumeRun(ctx context.Context, req *gen.ResumeRequest, params gen.ResumeRunParams, w http.ResponseWriter) error {
	view, err := a.stack.Inspect(ctx, params.ID)
	if err != nil {
		return err
	}
	resumer, ok := a.stack.Stores().Checkpoints.(stores.CheckpointResumer)
	if !ok {
		return errors.New("httpapi: resume needs a checkpoint store implementing stores.CheckpointResumer")
	}
	cp, err := resumer.Peek(ctx, types.ResumeToken(req.Token))
	if err != nil {
		return err
	}
	if cp.RunID != params.ID {
		// The token names another run: driving this URL's run with it would
		// consume a checkpoint the caller cannot see.
		return types.ErrInputInvalid
	}
	conv, err := a.startConversation(ctx, view.Flow, "")
	if err != nil {
		return err
	}
	input, err := resumeInputFromReq(req)
	if err != nil {
		return err
	}
	ref := runRef{runID: view.RunID, sessionID: view.SessionID, flow: view.Flow}
	after := a.lastSuspendSeq(ctx, params.ID)
	mode := resumeMode(params.Mode)
	tuples := make(chan pumpTuple, 4)
	go pump(conv.Resume(ctx, types.ResumeToken(req.Token), input), tuples)
	if mode == "background" {
		if err := a.awaitAdmission(ctx, ref, tuples); err != nil {
			return err
		}
	} else if err := a.awaitPreAdmissionError(ctx, ref, tuples); err != nil {
		return err
	}
	return a.deliver(ctx, w, conv, ref, mode, after)
}

// awaitAdmission holds a background acknowledgement until the resumed run
// leaves its parked state, so a resume that never takes the lease surfaces
// as a problem instead of a 202 for a run that stays suspended.
func (a *api) awaitAdmission(ctx context.Context, ref runRef, tuples <-chan pumpTuple) error {
	deadline := time.Now().Add(runRecordTimeout)
	for {
		select {
		case t, ok := <-tuples:
			if ok {
				return admissionOutcome(t)
			}
			// A closed channel delivers a zero tuple that would read as
			// admission; disable the case and fall through to the poll.
			tuples = nil
		default:
		}
		if view, err := a.stack.Inspect(ctx, ref.runID); err == nil {
			switch view.State {
			case stores.Resuming, stores.Running, stores.Finished, stores.Failed:
				return nil
			}
		}
		select {
		case t, ok := <-tuples:
			if ok {
				return admissionOutcome(t)
			}
			tuples = nil
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(runPollEvery):
		}
		if time.Now().After(deadline) {
			return errors.New("httpapi: resume was not admitted in time")
		}
	}
}

// awaitPreAdmissionError waits for a resume error raised before the run is
// admitted, so wait and stream modes report it instead of parking on a
// suspended row whose error tuple was never delivered.
func (a *api) awaitPreAdmissionError(ctx context.Context, ref runRef, tuples <-chan pumpTuple) error {
	deadline := time.Now().Add(runRecordTimeout)
	for {
		select {
		case t, ok := <-tuples:
			if !ok {
				return nil
			}
			return admissionOutcome(t)
		default:
		}
		if view, err := a.stack.Inspect(ctx, ref.runID); err == nil && view.State != stores.Suspended {
			return nil
		}
		select {
		case t, ok := <-tuples:
			if !ok {
				return nil
			}
			return admissionOutcome(t)
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(runPollEvery):
		}
		if time.Now().After(deadline) {
			return nil
		}
	}
}

// admissionOutcome renders a terminal pump tuple seen before admission; a
// Done or a suspension means the resume finished before the poll saw it.
func admissionOutcome(t pumpTuple) error {
	if t.err != nil {
		return t.err
	}
	if te, ok := t.ev.(types.TerminalError); ok {
		return problemError{te.Problem}
	}
	return nil
}

func (a *api) lastSuspendSeq(ctx context.Context, runID string) int64 {
	var last int64
	for ev, err := range a.stack.Stores().EventLog.Read(ctx, runID, 0) {
		if err != nil {
			break
		}
		if _, ok := ev.Payload.(types.Suspended); ok {
			last = ev.Meta.Seq
		}
	}
	return last
}

func resumeInputFromReq(req *gen.ResumeRequest) (stores.ResumeInput, error) {
	var in stores.ResumeInput
	switch req.Verdict {
	case gen.ResumeRequestVerdictApprove:
		in.Verdict = stores.VerdictApprove
	case gen.ResumeRequestVerdictReject:
		in.Verdict = stores.VerdictReject
	case gen.ResumeRequestVerdictEdit:
		in.Verdict = stores.VerdictEdit
	default:
		return in, types.ErrInputInvalid
	}
	in.Args = json.RawMessage(req.Args)
	in.Data = json.RawMessage(req.Data)
	in.Reason = req.Reason.Or("")
	if ttl, ok := req.ScopeTTLSeconds.Get(); ok && ttl > 0 {
		in.ScopeTTL = time.Duration(ttl) * time.Second
	}
	return in, nil
}

func (a *api) CancelRun(ctx context.Context, params gen.CancelRunParams) (gen.CancelRunRes, error) {
	if _, err := a.stack.Inspect(ctx, params.ID); err != nil {
		return nil, err
	}
	runs := a.stack.Stores().Runs
	if runs == nil {
		return nil, errors.New("httpapi: cancel needs a runs store")
	}
	// The cancel signal names the URL run itself, so a successor run on the
	// session cannot be hit if the lookup raced its start.
	if err := runs.Signal(ctx, params.ID, stores.Signal{Kind: stores.SignalCancel}); err != nil {
		return nil, err
	}
	if err := a.waitRunInactive(ctx, params.ID); err != nil {
		return nil, err
	}
	return &gen.CancelRunNoContent{}, nil
}

// waitRunInactive waits for the cancelled run's row to leave its live
// lease. Only the exact run id is polled; a successor run on the session
// is neither observed nor touched.
func (a *api) waitRunInactive(ctx context.Context, runID string) error {
	deadline := time.Now().Add(stores.LeaseTTL)
	delay := time.Millisecond
	for {
		view, err := a.stack.Inspect(ctx, runID)
		if err != nil {
			return err
		}
		if !stores.RunActive(view.Run, time.Now()) {
			return nil
		}
		if !time.Now().Before(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		if delay < 50*time.Millisecond {
			delay *= 2
			if delay > 50*time.Millisecond {
				delay = 50 * time.Millisecond
			}
		}
	}
}

func (a *api) InspectRun(ctx context.Context, params gen.InspectRunParams) (gen.InspectRunRes, error) {
	view, err := a.stack.Inspect(ctx, params.ID)
	if err != nil {
		return nil, err
	}
	out := runViewToGen(view)
	return &out, nil
}

func (a *api) GetRunEvents(ctx context.Context, params gen.GetRunEventsParams, w http.ResponseWriter) error {
	view, err := a.stack.Inspect(ctx, params.ID)
	if err != nil {
		return err
	}
	after := params.After.Or(0)
	if lid, ok := params.LastEventID.Get(); ok && lid != "" {
		n, perr := strconv.ParseInt(lid, 10, 64)
		if perr != nil {
			return types.ErrInputInvalid
		}
		after = n
	}
	conv, err := a.stack.Conversation(view.Flow)
	if err != nil {
		return err
	}
	ref := runRef{runID: view.RunID, sessionID: view.SessionID, flow: view.Flow}
	return a.streamEvents(ctx, w, conv, ref, after)
}
