package gohan

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"iter"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/types"
)

// scriptTurns replays one chunk list per model call and keeps every request
// it received.
type scriptTurns struct {
	turns [][]types.ModelChunk
	reqs  []types.ModelRequest
	n     int
}

func (m *scriptTurns) model() types.ModelFunc {
	return func(_ context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			m.reqs = append(m.reqs, req)
			if m.n >= len(m.turns) {
				yield(types.ModelChunk{}, errors.New("script exhausted"))
				return
			}
			for _, c := range m.turns[m.n] {
				if !yield(c, nil) {
					return
				}
			}
			m.n++
		}
	}
}

func toolCall(id, name string) types.ModelChunk {
	return types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: id, Name: name, Args: jsontext.Value(`{}`)}}
}

func turnTextChunk(s string) types.ModelChunk {
	return types.ModelChunk{Kind: types.DeltaText, Delta: s}
}

// echoTool is a ReadOnly tool that answers with a fixed string.
type echoTool struct {
	ran int
}

func (t *echoTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "echo", Effect: types.ReadOnly}
}

func (t *echoTool) Call(_ context.Context, _ jsontext.Value) (types.ToolResult, error) {
	t.ran++
	return types.ToolResult{Content: []types.Block{types.Text{Text: "echoed"}}, Outcome: types.Succeeded}, nil
}

func turnAssemble(req *types.ModelRequest) func(context.Context, types.AssembleInput) (types.ModelRequest, error) {
	return func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
		return types.ModelRequest{Messages: in.History}, nil
	}
}

func driveTurnCollect(seq func(yield func(types.Event, error) bool)) ([]types.Event, error) {
	var evs []types.Event
	var err error
	seq(func(e types.Event, eErr error) bool {
		if eErr != nil {
			err = eErr
			return false
		}
		evs = append(evs, e)
		return true
	})
	return evs, err
}

// sinkInto returns a Sink appending every step event to dst, skipping the
// streaming deltas the round-trip scenarios do not list.
func sinkInto(dst *[]types.Event) types.Sink {
	return sinkFunc(func(_ context.Context, e types.Event) {
		switch e.(type) {
		case types.TextDelta, types.ToolArgsDelta, types.AssistantMessage:
			return
		}
		*dst = append(*dst, e)
	})
}

type sinkFunc func(ctx context.Context, e types.Event)

func (f sinkFunc) Emit(ctx context.Context, e types.Event) { f(ctx, e) }

func turnToolset(tools ...types.Tool) ToolSetFunc {
	return ToolSetFunc(func(name string) (types.Tool, bool) {
		for _, t := range tools {
			if t.Spec().Name == name {
				return t, true
			}
		}
		return nil, false
	})
}

