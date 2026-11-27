package eino

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/cloudwego/eino/adk"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// replayCounter records the counters the resume decision emits.
type replayCounter struct {
	counts map[string]int64
}

func newReplayCounter() *replayCounter { return &replayCounter{counts: map[string]int64{}} }

func (t *replayCounter) StartSpan(ctx context.Context, name string, attrs ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (t *replayCounter) Count(_ context.Context, name string, n int64, _ ...types.Attr) {
	t.counts[name] += n
}

func (*replayCounter) Record(context.Context, string, float64, ...types.Attr) {}

// resumeBackendStores bundles the stores one suspension shares with every
// stack that resumes it.
type resumeBackendStores struct {
	sess *stores.MemorySessionLog
	runs *stores.MemoryRuns
	cps  *stores.MemoryCheckpoints
}

func newResumeBackendStores() resumeBackendStores {
	return resumeBackendStores{
		sess: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
		runs: stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now), stores.WithMemoryRunInfo(types.RunInfoFrom)),
		cps:  stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(time.Now), stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom)),
	}
}

// resumeBackendStack builds the preemptStack shape over shared stores and a
// caller-owned runtime factory, with the replay counter wired as telemetry.
func resumeBackendStack(t *testing.T, model types.Model, tools []types.Tool, shared resumeBackendStores, tel types.Telemetry, factory func() runtime.Runtime) (*gohan.Stack, gohan.Conversation) {
	t.Helper()
	stack, err := gohan.Build(
		gohan.WithModels(model),
		gohan.WithTelemetry(tel),
		gohan.WithLimitBaseline(testRunLimits),
		gohan.WithStores(stores.Stores{
			SessionLog:  shared.sess,
			Runs:        shared.runs,
			Checkpoints: shared.cps,
		}),
		gohan.WithApprovalPolicySource(preemptPolicy{}),
		gohan.WithCredentialSource(preemptCreds{}),
		gohan.WithForeignAgent(gohan.ForeignSpec{
			Request:  gohan.FlowRequest{Name: "chat"},
			Profile:  conformanceProfile.Name,
			Assemble: passAssemble,
			Tools:    tools,
			NewRuntime: func() runtime.Runtime {
				return factory()
			},
		}),
	)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	conv, err := gohan.NewForeignConversation(stack, "chat",
		gohan.WithConversationRuns(shared.runs),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
	)
	if err != nil {
		t.Fatalf("foreign conversation: %v", err)
	}
	return stack, conv
}

// einoFactory returns the preemptStack runtime factory: a fresh eino
// runtime per run.
func einoFactory(t *testing.T) func() runtime.Runtime {
	return func() runtime.Runtime {
		rt, err := New(context.Background(), &adk.ChatModelAgent{})
		if err != nil {
			t.Fatalf("new eino runtime: %v", err)
		}
		return rt
	}
}

// upgradedBackend delegates every runtime method to the eino runtime while
// reporting the newer checkpoint version an adapter upgrade would carry.
type upgradedBackend struct {
	*Runtime
	version string
}

func (u *upgradedBackend) BackendVersion() string { return u.version }

// approverCtx authorizes the resume leg the way the approve:tool policy
// scope demands.
func approverCtx() context.Context {
	return types.WithPrincipal(context.Background(), types.Principal{
		Tenant:  "t1",
		Subject: "approver-1",
		Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite, "approve:tool"},
	})
}

// sendUntilSuspended parks one confirm ask and returns its token.
func sendUntilSuspended(t *testing.T, conv gohan.Conversation, ctx context.Context) types.ResumeToken {
	t.Helper()
	var token types.ResumeToken
	for ev, err := range conv.Send(ctx, "s1", types.Message{
		Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "go"}},
	}) {
		if err != nil {
			t.Fatalf("send: %v", err)
		}
		if s, ok := ev.(types.Suspended); ok {
			token = s.Token
		}
	}
	if token == "" {
		t.Fatal("send produced no suspension token, want the confirm ask parked")
	}
	return token
}

