package gohan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"slices"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// errResumeCheckpointsRequired marks a Resume against a conversation built
// without a checkpoints store: a suspended run has no state to replay.
var errResumeCheckpointsRequired = errors.New("gohan: conversation needs a checkpoints store to resume")

// flowKindReporter, backendVersionReporter and backendDecoder are optional
// runtime interfaces, not port members: a foreign runtime declares the
// flow kind its checkpoints resume as, the backend version it writes and
// the decoder that validates checkpointed backend bytes, so the runtime
// port method set stays frozen. The flow kind is declared at
// registration, never stored and never defaulted from prose.
type flowKindReporter interface{ FlowKind() stores.FlowKind }

type backendVersionReporter interface{ BackendVersion() string }

type backendDecoder interface{ DecodeBackend([]byte) error }

// unwrapRuntime peels the driver's own wrappers. Each exposes only the
// frozen port, so a backend's optional reporters hide behind them.
func unwrapRuntime(rt runtime.Runtime) runtime.Runtime {
	switch r := rt.(type) {
	case *preemptableRT:
		return unwrapRuntime(r.rt)
	case foreignAccountingRuntime:
		return unwrapRuntime(r.rt)
	}
	return rt
}

// resumeFlowKind resolves the checkpoint's flow kind from the runtime
// registration that owns the resume. A runtime that declares no kind is a
// native or agent flow: its checkpoints replay from the journal, so the
// agent kind is the safe resolution.
func resumeFlowKind(rt runtime.Runtime) stores.FlowKind {
	if k, ok := unwrapRuntime(rt).(flowKindReporter); ok {
		return k.FlowKind()
	}
	return stores.FlowAgent
}

// resumeBackendVersion resolves the running adapter's checkpoint version.
// A runtime that declares none writes no backend bytes, and the stored
// version compares empty against empty.
func resumeBackendVersion(rt runtime.Runtime) string {
	if v, ok := unwrapRuntime(rt).(backendVersionReporter); ok {
		return v.BackendVersion()
	}
	return ""
}

// resumeRuntime resolves the runtime the checkpoint resumes under. A
// foreign conversation resolves its definition's pinned version the way
// its drive will, a native conversation resumes under a fresh native
// runtime, and any other conversation resumes under its prototype.
func (c *conversation) resumeRuntime(version string) (runtime.Runtime, error) {
	switch {
	case c.foreignRun != nil:
		prototype := func() runtime.Runtime { return c.rt }
		factory, err := c.stack.pinnedRuntime(c.spec, version, prototype)
		if err != nil {
			return nil, err
		}
		return factory(), nil
	case c.newResumeRun != nil:
		return runtime.NewNative(), nil
	}
	return c.rt, nil
}

// planResume decides how cp resumes under rt. The stored backend version
// compares first. A match then hands the bytes to the runtime's optional
// decoder. Two empty versions are the ordinary native pair and consult
// no decoder. A runtime without a decoder keeps the version comparison.
func planResume(cp stores.Checkpoint, rt runtime.Runtime, st runtime.State) (stores.ResumePlan, error) {
	plan, err := stores.PlanResume(cp, resumeFlowKind(rt), resumeBackendVersion(rt))
	if err != nil || plan != stores.ResumeNative {
		return plan, err
	}
	version := resumeBackendVersion(rt)
	if version == "" && cp.BackendVersion == "" {
		return plan, nil
	}
	dec, ok := unwrapRuntime(rt).(backendDecoder)
	if !ok {
		return plan, nil
	}
	if derr := dec.DecodeBackend(st.Backend); derr != nil {
		if resumeFlowKind(rt) == stores.FlowAgent {
			return stores.ResumeReplay, nil
		}
		return stores.ResumeNative, fmt.Errorf("gohan: checkpoint flow %s backend %s rejects the checkpointed state: %s: %w",
			stores.FlowGraph, cp.BackendVersion, derr, types.ErrCheckpointIncompatible)
	}
	return plan, nil
}

// WithConversationCheckpoints binds the checkpoints store Resume consumes
// single-use tokens through.
func WithConversationCheckpoints(c stores.Checkpoints) ConversationOption {
	return func(cv *conversation) { cv.cps = c }
}

// WithConversationCredentialSource sets the source that re-issues the
// originator's credential before the resumed run executes a tool
// (identity.credentials-on-resume).
func WithConversationCredentialSource(src types.CredentialSource) ConversationOption {
	return func(cv *conversation) { cv.creds = src }
}

// WithConversationApprovalPolicy sets the source Resume resolves the
// approval policy from. Without one, approvals and edits on a suspended
// HumanApproval checkpoint are refused; rejections still carry session
// access alone.
func WithConversationApprovalPolicy(src permission.ApprovalPolicySource) ConversationOption {
	return func(cv *conversation) { cv.policySrc = src }
}

// decisionApproverKey carries the verified decision approver from a parent
// resume into a chained child resume, independently of the originator
// principal the child executes under.
type decisionApproverKey struct{}

func withDecisionApprover(ctx context.Context, p types.Principal) context.Context {
	return context.WithValue(ctx, decisionApproverKey{}, p)
}

func decisionApproverFrom(ctx context.Context) (types.Principal, bool) {
	p, ok := ctx.Value(decisionApproverKey{}).(types.Principal)
	return p, ok
}

// validateResume runs the seam guards of the resume entry: a verified
// transport principal is required, a context that already carries a RunInfo
// belongs to a running tool, sub-flow, provider or decider and may never
// resume anything, and a caller-supplied approver is replaced by the
// verified decision approver a chained parent carries, or by the transport
// principal otherwise (identity.approver-from-transport-only).
func validateResume(ctx context.Context, in stores.ResumeInput) (context.Context, stores.ResumeInput, types.Principal, error) {
	p, ok := PrincipalFrom(ctx)
	if !ok {
		return ctx, in, types.Principal{}, types.ErrNoPrincipal
	}
	if _, running := RunInfoFrom(ctx); running {
		return ctx, in, types.Principal{}, types.ErrResumeInsideRun
	}
	if decision, ok := decisionApproverFrom(ctx); ok {
		p = decision
	}
	in.Approver = &p
	return ctx, in, p, nil
}

// authorizeSessionWrite loads the session history and checks the transport
// principal against the recorded owner: same tenant plus the owner subject
// or session:write. A read scope or bare token possession is not authority.
func authorizeSessionWrite(ctx context.Context, log stores.SessionLog, sessionID string, p types.Principal) (stores.History, error) {
	if log == nil {
		return stores.History{}, fmt.Errorf("resume session %s: ownership is not wired: %w", sessionID, types.ErrSessionForbidden)
	}
	h, err := log.Load(ctx, sessionID)
	if err != nil {
		return stores.History{}, err
	}
	if p.Tenant != h.Owner.Tenant {
		return stores.History{}, fmt.Errorf("resume session %s: tenant %s: %w", sessionID, p.Tenant, types.ErrSessionForbidden)
	}
	if p.Subject != h.Owner.Subject && !slices.Contains(p.Scopes, types.ScopeSessionWrite) {
		return stores.History{}, fmt.Errorf("resume session %s: subject %s: %w", sessionID, p.Subject, types.ErrSessionForbidden)
	}
	return h, nil
}

