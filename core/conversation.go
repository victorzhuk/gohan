package gohan

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"sync"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// Conversation is the streaming face of an agent session. Send and Cancel
// carry the run lifecycle; Continue, Resume and Steer extend it in rows
// 23.3 and 23.4.
type Conversation interface {
	Send(ctx context.Context, sessionID string, msg Message) iter.Seq2[Event, error]
	Continue(ctx context.Context, sessionID string) iter.Seq2[Event, error]
	Resume(ctx context.Context, t ResumeToken, r stores.ResumeInput) iter.Seq2[Event, error]
	Attach(ctx context.Context, runID string, afterSeq int64) iter.Seq2[Event, error]
	Cancel(ctx context.Context, sessionID string) error
	Steer(ctx context.Context, sessionID string, msg Message) error
	// ActiveRun reports the id of the run the session currently drives:
	// state Running or Resuming with a live lease. Anything else,
	// including a suspended, terminal or lease-expired run, reports
	// types.ErrRunNotActive without an id.
	ActiveRun(ctx context.Context, sessionID string) (string, error)
}

// SessionControlReader is the optional per-session control read on a
// session log. A log without it reports ControlAgent.
type SessionControlReader interface {
	Control(ctx context.Context, sessionID string) (stores.SessionControl, error)
}

// sessionControl reads the session's control state once per entry: Send,
// Continue and Resume share one store read, and a log without the read
// runs under agent control.
func (c *conversation) sessionControl(ctx context.Context, sessionID string) (stores.SessionControl, error) {
	r, ok := c.log.(SessionControlReader)
	if !ok {
		return stores.ControlAgent, nil
	}
	return r.Control(ctx, sessionID)
}

// SessionRunFinder is the optional per-session run lookup on a runs store.
// It lets Cancel reach a run another pod started; without it only runs
// this process started are cancellable.
type SessionRunFinder interface {
	RunForSession(ctx context.Context, sessionID string) (stores.Run, error)
}

var (
	errConversationRuns     = errors.New("gohan: conversation needs a runs store")
	errConversationEvents   = errors.New("gohan: conversation needs an event log")
	errShadowRequiresNative = errors.New("gohan: shadow mode needs a native conversation")
)

type conversation struct {
	spec  string
	rt    runtime.Runtime
	stack *Stack
	// newRun builds one run's native runtime and effect pair after the
	// run's lease is acquired; nil keeps the fixed foreign runtime.
	newRun func(ctx context.Context, sessionID string, lease stores.Lease, input []Message) (context.Context, runtime.AgentRun, error)
	// newResumeRun builds the same governed pair for a resumed run: a
	// fresh runtime over the resolved configuration, the restored
	// history and a ledger seeded from what the run record reports as
	// spent. nil keeps the fixed foreign runtime.
	newResumeRun func(ctx context.Context, sessionID string, hist stores.History, seed float64, tokens int64) (context.Context, runtime.Runtime, runtime.AgentRun, *chains.LimitsState, error)
	// foreignRun builds one run's governed wiring for a registered
	// foreign-runtime flow: the run-scoped ledger, the governed model,
	// tools and assembler, and a fresh backend runtime. A zero
	// hist.Version makes the builder load the session history itself;
	// input rides only a send.
	foreignRun         func(ctx context.Context, sessionID string, hist stores.History, seed float64, tokens int64, input []Message) (context.Context, runtime.Runtime, runtime.AgentRun, *chains.LimitsState, error)
	log                stores.SessionLog
	runs               stores.Runs
	events             stores.EventLog
	cps                stores.Checkpoints
	outputs            stores.OutputStore
	redactor           types.Redactor
	redactionPolicy    types.RedactionPolicy
	redactionMaps      stores.RedactionMaps
	creds              types.CredentialSource
	policySrc          permission.ApprovalPolicySource
	approvalGrants     permission.GrantStore
	toolSpecs          func(name string) (types.ToolSpec, bool)
	verifier           types.Verifier
	journal            stores.Journal
	consolidator       MemoryConsolidator
	consolidationAudit stores.AuditLog
	evaluator          RunEvaluator
	telemetry          types.Telemetry
	detached           bool
	wall               time.Duration
	// stall bounds how long the attached consumer may take no event
	// before the run preempts at its next safe point; zero disables
	// detection.
	stall time.Duration
	// stallAction selects what a run does when the consumer stall guard
	// fires; the zero action preempts.
	stallAction StallAction

	// noticeEndpoint overrides the tenant notice endpoint for this
	// conversation's runs only; delivery still rides the stack's egress
	// client.
	noticeEndpoint string

	allowAnonymous bool
	tenant         types.Tenant
	titleProfile   string
	// recipeModel is the conversation-level injection seam existing tests
	// use to resolve a recipe call directly; generation itself runs
	// through titleGenerate, which only a build-time hook binds.
	recipeModel   func(profile string) (RecipeCall, error)
	titleGenerate TitleFunc
	titleMu       sync.Mutex
	titled        map[string]bool
	flags         types.Flags
	frozen        map[string]any
	releaseID     string
	variant       string
	variantFlag   string
	shadow        bool

	mu       sync.Mutex
	live     map[string]*string
	tracking map[string]*trackToken
	waiters  map[string]map[chan struct{}]struct{}

	// admissionGates is the stack-less fallback for a conversation built
	// without a Stack: one stripe per session serializes control
	// transitions with admission exactly as the stack gates do.
	admissionGates [sessionGateStripes]sync.Mutex
}

