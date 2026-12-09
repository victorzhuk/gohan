package eino

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cloudwego/eino/adk"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/limit"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

func waitFor(d time.Duration) func(context.Context) error {
	return func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
			return nil
		}
	}
}

type waitTool struct {
	wait  func(context.Context) error
	done  atomic.Int64
	calls atomic.Int64
}

func (t *waitTool) Spec() types.ToolSpec { return types.ToolSpec{Name: "echo"} }

func (t *waitTool) Call(ctx context.Context, _ json.RawMessage) (types.ToolResult, error) {
	t.calls.Add(1)
	if err := t.wait(ctx); err != nil {
		return types.ToolResult{}, err
	}
	t.done.Add(1)
	return types.ToolResult{Outcome: types.Succeeded}, nil
}

// mwModel applies one model middleware around the scripted model, so the
// governed limit step runs inside the eino turn exactly as it does on the
// native flow.
type mwModel struct {
	inner  types.Model
	mw     types.ModelMiddleware
	ledger *chains.LimitsState
	calls  int
}

func (m *mwModel) Profile() types.ModelProfile { return m.inner.Profile() }

func (m *mwModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	m.calls++
	if m.ledger != nil {
		ctx = chains.WithLimitsState(ctx, m.ledger)
	}
	return m.mw(m.inner.Generate)(ctx, req)
}

// mwTool applies one tool middleware around the double, so the governed
// tool limit step runs inside the eino tool batch.
type mwTool struct {
	inner  types.Tool
	mw     types.ToolMiddleware
	ledger *chains.LimitsState
}

func (t *mwTool) Spec() types.ToolSpec { return t.inner.Spec() }

func (t *mwTool) Call(ctx context.Context, args json.RawMessage) (types.ToolResult, error) {
	if t.ledger != nil {
		ctx = chains.WithLimitsState(ctx, t.ledger)
	}
	return t.mw(func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
		return t.inner.Call(ctx, call.Args)
	})(ctx, types.ToolUse{Args: args})
}

