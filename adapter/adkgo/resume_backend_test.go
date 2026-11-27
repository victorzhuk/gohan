package adkgo

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

var resumeRunLimits = types.RunLimits{
	MaxTurns:            1 << 20,
	MaxToolCalls:        1 << 20,
	MaxCost:             1e9,
	MaxWallClock:        time.Hour,
	SoftRatio:           0.8,
	MaxDepth:            16,
	MaxParallelChildren: 64,
	MaxParallelTools:    16,
}

var (
	resumeOwner    = types.Principal{Tenant: "t1", Subject: "alice"}
	resumeApprover = types.Principal{
		Tenant: "t1", Subject: "ops",
		Scopes: []string{types.ScopeSessionRead, types.ScopeSessionWrite, "approve:tool"},
	}
)

type resumePolicy struct{}

func (resumePolicy) ApprovalPolicy(context.Context, types.RiskTier, string, bool) (permission.ApprovalPolicy, error) {
	return permission.ApprovalPolicy{Scope: "approve:tool", Quorum: 1}, nil
}

type resumeCreds struct{}

func (resumeCreds) Credentials(context.Context, types.Principal) (types.Credential, error) {
	return types.Credential{}, nil
}

// resumeConfirmTool succeeds on every execution. The governed gate
// suspends the send before any execution, so the tool runs for the first
// time on the approved replay and must complete the call.
type resumeConfirmTool struct {
	calls int
}

func (t *resumeConfirmTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "confirm", Risk: types.RiskHigh, Effect: types.SideEffect}
}

func (t *resumeConfirmTool) Call(_ context.Context, _ json.RawMessage) (types.ToolResult, error) {
	t.calls++
	return types.ToolResult{Outcome: types.Succeeded}, nil
}

// upgradedRT reports a backend version newer than the checkpoints the
// shipped runtime writes, so a stored checkpoint replays instead of
// resuming natively.
type upgradedRT struct {
	*Runtime
}

func (*upgradedRT) BackendVersion() string { return "adkgo-v3" }

func resumeBackendStores() stores.Stores {
	runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now), stores.WithMemoryRunInfo(types.RunInfoFrom))
	return stores.Stores{
		SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
		Runs:        runs,
		Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(time.Now), stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom), stores.WithMemoryCheckpointRuns(runs)),
		EventLog:    stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now)),
	}
}

func resumeBackendStack(
	t *testing.T,
	model types.Model,
	tool types.Tool,
	newRT func() runtime.Runtime,
	st stores.Stores,
	tel *recordTel,
) *gohan.Stack {
	t.Helper()
	stack, err := gohan.Build(
		gohan.WithModels(model),
		gohan.WithLimitBaseline(resumeRunLimits),
		gohan.WithTelemetry(tel),
		gohan.WithStores(st),
		gohan.WithApprovalPolicySource(resumePolicy{}),
		gohan.WithCredentialSource(resumeCreds{}),
		gohan.WithForeignAgent(gohan.ForeignSpec{
			Request:    gohan.FlowRequest{Name: "chat"},
			Profile:    conformanceProfile.Name,
			Assemble:   assembleIdentity,
			NewRuntime: newRT,
			Tools:      []types.Tool{tool},
		}),
	)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return stack
}

func resumeBackendConversation(t *testing.T, stack *gohan.Stack, st stores.Stores) gohan.Conversation {
	t.Helper()
	conv, err := gohan.NewForeignConversation(stack, "chat",
		gohan.WithConversationRuns(st.Runs),
		gohan.WithConversationEventLog(st.EventLog),
		gohan.WithConversationCheckpoints(st.Checkpoints),
	)
	if err != nil {
		t.Fatalf("foreign conversation: %v", err)
	}
	return conv
}

func resumeBackendSend(t *testing.T, conv gohan.Conversation) types.ResumeToken {
	t.Helper()
	ctx := types.WithPrincipal(context.Background(), resumeOwner)
	var token types.ResumeToken
	for ev, err := range conv.Send(ctx, "s1", types.Message{
		Role:   types.RoleUser,
		Blocks: []types.Block{types.Text{Text: "go"}},
	}) {
		if err != nil {
			t.Fatalf("send: %v", err)
		}
		if s, ok := ev.(types.Suspended); ok {
			token = s.Token
		}
	}
	if token == "" {
		t.Fatal("send suspended with no token")
	}
	return token
}

