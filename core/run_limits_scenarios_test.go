package gohan_test

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"math"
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
	return scenarioConversationRuns(t, stack, name, scenarioRuns())
}

func scenarioRuns() *stores.MemoryRuns {
	return stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
			p, ok := types.PrincipalFrom(ctx)
			return types.RunInfo{Principal: p}, ok
		}),
	)
}

// scenarioConversationRuns builds the scenario conversation over a caller
// held runs store, so a test can read the durable run rows afterwards.
func scenarioConversationRuns(t *testing.T, stack *gohan.Stack, name string, runs *stores.MemoryRuns, extra ...gohan.ConversationOption) gohan.Conversation {
	t.Helper()
	opts := append([]gohan.ConversationOption{
		gohan.WithConversationRuns(runs),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
	}, extra...)
	conv, err := gohan.NewNativeConversation(stack, name, opts...)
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

// tokenToolTurn answers every call with one tool call carrying usage, so a
// run only ends at a limit.
func tokenToolTurn(usage types.Usage) types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{
				ID: "c1", Name: "echo", Args: jsontext.Value(`{}`),
			}}, nil)
			yield(types.ModelChunk{Finish: types.FinishToolUse, Usage: &usage}, nil)
		}
	}
}

type tokenCountingTool struct{ calls atomic.Int64 }

func (t *tokenCountingTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "echo", Effect: types.ReadOnly}
}

func (t *tokenCountingTool) Call(context.Context, jsontext.Value) (types.ToolResult, error) {
	t.calls.Add(1)
	return types.ToolResult{Content: []types.Block{types.Text{Text: "echoed"}}, Outcome: types.Succeeded}, nil
}

// tokenWarningProbe records the ledger warnings visible at each provider
// boundary before the call runs.
type tokenWarningProbe struct {
	fn      types.ModelFunc
	calls   atomic.Int64
	mu      sync.Mutex
	atEntry [][]types.LimitWarning
}

func (m *tokenWarningProbe) Profile() types.ModelProfile {
	return types.ModelProfile{
		Name: "scenario",
		Caps: types.Caps{Tools: true, ParallelTools: true, Streaming: true},
	}
}

func (m *tokenWarningProbe) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	m.calls.Add(1)
	var seen []types.LimitWarning
	if st, ok := chains.LimitsStateFrom(ctx); ok {
		seen = st.Warnings()
	}
	m.mu.Lock()
	m.atEntry = append(m.atEntry, seen)
	m.mu.Unlock()
	return m.fn(ctx, req)
}

func (m *tokenWarningProbe) warningsAtEntry() [][]types.LimitWarning {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([][]types.LimitWarning(nil), m.atEntry...)
}

