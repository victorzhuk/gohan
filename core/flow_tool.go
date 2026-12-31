package gohan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	jsonv2 "encoding/json/v2"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/internal/tokenbound"
)

// effectName renders an effect for error messages.
func effectName(e types.Effect) string {
	switch e {
	case types.SideEffect:
		return "SideEffect"
	case types.Idempotent:
		return "Idempotent"
	default:
		return "ReadOnly"
	}
}

// subflowConfig carries the options FlowAsTool applies to one sub-flow
// tool: the description, the parent limits override, the child call
// bounds and the declared effect. A nil childEffect derives the effect
// from the child flow's registered tools; an opaque or unregistered
// child derives nothing and refuses construction until WithChildEffect
// declares one.
type subflowConfig struct {
	name        string
	desc        string
	parent      *types.RunLimits
	child       types.ChildLimits
	childEffect *types.Effect
}

// SubflowOption adjusts one FlowAsTool construction.
type SubflowOption func(*subflowConfig) error

// WithChildLimits bounds one sub-flow call: the declared wall clock, the
// cost share and the fixed share the child applies for.
func WithChildLimits(l types.ChildLimits) SubflowOption {
	return func(c *subflowConfig) error {
		c.child = l
		return nil
	}
}

// WithParentLimits overrides the parent run limits the call boundary
// would otherwise resolve from the calling flow's registered limits.
func WithParentLimits(l types.RunLimits) SubflowOption {
	return func(c *subflowConfig) error {
		c.parent = &l
		return nil
	}
}

// maxSpecEffect folds the strongest effect any registered tool declares.
func maxSpecEffect(specs []types.ToolSpec) types.Effect {
	e := types.ReadOnly
	for _, sp := range specs {
		e = max(e, sp.Effect)
	}
	return e
}

// derivedChildEffect reads the effect a known child derives: the
// strongest effect among its registered tools, with a ReadOnly floor for
// a registered child with no tools. Only a registered flowFunc is known;
// an opaque Flow or an unregistered name is not, and FlowAsTool refuses
// it until WithChildEffect declares an effect.
func (s *Stack) derivedChildEffect[In, Out any](f Flow[In, Out]) (types.Effect, bool) {
	ff, ok := f.(*flowFunc[In, Out])
	if !ok {
		return types.ReadOnly, false
	}
	c, ok := s.native[ff.name]
	if !ok {
		return types.ReadOnly, false
	}
	return maxSpecEffect(c.specs), true
}

func flowNameOf[In, Out any](f Flow[In, Out], fallback string) string {
	if ff, ok := f.(*flowFunc[In, Out]); ok {
		return ff.name
	}
	return fallback
}

// WithChildEffect declares the effect the sub-flow tool carries. An
// opaque or unregistered child needs it before construction succeeds,
// and on a known child it must not lower the floor the child derives
// from its registered tools.
func WithChildEffect(e types.Effect) SubflowOption {
	return func(c *subflowConfig) error {
		c.childEffect = &e
		return nil
	}
}

// WithDescription sets the model-facing description. An empty one is a
// construction error.
func WithDescription(desc string) SubflowOption {
	return func(c *subflowConfig) error {
		c.desc = desc
		return nil
	}
}