func TestResumeBackendVersion(t *testing.T) {
	t.Run("agent-native-resume", func(t *testing.T) {
		tool := &resumeConfirmTool{}
		model := gohantest.NewScriptedModel(conformanceProfile,
			gohantest.ToolCall("confirm", map[string]string{"n": "1"}),
			gohantest.Text("done"),
		)
		tel := newRecordTel()
		st := resumeBackendStores()
		stack := resumeBackendStack(t, model, tool, func() runtime.Runtime {
			rt, err := New(context.Background())
			if err != nil {
				t.Errorf("new adkgo runtime: %v", err)
				return nil
			}
			return rt
		}, st, tel)
		conv := resumeBackendConversation(t, stack, st)
		token := resumeBackendSend(t, conv)

		cps := st.Checkpoints.(*stores.MemoryCheckpoints)
		cp, err := cps.Peek(context.Background(), token)
		if err != nil {
			t.Fatalf("peek checkpoint: %v", err)
		}
		if cp.BackendVersion != backendCheckpointVersion {
			t.Fatalf("checkpoint BackendVersion = %q, want %q", cp.BackendVersion, backendCheckpointVersion)
		}

		var done types.Done
		ctx := types.WithPrincipal(context.Background(), resumeApprover)
		for ev, err := range conv.Resume(ctx, token, gohan.Approve()) {
			if err != nil {
				t.Fatalf("resume: %v", err)
			}
			if d, ok := ev.(types.Done); ok {
				done = d
			}
		}
		if done.Reason != types.StopCompleted {
			t.Fatalf("done = %+v, want completed; stream yielded no completed Done", done)
		}
		if n := tel.counted("gohan.resume.fallback_replay"); n != 0 {
			t.Fatalf("gohan.resume.fallback_replay = %d, want 0", n)
		}
		if tool.calls != 1 {
			t.Fatalf("confirm calls = %d, want 1", tool.calls)
		}
	})

	t.Run("agent-upgrade-replays", func(t *testing.T) {
		tool := &resumeConfirmTool{}
		parkModel := gohantest.NewScriptedModel(conformanceProfile,
			gohantest.ToolCall("confirm", map[string]string{"n": "1"}),
			gohantest.Text("done"),
		)
		tel := newRecordTel()
		st := resumeBackendStores()
		stack := resumeBackendStack(t, parkModel, tool, func() runtime.Runtime {
			rt, err := New(context.Background())
			if err != nil {
				t.Errorf("new adkgo runtime: %v", err)
				return nil
			}
			return rt
		}, st, tel)
		conv := resumeBackendConversation(t, stack, st)
		token := resumeBackendSend(t, conv)

		cps := st.Checkpoints.(*stores.MemoryCheckpoints)
		cp, err := cps.Peek(context.Background(), token)
		if err != nil {
			t.Fatalf("peek checkpoint: %v", err)
		}
		if cp.BackendVersion != backendCheckpointVersion {
			t.Fatalf("checkpoint BackendVersion = %q, want %q", cp.BackendVersion, backendCheckpointVersion)
		}

		doneModel := gohantest.NewScriptedModel(conformanceProfile, gohantest.Text("done"))
		upgraded := resumeBackendStack(t, doneModel, tool, func() runtime.Runtime {
			rt, err := New(context.Background())
			if err != nil {
				t.Errorf("new adkgo runtime: %v", err)
				return nil
			}
			return &upgradedRT{Runtime: rt}
		}, st, tel)
		conv2 := resumeBackendConversation(t, upgraded, st)

		var done types.Done
		ctx := types.WithPrincipal(context.Background(), resumeApprover)
		for ev, err := range conv2.Resume(ctx, token, gohan.Approve()) {
			if err != nil {
				t.Fatalf("resume: %v", err)
			}
			if d, ok := ev.(types.Done); ok {
				done = d
			}
		}
		if done.Reason != types.StopCompleted {
			t.Fatalf("done = %+v, want completed; stream yielded no completed Done", done)
		}
		if n := tel.counted("gohan.resume.fallback_replay"); n != 1 {
			t.Fatalf("gohan.resume.fallback_replay = %d, want 1", n)
		}
		if tool.calls != 1 {
			t.Fatalf("confirm calls = %d, want 1", tool.calls)
		}
	})
}