// bindStack binds the stack-scoped state every constructor shares before
// its option loop: the shutdown admission stack, the tenant, the title
// profile and the frozen flag snapshot. Each constructor calls it before
// reading per-flow configuration, so both flows admit runs against the
// same stack.
func (c *conversation) bindStack(stack *Stack) {
	c.stack = stack
	c.tenant = stack.Tenant()
	c.titleProfile = stack.titleProfile
	c.titleGenerate = stack.titleGenerate
	c.flags = stack.flags
	c.frozen = stack.frozen
	c.releaseID = stack.releaseID
	c.variant = stack.variant
	c.variantFlag = stack.variantFlag
	c.shadow = stack.shadow
}

// admitRun registers a starting run with the stack's shutdown admission;
// without a stack nothing refuses the run.
func (c *conversation) admitRun(runID string, pre *Preemptor) error {
	if c.stack == nil {
		return nil
	}
	return c.stack.beginRun(runID, pre)
}

// dropRun clears the registration of one admission that was refused or
// failed before its drive could land at a safe point.
func (c *conversation) dropRun(runID string, pre *Preemptor) {
	if c.stack == nil {
		return
	}
	c.stack.endRun(runID, pre)
}

// effectiveStores collects the store ports the conversation actually runs
// against after its options applied, so residency checks the overrides too.
func (c *conversation) effectiveStores() stores.Stores {
	return stores.Stores{
		SessionLog:    c.log,
		Runs:          c.runs,
		Checkpoints:   c.cps,
		OutputStore:   c.outputs,
		EventLog:      c.events,
		Journal:       c.journal,
		RedactionMaps: c.redactionMaps,
		Audit:         c.consolidationAudit,
	}
}

// ConversationOption configures a Conversation built by NewConversation.
type ConversationOption func(*conversation)

// WithConversationRuns binds the runs store the conversation starts runs
// and posts signals against.
func WithConversationRuns(r stores.Runs) ConversationOption {
	return func(c *conversation) { c.runs = r }
}

// WithConversationEventLog binds the event log Send records the run's
// events into and reattachment reads from.
func WithConversationEventLog(l stores.EventLog) ConversationOption {
	return func(c *conversation) { c.events = l }
}

// OnStall selects what a run does when its consumer takes no event for
// RunLimits.ConsumerStall. The zero action preempts; StallDetach stops
// attached delivery and continues the run detached, so it needs an event
// log a reattaching client can read.
func OnStall(action StallAction) ConversationOption {
	return func(c *conversation) { c.stallAction = action }
}

// WithConversationToolSpecs binds the registered tool-spec lookup a
// HumanApproval suspension resolves each pending call's declaration
// through.
func WithConversationToolSpecs(lookup func(name string) (types.ToolSpec, bool)) ConversationOption {
	return func(c *conversation) { c.toolSpecs = lookup }
}

// verifyOptions appends the verifier and journal the lifecycle's Unknown
// reconciliation needs; each binding is independent, matching the
// resume path's guards.
func (c *conversation) verifyOptions(opts []LifecycleOption) []LifecycleOption {
	if c.verifier != nil {
		opts = append(opts, WithLifecycleVerify(c.verifier))
	}
	if c.journal != nil {
		opts = append(opts, WithLifecycleJournal(c.journal))
	}
	return opts
}

// NewConversation builds the streaming conversation for spec over rt.
// The flow spec names this constructor agent.NewConversation; no agent
// package exists in the M0 package table, so the driver freezes the name.
func NewConversation(stack *Stack, spec string, rt runtime.Runtime, opts ...ConversationOption) (Conversation, error) {
	c := &conversation{spec: spec, rt: rt, live: map[string]*string{}}
	if stack != nil {
		if stack.shadow {
			return nil, errShadowRequiresNative
		}
		c.stack = stack
		c.tenant = stack.Tenant()
		c.log = stack.stores.SessionLog
		c.creds = stack.credentials
		c.policySrc = stack.approvalPolicy
		c.redactionMaps = stack.stores.RedactionMaps
		c.outputs = stack.stores.OutputStore
		if cfg := stack.native[spec]; cfg != nil {
			c.redactor = cfg.redactor
			c.redactionPolicy = cfg.redactionPolicy
		}
		c.consolidator = stack.consolidation(spec)
		c.consolidationAudit = stack.stores.Audit
		c.evaluator = stack.evaluator
		c.allowAnonymous = stack.allowAnonymous
		c.telemetry = stack.telemetry
		c.titleProfile = stack.titleProfile
		c.titleGenerate = stack.titleGenerate
		c.recipeModel = stack.RecipeModel
		c.flags = stack.flags
		c.frozen = stack.frozen
		c.releaseID = stack.releaseID
		c.variant = stack.variant
		c.variantFlag = stack.variantFlag
		c.shadow = stack.shadow
		if l, ok := stack.Limits(spec); ok {
			c.wall = l.MaxWallClock
			c.stall = l.ConsumerStall
		}
	}
	for _, opt := range opts {
		opt(c)
	}
	if err := checkResidency(c.tenant, c.effectiveStores(), nil); err != nil {
		return nil, err
	}
	if c.runs == nil {
		return nil, errConversationRuns
	}
	if c.detached && c.events == nil {
		return nil, errDetachedNoLog
	}
	if c.detached && (stack == nil || stack.Notifier() == nil) {
		logger := slog.Default()
		if stack != nil {
			logger = stack.logger
		}
		logger.Warn("detached flow has no notifier; notices stay in the runs outbox until a dispatcher delivers them", "flow", spec)
	}
	if c.stallAction == StallDetach && c.events == nil {
		return nil, errDetachedNoLog
	}
	if c.events == nil {
		return nil, errConversationEvents
	}
	return c, nil
}