func TestRuntimeTurns(t *testing.T) {
	ctx := context.Background()

	t.Run("runtime.tool-round-trip", func(t *testing.T) {
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), {Finish: types.FinishToolUse}},
			{turnTextChunk("done")},
		}}
		tool := &echoTool{}
		cfg := turnConfig{
			model:    m.model(),
			assemble: turnAssemble(nil),
			tools:    turnToolset(tool),
			maxTurns: 6,
		}
		var sinkEvs []types.Event
		evs, err := newNativeDrive(cfg, nil).drive(types.WithSink(ctx, sinkInto(&sinkEvs)))
		if err != nil {
			t.Fatalf("drive: %v", err)
		}
		if len(sinkEvs) != 2 {
			t.Fatalf("got %d component events, want 2: %v", len(sinkEvs), sinkEvs)
		}
		if _, ok := sinkEvs[0].(types.ToolStarted); !ok {
			t.Fatalf("first event %v, want ToolStarted", sinkEvs[0])
		}
		fin, ok := sinkEvs[1].(types.ToolFinished)
		if !ok || fin.Result.ID != "c1" || fin.Result.Outcome != types.Succeeded {
			t.Fatalf("second event %v, want ToolFinished c1", sinkEvs[1])
		}
		asst, ok := evs[len(evs)-2].(types.AssistantMessage)
		if !ok || asst.Turn != 2 {
			t.Fatalf("second-to-last event %v, want second-turn AssistantMessage", evs[len(evs)-2])
		}
		done, ok := evs[len(evs)-1].(types.Done)
		if !ok || done.Reason != types.StopCompleted {
			t.Fatalf("last event %v, want Done completed", evs[len(evs)-1])
		}
		if m.n != 2 {
			t.Fatalf("got %d model calls, want 2", m.n)
		}
		if tool.ran != 1 {
			t.Fatalf("tool ran %d times, want 1", tool.ran)
		}
	})

	t.Run("runtime.parallel-calls-ordering", func(t *testing.T) {
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), toolCall("c2", "echo"), {Finish: types.FinishToolUse}},
			{turnTextChunk("done")},
		}}
		cfg := turnConfig{
			model:    m.model(),
			assemble: turnAssemble(nil),
			tools:    turnToolset(&echoTool{}),
			maxTurns: 6,
		}
		if _, err := newNativeDrive(cfg, nil).drive(ctx); err != nil {
			t.Fatalf("drive: %v", err)
		}
		if len(m.reqs) != 2 {
			t.Fatalf("got %d model calls, want 2", len(m.reqs))
		}
		var order []string
		for _, msg := range m.reqs[1].Messages {
			for _, b := range msg.Blocks {
				switch blk := b.(type) {
				case types.ToolUse:
					order = append(order, "use:"+blk.ID)
				case types.ToolResult:
					order = append(order, "res:"+blk.ID)
				}
			}
		}
		want := "use:c1,use:c2,res:c1,res:c2"
		if got := strings.Join(order, ","); got != want {
			t.Fatalf("call order %q, want %q", got, want)
		}
	})

	t.Run("runtime.max-turns", func(t *testing.T) {
		toolTurn := []types.ModelChunk{toolCall("c", "echo"), {Finish: types.FinishToolUse}}
		m := &scriptTurns{turns: [][]types.ModelChunk{toolTurn, toolTurn, toolTurn, toolTurn}}
		cfg := turnConfig{
			model:    m.model(),
			assemble: turnAssemble(nil),
			tools:    turnToolset(&echoTool{}),
			maxTurns: 3,
		}
		evs, err := newNativeDrive(cfg, nil).drive(ctx)
		if err != nil {
			t.Fatalf("drive: %v", err)
		}
		dones := 0
		for _, ev := range evs {
			if _, ok := ev.(types.Done); ok {
				dones++
			}
		}
		if dones != 1 {
			t.Fatalf("got %d Done events, want 1: %v", dones, evs)
		}
		done, ok := evs[len(evs)-1].(types.Done)
		if !ok || done.Reason != types.StopLimit {
			t.Fatalf("last event %v, want Done limit", evs[len(evs)-1])
		}
		if m.n != 3 {
			t.Fatalf("got %d model calls, want 3", m.n)
		}
	})

	t.Run("runtime.cancellation", func(t *testing.T) {
		started := make(chan struct{})
		ctx, cancel := context.WithCancel(context.Background())
		m := &scriptTurns{}
		cfg := turnConfig{
			model: func(mctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				m.reqs = append(m.reqs, req)
				return func(yield func(types.ModelChunk, error) bool) {
					if !yield(turnTextChunk("part"), nil) {
						return
					}
					started <- struct{}{}
					// Wait on the context the driver passed: the driver checks
					// that lineage for a controlled stop, and a parent cancels
					// its children only after it closes its own done channel.
					<-mctx.Done()
					yield(types.ModelChunk{}, mctx.Err())
				}
			},
			assemble: turnAssemble(nil),
			maxTurns: 6,
		}
		app := &recAppender{}
		done := make(chan error, 1)
		go func() {
			_, err := newNativeDrive(cfg, nil).withAppender(app).drive(ctx)
			done <- err
		}()
		<-started
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("error %v, want context.Canceled", err)
		}
		if len(app.msgs) != 0 || app.version != 0 {
			t.Fatalf("cancellation appended %d records at version %d, want none", len(app.msgs), app.version)
		}
	})

	t.Run("side effect finishes under the cancel shield", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		effect := &shieldProbe{started: started, release: release, settled: make(chan struct{}, 1)}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "push"), {Finish: types.FinishToolUse}},
		}}
		cfg := turnConfig{
			model:    m.model(),
			assemble: turnAssemble(nil),
			tools:    turnToolset(effect),
			maxTurns: 6,
		}
		done := make(chan error, 1)
		go func() {
			_, err := newNativeDrive(cfg, nil).drive(ctx)
			done <- err
		}()
		<-started
		cancel()
		close(release)
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("error %v, want context.Canceled", err)
		}
		select {
		case <-effect.settled:
		default:
			t.Fatal("side effect had not settled when the drive returned")
		}
		if effect.observedErr != nil {
			t.Fatalf("shielded context err = %v, want nil at settle", effect.observedErr)
		}
		if effect.ran != 1 {
			t.Fatalf("side effect ran %d times, want 1", effect.ran)
		}
	})

	t.Run("signal cancel stops at the safe point", func(t *testing.T) {
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), {Finish: types.FinishToolUse}},
			{turnTextChunk("done")},
		}}
		calls := 0
		cfg := turnConfig{
			model:    m.model(),
			assemble: turnAssemble(nil),
			tools:    turnToolset(&echoTool{}),
			maxTurns: 6,
			poll: func() types.StopReason {
				calls++
				return types.StopCancelled
			},
		}
		evs, err := newNativeDrive(cfg, nil).drive(ctx)
		if err != nil {
			t.Fatalf("drive: %v", err)
		}
		done, ok := evs[len(evs)-1].(types.Done)
		if !ok || done.Reason != types.StopCancelled {
			t.Fatalf("last event %v, want Done cancelled", evs[len(evs)-1])
		}
		if m.n != 1 {
			t.Fatalf("got %d model calls, want 1", m.n)
		}
		if calls != 1 {
			t.Fatalf("poll ran %d times, want 1", calls)
		}
	})

	t.Run("truncated args retry with a larger allowance", func(t *testing.T) {
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), {Finish: types.FinishMaxTokens}},
			{turnTextChunk("done")},
		}}
		tool := &echoTool{}
		cfg := turnConfig{
			model:     m.model(),
			assemble:  turnAssemble(nil),
			tools:     turnToolset(tool),
			maxTurns:  6,
			maxTokens: 4096,
			onTruncated: func(tu types.ToolUse, finish types.FinishReason, attempt int) (int, *types.ToolResult, error) {
				if attempt != 1 || finish != types.FinishMaxTokens || tu.ID != "c1" {
					t.Errorf("unexpected decision input: %d %s %+v", attempt, finish, tu)
					return 0, nil, nil
				}
				res := types.ToolResult{
					ID:      tu.ID,
					Content: []types.Block{types.Text{Text: "truncated"}},
					Outcome: types.Failed,
					Error:   &types.ToolError{Kind: types.Permanent, Message: "truncated"},
				}
				return 8192, &res, nil
			},
		}
		evs, err := newNativeDrive(cfg, nil).drive(ctx)
		if err != nil {
			t.Fatalf("drive: %v", err)
		}
		if done, ok := evs[len(evs)-1].(types.Done); !ok || done.Reason != types.StopCompleted {
			t.Fatalf("last event %v, want Done completed", evs[len(evs)-1])
		}
		if m.n != 2 {
			t.Fatalf("got %d model calls, want 2", m.n)
		}
		if got := m.reqs[1].Options.MaxTokens; got != 8192 {
			t.Fatalf("retry allowance %d, want 8192", got)
		}
		if tool.ran != 0 {
			t.Fatalf("echo tool executed %d times, want no execution on a truncated call", tool.ran)
		}
		var sawTruncation bool
		for _, msg := range m.reqs[1].Messages {
			for _, b := range msg.Blocks {
				res, ok := b.(types.ToolResult)
				if !ok || res.ID != "c1" {
					continue
				}
				if sawTruncation {
					t.Fatal("duplicate tool result for c1 in the retry request")
				}
				sawTruncation = true
				if len(res.Content) != 1 {
					t.Fatalf("truncation result carries %d blocks, want one", len(res.Content))
				}
				text, ok := res.Content[0].(types.Text)
				if !ok || text.Text != "truncated" {
					t.Fatalf("truncation content %v, want one text block \"truncated\"", res.Content)
				}
				if res.Outcome != types.Failed {
					t.Fatalf("truncation outcome %v, want failed", res.Outcome)
				}
				if res.Error == nil || res.Error.Kind != types.Permanent || res.Error.Message != "truncated" {
					t.Fatalf("truncation error %+v, want permanent \"truncated\"", res.Error)
				}
			}
		}
		if !sawTruncation {
			t.Fatal("truncation result not sent back to the model")
		}
		if got := m.reqs[0].Options.MaxTokens; got != 4096 {
			t.Fatalf("first allowance %d, want the configured 4096", got)
		}
	})

	t.Run("repair turn", func(t *testing.T) {
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{turnTextChunk("bad")},
			{turnTextChunk("good")},
		}}
		cfg := turnConfig{
			model:    m.model(),
			assemble: turnAssemble(nil),
			maxTurns: 6,
			repair: func(text string, attempt int) (types.Message, bool, error) {
				if attempt == 1 && text == "bad" {
					return types.Message{ID: "repair-1", Role: types.RoleUser,
						Blocks: []types.Block{types.Text{Text: "fix the output"}}}, true, nil
				}
				return types.Message{}, false, nil
			},
		}
		evs, err := newNativeDrive(cfg, nil).drive(ctx)
		if err != nil {
			t.Fatalf("drive: %v", err)
		}
		asst, ok := evs[len(evs)-2].(types.AssistantMessage)
		if !ok {
			t.Fatalf("event %v, want AssistantMessage", evs[len(evs)-2])
		}
		if got := asst.Message.Blocks[0].(types.Text).Text; got != "good" {
			t.Fatalf("assistant text %q, want good", got)
		}
		if done, ok := evs[len(evs)-1].(types.Done); !ok || done.Reason != types.StopCompleted {
			t.Fatalf("last event %v, want Done completed", evs[len(evs)-1])
		}
		if m.n != 2 {
			t.Fatalf("got %d model calls, want 2", m.n)
		}
		last := m.reqs[1].Messages
		if len(last) < 2 {
			t.Fatalf("repair request carries %d messages, want the reply and the repair prompt", len(last))
		}
		if reply := last[len(last)-2].Blocks[0].(types.Text).Text; reply != "bad" {
			t.Fatalf("replied text %q, want bad", reply)
		}
		if prompt := last[len(last)-1]; prompt.ID != "repair-1" {
			t.Fatalf("repair prompt %+v, want repair-1", prompt)
		}
	})
}

