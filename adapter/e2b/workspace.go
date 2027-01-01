package e2b

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// execGrace bounds the drain window after a deadline kill; the provider
// may or may not emit the end event after SIGKILL, both are handled.
const execGrace = 2 * time.Second

// maxExecOutput caps each captured stream. The sandbox contract caps
// inline output at the tools output default; bytes beyond it are dropped
// and the result is marked truncated.
const maxExecOutput = 64 << 10

type cappedBuffer struct {
	buf       bytes.Buffer
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.truncated {
		return len(p), nil
	}
	room := maxExecOutput - b.buf.Len()
	if len(p) > room {
		if room > 0 {
			b.buf.Write(p[:room])
		}
		b.truncated = true
		return len(p), nil
	}
	b.buf.Write(p)
	return len(p), nil
}

type workspace struct {
	c   *client
	rec *Recorder
	id  string

	envd    *envdClient
	maxExec time.Duration

	mu   sync.Mutex
	env  map[string]string
	dead bool
	tagN uint64
}

func (w *workspace) nextTag() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.tagN++
	return fmt.Sprintf("gohan-exec-%d", w.tagN)
}

type execFrame struct {
	ev  processEvent
	err error
}

func (w *workspace) Exec(ctx context.Context, req types.ExecRequest) (types.ExecResult, error) {
	res, err := w.exec(ctx, req)
	if err == nil && w.rec != nil {
		w.observeEgress(res)
	}
	return res, err
}

func (w *workspace) exec(ctx context.Context, req types.ExecRequest) (types.ExecResult, error) {
	if len(req.Argv) == 0 {
		return types.ExecResult{}, errors.New("gohan/e2b: exec: empty argv")
	}
	tag := w.nextTag()
	spec := startRequest{
		Process: processSpec{
			Cmd:  req.Argv[0],
			Args: req.Argv[1:],
			Envs: w.envSnapshot(),
			Cwd:  req.Cwd,
		},
		Stdin: len(req.Stdin) > 0,
		Tag:   tag,
	}

	eff := req.Timeout
	if w.maxExec > 0 && (eff <= 0 || w.maxExec < eff) {
		eff = w.maxExec
	}

	// start bounds its handshake under caller cancellation and the envd
	// client deadline; after it returns the stream outlives both so the
	// exec loop owns teardown when the policy timer fires.
	stream, err := w.envd.start(ctx, spec)
	if err != nil {
		return types.ExecResult{}, fmt.Errorf("gohan/e2b: exec: %w", err)
	}

	frames := make(chan execFrame, 1)
	done := make(chan struct{})
	go stream.drain(frames, done)
	stopReader := func() {
		close(done)
		stream.close()
	}

	var timerC <-chan time.Time
	if eff > 0 {
		timer := time.NewTimer(eff)
		defer timer.Stop()
		timerC = timer.C
	}

	begin := time.Now()
	var out, errBuf cappedBuffer
	waitingStart := len(req.Stdin) > 0
	expired := false

loop:
	for {
		select {
		case <-ctx.Done():
			expired = true
			break loop
		case <-timerC:
			expired = true
			break loop
		case f := <-frames:
			if f.err != nil {
				stopReader()
				if errors.Is(f.err, io.EOF) {
					return types.ExecResult{}, errors.New("gohan/e2b: exec: stream ended without an exit event")
				}
				return types.ExecResult{}, fmt.Errorf("gohan/e2b: exec: %w", f.err)
			}
			switch {
			case f.ev.Keepalive != nil:
			case f.ev.Start != nil:
				if waitingStart {
					if err := w.sendStdin(ctx, req.Stdin, tag); err != nil {
						killErr := w.killProcess(ctx, tag)
						stopReader()
						if killErr != nil {
							return types.ExecResult{}, errors.Join(
								fmt.Errorf("gohan/e2b: exec: %w", err),
								fmt.Errorf("gohan/e2b: exec: signal after stdin failure: %w", killErr),
							)
						}
						return types.ExecResult{}, fmt.Errorf("gohan/e2b: exec: %w", err)
					}
					waitingStart = false
				}
			case f.ev.Data != nil:
				_, _ = out.Write(f.ev.Data.Stdout)
				_, _ = errBuf.Write(f.ev.Data.Stderr)
			case f.ev.End != nil:
				stopReader()
				res, err := execResultFromEnd(f.ev.End, out.buf.Bytes(), errBuf.buf.Bytes(), out.truncated || errBuf.truncated, time.Since(begin))
				if err != nil {
					return types.ExecResult{}, err
				}
				return res, nil
			}
		}
	}

	// Deadline or caller cancellation: kill the process with a detached
	// context (the exec context is already done), then drain for the
	// end event within the grace window. The stream stays open so the
	// drain can still see frames.
	if err = w.killProcess(ctx, tag); err != nil {
		stopReader()
		return types.ExecResult{}, fmt.Errorf("gohan/e2b: exec: %w", err)
	}

	graceDeadline := time.Now().Add(execGrace)
	for {
		select {
		case f, ok := <-frames:
			if !ok || f.err != nil {
				stopReader()
				return execDeadlineErr(expired, eff, ctx)
			}
			if f.ev.End == nil {
				continue
			}
			stopReader()
			res, err := execResultFromEnd(f.ev.End, out.buf.Bytes(), errBuf.buf.Bytes(), out.truncated || errBuf.truncated, time.Since(begin))
			if err != nil {
				return types.ExecResult{}, err
			}
			return res, nil
		case <-time.After(time.Until(graceDeadline)):
			stopReader()
			return execDeadlineErr(expired, eff, ctx)
		}
	}
}

