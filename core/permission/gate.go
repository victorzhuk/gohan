// Package permission gates tool calls: the scope check runs first and
// denies hard, an optional decider refines the verdict, and every Ask
// suspends the call for human approval. Core holds the gate skeleton and
// the approval contract; per-tier policies and grants are std/permission.
package permission

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// Verdict is a permission decision for one tool invocation.
type Verdict int

const (
	Allow Verdict = iota
	DenyVerdict
	Ask
	TaintDenied
	// ControlWait marks a live flag evaluation that is stale or from
	// default: the pending effect suspends with AwaitingControl.
	ControlWait
)

// Decision is the whole-call verdict the batch protocol reads before any
// call executes.
type Decision struct {
	Verdict Verdict
	// Reason states why the call was denied, without the tool prefix.
	Reason string
	Taints []types.ArgTaint
}

// ErrApprovalRequired marks a call the gate suspended for human approval.
var ErrApprovalRequired = errors.New("gohan: human approval required")

// AskError carries the invocation the gate suspended. The run layer turns
// it into a Suspended event with reason HumanApproval.
type AskError struct {
	Invocation *ToolInvocation
}

func (e *AskError) Error() string {
	return fmt.Sprintf("gohan: tool %q needs human approval", e.Invocation.Spec.Name)
}

func (e *AskError) Unwrap() error { return ErrApprovalRequired }

// ToolInvocation is the input the gate's decider sees. The run wiring
// supplies Spec and Run per call; Taints are filled by the taint hook when
// one is wired. Step names the definition step the call executes under,
// when one is wired in ctx.
type ToolInvocation struct {
	Spec   types.ToolSpec
	Call   types.ToolUse
	Run    types.RunInfo
	Taints []types.ArgTaint
	Step   *types.StepApproval
}

// Option configures the gate.
type Option func(*gate)

type gate struct {
	grantCheck    func(ctx context.Context, inv *ToolInvocation) bool
	receiptCheck  func(ctx context.Context, inv *ToolInvocation) bool
	decider       types.Decider[*ToolInvocation, Verdict]
	minConfidence float64
	taintHook     types.TaintHook
	liveControl   func(ctx context.Context, inv *ToolInvocation) (types.TaintAction, string)
	controlWait   time.Duration
	specLookup    func(name string) (types.ToolSpec, bool)
	runLookup     func(ctx context.Context) types.RunInfo
}

// MinConfidence asks whenever the decider's confidence falls below x. The
// default is 1, so only a certain decision lets a call through. A threshold
// outside [0, 1] or not finite falls back to the default.
func MinConfidence(x float64) Option {
	return func(g *gate) {
		if math.IsNaN(x) || math.IsInf(x, 0) || x < 0 || x > 1 {
			g.minConfidence = 1
			return
		}
		g.minConfidence = x
	}
}

// WithTaintHook installs the taint slot. The hook runs after the hard
// blocks and before the decider; a gate without one skips taint
// enforcement until std/taint ships its matcher.
func WithTaintHook(h types.TaintHook) Option {
	return func(g *gate) { g.taintHook = h }
}

// WithLiveControl installs the live-control slot. The check runs after the
// hard scope deny and before the taint hook, so a live flag can deny, force
// Ask or allow, but never widen a hard block, a taint deny or a registered
// capability. A check that returns TaintAsk with ControlWaitReason marks a
// stale or default evaluation: the gate suspends the pending call with
// AwaitingControl and arms the wake at the configured control wait.
func WithLiveControl(check func(ctx context.Context, inv *ToolInvocation) (types.TaintAction, string)) Option {
	return func(g *gate) { g.liveControl = check }
}

// ControlWaitReason is the reason a live control check pairs with TaintAsk
// to suspend the pending call with AwaitingControl instead of asking.
const ControlWaitReason = "awaiting-control"

// DefaultControlWait is the compatibility mirror of the std policy value
// std.ControlWait: the gate bounds an AwaitingControl suspension by it when
// no WithControlWait option is given. It must not be changed independently
// of std.ControlWait.
const DefaultControlWait = 5 * time.Minute

// WithControlWait sets how long the gate holds an AwaitingControl
// suspension before the pending call is denied and the run continues.
func WithControlWait(d time.Duration) Option {
	return func(g *gate) { g.controlWait = d }
}

// WithGrantCheck installs the session-grant slot. The check runs after the
// hard blocks and the taint policy, before the decider: a call the session
// already granted passes without asking. Only an explicit allow or an ask
// is satisfied by the grant; a deny-class verdict (DenyVerdict,
// TaintDenied) or a ControlWait the decider returns keeps winning over the
// recorded grant, and an undecided verdict asks instead of allowing by
// omission.
func WithGrantCheck(check func(ctx context.Context, inv *ToolInvocation) bool) Option {
	return func(g *gate) { g.grantCheck = check }
}