// Send appends the user message and streams one run. The run's lease is
// acquired before history loads or the input is appended, so a refused
// send costs no append and a duplicate operation id reattaches to the
// recorded run's events. A session under human control appends without
// acquiring a run. A sub-flow child that is lent a run drives it instead
// of acquiring one.
func (c *conversation) Send(ctx context.Context, sessionID string, msg Message) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		if err := requirePrincipal(ctx, c.allowAnonymous); err != nil {
			yield(nil, err)
			return
		}
		if err := rejectReservedMeta([]types.Message{msg}); err != nil {
			yield(nil, err)
			return
		}
		if err := c.checkAnonymousSession(ctx, sessionID); err != nil {
			yield(nil, err)
			return
		}
		// The control state is read under the session gate and held
		// through track, or a takeover could interleave between the read
		// and lease admission: an admission ordered after the human
		// transition starts no run, and one ordered before it is tracked
		// for TakeOver to cancel.
		gate := c.sessionGate(sessionID)
		gate.Lock()
		ctrl, err := c.sessionControl(ctx, sessionID)
		if err != nil {
			gate.Unlock()
			yield(nil, err)
			return
		}
		if ctrl == stores.ControlHuman && !c.shadow {
			gate.Unlock()
			hist, err := c.load(ctx, sessionID)
			if err != nil {
				yield(nil, err)
				return
			}
			stored, err := c.redactMessages(ctx, sessionID, []types.Message{msg})
			if err != nil {
				yield(nil, err)
				return
			}
			if _, err := c.log.Append(ctx, sessionID, hist.Version, stored...); err != nil {
				yield(nil, err)
				return
			}
			yield(types.Done{Reason: types.StopHandedOff}, nil)
			return
		}
		key, _ := IdempotencyKey(ctx)
		cr := c.adoptedChildRun(ctx, sessionID, key)
		runID := ""
		var lease stores.Lease
		if cr != nil {
			runID, lease = cr.info.RunID, cr.cell.get()
		} else {
			var rerr error
			runID, rerr = newRunID()
			if rerr != nil {
				gate.Unlock()
				yield(nil, rerr)
				return
			}
		}
		pre := NewPreemptor()
		if err := c.admitRun(runID, pre); err != nil {
			gate.Unlock()
			yield(nil, err)
			return
		}
		if cr == nil {
			var serr error
			lease, serr = c.runs.Start(ctx, stores.Run{
				SessionID:      c.shadowSession(sessionID, runID),
				RunID:          runID,
				Flow:           c.spec,
				OperationID:    key,
				Mode:           c.runMode(),
				NoticeEndpoint: c.noticeEndpoint,
			}, stores.LeaseTTL)
			if serr != nil {
				c.dropRun(runID, pre)
				gate.Unlock()
				var exists stores.OperationExistsError
				if errors.As(serr, &exists) {
					if aerr := c.authorizeReplay(ctx, sessionID, exists.RunID); aerr != nil {
						yield(nil, aerr)
						return
					}
					c.reattach(ctx, exists.RunID, yield)
					return
				}
				yield(nil, serr)
				return
			}
		}
		untrack := c.track(sessionID, runID)
		gate.Unlock()
		ctx = c.runIdentityCtx(ctx, runID, sessionID)
		if cr != nil {
			ctx = types.WithSink(withAdoptedRun(ctx, cr), dropSink{})
		}
		if !c.appendInput(ctx, lease, sessionID, msg, untrack, yield) {
			c.dropRun(runID, pre)
			return
		}
		if c.detached {
			go func() {
				runCtx, cancel := detachedContext(detachedDriveCtx(ctx), c.wall)
				defer cancel()
				defer untrack()
				hb := StartStreamHeartbeat(runCtx, c.runs, lease, 0)
				runCtx = c.resolveDetachedCredential(runCtx)
				lease = hb.Stop()
				if herr := hb.Err(); herr != nil {
					slog.WarnContext(runCtx, "detached run lost its lease during preparation", "session", sessionID, "run", lease.RunID, "err", herr)
					c.dropRun(runID, pre)
					return
				}
				if err := runCtx.Err(); err != nil {
					c.failDetachedPrep(runCtx, lease, sessionID, err)
					c.dropRun(runID, pre)
					return
				}
				c.stream(runCtx, lease, sessionID, []Message{msg}, pre, func(Event, error) bool { return true })
			}()
			return
		}
		defer untrack()
		c.stream(ctx, lease, sessionID, []Message{msg}, pre, yield)
	}
}

// failDetachedPrep closes a detached run whose preparation ended before a
// drive started. The terminal write keeps the run from sitting behind a
// live lease; the caller clears the admission registration after it lands.
func (c *conversation) failDetachedPrep(ctx context.Context, lease stores.Lease, sessionID string, cause error) {
	originator, hasOriginator := PrincipalFrom(ctx)
	lc := NewLifecycle(c.lifecycleOptions(ctx, c.shadowSession(sessionID, lease.RunID), lease, originator, hasOriginator)...)
	if ferr := lc.finishRun(ctx, runtime.State{}, stores.Failed, nil, types.StopFailed); ferr != nil {
		slog.WarnContext(ctx, "detached run preparation failure could not finish the run", "session", sessionID, "run", lease.RunID, "err", ferr)
		return
	}
	c.failRun(ctx, lease, 0, func(Event, error) bool { return true }, fmt.Errorf("detached run %s: preparation: %w", lease.RunID, cause))
}

// adoptedChildRun reports the call-boundary run this send takes over, or
// nil when the send must acquire its own root run. Ambient identity alone
// never qualifies: the private capability, the boundary's identity, its
// session and its principal must all agree with this conversation's stack.
// The claim is spent only by a qualifying send, and a failed send after it
// starts a root run, because one row has one driver.
func (c *conversation) adoptedChildRun(ctx context.Context, sessionID, key string) *childRun {
	cr := childRunFrom(ctx)
	if cr == nil {
		return nil
	}
	a, hasInfo := types.RunInfoFrom(ctx)
	p, hasPrincipal := types.PrincipalFrom(ctx)
	switch {
	case !hasInfo, !hasPrincipal,
		cr.stack != c.stack, !sameStore(cr.runs, c.runs),
		a.RunID != cr.info.RunID, a.RootRunID != cr.info.RootRunID,
		a.ParentRunID != cr.info.ParentRunID, a.Depth != cr.info.Depth,
		p.Tenant != cr.principal.Tenant, p.Subject != cr.principal.Subject,
		!sameScopes(p.Scopes, cr.principal.Scopes),
		sessionID != cr.info.SessionID, key != "",
		c.detached, c.shadow, c.stallAction == StallDetach,
		c.runMode() != cr.info.Mode:
		return nil
	}
	if !cr.claim() {
		return nil
	}
	return cr
}

