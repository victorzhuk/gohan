package gohan

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/internal/tokenbound"
)

// NewNativeConversation builds the streaming conversation for a registered
// native definition over stack. The name must resolve to a definition Build
// registered; an unknown name is refused before any invocation. The
// constructor binds the stack itself — shutdown admission, tenant, title
// profile and the frozen flag snapshot — before the option loop, so every
// run admits against the same stack. Every run gets its own runtime
// instance and its own accounting ledger, so
// concurrent sessions share neither runtime state nor spend.
func NewNativeConversation(stack *Stack, name string, opts ...ConversationOption) (Conversation, error) {
	cfg, err := nativeConversationConfig(stack, name)
	if err != nil {
		return nil, err
	}
	return newNativeConversationWithConfig(stack, name, cfg, opts...)
}

// NewNativeConversationWithTools builds a native conversation whose tool set is
// the resolved flow's tools plus the per-request tools. The resolved
// configuration is cloned; the stack's registered flow is untouched.
func NewNativeConversationWithTools(stack *Stack, name string, tools []types.Tool, opts ...ConversationOption) (Conversation, error) {
	base, err := nativeConversationConfig(stack, name)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(base.specs)+len(tools))
	for _, s := range base.specs {
		seen[s.Name] = struct{}{}
	}
	for _, t := range tools {
		spec := t.Spec()
		if _, dup := seen[spec.Name]; dup {
			return nil, fmt.Errorf("gohan: flow %q already registers tool %q", name, spec.Name)
		}
		seen[spec.Name] = struct{}{}
	}
	cfg := *base
	cfg.tools = append(slices.Clone(base.tools), tools...)
	extra := toolSpecs(tools)
	for i := range extra {
		extra[i].Capabilities.Exfil = types.DeriveExfil(extra[i])
	}
	cfg.specs = append(slices.Clone(base.specs), extra...)
	cfg.request.Tools = append(slices.Clone(base.request.Tools), extra...)
	if exfil, privateRead, untrusted := trifectaLegs(cfg.specs); exfil && privateRead && untrusted && base.taintPolicy == nil {
		return nil, types.ErrTaintTrifecta{Flow: name, Exfil: true, PrivateRead: true, Untrusted: true}
	}
	return newNativeConversationWithConfig(stack, name, &cfg, opts...)
}