// validateResumeInput checks the delivered input against the reason the
// checkpoint saved. Empty deliveries are indistinguishable by shape, so the
// saved reason decides.
func validateResumeInput(cp stores.Checkpoint, in stores.ResumeInput) error {
	switch cp.Reason {
	case types.HumanApproval:
		switch in.Verdict {
		case stores.VerdictApprove:
			if len(in.Args) != 0 || len(in.Data) != 0 {
				return fmt.Errorf("%w: approval carries no delivery payload", types.ErrInputInvalid)
			}
		case stores.VerdictReject:
			if len(in.Args) != 0 || len(in.Data) != 0 {
				return fmt.Errorf("%w: rejection carries no delivery payload", types.ErrInputInvalid)
			}
		case stores.VerdictEdit:
			if len(in.Args) == 0 {
				return fmt.Errorf("%w: edit without arguments", types.ErrInputInvalid)
			}
			if len(in.Data) != 0 {
				return fmt.Errorf("%w: edit carries no delivery payload", types.ErrInputInvalid)
			}
		case stores.VerdictContinue:
			return fmt.Errorf("%w: continue cannot decide an approval", types.ErrInputInvalid)
		default:
			return fmt.Errorf("%w: unknown approval verdict", types.ErrInputInvalid)
		}
	case types.AwaitingInput, types.AwaitingTool, types.AwaitingExternal, types.AwaitingBatch:
		if in.Verdict != stores.VerdictApprove || len(in.Args) != 0 {
			return fmt.Errorf("%w: delivery for %s carries no verdict or arguments", types.ErrInputInvalid, cp.Reason)
		}
		if len(in.Data) == 0 {
			return fmt.Errorf("%w: %s resume without delivery data", types.ErrInputInvalid, cp.Reason)
		}
	case types.Scheduled, types.AwaitingControl, types.Preempted:
		if (in.Verdict != stores.VerdictApprove && in.Verdict != stores.VerdictContinue) || len(in.Args) != 0 || len(in.Data) != 0 {
			return fmt.Errorf("%w: %s resume accepts only the empty wake", types.ErrInputInvalid, cp.Reason)
		}
	case types.HumanHandoff:
		return types.ErrNotSuspendable
	default:
		return fmt.Errorf("%w: unknown suspend reason %q", types.ErrCheckpointIncompatible, cp.Reason)
	}
	return nil
}

// checkpointEligibility checks the transport principal against one recorded
// approval request under the current policy: the recorded eligibility must
// still hold, the scope the current policy requires must be in the
// approver's hands, a policy error never grants permission, and separation
// from the originator applies when the policy requires it.
func checkpointEligibility(ap checkpointApproval, pol permission.ApprovalPolicy, approver, originator types.Principal) error {
	if err := permission.CheckEligibility(permission.ApprovalRequest{
		Risk:     ap.Risk,
		Eligible: ap.Eligible,
	}, approver); err != nil {
		return err
	}
	if pol.Scope != "" && !slices.Contains(approver.Scopes, pol.Scope) {
		return fmt.Errorf("%w: missing scope %q", types.ErrApproverNotEligible, pol.Scope)
	}
	if pol.SeparateFromOriginator && approver.Subject == originator.Subject && approver.Tenant == originator.Tenant {
		return fmt.Errorf("%w: policy separates the approval from the originator", types.ErrApproverNotEligible)
	}
	return nil
}

// approveQuorum reports the quorum one recorded approval is judged by: the
// current policy quorum, falling back to the quorum recorded at request
// creation.
func approveQuorum(ap checkpointApproval, pol permission.ApprovalPolicy) int {
	if pol.Quorum > 0 {
		return pol.Quorum
	}
	if ap.Eligible.Quorum > 0 {
		return ap.Eligible.Quorum
	}
	return 1
}

// validateScopeInput refuses a scoped resume before the token is
// consumed: the scope rides only an approved HumanApproval verdict, the
// TTL must be positive, and the conversation needs a grant store. Every
// refusal leaves the token pending and applies no effect.
func validateScopeInput(grants permission.GrantStore, cp stores.Checkpoint, r stores.ResumeInput) error {
	if r.ScopeTTL == 0 {
		return nil
	}
	if cp.Reason != types.HumanApproval || r.Verdict != stores.VerdictApprove {
		return fmt.Errorf("%w: scope approval is valid only as a positive TTL on an approved HumanApproval resume", types.ErrInputInvalid)
	}
	if r.ScopeTTL < 0 {
		return fmt.Errorf("%w: scope approval TTL must be positive", types.ErrInputInvalid)
	}
	if grants == nil {
		return fmt.Errorf("%w: scoped approval without a grant store", errGrantStoreMissing())
	}
	return nil
}

// approverRecorded reports whether the subject already appears among the
// recorded approvers. Distinct subjects only: a duplicate vote is refused.
func approverRecorded(ap checkpointApproval, p types.Principal) bool {
	for _, got := range ap.ApprovedBy {
		if got.Subject == p.Subject && got.Tenant == p.Tenant {
			return true
		}
	}
	return false
}

// errResumeRowReadRequired marks a recorder-backed runs store whose spend
// a legacy checkpoint must seed from but whose by-id read the store does
// not carry: the resume refuses instead of silently seeding zero.
var errResumeRowReadRequired = errors.New("recorder-backed runs store cannot answer the run row")

// resumeSeed resolves the spend seed a resumed drive restores onto its
// fresh ledger: the total the checkpoint pinned at suspend when it
// carries one, the run row's recorded spend otherwise. Cost seeds from
// the row when readable and from the pinned total otherwise. A legacy
// envelope refuses when its row source fails or a recorder-backed store
// cannot answer the row at all: a silent zero would reset the tally a
// budget enforces against. A seeded checkpoint proceeds on its pinned
// total, its zero seed included.
func (c *conversation) resumeSeed(ctx context.Context, runID string, env checkpointEnvelope) (float64, int64, error) {
	pinnedCost := func() float64 {
		if env.RowCost == nil {
			return 0
		}
		return *env.RowCost
	}
	rf, ok := c.runs.(runFinder)
	if !ok {
		if env.RowTokens != nil {
			return pinnedCost(), *env.RowTokens, nil
		}
		if _, rec := c.runs.(stores.RunSpendRecorder); rec {
			return 0, 0, errResumeRowReadRequired
		}
		if _, rec := c.runs.(stores.RunProgressRecorder); rec {
			return 0, 0, errResumeRowReadRequired
		}
		return 0, 0, nil
	}
	run, err := rf.ByID(ctx, runID)
	if err != nil {
		if env.RowTokens != nil {
			return pinnedCost(), *env.RowTokens, nil
		}
		return 0, 0, err
	}
	if env.RowTokens != nil {
		return run.Cost, *env.RowTokens, nil
	}
	return run.Cost, run.Tokens, nil
}