// limitsRun drives the shipped eino runtime over the given governed
// components, mirroring the harness loop, and reports the events.
func limitsRun(t *testing.T, model types.Model, tools []types.Tool) ([]types.Event, error) {
	t.Helper()
	rt, err := New(context.Background(), &adk.ChatModelAgent{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ag := runtime.AgentRun{
		Model: model,
		Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
			return types.ModelRequest{Messages: in.History}, nil
		},
		Tools: tools,
	}
	if _, err := rt.Start(context.Background(), ag); err != nil {
		t.Fatalf("Start: %v", err)
	}
	var evs []types.Event
	var st runtime.State
	for {
		var status runtime.Status
		st, evs, status, err = rt.Step(context.Background(), st)
		if err != nil {
			return evs, err
		}
		if status == runtime.DoneStatus {
			return evs, nil
		}
	}
}

func TestLimits(t *testing.T) {
	t.Run("limits.limits-under-foreign-backend", func(t *testing.T) {
		profile := types.ModelProfile{Name: "conformance", Version: "v1"}

		t.Run("hard cost abort", func(t *testing.T) {
			st := chains.NewLimitsState()
			spend := gohantest.NewScriptedModel(profile,
				gohantest.ToolCall("echo", map[string]string{"in": "1"}),
				gohantest.Text("expensive").WithUsage(types.Usage{InputTokens: 2}),
			)
			m := &mwModel{inner: spend, ledger: st, mw: limit.Limits(
				types.RunLimits{MaxTurns: 10, MaxToolCalls: 10, MaxCost: 0.05, MaxWallClock: time.Minute, SoftRatio: 0.8},
				types.Pricing{Input: 0.04},
			)}
			evs, err := limitsRun(t, m, []types.Tool{gohantest.NewFakeTool("echo")})
			var over *types.LimitExceededError
			if !errors.As(err, &over) || over.Limit != "MaxCost" {
				t.Fatalf("err = %v, want *LimitExceededError{Limit: MaxCost}, events %v", err, evs)
			}
			if c := st.Cost(); c <= 0.05 {
				t.Fatalf("cost = %v, want the overrun charged before the stop", c)
			}
		})

		t.Run("token budget abort", func(t *testing.T) {
			st := chains.NewLimitsState()
			turn := gohantest.ToolCall("echo", map[string]string{"in": "1"}).WithUsage(types.Usage{InputTokens: 300, OutputTokens: 100})
			spend := gohantest.NewScriptedModel(profile, turn, turn, turn)
			m := &mwModel{inner: spend, ledger: st, mw: limit.Limits(
				types.RunLimits{MaxTurns: 10, MaxToolCalls: 10, MaxCost: 1e9, MaxWallClock: time.Minute, SoftRatio: 0.8, MaxTotalTokens: 1000},
				types.Pricing{Input: 1, Output: 1},
			)}
			tool := &waitTool{wait: waitFor(0)}
			evs, err := limitsRun(t, m, []types.Tool{tool})
			var over *types.LimitExceededError
			if !errors.As(err, &over) || over.Limit != "MaxTotalTokens" {
				t.Fatalf("err = %v, want *LimitExceededError{Limit: MaxTotalTokens}, events %v", err, evs)
			}
			if over.Value != 1200 {
				t.Fatalf("abort value = %v, want the tree total 1200", over.Value)
			}
			if m.calls != 3 {
				t.Fatalf("provider calls = %d, want 3", m.calls)
			}
			if calls := tool.calls.Load(); calls != 2 {
				t.Fatalf("tool calls = %d, want the abort to stop the third tool call", calls)
			}
			if got := st.Tokens(); got != 1200 {
				t.Fatalf("tokens = %d, want 1200", got)
			}
		})

		// The stack-built foreign flow resolves the bound through WithLimits
		// and the foreign conversation. No ledger or middleware is injected.
		t.Run("token budget abort via stack", func(t *testing.T) {
			turn := gohantest.ToolCall("echo", map[string]string{"in": "1"}).WithUsage(types.Usage{InputTokens: 300, OutputTokens: 100})
			spend := gohantest.NewScriptedModel(profile, turn, turn, turn)
			tool := &waitTool{wait: waitFor(0)}
			runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now), stores.WithMemoryRunInfo(types.RunInfoFrom))
			stack, err := gohan.Build(
				gohan.WithModels(spend),
				gohan.WithModelMiddleware(limit.Limits(types.RunLimits{}, types.Pricing{Input: 1, Output: 1})),
				gohan.WithStores(stores.Stores{
					SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
					Runs:        runs,
					Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(time.Now), stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom)),
				}),
				gohan.WithLimits("chat", types.RunLimits{
					MaxTurns: 10, MaxToolCalls: 10, MaxCost: 1e9, MaxWallClock: time.Minute,
					SoftRatio: 0.8, MaxDepth: 4, MaxParallelChildren: 2, MaxParallelTools: 2,
					MaxTotalTokens: 1000,
				}),
				gohan.WithForeignAgent(gohan.ForeignSpec{
					Request:  gohan.FlowRequest{Name: "chat"},
					Profile:  conformanceProfile.Name,
					Assemble: passAssemble,
					Tools:    []types.Tool{tool},
					NewRuntime: func() runtime.Runtime {
						rt, err := New(context.Background(), &adk.ChatModelAgent{})
						if err != nil {
							t.Fatalf("new eino runtime: %v", err)
						}
						return rt
					},
				}),
			)
			if err != nil {
				t.Fatalf("build: %v", err)
			}
			conv, err := gohan.NewForeignConversation(stack, "chat",
				gohan.WithConversationRuns(runs),
				gohan.WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
			)
			if err != nil {
				t.Fatalf("foreign conversation: %v", err)
			}
			var sendErr error
			for _, err := range conv.Send(preemptPrincipal(context.Background()), "s1", types.Message{
				Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "go"}},
			}) {
				if err != nil {
					sendErr = err
					break
				}
			}
			var over *types.LimitExceededError
			if !errors.As(sendErr, &over) || over.Limit != "MaxTotalTokens" {
				t.Fatalf("err = %v, want *LimitExceededError{Limit: MaxTotalTokens} from the stack-resolved bound", sendErr)
			}
			if over.Value != 1200 {
				t.Fatalf("abort value = %v, want the tree total 1200", over.Value)
			}
			if calls := len(spend.Requests()); calls != 3 {
				t.Fatalf("provider calls = %d, want 3", calls)
			}
			if calls := tool.calls.Load(); calls != 2 {
				t.Fatalf("tool calls = %d, want the abort to stop the third tool call", calls)
			}
		})

		t.Run("wall clock", func(t *testing.T) {
			st := chains.NewLimitsState()
			tool := &mwTool{inner: &waitTool{wait: waitFor(50 * time.Millisecond)}, ledger: st, mw: limit.ToolLimits(
				types.RunLimits{MaxTurns: 10, MaxToolCalls: 10, MaxWallClock: 10 * time.Millisecond},
			)}
			model := gohantest.NewScriptedModel(profile, gohantest.ToolCall("echo", map[string]string{"in": "1"}))
			evs, err := limitsRun(t, model, []types.Tool{tool})
			var over *types.LimitExceededError
			if !errors.As(err, &over) || over.Limit != "MaxWallClock" {
				t.Fatalf("err = %v, want *LimitExceededError{Limit: MaxWallClock}, events %v", err, evs)
			}
		})

		t.Run("wall clock monotonic", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st := chains.NewLimitsState()
				tool := &mwTool{inner: &waitTool{wait: waitFor(time.Hour)}, ledger: st, mw: limit.ToolLimits(
					types.RunLimits{MaxTurns: 10, MaxToolCalls: 10, MaxWallClock: time.Second},
				)}
				model := gohantest.NewScriptedModel(profile, gohantest.ToolCall("echo", map[string]string{"in": "1"}))
				evs, err := limitsRun(t, model, []types.Tool{tool})
				var over *types.LimitExceededError
				if !errors.As(err, &over) || over.Limit != "MaxWallClock" {
					t.Fatalf("err = %v, want *LimitExceededError{Limit: MaxWallClock}, events %v", err, evs)
				}
			})
		})
	})
}