// askTool is a SideEffect tool the batch gate routes through an approval
// ask until the gate allows it.
type askTool struct {
	ran int
}

func (t *askTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "ask_tool", Effect: types.SideEffect}
}

func (t *askTool) Call(_ context.Context, _ jsontext.Value) (types.ToolResult, error) {
	t.ran++
	return types.ToolResult{Content: []types.Block{types.Text{Text: "did it"}}, Outcome: types.Succeeded}, nil
}

func turnBatchGate(ask func(types.ToolUse) bool) runtime.BatchGate {
	return func(_ context.Context, call types.ToolUse) runtime.BatchDecision {
		if ask(call) {
			return runtime.BatchDecision{Outcome: runtime.BatchAsk}
		}
		return runtime.BatchDecision{Outcome: runtime.BatchAllow}
	}
}

func TestRuntimeBatchTurn(t *testing.T) {
	ctx := context.Background()

	t.Run("runtime.batch-ask-after-allowed", func(t *testing.T) {
		m := &scriptTurns{turns: [][]types.ModelChunk{
			{toolCall("c1", "echo"), toolCall("c2", "ask_tool"), toolCall("c3", "echo"), {Finish: types.FinishToolUse}},
			{toolCall("c4", "ask_tool"), {Finish: types.FinishToolUse}},
			{turnTextChunk("done")},
		}}
		echo := &echoTool{}
		ask := &askTool{}
		decisions := 0
		askCount := 0
		cfg := turnConfig{
			model:    m.model(),
			assemble: turnAssemble(nil),
			tools:    turnToolset(echo, ask),
			maxTurns: 6,
			gate: turnBatchGate(func(call types.ToolUse) bool {
				decisions++
				if call.Name != "ask_tool" {
					return false
				}
				askCount++
				return askCount == 1
			}),
		}
		lc := NewLifecycle(
			WithLifecycleApprovalPolicy(nrrAllowPolicy{}),
			WithLifecycleToolSpecs(specLookup([]types.ToolSpec{echo.Spec(), ask.Spec()})),
		)
		evs, err := newNativeDrive(cfg, nil).withLifecycle(lc).drive(ctx)
		if err != nil {
			t.Fatalf("drive: %v", err)
		}
		susp, ok := evs[len(evs)-1].(types.Suspended)
		if !ok {
			t.Fatalf("last event %v, want Suspended", evs[len(evs)-1])
		}
		if susp.Reason != types.HumanApproval {
			t.Fatalf("reason = %v, want HumanApproval", susp.Reason)
		}
		if susp.Payload == nil {
			t.Fatal("payload = nil, want the lifecycle-built approval request")
		}
		if echo.ran != 2 {
			t.Fatalf("read-only tool ran %d times, want 2", echo.ran)
		}
		// The gate settled all three calls before anything executed.
		if decisions != 3 {
			t.Fatalf("gate decisions = %d, want 3", decisions)
		}
		if ask.ran != 0 {
			t.Fatalf("asked tool executed before approval")
		}

		// Resume with the approval in place: only the asked call executes.
		evs, err = newNativeDrive(cfg, nil).drive(ctx)
		if err != nil {
			t.Fatalf("resume drive: %v", err)
		}
		if ask.ran != 1 {
			t.Fatalf("asked tool ran %d times, want 1 after approval", ask.ran)
		}
		done, ok := evs[len(evs)-1].(types.Done)
		if !ok || done.Reason != types.StopCompleted {
			t.Fatalf("last event %v, want Done completed", evs[len(evs)-1])
		}
	})
}

// shieldProbe is a SideEffect tool whose external call derives the
// cancel-shield context, signals its start and settles only when the test
// releases it, so the test proves an in-flight effect outlives the parent
// cancellation and finishes before the drive returns.
type shieldProbe struct {
	started     chan struct{}
	release     chan struct{}
	settled     chan struct{}
	ran         int
	observedErr error
}

func (t *shieldProbe) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "push", Effect: types.SideEffect}
}

func (t *shieldProbe) Call(ctx context.Context, _ jsontext.Value) (types.ToolResult, error) {
	t.ran++
	cctx := context.WithoutCancel(ctx)
	t.started <- struct{}{}
	<-t.release
	t.observedErr = cctx.Err()
	t.settled <- struct{}{}
	return types.ToolResult{Content: []types.Block{types.Text{Text: "pushed"}}, Outcome: types.Succeeded}, nil
}