// progressSnapshot captures the checkpoint's recorded progress snapshot.
// nil means the envelope carries none.
func progressSnapshot(env *checkpointEnvelope) *stores.RunProgress {
	if env == nil || env.Progress == nil {
		return nil
	}
	return &stores.RunProgress{
		Turn:          env.Progress.Turn,
		AdmittedCalls: recordedIDs(env.Progress.AdmittedCalls),
	}
}

// selectProgress picks the more current progress between a run row and the
// checkpoint snapshot. A row without recorded admitted calls is absent, and
// the row wins a tie. nil means neither source knows the admitted calls.
func selectProgress(row stores.Run, captured *stores.RunProgress) *stores.RunProgress {
	if row.AdmittedCalls == nil {
		return captured
	}
	if captured != nil && (row.Turn < captured.Turn ||
		(row.Turn == captured.Turn && len(row.AdmittedCalls) < len(captured.AdmittedCalls))) {
		return captured
	}
	return &stores.RunProgress{Turn: row.Turn, AdmittedCalls: recordedIDs(row.AdmittedCalls)}
}

// resumeProgress resolves the live progress a resumed native drive
// restores and a native chain settlement persists: the readable row's
// progress when it carries admitted calls and does not predate the
// checkpoint snapshot, the captured checkpoint snapshot otherwise. nil
// means neither source knows the admitted calls.
func resumeProgress(ctx context.Context, runs stores.Runs, runID string, env checkpointEnvelope) *stores.RunProgress {
	captured := progressSnapshot(&env)
	rf, ok := runs.(progressByID)
	if !ok {
		return captured
	}
	row, err := rf.ByID(ctx, runID)
	if err != nil {
		return captured
	}
	return selectProgress(row, captured)
}

// recordSettledSpend pins a settled run's post-resume spend on its row.
// Known progress on a store that records it writes the turn and admitted
// calls beside the ledger's row totals; an unknown admission list keeps
// the legacy spend write instead of replacing admitted calls with an
// empty list.
func recordSettledSpend(ctx context.Context, runs stores.Runs, lease stores.Lease, ledger *chains.LimitsState, progress *stores.RunProgress) error {
	if ledger == nil || runs == nil {
		return nil
	}
	if progress != nil && progress.AdmittedCalls != nil {
		if rec, ok := runs.(stores.RunProgressRecorder); ok {
			return rec.RecordProgress(ctx, lease, stores.RunProgress{
				Turn:          progress.Turn,
				Cost:          ledger.RowCost(),
				Tokens:        ledger.RowTokens(),
				AdmittedCalls: recordedIDs(progress.AdmittedCalls),
			})
		}
	}
	if rec, ok := runs.(stores.RunSpendRecorder); ok {
		return rec.RecordSpend(ctx, lease, ledger.RowCost(), ledger.RowTokens())
	}
	return nil
}

// restoreTokenWarnings re-marks the token warnings the checkpoint records
// on the resumed ledger, so the same run never re-emits them and the
// record keeps them.
// resumeLedgerReuseKey marks a builder call that rebuilds the same run's
// drive: the builders keep the ledger the drive already carries instead
// of branching a fresh one off it.
type resumeLedgerReuseKey struct{}

func withResumeLedgerReuse(ctx context.Context) context.Context {
	return context.WithValue(ctx, resumeLedgerReuseKey{}, true)
}

func resumeLedgerReused(ctx context.Context) bool {
	v, _ := ctx.Value(resumeLedgerReuseKey{}).(bool)
	return v
}

func restoreTokenWarnings(ledger *chains.LimitsState, env checkpointEnvelope) {
	if ledger != nil {
		ledger.RestoreWarnings(env.TokenWarnings)
	}
}

