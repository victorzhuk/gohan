package flow

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"slices"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/types"
	guard "github.com/victorzhuk/gohan/std/guard"
)

// newInjectionGuard is the tool-result guard for retrieved content. It
// is a variable so tests can inject verdicts at this boundary.
var newInjectionGuard guards.Guard = guard.NewInjectionGuard()

// retrievalProvider hands the retrieval result to the answer call as turn
// context, so assembly places it ahead of the new input.
type retrievalProvider struct {
	blocks []types.Block
}

func (p retrievalProvider) Slot() types.ContextSlot { return types.SlotTurn }

func (p retrievalProvider) Provide(context.Context, types.RunInfo) ([]types.Block, error) {
	return p.blocks, nil
}

// RAG wraps a ReadOnly retriever tool in the standard permission gate and
// the tool-result injection guard, then feeds the guarded blocks to the
// answer flow ahead of the rendered input. Construction problems surface
// at Invoke, before any provider call.
func RAG[In, Out any](s *gohan.Stack, retriever types.Tool, answer gohan.Flow[[]types.Block, Out]) gohan.Flow[In, Out] {
	return fanFlow[In, Out]{fn: func(ctx context.Context, in In) (Out, error) {
		var zero Out
		if s == nil {
			return zero, fmt.Errorf("flow.rag: nil stack")
		}
		if retriever == nil {
			return zero, fmt.Errorf("flow.rag: nil retriever")
		}
		if answer == nil {
			return zero, fmt.Errorf("flow.rag: nil answer")
		}
		spec := retriever.Spec()
		if spec.Effect != types.ReadOnly {
			return zero, fmt.Errorf("flow.rag: retriever %s must be ReadOnly", spec.Name)
		}
		if p, ok := types.PrincipalFrom(ctx); ok {
			ri, _ := types.RunInfoFrom(ctx)
			ri.Principal = p
			ctx = types.WithRunInfo(ctx, ri)
		}
		rt, bound, err := s.RecipeToolCall(ctx, spec.Name)
		if err != nil {
			return zero, fmt.Errorf("flow.rag: %w", err)
		}
		raw, err := json.Marshal(in)
		if err != nil {
			return zero, fmt.Errorf("flow.rag: render args: %w", err)
		}
		var res types.ToolResult
		if bound {
			res, err = rt.Call(ctx, types.ToolUse{Name: rt.Spec.Name, Args: jsontext.Value(raw)})
		} else {
			set := gohan.ToolSetFunc(func(string) (types.Tool, bool) { return retriever, true })
			chain := chains.ToolChain{{
				Name: "permission",
				Kind: chains.KindGate,
				Use: permission.Gate(nil,
					permission.WithSpecLookup(func(string) (types.ToolSpec, bool) { return spec, true }),
					permission.WithRunInfo(func(ctx context.Context) types.RunInfo {
						ri, _ := types.RunInfoFrom(ctx)
						return ri
					}),
				),
			}}
			res, err = chains.ComposeToolChain(chain,
				func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
					return gohan.CallTool(ctx, set, call.Name, call.Args)
				},
			)(ctx, types.ToolUse{ID: "flow_rag_retrieve", Name: spec.Name, Args: jsontext.Value(raw)})
		}
		if err != nil {
			return zero, err
		}
		if res.Error != nil {
			return zero, fmt.Errorf("flow.rag: retriever failed: %s", res.Error.Message)
		}
		d, err := gohan.ConsultGuard(ctx, newInjectionGuard, guards.GuardInput{
			Stage:  types.StageToolResult,
			Blocks: res.Content,
			Origin: types.Origin{Kind: types.OriginTool, Name: spec.Name},
		})
		if err != nil {
			return zero, err
		}
		if guards.Undecided(d) {
			d.Value.Action = guards.Block
			d.Value.Reason = "undecided guard verdict"
		}
		var blocks []types.Block
		switch d.Value.Action {
		case guards.Block:
			return zero, &types.GuardBlockedError{Stage: types.StageToolResult, Reason: d.Value.Reason}
		case guards.Rewrite:
			blocks = d.Value.Blocks
		default:
			blocks = res.Content
		}
		ri, _ := types.RunInfoFrom(ctx)
		provided, err := (retrievalProvider{blocks: slices.Clone(blocks)}).Provide(ctx, ri)
		if err != nil {
			return zero, err
		}
		rendered, err := inputBlocks(in)
		if err != nil {
			return zero, err
		}
		return answer.Invoke(ctx, slices.Concat(provided, rendered))
	}}
}