func execResultFromEnd(end *endEvent, stdout, stderr []byte, truncated bool, elapsed time.Duration) (types.ExecResult, error) {
	if end.Error != "" && !end.Exited {
		return types.ExecResult{}, fmt.Errorf("gohan/e2b: exec: process error: %s", end.Error)
	}
	return types.ExecResult{
		ExitCode:  int(end.ExitCode),
		Stdout:    stdout,
		Stderr:    stderr,
		Truncated: truncated,
		Seconds:   elapsed.Seconds(),
	}, nil
}

func (w *workspace) killProcess(ctx context.Context, tag string) error {
	killCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), execGrace)
	defer cancel()
	return w.envd.unary(killCtx, "SendSignal", sendSignalRequest{
		Process: processSelector{Tag: tag},
		Signal:  execSignalKill,
	})
}

// dialFailureMarkers are the error signatures of a connection refused at
// the network layer. A process failure or a reachable host refusing a
// connection is not policy denial.
var dialFailureMarkers = []string{
	"dial failed",
	"bad address",
	"name resolution",
	"network unreachable",
	"no route to host",
}

func (w *workspace) observeEgress(res types.ExecResult) {
	if res.ExitCode == 0 {
		return
	}
	text := strings.ToLower(string(res.Stdout) + "\n" + string(res.Stderr))
	for _, marker := range dialFailureMarkers {
		if strings.Contains(text, marker) {
			w.rec.RecordDenial()
			return
		}
	}
}

func execDeadlineErr(expired bool, eff time.Duration, ctx context.Context) (types.ExecResult, error) {
	if ctx.Err() != nil {
		return types.ExecResult{}, fmt.Errorf("gohan/e2b: exec: %w", ctx.Err())
	}
	if expired && eff > 0 {
		return types.ExecResult{}, fmt.Errorf("gohan/e2b: exec: timeout after %s: no exit event", eff)
	}
	return types.ExecResult{}, errors.New("gohan/e2b: exec: stream ended without an exit event")
}

// drain forwards process events to the exec loop until the stream ends.
// A transport panic becomes a frame error the exec loop reports; the
// process survives and the channel closes exactly once.
func (s *execStream) drain(frames chan<- execFrame, done <-chan struct{}) {
	defer close(frames)
	defer func() {
		rec := recover()
		if rec == nil {
			return
		}
		err := fmt.Errorf("gohan/e2b: exec: stream reader panic: %v", rec)
		select {
		case frames <- execFrame{err: err}:
		case <-done:
		}
	}()
	for {
		ev, err := s.next()
		select {
		case frames <- execFrame{ev: ev, err: err}:
		case <-done:
			return
		}
		if err != nil {
			return
		}
	}
}

func (w *workspace) sendStdin(ctx context.Context, stdin []byte, tag string) error {
	// The input calls need a context that is still live even if the
	// exec deadline fires mid-send.
	inputCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), execGrace)
	defer cancel()
	var in sendInputRequest
	in.Process.Tag = tag
	in.Input.Stdin = stdin
	if err := w.envd.unary(inputCtx, "SendInput", in); err != nil {
		return err
	}
	return w.envd.unary(inputCtx, "CloseStdin", closeStdinRequest{Process: processSelector{Tag: tag}})
}

func (w *workspace) Put(ctx context.Context, path string, r io.Reader) error {
	if err := w.envd.put(ctx, path, r); err != nil {
		return fmt.Errorf("gohan/e2b: put %s: %w", path, err)
	}
	return nil
}

func (w *workspace) Get(ctx context.Context, path string) (io.ReadCloser, error) {
	body, err := w.envd.get(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("gohan/e2b: get %s: %w", path, err)
	}
	return body, nil
}

// SetEnv accumulates the environment under the mutex. The next exec
// consumes it.
func (w *workspace) SetEnv(ctx context.Context, env map[string]string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.env == nil {
		w.env = make(map[string]string, len(env))
	}
	maps.Copy(w.env, env)
	return nil
}

func (w *workspace) envSnapshot() map[string]string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make(map[string]string, len(w.env))
	maps.Copy(out, w.env)
	return out
}

// Close kills the sandbox once. An already-killed sandbox is success.
// The network call happens outside the mutex; dead flips only after the
// kill succeeds or the provider reports the sandbox already gone.
func (w *workspace) Close(ctx context.Context) error {
	w.mu.Lock()
	if w.dead {
		w.mu.Unlock()
		return nil
	}
	w.mu.Unlock()

	if err := w.c.kill(ctx, w.id); err != nil {
		if errors.Is(err, ErrNotFound) {
			w.mu.Lock()
			w.dead = true
			w.mu.Unlock()
			return nil
		}
		return fmt.Errorf("gohan/e2b: close sandbox: %w", err)
	}
	w.mu.Lock()
	w.dead = true
	w.mu.Unlock()
	return nil
}

func (w *workspace) ResourceRef() types.WorkspaceRef {
	return types.WorkspaceRef(sandboxRefPrefix + w.id)
}
