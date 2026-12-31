package gohan

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// WithLifecycleHandoffSink binds the session-side transition a model
// handoff performs at the terminal seam: control moves to
// ControlHandoffRequested and the HandoffContext persists on the session
// index before the run closes.
func WithLifecycleHandoffSink(fn func(context.Context, types.HandoffContext) error) LifecycleOption {
	return func(lc *Lifecycle) { lc.handoff = fn }
}

// WithLifecycleSessions binds the session index the handoff terminal
// transition persists its context and control through.
func WithLifecycleSessions(idx stores.SessionIndex) LifecycleOption {
	return func(lc *Lifecycle) { lc.sessions = idx }
}

// WithLifecycleVerify injects the verifier that reconciles the session's
// Unknown journal entries before Finish. Each entry the verifier settles
// returns its result to the durable batch record; the rest stay in the
// uncertainty set.
func WithLifecycleVerify(v types.Verifier) LifecycleOption {
	return func(lc *Lifecycle) { lc.verify = v }
}

// WithLifecycleJournal binds the journal whose Unknown entries the
// verifier reconciles. A lifecycle with a verifier and no journal refuses
// the reconciliation instead of skipping it.
func WithLifecycleJournal(j stores.Journal) LifecycleOption {
	return func(lc *Lifecycle) { lc.journal = j }
}

// WithLifecycleSuspendReason overrides the reason a checkpoint carries;
// the default is types.AwaitingTool.
func WithLifecycleSuspendReason(r types.SuspendReason) LifecycleOption {
	return func(lc *Lifecycle) { lc.reason = r }
}

// captureSuspensionProgress snapshots the live turn and admitted call ids
// once for a suspension: the run wiring's progress state from ctx when it
// is present, otherwise the stored row when the runs store can read it.
// ok is false when neither source answers, so the caller never overwrites
// admitted identities with an empty list on an unsupported lookup.
func captureSuspensionProgress(ctx context.Context, runs stores.Runs, runID string, stTurn int) (stores.RunProgress, bool) {
	if p := progressStateFrom(ctx); p != nil {
		if !p.loaded {
			p.ensure(ctx)
		}
		if p.loaded {
			turn := p.turn
			if stTurn > turn {
				turn = stTurn
			}
			return stores.RunProgress{Turn: turn, AdmittedCalls: recordedIDs(p.admitted)}, true
		}
	}
	rf, ok := runs.(progressByID)
	if !ok {
		return stores.RunProgress{}, false
	}
	row, err := rf.ByID(ctx, runID)
	if err != nil {
		return stores.RunProgress{}, false
	}
	turn := row.Turn
	if stTurn > turn {
		turn = stTurn
	}
	return stores.RunProgress{Turn: turn, AdmittedCalls: recordedIDs(row.AdmittedCalls)}, true
}

