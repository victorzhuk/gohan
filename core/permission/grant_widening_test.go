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

// A verified approval receipt for the exact invocation passes an outage
// ask; a standing grant cannot, and the receipt never overrides a hard
// deny, a policy deny or a control wait.
func TestReceiptGrantsOutageAsk(t *testing.T) {
	ctx := context.Background()
	spec := types.ToolSpec{Name: "probe", Effect: types.SideEffect}
	offline := decideFunc(func(context.Context, *ToolInvocation) (types.Decision[Verdict], error) {
		return types.Decision[Verdict]{}, errors.New("decider offline")
	})
	receipt := WithReceiptCheck(func(context.Context, *ToolInvocation) bool { return true })

	t.Run("receipt satisfies outage ask", func(t *testing.T) {
		gate := Gate(offline, receipt, WithSpecLookup(gateSpec(spec)), WithRunInfo(gateRun("op")))
		ran := false
		res, err := gate(func(context.Context, types.ToolUse) (types.ToolResult, error) {
			ran = true
			return types.ToolResult{Outcome: types.Succeeded}, nil
		})(ctx, types.ToolUse{ID: "c1", Name: spec.Name})
		if err != nil || !ran || res.Outcome != types.Succeeded {
			t.Fatalf("err = %v, ran = %v, outcome = %v, want the approved outage ask to pass", err, ran, res.Outcome)
		}
	})

	t.Run("standing grant alone still asks on outage", func(t *testing.T) {
		grant := WithGrantCheck(func(context.Context, *ToolInvocation) bool { return true })
		gate := Gate(offline, grant, WithSpecLookup(gateSpec(spec)), WithRunInfo(gateRun("op")))
		_, err := gate(func(context.Context, types.ToolUse) (types.ToolResult, error) {
			t.Fatal("decider error allowed the call under a standing grant")
			return types.ToolResult{}, nil
		})(ctx, types.ToolUse{ID: "c2", Name: spec.Name})
		if !errors.Is(err, ErrApprovalRequired) {
			t.Fatalf("err = %v, want %v", err, ErrApprovalRequired)
		}
	})

	t.Run("receipt does not override scope deny", func(t *testing.T) {
		scoped := types.ToolSpec{Name: "probe", Effect: types.SideEffect, RequiredScopes: []string{"probe:write"}}
		gate := Gate(offline, receipt, WithSpecLookup(gateSpec(scoped)), WithRunInfo(gateRun("op")))
		res, err := gate(func(context.Context, types.ToolUse) (types.ToolResult, error) {
			t.Fatal("scope deny executed under a receipt")
			return types.ToolResult{}, nil
		})(ctx, types.ToolUse{ID: "c3", Name: scoped.Name})
		if err != nil || res.Outcome != types.Failed {
			t.Fatalf("err = %v, outcome = %v, want permanent scope denial", err, res.Outcome)
		}
	})

	t.Run("receipt does not override policy deny", func(t *testing.T) {
		decider := decideFunc(func(context.Context, *ToolInvocation) (types.Decision[Verdict], error) {
			return types.Decision[Verdict]{Value: DenyVerdict, Confidence: 1}, nil
		})
		gate := Gate(decider, receipt, WithSpecLookup(gateSpec(spec)), WithRunInfo(gateRun("op")))
		res, err := gate(func(context.Context, types.ToolUse) (types.ToolResult, error) {
			t.Fatal("policy deny executed under a receipt")
			return types.ToolResult{}, nil
		})(ctx, types.ToolUse{ID: "c4", Name: spec.Name})
		if err != nil || res.Outcome != types.Failed {
			t.Fatalf("err = %v, outcome = %v, want permanent policy denial", err, res.Outcome)
		}
	})

	t.Run("receipt does not override control wait", func(t *testing.T) {
		decider := decideFunc(func(context.Context, *ToolInvocation) (types.Decision[Verdict], error) {
			return types.Decision[Verdict]{Value: ControlWait, Confidence: 1}, nil
		})
		gate := Gate(decider, receipt, WithSpecLookup(gateSpec(spec)), WithRunInfo(gateRun("op")))
		_, err := gate(func(context.Context, types.ToolUse) (types.ToolResult, error) {
			t.Fatal("control wait executed under a receipt")
			return types.ToolResult{}, nil
		})(ctx, types.ToolUse{ID: "c5", Name: spec.Name})
		var susp *types.SuspendError
		if !errors.As(err, &susp) || susp.Reason != types.AwaitingControl {
			t.Fatalf("err = %v, want AwaitingControl suspension", err)
		}
	})
}