// runIdentityCtx replaces the drive context's run identity with the run
// the conversation just acquired: the gate and journal read it from the
// context, and a caller-supplied ambient RunInfo must not survive. An
// acquired run roots its own tree; an adopted run keeps the root its
// call boundary gave it.
func (c *conversation) runIdentityCtx(ctx context.Context, runID, sessionID string) context.Context {
	info := types.RunInfo{
		Flow:      c.spec,
		SessionID: sessionID,
		RunID:     runID,
		RootRunID: runID,
		Mode:      c.runMode(),
		ReleaseID: c.releaseID,
		Residency: c.tenant.Residency,
	}
	if c.stack != nil {
		if v, ok := c.stack.DefinitionVersion(c.spec); ok {
			info.DefinitionVersion = v
		}
	}
	if p, ok := types.PrincipalFrom(ctx); ok {
		info.Principal = p
	}
	if a, ok := types.RunInfoFrom(ctx); ok {
		// A run keeps the tree identity its parent gave it; only a
		// fresh run roots its own tree.
		if a.RunID == runID {
			info.RootRunID = a.RootRunID
			if info.RootRunID == "" {
				info.RootRunID = runID
			}
			info.ParentRunID = a.ParentRunID
			info.Depth = a.Depth
		}
		// Cost attribution follows the caller's tags even though the run
		// identity itself is rebuilt; identity must not survive, tags may.
		info.CostTags = a.CostTags
		if c.shadow && a.CostTags.Feature != "" {
			info.CostTags.Feature += "/shadow"
		}
	}
	if c.flags != nil && len(c.frozen) > 0 {
		snap, err := SnapshotFlags(ctx, c.flags, types.FlagContext{
			Tenant:  info.Principal.Tenant,
			Subject: info.Principal.Subject,
			Session: sessionID,
			Flow:    c.spec,
		}, c.frozen)
		if err != nil {
			slog.WarnContext(ctx, "flag snapshot failed", "session", sessionID, "run", runID, "err", err)
		} else {
			info.Flags = snap
		}
		if info.Mode != types.Shadow && c.consolidationAudit != nil {
			rec := stores.AuditRecord{
				Kind:      stores.AuditRunStarted,
				SessionID: sessionID,
				RunID:     runID,
				RootRunID: info.RootRunID,
				Flow:      c.spec,
				ReleaseID: info.ReleaseID,
				Variant:   c.resolveVariant(info.Flags),
				Tenant:    info.Principal.Tenant,
				Subject:   info.Principal.Subject,
			}
			if len(info.Flags) > 0 {
				if b, jerr := json.Marshal(info.Flags); jerr == nil {
					rec.Reason = string(b)
				}
			}
			if aerr := c.consolidationAudit.Append(ctx, rec); aerr != nil {
				slog.WarnContext(ctx, "run-start audit failed", "session", sessionID, "run", runID, "err", aerr)
			}
		}
	}
	info.Variant = c.resolveVariant(info.Flags)
	return types.WithRunInfo(ctx, info)
}

// auditPromptRunStart appends the run-start record a prompt-referencing run
// owns when the flags path appended none. A failed append is logged and
// never aborts the run.
func (c *conversation) auditPromptRunStart(ctx context.Context, info types.RunInfo) {
	rec := stores.AuditRecord{
		Kind:          stores.AuditRunStarted,
		SessionID:     info.SessionID,
		RunID:         info.RunID,
		RootRunID:     info.RootRunID,
		Flow:          c.spec,
		ReleaseID:     info.ReleaseID,
		Variant:       info.Variant,
		Tenant:        info.Principal.Tenant,
		Subject:       info.Principal.Subject,
		PromptName:    info.PromptName,
		PromptVersion: info.PromptVersion,
	}
	if err := c.consolidationAudit.Append(ctx, rec); err != nil {
		slog.WarnContext(ctx, "prompt run-start audit failed", "session", info.SessionID, "run", info.RunID, "err", err)
	}
}

// resolveVariant resolves the variant a run carries: the frozen flag
// snapshot overrides the literal when the named flag is set.
func (c *conversation) resolveVariant(flags map[string]any) string {
	if c.variantFlag != "" {
		if v, ok := flags[c.variantFlag]; ok {
			return fmt.Sprint(v)
		}
	}
	return c.variant
}

// runMode reports the mode every run of this conversation carries.
func (c *conversation) runMode() types.RunMode {
	if c.shadow {
		return types.Shadow
	}
	return types.Primary
}

// shadowSession names the shadow session a shadow run appends to; the
// primary id keeps owning journal keys and history reads.
func (c *conversation) shadowSession(sessionID, runID string) string {
	if !c.shadow {
		return sessionID
	}
	return sessionID + "/shadow/" + runID
}

