package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/victorzhuk/gohan/core/types"
)

// workspace is one open Docker container. SetEnv feeds the environment of
// subsequent Exec calls; it is the only path a resolved secret value takes
// into the workspace.
type workspace struct {
	api         *client.Client
	containerID string
	// ownerName and anchorID are immutable after Open: ownerName
	// identifies the never-reused workload group the encoded
	// ResourceRef carries, anchorID the trusted helper whose network
	// namespace the workload shares.
	ownerName string
	anchorID  string
	// baseImage names the image the egress chain validates; the chain
	// needs iptables shipped in it and installs nothing at run time.
	baseImage string
	policy    types.SandboxPolicy
	rec       *Recorder
	netID     string

	// egressAllows are the resolved addresses and optional ports the
	// chain permits; egressResolvers are the resolver addresses read
	// from the workload's own /etc/resolv.conf; chainReady marks the
	// chain installed, denySeen the LOG rule's counter already
	// reported. egressMu serializes the counter read-modify-write across
	// concurrent Exec calls.
	egressAllows    []egressAllow
	egressResolvers []string
	chainReady      bool
	denySeen        uint64
	egressMu        sync.Mutex

	mu  sync.Mutex
	env map[string]string
}

// ResourceRef is the types.WorkspaceResource identity the cleanup record
// persists and CloseByRef removes: a versioned encoding of the full
// container ID and the immutable owner name, so the anchor and the
// private network stay recoverable after the workload container is
// deleted.
func (w *workspace) ResourceRef() types.WorkspaceRef {
	return types.WorkspaceRef(workloadRefPrefix + w.containerID + ":" + w.ownerName)
}

// setChainReady records complete policy installation.
func (w *workspace) setChainReady(ready bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.chainReady = ready
}

// chainReadyIs reports the installed state.
func (w *workspace) chainReadyIs() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.chainReady
}

// createWorkload creates the stopped workload container: no
// capabilities, no-new-privileges, an explicit idle entrypoint and a
// disabled inherited healthcheck. mode is "none" for deny-all policies
// or "container:<anchor-id>" for the shared trusted namespace.
func (w *workspace) createWorkload(ctx context.Context, image string, res container.Resources, sto map[string]string, mode container.NetworkMode, netID string) error {
	labels := map[string]string{
		LabelSandbox: "true",
		labelRole:    roleWorkload,
		labelOwner:   w.ownerName,
	}
	if netID != "" {
		labels[labelNetwork] = netID
	}
	cfg := &container.Config{
		Image:       image,
		Entrypoint:  []string{"sleep", "infinity"},
		Healthcheck: &container.HealthConfig{Test: []string{"NONE"}},
		StopTimeout: &immediateStop,
		Labels:      labels,
	}
	host := &container.HostConfig{
		Resources:   res,
		StorageOpt:  sto,
		NetworkMode: mode,
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
	}
	created, err := w.api.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config:     cfg,
		HostConfig: host,
	})
	if err != nil {
		return err
	}
	w.containerID = created.ID
	return nil
}

// unwindGroup removes every created group resource after a failed Open,
// each removal under a fresh bounded context so a cancelled or expired
// setup context cannot strand partial resources. Labelled resources the
// mount may hold when a create error was ambiguous are reconciled too.
func (w *workspace) unwindGroup() error {
	ctx, cancel := context.WithTimeout(context.Background(), adminTimeout)
	defer cancel()
	containers := map[string]bool{}
	if w.containerID != "" {
		containers[w.containerID] = true
	}
	if w.anchorID != "" {
		containers[w.anchorID] = true
	}
	networks := map[string]bool{}
	if w.netID != "" {
		networks[w.netID] = true
	}
	if w.ownerName != "" {
		ownerFilter := client.Filters{}.Add("label", LabelSandbox+"=true").Add("label", labelOwner+"="+w.ownerName)
		if listed, err := w.api.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: ownerFilter}); err == nil {
			for _, c := range listed.Items {
				containers[c.ID] = true
			}
		}
		if listed, err := w.api.NetworkList(ctx, client.NetworkListOptions{Filters: ownerFilter}); err == nil {
			for _, n := range listed.Items {
				networks[n.ID] = true
			}
		}
	}
	var errs []error
	for id := range containers {
		if err := removeContainer(ctx, w.api, id, true); err != nil {
			errs = append(errs, err)
		}
	}
	for id := range networks {
		if err := removeNetwork(ctx, w.api, id); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// execTokenEnv tags each exec's environment so the process group can be
// found and killed on expiry inside the container.
const execTokenEnv = "GOHAN_EXEC_TOKEN"

// execPollMin starts the exec-inspection poll and execPollMaxWait caps
// it: the wait doubles between the two so a long exec does not hammer
// the daemon with fixed-interval inspections, while cancellation ends
// the wait immediately.
const (
	execPollMin     = 50 * time.Millisecond
	execPollMaxWait = 500 * time.Millisecond
)

// execSettleTimeout bounds the last state read taken once the run
// context is already done: an exec whose output stream closed ended
// inside its bound, so its own exit code must be read rather than
// rewritten as a deadline kill.
const execSettleTimeout = 2 * time.Second

// inspectExec reads one exec state. A run context already done still
// needs an answer, because the stream may have closed inside the bound,
// so that last read runs under a fresh bounded context.
func (w *workspace) inspectExec(ctx context.Context, id string) (client.ExecInspectResult, error) {
	if ctx.Err() != nil {
		sctx, cancel := context.WithTimeout(context.Background(), execSettleTimeout)
		defer cancel()
		ctx = sctx
	}
	return w.api.ExecInspect(ctx, id, client.ExecInspectOptions{})
}

func (w *workspace) envList() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	env := make([]string, 0, len(w.env))
	for k, v := range w.env {
		env = append(env, k+"="+v)
	}
	return env
}