// FlowAsTool exposes a child flow as its parent's tool. The typed input
// is the only value that crosses into the child; the call boundary
// derives the child's budget from the parent's remaining budget, runs
// the child under its own tree identity and ledger branch, and charges
// the spend to the parent's tree.
func (s *Stack) FlowAsTool[In, Out any](name string, f Flow[In, Out], opts ...SubflowOption) (types.Tool, error) {
	cfg := subflowConfig{name: name}
	for _, opt := range opts {
		if err := opt(&cfg); err != nil {
			return nil, fmt.Errorf("gohan: subflow tool %s: %w", name, err)
		}
	}
	if cfg.desc == "" {
		return nil, fmt.Errorf("gohan: subflow tool %s requires a description", name)
	}
	derived, known := s.derivedChildEffect(f)
	effect := derived
	if cfg.childEffect != nil {
		if known && *cfg.childEffect < derived {
			return nil, fmt.Errorf("gohan: subflow tool %s: effect %s tightens below the child flow %s derived effect %s",
				name, effectName(*cfg.childEffect), flowNameOf(f, name), effectName(derived))
		}
		effect = *cfg.childEffect
	} else if !known {
		return nil, fmt.Errorf("gohan: subflow tool %s: child flow %s has no registered tools; declare its effect with WithChildEffect",
			name, flowNameOf(f, name))
	}
	inner, err := NewTool[In, Out](name, cfg.desc, func(ctx context.Context, in In) (Out, error) {
		return runSubflow(ctx, s, f, cfg, in)
	}, WithEffect(effect))
	if err != nil {
		return nil, err
	}
	return flowSubtool[In, Out]{tool: inner, f: f, cfg: cfg, stack: s}, nil
}

// flowSubtool delegates Spec to the inner tool and calls the child without
// the tool default timeout; it keeps the concrete child flow, the config and
// the stack, so a later slice can add a resume path.
type flowSubtool[In, Out any] struct {
	tool  *tool[In, Out]
	f     Flow[In, Out]
	cfg   subflowConfig
	stack *Stack
}

func (t flowSubtool[In, Out]) Spec() types.ToolSpec { return t.tool.Spec() }

func (t flowSubtool[In, Out]) Call(ctx context.Context, args json.RawMessage) (types.ToolResult, error) {
	return t.tool.callUnbounded(ctx, args)
}

// ResumeChild resumes the wrapped flow at a suspension token the child
// minted and returns the typed result as bytes. An *types.SuspendError and
// types.ErrNotSuspendable cross unchanged: the caller decides between
// re-suspending and refusing.
func (t flowSubtool[In, Out]) ResumeChild(ctx context.Context, token types.ResumeToken, r stores.ResumeInput) (json.RawMessage, error) {
	out, err := t.f.Resume(ctx, token, r)
	if err != nil {
		return nil, err
	}
	b, err := jsonv2.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("gohan: subflow tool %s: encode resume result: %w", t.cfg.name, err)
	}
	return b, nil
}

// subflowParentLimits resolves the limits the call boundary derives the
// child budget from: the explicit override wins, then the calling flow's
// registered limits. A call with neither refuses before the child starts.
func subflowParentLimits(s *Stack, ctx context.Context, cfg subflowConfig) (types.RunLimits, types.RunInfo, error) {
	info, _ := types.RunInfoFrom(ctx)
	if cfg.parent != nil {
		return *cfg.parent, info, nil
	}
	if info.Flow == "" {
		return types.RunLimits{}, info, errors.New(
			"gohan: subflow call outside a run: no limits are configured for the calling flow",
		)
	}
	parent, ok := s.limits[info.Flow]
	if !ok {
		return types.RunLimits{}, info, fmt.Errorf(
			"gohan: flow %s has no limits configured for a subflow call", info.Flow,
		)
	}
	return parent, info, nil
}