// appendInput loads the history and appends the acquired run's input under
// the lease it holds. A load or append failure closes the acquired run as
// Failed, so the caller never leaks an active lease, and reports false
// once the terminal error tuple is delivered. The session's live entry is
// cleared before either error returns, so the next send is gated only by
// the durable run lease.
func (c *conversation) appendInput(
	ctx context.Context,
	lease stores.Lease,
	sessionID string,
	msg Message,
	untrack func(),
	yield func(Event, error) bool,
) bool {
	appendSession := c.shadowSession(sessionID, lease.RunID)
	hist, err := c.load(ctx, appendSession)
	if err == nil {
		var stored []types.Message
		stored, err = c.redactMessages(ctx, sessionID, []types.Message{msg})
		if err == nil {
			if c.shadow {
				sinfo, _ := types.RunInfoFrom(ctx)
				sinfo.SessionID = appendSession
				ctx = types.WithRunInfo(ctx, sinfo)
			}
			err = c.spillInput(ctx, stored)
		}
		if err == nil {
			_, err = c.log.Append(ctx, appendSession, hist.Version, stored...)
		}
	}
	if err != nil {
		lc := NewLifecycle(c.verifyOptions([]LifecycleOption{lifecycleRuns(ctx, c.runs, lease), WithLifecycleNoticeEndpoint(c.noticeEndpoint), WithLifecycleApprovalPolicy(c.policySrc), WithLifecycleToolSpecs(c.toolSpecs)})...)
		if ferr := lc.finishRun(ctx, runtime.State{}, stores.Failed, nil, types.StopFailed); ferr != nil {
			err = ferr
		}
		untrack()
		yield(nil, err)
		return false
	}
	return true
}

// checkAnonymousSession keeps anonymous invocation off the session face:
// spec rule 1 permits it only for unowned function flows.
func (c *conversation) checkAnonymousSession(ctx context.Context, sessionID string) error {
	if _, ok := PrincipalFrom(ctx); ok {
		return nil
	}
	return fmt.Errorf("anonymous invocation: session %s: %w", sessionID, types.ErrSessionForbidden)
}

// Cancel posts SignalCancel to the session's run and returns once the runs
// store shows the run finished or the lease TTL elapsed. A lease
// inspection error, including a cancellation the probe reports, propagates
// without a second signal and without a bool-holder fallback; a caller
// cancellation observed between polls ends the wait without an
// inspection error.
func (c *conversation) Cancel(ctx context.Context, sessionID string) error {
	if err := requirePrincipal(ctx, c.allowAnonymous); err != nil {
		return err
	}
	if err := c.checkSteerOwner(ctx, sessionID); err != nil {
		return err
	}
	run, live := c.find(ctx, sessionID)
	if !live {
		return types.ErrRunNotActive
	}
	if err := c.runs.Signal(ctx, run.RunID, stores.Signal{Kind: stores.SignalCancel}); err != nil {
		return err
	}
	if run.Mode == types.Shadow {
		return nil
	}
	return waitLeaseDrop(ctx, c.runs, sessionID)
}