// Exec runs argv in the container through ExecCreate/ExecAttach and reads
// the exit code through ExecInspect. A non-zero exit is a result; a start
// failure is an error. The request Timeout, else the policy MaxExecTime,
// bounds the exec: on expiry the process group is killed inside the
// container and the result (exit code -1) is returned rather than hanging.
func (w *workspace) Exec(ctx context.Context, req types.ExecRequest) (types.ExecResult, error) {
	res, err := w.exec(ctx, req)
	if err == nil {
		w.observeEgress(ctx, res)
	}
	return res, err
}

func (w *workspace) exec(ctx context.Context, req types.ExecRequest) (types.ExecResult, error) {
	return w.execIn(ctx, w.containerID, req)
}

// adminExec executes one command inside the trusted anchor and returns
// the raw result; the only path policy installation takes. Each
// administration operation carries its own fresh ten-second maximum,
// independent of the workload's execution policy.
func (w *workspace) adminExec(ctx context.Context, argv ...string) (types.ExecResult, error) {
	actx, cancel := context.WithTimeout(ctx, adminTimeout)
	defer cancel()
	return w.execIn(actx, w.anchorID, types.ExecRequest{Argv: argv})
}

// adminRun executes one command inside the trusted anchor. It is the
// only path policy installation and counter observation take; the
// public Exec surface never administers the firewall. The fresh
// ten-second maximum is per operation, so a stalled administration
// read never holds a public Exec past the bound.
func (w *workspace) adminRun(ctx context.Context, argv ...string) ([]byte, error) {
	res, err := w.adminExec(ctx, argv...)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return res.Stdout, fmt.Errorf("exit %d: %s", res.ExitCode, res.Stderr)
	}
	return res.Stdout, nil
}

// maxExecOutput caps each Exec output stream at 64 KiB, mirroring the
// policy shape adapters share.
const maxExecOutput = 64 << 10

// cappedBuffer retains the leading bytes up to maxExecOutput and records
// when later bytes overflow, so the result flags truncation instead of
// growing without bound.
type cappedBuffer struct {
	bytes.Buffer
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	room := maxExecOutput - c.Len()
	if room <= 0 {
		c.truncated = true
		return len(p), nil
	}
	if len(p) > room {
		_, _ = c.Buffer.Write(p[:room])
		c.truncated = true
		return len(p), nil
	}
	return c.Buffer.Write(p)
}

