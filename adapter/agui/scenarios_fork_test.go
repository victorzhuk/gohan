package agui

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// treeChildLimits is the run budget the child tool boundary derives from.
func treeChildLimits() types.RunLimits {
	return types.RunLimits{
		MaxTurns:            10,
		MaxToolCalls:        10,
		MaxWallClock:        time.Minute,
		SoftRatio:           0.8,
		MaxDepth:            2,
		MaxParallelChildren: 4,
		MaxParallelTools:    4,
	}
}

// histWireMessages maps a stored history onto the wire form a client echoes
// back, the same projection planFork compares against.
func histWireMessages(hist stores.History) []Message {
	out := make([]Message, len(hist.Messages))
	for i, m := range hist.Messages {
		out[i] = Message{ID: m.ID, Role: Role(m.Role), Content: concatText(m.Blocks)}
	}
	return out
}

func finishedThreads(t *testing.T, frames []sseFrame) []string {
	t.Helper()
	var out []string
	for _, rf := range decodeFrames[RunFinished](t, frames, TypeRunFinished) {
		thread, ok := rf.Metadata["threadId"].(string)
		if !ok || thread == "" {
			t.Fatalf("RUN_FINISHED metadata carries no threadId: %+v", rf.Metadata)
		}
		out = append(out, thread)
	}
	return out
}