// suspend persists the checkpoint, releases the lease and only then emits
// Suspended: the order runtime/spec.md fixes. A crash before Suspend leaves
// the run to the reaper; a crash after it leaves the client the EventLog.
// sig, when the step returned a SuspendError, supplies the reason, the
// payload and the wake time the event carries; a Scheduled wake arms the
// waker exactly once, after the run is marked suspended.
func (lc *Lifecycle) suspend(ctx context.Context, rt runtime.Runtime, r runtime.AgentRun, st runtime.State, sig *types.SuspendError) (types.Event, error) {
	if r.Save == nil {
		return nil, fmt.Errorf("gohan: run cannot suspend without a checkpoint store: %w", types.ErrNotSuspendable)
	}
	reason, payload, wakeAt := lc.reason, any(nil), time.Time{}
	if sig != nil {
		reason, payload, wakeAt = sig.Reason, sig.Payload, sig.WakeAt
	}
	env := checkpointEnvelope{
		Run: types.RunInfo{
			Flow:      lc.flow,
			SessionID: lc.sessionID,
			RunID:     lc.lease.RunID,
			Principal: lc.originator,
			Residency: lc.residency,
		},
		Generation: 1,
		State:      st,
	}
	if info, ok := types.RunInfoFrom(ctx); ok {
		env.Run.DefinitionVersion = info.DefinitionVersion
	}
	if budget, ok := types.RunBudgetFrom(ctx); ok {
		env.Budget = (*envelopeBudget)(&budget)
	}
	// Capture the live progress once: the checkpoint envelope pins the
	// snapshot and the row write below records the same turn and admitted
	// call ids without a second read.
	snapshot, hasProgress := captureSuspensionProgress(ctx, lc.runs, lc.lease.RunID, st.Turn)
	if hasProgress {
		env.Progress = &envelopeProgress{
			Turn:          snapshot.Turn,
			AdmittedCalls: recordedIDs(snapshot.AdmittedCalls),
		}
	}
	var spendRec stores.RunSpendRecorder
	var progressRec stores.RunProgressRecorder
	if lc.ledger != nil {
		// The seed records only under the recorder guarantee: envelope
		// and run row carry one captured total, or the envelope carries
		// none and the row fallback rules the resume. One capture pins
		// the total: a concurrent branch keeps moving the shared tree.
		if rec, ok := lc.runs.(stores.RunProgressRecorder); ok {
			progressRec = rec
		}
		if rec, ok := lc.runs.(stores.RunSpendRecorder); ok {
			spendRec = rec
		}
		if spendRec != nil || progressRec != nil {
			t := lc.ledger.RowTokens()
			c := lc.ledger.RowCost()
			env.RowTokens = &t
			env.RowCost = &c
		}
		env.TokenWarnings = tokenLimitWarnings(lc.ledger.Warnings())
	}
	if reason == types.HumanApproval && (sig == nil || sig.Token == "") {
		if sig != nil && sig.Step != nil {
			ctx = types.WithStepApproval(ctx, *sig.Step)
		}
		aps, aerr := lc.approvalsFor(ctx, r, st)
		if aerr != nil {
			return nil, aerr
		}
		env.Approvals = aps
		if len(aps) > 0 {
			ap := aps[0]
			payload = permission.ApprovalRequest{
				Tool:        lc.specFor(r, ap.Call.Name),
				Call:        ap.Call,
				Definition:  ap.Definition,
				StepID:      ap.StepID,
				Fingerprint: ap.Fingerprint,
				Risk:        ap.Risk,
				Reversible:  ap.Reversible,
				Eligible:    ap.Eligible,
				ArgOrigins:  permission.ArgOrigins(ap.Call.Args, ap.Taints),
			}
		}
	}
	redactedState, err := lc.redactState(ctx, st)
	if err != nil {
		return nil, err
	}
	env.State = redactedState
	if err := lc.redactApprovals(ctx, r, env.Approvals); err != nil {
		return nil, err
	}
	// The durable snapshot precedes the save: a snapshot or compare-and-set
	// failure produces no checkpoint and no suspension. A run that acquired
	// no workspace publishes nowhere.
	var snap types.WorkspaceSnapshot
	if lc.workspaceLive() {
		s, perr := lc.handles.Publish(ctx, lc.sessionID, lc.sandboxOwner())
		if perr != nil {
			return nil, fmt.Errorf("suspend workspace publish: %w", perr)
		}
		snap = s
	}
	data, err := encodeCheckpoint(env)
	if err != nil {
		return nil, err
	}
	var child types.ResumeToken
	if sig != nil {
		child = sig.Token
	}
	token, err := r.Save(ctx, stores.Checkpoint{
		RunID:               lc.lease.RunID,
		SchemaVersion:       stores.CurrentSchemaVersion,
		SessionID:           lc.sessionID,
		Flow:                lc.flow,
		Backend:             rt.Name(),
		BackendVersion:      resumeBackendVersion(rt),
		Reason:              reason,
		Originator:          lc.originator,
		Workspace:           snap.Ref,
		WorkspaceGeneration: snap.Generation,
		Data:                data,
		Child:               child,
	})
	if err != nil {
		return nil, err
	}
	// The spend write precedes the suspension transition: the transition
	// releases the lease the recorder needs. The row records the tree
	// totals a root holds and the lineage totals a branch holds, so a
	// resumed run seeds the same account it suspended with.
	if progressRec != nil && hasProgress {
		if err := progressRec.RecordProgress(ctx, lc.lease, stores.RunProgress{
			Turn:          snapshot.Turn,
			Cost:          *env.RowCost,
			Tokens:        *env.RowTokens,
			AdmittedCalls: snapshot.AdmittedCalls,
		}); err != nil {
			return nil, err
		}
	} else if spendRec != nil {
		// Without a progress snapshot the admitted identities are unknown;
		// the legacy spend writer pins cost and tokens without replacing
		// them.
		if err := spendRec.RecordSpend(ctx, lc.lease, *env.RowCost, *env.RowTokens); err != nil {
			return nil, err
		}
	}
	if lc.runs != nil {
		if rec, ok := lc.noticeRecorder(); ok {
			if err := rec.SuspendWithEndpoint(ctx, lc.lease, token, reason, lc.noticeEndpoint); err != nil {
				return nil, err
			}
		} else if sr, ok := lc.runs.(stores.SuspendReasonRecorder); ok {
			if err := sr.SuspendWithReason(ctx, lc.lease, token, reason); err != nil {
				return nil, err
			}
		} else if err := lc.runs.Suspend(ctx, lc.lease, token); err != nil {
			return nil, err
		}
	}
	if reason == types.Scheduled && lc.waker != nil {
		if err := lc.waker.Schedule(ctx, token, wakeAt); err != nil {
			return nil, err
		}
	}
	// The release runs only after the suspension transition and the wake
	// schedule succeeded. A failed close keeps the durable snapshot and the
	// coordinator's cleanup record, which the next sweep retries.
	if lc.workspaceLive() {
		if err := lc.handles.Release(ctx, lc.sessionID, lc.sandboxOwner()); err != nil {
			// The suspension already persisted; the coordinator keeps the
			// cleanup record and the next sweep retries, so the release
			// failure never fails the Suspended event.
			recordDroppedWrite(ctx, lc.telemetry, "suspend workspace release", lc.lease.RunID, lc.sessionID, err)
		}
	}
	return types.Suspended{Token: token, Reason: reason, Payload: payload, WakeAt: wakeAt}, nil
}