func (w *workspace) execIn(ctx context.Context, containerID string, req types.ExecRequest) (types.ExecResult, error) {
	start := time.Now()
	if len(req.Argv) == 0 {
		return types.ExecResult{}, fmt.Errorf("docker: exec: empty argv")
	}
	// The policy deadline bounds every public exec: a request timeout
	// may only tighten it, never extend it or turn it off. Administration
	// against the anchor is bounded by adminExec's fresh ten-second
	// maximum, never by the workload policy.
	var timeout time.Duration
	if containerID != w.anchorID || w.anchorID == "" {
		timeout = w.policy.MaxExecTime
		if req.Timeout > 0 && (timeout <= 0 || req.Timeout < timeout) {
			timeout = req.Timeout
		}
	} else if req.Timeout > 0 {
		timeout = req.Timeout
	}
	short := containerID
	if len(short) > 12 {
		short = short[:12]
	}
	token := fmt.Sprintf("%s-%d", short, time.Now().UnixNano())
	// The anchor receives only the exec token: workload environment
	// values, including resolved secrets, never reach administration.
	env := []string{execTokenEnv + "=" + token}
	if containerID != w.anchorID {
		env = append(w.envList(), execTokenEnv+"="+token)
	}
	created, err := w.api.ExecCreate(ctx, containerID, client.ExecCreateOptions{
		Cmd:          req.Argv,
		WorkingDir:   req.Cwd,
		Env:          env,
		AttachStdout: true,
		AttachStderr: true,
		AttachStdin:  len(req.Stdin) > 0,
	})
	if err != nil {
		return types.ExecResult{}, fmt.Errorf("docker: exec create %v: %w", req.Argv, err)
	}
	att, err := w.api.ExecAttach(ctx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return types.ExecResult{}, fmt.Errorf("docker: exec attach %v: %w", req.Argv, err)
	}
	defer att.Close()

	// The bound covers the process run, so the clock starts once the exec
	// is attached and the daemon is about to start it: create and attach
	// latency is adapter overhead a fast command must not pay out of its
	// own execution budget.
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	if deadline, ok := ctx.Deadline(); ok {
		_ = att.Conn.SetWriteDeadline(deadline)
	}
	stdinDone := make(chan error, 1)
	go func() {
		if len(req.Stdin) > 0 {
			if _, err := att.Conn.Write(req.Stdin); err != nil {
				stdinDone <- err
				return
			}
			_ = att.CloseWrite()
		}
		stdinDone <- nil
	}()

	var stdout, stderr cappedBuffer
	streamDone := make(chan error, 1)
	go func() {
		_, err := stdcopy.StdCopy(&stdout, &stderr, att.Reader)
		streamDone <- err
	}()

	var stdinFailure error
	var copyErr error
	var copyFinished bool
	timedOut := false
	var exitCode int
	wait := execPollMin
	for {
		insp, err := w.inspectExec(ctx, created.ID)
		if err != nil {
			if ctx.Err() != nil {
				timedOut = true
				break
			}
			return types.ExecResult{}, fmt.Errorf("docker: exec inspect %v: %w", req.Argv, err)
		}
		if !copyFinished {
			select {
			case copyErr = <-streamDone:
				copyFinished = true
			default:
			}
		}
		if copyFinished && copyErr != nil && ctx.Err() == nil {
			w.killGroup(containerID, token, req.Argv)
			return types.ExecResult{}, fmt.Errorf("docker: exec output %v: %w", req.Argv, copyErr)
		}
		// The daemon allocates the exec slot during ExecAttach and starts
		// the process afterwards, so an exec that has not started yet
		// reports Running=false with the default exit code. Reading that
		// window as the outcome reports exit 0 for a command that never
		// ran. The attach stream closes only when the process ends, so the
		// exit code is read only after the stream is done.
		if !insp.Running && copyFinished && copyErr == nil {
			exitCode = insp.ExitCode
			timedOut = false
			break
		}
		if !copyFinished && stdinFailure == nil {
			select {
			case err := <-stdinDone:
				if err != nil && ctx.Err() == nil {
					stdinFailure = err
				}
			default:
			}
			if stdinFailure != nil {
				w.killGroup(containerID, token, req.Argv)
				return types.ExecResult{}, fmt.Errorf("docker: exec stdin %v: %w", req.Argv, stdinFailure)
			}
		}
		if ctx.Err() != nil {
			timedOut = true
			break
		}
		select {
		case copyErr = <-streamDone:
			// The attach stream closes when the process ends, so a closed
			// stream ends the wait at once: a command that finished inside
			// its bound must not sit out a poll interval it may not have
			// left.
			copyFinished = true
			continue
		case <-time.After(wait):
		case err := <-stdinDone:
			if err != nil && ctx.Err() == nil {
				w.killGroup(containerID, token, req.Argv)
				return types.ExecResult{}, fmt.Errorf("docker: exec stdin %v: %w", req.Argv, err)
			}
		case <-ctx.Done():
			// A stream that closed as the deadline fired belongs to a
			// process that ended inside its bound, so the next state read
			// decides between its own exit code and a kill.
			select {
			case copyErr = <-streamDone:
				copyFinished = true
			default:
			}
		}
		wait = min(wait*2, execPollMaxWait)
	}
	if timedOut {
		exitCode = -1
		w.killGroup(containerID, token, req.Argv)
		_ = att.Conn.SetWriteDeadline(time.Now())
		if !copyFinished {
			select {
			case copyErr = <-streamDone:
				copyFinished = true
			case <-time.After(5 * time.Second):
				_ = att.Conn.SetReadDeadline(time.Now())
				copyErr = <-streamDone
				copyFinished = true
			}
		}
	}
	if !copyFinished {
		copyErr = <-streamDone
		timedOut = false
	}
	if !timedOut && copyErr != nil {
		return types.ExecResult{}, fmt.Errorf("docker: exec output %v: %w", req.Argv, copyErr)
	}

	if !timedOut && exitCode == 127 {
		// Docker reports an exec start failure as an OCI message on
		// stdout; Podman reports it on stderr naming the container
		// process. Both shapes mean the binary never ran, so the
		// runtime message is the error, not a workload exit code.
		dockerStart := bytes.HasPrefix(stdout.Bytes(), []byte("OCI runtime exec failed"))
		podmanStart := bytes.Contains(stderr.Bytes(), []byte("unable to start container process"))
		if dockerStart || podmanStart {
			msg := bytes.TrimSuffix(stdout.Bytes(), []byte("\r\n"))
			if !dockerStart {
				msg = bytes.TrimSpace(stderr.Bytes())
			}
			return types.ExecResult{}, fmt.Errorf("docker: exec start %v: %s", req.Argv, msg)
		}
	}

	return types.ExecResult{
		ExitCode:  exitCode,
		Stdout:    stdout.Bytes(),
		Stderr:    stderr.Bytes(),
		Truncated: stdout.truncated || stderr.truncated,
		Seconds:   time.Since(start).Seconds(),
	}, nil
}