// waitLeaseDrop polls the session lease until the store releases it, the
// lease TTL elapses or ctx ends, and reports lease inspection failures.
// The SessionLeaseProbe wins over the bool holder and its error propagates
// without a bool fallback. The probe inspects on the caller's context: a
// cancellation it reports there is an inspection error and propagates,
// while a cancellation observed between polls ends the wait without one. A
// store with neither reader does not poll. The poll backs off from 1 ms to
// 50 ms, so a still-leased session costs bounded store traffic instead of
// a 1 ms spin.
func waitLeaseDrop(ctx context.Context, runs stores.Runs, sessionID string) error {
	probe, hasProbe := runs.(stores.SessionLeaseProbe)
	holder, hasHolder := runs.(stores.SessionLeaseHolder)
	if !hasProbe && !hasHolder {
		return nil
	}
	deadline := time.Now().Add(stores.LeaseTTL)
	delay := time.Millisecond
	for {
		if ctx.Err() != nil {
			return nil
		}
		var active bool
		if hasProbe {
			ok, err := probe.SessionLease(ctx, sessionID)
			if err != nil {
				return err
			}
			active = ok
		} else {
			active = holder.SessionLeaseActive(ctx, sessionID)
		}
		if !active {
			return nil
		}
		if !time.Now().Before(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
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

// ActiveRun reports the id of the run the session currently drives. The
// owner check matches Cancel's. A runs store with SessionRunFinder judges
// liveness on its own clock: its result is authoritative without a second
// check, and its id wins over a mismatched local candidate. A store
// without the finder
// answers a local entry through ByID and the shared active rule; one that
// can report neither keeps the local answer. A stale local entry, a
// suspended run and a terminal run all report types.ErrRunNotActive
// without an id.
func (c *conversation) ActiveRun(ctx context.Context, sessionID string) (string, error) {
	if err := requirePrincipal(ctx, c.allowAnonymous); err != nil {
		return "", err
	}
	if err := c.checkSteerOwner(ctx, sessionID); err != nil {
		return "", err
	}
	if f, ok := c.runs.(SessionRunFinder); ok {
		r, err := f.RunForSession(ctx, sessionID)
		if err != nil {
			return "", types.ErrRunNotActive
		}
		return r.RunID, nil
	}
	if runID := c.trackedRun(sessionID); runID != "" && c.runActive(ctx, runID) {
		return runID, nil
	}
	return "", types.ErrRunNotActive
}

// runActive validates a local live-map entry against the runs store when
// no SessionRunFinder can judge liveness: a store with ByID answers
// through the shared active rule, and one that can report neither keeps
// the local answer, matching the lookup Cancel performs.
func (c *conversation) runActive(ctx context.Context, runID string) bool {
	b, ok := c.runs.(interface {
		ByID(context.Context, string) (stores.Run, error)
	})
	if !ok {
		return true
	}
	r, err := b.ByID(ctx, runID)
	return err == nil && stores.RunActive(r, time.Now())
}

// find resolves the session's live run. A runs store that can name the
// session's active run is authoritative over local tracking; a shadow
// conversation keeps its local entry first because its runs live under the
// shadow session id while the caller names the primary session. Without a
// finder answer it falls back to this process's entry, the stack's sibling
// entry, and then the finder's result.
func (c *conversation) find(ctx context.Context, sessionID string) (stores.Run, bool) {
	if !c.shadow {
		if f, ok := c.runs.(SessionRunFinder); ok {
			r, err := f.RunForSession(ctx, sessionID)
			if err == nil && r.Mode == c.runMode() {
				return r, true
			}
		}
	}
	if runID := c.trackedRun(sessionID); runID != "" {
		// The live entry has no stored row, so the mode comes from this
		// conversation: a shadow cancel must not wait on the primary
		// session's lease.
		return stores.Run{SessionID: sessionID, RunID: runID, Mode: c.runMode()}, true
	}
	if c.stack != nil {
		if live, ok := c.stack.liveRun(sessionID); ok {
			return stores.Run{SessionID: sessionID, RunID: live.runID, Mode: live.mode}, true
		}
	}
	if c.shadow {
		if f, ok := c.runs.(SessionRunFinder); ok {
			r, err := f.RunForSession(ctx, sessionID)
			if err == nil {
				return r, true
			}
		}
	}
	return stores.Run{}, false
}

// stream drives the run under the lifecycle ordering, recording every
// event in the run's log as it is delivered.
func (c *conversation) stream(ctx context.Context, lease stores.Lease, sessionID string, input []Message, pre *Preemptor, yield func(Event, error) bool) {
	completed := false
	for ev, err := range c.run(ctx, lease, sessionID, input, pre) {
		if d, ok := ev.(types.Done); ok && err == nil && d.Reason == types.StopCompleted {
			completed = true
		}
		if !yield(ev, err) {
			return
		}
	}
	if completed && !c.shadow {
		go c.maybeTitle(ctx, sessionID)
	}
}

// relay records one event in the run's log before it is delivered. A record
// failure ends the stream with one terminal error tuple: a caller
// reattaching later would otherwise miss the event, and an error tuple is
// never followed by another tuple.
func (c *conversation) relay(ctx context.Context, runID string, ev Event, yield func(Event, error) bool) bool {
	return c.relayChild(ctx, runID, ev, nil, yield)
}

// relayChild records ev in the run's log; a non-nil child carries the nested
// run's identity, so the parent's record points at the run that emitted it.
func (c *conversation) relayChild(ctx context.Context, runID string, ev Event, child *types.EventMeta, yield func(Event, error) bool) bool {
	stored, err := c.redactEvent(ctx, ev)
	if err != nil {
		yield(nil, fmt.Errorf("redact event: %w", err))
		return false
	}
	meta := c.eventMeta(ctx, runID)
	if child != nil {
		meta.RootRunID = child.RootRunID
		meta.ParentRunID = child.ParentRunID
		meta.ChildRunID = child.RunID
		meta.Depth = child.Depth
		if child.Flow != "" {
			meta.Flow = child.Flow
		}
	}
	if err := c.events.Append(ctx, runID, stores.Event{Payload: stored, Meta: meta}); err != nil {
		yield(nil, fmt.Errorf("record event: %w", err))
		return false
	}
	if msg, ok := stored.(types.AssistantMessage); ok && c.outputs != nil {
		info, _ := types.RunInfoFrom(ctx)
		info.RunID = runID
		if _, err := c.outputs.Put(ctx, info, msg.Message.Blocks); err != nil {
			yield(nil, fmt.Errorf("store output: %w", err))
			return false
		}
	}
	c.notify(runID)
	return true
}

// splitChildEvent separates a sink-forwarded child payload from the nested
// run's identity; identity that matches the parent run needs no carrying.
func splitChildEvent(ev Event, parentRunID string) (Event, *types.EventMeta) {
	ce, ok := ev.(types.ChildEvent)
	if !ok {
		return ev, nil
	}
	if ce.Meta.RunID == "" || ce.Meta.RunID == parentRunID {
		return ce.Payload, nil
	}
	return ce.Payload, &ce.Meta
}

// eventMeta builds the meta an appended event carries from the ctx run
// info; the store stamps Seq and Time, so they stay zero here.
func (c *conversation) eventMeta(ctx context.Context, runID string) types.EventMeta {
	info, _ := types.RunInfoFrom(ctx)
	meta := RunMeta(info, 0, time.Time{})
	meta.RunID = runID
	return meta
}

// authorizeReplay verifies that the run recorded for a duplicate operation
// id belongs to the target session and that the caller owns that session
// before any recorded event is streamed. A missing run lookup, an absent
// run or a session mismatch fails closed as forbidden.
func (c *conversation) authorizeReplay(ctx context.Context, sessionID, runID string) error {
	byID, ok := c.runs.(runByIDReader)
	if !ok {
		return fmt.Errorf("replay run %s: run lookup is not wired: %w", runID, types.ErrSessionForbidden)
	}
	run, err := byID.ByID(ctx, runID)
	if err != nil {
		return fmt.Errorf("replay run %s: %w: %w", runID, err, types.ErrSessionForbidden)
	}
	if run.SessionID != sessionID && (!c.shadow || run.SessionID != c.shadowSession(sessionID, run.RunID)) {
		return fmt.Errorf("replay run %s: session %s does not match target %s: %w", runID, run.SessionID, sessionID, types.ErrSessionForbidden)
	}
	p, ok := PrincipalFrom(ctx)
	if !ok {
		return fmt.Errorf("replay session %s: %w", run.SessionID, types.ErrSessionForbidden)
	}
	_, err = authorizeSessionWrite(ctx, c.log, run.SessionID, p)
	return err
}

// reattach replays the recorded run's events from sequence 1.
func (c *conversation) reattach(ctx context.Context, runID string, yield func(Event, error) bool) {
	for e, err := range c.events.Read(ctx, runID, 0) {
		if err != nil {
			yield(nil, err)
			return
		}
		if !yield(e.Payload, nil) {
			return
		}
		switch e.Payload.(type) {
		case Done, TerminalError:
			return
		}
	}
}

func (c *conversation) load(ctx context.Context, sessionID string) (stores.History, error) {
	if c.log == nil {
		return stores.History{}, types.ErrSessionIndexRequired
	}
	h, err := c.log.Load(ctx, sessionID)
	if errors.Is(err, stores.ErrSessionNotFound) {
		// Send starts a session that does not exist yet; Append with
		// expectedVersion 0 creates it.
		return stores.History{}, nil
	}
	return h, err
}

// stackLiveRun is one conversation-admitted run a stack keeps visible to
// its sibling handles: the run id and the mode it was admitted under, so
// a shadow run never waits on the primary session's lease.
type stackLiveRun struct {
	runID string
	mode  types.RunMode
}

func (s *Stack) trackLive(sessionID, runID string, mode types.RunMode) func() {
	entry := &stackLiveRun{runID: runID, mode: mode}
	s.liveMu.Lock()
	if s.liveRuns == nil {
		s.liveRuns = make(map[string]*stackLiveRun)
	}
	s.liveRuns[sessionID] = entry
	s.liveMu.Unlock()
	return func() {
		s.liveMu.Lock()
		defer s.liveMu.Unlock()
		if s.liveRuns[sessionID] == entry {
			delete(s.liveRuns, sessionID)
		}
	}
}

func (s *Stack) liveRun(sessionID string) (stackLiveRun, bool) {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	entry, ok := s.liveRuns[sessionID]
	if !ok || entry == nil {
		return stackLiveRun{}, false
	}
	return *entry, true
}

// trackToken identifies one tracking registration. A run's worker claims it
// so the caller's iterator can end without clearing the entry the live run
// still needs; only the worker's completion releases it.
type trackToken struct {
	id        *string
	sessionID string
	runID     string
	worker    bool
	done      bool
	stack     func()
}

func (c *conversation) track(sessionID, runID string) func() {
	id := &runID
	tok := &trackToken{id: id, sessionID: sessionID, runID: runID}
	if c.stack != nil {
		tok.stack = c.stack.trackLive(sessionID, runID, c.runMode())
	}
	c.mu.Lock()
	if c.live == nil {
		c.live = map[string]*string{}
	}
	if c.tracking == nil {
		c.tracking = map[string]*trackToken{}
	}
	c.live[sessionID] = id
	c.tracking[sessionID] = tok
	c.mu.Unlock()

	// A resumed run can reuse the ID while the previous iterator unwinds.
	return func() { c.releaseTrack(tok, false) }
}

// claimTrack binds the session's tracking token to the run worker about to
// start. The returned release clears the entry when the worker finishes;
// an earlier caller-side release is a no-op once claimed.
func (c *conversation) claimTrack(ctx context.Context, runID string) func() {
	info, ok := types.RunInfoFrom(ctx)
	if !ok || info.SessionID == "" {
		return nil
	}
	c.mu.Lock()
	tok := c.tracking[info.SessionID]
	if tok == nil || tok.runID != runID || tok.done || c.live[info.SessionID] != tok.id {
		c.mu.Unlock()
		return nil
	}
	tok.worker = true
	c.mu.Unlock()
	return func() { c.releaseTrack(tok, true) }
}

func (c *conversation) releaseTrack(tok *trackToken, fromWorker bool) {
	c.mu.Lock()
	if tok.done {
		c.mu.Unlock()
		return
	}
	if tok.worker && !fromWorker {
		c.mu.Unlock()
		return
	}
	tok.done = true
	if c.live[tok.sessionID] == tok.id {
		delete(c.live, tok.sessionID)
	}
	if c.tracking[tok.sessionID] == tok {
		delete(c.tracking, tok.sessionID)
	}
	c.mu.Unlock()
	if tok.stack != nil {
		tok.stack()
	}
}

// tracks reports whether the session's live entry still names the run.
func (c *conversation) tracks(sessionID, runID string) bool {
	return runID != "" && c.trackedRun(sessionID) == runID
}

func (c *conversation) trackedRun(sessionID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if runID := c.live[sessionID]; runID != nil {
		return *runID
	}
	return ""
}

// spillInput writes oversized blob bytes into the content store before the
// input is persisted: the stored block keeps only the ref, so history never
// carries the payload and assembly resolves the upload per profile.
func (c *conversation) spillInput(ctx context.Context, msgs []types.Message) error {
	if c.outputs == nil {
		return nil
	}
	info, _ := types.RunInfoFrom(ctx)
	spill := func(b types.Block, data []byte) (types.Blob, error) {
		ref, err := c.outputs.Put(ctx, info, []types.Block{b})
		if err != nil {
			return types.Blob{}, fmt.Errorf("store input blob: %w", err)
		}
		sum := sha256.Sum256(data)
		return types.Blob{Ref: ref, SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(data))}, nil
	}
	for i := range msgs {
		for j, b := range msgs[i].Blocks {
			switch v := b.(type) {
			case types.Image:
				if len(v.Data) <= stores.InlineBlobBytes {
					continue
				}
				blob, err := spill(b, v.Data)
				if err != nil {
					return err
				}
				v.Blob, v.Data = blob, nil
				msgs[i].Blocks[j] = v
			case types.Audio:
				if len(v.Data) <= stores.InlineBlobBytes {
					continue
				}
				blob, err := spill(b, v.Data)
				if err != nil {
					return err
				}
				v.Blob, v.Data = blob, nil
				msgs[i].Blocks[j] = v
			case types.File:
				if len(v.Data) <= stores.InlineBlobBytes {
					continue
				}
				blob, err := spill(b, v.Data)
				if err != nil {
					return err
				}
				v.Blob, v.Data = blob, nil
				msgs[i].Blocks[j] = v
			}
		}
	}
	return nil
}

// newRunID mints a run id collision-resistant across processes: a
// process-local counter collides between pods over one runs store.
func newRunID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("mint run id: %w", err)
	}
	return "run-" + hex.EncodeToString(b[:]), nil
}
func (c *conversation) redactMessages(ctx context.Context, sessionID string, msgs []types.Message) ([]types.Message, error) {
	return redactMessagesWith(ctx, sessionID, msgs, c.redactor, c.redactionPolicy, c.redactionMaps)
}