// tokenPricedPreset carries the limit step the token bound enforces through,
// priced so a charged call is observable in cost.
func tokenPricedPreset() std.Preset {
	l := fullLimits(8, 0)
	return std.Preset{
		Name:      "token-priced",
		Prompts:   std.DefaultPrompts,
		ToolChain: chains.ToolChain{{Name: "limits", Kind: chains.KindLimit, Use: limit.ToolLimits(l)}},
		Limits:    l,
		Pricing:   types.Pricing{Input: 1, Output: 1},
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

	t.Run("limits.token-budget-negative-rejected", func(t *testing.T) {
		badNamed := fullLimits(3, 0)
		badNamed.MaxTotalTokens = -1
		model := &scenarioModel{fn: toolLoopTurn(nil)}
		opts := []gohan.Option{
			scenarioStores(),
			gohan.WithModels(model),
			gohan.WithNativeAgent(scenarioNative("chat", noopScenarioTool{})),
		}
		opts = append(opts, std.Agentic().Options()...)
		opts = append(opts, gohan.WithLimits("chat", badNamed))
		if _, err := gohan.Build(opts...); err == nil ||
			!strings.Contains(err.Error(), "chat") || !strings.Contains(err.Error(), "MaxTotalTokens") {
			t.Fatalf("named negative bound error = %v, want the flow and field named", err)
		}
		if calls := model.calls.Load(); calls != 0 {
			t.Fatalf("provider calls = %d, want 0 before any run", calls)
		}

		badBaseline := fullLimits(3, 0)
		badBaseline.MaxTotalTokens = -1
		model = &scenarioModel{fn: toolLoopTurn(nil)}
		opts = []gohan.Option{
			scenarioStores(),
			gohan.WithModels(model),
			gohan.WithNativeAgent(scenarioNative("chat", noopScenarioTool{})),
		}
		opts = append(opts, std.Agentic().Options()...)
		opts = append(opts, gohan.WithLimitBaseline(badBaseline))
		if _, err := gohan.Build(opts...); err == nil ||
			!strings.Contains(err.Error(), "chat") || !strings.Contains(err.Error(), "MaxTotalTokens") {
			t.Fatalf("baseline negative bound error = %v, want the flow and field named", err)
		}
		if calls := model.calls.Load(); calls != 0 {
			t.Fatalf("provider calls = %d, want 0 before any run", calls)
		}
	})

	t.Run("limits.token-budget-unset", func(t *testing.T) {
		usage := types.Usage{InputTokens: 5_000_000, OutputTokens: 5_000_000}
		model := &scenarioModel{fn: func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Kind: types.DeltaText, Delta: "done"}, nil)
				yield(types.ModelChunk{Finish: types.FinishStop, Usage: &usage}, nil)
			}
		}}
		var settled atomic.Int64
		probe := func(next types.ModelFunc) types.ModelFunc {
			return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					for chunk, err := range next(ctx, req) {
						if !yield(chunk, err) {
							return
						}
					}
					if st, ok := chains.LimitsStateFrom(ctx); ok {
						settled.Store(st.TreeTokens())
					}
				}
			}
		}
		var logBuf bytes.Buffer
		opts := []gohan.Option{
			scenarioStores(),
			gohan.WithModels(model),
			gohan.WithModelMiddleware(probe),
			gohan.WithLogger(slog.New(slog.NewTextHandler(&logBuf, nil))),
			gohan.WithNativeAgent(scenarioNative("chat", noopScenarioTool{})),
		}
		// No named entry: the preset baseline is the only source of the
		// token bound, so a positive baseline cannot hide behind a zero.
		opts = append(opts, std.Agentic().Options()...)
		stack := scenarioBuild(t, opts...)
		if ex := stack.Explain("chat"); ex.Limits.MaxTotalTokens != 0 {
			t.Fatalf("unset token bound resolved to %d, want 0", ex.Limits.MaxTotalTokens)
		}
		res := scenarioCollect(scenarioConversation(t, stack, "chat").Send(scenarioPrincipal(context.Background()), "s1", scenarioUserMsg("go")))
		if res.err != nil {
			t.Fatalf("send: %v", res.err)
		}
		done, ok := scenarioDone(res.evs)
		if !ok || done.Reason != types.StopCompleted {
			t.Fatalf("run ended done=%v ok=%v, want normal completion", done, ok)
		}
		if calls := model.calls.Load(); calls != 1 {
			t.Fatalf("provider calls = %d, want the single settling turn", calls)
		}
		if got := settled.Load(); got != 10_000_000 {
			t.Fatalf("settled tokens = %d, want the full response 10000000", got)
		}
		for _, ev := range res.evs {
			if w, ok := ev.(types.LimitWarning); ok {
				t.Fatalf("unbounded run warned on %+v", w)
			}
		}
		var warns []string
		for _, line := range strings.Split(strings.TrimRight(logBuf.String(), "\n"), "\n") {
			if strings.Contains(line, "level=WARN") {
				warns = append(warns, line)
			}
		}
		if len(warns) != 1 {
			t.Fatalf("build log warned %d times, want one unbounded-cost warn: %q", len(warns), logBuf.String())
		}
		if !strings.Contains(warns[0], "run cost limit is unbounded") {
			t.Fatalf("warn %q does not name the unbounded cost limit", warns[0])
		}
	})

	t.Run("limits.max-tool-calls-stops-before-turn", func(t *testing.T) {
		limits := fullLimits(8, 0)
		limits.MaxToolCalls = 1
		model := &scenarioModel{fn: alwaysToolTurn()}
		tool := &successCountingScenarioTool{}
		stack := scenarioBuild(t,
			scenarioStores(),
			gohan.WithModels(model),
			gohan.WithNativeAgent(scenarioNative("chat", tool)),
			gohan.WithLimits("chat", limits),
		)
		res := scenarioCollect(scenarioConversation(t, stack, "chat").Send(scenarioPrincipal(context.Background()), "s1", scenarioUserMsg("go")))
		if res.err != nil {
			t.Fatalf("send: %v", res.err)
		}
		done, ok := scenarioDone(res.evs)
		if !ok || done.Reason != types.StopLimit {
			t.Fatalf("run ended done=%v ok=%v, want StopLimit", done, ok)
		}
		if calls := model.calls.Load(); calls != 1 {
			t.Fatalf("provider calls = %d, want 1 without a turn past MaxToolCalls", calls)
		}
		if calls := tool.calls.Load(); calls != 1 {
			t.Fatalf("successful tool calls = %d, want exactly 1 before Done", calls)
		}
	})

	t.Run("limits.token-budget-baseline-zero", func(t *testing.T) {
		baseline := fullLimits(8, 0)
		baseline.MaxTotalTokens = 1000
		named := fullLimits(2, 0)
		presetOpts := std.Interactive().Options()
		baseOpt := gohan.WithLimitBaseline(baseline)
		namedOpt := gohan.WithLimits("chat", named)

		first := append(append([]gohan.Option{}, presetOpts...), baseOpt)
		first = append(first, namedOpt)
		second := append([]gohan.Option{namedOpt}, presetOpts...)
		second = append(second, baseOpt)
		for i, opts := range [][]gohan.Option{first, second} {
			model := &scenarioModel{fn: tokenToolTurn(types.Usage{InputTokens: 2000})}
			all := []gohan.Option{
				scenarioStores(),
				gohan.WithModels(model),
				gohan.WithNativeAgent(scenarioNative("chat", noopScenarioTool{})),
				gohan.WithNativeAgent(scenarioNative("other", noopScenarioTool{})),
			}
			all = append(all, opts...)
			stack := scenarioBuild(t, all...)
			if ex := stack.Explain("chat"); ex.Limits.MaxTotalTokens != 0 {
				t.Fatalf("order %d: explain token bound = %d, want the named zero", i, ex.Limits.MaxTotalTokens)
			}
			if ex := stack.Explain("other"); ex.Limits.MaxTotalTokens != 1000 {
				t.Fatalf("order %d: unnamed flow token bound = %d, want the baseline 1000", i, ex.Limits.MaxTotalTokens)
			}
			res := scenarioCollect(scenarioConversation(t, stack, "chat").Send(scenarioPrincipal(context.Background()), "s1", scenarioUserMsg("go")))
			if res.err != nil {
				t.Fatalf("order %d: send: %v", i, res.err)
			}
			done, ok := scenarioDone(res.evs)
			if !ok || done.Reason != types.StopLimit {
				t.Fatalf("order %d: run ended done=%v ok=%v, want the MaxTurns StopLimit", i, done, ok)
			}
			if calls := model.calls.Load(); calls != 2 {
				t.Fatalf("order %d: provider calls = %d, want 2 at MaxTurns", i, calls)
			}
		}
	})

	t.Run("limits.token-budget-optout", func(t *testing.T) {
		named := fullLimits(4, 0)
		named.MaxTotalTokens = 1000
		// Control: the same priced run with the preset limit step kept
		// aborts on the typed error, so the opt-out assertions below
		// prove the opt-out rather than an inert fixture.
		control := &scenarioModel{fn: toolLoopTurn(&types.Usage{InputTokens: 2000})}
		controlOpts := []gohan.Option{
			scenarioStores(),
			gohan.WithModels(control),
			gohan.WithNativeAgent(scenarioNative("chat", noopScenarioTool{})),
		}
		controlOpts = append(controlOpts, tokenPricedPreset().Options()...)
		controlOpts = append(controlOpts, gohan.WithLimits("chat", named))
		controlRes := scenarioCollect(scenarioConversation(t, scenarioBuild(t, controlOpts...), "chat").Send(
			scenarioPrincipal(context.Background()), "s1", scenarioUserMsg("go"),
		))
		var controlAbort *types.LimitExceededError
		if !errors.As(controlRes.err, &controlAbort) || controlAbort.Limit != "MaxTotalTokens" {
			t.Fatalf("control err = %v, want *LimitExceededError{Limit: MaxTotalTokens}", controlRes.err)
		}
		if controlAbort.Value != 2000 {
			t.Fatalf("control abort value = %g, want the settled 2000", controlAbort.Value)
		}
		if calls := control.calls.Load(); calls != 1 {
			t.Fatalf("control provider calls = %d, want the abort on the first settlement", calls)
		}
		opted := std.Interactive().WithoutLimits()
		model := &scenarioModel{fn: toolLoopTurn(&types.Usage{InputTokens: 2000})}
		var settledTokens atomic.Int64
		var sawLedger atomic.Bool
		observe := func(next types.ModelFunc) types.ModelFunc {
			return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					st, hasLedger := chains.LimitsStateFrom(ctx)
					for chunk, err := range next(ctx, req) {
						if !yield(chunk, err) {
							return
						}
					}
					if hasLedger {
						sawLedger.Store(true)
						settledTokens.Store(st.TreeTokens())
					}
				}
			}
		}
		opts := []gohan.Option{
			scenarioStores(),
			gohan.WithModels(model),
			gohan.WithNativeAgent(scenarioNative("chat", noopScenarioTool{})),
			gohan.WithModelMiddleware(observe),
		}
		opts = append(opts, opted.Options()...)
		opts = append(opts, gohan.WithLimits("chat", named))
		stack := scenarioBuild(t, opts...)
		ex := stack.Explain("chat")
		if ex.Limits.MaxTotalTokens != 1000 {
			t.Fatalf("explain token bound = %d, want the resolved 1000", ex.Limits.MaxTotalTokens)
		}
		for _, s := range append(append([]chains.StepInfo{}, ex.Steps...), ex.ToolSteps...) {
			if s.Kind == chains.KindLimit {
				t.Fatalf("step %q kept a limit step after WithoutLimits", s.Name)
			}
		}
		res := scenarioCollect(scenarioConversation(t, stack, "chat").Send(scenarioPrincipal(context.Background()), "s1", scenarioUserMsg("go")))
		if res.err != nil {
			t.Fatalf("send: %v", res.err)
		}
		done, ok := scenarioDone(res.evs)
		if !ok || done.Reason == types.StopLimit {
			t.Fatalf("run ended done=%v ok=%v, want a non-limit Done", done, ok)
		}
		if done.Cost != 0 {
			t.Fatalf("done cost = %g, want no settlement without a limit step", done.Cost)
		}
		if !sawLedger.Load() {
			t.Fatal("the run carried no ledger, the zero-spend check read nothing")
		}
		if spent := settledTokens.Load(); spent != 0 {
			t.Fatalf("settled tokens = %d, want zero spend without a limit step", spent)
		}
		for _, ev := range res.evs {
			if w, ok := ev.(types.LimitWarning); ok {
				t.Fatalf("opted-out run warned on %+v", w)
			}
		}
		boundary := gohan.FlowFunc[boundaryIn, boundaryOut]("boundary", func(ctx context.Context, _ boundaryIn) (boundaryOut, error) {
			return boundaryOut{}, nil
		}, gohan.AllowAnonymousFlow())
		boundaryTool, err := stack.FlowAsTool("boundary", boundary, gohan.WithDescription("boundary"), gohan.WithChildEffect(types.ReadOnly))
		if err != nil {
			t.Fatalf("boundary as tool: %v", err)
		}
		ledger := chains.NewLimitsState()
		ledger.Charge(types.Usage{InputTokens: 1200}, types.Pricing{})
		ctx := chains.WithLimitsState(types.WithRunInfo(context.Background(), types.RunInfo{
			RunID:     "run-chat",
			RootRunID: "run-chat",
			SessionID: "s1",
			Flow:      "chat",
		}), ledger)
		if _, err := boundaryTool.Call(ctx, nil); err != nil {
			t.Fatalf("boundary call: %v", err)
		}
	})

	t.Run("limits.parallel-tools-resolved", func(t *testing.T) {
		barrier := newBarrierTool(2)
		model := &scenarioModel{fn: sixToolTurn()}
		named := fullLimits(8, 0)
		named.MaxParallelTools = 2
		stack := scenarioBuild(t,
			scenarioStores(),
			gohan.WithModels(model),
			gohan.MaxParallelTools(8),
			gohan.WithNativeAgent(scenarioNative("chat", barrier)),
			gohan.WithLimits("chat", named),
		)
		resolved, _ := stack.Limits("chat")
		if resolved.MaxParallelTools != 2 {
			t.Fatalf("resolved MaxParallelTools = %d, want 2", resolved.MaxParallelTools)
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

type boundaryIn struct{}

type boundaryOut struct{}

func TestTokenBudgetScenarios(t *testing.T) {
	t.Run("limits.token-budget-abort", func(t *testing.T) {
		model := &tokenWarningProbe{fn: tokenToolTurn(types.Usage{InputTokens: 300, OutputTokens: 100})}
		tool := &tokenCountingTool{}
		named := fullLimits(8, 0)
		named.MaxTotalTokens = 1000
		preset := tokenPricedPreset()
		opts := []gohan.Option{
			scenarioStores(),
			gohan.WithModels(model),
			gohan.WithNativeAgent(scenarioNative("chat", tool)),
		}
		opts = append(opts, preset.Options()...)
		opts = append(opts, gohan.WithLimits("chat", named))
		stack := scenarioBuild(t, opts...)

		runs := scenarioRuns()
		cps := stores.NewMemoryCheckpoints(
			stores.WithMemoryCheckpointClock(time.Now),
			stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
		)
		conv := scenarioConversationRuns(t, stack, "chat", runs, gohan.WithConversationCheckpoints(cps))

		var (
			events  []types.Event
			sendErr error
		)
		for ev, err := range conv.Send(
			scenarioPrincipal(context.Background()), "s1", scenarioUserMsg("go"),
		) {
			if err != nil {
				sendErr = err
				break
			}
			events = append(events, ev)
		}
		var over *types.LimitExceededError
		if !errors.As(sendErr, &over) || over.Limit != "MaxTotalTokens" {
			t.Fatalf("err = %v, want *LimitExceededError{Limit: MaxTotalTokens}", sendErr)
		}
		if over.Value != 1200 {
			t.Fatalf("abort value = %g, want the tree total 1200", over.Value)
		}
		if calls := model.calls.Load(); calls != 3 {
			t.Fatalf("provider calls = %d, want the abort after the third call", calls)
		}
		if calls := tool.calls.Load(); calls != 2 {
			t.Fatalf("tool calls = %d, want the two calls before the abort", calls)
		}
		var public []types.LimitWarning
		for _, ev := range events {
			if w, ok := ev.(types.LimitWarning); ok {
				public = append(public, w)
			}
		}
		if len(public) != 1 || public[0].Limit != "MaxTotalTokens" || math.Abs(public[0].Ratio-0.8) > 1e-9 {
			t.Fatalf("public warnings = %+v, want exactly one {MaxTotalTokens 0.8}", public)
		}
		entries := model.warningsAtEntry()
		if len(entries) != 3 {
			t.Fatalf("recorded %d provider boundaries, want 3", len(entries))
		}
		for i, warnings := range entries[:2] {
			if len(warnings) != 0 {
				t.Fatalf("warnings before call %d = %+v, want none", i+1, warnings)
			}
		}
		warnings := entries[2]
		if len(warnings) != 1 || warnings[0].Limit != "MaxTotalTokens" || math.Abs(warnings[0].Ratio-0.8) > 1e-9 {
			t.Fatalf("warnings before the third call = %+v, want one {MaxTotalTokens 0.8}", warnings)
		}
		rows, err := runs.SessionRuns(context.Background(), "s1")
		if err != nil {
			t.Fatalf("session runs: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("session holds %d runs, want the one aborted run", len(rows))
		}
		if rows[0].State != stores.Failed {
			t.Fatalf("run state = %v, want the terminal Failed state", rows[0].State)
		}
		if _, err := runs.RunForSession(context.Background(), "s1"); !errors.Is(err, stores.ErrRunNotFound) {
			t.Fatalf("session still drives a run: %v, want ErrRunNotFound after the abort", err)
		}
		if _, _, err := cps.PendingInput(context.Background(), rows[0].RunID); !errors.Is(err, stores.ErrCheckpointNotFound) {
			t.Fatalf("checkpoint lookup = %v, want no resumable checkpoint after the abort", err)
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

// successCountingScenarioTool counts successful calls to noopScenarioTool.
type successCountingScenarioTool struct {
	noopScenarioTool
	calls atomic.Int64
}

func (t *successCountingScenarioTool) Call(ctx context.Context, input jsontext.Value) (types.ToolResult, error) {
	res, err := t.noopScenarioTool.Call(ctx, input)
	if err == nil && res.Outcome == types.Succeeded {
		t.calls.Add(1)
	}
	return res, err
}
