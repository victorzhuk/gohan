package permission

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

func TestStepApprovalForcesAsk(t *testing.T) {
	read := types.ToolSpec{Name: "search", Effect: types.ReadOnly}
	decider := decideFunc(func(context.Context, *ToolInvocation) (types.Decision[Verdict], error) {
		return types.Decision[Verdict]{Value: Allow, Confidence: 1}, nil
	})
	gate := Gate(decider,
		WithSpecLookup(gateSpec(read)),
		WithRunInfo(gateRun("op")),
	)
	required := types.WithStepApproval(t.Context(),
		types.StepApproval{Definition: "deploy", Step: "publish", Required: true})
	_, err := gate(func(context.Context, types.ToolUse) (types.ToolResult, error) {
		t.Fatal("a required step must not execute before approval")
		return types.ToolResult{}, nil
	})(required, types.ToolUse{ID: "c1", Name: "search"})
	var askErr *AskError
	if !errors.As(err, &askErr) {
		t.Fatalf("err = %v, want AskError for a required step", err)
	}
	if askErr.Invocation.Step == nil ||
		askErr.Invocation.Step.Definition != "deploy" ||
		askErr.Invocation.Step.Step != "publish" {
		t.Fatalf("Invocation.Step = %+v, want deploy/publish from ctx", askErr.Invocation.Step)
	}
	req := NewApprovalRequest(askErr.Invocation, nil, time.Now().Add(time.Hour))
	if req.Definition != "deploy" || req.StepID != "publish" {
		t.Fatalf("ApprovalRequest = (%q, %q), want (%q, %q)", req.Definition, req.StepID, "deploy", "publish")
	}
	optional := types.WithStepApproval(t.Context(),
		types.StepApproval{Definition: "deploy", Step: "publish"})
	res, err := gate(func(context.Context, types.ToolUse) (types.ToolResult, error) {
		return types.ToolResult{Outcome: types.Succeeded}, nil
	})(optional, types.ToolUse{ID: "c2", Name: "search"})
	if err != nil {
		t.Fatalf("optional step returned error: %v", err)
	}
	if res.Outcome != types.Succeeded {
		t.Fatalf("Outcome = %v, want %v", res.Outcome, types.Succeeded)
	}
	withReceipt := WithReceiptCheck(func(context.Context, *ToolInvocation) bool { return true })
	gateReceipt := Gate(decider,
		WithSpecLookup(gateSpec(read)),
		WithRunInfo(gateRun("op")),
		withReceipt,
	)
	res, err = gateReceipt(func(context.Context, types.ToolUse) (types.ToolResult, error) {
		return types.ToolResult{Outcome: types.Succeeded}, nil
	})(required, types.ToolUse{ID: "c3", Name: "search"})
	if err != nil {
		t.Fatalf("receipt check returned error: %v", err)
	}
	if res.Outcome != types.Succeeded {
		t.Fatalf("Outcome = %v, want %v with a delivered receipt", res.Outcome, types.Succeeded)
	}
	scopeOnly := WithGrantCheck(func(context.Context, *ToolInvocation) bool { return true })
	gateScope := Gate(decider,
		WithSpecLookup(gateSpec(read)),
		WithRunInfo(gateRun("op")),
		scopeOnly,
	)
	_, err = gateScope(func(context.Context, types.ToolUse) (types.ToolResult, error) {
		t.Fatal("a scope grant must not satisfy a required step")
		return types.ToolResult{}, nil
	})(required, types.ToolUse{ID: "c4", Name: "search"})
	if !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("err = %v, want %v under a scope grant", err, ErrApprovalRequired)
	}
}