// redactMessagesWith redacts message blocks under the redaction policy and
// merges the produced map into the session's stored map.
func redactMessagesWith(ctx context.Context, sessionID string, msgs []types.Message, redactor types.Redactor, policy types.RedactionPolicy, maps stores.RedactionMaps) ([]types.Message, error) {
	if redactor == nil || len(policy.Detectors) == 0 {
		return msgs, nil
	}
	info, _ := types.RunInfoFrom(ctx)
	info.SessionID = sessionID
	ctx = types.WithRunInfo(ctx, info)
	blocks := make([]types.Block, 0)
	for _, msg := range msgs {
		blocks = append(blocks, msg.Blocks...)
	}
	redacted, m, err := redactor.Redact(ctx, blocks, policy)
	if err != nil {
		return nil, fmt.Errorf("redact messages: %w", err)
	}
	if maps == nil {
		return nil, fmt.Errorf("redaction map store missing")
	}
	m, err = mergeRedactionMapWith(ctx, m, maps)
	if err != nil {
		return nil, err
	}
	if err := maps.Put(ctx, info.Principal.Tenant, sessionID, m); err != nil {
		return nil, fmt.Errorf("store redaction map: %w", err)
	}
	out := append([]types.Message(nil), msgs...)
	offset := 0
	for i := range out {
		n := len(out[i].Blocks)
		out[i].Blocks = append([]types.Block(nil), redacted[offset:offset+n]...)
		offset += n
	}
	return out, nil
}