// WithReceiptCheck installs the approval-receipt slot. The check runs
// before the required-step ask and when the decider fails: a delivered
// approval receipt for this exact call satisfies a step-declared approval
// and an outage ask, while a standing grant still cannot.
func WithReceiptCheck(check func(ctx context.Context, inv *ToolInvocation) bool) Option {
	return func(g *gate) { g.receiptCheck = check }
}

// WithSpecLookup resolves the ToolSpec for a call. The registry is the
// assembled tool set, so a miss is an unknown tool and denies the call.
func WithSpecLookup(lookup func(name string) (types.ToolSpec, bool)) Option {
	return func(g *gate) { g.specLookup = lookup }
}

// WithRunInfo resolves the run a call belongs to. Outside a run the gate
// sees a zero RunInfo, whose principal holds no scopes.
func WithRunInfo(lookup func(ctx context.Context) types.RunInfo) Option {
	return func(g *gate) { g.runLookup = lookup }
}

// Gate builds the permission middleware for the tool chain.
func Gate(d types.Decider[*ToolInvocation, Verdict], opts ...Option) types.ToolMiddleware {
	return newGate(d, opts).middleware
}

func newGate(d types.Decider[*ToolInvocation, Verdict], opts []Option) *gate {
	g := &gate{
		decider:       d,
		minConfidence: 1,
		controlWait:   DefaultControlWait,
		specLookup:    func(string) (types.ToolSpec, bool) { return types.ToolSpec{}, false },
		runLookup:     func(context.Context) types.RunInfo { return types.RunInfo{} },
	}
	for _, opt := range opts {
		opt(g)
	}
	return g
}

// DecideCall resolves the verdict for one invocation without running it:
// missing scopes deny hard, the taint hook may deny or ask, and the
// decider (or the closed defaults) settle the rest. The batch protocol
// calls it for every call before the first one executes.
func DecideCall(ctx context.Context, d types.Decider[*ToolInvocation, Verdict], inv *ToolInvocation, opts ...Option) Decision {
	return newGate(d, opts).decideCall(ctx, inv)
}

func (g *gate) middleware(next types.ToolFunc) types.ToolFunc {
	return func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
		spec, ok := g.specLookup(call.Name)
		if !ok {
			return denied(call.Name, "unknown tool"), nil
		}
		inv := &ToolInvocation{Spec: spec, Call: call, Run: g.runLookup(ctx)}
		if a, ok := types.StepApprovalFrom(ctx); ok {
			inv.Step = &a
		}

		switch d := g.decideCall(ctx, inv); d.Verdict {
		case Allow:
			return next(ctx, call)
		case DenyVerdict:
			return denied(call.Name, d.Reason), nil
		case TaintDenied:
			return taintDenied(call.Name, d.Taints), nil
		case ControlWait:
			return types.ToolResult{}, &types.SuspendError{
				Reason: types.AwaitingControl,
				WakeAt: time.Now().UTC().Add(g.controlWait),
			}
		default:
			return types.ToolResult{}, &AskError{Invocation: inv}
		}
	}
}

// decideCall applies scope and live-deny checks, then the taint hook and decider.
// A broken decider asks — it must never widen permission.
func (g *gate) decideCall(ctx context.Context, inv *ToolInvocation) Decision {
	if missing := missingScopes(inv.Run.Principal.Scopes, inv.Spec.RequiredScopes); len(missing) > 0 {
		return Decision{Verdict: DenyVerdict, Reason: "missing scope " + strings.Join(missing, ", ")}
	}

	if g.liveControl != nil {
		action, reason := g.liveControl(ctx, inv)
		switch action {
		case types.TaintDeny:
			return Decision{Verdict: DenyVerdict, Reason: reason}
		case types.TaintAsk:
			if reason == ControlWaitReason {
				return Decision{Verdict: ControlWait, Reason: reason}
			}
			return Decision{Verdict: Ask}
		}
	}

	if g.taintHook != nil {
		action, taints := g.taintHook(ctx, inv.Spec, inv.Call.Args)
		inv.Taints = taints
		switch action {
		case types.TaintDeny:
			return Decision{Verdict: TaintDenied, Reason: taintReason(taints), Taints: taints}
		case types.TaintAsk:
			return Decision{Verdict: Ask, Taints: taints}
		}
	}

	// A required step approval asks regardless of the tool's effect; the
	// hard denies, taint denials and ControlWait above keep winning. A
	// delivered approval receipt for this exact call satisfies the step;
	// a standing scope grant does not.
	receipt := func() bool {
		return g.receiptCheck != nil && g.receiptCheck(ctx, inv)
	}
	if inv.Step != nil && inv.Step.Required && !receipt() {
		return Decision{Verdict: Ask}
	}

	granted := g.grantCheck != nil && g.grantCheck(ctx, inv)
	v, outage := g.decide(ctx, inv)
	switch {
	case v == DenyVerdict:
		return Decision{Verdict: v, Reason: "denied by policy"}
	case v == TaintDenied, v == ControlWait:
		// A standing grant only satisfies an ask: a deny-class verdict or
		// a live control wait keeps winning over the recorded grant.
		return Decision{Verdict: v}
	case v == Ask && outage && receipt():
		// A broken decider asks, but a delivered approval receipt for
		// this exact invocation proves the human approved it.
		return Decision{Verdict: Allow}
	case granted && v == Ask && !outage:
		return Decision{Verdict: Allow}
	default:
		return Decision{Verdict: v}
	}
}