// runSubflow is the call boundary: depth, wall clock and cost derive
// here, the child runs under its own identity and ledger branch, and its
// spend charges the parent's tree budget. The row it starts is lent to a
// native child through childRun: the boundary stays the lease owner, and
// an adopted child writes its exact terminal transition and metered spend
// before it publishes. The boundary closes the row only when the child
// call left it open.
func runSubflow[In, Out any](ctx context.Context, s *Stack, f Flow[In, Out], cfg subflowConfig, in In) (Out, error) {
	var zero Out
	parent, info, err := subflowParentLimits(s, ctx, cfg)
	if err != nil {
		return zero, err
	}
	ledger, ok := chains.LimitsStateFrom(ctx)
	if !ok || ledger == nil {
		return zero, errors.New("gohan: subflow call outside a run: no ledger in context")
	}
	bound := parent.MaxTotalTokens
	if ambient, ok := chains.RunLimitsFrom(ctx); ok {
		// The root's tree bound governs every depth: a bound the calling
		// flow's config names never raises it, and a zero stays zero.
		bound = ambient.MaxTotalTokens
	}
	if ambient, ok := tokenbound.Bound(ctx); ok {
		// A boundary that crossed only the bound still governs the depth
		// below: its context carries no other limits to read.
		bound = ambient
	}
	if bound > 0 && s.tokenBoundary {
		if total := ledger.TreeTokens(); total > int64(bound) {
			return zero, &types.LimitExceededError{Limit: "MaxTotalTokens", Value: float64(total)}
		}
	}
	if info.Depth+1 > parent.MaxDepth {
		return zero, &types.LimitExceededError{Limit: "MaxDepth", Value: float64(info.Depth + 1)}
	}
	if cfg.child.MaxWallClock > parent.MaxWallClock {
		return zero, fmt.Errorf(
			"gohan: subflow tool %s declares wall clock %s above the calling flow %s limit %s",
			cfg.name, cfg.child.MaxWallClock, info.Flow, parent.MaxWallClock,
		)
	}
	remaining, err := ledger.WallClockLeft(parent, time.Now())
	if err != nil {
		return zero, err
	}
	wall := cfg.child.MaxWallClock
	if wall == 0 {
		wall = remaining
	}
	wall = min(wall, remaining)

	cost := subflowCost(parent, cfg.child, ledger.TreeCost())

	childID, err := newRunID()
	if err != nil {
		return zero, err
	}
	childInfo := ChildRunInfo(ctx, childID)
	if info.SessionID != "" {
		childInfo.SessionID = info.SessionID + "/" + childID
	}
	start := time.Now()
	childLedger := ledger.BranchInherited(wall, start)
	childCtx := chains.WithLimitsState(
		types.WithRunInfo(types.WithoutRunIdentity(ctx), childInfo),
		childLedger,
	)
	// The root token cap travels to every depth and governs the whole
	// tree: the ambient bound wins over any bound the calling flow's
	// config names, and a zero stays zero. Only the bound crosses the
	// boundary: the child's own limits keep governing every other field,
	// and a call without a bound leaves the child's context alone.
	childCtx = tokenbound.With(childCtx, bound)
	childCtx = types.WithRunBudget(childCtx, types.RunBudget{
		WallClock: wall,
		Cost:      cost,
		Depth:     childInfo.Depth,
	})

	cr := newChildRun(ctx, s, childInfo)
	if cr != nil {
		cr.branch = childLedger
		cr.costCap = cost
		cr.capped = parent.MaxCost > 0 || cfg.child.CostShare == types.ShareFixed
	}
	var lease stores.Lease
	var cell *leaseCell
	var stopHeartbeat func()
	if s.stores.Runs != nil {
		row := RunRow(childInfo)
		row.Flow = flowNameOf(f, cfg.name)
		lease, err = s.stores.Runs.Start(ctx, row, stores.LeaseTTL)
		if err != nil {
			return zero, fmt.Errorf("start subflow run %s: %w", childID, err)
		}
		cell = newLeaseCell(lease)
		stopHeartbeat = startLeaseHeartbeat(ctx, s.stores.Runs, s.telemetry, lease, childInfo.SessionID, cell)
		if cr != nil {
			cr.cell = cell
			childCtx = withChildRun(childCtx, cr)
		}
	}
	out, callErr := f.Invoke(childCtx, in)
	spent := childLedger.SubtreeCost()
	if cr != nil {
		cr.close()
	}
	// The cost cap binds a child whose parent budget bounds it or whose
	// share is fixed, independent of whether the parent set MaxCost. A
	// child that overruns the cap fails here, before its row can record
	// a successful completion.
	var capErr error
	if callErr == nil && (parent.MaxCost > 0 || cfg.child.CostShare == types.ShareFixed) && spent > cost {
		capErr = &types.LimitExceededError{Limit: "MaxCost", Value: spent}
	}
	var storeErr error
	if stopHeartbeat != nil {
		stopHeartbeat()
	}
	if s.stores.Runs != nil {
		var costed, terminal bool
		if cr != nil {
			costed, terminal = cr.terminalState()
		}
		if !terminal {
			// An adopted child wrote the exact terminal transition and
			// its spend before it published; the boundary closes the row
			// only when the child call left it open, and the locked view
			// above keeps the fallback from re-recording either write.
			cur := cell.get()
			if !costed {
				tokens := childLedger.SubtreeTokens()
				if rec, ok := s.stores.Runs.(stores.RunSpendRecorder); ok && (spent > 0 || tokens > 0) {
					if recErr := rec.RecordSpend(ctx, cur, spent, tokens); recErr != nil {
						storeErr = errors.Join(storeErr, fmt.Errorf("record subflow spend: %w", recErr))
					}
				} else if rec, ok := s.stores.Runs.(stores.RunCostRecorder); ok && spent > 0 {
					if recErr := rec.RecordCost(ctx, cur, spent); recErr != nil {
						storeErr = errors.Join(storeErr, fmt.Errorf("record subflow cost: %w", recErr))
					}
				}
			}
			if susp, ok := errors.AsType[*types.SuspendError](callErr); ok && susp.Token != "" {
				if suspErr := s.stores.Runs.Suspend(ctx, cur, susp.Token); suspErr != nil {
					storeErr = errors.Join(storeErr, fmt.Errorf("suspend subflow run: %w", suspErr))
				}
			} else {
				state := stores.Finished
				if callErr != nil || capErr != nil {
					state = stores.Failed
				}
				if finErr := s.stores.Runs.Finish(ctx, cur, state, nil, ""); finErr != nil {
					storeErr = errors.Join(storeErr, fmt.Errorf("finish subflow run: %w", finErr))
				}
			}
		}
	}
	if _, isSusp := errors.AsType[*types.SuspendError](callErr); isSusp {
		if storeErr != nil {
			return zero, fmt.Errorf("subflow %s suspension not persisted: %w", cfg.name, storeErr)
		}
		return zero, callErr
	}
	if callErr != nil {
		return zero, errors.Join(callErr, storeErr)
	}
	if capErr != nil {
		return zero, errors.Join(capErr, storeErr)
	}
	if bound > 0 && s.tokenBoundary {
		if total := ledger.TreeTokens(); total > int64(bound) {
			return zero, &types.LimitExceededError{Limit: "MaxTotalTokens", Value: float64(total)}
		}
	}
	if elapsed := time.Since(start); wall > 0 && elapsed > wall {
		return zero, &types.LimitExceededError{Limit: "MaxWallClock", Value: elapsed.Seconds()}
	}
	if storeErr != nil {
		return zero, storeErr
	}
	return out, nil
}

