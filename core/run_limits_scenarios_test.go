package gohan_test

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/limit"
)

// scenarioModel is a fake provider: it counts every Generate as a provider
// call and reports a profile with parallel tools enabled.
type scenarioModel struct {
	fn    types.ModelFunc
	calls atomic.Int64
}

func (m *scenarioModel) Profile() types.ModelProfile {
	return types.ModelProfile{
		Name: "scenario",
		Caps: types.Caps{Tools: true, ParallelTools: true, Streaming: true},
	}
}

func (m *scenarioModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	m.calls.Add(1)
	return m.fn(ctx, req)
}

// barrierTool is a ReadOnly tool that reports its peak concurrency and
// holds each call until `at` calls run at once or the guard elapses.
type barrierTool struct {
	inFlight atomic.Int64
	peak     atomic.Int64
	at       int
	release  chan struct{}
	once     sync.Once
}

func newBarrierTool(at int) *barrierTool {
	return &barrierTool{at: at, release: make(chan struct{})}
}

func (b *barrierTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "echo", Effect: types.ReadOnly}
}

func (b *barrierTool) Call(ctx context.Context, _ jsontext.Value) (types.ToolResult, error) {
	cur := b.inFlight.Add(1)
	defer b.inFlight.Add(-1)
	for {
		p := b.peak.Load()
		if cur <= p || b.peak.CompareAndSwap(p, cur) {
			break
		}
	}
	if cur >= int64(b.at) {
		b.once.Do(func() { close(b.release) })
	}
	select {
	case <-b.release:
	case <-ctx.Done():
		return types.ToolResult{}, ctx.Err()
	case <-time.After(500 * time.Millisecond):
	}
	return types.ToolResult{Content: []types.Block{types.Text{Text: "ok"}}, Outcome: types.Succeeded}, nil
}

// toolLoopTurn answers every first turn with one tool call and every later
// turn, once a tool result is in the history, with a plain stop.
func toolLoopTurn(usage *types.Usage) types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			for _, m := range req.Messages {
				for _, b := range m.Blocks {
					if _, ok := b.(types.ToolResult); ok {
						yield(types.ModelChunk{Kind: types.DeltaText, Delta: "done"}, nil)
						yield(types.ModelChunk{Finish: types.FinishStop}, nil)
						return
					}
				}
			}
			yield(types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "echo", Args: jsontext.Value(`{}`)}}, nil)
			yield(types.ModelChunk{Finish: types.FinishToolUse, Usage: usage}, nil)
		}
	}
}

// alwaysToolTurn keeps issuing one tool call per turn, so a run only ends
// when a limit stops it.
func alwaysToolTurn() types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "echo", Args: jsontext.Value(`{}`)}}, nil)
			yield(types.ModelChunk{Finish: types.FinishToolUse}, nil)
		}
	}
}

// sixToolTurn answers the first turn with a batch of six read-only calls
// and every later turn with a plain stop.
func sixToolTurn() types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			for _, m := range req.Messages {
				for _, b := range m.Blocks {
					if _, ok := b.(types.ToolResult); ok {
						yield(types.ModelChunk{Kind: types.DeltaText, Delta: "done"}, nil)
						yield(types.ModelChunk{Finish: types.FinishStop}, nil)
						return
					}
				}
			}
			for i := 1; i <= 6; i++ {
				yield(types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{
					ID:   fmt.Sprintf("c%d", i),
					Name: "echo",
					Args: jsontext.Value(`{}`),
				}}, nil)
			}
			yield(types.ModelChunk{Finish: types.FinishToolUse}, nil)
		}
	}
}

func scenarioStores() gohan.Option {
	return gohan.WithStores(stores.Stores{
		SessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
	})
}

func scenarioNative(name string, tools ...types.Tool) gohan.NativeSpec {
	return gohan.NativeSpec{
		Request: gohan.FlowRequest{Name: name},
		Profile: "scenario",
		Tools:   tools,
		Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
			return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
		},
	}
}

