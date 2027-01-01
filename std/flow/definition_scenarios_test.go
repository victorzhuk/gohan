package flow

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// defTool is the ledger tool the checkout definition calls. It records
// every governed execution and echoes the call identity the run carried.
// The spec comes from the constructor, so the grant arm can register a
// side-effect variant of the same fixture.
type defTool struct {
	name   string
	effect types.Effect

	mu    sync.Mutex
	calls int
}

func newDefTool(name string, effect types.Effect) *defTool {
	return &defTool{name: name, effect: effect}
}

func (t *defTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: t.name, Effect: t.effect}
}

func (t *defTool) Call(ctx context.Context, _ json.RawMessage) (types.ToolResult, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.calls++
	id := ""
	if use, ok := types.ToolUseFrom(ctx); ok {
		id = use.ID
	}
	return types.ToolResult{
		ID:      id,
		Outcome: types.Succeeded,
		Content: []types.Block{types.Text{Text: `{"ok":true}`}},
	}, nil
}

func (t *defTool) executed() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls
}

// grantAll is the permission.GrantStore that grants everything: every
// lookup matches a live grant for exactly the identity the gate asked
// about.
type grantAll struct{}

func (grantAll) Put(context.Context, string, permission.Grant) error { return nil }

func (grantAll) Find(_ context.Context, _ string, tool string, fp stores.Fingerprint, subject string) (permission.Grant, bool, error) {
	return permission.Grant{
		Tool:        tool,
		Fingerprint: fp,
		Subject:     subject,
		Approver:    subject,
		ExpiresAt:   time.Now().Add(time.Hour),
	}, true, nil
}

// defPolicy is the fixed approval policy: approve:tool at quorum one.
type defPolicy struct{}

func (defPolicy) ApprovalPolicy(context.Context, types.RiskTier, string, bool) (permission.ApprovalPolicy, error) {
	return permission.ApprovalPolicy{Scope: "approve:tool", Quorum: 1}, nil
}

// defctx is the principal every send and resume runs under: the session
// owner that also holds the approval scope.
func defctx() context.Context {
	return types.WithPrincipal(context.Background(), types.Principal{
		Subject: "tester",
		Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite, "approve:tool"},
	})
}

func defStores() stores.Stores {
	runs := stores.NewMemoryRuns()
	return stores.Stores{
		SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
		Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointRuns(runs)),
		Runs:        runs,
		EventLog:    stores.NewMemoryEventLog(),
	}
}

func defOptions(st stores.Stores, extra []gohan.Option, tools []types.Tool, defs ...flowdef.Definition) []gohan.Option {
	sources := make([]gohan.DefinitionSource, len(defs))
	for i, def := range defs {
		sources[i] = gohan.DefinitionSource{Def: def}
	}
	opts := []gohan.Option{
		gohan.WithStores(st),
		gohan.WithModels(newTextModel("cheap", "ok")),
		gohan.WithNativeAgent(gohan.NativeSpec{
			Request: gohan.FlowRequest{Name: "base"},
			Profile: "cheap",
			Tools:   tools,
		}),
		gohan.WithApprovalPolicySource(defPolicy{}),
		gohan.WithDefinitions(sources...),
		gohan.WithDefinitionCompiler(Compiler()),
	}
	return append(opts, extra...)
}

func defStack(t *testing.T, st stores.Stores, extra []gohan.Option, tools []types.Tool, defs ...flowdef.Definition) *gohan.Stack {
	t.Helper()
	s, err := testBuild(defOptions(st, extra, tools, defs...)...)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return s
}

// buildDefStack is the fixture the scenarios build on: the read-only
// ledger tool and no extra options.
func buildDefStack(t *testing.T, st stores.Stores, defs ...flowdef.Definition) *gohan.Stack {
	t.Helper()
	return defStack(t, st, nil, []types.Tool{newDefTool("ledger.read", types.ReadOnly)}, defs...)
}

func checkoutV1() flowdef.Definition {
	return flowdef.Definition{Name: "checkout", Version: "1", Steps: []flowdef.Step{
		{ID: "audit", Kind: flowdef.StepCall, Call: &flowdef.CallStep{
			Kind:     flowdef.CallTool,
			Name:     "ledger.read",
			Approval: true,
		}},
	}}
}

func checkoutV2() flowdef.Definition {
	return flowdef.Definition{Name: "checkout", Version: "2", Steps: []flowdef.Step{
		{ID: "audit", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "v2 ran"}},
	}}
}