// startLeaseHeartbeat keeps the child run's lease alive while the child
// call runs, publishing each renewal to the cell the adopted run reads.
// A failed renewal records one dropped write with the run and session
// ids and keeps the last lease, so a later success advances from it. The
// returned stop closes the loop and joins the goroutine.
func startLeaseHeartbeat(ctx context.Context, runs stores.Runs, tel types.Telemetry, l stores.Lease, sessionID string, cell *leaseCell) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(stores.HeartbeatEvery)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				next, hbErr := runs.Heartbeat(ctx, l)
				if hbErr != nil {
					recordDroppedWrite(ctx, tel, "subflow lease heartbeat", l.RunID, sessionID, hbErr)
					continue
				}
				cell.set(next)
				l = next
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

// subflowCost derives the child's cost budget: the cost share, clamped
// to the tree budget's remainder when the tree MaxCost bounds it. A
// negative result clamps to zero.
func subflowCost(parent types.RunLimits, child types.ChildLimits, treeCost float64) float64 {
	if parent.MaxCost <= 0 {
		if child.CostShare == types.ShareFixed {
			return max(child.FixedCost, 0)
		}
		return 0
	}
	treeRemaining := max(parent.MaxCost-treeCost, 0)
	share := treeRemaining
	if child.CostShare == types.ShareFixed {
		share = child.FixedCost
	}
	return max(min(share, treeRemaining), 0)
}