func scenarioConversation(t *testing.T, stack *gohan.Stack, name string) gohan.Conversation {
	t.Helper()
	conv, err := gohan.NewNativeConversation(stack, name,
		gohan.WithConversationRuns(stores.NewMemoryRuns(
			stores.WithMemoryRunClock(time.Now),
			stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
				p, ok := types.PrincipalFrom(ctx)
				return types.RunInfo{Principal: p}, ok
			}),
		)),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
	)
	if err != nil {
		t.Fatalf("new native conversation: %v", err)
	}
	return conv
}

func scenarioPrincipal(ctx context.Context) context.Context {
	return gohan.WithPrincipal(ctx, types.Principal{Tenant: "t-a", Subject: "u1"})
}

func scenarioUserMsg(text string) types.Message {
	return types.Message{
		Role: types.RoleUser,
		Blocks: []types.Block{types.Text{
			BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginUser}},
			Text:      text,
		}},
	}
}

type scenarioStream struct {
	evs []types.Event
	err error
}

func scenarioCollect(seq iter.Seq2[types.Event, error]) scenarioStream {
	var res scenarioStream
	for e, err := range seq {
		if err != nil {
			res.err = err
			return res
		}
		res.evs = append(res.evs, e)
	}
	return res
}

func scenarioDone(evs []types.Event) (types.Done, bool) {
	for _, ev := range evs {
		if d, ok := ev.(types.Done); ok {
			return d, true
		}
	}
	return types.Done{}, false
}

func scenarioBuild(t *testing.T, opts ...gohan.Option) *gohan.Stack {
	t.Helper()
	stack, err := gohan.Build(opts...)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return stack
}

// fullLimits fills every required field so an override only needs to name
// the fields it changes.
func fullLimits(turns int, cost float64) types.RunLimits {
	return types.RunLimits{
		MaxTurns:            turns,
		MaxToolCalls:        50,
		MaxWallClock:        time.Minute,
		SoftRatio:           0.8,
		MaxDepth:            2,
		MaxParallelChildren: 4,
		MaxParallelTools:    4,
		MaxCost:             cost,
	}
}