// killGroup kills the exec process group inside the execution container
// on expiry. Processes are found by the exec token in /proc/*/environ,
// which env -i clears, so the group is also matched by the executed
// argv and its descendants. Best-effort; the timed-out result is
// returned either way.
func (w *workspace) killGroup(containerID, token string, argv []string) {
	if token == "" {
		return
	}
	kctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	const script = `tok=$1; shift
found=""
for e in /proc/[0-9]*/environ; do
  p=${e#/proc/}; p=${p%/environ}
  [ "$p" = "$$" ] && continue
  if tr '\0' '\n' <"$e" 2>/dev/null | grep -Fq -- "$tok"; then found="$found $p"; fi
done
for c in /proc/[0-9]*/cmdline; do
  p=${c#/proc/}; p=${p%/cmdline}
  [ "$p" = "$$" ] && continue
  cmd=$(tr '\0' '\n' <"$c" 2>/dev/null)
  for want in "$@"; do
    if [ -n "$want" ] && [ "$cmd" = "$want" ]; then found="$found $p"; break; fi
  done
done
changed=1
while [ -n "$changed" ]; do
  changed=""
  for s in /proc/[0-9]*/stat; do
    p=${s#/proc/}; p=${p%/stat}
    [ "$p" = "$$" ] && continue
    rest=$(sed 's/^.*) //' "$s" 2>/dev/null)
    set -- $rest 2>/dev/null
    ppid=$2
    for f in $found; do
      if [ "$ppid" = "$f" ]; then
        case " $found " in *" $p "*) ;; *) found="$found $p"; changed=1;; esac
      fi
    done
  done
done
for p in $found; do kill -KILL "$p" 2>/dev/null; done`
	cmd := []string{"/bin/sh", "-c", script, "sh", token}
	seen := map[string]bool{}
	for _, want := range [][]string{argv, envTargetArgv(argv)} {
		if len(want) == 0 {
			continue
		}
		joined := strings.Join(want, "\n")
		if seen[joined] {
			continue
		}
		seen[joined] = true
		cmd = append(cmd, joined)
	}
	created, err := w.api.ExecCreate(kctx, containerID, client.ExecCreateOptions{Cmd: cmd})
	if err != nil {
		return
	}
	_, _ = w.api.ExecStart(kctx, created.ID, client.ExecStartOptions{Detach: true})
}