// Resume consumes the single-use token, restores the originator's identity
// and credential, appends the decision to the session history and re-drives
// the checkpointed state (suspension.approve-on-another-pod). Every refusal
// before consumption leaves the token pending and applies no effect.
func (c *conversation) Resume(ctx context.Context, t ResumeToken, r stores.ResumeInput) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		ctx, r, approver, err := validateResume(ctx, r)
		if err != nil {
			yield(nil, err)
			return
		}
		if c.cps == nil {
			yield(nil, errResumeCheckpointsRequired)
			return
		}
		if _, ok := c.cps.(stores.CheckpointResumer); !ok {
			yield(nil, fmt.Errorf("resume: checkpoints store cannot inspect tokens: %w", types.ErrCheckpointIncompatible))
			return
		}
		// The lease must be fenced to this exact token before anything
		// consumes it: a runs store without the optional surface cannot
		// guarantee that, so resume refuses with the token untouched.
		fenced, ok := c.runs.(stores.CheckpointRuns)
		if !ok {
			yield(nil, fmt.Errorf("resume: runs store cannot fence resume leases: %w", types.ErrCheckpointIncompatible))
			return
		}
		resumer := c.cps.(stores.CheckpointResumer)
		cp, err := resumer.Peek(ctx, t)
		if err != nil {
			yield(nil, err)
			return
		}
		// The envelope decodes and its checkpoint, run, session and flow
		// bindings validate before anything selects a runtime: the pinned
		// definition version the envelope carries decides which one
		// resumes.
		env, st, err := decodeCheckpointBindings(cp, c.spec)
		if err != nil {
			yield(nil, err)
			return
		}
		rt, err := c.resumeRuntime(env.Run.DefinitionVersion)
		if err != nil {
			yield(nil, err)
			return
		}
		if err := validateCheckpointBackend(env, cp, rt); err != nil {
			yield(nil, err)
			return
		}
		// The resume decision runs before anything spends the token: a
		// refused decision leaves the token pending and a later resume
		// under a matching runtime still works.
		plan, perr := planResume(cp, rt, st)
		if perr != nil {
			yield(nil, perr)
			return
		}
		if plan == stores.ResumeReplay {
			if tel := telemetryFrom(ctx); tel != nil {
				tel.Count(ctx, "gohan.resume.fallback_replay", 1)
			} else if c.telemetry != nil {
				c.telemetry.Count(ctx, "gohan.resume.fallback_replay", 1)
			}
			// The adapter changed under the run: the backend bytes no
			// longer describe this runtime, so the drive replays from the
			// journal instead of decoding them.
			st.Backend = nil
		}
		h, err := authorizeSessionWrite(ctx, c.log, cp.SessionID, approver)
		if err != nil {
			yield(nil, err)
			return
		}
		settledResults := scopedResumeResults(h, cp, st.Pending)
		// Control gates the resume after ownership and before any effect:
		// a session under human control refuses while the token stays
		// pending and no run is admitted.
		ctrl, err := c.sessionControl(ctx, cp.SessionID)
		if err != nil {
			yield(nil, err)
			return
		}
		if ctrl == stores.ControlHuman {
			yield(nil, types.ErrSessionHandedOff)
			return
		}
		if err := validateResumeInput(cp, r); err != nil {
			yield(nil, err)
			return
		}
		if err := validateScopeInput(c.approvalGrants, cp, r); err != nil {
			yield(nil, err)
			return
		}
		// A chained checkpoint forwards the decision verbatim to the level
		// that owns the ask: the parent runs no approval validation of its
		// own, only the token, principal and approver guards below.
		ownApproval := cp.Reason == types.HumanApproval && cp.Child == ""
		var pols []permission.ApprovalPolicy
		if ownApproval && r.Verdict != stores.VerdictReject {
			if c.policySrc == nil {
				yield(nil, fmt.Errorf("resume: no approval policy wired: %w", types.ErrApproverNotEligible))
				return
			}
			if len(st.Pending) == 0 {
				// An empty queue legitimately carries no approvals; the
				// suspension settles the batch without an active ask.
			} else if len(env.Approvals) != 1 {
				yield(nil, fmt.Errorf("resume: approvals do not cover the active ask: %w", types.ErrCheckpointIncompatible))
				return
			}
			if len(st.Pending) > 0 {
				ap := env.Approvals[0]
				if ap.Call.ID != st.Pending[0].ID {
					yield(nil, fmt.Errorf("resume: approval for unknown call %q: %w", ap.Call.ID, types.ErrCheckpointIncompatible))
					return
				}
				pol, perr := c.policySrc.ApprovalPolicy(ctx, ap.Risk, ap.Call.Name, ap.Reversible)
				if perr != nil {
					yield(nil, fmt.Errorf("resume: resolve approval policy: %w", types.ErrApproverNotEligible))
					return
				}
				pols = []permission.ApprovalPolicy{pol}
				if err := checkpointEligibility(ap, pol, approver, cp.Originator); err != nil {
					yield(nil, err)
					return
				}
				if approverRecorded(ap, approver) {
					yield(nil, fmt.Errorf("resume: %s already approved this request: %w", approver.Subject, types.ErrApproverNotEligible))
					return
				}
			}
		}

		// The originator's credential is resolved before consumption, so a
		// credential failure applies no effect and keeps the token pending.
		credCtx := WithPrincipal(ctx, cp.Originator)
		if c.creds != nil {
			cred, cerr := c.creds.Credentials(credCtx, cp.Originator)
			if cerr != nil {
				yield(nil, cerr)
				return
			}
			credCtx = WithCredential(credCtx, cred)
		}
		credCtx = withResumeSettlement(credCtx, cp)

		switch {
		case ownApproval && r.Verdict == stores.VerdictEdit:
			next, nerr := applyEdit(credCtx, env, cp, r, c.lifecycleRedaction(), c.toolSpecs)
			if nerr != nil {
				yield(nil, nerr)
				return
			}
			if uerr := resumer.UpdatePending(ctx, t, cp, next); uerr != nil {
				yield(nil, uerr)
				return
			}
			return
		case ownApproval && r.Verdict == stores.VerdictApprove && !approvalCompletes(env, pols, approver, cp.Originator):
			next := cloneCheckpoint(cp)
			nenv := env
			for i := range nenv.Approvals {
				nenv.Approvals[i].ApprovedBy = append(slices.Clone(nenv.Approvals[i].ApprovedBy), approver)
			}
			data, aerr := encodeCheckpoint(nenv)
			if aerr != nil {
				yield(nil, aerr)
				return
			}
			next.Data = data
			if uerr := resumer.UpdatePending(ctx, t, cp, next); uerr != nil {
				yield(nil, uerr)
				return
			}
			return
		}

		// The spend seed resolves before anything consumes the token: a
		// failed row read refuses here and leaves the token pending.
		seed, seedTokens, serr := c.resumeSeed(ctx, cp.RunID, env)
		if serr != nil {
			yield(nil, fmt.Errorf("resume: read run spend: %w", serr))
			return
		}
		// Control is re-read under the session gate before the admission
		// side effects: a takeover between the earlier read and here
		// leaves the token pending and acquires no lease.
		gate := c.sessionGate(cp.SessionID)
		gate.Lock()
		ctrl, cerr := c.sessionControl(ctx, cp.SessionID)
		if cerr != nil {
			gate.Unlock()
			yield(nil, cerr)
			return
		}
		if ctrl == stores.ControlHuman {
			gate.Unlock()
			yield(nil, types.ErrSessionHandedOff)
			return
		}
		pre := NewPreemptor()
		if err := c.admitRun(cp.RunID, pre); err != nil {
			gate.Unlock()
			yield(nil, err)
			return
		}
		consumed, err := resumer.ConsumeIf(ctx, t, cp, r)
		if err != nil {
			c.dropRun(cp.RunID, pre)
			gate.Unlock()
			yield(nil, err)
			return
		}
		if ownApproval && r.Verdict == stores.VerdictApprove {
			for i := range env.Approvals {
				if !approverRecorded(env.Approvals[i], approver) {
					env.Approvals[i].ApprovedBy = append(slices.Clone(env.Approvals[i].ApprovedBy), approver)
				}
			}
			if len(settledResults) == 0 {
				if rerr := markAskReady(&st); rerr != nil {
					c.dropRun(cp.RunID, pre)
					gate.Unlock()
					yield(nil, rerr)
					return
				}
			}
		}
		// The lease is bound to the exact token the checkpoint carried: a
		// newer suspension refuses here instead of being replaced. The
		// consumption above stays recorded, and a later recovery pass
		// completes the decision exactly once.
		lease, err := fenced.ResumingCheckpoint(credCtx, consumed.RunID, t, stores.LeaseTTL)
		if err != nil {
			c.dropRun(cp.RunID, pre)
			gate.Unlock()
			yield(nil, err)
			return
		}
		// A resumed run is tracked like a sent run: Cancel finds it on
		// the live map before the store, and every exit path — including
		// a preparation failure past the lease — clears the entry.
		untrack := c.track(cp.SessionID, consumed.RunID)
		gate.Unlock()
		defer untrack()
		// A preparation failure past this point never reaches the drive, so
		// nothing else will release the lease: the run finishes Failed
		// instead of sitting Resuming behind a live lease.
		prepFail := func(err error) {
			lc := NewLifecycle(c.verifyOptions([]LifecycleOption{WithLifecycleRuns(c.runs, lease), WithLifecycleNoticeEndpoint(c.noticeEndpoint), WithLifecycleApprovalPolicy(c.policySrc), WithLifecycleToolSpecs(c.toolSpecs)})...)
			if ferr := lc.finishRun(credCtx, runtime.State{}, stores.Failed, nil, types.StopFailed); ferr != nil {
				err = fmt.Errorf("release resumed lease: %w", errors.Join(err, ferr))
			}
			c.dropRun(cp.RunID, pre)
			yield(nil, err)
		}
		// The resumed run drives a fresh runtime over the resolved
		// configuration; the phase it advances from lives in the
		// checkpointed state, never in a reused runtime.
		rt = c.rt
		ag := runtime.AgentRun{}
		// Replay honours the snapshot the first execution observed: a
		// key the current provider no longer reports at its recorded
		// value fails the replay before any model call.
		if c.flags != nil && len(st.Flags) > 0 {
			if aerr := AssertFlags(map[string]any(st.Flags), c.flags, types.FlagContext{
				Tenant:  cp.Originator.Tenant,
				Subject: cp.Originator.Subject,
				Session: cp.SessionID,
				Flow:    c.spec,
			}); aerr != nil {
				prepFail(aerr)
				return
			}
		}
		// The decision mutates st first: WithLifecycleResumeState copies
		// the state, so options built before applyResume would replay the
		// undelivered pending calls and never advance. The results append
		// after the session head: a suspension checkpoint can carry a
		// version older than what the session log holds by then.
		if h.Version > st.HistoryVersion {
			st.HistoryVersion = h.Version
		}
		if ownApproval && r.Verdict == stores.VerdictApprove {
			if aerr := appendReceipts(credCtx, c.log, h, consumed.RunID, env, &st, r.ScopeTTL > 0); aerr != nil {
				prepFail(aerr)
				return
			}
			if r.ScopeTTL > 0 {
				at := time.Now().UTC()
				if aerr := storeScopedGrants(credCtx, c.approvalGrants, c.consolidationAudit, cp.SessionID, consumed.RunID, c.spec, cp.Originator, approver, env, r.ScopeTTL, at); aerr != nil {
					prepFail(aerr)
					return
				}
			}
		}
		chainResume := cp.Child != ""
		if !chainResume {
			if len(settledResults) > 0 {
				if aerr := advanceSettledResume(&st, settledResults); aerr != nil {
					prepFail(aerr)
					return
				}
			} else if aerr := applyResume(credCtx, c.log, cp.SessionID, &st, r, c.lifecycleRedaction()); aerr != nil {
				prepFail(aerr)
				return
			}
		}
		credCtx = types.WithApproval(credCtx, types.Approval{Approver: approver, At: time.Now().UTC()})
		credCtx = withDecisionApprover(credCtx, approver)
		if ownApproval && r.Verdict == stores.VerdictApprove {
			credCtx = withApprovedCalls(credCtx, approvedCalls(env, approver))
		}
		// The approval lineage rides on every resumed drive, whichever
		// context the driver derives from: the foreign and native resume
		// builders descend from credCtx, and the plain conversation drives
		// from runCtx. A drive that lost the approver would gate the
		// approved replay as a fresh ask.
		runCtx := credCtx
		var ledger *chains.LimitsState
		switch {
		case c.foreignRun != nil:
			// The drive's working history is reloaded after the decision,
			// exactly as the native path reloads it.
			hDrive, derr := authorizeSessionWrite(ctx, c.log, cp.SessionID, approver)
			if derr != nil {
				prepFail(derr)
				return
			}
			// The cumulative admission accounting the checkpoint carries
			// seeds the resumed drive: recorded identities replay on
			// prepaid slots, and the total restores once per fresh ledger.
			if st.Foreign != nil {
				credCtx = withForeignProgress(credCtx, st.Foreign)
			}
			// Admission records key on the run id: a resumed drive
			// records and replays under the run it resumes.
			if ri, ok := types.RunInfoFrom(credCtx); !ok || ri.RunID == "" {
				if !ok {
					ri = types.RunInfo{SessionID: cp.SessionID}
				}
				ri.RunID = consumed.RunID
				ri.DefinitionVersion = env.Run.DefinitionVersion
				credCtx = types.WithRunInfo(credCtx, ri)
			}
			rctx, nrt, nag, nled, berr := c.foreignRun(credCtx, cp.SessionID, hDrive, seed, seedTokens, nil)
			if berr != nil {
				prepFail(berr)
				return
			}
			runCtx, rt, ag, ledger = rctx, nrt, nag, nled
			restoreTokenWarnings(ledger, env)
		case c.newResumeRun != nil:
			// The drive's working history is reloaded after the decision:
			// it must carry the results the decision appended, or the
			// resumed model turn re-issues settled calls.
			hDrive, derr := authorizeSessionWrite(ctx, c.log, cp.SessionID, approver)
			if derr != nil {
				prepFail(derr)
				return
			}
			rctx, nrt, nag, nled, berr := c.newResumeRun(credCtx, cp.SessionID, hDrive, seed, seedTokens)
			if berr != nil {
				prepFail(berr)
				return
			}
			runCtx, rt, ag, ledger = rctx, nrt, nag, nled
			if p := progressStateFrom(rctx); p != nil {
				if progress := resumeProgress(ctx, c.runs, consumed.RunID, env); progress != nil {
					p.loaded = true
					p.turn = progress.Turn
					p.admitted = recordedIDs(progress.AdmittedCalls)
				}
			}
			restoreTokenWarnings(ledger, env)
		}
		// A resumed level runs under the budget recorded at suspension,
		// never under a re-derivation.
		if env.Budget != nil {
			runCtx = types.WithRunBudget(runCtx, types.RunBudget(*env.Budget))
			// The ledger must enforce the recorded wall clock too: a
			// fresh one would re-derive from the configured limit and
			// over-grant past the inherited budget. The cap applies in
			// place: the drive keeps its seeded tally.
			if env.Budget.WallClock > 0 && ledger != nil {
				ledger.InheritWall(env.Budget.WallClock, time.Now())
			}
		}
		if chainResume {
			head, herr := chainResumeHead(&st)
			if herr != nil {
				prepFail(herr)
				return
			}
			children := chainResumeChildren(&st, head, cp.Child)
			var settledChild bool
			var inner *types.SuspendError
			for _, ch := range children {
				var target types.Tool
				for _, tl := range ag.Tools {
					if tl.Spec().Name == ch.call.Name {
						target = tl
						break
					}
				}
				if target == nil {
					prepFail(fmt.Errorf("resume: tool %q is not registered on the resumed run: %w", ch.call.Name, types.ErrCheckpointIncompatible))
					return
				}
				sr, ok := target.(subflowResumer)
				if !ok {
					prepFail(fmt.Errorf("resume: tool %q cannot resume a child flow: %w", ch.call.Name, types.ErrCheckpointIncompatible))
					return
				}
				out, cerr := sr.ResumeChild(runCtx, ch.token, r)
				if se, ok := errors.AsType[*types.SuspendError](cerr); ok {
					if berr := bindSuspendedChild(&st, ch.call.ID, se.Token); berr != nil {
						prepFail(berr)
						return
					}
					inner = se
					break
				}
				if cerr != nil {
					prepFail(cerr)
					return
				}
				// Pin the child's post-resume spend on the run row before
				// the result becomes durable: a crash after the append
				// leaves a durable settlement the next recovery skips,
				// and that recovery seeds from this row rather than the
				// stale suspend-time total.
				if ledger != nil {
					var progress *stores.RunProgress
					if c.newResumeRun != nil {
						progress = resumeProgress(ctx, c.runs, consumed.RunID, env)
					}
					if serr := recordSettledSpend(ctx, c.runs, lease, ledger, progress); serr != nil {
						prepFail(fmt.Errorf("resume: record settled child spend: %w", serr))
						return
					}
				}
				res := types.ToolResult{
					Outcome: types.Succeeded,
					Content: []types.Block{types.Text{Text: string(out)}},
				}
				if aerr := settleChainResult(credCtx, c.log, cp.SessionID, &st, ch.call, res, c.lifecycleRedaction()); aerr != nil {
					prepFail(aerr)
					return
				}
				settledChild = true
			}
			if settledChild {
				// The settle appended the child's result after the run
				// builders snapshotted the history: rebuild the drive so
				// the model turn sees the settled call and never re-issues
				// it.
				hDrive, derr := authorizeSessionWrite(ctx, c.log, cp.SessionID, approver)
				if derr != nil {
					prepFail(derr)
					return
				}
				if c.foreignRun != nil {
					rctx, nrt, nag, nled, berr := c.foreignRun(withResumeLedgerReuse(runCtx), cp.SessionID, hDrive, seed, seedTokens, nil)
					if berr != nil {
						prepFail(berr)
						return
					}
					runCtx, rt, ag, ledger = rctx, nrt, nag, nled
					restoreTokenWarnings(ledger, env)
				} else if c.newResumeRun != nil {
					rctx, nrt, nag, nled, berr := c.newResumeRun(withResumeLedgerReuse(runCtx), cp.SessionID, hDrive, seed, seedTokens)
					if berr != nil {
						prepFail(berr)
						return
					}
					runCtx, rt, ag, ledger = rctx, nrt, nag, nled
					restoreTokenWarnings(ledger, env)
				}
			}
			if inner != nil {
				rt = &chainSuspendRuntime{Runtime: rt, sig: inner}
			}
		}
		// The resumed drive carries the original run's identity: the gate
		// reads the run's principal scopes from ctx, and a zero run would
		// hard-deny every replayed call the approver already granted. The
		// identity comes from the checkpoint and the run row, never from
		// the caller.
		info := types.RunInfo{
			Flow:      c.spec,
			SessionID: cp.SessionID,
			RunID:     consumed.RunID,
			Turn:      st.Turn,
			Principal: cp.Originator,
		}
		if rf, ok := c.runs.(runFinder); ok {
			if run, ferr := rf.ByID(ctx, consumed.RunID); ferr == nil {
				info.RootRunID = run.RootRunID
				info.ParentRunID = run.ParentRunID
				info.Depth = run.Depth
				info.Mode = run.Mode
			}
		}
		if prev, ok := types.RunInfoFrom(runCtx); ok {
			info.PromptName = prev.PromptName
			info.PromptVersion = prev.PromptVersion
		}
		info.DefinitionVersion = env.Run.DefinitionVersion
		runCtx = types.WithRunInfo(runCtx, info)
		var unresolved []types.CallKey
		if c.verifier != nil && c.journal != nil {
			var rerr error
			unresolved, rerr = reconcileJournalUnknowns(runCtx, cp.SessionID, c.journal, c.verifier, &st)
			if rerr != nil {
				prepFail(rerr)
				return
			}
		}
		opts := []LifecycleOption{
			WithLifecycleRuns(c.runs, lease),
			WithLifecycleSession(cp.SessionID),
			WithLifecycleFlow(c.spec),
			WithLifecycleResidency(c.tenant.Residency),
			WithLifecycleNoticeEndpoint(c.noticeEndpoint),
			WithLifecycleOriginator(cp.Originator),
			WithLifecycleResumeState(st),
			WithLifecycleSandboxHandles(c.stack.sandboxHandles),
		}
		// The restore runs before the re-drive: the resumed run's tools
		// must see the workspace state the checkpoint matches, and a
		// refused restore never re-drives.
		if rerr := c.stack.restoreWorkspace(runCtx, cp.SessionID, &cp); rerr != nil {
			prepFail(rerr)
			return
		}
		if ledger != nil {
			opts = append(opts, WithLifecycleLedger(ledger))
		}
		if c.policySrc != nil {
			opts = append(opts, WithLifecycleApprovalPolicy(c.policySrc))
		}
		if c.verifier != nil {
			opts = append(opts, WithLifecycleVerify(c.verifier))
		}
		if c.journal != nil {
			opts = append(opts, WithLifecycleJournal(c.journal))
		}
		if c.telemetry != nil {
			opts = append(opts, WithLifecycleTelemetry(c.telemetry))
		}
		if len(unresolved) > 0 {
			opts = append(opts, WithLifecycleUncertain(func(runtime.State) []types.CallKey {
				return append([]types.CallKey(nil), unresolved...)
			}))
		}
		if c.toolSpecs != nil {
			opts = append(opts, WithLifecycleToolSpecs(c.toolSpecs))
		}
		if c.log != nil {
			opts = append(opts, WithLifecycleAppender(c.lifecycleRedaction().appender(c.log, cp.SessionID)))
		}
		if b := c.lifecycleRedaction(); b.redactor != nil {
			opts = append(opts, WithLifecycleRedaction(b.redactor, b.policy, b.maps, cp.SessionID))
		}
		if c.cps != nil {
			ag.Save = c.cps.Put
		}
		if len(st.Pending) > 0 {
			runCtx = withPendingReplay(runCtx)
		}
		lc := NewLifecycle(opts...)
		for ev, err := range c.runPrepared(runCtx, lease, lc, rt, ag, pre) {
			if !yield(ev, err) {
				return
			}
		}
	}
}