func newNativeConversationWithConfig(stack *Stack, name string, cfg *resolvedNativeConfig, opts ...ConversationOption) (Conversation, error) {
	c := &conversation{spec: name, live: map[string]*string{}}
	c.bindStack(stack)
	c.log = stack.stores.SessionLog
	c.cps = stack.stores.Checkpoints
	c.creds = stack.credentials
	c.policySrc = stack.approvalPolicy
	c.approvalGrants = stack.approvalGrants
	c.allowAnonymous = stack.allowAnonymous
	c.telemetry = stack.telemetry
	if l, ok := stack.Limits(name); ok {
		c.wall = l.MaxWallClock
		c.stall = l.ConsumerStall
	}
	c.toolSpecs = specLookup(cfg.specs)
	c.verifier = stack.verifier
	c.journal = stack.stores.Journal
	c.outputs = stack.stores.OutputStore
	c.redactionMaps = stack.stores.RedactionMaps
	c.redactor = cfg.redactor
	c.redactionPolicy = cfg.redactionPolicy
	c.consolidator = stack.consolidation(name)
	c.consolidationAudit = stack.stores.Audit
	c.evaluator = stack.evaluator
	c.newRun = func(ctx context.Context, sessionID string, lease stores.Lease, input []Message) (context.Context, runtime.AgentRun, error) {
		ledger, inherited := chains.LimitsStateFrom(ctx)
		adopted := adoptedFrom(ctx)
		if !inherited || adopted == nil {
			// The adopted child keeps the boundary's ledger branch, so its
			// metered spend charges the parent's tree; every other run
			// allocates its own ledger.
			ledger = chains.NewLimitsState(chains.WithCostTelemetry(c.telemetry))
		}
		ctx = chains.WithLimitsState(ctx, ledger)
		limits := cfg.limits
		if adopted != nil {
			// An adopted child shares the parent's tree total, so the
			// parent's token bound governs the child as well, a zero
			// bound included.
			if parent, ok := chains.RunLimitsFrom(ctx); ok {
				limits.MaxTotalTokens = parent.MaxTotalTokens
			}
			if bound, ok := tokenbound.Bound(ctx); ok {
				limits.MaxTotalTokens = bound
			}
		}
		ctx = chains.WithRunLimits(ctx, limits)

		hist, err := c.load(ctx, sessionID)
		if err != nil {
			return ctx, runtime.AgentRun{}, err
		}
		ctx = c.loadSessionState(ctx, sessionID)

		ctx, ag, err := c.prepareNativeRun(ctx, cfg, sessionID, hist, ledger)
		if err != nil {
			return ctx, runtime.AgentRun{}, err
		}
		if p := progressStateFrom(ctx); p != nil {
			// A freshly started row carries no progress record yet; mark
			// the state seeded so the first write never reads the row
			// through the optional by-id surface.
			p.loaded = true
		}
		ag.Input = input
		return ctx, ag, nil
	}
	c.newResumeRun = func(ctx context.Context, sessionID string, hist stores.History, seed float64, tokens int64) (context.Context, runtime.Runtime, runtime.AgentRun, *chains.LimitsState, error) {
		ledger := chains.NewLimitsStateSeeded(seed, chains.WithCostTelemetry(c.telemetry), chains.WithSeedTokens(tokens))
		if parent, ok := chains.LimitsStateFrom(ctx); ok && parent != nil {
			// A rebuild of the same run's drive keeps the ledger the drive
			// already carries. A resumed child charges the tree its caller
			// is already settling against: admission and settlement see
			// the upstream total and the child's spend reaches it once.
			// The child row's own spend seeds the branch's attribution,
			// never the tree.
			if resumeLedgerReused(ctx) {
				ledger = parent
			} else {
				ledger = parent.ResumeBranch(seed, tokens)
			}
		}
		limits := cfg.limits
		if parent, ok := chains.RunLimitsFrom(ctx); ok {
			limits.MaxTotalTokens = parent.MaxTotalTokens
		}
		if bound, ok := tokenbound.Bound(ctx); ok {
			limits.MaxTotalTokens = bound
		}
		ctx = chains.WithLimitsState(ctx, ledger)
		ctx = chains.WithRunLimits(ctx, limits)
		ctx = c.loadSessionState(ctx, sessionID)

		ctx, ag, err := c.prepareNativeRun(ctx, cfg, sessionID, hist, ledger)
		if err != nil {
			return ctx, runtime.NewNative(), runtime.AgentRun{}, nil, err
		}
		return ctx, runtime.NewNative(), ag, ledger, nil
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
	if c.detached && stack.Notifier() == nil {
		stack.logger.Warn("detached flow has no notifier; notices stay in the runs outbox until a dispatcher delivers them", "flow", name)
	}
	if c.events == nil {
		return nil, errConversationEvents
	}
	return c, nil
}

// nativeConversationConfig resolves the configuration a native
// conversation runs over. A nil stack, a foreign registration and an
// unknown name are refused in that order.
func nativeConversationConfig(stack *Stack, name string) (*resolvedNativeConfig, error) {
	if stack == nil {
		return nil, fmt.Errorf("gohan: native conversation: no stack")
	}
	if _, foreign := stack.foreign[name]; foreign {
		return nil, fmt.Errorf("gohan: flow %q is registered foreign, not native", name)
	}
	cfg, ok := stack.resolvedNative(name)
	if !ok {
		return nil, fmt.Errorf("gohan: flow %q is not a registered native definition", name)
	}
	return cfg, nil
}

// prepareNativeRun builds the run one native conversation drive steps
// through: the resolved prompt, the shadow run's unwired compaction seams,
// the approval gate over the loaded history and the reservation that
// restores the durable admitted total on the ledger. The caller owns the
// ledger and the loaded history.
func (c *conversation) prepareNativeRun(ctx context.Context, cfg *resolvedNativeConfig, sessionID string, hist stores.History, ledger *chains.LimitsState) (context.Context, runtime.AgentRun, error) {
	tc := c.stack.nativeTurnConfig(cfg)
	if p := progressStateOf(tc); p != nil {
		p.store = c.runs
		if prev := progressStateFrom(ctx); prev != nil && prev.loaded && resumeLedgerReused(ctx) {
			// A same-run chain rebuild keeps the live progress already
			// seeded on the run context.
			p.loaded = true
			p.turn = prev.turn
			p.admitted = recordedIDs(prev.admitted)
		}
	}
	ctx = withNativeProgress(ctx, &tc)
	prctx, blocks, perr := c.stack.resolvePrompt(ctx, cfg, sessionID)
	if perr != nil {
		return ctx, runtime.AgentRun{}, perr
	}
	ctx = prctx
	if blocks != nil {
		tc.instruction = blocks
	}
	if info, ok := types.RunInfoFrom(ctx); ok && info.Mode == types.Shadow {
		// A shadow run never rewrites the primary history, so the
		// compaction stage and its publication seams stay unwired.
		tc.compactor = nil
		tc.compactionAppend = nil
		tc.compactionAudit = nil
		tc.compactionEvents = nil
		tc.compactionLoad = nil
	}
	tc.gate = nativeBatchGate(cfg, hist, c.approvalGrants)
	tc.reserve = restoringReserve(ledger, cfg.limits)
	return ctx, nativeAgentRun(tc, cfg, hist), nil
}

// nativeBatchGate wires the permission seam into the batch gate: every call
// is decided before the first one executes, an unknown tool denies, and the
// verdict projects onto the batch protocol's outcomes. A nil decider keeps
// the core default — read-only and idempotent calls pass, everything else
// asks; a decider error asks rather than widening permission.
func nativeBatchGate(cfg *resolvedNativeConfig, hist stores.History, grants ...permission.GrantStore) runtime.BatchGate {
	lookup := specLookup(cfg.specs)
	grant := receiptGrantCheck(hist)
	var scoped []func(context.Context, *permission.ToolInvocation) bool
	for _, g := range grants {
		if g != nil {
			scoped = append(scoped, scopeGrantCheck(g))
		}
	}
	return func(ctx context.Context, call types.ToolUse) runtime.BatchDecision {
		spec, ok := lookup(call.Name)
		if !ok {
			return runtime.BatchDecision{Outcome: runtime.BatchDeny, Reason: "unknown tool " + call.Name}
		}
		run, _ := RunInfoFrom(ctx)
		inv := &permission.ToolInvocation{Spec: spec, Call: call, Run: run}
		if a, ok := types.StepApprovalFrom(ctx); ok {
			inv.Step = &a
		}
		if run.Mode == types.Shadow && nativeEffectOf(cfg.tools)(call) != types.ReadOnly {
			// A shadow run never owes an approval for a call it never
			// executes: a live-control ask suspends into the terminal
			// shadow path, denies deny, and everything else settles
			// replayed or suppressed.
			if cfg.liveControl != nil {
				action, reason := cfg.liveControl(ctx, inv)
				if action == types.TaintDeny {
					return runtime.BatchDecision{Outcome: runtime.BatchDeny, Reason: reason}
				}
				if action == types.TaintAsk {
					return runtime.BatchDecision{Outcome: runtime.BatchAsk, Reason: reason}
				}
			}
			if cfg.taintPolicy != nil {
				action, taints := cfg.taintPolicy(ctx, inv.Spec, inv.Call.Args)
				switch action {
				case types.TaintDeny:
					reason := "denied by taint policy"
					if len(taints) > 0 {
						reason = types.TaintDenied{Arg: taints[0].Arg, Origins: taints[0].Origins}.Error()
					}
					return runtime.BatchDecision{Outcome: runtime.BatchTaintDenied, Reason: reason}
				case types.TaintAsk:
					return runtime.BatchDecision{Outcome: runtime.BatchAsk, Taints: taints}
				}
			}
			// A required step approval still owes the ask: the shadow
			// allow path must not bypass the definition's demand for
			// human approval.
			if inv.Step != nil && inv.Step.Required {
				return runtime.BatchDecision{Outcome: runtime.BatchAsk, Reason: "definition step requires approval"}
			}
			return runtime.BatchDecision{Outcome: runtime.BatchAllow}
		}
		granted := func(ctx context.Context, candidate *permission.ToolInvocation) bool {
			if grant(ctx, candidate) {
				return true
			}
			for _, check := range scoped {
				if check(ctx, candidate) {
					return true
				}
			}
			return false
		}
		opts := []permission.Option{
			permission.WithGrantCheck(granted),
			permission.WithReceiptCheck(grant),
			permission.WithControlWait(cfg.controlWait),
		}
		if cfg.taintPolicy != nil {
			opts = append(opts, permission.WithTaintHook(cfg.taintPolicy))
		}
		if cfg.liveControl != nil {
			opts = append(opts, permission.WithLiveControl(cfg.liveControl))
		}
		dec := permission.DecideCall(ctx, cfg.decider, inv, opts...)
		switch dec.Verdict {
		case permission.Allow:
			return runtime.BatchDecision{Outcome: runtime.BatchAllow}
		case permission.DenyVerdict:
			return runtime.BatchDecision{Outcome: runtime.BatchDeny, Reason: dec.Reason}
		case permission.TaintDenied:
			return runtime.BatchDecision{Outcome: runtime.BatchTaintDenied, Reason: dec.Reason}
		case permission.ControlWait:
			return runtime.BatchDecision{
				Outcome: runtime.BatchControlWait,
				Reason:  permission.ControlWaitReason,
				WakeAt:  time.Now().UTC().Add(cfg.controlWait),
			}
		default:
			return runtime.BatchDecision{Outcome: runtime.BatchAsk, Taints: dec.Taints}
		}
	}
}

func specLookup(specs []types.ToolSpec) func(string) (types.ToolSpec, bool) {
	byName := make(map[string]types.ToolSpec, len(specs))
	for _, s := range specs {
		byName[s.Name] = s
	}
	return func(name string) (types.ToolSpec, bool) {
		s, ok := byName[name]
		return s, ok
	}
}