// envTargetArgv strips a leading env command and its options and
// assignments, returning the command env execs; env -i clears the token
// environment, so the surviving process matches its own argv instead.
func envTargetArgv(argv []string) []string {
	if len(argv) == 0 || strings.TrimPrefix(argv[0], "/usr/bin/") != "env" && strings.TrimPrefix(argv[0], "/bin/") != "env" {
		return nil
	}
	i := 1
	for i < len(argv) {
		arg := argv[i]
		if arg == "--" {
			i++
			break
		}
		if strings.HasPrefix(arg, "-") {
			if arg == "-u" || arg == "-C" {
				i++
			}
			i++
			continue
		}
		if strings.Contains(arg, "=") {
			i++
			continue
		}
		break
	}
	if i >= len(argv) {
		return nil
	}
	return argv[i:]
}

// Put writes r to path inside the container over the archive API.
func (w *workspace) Put(ctx context.Context, p string, r io.Reader) error {
	if strings.TrimPrefix(p, "/") == "" || strings.HasSuffix(p, "/") {
		return fmt.Errorf("docker: put: %q is not a file path", p)
	}
	var buf bytes.Buffer
	body, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("docker: put %s: %w", p, err)
	}
	tw := tar.NewWriter(&buf)
	rel := strings.TrimPrefix(p, "/")
	parts := strings.Split(rel, "/")
	for i := 1; i < len(parts)-1; i++ {
		if err := tw.WriteHeader(&tar.Header{
			Name:     strings.Join(parts[:i+1], "/") + "/",
			Typeflag: tar.TypeDir,
			Mode:     0o755,
		}); err != nil {
			return fmt.Errorf("docker: put %s: %w", p, err)
		}
	}
	if err := tw.WriteHeader(&tar.Header{Name: rel, Mode: 0o644, Size: int64(len(body))}); err != nil {
		return fmt.Errorf("docker: put %s: %w", p, err)
	}
	if _, err := tw.Write(body); err != nil {
		return fmt.Errorf("docker: put %s: %w", p, err)
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("docker: put %s: %w", p, err)
	}
	if _, err := w.api.CopyToContainer(ctx, w.containerID, client.CopyToContainerOptions{
		DestinationPath:           "/",
		Content:                   &buf,
		AllowOverwriteDirWithFile: true,
	}); err != nil {
		return fmt.Errorf("docker: put %s: %w", p, err)
	}
	return nil
}

// Get reads path from the container over the archive API. The returned
// reader yields the file content; closing it releases the archive stream.
func (w *workspace) Get(ctx context.Context, p string) (io.ReadCloser, error) {
	res, err := w.api.CopyFromContainer(ctx, w.containerID, client.CopyFromContainerOptions{SourcePath: p})
	if err != nil {
		return nil, fmt.Errorf("docker: get %s: %w", p, err)
	}
	tr := tar.NewReader(res.Content)
	hdr, err := tr.Next()
	if err != nil {
		_ = res.Content.Close()
		return nil, fmt.Errorf("docker: get %s: empty archive: %w", p, err)
	}
	if hdr.FileInfo().IsDir() {
		_ = res.Content.Close()
		return nil, fmt.Errorf("docker: get %s: is a directory", p)
	}
	return &fileReader{Reader: tr, closer: res.Content}, nil
}

type fileReader struct {
	io.Reader
	closer io.Closer
}

func (f *fileReader) Close() error { return f.closer.Close() }

// SetEnv merges env into the injected environment of subsequent Exec
// calls. It is the only path a resolved secret value takes into the
// workspace.
func (w *workspace) SetEnv(_ context.Context, env map[string]string) error {
	if len(env) == 0 {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for k, v := range env {
		w.env[k] = v
	}
	return nil
}

// Close removes the workload container, its trusted anchor and the
// private network through the same group cleanup CloseByRef uses:
// missing members are idempotent and cleanup failures surface as
// errors.
func (w *workspace) Close(ctx context.Context) error {
	var errs []error
	if err := removeContainer(ctx, w.api, w.containerID, true); err != nil {
		errs = append(errs, err)
	}
	if err := removeContainer(ctx, w.api, w.anchorID, true); err != nil {
		errs = append(errs, err)
	}
	if err := removeNetwork(ctx, w.api, w.netID); err != nil {
		errs = append(errs, err)
	}
	for _, id := range []string{w.containerID, w.anchorID} {
		if id == "" {
			continue
		}
		_, err := w.api.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
		switch {
		case err == nil:
			errs = append(errs, fmt.Errorf("docker: close: container %s still present", id))
		case isNotFound(err):
		default:
			errs = append(errs, fmt.Errorf("docker: close: inspect %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}