func mergeRedactionMapWith(ctx context.Context, m types.RedactionMap, maps stores.RedactionMaps) (types.RedactionMap, error) {
	info, _ := types.RunInfoFrom(ctx)
	old, err := maps.Get(ctx, info.Principal.Tenant, info.SessionID)
	if err != nil && !errors.Is(err, stores.ErrRedactionMapNotFound) {
		return types.RedactionMap{}, fmt.Errorf("load redaction map: %w", err)
	}
	for token, entity := range old.Entries {
		if m.Entries == nil {
			m.Entries = make(map[string]types.Entity)
		}
		m.Entries[token] = entity
	}
	return m, nil
}

func (c *conversation) redactEvent(ctx context.Context, event Event) (Event, error) {
	return redactEventWith(ctx, event, c.redactor, c.redactionPolicy, c.redactionMaps)
}

// redactEventWith redacts one event's payloads under the redaction policy.
func redactEventWith(ctx context.Context, event Event, redactor types.Redactor, policy types.RedactionPolicy, maps stores.RedactionMaps) (Event, error) {
	if redactor == nil || len(policy.Detectors) == 0 {
		return event, nil
	}
	info, _ := types.RunInfoFrom(ctx)
	switch e := event.(type) {
	case types.TextDelta:
		msgs, err := redactMessagesWith(ctx, info.SessionID, []types.Message{{Blocks: []types.Block{types.Text{Text: e.Delta}}}}, redactor, policy, maps)
		if err != nil {
			return nil, err
		}
		if len(msgs[0].Blocks) > 0 {
			e.Delta = msgs[0].Blocks[0].(types.Text).Text
		}
		return e, nil
	case types.ReasoningDelta:
		msgs, err := redactMessagesWith(ctx, info.SessionID, []types.Message{{Blocks: []types.Block{types.Reasoning{Text: e.Delta}}}}, redactor, policy, maps)
		if err != nil {
			return nil, err
		}
		e.Delta = msgs[0].Blocks[0].(types.Reasoning).Text
		return e, nil
	case types.ResultDelta:
		msgs, err := redactMessagesWith(ctx, info.SessionID, []types.Message{{Blocks: []types.Block{types.Text{Text: e.Delta}}}}, redactor, policy, maps)
		if err != nil {
			return nil, err
		}
		e.Delta = msgs[0].Blocks[0].(types.Text).Text
		return e, nil
	case types.ToolArgsDelta:
		msgs, err := redactMessagesWith(ctx, info.SessionID, []types.Message{{Blocks: []types.Block{types.Text{Text: e.Delta}}}}, redactor, policy, maps)
		if err != nil {
			return nil, err
		}
		e.Delta = msgs[0].Blocks[0].(types.Text).Text
		return e, nil
	case types.AssistantMessage:
		out, err := redactMessagesWith(ctx, info.SessionID, []types.Message{e.Message}, redactor, policy, maps)
		if err != nil {
			return nil, err
		}
		e.Message = out[0]
		return e, nil
	case types.ToolStarted:
		out, err := redactMessagesWith(ctx, info.SessionID, []types.Message{{Blocks: []types.Block{e.Call}}}, redactor, policy, maps)
		if err != nil {
			return nil, err
		}
		e.Call = out[0].Blocks[0].(types.ToolUse)
		return e, nil
	case types.ToolFinished:
		out, err := redactMessagesWith(ctx, info.SessionID, []types.Message{{Blocks: []types.Block{e.Result}}}, redactor, policy, maps)
		if err != nil {
			return nil, err
		}
		e.Result = out[0].Blocks[0].(types.ToolResult)
		return e, nil
	case types.Suspended:
		return e, nil
	default:
		return event, nil
	}
}