// reconcileUnknown enumerates the session's Unknown journal entries and
// reconciles each through the verifier: a settled entry's reconciled
// result returns to the durable batch record, an entry the verifier could
// not settle keeps its key in the uncertainty set. Arguments come from
// the entry the journal reserved, never from projected history.
func (lc *Lifecycle) reconcileUnknown(ctx context.Context, st runtime.State) (runtime.State, []types.CallKey, error) {
	if lc.verify == nil {
		return st, lc.callKeys(st), nil
	}
	if lc.journal == nil || lc.sessionID == "" {
		return st, lc.callKeys(st), fmt.Errorf("gohan: verifier wired without a journal to enumerate unknown entries")
	}
	keys := lc.callKeys(st)
	entries, err := lc.journal.Unknown(ctx, lc.sessionID)
	if err != nil {
		return st, keys, fmt.Errorf("enumerate unknown journal entries: %w", err)
	}
	wanted := make(map[string]bool, len(keys))
	for _, k := range keys {
		wanted[k.CallID] = true
	}
	// An errored or absent Verify leaves the entry uncertain with the
	// outcome the effect recorded; only the keys this drive holds are
	// reconciled.
	pending := make([]stores.Entry, 0, len(entries))
	for _, e := range entries {
		if wanted[e.Key] {
			pending = append(pending, e)
		}
	}
	settledKeys, _, err := reconcileEntries(ctx, lc.sessionID, lc.verify, pending, &st)
	if err != nil {
		return st, keys, err
	}
	if len(settledKeys) == 0 {
		return st, keys, nil
	}
	for _, k := range settledKeys {
		wanted[k.CallID] = false
	}
	rest := make([]types.CallKey, 0, len(keys))
	for _, k := range keys {
		if wanted[k.CallID] {
			rest = append(rest, k)
		}
	}
	return st, rest, nil
}

// handoffTerminal performs the single handoff transition: the
// HandoffContext persists, control moves to ControlHandoffRequested, the
// request is audited once, and the run closes with StopHandedOff and no
// resume token. A bound callback owns the whole session-side transition
// and fires exactly once; without one the lifecycle persists context,
// control and audit directly through the optional session ports. A failed
// step never abandons the close — the run would dangle until lease expiry
// — so every step failure is recorded, finishRun always runs, and the
// returned error carries the step failures beside the Done the caller
// emits. The bool reports whether the run closed.
func (lc *Lifecycle) handoffTerminal(ctx context.Context, st runtime.State, hctx types.HandoffContext) (bool, error) {
	var stepErrs []error
	switch {
	case lc.handoff != nil:
		if err := lc.handoff(ctx, hctx); err != nil {
			stepErrs = append(stepErrs, fmt.Errorf("handoff transition: %w", err))
		}
	case lc.sessions != nil:
		// Step order matches requestHandoff: control first, then the
		// session context, then the audit record.
		if cw, ok := lc.sessions.(SessionControlWriter); ok {
			reader, _ := lc.sessions.(SessionControlReader)
			if err := setHandoffControl(ctx, lc.sessionID, cw, reader, sessionGateFrom(ctx)); err != nil {
				stepErrs = append(stepErrs, fmt.Errorf("set control: %w", err))
			}
		}
		if err := lc.sessions.UpdateSession(ctx, lc.sessionID, stores.SessionPatch{Handoff: &hctx}); err != nil {
			stepErrs = append(stepErrs, fmt.Errorf("persist handoff: %w", err))
		}
		if a, ok := decisionAuditFrom(ctx); ok {
			if err := a.Append(ctx, stores.AuditRecord{
				Kind:      auditHandoffRequest,
				SessionID: lc.sessionID,
				RunID:     lc.lease.RunID,
				Flow:      lc.flow,
				Decision:  RequestHumanName,
			}); err != nil {
				stepErrs = append(stepErrs, fmt.Errorf("audit handoff: %w", err))
			}
		}
	}
	if ferr := lc.finishRun(ctx, st, stores.Finished, nil, types.StopHandedOff); ferr != nil {
		return false, errors.Join(append(stepErrs, fmt.Errorf("finish run: %w", ferr))...)
	}
	return true, errors.Join(stepErrs...)
}