func taintReason(taints []types.ArgTaint) string {
	if len(taints) == 0 {
		return "denied by taint policy"
	}
	t := taints[0]
	return types.TaintDenied{Arg: t.Arg, Origins: t.Origins}.Error()
}

// decide consults the decider. Without one the defaults are closed:
// ReadOnly and Idempotent pass, SideEffect asks. A decider failure asks and
// reports an outage — a broken decider must never widen permission, even
// under a standing grant. Non-finite or out-of-range confidence asks
// without reporting an outage.
func (g *gate) decide(ctx context.Context, inv *ToolInvocation) (Verdict, bool) {
	if g.decider == nil {
		if inv.Spec.Effect == types.SideEffect {
			return Ask, false
		}
		return Allow, false
	}
	tel := telemetryFrom(ctx)
	dctx, endDecide := startSpan(ctx, tel, "gohan.decide",
		types.String(types.KeyToolName, inv.Spec.Name),
	)
	d, err := g.decider.Decide(dctx, inv)
	if err != nil {
		endDecide(types.String(types.KeyRouterDecision, "ask"))
		return Ask, true
	}
	endDecide(types.String(types.KeyRouterDecision, verdictName(d.Value)), types.Float(types.KeyRouterConfidence, d.Confidence))
	if math.IsNaN(d.Confidence) || math.IsInf(d.Confidence, 0) || d.Confidence < 0 || d.Confidence > 1 {
		return Ask, false
	}
	if d.Confidence < g.minConfidence {
		return Ask, false
	}
	// The zero Verdict is Allow, so an unset decision would pass as an
	// allow wherever the confidence floor admits zero: an allow without
	// expressed confidence is undecided and asks.
	if d.Value == Allow && d.Confidence <= 0 {
		return Ask, false
	}
	return d.Value, false
}

func verdictName(v Verdict) string {
	switch v {
	case Allow:
		return "allow"
	case DenyVerdict:
		return "deny"
	case TaintDenied:
		return "taint_denied"
	case ControlWait:
		return "control_wait"
	default:
		return "ask"
	}
}

func telemetryFrom(ctx context.Context) types.Telemetry {
	return types.TelemetryFrom(ctx)
}

func startSpan(ctx context.Context, tel types.Telemetry, name string, attrs ...types.Attr) (context.Context, func(...types.Attr)) {
	if tel == nil {
		return ctx, func(...types.Attr) {}
	}
	return tel.StartSpan(ctx, name, attrs...)
}

func missingScopes(have, want []string) []string {
	var missing []string
	for _, w := range want {
		if !slices.Contains(have, w) {
			missing = append(missing, w)
		}
	}
	return missing
}

func denied(tool, reason string) types.ToolResult {
	return types.ToolResult{
		Outcome: types.Failed,
		Error:   &types.ToolError{Kind: types.Permanent, Message: fmt.Sprintf("tool %s denied: %s", tool, reason)},
	}
}

func taintDenied(tool string, taints []types.ArgTaint) types.ToolResult {
	if len(taints) == 0 {
		return denied(tool, "denied by taint policy")
	}
	t := taints[0]
	return types.ToolResult{
		Outcome: types.Failed,
		Error: &types.ToolError{
			Kind:    types.Permanent,
			Message: fmt.Sprintf("tool %s denied: %s", tool, types.TaintDenied{Arg: t.Arg, Origins: t.Origins}),
		},
	}
}