// chainChildResume pairs a parked child call slot with the child token
// that resumes it.
type chainChildResume struct {
	call  types.ToolUse
	token types.ResumeToken
}

// chainResumeChildren lists every parked child the checkpoint binds: the
// selected head slot and, in batch call order, every other slot whose
// child token was persisted. A legacy single-call checkpoint carries only
// the head and its checkpoint token.
func chainResumeChildren(st *runtime.State, head types.ToolUse, headToken types.ResumeToken) []chainChildResume {
	b, err := decodeNativeBackend(*st)
	if err != nil || b.Driver == nil || b.Driver.Batch == nil {
		return []chainChildResume{{call: head, token: headToken}}
	}
	batch := b.Driver.Batch
	children := make([]chainChildResume, 0, len(batch.Calls))
	foundHead := false
	for _, cu := range batch.Calls {
		token := batch.ChildTokens[cu.ID]
		if cu.ID == head.ID {
			foundHead = true
			if headToken != "" {
				token = headToken
			}
		}
		if token == "" {
			continue
		}
		children = append(children, chainChildResume{call: cu, token: token})
	}
	if !foundHead && headToken != "" {
		children = append([]chainChildResume{{call: head, token: headToken}}, children...)
	}
	return children
}

// chainResumeHead names the pending call a child checkpoint settles: the
// slot its binding names, or the single call a legacy driver record
// carries. A multi-call checkpoint always carries its slot binding; without
// one the driver cannot tell which child parked and refuses the resume.
func chainResumeHead(st *runtime.State) (types.ToolUse, error) {
	b, err := decodeNativeBackend(*st)
	if err == nil && b.Driver != nil && b.Driver.Batch != nil {
		batch := b.Driver.Batch
		if id := batch.SuspendedCall; id != "" {
			for _, cu := range batch.Calls {
				if cu.ID == id {
					return cu, nil
				}
			}
			return types.ToolUse{}, fmt.Errorf("%w: suspended call %q has no batch slot", types.ErrCheckpointIncompatible, id)
		}
		if len(batch.Calls) > 1 {
			return types.ToolUse{}, fmt.Errorf("%w: multi-call child checkpoint without a suspended call binding", types.ErrCheckpointIncompatible)
		}
	}
	if len(st.Pending) == 1 {
		return st.Pending[0], nil
	}
	if err != nil || b.Driver == nil || b.Driver.Batch == nil || len(b.Driver.Batch.Calls) != 1 {
		return types.ToolUse{}, fmt.Errorf("resume: child checkpoint without exactly one pending call: %w", types.ErrCheckpointIncompatible)
	}
	return b.Driver.Batch.Calls[0], nil
}