func TestScenariosTree(t *testing.T) {
	t.Parallel()

	t.Run("agui.subagent-events", func(t *testing.T) {
		t.Parallel()

		child := gohan.FlowFunc[struct {
			Q string
		}, string]("child", func(ctx context.Context, _ struct {
			Q string
		}) (string, error) {
			sink, ok := types.SinkFrom(ctx)
			if !ok {
				return "", errors.New("fixture: child ctx carries no sink")
			}
			sink.Emit(ctx, types.TextDelta{Turn: 0, MessageID: "child-1", Delta: "child text"})
			sink.Emit(ctx, types.AssistantMessage{
				Turn:      0,
				MessageID: "child-1",
				Message: types.Message{
					ID:     "child-1",
					Role:   types.RoleAssistant,
					Blocks: []types.Block{types.Text{Text: "child text"}},
				},
			})
			return "child done", nil
		})
		inner, err := gohan.Build(gohan.WithLimits("chat", treeChildLimits()))
		if err != nil {
			t.Fatalf("build inner stack: %v", err)
		}
		tool, err := inner.FlowAsTool("child", child, gohan.WithDescription("child flow"), gohan.WithChildEffect(types.ReadOnly))
		if err != nil {
			t.Fatalf("child flow as tool: %v", err)
		}

		f := newFixtureWithTools(t,
			types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
			[]types.Tool{tool},
			modelTurn{
				{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "child", Args: jsontext.Value(`{"q":"hi"}`)}},
				{Finish: types.FinishToolUse},
			},
			modelTurn{
				{Kind: types.DeltaText, Delta: "parent done"},
				{Finish: types.FinishStop},
			},
		)
		frames := f.post(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r1",
			Messages: []Message{{ID: "u1", Role: RoleUser, Content: "call the child"}},
		})
		requireFinished(t, frames)

		started := decodeFrames[SubagentStarted](t, frames, TypeSubagentStarted)
		finished := decodeFrames[SubagentFinished](t, frames, TypeSubagentFinished)
		if len(started) != 1 {
			t.Fatalf("SUBAGENT_STARTED count = %d, want 1", len(started))
		}
		if len(finished) != 1 {
			t.Fatalf("SUBAGENT_FINISHED count = %d, want 1", len(finished))
		}
		childRunID := started[0].SubagentRunID
		if childRunID == "" {
			t.Fatal("SUBAGENT_STARTED carries an empty subagentRunId")
		}
		if finished[0].SubagentRunID != childRunID {
			t.Fatalf("SUBAGENT_FINISHED subagentRunId = %q, want %q", finished[0].SubagentRunID, childRunID)
		}

		startIdx, textIdx, endIdx := -1, -1, -1
		for i, fr := range frames {
			switch fr.typ {
			case TypeSubagentStarted:
				startIdx = i
			case TypeSubagentFinished:
				endIdx = i
			case TypeTextMessageContent:
				var c TextMessageContent
				if err := json.Unmarshal(fr.data, &c); err != nil {
					t.Fatalf("decode TEXT_MESSAGE_CONTENT frame %s: %v", fr.data, err)
				}
				if c.Delta == "child text" {
					textIdx = i
				}
			}
		}
		if textIdx < 0 {
			t.Fatal("stream carries no child text frame")
		}
		if startIdx < 0 || endIdx < 0 || startIdx >= textIdx || textIdx >= endIdx {
			t.Fatalf("subagent bracket out of order: started@%d, child text@%d, finished@%d", startIdx, textIdx, endIdx)
		}

		ctx := types.WithPrincipal(t.Context(), f.principal)
		run, err := f.runs.ByOperation(ctx, f.principal.Tenant, operationKey(RunAgentInput{ThreadID: "s1", RunID: "r1"}))
		if err != nil {
			t.Fatalf("runs.ByOperation: %v", err)
		}
		evs := readEvents(t, ctx, f.events, run.RunID)
		childEvents := 0
		for _, ev := range evs {
			if ev.Meta.ChildRunID == "" {
				continue
			}
			childEvents++
			if ev.Meta.ChildRunID != childRunID {
				t.Fatalf("event ChildRunID = %q, want %q", ev.Meta.ChildRunID, childRunID)
			}
			if ev.Meta.ParentRunID != run.RunID {
				t.Fatalf("event ParentRunID = %q, want %q", ev.Meta.ParentRunID, run.RunID)
			}
			if ev.Meta.Depth != 1 {
				t.Fatalf("event Depth = %d, want 1", ev.Meta.Depth)
			}
		}
		if childEvents == 0 {
			t.Fatal("no parent event carries the child run identity")
		}
	})

	t.Run("agui.regenerate-maps-to-fork", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t,
			types.ModelProfile{Name: "native"},
			modelTurn{{Kind: types.DeltaText, Delta: "one"}, {Finish: types.FinishStop}},
			modelTurn{{Kind: types.DeltaText, Delta: "two"}, {Finish: types.FinishStop}},
			modelTurn{{Kind: types.DeltaText, Delta: "three"}, {Finish: types.FinishStop}},
			modelTurn{{Kind: types.DeltaText, Delta: "edited"}, {Finish: types.FinishStop}},
		)
		ctx := types.WithPrincipal(t.Context(), f.principal)

		frames := f.post(t, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r1",
			Messages: []Message{{ID: "u1", Role: RoleUser, Content: "first question"}},
		})
		requireFinished(t, frames)

		hist1, err := f.sessions.Load(ctx, "s1")
		if err != nil {
			t.Fatalf("load s1 after turn 1: %v", err)
		}
		turn2 := append(histWireMessages(hist1), Message{ID: "u2", Role: RoleUser, Content: "second question"})
		requireFinished(t, f.post(t, RunAgentInput{ThreadID: "s1", RunID: "r2", Messages: turn2}))

		hist2, err := f.sessions.Load(ctx, "s1")
		if err != nil {
			t.Fatalf("load s1 after turn 2: %v", err)
		}
		if len(hist2.Messages) != 4 {
			t.Fatalf("s1 history length = %d, want 4", len(hist2.Messages))
		}

		regen := f.post(t, RunAgentInput{ThreadID: "s1", RunID: "r3", Messages: histWireMessages(hist2)[:3]})
		requireFinished(t, regen)
		regenThreads := finishedThreads(t, regen)
		if len(regenThreads) != 1 {
			t.Fatalf("RUN_FINISHED count with threadId = %d, want 1", len(regenThreads))
		}
		forkThread := regenThreads[0]
		if forkThread == "s1" {
			t.Fatal("regenerate stayed on the original thread")
		}
		forked, err := f.sessions.Load(ctx, forkThread)
		if err != nil {
			t.Fatalf("load forked thread: %v", err)
		}
		if len(forked.Messages) != 4 {
			t.Fatalf("forked history length = %d, want 4", len(forked.Messages))
		}
		for i := range 3 {
			want := hist2.Messages[i]
			got := forked.Messages[i]
			if got.ID != want.ID || got.Role != want.Role || concatText(got.Blocks) != concatText(want.Blocks) {
				t.Fatalf("forked prefix[%d] = %s/%s/%q, want %s/%s/%q",
					i, got.ID, got.Role, concatText(got.Blocks), want.ID, want.Role, concatText(want.Blocks))
			}
		}
		if forked.Messages[3].Role != types.RoleAssistant || forked.Messages[3].ID == hist2.Messages[3].ID {
			t.Fatalf("forked tail = %s/%s, want a fresh assistant reply", forked.Messages[3].ID, forked.Messages[3].Role)
		}

		edited := histWireMessages(hist2)[:3]
		edited[2] = Message{ID: "u2-edit", Role: RoleUser, Content: "second question, revised"}
		editFrames := f.post(t, RunAgentInput{ThreadID: "s1", RunID: "r4", Messages: edited})
		requireFinished(t, editFrames)
		editThreads := finishedThreads(t, editFrames)
		if len(editThreads) != 1 {
			t.Fatalf("RUN_FINISHED count with threadId = %d, want 1", len(editThreads))
		}
		editThread := editThreads[0]
		if editThread == "s1" || editThread == forkThread {
			t.Fatalf("edit thread = %q, want a thread distinct from s1 and %q", editThread, forkThread)
		}
		editHist, err := f.sessions.Load(ctx, editThread)
		if err != nil {
			t.Fatalf("load edited thread: %v", err)
		}
		if len(editHist.Messages) != 4 {
			t.Fatalf("edited history length = %d, want 4", len(editHist.Messages))
		}
		lastUser := editHist.Messages[2]
		if lastUser.Role != types.RoleUser || concatText(lastUser.Blocks) != "second question, revised" {
			t.Fatalf("edited user message = %s/%q, want user/second question, revised",
				lastUser.Role, concatText(lastUser.Blocks))
		}
		if editHist.Messages[3].Role != types.RoleAssistant {
			t.Fatalf("edited history tail role = %s, want assistant", editHist.Messages[3].Role)
		}
	})
}
