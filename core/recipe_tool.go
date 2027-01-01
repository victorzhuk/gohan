package gohan

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// RecipeTool is one governed tool call bound to a registered flow's policy.
type RecipeTool struct {
	Spec types.ToolSpec
	Flow string
	Call func(context.Context, types.ToolUse) (types.ToolResult, error)
}

// RecipeToolCall resolves the governance of one tool call by name. The
// active native flow declared by the run context binds first; otherwise a
// single registered flow declaring the tool binds. No declaring flow
// returns ok == false for the caller's default gate. Several declaring
// flows without an active native flow, an active native flow missing the
// tool, or a registered tool that is not ReadOnly refuses before dispatch.
func (s *Stack) RecipeToolCall(ctx context.Context, tool string) (RecipeTool, bool, error) {
	if s == nil {
		return RecipeTool{}, false, fmt.Errorf("gohan: recipe tool: nil stack")
	}
	if tool == "" {
		return RecipeTool{}, false, fmt.Errorf("gohan: recipe tool: empty tool name")
	}
	cfg, err := s.recipeToolFlow(ctx, tool)
	if err != nil || cfg == nil {
		return RecipeTool{}, false, err
	}
	spec, declared := specLookup(cfg.specs)(tool)
	if !declared {
		return RecipeTool{}, false, fmt.Errorf("gohan: recipe flow %q does not declare tool %q", cfg.flow, tool)
	}
	if spec.Effect != types.ReadOnly {
		return RecipeTool{}, false, fmt.Errorf("gohan: recipe flow %q tool %q must be ReadOnly", cfg.flow, tool)
	}
	impl, ok := nativeToolset(cfg.tools)(tool)
	if !ok {
		return RecipeTool{}, false, fmt.Errorf("gohan: recipe flow %q does not declare tool %q", cfg.flow, tool)
	}
	if impl.Spec().Effect != types.ReadOnly {
		return RecipeTool{}, false, fmt.Errorf("gohan: recipe flow %q tool %q must be ReadOnly", cfg.flow, tool)
	}
	return RecipeTool{
		Spec: spec,
		Flow: cfg.flow,
		Call: func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			active, err := s.recipeToolFlow(ctx, spec.Name)
			if err != nil {
				return types.ToolResult{}, fmt.Errorf("gohan: recipe tool %q: %w", spec.Name, err)
			}
			if active != cfg {
				selected := ""
				if active != nil {
					selected = active.flow
				}
				return types.ToolResult{}, fmt.Errorf("gohan: recipe tool %q bound to flow %q, call context selects %q",
					spec.Name, cfg.flow, selected)
			}
			if call.ID == "" {
				id, err := recipeToolCallID(ctx, cfg.flow, spec.Name)
				if err != nil {
					return types.ToolResult{}, fmt.Errorf("gohan: recipe tool %q: %w", spec.Name, err)
				}
				call.ID = id
			}
			call.Name = spec.Name
			return s.recipeToolCall(ctx, cfg, call)
		},
	}, true, nil
}

// recipeToolFlow selects the policy that governs tool: the active native
// flow from the trusted run context when one is registered, else the only
// registered flow declaring the tool.
func (s *Stack) recipeToolFlow(ctx context.Context, tool string) (*resolvedNativeConfig, error) {
	if ri, ok := types.RunInfoFrom(ctx); ok && ri.Flow != "" {
		if cfg, ok := s.resolvedNative(ri.Flow); ok {
			if _, declared := specLookup(cfg.specs)(tool); !declared {
				return nil, fmt.Errorf("gohan: recipe flow %q does not declare tool %q", ri.Flow, tool)
			}
			return cfg, nil
		}
	}
	var matches []string
	for name, cfg := range s.native {
		if _, declared := specLookup(cfg.specs)(tool); declared {
			matches = append(matches, name)
		}
	}
	slices.Sort(matches)
	switch len(matches) {
	case 0:
		return nil, nil
	case 1:
		return s.native[matches[0]], nil
	default:
		return nil, fmt.Errorf("gohan: tool %q is declared by %d flows: %s",
			tool, len(matches), strings.Join(matches, ", "))
	}
}