func TestDefinitionScenarios(t *testing.T) {
	t.Run("languages.approval-on-a-definition-step", func(t *testing.T) {
		st := defStores()
		tool := newDefTool("ledger.read", types.ReadOnly)
		stack := defStack(t, st, nil, []types.Tool{tool}, checkoutV1())
		conv, err := stack.Conversation("checkout")
		if err != nil {
			t.Fatalf("Conversation: %v", err)
		}
		var sus types.Suspended
		for ev, err := range conv.Send(defctx(), "s-1", types.Message{
			Role:   types.RoleUser,
			Blocks: []types.Block{types.Text{Text: "go"}},
		}) {
			if err != nil {
				t.Fatalf("Send: %v", err)
			}
			if s, ok := ev.(types.Suspended); ok {
				sus = s
			}
		}
		if sus.Token == "" {
			t.Fatal("Send: no Suspended event")
		}
		if sus.Reason != types.HumanApproval {
			t.Fatalf("reason = %q, want %q", sus.Reason, types.HumanApproval)
		}
		ap, ok := sus.Payload.(permission.ApprovalRequest)
		if !ok {
			t.Fatalf("payload type %T, want permission.ApprovalRequest", sus.Payload)
		}
		if ap.Definition != "checkout" {
			t.Errorf("payload definition = %q, want checkout", ap.Definition)
		}
		if ap.StepID != "audit" {
			t.Errorf("payload step = %q, want audit", ap.StepID)
		}
		if ap.Tool.Effect != types.ReadOnly {
			t.Errorf("asked tool effect = %v, want read-only: the ask is effect-independent", ap.Tool.Effect)
		}
		if n := tool.executed(); n != 0 {
			t.Errorf("tool executed %d times before approval, want 0", n)
		}
		done := false
		for ev, err := range conv.Resume(defctx(), sus.Token, gohan.Approve()) {
			if err != nil {
				t.Fatalf("Resume: %v", err)
			}
			if _, ok := ev.(types.Done); ok {
				done = true
			}
		}
		if !done {
			t.Fatal("Resume: no Done event")
		}
		if n := tool.executed(); n != 1 {
			t.Fatalf("tool executions after approval = %d, want 1", n)
		}

		// Grant bypass arm. The required checkout step is grant-immune by
		// gate ordering (a required ask precedes the grant check in
		// permission.DecideCall), so the arm observes the bypass on a
		// side-effect call without a step approval: without the store the
		// default policy asks, with the grant-all store the run completes.
		st2 := defStores()
		write := newDefTool("ledger.write", types.SideEffect)
		payout := flowdef.Definition{Name: "payout", Version: "1", Steps: []flowdef.Step{
			{ID: "pay", Kind: flowdef.StepCall, Call: &flowdef.CallStep{
				Kind: flowdef.CallTool,
				Name: "ledger.write",
			}},
		}}
		msg := types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "pay"}}}
		ctl := defStack(t, st2, nil, []types.Tool{write}, payout)
		ctlConv, err := ctl.Conversation("payout")
		if err != nil {
			t.Fatalf("Conversation on the control stack: %v", err)
		}
		asked := false
		for ev, err := range ctlConv.Send(defctx(), "s-ctl", msg) {
			if err != nil {
				t.Fatalf("control Send: %v", err)
			}
			if _, ok := ev.(types.Suspended); ok {
				asked = true
			}
		}
		if !asked {
			t.Fatal("control stack completed without the ask; nothing to bypass")
		}
		granted := defStack(t, st2, []gohan.Option{gohan.ApprovalGrants(grantAll{})}, []types.Tool{write}, payout)
		gConv, err := granted.Conversation("payout")
		if err != nil {
			t.Fatalf("Conversation on the granted stack: %v", err)
		}
		completed, suspended := false, false
		for ev, err := range gConv.Send(defctx(), "s-grant", msg) {
			if err != nil {
				t.Fatalf("granted Send: %v", err)
			}
			switch ev.(type) {
			case types.Done:
				completed = true
			case types.Suspended:
				suspended = true
			}
		}
		if suspended {
			t.Error("granted stack suspended; the grant did not bypass the ask")
		}
		if !completed {
			t.Error("granted stack produced no Done event")
		}
		if n := write.executed(); n != 1 {
			t.Errorf("granted tool executions = %d, want 1", n)
		}
	})

	t.Run("engines.definition-pinned-across-deploy", func(t *testing.T) {
		st := defStores()
		toolA := newDefTool("ledger.read", types.ReadOnly)
		stackA := defStack(t, st, nil, []types.Tool{toolA}, checkoutV1())
		convA, err := stackA.Conversation("checkout")
		if err != nil {
			t.Fatalf("Conversation: %v", err)
		}
		send := func(t *testing.T, session string) types.ResumeToken {
			t.Helper()
			var token types.ResumeToken
			for ev, err := range convA.Send(defctx(), session, types.Message{
				Role:   types.RoleUser,
				Blocks: []types.Block{types.Text{Text: "go"}},
			}) {
				if err != nil {
					t.Fatalf("Send: %v", err)
				}
				if s, ok := ev.(types.Suspended); ok {
					token = s.Token
				}
			}
			if token == "" {
				t.Fatalf("Send on %s: no Suspended token", session)
			}
			return token
		}
		pinned := send(t, "s-pin")

		// Deploy v2 on top of the same stores: both versions admitted, v2
		// current. The token pinned to v1 must keep replaying v1. The
		// telemetry recorder rides the stack: the conversation binds the
		// stack's port, and the run span opens from it.
		tel := &m4Telemetry{}
		toolB := newDefTool("ledger.read", types.ReadOnly)
		stackB := defStack(t, st, []gohan.Option{gohan.WithTelemetry(tel)}, []types.Tool{toolB}, checkoutV1(), checkoutV2())
		convB, err := stackB.Conversation("checkout")
		if err != nil {
			t.Fatalf("Conversation after deploy: %v", err)
		}
		done := false
		for ev, err := range convB.Resume(defctx(), pinned, gohan.Approve()) {
			if err != nil {
				t.Fatalf("Resume after deploy: %v", err)
			}
			if _, ok := ev.(types.Done); ok {
				done = true
			}
		}
		if !done {
			t.Fatal("Resume after deploy: no Done event; the pinned run did not complete")
		}
		if n := toolB.executed(); n != 1 {
			t.Fatalf("v1 tool executions after the pinned resume = %d, want 1", n)
		}

		// The pin shows on the run span the lifecycle opens: the span the
		// resumed run drives under, carrying the run identity attrs. No
		// span from the deployed stack may claim version 2.
		runPinned, versionTwo := false, false
		spanNames := []string{}
		for _, s := range tel.spans {
			spanNames = append(spanNames, s.name)
			v, hasVersion := m4Attr(s.attrs, types.KeyDefinitionVersion)
			if hasVersion && v == "2" {
				versionTwo = true
			}
			if s.name != gohan.SpanRun || !hasVersion || v != "1" {
				continue
			}
			if _, ok := m4Attr(s.attrs, types.KeyFlow); !ok {
				continue
			}
			runPinned = true
		}
		if !runPinned {
			t.Fatalf("no run span carries %s=%q (captured spans: %v)",
				types.KeyDefinitionVersion, "1", spanNames)
		}
		if versionTwo {
			t.Errorf("a captured span carries %s=%q; the resumed run must pin v1",
				types.KeyDefinitionVersion, "2")
		}

		// Negative arm: a stack that lost v1 refuses the pinned token.
		stale := send(t, "s-stale")
		stackC := buildDefStack(t, st, checkoutV2())
		convC, err := stackC.Conversation("checkout")
		if err != nil {
			t.Fatalf("Conversation on the v2-only stack: %v", err)
		}
		var resumeErr error
		for _, err := range convC.Resume(defctx(), stale, gohan.Approve()) {
			if err != nil {
				resumeErr = err
			}
		}
		if resumeErr == nil {
			t.Fatal("Resume on the v2-only stack completed; want the checkpoint refusal")
		}
		if !errors.Is(resumeErr, types.ErrCheckpointIncompatible) {
			t.Fatalf("err = %v, want ErrCheckpointIncompatible", resumeErr)
		}
		if !strings.Contains(resumeErr.Error(), "checkout") || !strings.Contains(resumeErr.Error(), `version "1"`) {
			t.Fatalf("err = %v, want the message naming checkout and version %q", resumeErr, "1")
		}
	})

	t.Run("definition build concurrency", func(t *testing.T) {
		st := defStores()
		const builds = 8
		ids := make([]string, builds)
		errs := make([]error, builds)
		var wg sync.WaitGroup
		for i := range ids {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				// The goroutine owns no *testing.T: the build error is
				// captured and asserted on the test goroutine.
				s, err := testBuild(defOptions(st, nil, []types.Tool{newDefTool("ledger.read", types.ReadOnly)}, checkoutV1())...)
				if err != nil {
					errs[i] = err
					return
				}
				ids[i] = s.Manifest().ID()
			}(i)
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("build %d: %v", i, err)
			}
		}
		for i := range ids {
			if ids[i] == "" {
				t.Fatalf("build %d: empty manifest id", i)
			}
			if ids[i] != ids[0] {
				t.Fatalf("build %d id = %q, want the agreed %q", i, ids[i], ids[0])
			}
		}
	})
}
