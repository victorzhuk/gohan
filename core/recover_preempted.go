package gohan

import (
	"context"
	"errors"
	"fmt"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// recoverPreempted resumes runs parked Preempted at a persisted safe point
// before the stale pass runs: a preempted run needs no staleness wait. The
// token-fenced surface decides both halves: the checkpoint's own reason
// picks what recovery may consume, and the lease binds to the exact token
// the run is suspended on.
func (s *Stack) recoverPreempted(ctx context.Context, limit int) error {
	pl, ok := s.stores.Runs.(stores.PreemptedLister)
	if !ok {
		return nil
	}
	parked, err := pl.Preempted(ctx, limit)
	if err != nil {
		return fmt.Errorf("recover run: %w", err)
	}
	var errs []error
	for _, run := range orderTreeRootsFirst(parked) {
		if ctx.Err() != nil {
			break
		}
		if err := s.recoverPreemptedRun(ctx, run); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Stack) recoverPreemptedRun(ctx context.Context, run stores.Run) error {
	if s.stores.Checkpoints == nil {
		return nil
	}
	cp, in, err := s.stores.Checkpoints.PendingInput(ctx, run.RunID)
	if err != nil {
		if errors.Is(err, stores.ErrCheckpointNotFound) {
			// No checkpoint to re-drive.
			return nil
		}
		return fmt.Errorf("recover preempted run %s: pending input: %w", run.RunID, err)
	}
	cr, ok := s.stores.Runs.(stores.CheckpointRuns)
	if !ok {
		// The token-fenced lease is unsupported: recovery skips the
		// automatic preempted path and leaves the suspension to the
		// client.
		return nil
	}
	tok, err := cr.SuspensionToken(ctx, run.RunID)
	if err != nil {
		if errors.Is(err, stores.ErrRunNotFound) || recoveryContention(err) {
			// The run no longer waits on a token: a client or a competitor
			// moved it.
			return nil
		}
		return fmt.Errorf("recover preempted run %s: suspension token: %w", run.RunID, err)
	}
	if cp.Reason != types.Preempted {
		// Recovery never decides a suspension it did not cause: a human
		// approval or any other wait keeps its token for its own resume
		// path.
		return nil
	}
	resumer, ok := s.stores.Checkpoints.(stores.CheckpointResumer)
	if !ok {
		return nil
	}
	unlock, lerr := s.recoveryLock(ctx, run.Flow)
	if lerr != nil {
		return nil
	}
	defer unlock()
	// Control is checked under the session gate before consuming the
	// token and held through lease acquisition: a session under human
	// control keeps its token for a human resume, and a takeover racing
	// this admission serializes on the same gate.
	gate := s.sessionGate(run.SessionID)
	gate.Lock()
	if reader, ok := s.stores.SessionLog.(SessionControlReader); ok {
		ctrl, cerr := reader.Control(ctx, run.SessionID)
		if (errors.Is(cerr, types.ErrSessionForbidden) || errors.Is(cerr, types.ErrNoPrincipal)) && (cp.Originator.Tenant != "" || cp.Originator.Subject != "") {
			// The reaper may run under a principal that does not own the
			// session. The checkpoint originator is the session authority
			// the suspension was recorded under; read control as that
			// principal before deciding whether to admit.
			ctrl, cerr = reader.Control(types.WithPrincipal(ctx, cp.Originator), run.SessionID)
		}
		if cerr != nil {
			gate.Unlock()
			return fmt.Errorf("recover preempted run %s: read control: %w", run.RunID, cerr)
		}
		if ctrl == stores.ControlHuman {
			gate.Unlock()
			return nil
		}
	}
	pre := NewPreemptor()
	if berr := s.beginRun(run.RunID, pre); berr != nil {
		gate.Unlock()
		return berr
	}
	defer s.endRun(run.RunID, pre)
	if _, cerr := resumer.ConsumeIf(ctx, tok, cp, stores.ResumeInput{}); cerr != nil {
		gate.Unlock()
		if recoveryContention(cerr) {
			// The decision is already recorded or the token expired: the
			// consumed-token pass completes it exactly once.
			return nil
		}
		return fmt.Errorf("recover preempted run %s: consume token: %w", run.RunID, cerr)
	}
	lease, err := cr.ResumingCheckpoint(ctx, run.RunID, tok, stores.LeaseTTL)
	if err != nil {
		gate.Unlock()
		if recoveryContention(err) {
			// A racing reaper or client flipped the run, or a newer
			// suspension replaced this token: the recorded consumption
			// stays recoverable, and the newer suspension stays untouched.
			return nil
		}
		return s.recoverStepFailed(ctx, opResumeLease, run, err)
	}
	gate.Unlock()
	rt, ok := s.recoveryBackend(run.Flow)
	if !ok {
		return s.abandonRun(ctx, lease, run)
	}
	run.State = stores.Resuming
	st, _, env, _, err := s.replayState(ctx, run, rt)
	if err != nil {
		return s.abandonWith(ctx, lease, run, err)
	}
	rctx, cctx, p, err := s.recoveryContext(ctx, run, st, &cp)
	if err != nil {
		return s.abandonWith(ctx, lease, run, err)
	}
	return s.driveRecovered(rctx, cctx, lease, run, rt, st, &cp, env, in, p, pre)
}
