package permission

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

// A standing session grant only answers an ask. Deny-class verdicts and a
// control wait keep winning over the grant, an undecided decision asks
// instead of allowing by omission, and a genuine ask still passes under
// the grant.
func TestGrantNeverWidensDenyClassVerdicts(t *testing.T) {
	ctx := context.Background()
	spec := types.ToolSpec{Name: "probe", Effect: types.SideEffect}
	grant := WithGrantCheck(func(context.Context, *ToolInvocation) bool { return true })

	t.Run("decider taint denied wins over a standing grant", func(t *testing.T) {
		decider := decideFunc(func(context.Context, *ToolInvocation) (types.Decision[Verdict], error) {
			return types.Decision[Verdict]{Value: TaintDenied, Confidence: 1}, nil
		})
		gate := Gate(decider, grant, WithSpecLookup(gateSpec(spec)), WithRunInfo(gateRun("op")))
		res, err := gate(func(context.Context, types.ToolUse) (types.ToolResult, error) {
			t.Fatal("taint-denied call executed under a standing grant")
			return types.ToolResult{}, nil
		})(ctx, types.ToolUse{ID: "c1", Name: spec.Name})
		if err != nil {
			t.Fatalf("taint denial returned error: %v", err)
		}
		if res.Outcome != types.Failed || res.Error == nil || res.Error.Kind != types.Permanent {
			t.Fatalf("res = %+v, want permanent failure", res)
		}
		if !strings.Contains(res.Error.Message, "taint") {
			t.Fatalf("message = %q, want the taint denial reason", res.Error.Message)
		}
	})

	t.Run("control wait wins over a standing grant", func(t *testing.T) {
		decider := decideFunc(func(context.Context, *ToolInvocation) (types.Decision[Verdict], error) {
			return types.Decision[Verdict]{Value: ControlWait, Confidence: 1}, nil
		})
		gate := Gate(decider, grant, WithSpecLookup(gateSpec(spec)), WithRunInfo(gateRun("op")))
		_, err := gate(func(context.Context, types.ToolUse) (types.ToolResult, error) {
			t.Fatal("control-wait call executed under a standing grant")
			return types.ToolResult{}, nil
		})(ctx, types.ToolUse{ID: "c2", Name: spec.Name})
		var susp *types.SuspendError
		if !errors.As(err, &susp) {
			t.Fatalf("err = %v, want SuspendError", err)
		}
		if susp.Reason != types.AwaitingControl {
			t.Fatalf("reason = %v, want %v", susp.Reason, types.AwaitingControl)
		}
	})

	t.Run("standing grant satisfies a genuine ask", func(t *testing.T) {
		decider := decideFunc(func(context.Context, *ToolInvocation) (types.Decision[Verdict], error) {
			return types.Decision[Verdict]{Value: Ask, Confidence: 1}, nil
		})
		gate := Gate(decider, grant, WithSpecLookup(gateSpec(spec)), WithRunInfo(gateRun("op")))
		ran := false
		res, err := gate(func(context.Context, types.ToolUse) (types.ToolResult, error) {
			ran = true
			return types.ToolResult{Outcome: types.Succeeded}, nil
		})(ctx, types.ToolUse{ID: "c3", Name: spec.Name})
		if err != nil {
			t.Fatalf("granted ask returned error: %v", err)
		}
		if !ran || res.Outcome != types.Succeeded {
			t.Fatalf("ran = %v, outcome = %v, want the granted ask to pass", ran, res.Outcome)
		}
	})

	t.Run("zero decision never allows", func(t *testing.T) {
		decider := decideFunc(func(context.Context, *ToolInvocation) (types.Decision[Verdict], error) {
			return types.Decision[Verdict]{}, nil
		})
		gate := Gate(decider,
			MinConfidence(0),
			WithSpecLookup(gateSpec(spec)),
			WithRunInfo(gateRun("op")),
		)
		_, err := gate(func(context.Context, types.ToolUse) (types.ToolResult, error) {
			t.Fatal("an undecided decision allowed the call")
			return types.ToolResult{}, nil
		})(ctx, types.ToolUse{ID: "c4", Name: spec.Name})
		if !errors.Is(err, ErrApprovalRequired) {
			t.Fatalf("err = %v, want %v for the undecided decision", err, ErrApprovalRequired)
		}
	})
}