// chainSuspendRuntime re-suspends the resumed drive once with the inner
// token a child resume surfaced, before the runtime's own first step.
type chainSuspendRuntime struct {
	runtime.Runtime
	sig *types.SuspendError
}

func (r *chainSuspendRuntime) Step(ctx context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
	if r.sig != nil {
		sig := r.sig
		r.sig = nil
		return st, nil, runtime.Continue, sig
	}
	return r.Runtime.Step(ctx, st)
}

// applyEdit builds the edited active request: arguments replaced, the
// argument generation advanced once, its recorded approvals cleared. The
// editing principal must submit a separate approval for the new generation,
// and the queue tail keeps its arguments and results. The configured
// redaction pass tokenizes the edited arguments before both checkpoint
// representations encode them.
func applyEdit(ctx context.Context, env checkpointEnvelope, cp stores.Checkpoint, r stores.ResumeInput, redaction redactionBundle, specs func(string) (types.ToolSpec, bool)) (stores.Checkpoint, error) {
	if env.Generation == ^uint64(0) {
		return stores.Checkpoint{}, fmt.Errorf("resume: argument generation exhausted: %w", types.ErrCheckpointIncompatible)
	}
	if len(env.Approvals) == 0 || len(env.State.Pending) == 0 {
		return stores.Checkpoint{}, fmt.Errorf("resume: edit without an active ask: %w", types.ErrCheckpointIncompatible)
	}
	call := env.Approvals[0].Call
	call.Args = json.RawMessage(r.Args)
	fingerprint := env.Approvals[0].Fingerprint
	if redaction.enabled() {
		redacted, err := redaction.redactBlocks(ctx, cp.SessionID, []types.Block{call})
		if err != nil {
			return stores.Checkpoint{}, err
		}
		redactedCall, ok := redacted[0].(types.ToolUse)
		if !ok {
			return stores.Checkpoint{}, fmt.Errorf("redact edited approval: %s became %T", call.Name, redacted[0])
		}
		call = redactedCall
		spec := types.ToolSpec{Name: call.Name}
		if specs != nil {
			if s, ok := specs(call.Name); ok {
				spec = s
			}
		}
		fingerprint = ToolFingerprint(spec, json.RawMessage(call.Args))
	}
	env.Generation++
	env.Approvals[0].Call = call
	env.Approvals[0].Fingerprint = fingerprint
	env.Approvals[0].ApprovedBy = nil
	head := env.State.Pending[0]
	head.Args = call.Args
	env.State.Pending[0] = head
	data, err := encodeCheckpoint(env)
	if err != nil {
		return stores.Checkpoint{}, err
	}
	next := cloneCheckpoint(cp)
	next.Data = data
	return next, nil
}

