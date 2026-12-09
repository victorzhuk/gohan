package gohan

import (
	"context"
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

func subflowChargeTokens(ctx context.Context, tokens int) {
	if ledger, ok := chains.LimitsStateFrom(ctx); ok {
		ledger.Charge(types.Usage{InputTokens: tokens}, types.Pricing{})
	}
}

func TestTokenBudgetSubflowScenarios(t *testing.T) {
	t.Run("limits.token-budget-tree", func(t *testing.T) {
		s := subflowBuild(t, func(l *types.RunLimits) { l.MaxTotalTokens = 1000 })

		var childALedger, childBLedger *chains.LimitsState
		var childAEntries, childBEntries int
		childA := FlowFunc[subflowIn, subflowOut]("child_a", func(ctx context.Context, _ subflowIn) (subflowOut, error) {
			childAEntries++
			childALedger, _ = chains.LimitsStateFrom(ctx)
			subflowChargeTokens(ctx, 400)
			return subflowOut{}, nil
		}, AllowAnonymousFlow())
		childB := FlowFunc[subflowIn, subflowOut]("child_b", func(ctx context.Context, _ subflowIn) (subflowOut, error) {
			childBEntries++
			childBLedger, _ = chains.LimitsStateFrom(ctx)
			subflowChargeTokens(ctx, 400)
			return subflowOut{}, nil
		}, AllowAnonymousFlow())

		toolA, err := s.FlowAsTool("child_a", childA, WithDescription("child a"), WithChildEffect(types.ReadOnly))
		if err != nil {
			t.Fatalf("child a as tool: %v", err)
		}
		toolB, err := s.FlowAsTool("child_b", childB, WithDescription("child b"), WithChildEffect(types.ReadOnly))
		if err != nil {
			t.Fatalf("child b as tool: %v", err)
		}

		parentLedger := chains.NewLimitsState()
		ctx := chains.WithLimitsState(subflowParentCtx(0, "run-parent"), parentLedger)
		parentLedger.Charge(types.Usage{InputTokens: 400}, types.Pricing{})

		if _, err := toolA.Call(ctx, nil); err != nil {
			t.Fatalf("child a call: %v", err)
		}
		_, err = toolB.Call(ctx, nil)
		var over *types.LimitExceededError
		if !errors.As(err, &over) || over.Limit != "MaxTotalTokens" {
			t.Fatalf("child b err = %v, want *LimitExceededError{Limit: MaxTotalTokens}", err)
		}
		if over.Value != 1200 {
			t.Fatalf("abort value = %g, want the tree total 1200", over.Value)
		}
		if got := parentLedger.Tokens(); got != 400 {
			t.Fatalf("parent tokens = %d, want its own charge 400", got)
		}
		if got := parentLedger.TreeTokens(); got != 1200 {
			t.Fatalf("tree tokens = %d, want 1200", got)
		}
		for name, ledger := range map[string]*chains.LimitsState{"child a": childALedger, "child b": childBLedger} {
			if ledger == nil {
				t.Fatalf("%s ran without a ledger", name)
			}
			if got := ledger.Tokens(); got != 400 {
				t.Fatalf("%s tokens = %d, want its own charge 400", name, got)
			}
			if got := ledger.TreeTokens(); got != 1200 {
				t.Fatalf("%s tree tokens = %d, want the shared tree 1200", name, got)
			}
		}
		if childAEntries != 1 || childBEntries != 1 {
			t.Fatalf("child entries a=%d b=%d, want one each", childAEntries, childBEntries)
		}

		_, err = toolA.Call(ctx, nil)
		if !errors.As(err, &over) || over.Limit != "MaxTotalTokens" {
			t.Fatalf("third call err = %v, want *LimitExceededError{Limit: MaxTotalTokens}", err)
		}
		if over.Value != 1200 {
			t.Fatalf("third abort value = %g, want the tree total 1200", over.Value)
		}
		if childAEntries != 1 {
			t.Fatalf("child a entries = %d, want the refused call to stop at the boundary", childAEntries)
		}
	})

	t.Run("bare child explicit cost cap with token-only context", func(t *testing.T) {
		s := subflowBuild(t, func(l *types.RunLimits) {
			l.MaxCost = 500
			l.MaxTotalTokens = 1000
		})
		var childLedger *chains.LimitsState
		child := FlowFunc[subflowIn, subflowOut]("child", func(ctx context.Context, _ subflowIn) (subflowOut, error) {
			childLedger, _ = chains.LimitsStateFrom(ctx)
			childLedger.Charge(types.Usage{InputTokens: 600}, types.Pricing{Input: 1})
			return subflowOut{}, nil
		}, AllowAnonymousFlow())
		tool, err := s.FlowAsTool("child", child, WithDescription("child"), WithChildEffect(types.ReadOnly))
		if err != nil {
			t.Fatalf("child as tool: %v", err)
		}
		parentLedger := chains.NewLimitsState()
		ctx := chains.WithLimitsState(subflowParentCtx(0, "run-parent"), parentLedger)
		_, err = tool.Call(ctx, nil)
		var over *types.LimitExceededError
		if !errors.As(err, &over) || over.Limit != "MaxCost" {
			t.Fatalf("child err = %v, want *LimitExceededError{Limit: MaxCost}", err)
		}
		if over.Value != 600 {
			t.Fatalf("abort value = %g, want the child spend 600", over.Value)
		}
		if childLedger == nil {
			t.Fatal("child ran without a ledger")
		}
		if got := childLedger.Cost(); got != 600 {
			t.Fatalf("child cost = %g, want its own spend 600", got)
		}
		if got := childLedger.Tokens(); got != 600 {
			t.Fatalf("child tokens = %d, want 600", got)
		}
		if got := parentLedger.TreeCost(); got != 600 {
			t.Fatalf("tree cost = %g, want the settled child spend 600", got)
		}
	})
}