// confirmTool is the high-risk side-effect tool the approval gate parks on
// the send leg before any execution and the approved resume executes once
// on replay: it succeeds every time, so a resumed turn completes instead
// of re-parking.
type confirmTool struct {
	calls int
}

func (c *confirmTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "confirm", Risk: types.RiskHigh, Effect: types.SideEffect}
}

func (c *confirmTool) Call(_ context.Context, _ json.RawMessage) (types.ToolResult, error) {
	c.calls++
	return types.ToolResult{Outcome: types.Succeeded}, nil
}

func TestResumeBackendVersion(t *testing.T) {
	t.Run("agent-native-resume", func(t *testing.T) {
		shared := newResumeBackendStores()
		sink := newReplayCounter()
		tool := &confirmTool{}
		_, conv := resumeBackendStack(t, suspendModel(), []types.Tool{tool}, shared, sink, einoFactory(t))

		token := sendUntilSuspended(t, conv, preemptPrincipal(context.Background()))
		cp, err := shared.cps.Peek(context.Background(), token)
		if err != nil {
			t.Fatalf("peek: %v", err)
		}
		if cp.BackendVersion != backendCheckpointVersion {
			t.Fatalf("checkpoint BackendVersion = %q, want %q recorded at suspension time", cp.BackendVersion, backendCheckpointVersion)
		}

		done := false
		var kinds []string
		for ev, err := range conv.Resume(approverCtx(), token, gohan.Approve()) {
			if err != nil {
				t.Fatalf("resume: %v", err)
			}
			if _, ok := ev.(types.Done); ok {
				done = true
			} else {
				kinds = append(kinds, fmt.Sprintf("%T", ev))
			}
		}
		if !done {
			t.Fatalf("native resume produced no Done; other events %v", kinds)
		}
		if n := sink.counts["gohan.resume.fallback_replay"]; n != 0 {
			t.Fatalf("gohan.resume.fallback_replay = %d, want 0 for a same-version native resume", n)
		}
		if tool.calls != 1 {
			t.Fatalf("confirm tool executed %d times, want exactly once on the approved replay", tool.calls)
		}
	})

	t.Run("agent-upgrade-replays", func(t *testing.T) {
		shared := newResumeBackendStores()
		sink := newReplayCounter()
		tool := &confirmTool{}
		// One scripted instance across both stacks: a fresh script on the
		// upgraded stack would re-emit the parked confirm call and execute
		// the tool twice.
		model := suspendModel()
		_, first := resumeBackendStack(t, model, []types.Tool{tool}, shared, sink, einoFactory(t))

		token := sendUntilSuspended(t, first, preemptPrincipal(context.Background()))
		cp, err := shared.cps.Peek(context.Background(), token)
		if err != nil {
			t.Fatalf("peek: %v", err)
		}
		if cp.BackendVersion != backendCheckpointVersion {
			t.Fatalf("checkpoint BackendVersion = %q, want %q before the upgrade", cp.BackendVersion, backendCheckpointVersion)
		}

		upgraded := func() runtime.Runtime {
			rt, err := New(context.Background(), &adk.ChatModelAgent{})
			if err != nil {
				t.Fatalf("new eino runtime: %v", err)
			}
			return &upgradedBackend{Runtime: rt, version: "eino-v2"}
		}
		_, second := resumeBackendStack(t, model, []types.Tool{tool}, shared, sink, upgraded)

		done := false
		var kinds []string
		for ev, err := range second.Resume(approverCtx(), token, gohan.Approve()) {
			if err != nil {
				t.Fatalf("resume: %v", err)
			}
			if _, ok := ev.(types.Done); ok {
				done = true
			} else {
				kinds = append(kinds, fmt.Sprintf("%T", ev))
			}
		}
		if !done {
			t.Fatalf("replayed resume produced no Done; other events %v", kinds)
		}
		if n := sink.counts["gohan.resume.fallback_replay"]; n != 1 {
			t.Fatalf("gohan.resume.fallback_replay = %d, want 1 for a version-mismatch replay", n)
		}
		if tool.calls != 1 {
			t.Fatalf("confirm tool executed %d times, want exactly once on the upgraded replay", tool.calls)
		}
	})
}
