package gohan

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// errRecoverStoresRequired marks a Recover against a stack built without
// the runs store: there is nothing to reclaim from.
var errRecoverStoresRequired = fmt.Errorf("recover stack: %w", types.ErrRunNotActive)

// Recovery pass names the gohan.recovery.failed count carries.
const (
	opReclaim     = "reclaim"
	opResumeLease = "resume-lease"
)

// recoverStaleAfter is the heartbeat age Recover treats as a dead lease.
// It matches the lease TTL: a run whose lease expired is stale by
// definition, and a shorter window would race the live heartbeat.
const recoverStaleAfter = stores.LeaseTTL

// Recover reclaims runs whose lease expired and re-drives each from the
// last persisted turn. Completed journal calls replay their recorded
// result, reserved ones re-execute with their pinned key, and calls that
// never started execute normally. It is idempotent: of concurrent
// reapers exactly one reclaims a run, the rest skip it.
//
// The caller carries the harness principal the session log scopes its
// appends with; the reaper is exempt from ownership checks, not from the
// principal seam.
//
// Each run re-drives through its flow's recovery backend, chosen in
// order: the explicit WithRecoveryRuntime registration first, then the
// native runtime derived from a resolved native definition. A foreign or
// unknown flow without an explicit registration cannot be re-run
// headlessly; it finishes Failed with Uncertain and gohan.run.abandoned
// records the abandonment. The session stays consistent for the next Send.
//
// The passes stay independent: a candidate's failure joins the result
// instead of ending the sweep, a discovery failure does not stop the
// later passes while the context is usable, and no new candidate starts
// once ctx is done — the context error returns together with the earlier
// failures.
func (s *Stack) Recover(ctx context.Context, limit int) error {
	if s.stores.Runs == nil {
		return errRecoverStoresRequired
	}
	if limit < 1 {
		limit = 1
	}
	var errs []error
	if err := s.recoverPreempted(ctx, limit); err != nil {
		errs = append(errs, err)
	}
	stale, err := s.stores.Runs.Stale(ctx, recoverStaleAfter, limit)
	if err != nil {
		errs = append(errs, fmt.Errorf("recover run: %w", err))
	}
	for _, run := range orderTreeRootsFirst(stale) {
		if ctx.Err() != nil {
			break
		}
		if s.stores.Checkpoints == nil && run.State == stores.Resuming {
			continue
		}
		if err := s.recoverRun(ctx, run); err != nil {
			errs = append(errs, err)
		}
	}
	// The sweep runs even when Stale returned no rows: cleanup records
	// outlive a run's stale listing, and zero reclaims still leave
	// resources to close.
	if ctx.Err() == nil && s.sandboxHandles != nil {
		if err := s.sandboxHandles.Sweep(ctx, limit); err != nil {
			errs = append(errs, fmt.Errorf("sandbox sweep: %w", err))
		}
	}
	if ctx.Err() == nil {
		if err := s.recoverConsumed(ctx, limit); err != nil {
			errs = append(errs, err)
		}
	}
	if ctx.Err() != nil {
		errs = append(errs, ctx.Err())
	}
	return errors.Join(errs...)
}