// approvalCompletes reports whether this approval, joined with the
// recorded ones that still qualify under the current policy, brings the
// active ask to the quorum the current policy sets. A recorded vote the
// current policy no longer admits does not count toward the quorum.
func approvalCompletes(env checkpointEnvelope, pols []permission.ApprovalPolicy, approver, originator types.Principal) bool {
	if len(env.Approvals) == 0 {
		// No persisted approvals means no active ask: the checkpoint
		// suspends without approval-controlled calls, so any approval
		// decision consumes it.
		return true
	}
	ap := env.Approvals[0]
	var pol permission.ApprovalPolicy
	if len(pols) > 0 {
		pol = pols[0]
	}
	count := 0
	for _, vote := range ap.ApprovedBy {
		if checkpointEligibility(ap, pol, vote, originator) == nil {
			count++
		}
	}
	if !approverRecorded(ap, approver) {
		count++
	}
	return count >= approveQuorum(ap, pol)
}

// cloneCheckpoint copies a checkpoint snapshot so a pending update never
// aliases store-owned bytes.
func cloneCheckpoint(cp stores.Checkpoint) stores.Checkpoint {
	next := cp
	next.Data = slices.Clone(cp.Data)
	return next
}

// appendReceipts records one trusted receipt per approval-controlled call
// that reached its quorum, keyed by run, generation and call id. A scoped
// approval carries its scope onto the receipt; the resume path is the only
// one that holds scope context.
func appendReceipts(ctx context.Context, log stores.SessionLog, h stores.History, runID string, env checkpointEnvelope, st *runtime.State, scoped bool) error {
	if log == nil {
		return nil
	}
	var rcpts []approvalReceipt
	for _, ap := range env.Approvals {
		if len(ap.ApprovedBy) == 0 {
			continue
		}
		rcpts = append(rcpts, approvalReceipt{
			RunID:      runID,
			Generation: env.Generation,
			CallID:     ap.Call.ID,
			Tool:       ap.Call.Name,
			Args:       slices.Clone(ap.Call.Args),
			Approvers:  slices.Clone(ap.ApprovedBy),
			Scoped:     scoped,
		})
	}
	ver, err := appendReceiptMessages(ctx, log, env.Run.SessionID, h, rcpts)
	if err != nil {
		return err
	}
	if ver != h.Version {
		st.HistoryVersion = ver
	}
	return nil
}

// advanceSettledResume reconciles a checkpointed state with results that
// are already durable in the session history: the settled calls leave the
// pending queue and native batch slots take their recorded result.
func advanceSettledResume(st *runtime.State, settled map[string]types.ToolResult) error {
	if len(settled) == 0 {
		return nil
	}
	b, berr := decodeNativeBackend(*st)
	nativeBatch := berr == nil && b.Driver != nil && b.Driver.Batch != nil
	if len(st.Pending) == 0 && !nativeBatch {
		return nil
	}
	settleSlot := func(id string, res types.ToolResult) error {
		if !nativeBatch {
			return nil
		}
		slot := -1
		for i, cu := range b.Driver.Batch.Calls {
			if cu.ID == id {
				slot = i
				break
			}
		}
		if slot < 0 {
			return fmt.Errorf("%w: settled call %q has no batch slot", types.ErrCheckpointIncompatible, id)
		}
		if cur := b.Driver.Batch.Results[slot]; cur.ID != "" && cur.ID != res.ID {
			return fmt.Errorf("%w: batch slot for %q names call %q", types.ErrCheckpointIncompatible, id, cur.ID)
		}
		b.Driver.Batch.Results[slot] = res
		if b.Driver.Batch.SuspendedCall == id {
			b.Driver.Batch.SuspendedCall = ""
		}
		delete(b.Driver.Batch.ChildTokens, id)
		delete(b.Driver.Batch.Pending, id)
		return nil
	}
	remaining := make([]types.ToolUse, 0, len(st.Pending))
	seen := make(map[string]bool, len(settled))
	for _, call := range st.Pending {
		res, ok := settled[call.ID]
		if !ok {
			remaining = append(remaining, call)
			continue
		}
		if err := settleSlot(call.ID, res); err != nil {
			return err
		}
		seen[call.ID] = true
	}
	if nativeBatch {
		for _, cu := range b.Driver.Batch.Calls {
			if seen[cu.ID] {
				continue
			}
			res, ok := settled[cu.ID]
			if !ok {
				continue
			}
			if err := settleSlot(cu.ID, res); err != nil {
				return err
			}
		}
		b.Driver.Batch.Ready = false
		if len(remaining) > 0 {
			if entry, ok := b.Driver.Batch.Pending[remaining[0].ID]; ok {
				b.Driver.Batch.Taints = slices.Clone(entry.Taints)
			} else {
				b.Driver.Batch.Taints = nil
			}
		} else {
			b.Driver.Batch.Taints = nil
		}
		enc, err := encodeNativeBackend(b)
		if err != nil {
			return err
		}
		st.Backend = enc
	}
	if len(remaining) == 0 {
		st.Pending = nil
	} else {
		st.Pending = remaining
	}
	return nil
}

