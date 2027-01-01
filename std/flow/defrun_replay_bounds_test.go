package flow

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// deferredRuntime forwards to the definition runtime the compiler binds
// during Build, so the stack can register its recovery backend before the
// definition compiles.
type deferredRuntime struct {
	rt runtime.Runtime
}

func (d *deferredRuntime) bind(rt runtime.Runtime) { d.rt = rt }

func (d *deferredRuntime) Name() string { return d.rt.Name() }

func (d *deferredRuntime) Granularity() runtime.StepGranularity { return d.rt.Granularity() }

func (d *deferredRuntime) Start(ctx context.Context, run runtime.AgentRun) (runtime.State, error) {
	return d.rt.Start(ctx, run)
}

func (d *deferredRuntime) Step(ctx context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
	return d.rt.Step(ctx, st)
}

type listenResumeLang struct{}

func (listenResumeLang) Name() string { return "listen-resume" }

func (listenResumeLang) Capabilities() flowdef.Capability {
	return flowdef.Deterministic | flowdef.StepLimit
}

func (listenResumeLang) Compile(src string, _ flowdef.ExprEnv) (flowdef.Program, error) {
	if src != "wake" {
		return nil, errors.New("unknown expression " + src)
	}
	return tryCatchProgram{key: "result", want: "event", ret: flowdef.Data{"heard": true}}, nil
}

func listenerDefinition() flowdef.Definition {
	return flowdef.Definition{Name: "listener", Version: "1", Steps: []flowdef.Step{
		{ID: "hear", Kind: flowdef.StepListen, Listen: &flowdef.ListenStep{Event: "tick", Key: "last"}, Output: "wake"},
	}}
}

func sendListen(t *testing.T, conv gohan.Conversation, session string, wantReason types.SuspendReason) types.ResumeToken {
	t.Helper()
	var token types.ResumeToken
	for ev, err := range conv.Send(defctx(), session, types.Message{
		Role:   types.RoleUser,
		Blocks: []types.Block{types.Text{Text: "go"}},
	}) {
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		if s, ok := ev.(types.Suspended); ok {
			if s.Reason != wantReason {
				t.Fatalf("reason = %q, want %q", s.Reason, wantReason)
			}
			token = s.Token
		}
	}
	if token == "" {
		t.Fatal("Send: no Suspended token")
	}
	return token
}