func TestLimitResolutionScenarios(t *testing.T) {
	t.Run("limits.override-option-order", func(t *testing.T) {
		override := fullLimits(3, 0)
		preset := std.Agentic().Options()
		if preset == nil {
			t.Fatal("agentic preset carries no options")
		}
		namedFirst := append([]gohan.Option{gohan.WithLimits("chat", override)}, preset...)
		presetFirst := append(append([]gohan.Option{}, preset...), gohan.WithLimits("chat", override))

		var last *gohan.Stack
		for i, opts := range [][]gohan.Option{namedFirst, presetFirst} {
			model := &scenarioModel{fn: toolLoopTurn(nil)}
			stack := scenarioBuild(t, append([]gohan.Option{
				scenarioStores(),
				gohan.WithModels(model),
				gohan.WithNativeAgent(scenarioNative("chat", noopScenarioTool{})),
			}, opts...)...)
			l, ok := stack.Limits("chat")
			if !ok {
				t.Fatalf("order %d: flow has no resolved limits", i)
			}
			if l.MaxTurns != 3 {
				t.Fatalf("order %d: resolved MaxTurns = %d, want the named 3", i, l.MaxTurns)
			}
			if ex := stack.Explain("chat"); ex.Limits.MaxTurns != 3 {
				t.Fatalf("order %d: explain MaxTurns = %d (stack limits %d %+v), want the named 3", i, ex.Limits.MaxTurns, l.MaxTurns, l)
			}
			last = stack
		}

		// The running driver stops at the named value too: the preset
		// allows 50 turns, the override stops the run after three model
		// calls.
		model := &scenarioModel{fn: alwaysToolTurn()}
		stack := scenarioBuild(t, scenarioStores(), gohan.WithModels(model), gohan.WithNativeAgent(scenarioNative("chat", noopScenarioTool{})), gohan.WithLimits("chat", override))
		_ = last
		res := scenarioCollect(scenarioConversation(t, stack, "chat").Send(scenarioPrincipal(context.Background()), "s1", scenarioUserMsg("go")))
		if res.err != nil {
			t.Fatalf("send: %v", res.err)
		}
		done, ok := scenarioDone(res.evs)
		if !ok || done.Reason != types.StopLimit {
			t.Fatalf("run did not stop on the limit: done=%v ok=%v", done, ok)
		}
		if calls := model.calls.Load(); calls != 3 {
			t.Fatalf("provider calls = %d, want 3 at the named MaxTurns", calls)
		}
	})

	t.Run("limits.override-zero-semantics", func(t *testing.T) {
		baseline := fullLimits(6, 0.5)
		var logBuf bytes.Buffer
		model := &scenarioModel{fn: toolLoopTurn(nil)}
		stack := scenarioBuild(t,
			scenarioStores(),
			gohan.WithModels(model),
			gohan.WithLogger(slog.New(slog.NewTextHandler(&logBuf, nil))),
			gohan.WithLimitBaseline(baseline),
			gohan.WithNativeAgent(scenarioNative("chat", noopScenarioTool{})),
			gohan.WithLimits("chat", types.RunLimits{}),
		)
		l, ok := stack.Limits("chat")
		if !ok {
			t.Fatal("flow has no resolved limits")
		}
		if l.MaxTurns != 6 {
			t.Fatalf("MaxTurns = %d, want the inherited preset 6", l.MaxTurns)
		}
		if l.MaxCost != 0 {
			t.Fatalf("MaxCost = %g, want unbounded 0 in a named override", l.MaxCost)
		}
		if !strings.Contains(logBuf.String(), "chat") {
			t.Fatalf("build log %q does not name the unbounded flow", logBuf.String())
		}
		if ex := stack.Explain("chat"); ex.Limits.MaxCost != 0 || ex.Limits.MaxTurns != 6 {
			t.Fatalf("explain limits = %+v, want turns 6 with unbounded cost", ex.Limits)
		}
	})

	t.Run("limits.native-no-implicit-bounds", func(t *testing.T) {
		model := &scenarioModel{fn: toolLoopTurn(nil)}
		_, err := gohan.Build(
			scenarioStores(),
			gohan.WithModels(model),
			gohan.WithNativeAgent(scenarioNative("bare", noopScenarioTool{})),
		)
		if err == nil {
			t.Fatal("limit-less flow built without a preset")
		}
		if !strings.Contains(err.Error(), "bare") {
			t.Fatalf("err %q does not name the flow", err)
		}
		if calls := model.calls.Load(); calls != 0 {
			t.Fatalf("provider calls = %d, want 0 before any run", calls)
		}
	})

	t.Run("limits.preset-optout-explicit-bounds", func(t *testing.T) {
		opted := std.Interactive().WithoutLimits()
		if _, ok := opted.LimitsMiddleware(); ok {
			t.Fatal("WithoutLimits kept the limit middleware")
		}
		named := fullLimits(4, 0.25)
		model := &scenarioModel{fn: toolLoopTurn(nil)}
		stack := scenarioBuild(t,
			append([]gohan.Option{
				scenarioStores(),
				gohan.WithModels(model),
				gohan.WithNativeAgent(scenarioNative("chat", noopScenarioTool{})),
			}, append(opted.Options(), gohan.WithLimits("chat", named))...)...,
		)
		l, ok := stack.Limits("chat")
		if !ok {
			t.Fatal("named limits missing after WithoutLimits")
		}
		if l.MaxTurns != 4 || l.MaxCost != 0.25 {
			t.Fatalf("resolved = %d turns at cost %g, want the named 4 at 0.25", l.MaxTurns, l.MaxCost)
		}
		ex := stack.Explain("chat")
		if ex.Limits.MaxTurns != 4 || ex.Limits.MaxCost != 0.25 {
			t.Fatalf("explain limits = %+v, want the named bounds", ex.Limits)
		}
		for _, s := range append(append([]chains.StepInfo{}, ex.Steps...), ex.ToolSteps...) {
			if s.Kind == chains.KindLimit {
				t.Fatalf("step %q kept a limit step after WithoutLimits", s.Name)
			}
		}
	})

	t.Run("limits.override-enforced", func(t *testing.T) {
		priced := std.Preset{
			Name:      "priced",
			Prompts:   std.DefaultPrompts,
			ToolChain: chains.ToolChain{{Name: "limits", Kind: chains.KindLimit, Use: limit.ToolLimits(fullLimits(8, 5))}},
			Limits:    fullLimits(8, 5),
			Pricing:   types.Pricing{Input: 1, Output: 1},
		}
		override := fullLimits(8, 0.05)
		model := &scenarioModel{fn: toolLoopTurn(&types.Usage{InputTokens: 1, OutputTokens: 1})}
		stack := scenarioBuild(t,
			append([]gohan.Option{
				scenarioStores(),
				gohan.WithModels(model),
				gohan.WithNativeAgent(scenarioNative("chat", noopScenarioTool{})),
			}, append(priced.Options(), gohan.WithLimits("chat", override))...)...,
		)
		if ex := stack.Explain("chat"); ex.Limits.MaxCost != 0.05 || ex.Limits.MaxTurns != 8 {
			t.Fatalf("explain limits = %+v, want the named override", ex.Limits)
		}
		res := scenarioCollect(scenarioConversation(t, stack, "chat").Send(scenarioPrincipal(context.Background()), "s1", scenarioUserMsg("go")))
		var over *types.LimitExceededError
		if !errors.As(res.err, &over) || over.Limit != "MaxCost" {
			t.Fatalf("err = %v, want MaxCost abort at the named limit", res.err)
		}
		if calls := model.calls.Load(); calls != 1 {
			t.Fatalf("provider calls = %d, want the abort after the first call", calls)
		}
	})

	t.Run("limits.parallel-tools-resolved", func(t *testing.T) {
		barrier := newBarrierTool(2)
		model := &scenarioModel{fn: sixToolTurn()}
		stack := scenarioBuild(t,
			scenarioStores(),
			gohan.WithModels(model),
			gohan.MaxParallelTools(8),
			gohan.WithNativeAgent(scenarioNative("chat", barrier)),
			gohan.WithLimits("chat", fullLimits(8, 0)),
		)
		// fullLimits carries MaxParallelTools 4; the resolved flow limit of
		// the scenario tightens it to two.
		resolved, _ := stack.Limits("chat")
		if resolved.MaxParallelTools != 4 {
			t.Fatalf("resolved MaxParallelTools = %d, want 4", resolved.MaxParallelTools)
		}
		res := scenarioCollect(scenarioConversation(t, stack, "chat").Send(scenarioPrincipal(context.Background()), "s1", scenarioUserMsg("go")))
		if res.err != nil {
			t.Fatalf("send: %v", res.err)
		}
		if _, ok := scenarioDone(res.evs); !ok {
			t.Fatal("run finished without a Done event")
		}
		if peak := barrier.peak.Load(); peak != 2 {
			t.Fatalf("peak concurrent tools = %d, want the resolved cap 2", peak)
		}
	})
}

// noopScenarioTool is the ReadOnly tool the conversation scenarios run.
type noopScenarioTool struct{}

func (noopScenarioTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "echo", Effect: types.ReadOnly}
}

func (noopScenarioTool) Call(context.Context, jsontext.Value) (types.ToolResult, error) {
	return types.ToolResult{Content: []types.Block{types.Text{Text: "echoed"}}, Outcome: types.Succeeded}, nil
}