// applyResume replays the decision into the state a checkpoint carries: a
// rejection becomes the pending calls' permanent error result, a delivery
// becomes their tool result, edited arguments replace the pending calls'
// arguments. An approval appends nothing — the approved call executes on
// replay under the approval already in ctx, and every other reserved call
// stays unexecuted (the batch protocol's reservation seam).
func applyResume(ctx context.Context, log stores.SessionLog, sessionID string, st *runtime.State, r stores.ResumeInput, redaction redactionBundle) error {
	if log == nil {
		return nil
	}
	switch {
	case r.Verdict == stores.VerdictReject:
		subject := ""
		if r.Approver != nil {
			subject = r.Approver.Subject
		}
		if len(st.Pending) == 0 {
			return nil
		}
		res := types.ToolResult{
			Outcome: types.Failed,
			Error: &types.ToolError{
				Kind:    types.Permanent,
				Message: runtime.NotExecutedPrefix + "rejected by " + subject,
			},
		}
		// A native driver record carries the batch slots, so only the
		// active ask settles and the queue tail keeps its own decision.
		// A backend without one rejects the whole queue as before.
		if b, derr := decodeNativeBackend(*st); derr == nil && b.Driver != nil && b.Driver.Batch != nil {
			res.ID = st.Pending[0].ID
			if log != nil {
				msg := types.Message{ID: resultID(st.Turn) + "-" + res.ID, Role: types.RoleUser, Blocks: []types.Block{res}}
				msg = stampResumeSettlement(ctx, msg)
				ver, err := redaction.appendMessages(ctx, log, sessionID, st.HistoryVersion, msg)
				if err != nil {
					return err
				}
				st.HistoryVersion = ver
			}
			return settleNativePending(st, res)
		}
		return appendResumeResults(ctx, log, sessionID, st, res, redaction)
	case r.Verdict == stores.VerdictEdit && len(r.Args) > 0:
		if len(st.Pending) == 0 {
			return nil
		}
		head := st.Pending[0]
		head.Args = json.RawMessage(r.Args)
		st.Pending[0] = head
		// The driver record carries the batch slots: the edited arguments
		// must land there too, or the next decode of the state re-derives
		// the call the edit superseded. The queue tail keeps its own
		// arguments and decisions, matching live edit semantics.
		if b, derr := decodeNativeBackend(*st); derr == nil && b.Driver != nil && b.Driver.Batch != nil {
			for i, cu := range b.Driver.Batch.Calls {
				if cu.ID != head.ID {
					continue
				}
				cu.Args = head.Args
				b.Driver.Batch.Calls[i] = cu
			}
			enc, encErr := encodeNativeBackend(b)
			if encErr != nil {
				return encErr
			}
			st.Backend = enc
		}
		return nil
	case len(r.Data) > 0:
		res := types.ToolResult{
			Outcome: types.Succeeded,
			Content: []types.Block{types.Text{Text: string(r.Data)}},
		}
		// The delivered calls leave the pending queue into history; their
		// native batch slots settle with them, or the resumed drive reads
		// the driver record as a never-started batch and executes the calls
		// a second time.
		settled := make(map[string]types.ToolResult, len(st.Pending))
		for _, use := range st.Pending {
			delivered := res
			delivered.ID = use.ID
			settled[use.ID] = delivered
		}
		if err := appendResumeResults(ctx, log, sessionID, st, res, redaction); err != nil {
			return err
		}
		return advanceSettledResume(st, settled)
	}
	return nil
}

// settleChainResult binds a resumed child's outcome to the exact suspended
// call, fills its native batch slot, clears the suspension marker, removes
// the call's pending decision and retains the queue tail, then appends only
// the settled call's result once; settled siblings already persisted at the
// child suspension stay exactly once.
func settleChainResult(ctx context.Context, log stores.SessionLog, sessionID string, st *runtime.State, head types.ToolUse, res types.ToolResult, redaction redactionBundle) error {
	res.ID = head.ID
	b, berr := decodeNativeBackend(*st)
	if berr == nil && b.Driver != nil && b.Driver.Batch != nil {
		if err := advanceSettledResume(st, map[string]types.ToolResult{head.ID: res}); err != nil {
			return err
		}
		msg := types.Message{Role: types.RoleAssistant, Blocks: []types.Block{res}}
		msg = stampResumeSettlement(ctx, msg)
		ver, err := redaction.appendMessages(ctx, log, sessionID, st.HistoryVersion, msg)
		if err != nil {
			return err
		}
		st.HistoryVersion = ver
		return nil
	}
	return appendResumeResults(ctx, log, sessionID, st, res, redaction)
}

// appendResumeResults appends one result per pending call in call order and
// advances the state's history version.
func appendResumeResults(ctx context.Context, log stores.SessionLog, sessionID string, st *runtime.State, res types.ToolResult, redaction redactionBundle) error {
	if len(st.Pending) == 0 {
		return nil
	}
	msg := types.Message{Role: types.RoleAssistant}
	for _, use := range st.Pending {
		res.ID = use.ID
		msg.Blocks = append(msg.Blocks, res)
	}
	msg = stampResumeSettlement(ctx, msg)
	ver, err := redaction.appendMessages(ctx, log, sessionID, st.HistoryVersion, msg)
	if err != nil {
		return err
	}
	st.HistoryVersion = ver
	// The pending calls settled into results; a replay that kept them
	// would execute them a second time.
	st.Pending = nil
	return nil
}

// Resume refuses on a plain function flow: a function cannot suspend, so
// there is nothing to resume (flow.not-suspendable). The conversation path
// owns the resume entry point.
func (f *flowFunc[In, Out]) Resume(context.Context, types.ResumeToken, stores.ResumeInput) (Out, error) {
	var zero Out
	return zero, types.ErrNotSuspendable
}