func TestDefinitionReplaySeams(t *testing.T) {
	t.Run("runtime.listen-delivery-on-resume", func(t *testing.T) {
		lang := listenResumeLang{}
		recovery := &deferredRuntime{}
		compile := Compiler(WithExprLang(lang))
		opts := []gohan.Option{
			gohan.WithExprLang(lang),
			gohan.WithDefinitionCompiler(func(s *gohan.Stack, def flowdef.Definition) (gohan.CompiledDefinition, error) {
				cd, err := compile(s, def)
				if err != nil {
					return cd, err
				}
				if def.Name == "listener" {
					recovery.bind(cd.NewRuntime())
				}
				return cd, nil
			}),
			gohan.WithRecoveryRuntime("listener", recovery),
		}
		def := listenerDefinition()

		st := defStores()
		stack := defStack(t, st, opts, nil, def)
		conv, err := stack.Conversation("listener")
		if err != nil {
			t.Fatalf("Conversation: %v", err)
		}
		token := sendListen(t, conv, "s-listen", types.AwaitingExternal)
		done := false
		for ev, err := range conv.Resume(defctx(), token, gohan.Deliver(json.RawMessage("event"))) {
			if err != nil {
				t.Fatalf("Resume: %v", err)
			}
			if _, ok := ev.(types.Done); ok {
				done = true
			}
		}
		if !done {
			t.Fatal("Resume: listen delivery did not complete the run")
		}

		st2 := defStores()
		stack2 := defStack(t, st2, opts, nil, def)
		conv2, err := stack2.Conversation("listener")
		if err != nil {
			t.Fatalf("Conversation recover: %v", err)
		}
		token2 := sendListen(t, conv2, "s-recover", types.AwaitingExternal)
		if _, err := st2.Checkpoints.Consume(defctx(), token2, gohan.Deliver(json.RawMessage("event"))); err != nil {
			t.Fatalf("Consume: %v", err)
		}
		if err := stack2.Recover(defctx(), 10); err != nil {
			t.Fatalf("Recover: %v", err)
		}
		lister, ok := st2.Runs.(interface {
			SessionRuns(context.Context, string) ([]stores.Run, error)
		})
		if !ok {
			t.Fatal("runs store does not list session runs")
		}
		runs, err := lister.SessionRuns(defctx(), "s-recover")
		if err != nil || len(runs) == 0 {
			t.Fatalf("SessionRuns: %v", err)
		}
		if runs[len(runs)-1].State != stores.Finished {
			t.Fatalf("recovered run state = %v, want finished", runs[len(runs)-1].State)
		}
	})

	t.Run("runtime.journal-call-id-run-scoped", func(t *testing.T) {
		s := testStack(t)
		tool := &recordingTool{name: "ticker"}
		def := flowdef.Definition{Name: "scoped", Steps: []flowdef.Step{
			{ID: "guard", Kind: flowdef.StepTry, Try: &flowdef.TryStep{
				Body: []flowdef.Step{
					{ID: "tick", Kind: flowdef.StepCall, Call: &flowdef.CallStep{Kind: flowdef.CallTool, Name: "ticker"}},
					{ID: "boom", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "boom"}},
				},
				Catch: []flowdef.Step{
					{ID: "tick", Kind: flowdef.StepCall, Call: &flowdef.CallStep{Kind: flowdef.CallTool, Name: "ticker"}},
				},
			}},
		}}
		cd, err := Compiler(OnStack(s))(s, def)
		if err != nil {
			t.Fatalf("compile: %v", err)
		}
		for _, rid := range []string{"run-a", "run-b"} {
			ctx := types.WithRunInfo(gohanctx(), types.RunInfo{RunID: rid})
			rt := cd.NewRuntime()
			if _, err := rt.Start(ctx, runtime.AgentRun{Tools: []types.Tool{tool}}); err != nil {
				t.Fatalf("Start %s: %v", rid, err)
			}
			if _, _, status, err := rt.Step(ctx, runtime.State{}); err != nil || status != runtime.DoneStatus {
				t.Fatalf("run %s: status = %v, err = %v", rid, status, err)
			}
		}
		if len(tool.calls) != 4 {
			t.Fatalf("tool calls = %d, want 4", len(tool.calls))
		}
		seen := map[string]bool{}
		for i, call := range tool.calls {
			id := call.use.ID
			if seen[id] {
				t.Errorf("call id %q repeated", id)
			}
			seen[id] = true
			rid := []string{"run-a", "run-b"}[i/2]
			if !strings.Contains(id, rid) {
				t.Errorf("call id %q misses run identity %q", id, rid)
			}
			wantCatch := i%2 == 1
			if gotCatch := strings.Contains(id, "$catch"); gotCatch != wantCatch {
				t.Errorf("call id %q catch discriminator = %t, want %t", id, gotCatch, wantCatch)
			}
		}
	})

	t.Run("subflows.nested-tool-admission", func(t *testing.T) {
		st := defStores()
		tool := newDefTool("ledger.read", types.ReadOnly)
		child := flowdef.Definition{Name: "child", Version: "1", Steps: []flowdef.Step{
			{ID: "read", Kind: flowdef.StepCall, Call: &flowdef.CallStep{Kind: flowdef.CallTool, Name: "ledger.read"}},
		}}
		parent := flowdef.Definition{Name: "parent", Version: "1", Steps: []flowdef.Step{
			{ID: "hand", Kind: flowdef.StepCall, Call: &flowdef.CallStep{Kind: flowdef.CallFlow, Name: "child"}},
		}}
		stack := defStack(t, st, nil, []types.Tool{tool}, parent, child)
		conv, err := stack.Conversation("parent")
		if err != nil {
			t.Fatalf("Conversation: %v", err)
		}
		done := false
		for ev, err := range conv.Send(defctx(), "s-nested", types.Message{
			Role:   types.RoleUser,
			Blocks: []types.Block{types.Text{Text: "go"}},
		}) {
			if err != nil {
				t.Fatalf("Send: %v", err)
			}
			if _, ok := ev.(types.Done); ok {
				done = true
			}
		}
		if !done {
			t.Fatal("Send: no Done event")
		}
		if tool.executed() != 1 {
			t.Fatalf("tool executions = %d, want 1", tool.executed())
		}
	})

	t.Run("runtime.callflow-cycle-rejected", func(t *testing.T) {
		stub := func(*gohan.Stack, flowdef.Definition) (gohan.CompiledDefinition, error) {
			return gohan.CompiledDefinition{NewRuntime: func() runtime.Runtime { return runtime.NewNative() }}, nil
		}
		self := flowdef.Definition{Name: "self", Version: "1", Steps: []flowdef.Step{
			{ID: "again", Kind: flowdef.StepCall, Call: &flowdef.CallStep{Kind: flowdef.CallFlow, Name: "self"}},
		}}
		_, err := testBuild(
			gohan.WithDefinitions(gohan.DefinitionSource{Def: self}),
			gohan.WithDefinitionCompiler(stub),
		)
		if err == nil || !strings.Contains(err.Error(), "cycle") {
			t.Fatalf("self cycle err = %v, want a cycle rejection", err)
		}
		a := flowdef.Definition{Name: "a", Version: "1", Steps: []flowdef.Step{
			{ID: "to-b", Kind: flowdef.StepCall, Call: &flowdef.CallStep{Kind: flowdef.CallFlow, Name: "b"}},
		}}
		b := flowdef.Definition{Name: "b", Version: "1", Steps: []flowdef.Step{
			{ID: "to-a", Kind: flowdef.StepCall, Call: &flowdef.CallStep{Kind: flowdef.CallFlow, Name: "a"}},
		}}
		_, err = testBuild(
			gohan.WithDefinitions(gohan.DefinitionSource{Def: a}, gohan.DefinitionSource{Def: b}),
			gohan.WithDefinitionCompiler(stub),
		)
		if err == nil || !strings.Contains(err.Error(), "cycle") {
			t.Fatalf("mutual cycle err = %v, want a cycle rejection", err)
		}

		s := testStack(t)
		cd, err := Compiler(OnStack(s))(s, self)
		if err != nil {
			t.Fatalf("compile escaped graph: %v", err)
		}
		rt := cd.NewRuntime()
		ctx := gohanctx()
		if _, err := rt.Start(ctx, runtime.AgentRun{}); err != nil {
			t.Fatalf("Start: %v", err)
		}
		_, _, _, err = rt.Step(ctx, runtime.State{})
		var lim *types.LimitExceededError
		if !errors.As(err, &lim) || lim.Limit != "MaxDepth" {
			t.Fatalf("escaped graph err = %v, want MaxDepth limit", err)
		}
	})
}