// recipeToolCall runs one bound call through the active flow's native gate,
// ledger reservation, tool chain and registered tool implementation.
func (s *Stack) recipeToolCall(ctx context.Context, cfg *resolvedNativeConfig, call types.ToolUse) (types.ToolResult, error) {
	env := turnEnvFrom(ctx)
	if _, ok := chains.RunLimitsFrom(ctx); !ok && env != nil && env.c.limits != (types.RunLimits{}) {
		ctx = chains.WithRunLimits(ctx, env.c.limits)
	}
	ctx = s.recipeInvocation(cfg)(ctx)
	ledger, ok := chains.LimitsStateFrom(ctx)
	if !ok {
		return types.ToolResult{}, fmt.Errorf("gohan: recipe tool %q: missing run ledger", call.Name)
	}
	limits := cfg.limits
	if ambient, ok := chains.RunLimitsFrom(ctx); ok {
		limits = ambient
	}
	limits.MaxToolCalls = stricterMaxToolCalls(cfg.limits.MaxToolCalls, limits.MaxToolCalls)
	ctx = chains.WithRunLimits(ctx, limits)
	rctx, refund, rerr := ledger.ReserveBatch(ctx, limits, 1)
	if rerr != nil {
		return types.ToolResult{
			ID:      call.ID,
			Outcome: types.Failed,
			Error:   &types.ToolError{Kind: types.Permanent, Message: runtime.NotExecutedPrefix + rerr.Error()},
		}, nil
	}
	if env == nil {
		env = &turnEnv{}
	}
	gate := env.c.gate
	var hist stores.History
	if env.c.nativeCfg == cfg {
		hist = stores.History{Messages: slices.Clone(env.msgs)}
	} else {
		gate = nil
	}
	if gate == nil {
		gate = nativeBatchGate(cfg, hist, s.approvalGrants)
	}
	exec := governedToolExec(cfg.toolChain, nativeToolset(cfg.tools), specLookup(cfg.specs), cfg.clients)
	report, err := runtime.Batch{
		Calls:  []types.ToolUse{call},
		Limits: types.RunLimits{MaxToolCalls: 1},
		Gate:   gate,
		Exec: func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			return governedAskExec(ctx, env, exec, call)
		},
	}.Run(rctx)
	if err != nil {
		refund()
		if errors.Is(err, types.ErrBatchOverrun) {
			return types.ToolResult{
				ID:      call.ID,
				Outcome: types.Failed,
				Error:   &types.ToolError{Kind: types.Permanent, Message: runtime.NotExecutedPrefix + err.Error()},
			}, nil
		}
		return types.ToolResult{}, err
	}
	if report.Suspend != nil {
		if report.Suspend.ControlWait {
			return types.ToolResult{}, &types.SuspendError{
				Reason: types.AwaitingControl,
				WakeAt: report.Suspend.WakeAt,
			}
		}
		return types.ToolResult{}, &types.SuspendError{
			Reason:  types.HumanApproval,
			Payload: report.Suspend.Pending,
			Step:    approvalStep(rctx),
		}
	}
	if len(report.Results) == 0 {
		return types.ToolResult{}, fmt.Errorf("gohan: governed recipe call %q produced no result", call.ID)
	}
	res := report.Results[0].Result
	res.ID = call.ID
	return res, nil
}

// stricterMaxToolCalls returns the tighter positive tool-call bound of the
// configured and ambient limits. Zero is unbounded in either position.
func stricterMaxToolCalls(configured, ambient int) int {
	if configured <= 0 {
		return ambient
	}
	if ambient <= 0 {
		return configured
	}
	return min(configured, ambient)
}

// recipeToolCallID mints a stable identity for one governed invocation. The
// collision-resistant id keeps independent calls from sharing a journal key
// even when their arguments and run identity match.
func recipeToolCallID(ctx context.Context, flow, tool string) (string, error) {
	id, err := newRunID()
	if err != nil {
		return "", err
	}
	ri, _ := types.RunInfoFrom(ctx)
	switch {
	case ri.RunID != "":
		return fmt.Sprintf("recipe:%s:%s:%s:%s", flow, tool, ri.RunID, id), nil
	case ri.SessionID != "":
		return fmt.Sprintf("recipe:%s:%s:%s:%s", flow, tool, ri.SessionID, id), nil
	default:
		return fmt.Sprintf("recipe:%s:%s:%s", flow, tool, id), nil
	}
}