// recoverConsumed re-drives checkpoints whose token was consumed while the
// run is still Suspended — the crash interval between a client decision and
// the token-fenced resume lease. Exactly one driver wins the Resuming
// transition; a
// Finished run is never re-executed. A checkpoint store without the lister
// leaves this window to the stale pass, which covers only runs already
// marked Resuming.
func (s *Stack) recoverConsumed(ctx context.Context, limit int) error {
	if s.stores.Checkpoints == nil {
		return nil
	}
	rl, ok := s.stores.Checkpoints.(stores.ResumeReadyLister)
	if !ok {
		return nil
	}
	ready, err := rl.ResumeReady(ctx, limit)
	if err != nil {
		return fmt.Errorf("recover run: %w", err)
	}
	var errs []error
	for _, cp := range ready {
		// The lease decides, not the reason: a live client holds it and
		// wins the Resuming transition; a dead client left the run
		// suspended with a consumed token, which recovery completes.
		if ctx.Err() != nil {
			break
		}
		if err := s.recoverConsumedRun(ctx, cp); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Stack) recoverConsumedRun(ctx context.Context, cp stores.Checkpoint) error {
	run, ok, err := s.runByID(ctx, cp.RunID)
	if err != nil {
		return fmt.Errorf("recover run %s: %w", cp.RunID, err)
	}
	if !ok || run.State != stores.Suspended {
		return nil
	}
	if s.shuttingDown() {
		return types.ErrShuttingDown
	}
	cr, ok := s.stores.Runs.(stores.CheckpointRuns)
	if !ok {
		// The token-fenced lease is unsupported: recovery skips the
		// automatic consumed path and the stale pass owns the run.
		return nil
	}
	unlock, err := s.recoveryLock(ctx, run.Flow)
	if err != nil {
		return nil
	}
	defer unlock()
	// Control is read under the session gate before the lease is minted:
	// a session under human control keeps its consumed checkpoint for a
	// human resume, and a takeover racing this admission serializes on the
	// same gate.
	gate := s.sessionGate(run.SessionID)
	gate.Lock()
	if reader, ok := s.stores.SessionLog.(SessionControlReader); ok {
		ctrl, cerr := reader.Control(ctx, run.SessionID)
		if (errors.Is(cerr, types.ErrSessionForbidden) || errors.Is(cerr, types.ErrNoPrincipal)) && (cp.Originator.Tenant != "" || cp.Originator.Subject != "") {
			ctrl, cerr = reader.Control(types.WithPrincipal(ctx, cp.Originator), run.SessionID)
		}
		if cerr != nil {
			gate.Unlock()
			return fmt.Errorf("recover run %s: read control: %w", run.RunID, cerr)
		}
		if ctrl == stores.ControlHuman {
			gate.Unlock()
			return nil
		}
	}
	// Admission atomically rechecks shutdown and registers the run, so a
	// drain either refuses before the lease or cancels this admission.
	pre := NewPreemptor()
	if berr := s.beginRun(run.RunID, pre); berr != nil {
		gate.Unlock()
		return berr
	}
	defer s.endRun(run.RunID, pre)
	// The discovery record's own token fences the acquisition: a newer
	// suspension that landed between discovery and the lease makes the
	// store refuse, and an obsolete token never replaces it.
	lease, err := cr.ResumingCheckpoint(ctx, cp.RunID, cp.Token, stores.LeaseTTL)
	if err != nil {
		gate.Unlock()
		if recoveryContention(err) {
			// A racing driver won the run, or a newer suspension replaced
			// this token: driven exactly once either way.
			return nil
		}
		return s.recoverStepFailed(ctx, opResumeLease, run, err)
	}
	gate.Unlock()
	run.State = stores.Resuming
	return s.redriveRecovered(ctx, lease, run, pre)
}

// orderTreeRootsFirst lists depth-zero runs before their children, so a
// tree replays over its reclaimed root (identity.nested-spans-and-recovery).
func orderTreeRootsFirst(runs []stores.Run) []stores.Run {
	roots := make([]stores.Run, 0, len(runs))
	children := make([]stores.Run, 0, len(runs))
	for _, r := range runs {
		if r.Depth == 0 {
			roots = append(roots, r)
		} else {
			children = append(children, r)
		}
	}
	return append(roots, children...)
}

// recoveryContention reports the store refusals a concurrent client or
// reaper legitimately produces: the run moved on while this pass raced
// it, and recovery leaves it to the winner.
func recoveryContention(err error) bool {
	return errors.Is(err, types.ErrRunActive) ||
		errors.Is(err, types.ErrRunNotActive) ||
		errors.Is(err, types.ErrTokenMismatch) ||
		errors.Is(err, types.ErrTokenConsumed) ||
		errors.Is(err, types.ErrTokenExpired) ||
		errors.Is(err, types.ErrVersionConflict)
}

// recoveryBackend picks the runtime Recover re-drives the flow with: an
// explicit registration wins, a resolved native definition derives the
// native runtime, and a foreign or unknown flow without an explicit
// registration has none.
func (s *Stack) recoveryBackend(flow string) (runtime.Runtime, bool) {
	if rt, ok := s.recovery[flow]; ok && rt != nil {
		return rt, true
	}
	if _, ok := s.resolvedForeign(flow); ok {
		return nil, false
	}
	if _, ok := s.resolvedNative(flow); ok {
		return runtime.NewNative(), true
	}
	return nil, false
}

// recoveryGate serializes re-drives that share an explicit recovery
// runtime for one flow. Acquisition honors the caller's context so a
// sweep canceled while another drive holds the flow never claims a run.
type recoveryGate struct {
	slot chan struct{}
}

func newRecoveryGate() *recoveryGate {
	g := &recoveryGate{slot: make(chan struct{}, 1)}
	g.slot <- struct{}{}
	return g
}

func (g *recoveryGate) acquire(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-g.slot:
		return func() { g.slot <- struct{}{} }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// recoveryLock serializes re-drives that share an explicit
// WithRecoveryRuntime registration for flow. Without an explicit
// registration recovery derives a fresh native runtime per drive, so
// nothing is shared. Acquisition waits on the caller's context. The
// returned function releases the lock.
func (s *Stack) recoveryLock(ctx context.Context, flow string) (func(), error) {
	if rt, ok := s.recovery[flow]; !ok || rt == nil {
		return func() {}, nil
	}
	s.recoveryMuGuard.Lock()
	if s.recoveryGates == nil {
		s.recoveryGates = make(map[string]*recoveryGate)
	}
	gate, ok := s.recoveryGates[flow]
	if !ok {
		gate = newRecoveryGate()
		s.recoveryGates[flow] = gate
	}
	s.recoveryMuGuard.Unlock()
	return gate.acquire(ctx)
}

// recoverStepFailed counts and returns one reclaim or resume-lease
// refusal the expected contention set cannot explain: the count lands
// once, the cause stays wrapped for the joined sweep result.
func (s *Stack) recoverStepFailed(ctx context.Context, op string, run stores.Run, cause error) error {
	countRecoveryFailed(ctx, s.telemetry, run, op)
	return fmt.Errorf("recover run %s: %s: %w", run.RunID, op, cause)
}

func (s *Stack) recoverRun(ctx context.Context, run stores.Run) error {
	if s.shuttingDown() {
		return types.ErrShuttingDown
	}
	unlock, err := s.recoveryLock(ctx, run.Flow)
	if err != nil {
		return nil
	}
	defer unlock()
	pre := NewPreemptor()
	if berr := s.beginRun(run.RunID, pre); berr != nil {
		return berr
	}
	defer s.endRun(run.RunID, pre)
	lease, err := s.stores.Runs.Reclaim(ctx, run, stores.LeaseTTL)
	if err != nil {
		if recoveryContention(err) {
			// Another reaper won the reclaim or the lease came back live:
			// both leave the run driven exactly once.
			return nil
		}
		return s.recoverStepFailed(ctx, opReclaim, run, err)
	}
	return s.redriveRecovered(ctx, lease, run, pre)
}

// redriveRecovered replays a reclaimed or consumed run through its
// recovery backend and drives it. A flow without a backend or a state the
// checkpoint cannot replay is abandoned; an unresolved recovery authority
// abandons the run with its cause. The caller holds the flow's recovery
// lock across the drive.
func (s *Stack) redriveRecovered(ctx context.Context, lease stores.Lease, run stores.Run, pre *Preemptor) error {
	rt, ok := s.recoveryBackend(run.Flow)
	if !ok {
		return s.abandonRun(ctx, lease, run)
	}
	st, cp, env, in, err := s.replayState(ctx, run, rt)
	if err != nil {
		return s.abandonRun(ctx, lease, run)
	}
	rctx, cctx, p, err := s.recoveryContext(ctx, run, st, cp)
	if err != nil {
		return s.abandonWith(ctx, lease, run, err)
	}
	return s.driveRecovered(rctx, cctx, lease, run, rt, st, cp, env, in, p, pre)
}

// reconcileJournalUnknowns reconciles every Unknown journal entry the
// session still holds before a resumed or recovered drive replays its
// state: one Reconcile call per entry, with the arguments and result the
// journal reserved. A settled entry's result is written into the state's
// durable batch record; an entry Verify cannot settle keeps its key in
// the returned uncertainty set. A journal enumeration error or an
// unbound audit log is returned with the entry left Unknown; every other
// Reconcile error leaves the entry Unknown and only its key uncertain.
func reconcileJournalUnknowns(ctx context.Context, sessionID string, j stores.Journal, v types.Verifier, st *runtime.State) ([]types.CallKey, error) {
	entries, err := j.Unknown(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("enumerate unknown journal entries: %w", err)
	}
	_, uncertain, err := reconcileEntries(ctx, sessionID, v, entries, st)
	return uncertain, err
}

// resumeDecided reports whether the recorded resume input carries an
// actual decision for the receipts: a plain or empty continuation has no
// approver to receipt, whether it was consumed or not.
func resumeDecided(in stores.ResumeInput) bool {
	return in.Approver != nil || len(in.Args) > 0 || len(in.Data) > 0 || in.Reason != ""
}

// driveRecovered re-drives one recovered run through the shared lifecycle:
// the lifecycle holds the lease, owns the heartbeat, suspension
// persistence, terminal store transitions and failure cleanup. When the
// drive ends and the run is still Running or Resuming, nothing recorded a
// terminal transition — the run is closed as failed instead of silently
// left open.
func (s *Stack) driveRecovered(ctx context.Context, childCtx context.Context, lease stores.Lease, run stores.Run, rt runtime.Runtime, st runtime.State, cp *stores.Checkpoint, env *checkpointEnvelope, in stores.ResumeInput, p types.Principal, pre *Preemptor) error {
	if s.stores.Checkpoints == nil {
		// The re-drive can reach another suspension; without the
		// checkpoint store it cannot park the run again.
		return s.abandonWith(ctx, lease, run, fmt.Errorf("recover run %s: no checkpoint store to suspend through", run.RunID))
	}
	if cp != nil {
		ctx = withResumeSettlement(ctx, *cp)
	}
	// An approval delivered between the token consume and the resume
	// lease never passed the resume path that records its receipts. Record
	// them before the gate is wired, or the re-drive asks again for a call
	// the approver already granted.
	if cp != nil && in.Verdict == stores.VerdictApprove && resumeDecided(in) {
		if err := s.recoveryReceipts(ctx, cp, in, run, &st, rt); err != nil {
			return s.abandonWith(ctx, lease, run, err)
		}
	}
	// A chained suspension routes the recorded decision to the child flow
	// instead of replaying it against the parent state, the way live
	// resume does: the child's outcome settles the parent's pending call,
	// and a child re-suspension re-suspends the parent with the child's
	// new token. Any other failure abandons the run closed.
	var chainSig *types.SuspendError
	var chainLedger *chains.LimitsState
	spendCost, spendTokens := recoveredRunSpend(run, env)
	if cp != nil && cp.Child != "" {
		// A chained decision resumes the child attached to the parent's
		// tally: the child branches this ledger, sees the upstream total
		// at its admission and settlement, and its spend reaches this
		// tree once.
		if cfg, ok := s.resolvedNative(run.Flow); ok {
			chainLedger = chains.NewLimitsStateSeeded(spendCost, chains.WithCostTelemetry(s.telemetry), chains.WithSeedTokens(spendTokens))
			if env != nil && env.Budget != nil {
				childCtx = types.WithRunBudget(childCtx, types.RunBudget(*env.Budget))
				if env.Budget.WallClock > 0 {
					chainLedger.InheritWall(env.Budget.WallClock, time.Now())
				}
			}
			childCtx = chains.WithLimitsState(childCtx, chainLedger)
			childCtx = chains.WithRunLimits(childCtx, cfg.limits)
		}
		sig, cerr := s.recoverChainedDecision(ctx, childCtx, run, &st, cp, env, in, lease)
		if cerr != nil {
			return s.abandonWith(ctx, lease, run, fmt.Errorf("recover run %s: %w", run.RunID, cerr))
		}
		chainSig = sig
	}
	var unresolved []types.CallKey
	if s.verifier != nil && s.stores.Journal != nil && run.SessionID != "" {
		var rerr error
		unresolved, rerr = reconcileJournalUnknowns(ctx, run.SessionID, s.stores.Journal, s.verifier, &st)
		if rerr != nil {
			return s.abandonWith(ctx, lease, run, fmt.Errorf("recover run %s: %w", run.RunID, rerr))
		}
	}
	opts := []LifecycleOption{
		WithLifecycleRuns(s.stores.Runs, lease),
		WithLifecycleResumeState(st),
		WithLifecycleSession(run.SessionID),
		WithLifecycleFlow(run.Flow),
		WithLifecycleTelemetry(s.telemetry),
		WithLifecycleSandboxHandles(s.sandboxHandles),
	}
	if s.tenant.Residency != "" {
		opts = append(opts, WithLifecycleResidency(s.tenant.Residency))
	}
	if run.NoticeEndpoint != "" {
		opts = append(opts, WithLifecycleNoticeEndpoint(run.NoticeEndpoint))
	}
	// A primary recovered run closes like a live one: consolidation,
	// terminal evaluation over the session history and the session index.
	// A shadow run keeps the live guard's restrictions: none of the three.
	if run.Mode != types.Shadow {
		if s.consolidator != nil {
			opts = append(opts, WithLifecycleConsolidation(s.consolidation(run.Flow), s.stores.Audit))
		}
		if s.evaluator != nil {
			opts = append(opts, WithLifecycleEvaluation(s.evaluator, s.evalHistoryLoader(run.SessionID)))
		}
		if idx, ok := s.stores.SessionLog.(stores.SessionIndex); ok {
			opts = append(opts, WithLifecycleSessions(idx))
			ctx = withSessionGate(ctx, s.sessionGate(run.SessionID))
		}
	}
	// The restore runs before any tool executes, so it cannot race a tool
	// call. A refused restore abandons the run instead of re-driving it
	// against a workspace state the checkpoint does not match.
	if err := s.restoreWorkspace(ctx, run.SessionID, cp); err != nil {
		return s.abandonWith(ctx, lease, run, err)
	}
	if p.Subject != "" || p.Tenant != "" || len(p.Scopes) > 0 {
		opts = append(opts, WithLifecycleOriginator(p))
	}
	if s.approvalPolicy != nil {
		opts = append(opts, WithLifecycleApprovalPolicy(s.approvalPolicy))
	}
	if s.verifier != nil && s.stores.Journal != nil {
		opts = append(opts, WithLifecycleVerify(s.verifier), WithLifecycleJournal(s.stores.Journal))
		if len(unresolved) > 0 {
			opts = append(opts, WithLifecycleUncertain(func(runtime.State) []types.CallKey {
				return append([]types.CallKey(nil), unresolved...)
			}))
		}
	}
	if app := s.recoveryAppender(run); app != nil {
		opts = append(opts, WithLifecycleAppender(app))
	}
	if redaction := s.flowRedactionBundle(run.Flow); redaction.redactor != nil {
		opts = append(opts, WithLifecycleRedaction(redaction.redactor, redaction.policy, redaction.maps, run.SessionID))
	}
	lc := NewLifecycle(opts...)
	// A registered native flow re-drives through the governed path built
	// from its resolved configuration: a fresh runtime, the batch gate
	// and reservation seam, and a ledger seeded from what the run record
	// reports as spent. The re-drive can suspend again through the same
	// effects a live run uses.
	ag := runtime.AgentRun{Save: s.stores.Checkpoints.Put}
	if len(st.Pending) > 0 {
		ctx = withPendingReplay(ctx)
	}
	var driveErr error
	if _, ok := types.RunInfoFrom(ctx); !ok {
		// Mirrors replayState: the completion writes record as the
		// originator, so their redaction map joins the session's map
		// instead of a zero-tenant one.
		ctx = types.WithPrincipal(ctx, p)
		ctx = types.WithRunInfo(ctx, types.RunInfo{SessionID: run.SessionID, RunID: run.RunID, Flow: run.Flow, Principal: p})
	}
	if _, ok := s.resolvedForeign(run.Flow); ok {
		// A registered foreign flow re-drives through the same governed
		// wiring a live run got: the context, the runtime and the ledger
		// foreignAgentRun returns stay the one ledger the run charges,
		// and the returned runtime is the accounting decorator.
		var hist stores.History
		if s.stores.SessionLog != nil {
			if h, err := s.stores.SessionLog.Load(ctx, run.SessionID); err == nil {
				hist = h
			}
		}
		if st.Foreign != nil {
			ctx = withForeignProgress(ctx, st.Foreign)
		}
		fctx, frt, fag, fled, ferr := s.foreignAgentRun(ctx, run.SessionID, run.Flow, hist, spendCost, spendTokens, nil)
		if ferr != nil {
			return s.abandonWith(ctx, lease, run, fmt.Errorf("recover run %s: %w", run.RunID, ferr))
		}
		ctx = fctx
		fag.Save = s.stores.Checkpoints.Put
		ag, rt = fag, frt
		opts = append(opts, WithLifecycleLedger(fled))
		if env != nil {
			fled.RestoreWarnings(env.TokenWarnings)
		}
		lc = NewLifecycle(opts...)
	} else if cfg, ok := s.resolvedNative(run.Flow); ok {
		// A registered native flow re-drives through the governed path built
		// from its resolved configuration: a fresh runtime, the batch gate
		// and reservation seam, and a ledger seeded from what the run record
		// reports as spent. The re-drive can suspend again through the same
		// effects a live run uses.
		ledger := chainLedger
		if ledger == nil {
			ledger = chains.NewLimitsStateSeeded(spendCost, chains.WithCostTelemetry(s.telemetry), chains.WithSeedTokens(spendTokens))
		}
		if env != nil && env.Budget != nil {
			// The checkpointed budget survives recovery: the re-drive
			// continues under the wall clock its parent still granted,
			// the way Resume re-issues it, and the ledger carries the cap
			// in place so the tally the chain charged survives.
			ctx = types.WithRunBudget(ctx, types.RunBudget(*env.Budget))
			if env.Budget.WallClock > 0 {
				ledger.InheritWall(env.Budget.WallClock, time.Now())
			}
		}
		ctx = chains.WithLimitsState(ctx, ledger)
		ctx = chains.WithRunLimits(ctx, cfg.limits)
		if env != nil {
			ledger.RestoreWarnings(env.TokenWarnings)
		}
		var hist stores.History
		if s.stores.SessionLog != nil {
			if h, err := s.stores.SessionLog.Load(ctx, run.SessionID); err == nil {
				hist = h
			}
		}
		prctx, blocks, perr := s.resolvePrompt(ctx, cfg, run.SessionID)
		if perr != nil {
			return s.abandonWith(ctx, lease, run, fmt.Errorf("recover run %s: %w", run.RunID, perr))
		}
		ctx = prctx
		tc := s.nativeTurnConfig(cfg)
		if blocks != nil {
			tc.instruction = blocks
		}
		if p := progressStateOf(tc); p != nil {
			if progress := selectProgress(run, progressSnapshot(env)); progress != nil {
				p.loaded = true
				p.turn = progress.Turn
				p.admitted = recordedIDs(progress.AdmittedCalls)
			} else if asstIdx, calls, settled := latestNativeBatch(hist, run.RunID); asstIdx >= 0 {
				p.loaded = true
				p.turn = max(run.Turn, st.Turn)
				p.admitted = nativeAdmittedHistoryIDs(hist, run.RunID, asstIdx, calls, settled)
			}
		}
		ctx = withNativeProgress(ctx, &tc)
		tc.gate = nativeBatchGate(cfg, hist)
		tc.reserve = restoringReserve(ledger, cfg.limits)
		native := nativeAgentRun(tc, cfg, hist)
		native.Save = s.stores.Checkpoints.Put
		ag = native
		rt = runtime.NewNative()
		opts = append(opts, WithLifecycleLedger(ledger))
		lc = NewLifecycle(opts...)
	}
	// An explicit registration outranks the runtime the branch derived:
	// the replay decoded the checkpoint with it, so the drive steps
	// through the same backend.
	if reg, ok := s.recoveryBackend(run.Flow); ok {
		rt = reg
	}
	var uncertain []types.CallKey
	// The child's re-suspension must surface through the lifecycle before
	// the runtime's own first step, so the parent parks with the child's
	// new token through the normal suspension persistence.
	if chainSig != nil {
		rt = &chainSuspendRuntime{Runtime: rt, sig: chainSig}
	}
	rt = pre.Runtime(rt)
	// The tail read carries one bounded completion context; every
	// completion write in recordRecovered carries its own fresh bound, so
	// a drive that outlives one bound still records its tail and exactly
	// one terminal boundary for the next attaching client.
	tailCtx, cancelTail := context.WithTimeout(context.WithoutCancel(ctx), recoveredEventBound)
	tail, terr := eventLogTail(tailCtx, s.stores.EventLog, run.RunID)
	cancelTail()
	if terr != nil {
		return s.abandonWith(ctx, lease, run, fmt.Errorf("recover run %s: %w", run.RunID, terr))
	}
	var gbBoundary bool
	for ev, err := range DriveLifecycle(ctx, lc, rt, ag) {
		if err != nil {
			var gb *types.GuardBlockedError
			if errors.As(err, &gb) {
				// A guard block ends the run at its own boundary, the
				// way the live relay records it.
				if gerr := s.recordRecovered(ctx, run, types.GuardBlocked{Stage: gb.Stage, Reason: gb.Reason}); gerr == nil {
					if serr := s.recordRecovered(ctx, run, types.Done{Reason: types.StopGuardBlocked}); serr == nil {
						gbBoundary = true
					}
				}
			}
			driveErr = fmt.Errorf("recover run %s: %w", run.RunID, err)
			break
		}
		payload, child := splitChildEvent(ev, run.RunID)
		if rerr := s.recordRecoveredEvent(ctx, run, payload, child); rerr != nil {
			driveErr = fmt.Errorf("recover run %s: %w", run.RunID, rerr)
			break
		}
		tail++
		if d, ok := payload.(types.Done); ok && len(d.Uncertain) > 0 {
			uncertain = d.Uncertain
		}
	}
	if driveErr != nil && !gbBoundary {
		// The drive failure already fails Recover; the boundary write
		// reports its own loss here once instead of vanishing.
		if terr := s.recordRecoveredTerminal(ctx, run, tail, driveErr); terr != nil {
			slog.WarnContext(ctx, "recovered terminal boundary write failed", "run", run.RunID, "err", terr)
		}
	}
	state, terminal, verr := s.terminalRun(ctx, run.RunID)
	if verr != nil {
		verr = fmt.Errorf("recover run %s: verify terminal state: %w", run.RunID, verr)
		if driveErr != nil {
			return errors.Join(driveErr, verr)
		}
		return verr
	}
	if !terminal {
		if driveErr != nil {
			return s.abandonWith(ctx, lc.lease, run, driveErr)
		}
		return s.abandonRun(ctx, lc.lease, run)
	}
	if driveErr == nil && len(uncertain) > 0 {
		return &types.UncertainOutcomeError{Uncertain: uncertain}
	}
	if state == stores.Finished {
		countRecovered(ctx, s.telemetry, run)
	}
	return driveErr
}

// recoveredEventBound bounds one completion write of a recovered drive.
var recoveredEventBound = 30 * time.Second

// recordRecovered appends one recovered event to the run's log.
func (s *Stack) recordRecovered(ctx context.Context, run stores.Run, ev types.Event) error {
	return s.recordRecoveredEvent(ctx, run, ev, nil)
}

// recordRecoveredEvent appends one recovered event with live execution's
// redacted record-before-delivery semantics; a nested run's identity rides
// the stored meta so recovered logs match live attribution.
func (s *Stack) recordRecoveredEvent(ctx context.Context, run stores.Run, ev types.Event, child *types.EventMeta) error {
	if s.stores.EventLog == nil {
		return nil
	}
	// Completion writes ignore the reaper's cancellation but stay bounded:
	// a cancelled reaper still leaves the recovered tail and its terminal
	// boundary durable for the next attaching client.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recoveredEventBound)
	defer cancel()
	red, pol := s.flowRedaction(run.Flow)
	stored, err := redactEventWith(ctx, ev, red, pol, s.stores.RedactionMaps)
	if err != nil {
		return fmt.Errorf("redact event: %w", err)
	}
	meta := types.EventMeta{RunID: run.RunID}
	if child != nil {
		meta.RootRunID = child.RootRunID
		meta.ParentRunID = child.ParentRunID
		meta.ChildRunID = child.RunID
		meta.Depth = child.Depth
		if child.Flow != "" {
			meta.Flow = child.Flow
		}
	}
	if err := s.stores.EventLog.Append(ctx, run.RunID, stores.Event{Payload: stored, Meta: meta}); err != nil {
		return fmt.Errorf("record event: %w", err)
	}
	return nil
}

// recordRecoveredTerminal appends the terminal failure record a failed
// recovered drive leaves behind; the run keeps the store's own terminal
// transition.
func (s *Stack) recordRecoveredTerminal(ctx context.Context, run stores.Run, tail int64, cause error) error {
	te := types.TerminalFailure(cause, run.RunID, tail+2)
	return s.recordRecovered(ctx, run, te)
}

// eventLogTail reports the highest sequence the run's log holds. The port
// has no tail read, so it probes the log's monotone read cursor — Read is
// empty exactly past the last sequence — and bisects instead of replaying
// the whole history per recovered run.
func eventLogTail(ctx context.Context, log stores.EventLog, runID string) (int64, error) {
	if log == nil {
		return 0, nil
	}
	holds := func(after int64) (bool, error) {
		for _, err := range log.Read(ctx, runID, after) {
			if err != nil {
				return false, fmt.Errorf("read event log tail: %w", err)
			}
			return true, nil
		}
		return false, nil
	}
	more, err := holds(0)
	if err != nil {
		return 0, err
	}
	if !more {
		return 0, nil
	}
	hi := int64(1)
	for {
		more, err = holds(hi)
		if err != nil {
			return 0, err
		}
		if !more {
			break
		}
		if hi > math.MaxInt64/2 {
			return 0, fmt.Errorf("read event log tail: sequence overflow past %d", hi)
		}
		hi *= 2
	}
	lo := hi / 2
	for lo+1 < hi {
		mid := lo + (hi-lo)/2
		more, err = holds(mid)
		if err != nil {
			return 0, err
		}
		if more {
			lo = mid
			continue
		}
		hi = mid
	}
	return hi, nil
}

// flowRedaction returns the redaction seam the flow's resolved
// configuration carries; flows without one skip redaction.
func (s *Stack) flowRedaction(flow string) (types.Redactor, types.RedactionPolicy) {
	if cfg, ok := s.resolvedNative(flow); ok {
		return cfg.redactor, cfg.redactionPolicy
	}
	return nil, types.RedactionPolicy{}
}

// flowRedactionBundle binds the flow's resolved redaction seam to the
// stack's effective map store.
func (s *Stack) flowRedactionBundle(flow string) redactionBundle {
	redactor, policy := s.flowRedaction(flow)
	return redactionBundle{redactor: redactor, policy: policy, maps: s.stores.RedactionMaps}
}

// terminalRun reports the run's stored state when the store can answer it.
// A store without a by-id reader cannot verify the transition; the
// lifecycle's own ordering is trusted.
func (s *Stack) terminalRun(ctx context.Context, runID string) (stores.RunState, bool, error) {
	run, ok, err := s.runByID(ctx, runID)
	if err != nil {
		return 0, false, err
	}
	if !ok {
		return 0, true, nil
	}
	switch run.State {
	case stores.Finished, stores.Failed, stores.Suspended:
		return run.State, true, nil
	}
	return run.State, false, nil
}

func (s *Stack) runByID(ctx context.Context, runID string) (stores.Run, bool, error) {
	rf, ok := s.stores.Runs.(runFinder)
	if !ok {
		return stores.Run{}, false, nil
	}
	run, err := rf.ByID(ctx, runID)
	if err != nil {
		if errors.Is(err, stores.ErrRunNotFound) {
			return stores.Run{}, false, nil
		}
		return stores.Run{}, false, err
	}
	return run, true, nil
}

type runFinder interface {
	ByID(ctx context.Context, runID string) (stores.Run, error)
}

// recoveryReceipts records the receipts an approval delivered straight to
// the checkpoint store earned: the resume Send records them after the
// consume, and a crash in that interval leaves the gate with no grant to
// consult. A HumanApproval envelope carries the approval-controlled calls
// with their recorded votes; a batch ask carries them as the state's
// pending calls, and the delivered approver is the vote. Recovery carries
// no scope context, so every receipt it records is explicitly unscoped:
// the resume Send owns the scoped receipt, and a scoped approval's
// authority lives in the grant store rather than in the receipt.
func (s *Stack) recoveryReceipts(ctx context.Context, cp *stores.Checkpoint, in stores.ResumeInput, run stores.Run, st *runtime.State, rt runtime.Runtime) error {
	if s.stores.SessionLog == nil || len(cp.Data) == 0 {
		return nil
	}
	env, _, err := decodeCheckpoint(*cp, rt, run.Flow)
	if err != nil {
		return fmt.Errorf("recover run %s: %w", run.RunID, err)
	}
	var rcpts []approvalReceipt
	switch {
	case len(env.Approvals) > 0:
		if in.Approver != nil {
			for i := range env.Approvals {
				if !approverRecorded(env.Approvals[i], *in.Approver) {
					env.Approvals[i].ApprovedBy = append(slices.Clone(env.Approvals[i].ApprovedBy), *in.Approver)
				}
			}
		}
		for _, ap := range env.Approvals {
			if len(ap.ApprovedBy) == 0 {
				continue
			}
			rcpts = append(rcpts, approvalReceipt{
				RunID:      run.RunID,
				Generation: env.Generation,
				CallID:     ap.Call.ID,
				Tool:       ap.Call.Name,
				Args:       slices.Clone(ap.Call.Args),
				Approvers:  slices.Clone(ap.ApprovedBy),
				Scoped:     false,
			})
		}
	case cp.Reason == types.AwaitingBatch:
		var apps []types.Principal
		if in.Approver != nil {
			apps = []types.Principal{*in.Approver}
		}
		for _, call := range env.State.Pending {
			rcpts = append(rcpts, approvalReceipt{
				RunID:      run.RunID,
				Generation: env.Generation,
				CallID:     call.ID,
				Tool:       call.Name,
				Args:       slices.Clone(call.Args),
				Approvers:  slices.Clone(apps),
				Scoped:     false,
			})
		}
	default:
		return nil
	}
	if len(rcpts) == 0 {
		return nil
	}
	h, err := s.stores.SessionLog.Load(ctx, cp.SessionID)
	if err != nil {
		return fmt.Errorf("recover run %s: %w", run.RunID, err)
	}
	ver, err := appendReceiptMessages(ctx, s.stores.SessionLog, cp.SessionID, h, rcpts)
	if err != nil {
		return fmt.Errorf("recover run %s: %w", run.RunID, err)
	}
	if ver != h.Version {
		st.HistoryVersion = ver
	}
	return nil
}

func (s *Stack) recoveryAppender(run stores.Run) HistoryAppender {
	if s.stores.SessionLog == nil {
		return nil
	}
	return s.flowRedactionBundle(run.Flow).appender(s.stores.SessionLog, run.SessionID)
}

// replayState reconstructs the state a crash left behind: a Resuming run
// continues from its checkpoint with the pending resume input applied, a
// Running one re-enters the step whose pending calls the session log
// already carries.
func (s *Stack) replayState(ctx context.Context, run stores.Run, rt runtime.Runtime) (runtime.State, *stores.Checkpoint, *checkpointEnvelope, stores.ResumeInput, error) {
	var st runtime.State
	if run.State == stores.Resuming {
		if s.stores.Checkpoints == nil {
			return st, nil, nil, stores.ResumeInput{}, fmt.Errorf("recover run: no checkpoint store: %w", types.ErrCheckpointIncompatible)
		}
		cp, in, err := s.stores.Checkpoints.PendingInput(ctx, run.RunID)
		if err != nil {
			return st, nil, nil, in, fmt.Errorf("recover run: %w", err)
		}
		var env *checkpointEnvelope
		if len(cp.Data) > 0 {
			decodedEnv, decoded, derr := decodeCheckpoint(cp, rt, run.Flow)
			if derr != nil {
				return st, nil, nil, in, fmt.Errorf("recover run: %w", derr)
			}
			st = decoded
			env = &decodedEnv
		}
		// The run continues as the originator before any history append
		// touches the session.
		ctx = withResumeSettlement(ctx, cp)
		ctx = WithPrincipal(ctx, cp.Originator)
		if info, ok := types.RunInfoFrom(ctx); ok {
			info.Principal = cp.Originator
			info.SessionID = cp.SessionID
			ctx = types.WithRunInfo(ctx, info)
		}
		// A chained checkpoint forwards its decision to the child flow
		// that owns the ask: replaying it here would settle the parent's
		// pending call from the raw delivery instead of the child's
		// outcome. The decoded state and the recorded input stay
		// untouched for the routing helper in driveRecovered.
		if cp.Child == "" {
			// A suspension checkpoint can carry a history version older
			// than what the session log holds by then, so the replayed
			// decision appends after the session head the way live resume
			// does. Without the reconciliation a stale expected version
			// refuses the append and the run is abandoned with its
			// recorded decision undelivered.
			settled := false
			var hist stores.History
			hasHistory := false
			var settledResults map[string]types.ToolResult
			if s.stores.SessionLog != nil {
				if h, herr := s.stores.SessionLog.Load(ctx, cp.SessionID); herr == nil {
					hist = h
					hasHistory = true
					if h.Version > st.HistoryVersion {
						st.HistoryVersion = h.Version
					}
					if results := scopedResumeResults(h, cp, st.Pending); len(results) > 0 {
						if rerr := advanceSettledResume(&st, results); rerr != nil {
							return st, nil, env, in, fmt.Errorf("recover run: %w", rerr)
						}
						settled = true
						settledResults = results
					}
				}
			}
			// A Resuming run consumed its token before the lease, so the
			// recorded input replays even when it is an empty Continue(),
			// which applies nothing. Settlement already present in the
			// session history is advanced in place instead of appended
			// again.
			if !settled {
				if aerr := applyResume(ctx, s.stores.SessionLog, cp.SessionID, &st, in, s.flowRedactionBundle(run.Flow)); aerr != nil {
					return st, nil, env, in, fmt.Errorf("recover run: %w", aerr)
				}
			} else if hasHistory {
				if _, ok := s.resolvedNative(run.Flow); ok {
					if rerr := reconstructNativeHistory(run, &st, hist, settledResults); rerr != nil {
						return st, nil, env, in, fmt.Errorf("recover run: %w", rerr)
					}
				}
			}
			// The consume that stranded the run is the decision the resume
			// lease never delivered: without the ready mark the replayed ask
			// suspends again instead of executing the call the approval paid
			// for. Only a decided input releases the ask — the zero verdict is
			// an approval, so an undecided wake must re-suspend instead of
			// approving by omission.
			if !settled && cp.Reason == types.HumanApproval && in.Verdict == stores.VerdictApprove && resumeDecided(in) {
				if rerr := markAskReady(&st); rerr != nil {
					return st, nil, env, in, fmt.Errorf("recover run: %w", rerr)
				}
			}
		}
		return st, &cp, env, in, nil
	}
	st = runtime.State{
		Turn: run.Turn,
		// The re-drive appends where the crash left the log: the pending
		// calls' results land after whatever the session already carries.
		HistoryVersion: s.sessionVersion(ctx, run.SessionID),
	}
	if _, ok := s.resolvedForeign(run.Flow); ok {
		// A foreign flow keeps its backend inside the runtime, not in
		// native bytes: Backend stays empty and the recovered drive
		// rebuilds admission accounting from the run's admission records.
		st.Pending = run.Pending
		return st, nil, nil, stores.ResumeInput{}, nil
	}
	if _, ok := s.resolvedNative(run.Flow); ok {
		if err := s.reconstructNativeRunning(ctx, run, &st); err != nil {
			return st, nil, nil, stores.ResumeInput{}, fmt.Errorf("recover run: %w", err)
		}
	} else {
		st.Pending = run.Pending
	}
	return st, nil, nil, stores.ResumeInput{}, nil
}

// recoveredRunSpend returns the spend a recovered ledger seeds from: the
// run row's newer durable total when it exceeds the checkpoint capture,
// falling back to the envelope's captured totals when the row lags behind
// it. Spend only grows, so the higher total is the newer durable evidence.
func recoveredRunSpend(run stores.Run, env *checkpointEnvelope) (float64, int64) {
	cost, tokens := run.Cost, run.Tokens
	if env == nil {
		return cost, tokens
	}
	if env.RowCost != nil && *env.RowCost > cost {
		cost = *env.RowCost
	}
	if env.RowTokens != nil && *env.RowTokens > tokens {
		tokens = *env.RowTokens
	}
	return cost, tokens
}

// recoverChainedDecision drives a chained suspension the way live resume
// does: the recorded decision goes to the child flow through its own
// resume, and the parent's pending call settles from the child's outcome.
// A child re-suspension returns as the chain signal without settling the
// parent; any other error fails the run closed. A settlement the session
// log already carries is never appended twice: the drive continues past
// the settled call instead of resuming an already consumed child token.
func (s *Stack) recoverChainedDecision(ctx context.Context, childCtx context.Context, run stores.Run, st *runtime.State, cp *stores.Checkpoint, env *checkpointEnvelope, in stores.ResumeInput, lease stores.Lease) (*types.SuspendError, error) {
	if s.stores.SessionLog == nil {
		return nil, fmt.Errorf("recover run %s: no session log to settle the chained call: %w", run.RunID, types.ErrCheckpointIncompatible)
	}
	ctx = withResumeSettlement(ctx, *cp)
	h, err := s.stores.SessionLog.Load(ctx, cp.SessionID)
	if err != nil {
		return nil, fmt.Errorf("load session history: %w", err)
	}
	if h.Version > st.HistoryVersion {
		st.HistoryVersion = h.Version
	}
	head, err := chainResumeHead(st)
	if err != nil {
		return nil, err
	}
	// The crash landed after the settlement: the child's outcome is
	// durable and the child token is consumed, so resuming it would
	// refuse. Reconcile the known head only: the queue tail and native
	// continuation stay intact for pending replay.
	if results := scopedResumeResults(h, *cp, []types.ToolUse{head}); len(results) > 0 {
		if rerr := advanceSettledResume(st, results); rerr != nil {
			return nil, rerr
		}
		return nil, nil
	}
	cfg, ok := s.resolvedNative(run.Flow)
	if !ok {
		return nil, fmt.Errorf("recover run %s: flow %q carries no native tool table for the chained call %q: %w", run.RunID, run.Flow, head.Name, types.ErrCheckpointIncompatible)
	}
	var target types.Tool
	for _, tl := range cfg.tools {
		if tl.Spec().Name == head.Name {
			target = tl
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("recover run %s: tool %q is not registered on the recovered run: %w", run.RunID, head.Name, types.ErrCheckpointIncompatible)
	}
	sr, ok := target.(subflowResumer)
	if !ok {
		return nil, fmt.Errorf("recover run %s: tool %q cannot resume a child flow: %w", run.RunID, head.Name, types.ErrCheckpointIncompatible)
	}
	if in.Approver != nil {
		childCtx = types.WithApproval(childCtx, types.Approval{Approver: *in.Approver, At: time.Now().UTC()})
		childCtx = withDecisionApprover(childCtx, *in.Approver)
	}
	// The child flow resumes its own run: the recovery context keeps the
	// caller's cancellation, principal and credential lineage but drops
	// the parent's run identity, which the child would refuse a resume
	// for; the child re-establishes its own identity from its checkpoint.
	out, err := sr.ResumeChild(childCtx, cp.Child, in)
	if inner, ok := errors.AsType[*types.SuspendError](err); ok {
		return inner, nil
	}
	if err != nil {
		return nil, err
	}
	res := types.ToolResult{
		Outcome: types.Succeeded,
		Content: []types.Block{types.Text{Text: string(out)}},
	}
	// Pin the child's post-resume spend on the run row before the result
	// becomes durable: once the session log carries the settlement the
	// next recovery skips the child and seeds from this row, so a crash
	// after the append must not restore the stale suspend-time total.
	if ledger, lok := chains.LimitsStateFrom(childCtx); lok {
		progress := selectProgress(run, progressSnapshot(env))
		if serr := recordSettledSpend(ctx, s.stores.Runs, lease, ledger, progress); serr != nil {
			return nil, fmt.Errorf("record settled child spend: %w", serr)
		}
	}
	if aerr := settleChainResult(ctx, s.stores.SessionLog, cp.SessionID, st, head, res, s.flowRedactionBundle(run.Flow)); aerr != nil {
		return nil, aerr
	}
	return nil, nil
}

// latestNativeBatch locates the newest assistant turn marked for runID,
// its tool uses, and the calls whose marked results follow it. asstIdx is
// -1 when the history carries no marked assistant turn for the run.
func latestNativeBatch(h stores.History, runID string) (asstIdx int, calls []types.ToolUse, settled map[string]bool) {
	asstIdx = -1
	for i := len(h.Messages) - 1; i >= 0; i-- {
		msg := h.Messages[i]
		if msg.Role != types.RoleAssistant {
			continue
		}
		if id, ok := runtimeRunFromMessage(msg); !ok || id != runID {
			continue
		}
		asstIdx = i
		for _, b := range msg.Blocks {
			if tu, ok := b.(types.ToolUse); ok {
				calls = append(calls, tu)
			}
		}
		break
	}
	settled = map[string]bool{}
	if asstIdx < 0 {
		return asstIdx, calls, settled
	}
	for _, msg := range h.Messages[asstIdx+1:] {
		if id, ok := runtimeRunFromMessage(msg); !ok || id != runID {
			continue
		}
		for _, b := range msg.Blocks {
			if tr, ok := b.(types.ToolResult); ok && tr.ID != "" {
				settled[tr.ID] = true
			}
		}
	}
	return asstIdx, calls, settled
}

// nativeAdmittedHistoryIDs names the admitted calls the history proves for
// a run whose row records no admitted list: every tool use in a marked
// earlier assistant batch and the latest batch's settled calls, in
// first-seen order. Unresolved calls stay out so they take a fresh slot.
func nativeAdmittedHistoryIDs(h stores.History, runID string, asstIdx int, calls []types.ToolUse, settled map[string]bool) []string {
	seen := map[string]bool{}
	var ids []string
	for i := range asstIdx {
		msg := h.Messages[i]
		if msg.Role != types.RoleAssistant {
			continue
		}
		if id, ok := runtimeRunFromMessage(msg); !ok || id != runID {
			continue
		}
		for _, b := range msg.Blocks {
			if tu, ok := b.(types.ToolUse); ok && !seen[tu.ID] {
				seen[tu.ID] = true
				ids = append(ids, tu.ID)
			}
		}
	}
	for _, call := range calls {
		if settled[call.ID] && !seen[call.ID] {
			seen[call.ID] = true
			ids = append(ids, call.ID)
		}
	}
	return ids
}

// reconstructNativeRunning rebuilds the phase a crash left behind from the
// durable history instead of handing the drive an empty backend: the newest
// assistant turn marked for this run names the batch, the marked results
// appended after it name the calls that settled, and the unresolved
// remainder re-enters the batch phase as pending calls. Without a marked
// turn for this run the row's stored pending queue is the fallback. The
// driver record carries the admitted total so the reservation seam restores
// it once; a turn with nothing unresolved re-enters the model phase.
func (s *Stack) reconstructNativeRunning(ctx context.Context, run stores.Run, st *runtime.State) error {
	var h stores.History
	hasHistory := false
	if s.stores.SessionLog != nil {
		if loaded, err := s.stores.SessionLog.Load(ctx, run.SessionID); err == nil {
			h = loaded
			hasHistory = true
		}
	}
	if !hasHistory {
		h = stores.History{}
	}
	return reconstructNativeHistory(run, st, h, nil)
}

// reconstructNativeHistory rebuilds the native state from the durable
// history: the newest run-marked assistant batch names the calls, the
// run-marked results after it and the settle scopes already applied name
// the calls that settled, and the remaining calls re-enter the batch
// phase. The run's recorded turn and admitted total outrank the older
// checkpoint snapshot, and a repair in the checkpoint keeps its retry
// progress. Without a run-marked assistant batch the row's pending queue
// is the fallback.
func reconstructNativeHistory(run stores.Run, st *runtime.State, h stores.History, scoped map[string]types.ToolResult) error {
	if run.Turn > st.Turn {
		st.Turn = run.Turn
	}
	asstIdx, calls, settled := latestNativeBatch(h, run.RunID)
	for id := range scoped {
		settled[id] = true
	}
	if asstIdx < 0 && len(run.Pending) > 0 {
		calls = slices.Clone(run.Pending)
	}
	// The admitted total spans every batch the run's history carries, so
	// a re-entered drive restores all earlier admissions instead of only
	// the batch it re-enters with. A row carrying live progress names
	// those admissions directly, including calls whose history write a
	// crash lost; an explicit empty list is a recorded zero. When the row
	// has no record, history proves earlier batches and the latest
	// batch's settled calls; unresolved calls and a bare pending queue
	// are not proof of admission and take a fresh slot. The total also
	// seeds a model-phase re-entry with no pending call descriptor, so
	// the model effect still sees the durable tool-call budget. The same
	// proof names the live progress ids the drive seeds from, so a later
	// persist never replaces them with a partial batch list across
	// repeated crashes.
	admitted := len(run.AdmittedCalls)
	if run.AdmittedCalls == nil && asstIdx >= 0 {
		admitted = len(nativeAdmittedHistoryIDs(h, run.RunID, asstIdx, calls, settled))
	}
	var priorRetry *nativeRetry
	if b, berr := decodeNativeBackend(*st); berr == nil && b.Driver != nil {
		priorRetry = b.Driver.Retry
		if b.Driver.ToolCalls > admitted {
			admitted = b.Driver.ToolCalls
		}
	}
	if len(calls) == 0 {
		st.Pending = nil
		enc, encErr := encodeNativeBackend(nativeBackend{
			Phase:  "model",
			Driver: &nativeProgress{Version: nativeProgressVersion, ToolCalls: admitted, Retry: priorRetry},
		})
		if encErr != nil {
			return encErr
		}
		st.Backend = enc
		return nil
	}
	var pending []types.ToolUse
	for _, c := range calls {
		if !settled[c.ID] {
			pending = append(pending, c)
		}
	}
	phase := "batch"
	assistantPersisted := false
	if len(pending) == 0 {
		phase = "model"
		st.Pending = nil
	} else {
		st.Pending = pending
		assistantPersisted = asstIdx >= 0
	}
	enc, encErr := encodeNativeBackend(nativeBackend{
		Phase: phase,
		Driver: &nativeProgress{
			Version:            nativeProgressVersion,
			ToolCalls:          admitted,
			AssistantPersisted: assistantPersisted,
			Retry:              priorRetry,
		},
	})
	if encErr != nil {
		return encErr
	}
	st.Backend = enc
	return nil
}

// sessionVersion reports the history version a replay appends at; a
// session with no history yet starts at zero.
func (s *Stack) sessionVersion(ctx context.Context, sessionID string) int64 {
	if s.stores.SessionLog == nil {
		return 0
	}
	h, err := s.stores.SessionLog.Load(ctx, sessionID)
	if err != nil {
		return 0
	}
	return h.Version
}

// recoveryContext re-issues the run's identity from stored state: the
// checkpoint's originator, or the session owner when no checkpoint
// survived. The reaper's ambient principal never becomes the driver, and
// the credential resolution happens before any tool executes; its failure
// stops the recovery. Alongside the run context it returns the child
// resume context for a chained suspension: the caller's cancellation with
// the same principal and credential lineage, without the run identity a
// child flow would refuse a resume for.
func (s *Stack) recoveryContext(ctx context.Context, run stores.Run, st runtime.State, cp *stores.Checkpoint) (context.Context, context.Context, types.Principal, error) {
	var p types.Principal
	resolved := false
	if cp != nil {
		p = cp.Originator
		resolved = true
	} else if s.stores.SessionLog != nil {
		// A session row the log cannot produce leaves no stored owner;
		// the reaper's ambient principal must not fill the gap.
		if h, err := s.stores.SessionLog.Load(ctx, run.SessionID); err == nil {
			p = types.Principal{Tenant: h.Owner.Tenant, Subject: h.Owner.Subject}
			resolved = true
		}
	}
	if !resolved {
		// No stored authority to drive with: the reaper's ambient
		// principal and credentials must never fill the gap.
		return ctx, ctx, p, fmt.Errorf("recover run %s: stored authority unresolved: %w", run.RunID, types.ErrSessionForbidden)
	}
	childCtx := types.WithPrincipal(ctx, p)
	ctx = types.WithRunInfo(childCtx, types.RunInfo{
		Flow:        run.Flow,
		SessionID:   run.SessionID,
		RunID:       run.RunID,
		RootRunID:   run.RootRunID,
		ParentRunID: run.ParentRunID,
		Turn:        st.Turn,
		Depth:       run.Depth,
		Mode:        run.Mode,
		Residency:   s.tenant.Residency,
		Principal:   p,
	})
	if s.credentials != nil {
		cred, err := s.credentials.Credentials(ctx, p)
		if err != nil {
			return ctx, childCtx, p, fmt.Errorf("recover run %s: resolve credentials: %w", run.RunID, err)
		}
		ctx = WithCredential(ctx, cred)
		childCtx = WithCredential(childCtx, cred)
	}
	return ctx, childCtx, p, nil
}

// abandonWith closes the run as Failed and reports the reason recovery
// stopped driving it.
func (s *Stack) abandonWith(ctx context.Context, lease stores.Lease, run stores.Run, cause error) error {
	if err := s.abandonRun(ctx, lease, run); err != nil {
		return err
	}
	return cause
}

// abandonRun closes a run that cannot be re-driven headlessly as Failed
// with Uncertain, leaving the session consistent for the next Send.
// gohan.run.abandoned records the abandonment.
func (s *Stack) abandonRun(ctx context.Context, lease stores.Lease, run stores.Run) error {
	countAbandoned(ctx, s.telemetry, run)
	if err := finishRun(ctx, s.stores.Runs, lease, stores.Failed, run.Uncertain, "", types.StopFailed, ""); err != nil {
		return fmt.Errorf("recover run: %w", err)
	}
	return nil
}
