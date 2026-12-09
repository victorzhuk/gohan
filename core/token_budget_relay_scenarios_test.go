package gohan

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// tokenWarnTool emits the token warning a child limit step would raise and
// returns content the parent surface must never carry.
type tokenWarnTool struct{ probe *emitProbe }

func (t *tokenWarnTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "emit", Effect: types.ReadOnly}
}

func (t *tokenWarnTool) Call(ctx context.Context, _ jsontext.Value) (types.ToolResult, error) {
	if t.probe != nil {
		if info, ok := types.RunInfoFrom(ctx); ok {
			t.probe.record(info)
		}
	}
	sink, ok := types.SinkFrom(ctx)
	if !ok {
		return types.ToolResult{}, errors.New("fixture: no sink in tool context")
	}
	sink.Emit(ctx, types.LimitWarning{Limit: "MaxTotalTokens", Ratio: 0.8})
	return types.ToolResult{
		Content: []types.Block{types.Text{Text: "child tool result secret"}},
		Outcome: types.Succeeded,
	}, nil
}

func TestTokenBudgetRelayScenarios(t *testing.T) {
	t.Run("limits.token-budget-warning-relay", func(t *testing.T) {
		probe := &emitProbe{}
		flow := &adoptedFlow{}
		h := newIsolationHarnessWith(t, false, "child done",
			FlowFunc[chainReq, string]("childflow", flow.invoke),
			[]types.ToolUse{{ID: "c1", Name: "emit", Args: jsontext.Value(`{"secret":"child args secret"}`)}},
			&tokenWarnTool{probe: probe})
		flow.stack, flow.events = h.inner, h.events
		h.seedParent(t, 2)

		var (
			payloads  []types.Event
			streamErr error
		)
		for ev, err := range h.conv(t, "parent").Send(nrrCtx(), "s1", nlUser("go")) {
			if err != nil {
				streamErr = err
				break
			}
			payloads = append(payloads, ev)
		}
		if streamErr != nil {
			t.Fatalf("parent send: %v", streamErr)
		}

		infos := probe.snapshot()
		if len(infos) != 1 || infos[0].ParentRunID == "" {
			t.Fatalf("child tool ran outside the adopted run: %+v", infos)
		}
		childID := infos[0].RunID
		parentRunID := infos[0].ParentRunID

		warnSeen, warnIdx, finishIdx, doneSeen := 0, -1, -1, 0
		for i, ev := range payloads {
			switch w := ev.(type) {
			case types.LimitWarning:
				warnSeen++
				warnIdx = i
				if w.Limit != "MaxTotalTokens" || w.Ratio != 0.8 {
					t.Errorf("relayed warning %+v: want {MaxTotalTokens 0.8}", w)
				}
			case types.ToolFinished:
				if w.Result.ID == "p1" {
					finishIdx = i
				}
			case types.Done:
				doneSeen++
			}
		}
		if warnSeen != 1 {
			t.Fatalf("parent stream carried %d warnings, want exactly the child's one", warnSeen)
		}
		if finishIdx < 0 {
			t.Fatal("parent stream never finished the p1 tool call")
		}
		if warnIdx >= finishIdx {
			t.Errorf("warning at %d does not precede the p1 ToolFinished at %d", warnIdx, finishIdx)
		}
		if doneSeen != 1 {
			t.Fatalf("parent stream carried %d Done events, want exactly one", doneSeen)
		}
		if _, ok := payloads[len(payloads)-1].(types.Done); !ok {
			t.Errorf("parent stream ended with %T, want Done", payloads[len(payloads)-1])
		}
		var deltas strings.Builder
		for i, ev := range payloads {
			if d, ok := ev.(types.TextDelta); ok {
				if strings.Contains(d.Delta, "child done") {
					t.Errorf("parent payload %d leaks child text delta %q", i, d.Delta)
				}
				deltas.WriteString(d.Delta)
			}
			b, err := json.Marshal(ev)
			if err != nil {
				t.Fatalf("marshal parent payload %d: %v", i, err)
			}
			if s := string(b); strings.Contains(s, "child args secret") || strings.Contains(s, "child tool result secret") {
				t.Errorf("parent payload %d leaks child content", i)
			}
		}
		if text := deltas.String(); !strings.Contains(text, "parent done") {
			t.Errorf("parent stream text %q carries no parent completion, the delta check is vacuous", text)
		}

		records := h.readEvents(t, parentRunID)
		var childRecs []stores.Event
		doneRecords := 0
		for _, rec := range records {
			if rec.Meta.ChildRunID != "" {
				childRecs = append(childRecs, rec)
			}
			if _, ok := rec.Payload.(types.Done); ok {
				doneRecords++
			}
		}
		if len(childRecs) != 1 {
			t.Fatalf("parent partition holds %d child-attributed records, want one", len(childRecs))
		}
		rec := childRecs[0]
		w, ok := rec.Payload.(types.LimitWarning)
		if !ok || w.Limit != "MaxTotalTokens" || w.Ratio != 0.8 {
			t.Fatalf("relayed record payload %+v: want {MaxTotalTokens 0.8}", rec.Payload)
		}
		if rec.Meta.ChildRunID != childID || rec.Meta.Depth != 1 || rec.Meta.Flow != "childflow" {
			t.Errorf("relayed record child=%q depth=%d flow=%q: want %q depth 1 childflow", rec.Meta.ChildRunID, rec.Meta.Depth, rec.Meta.Flow, childID)
		}
		if rec.Meta.RunID != parentRunID || rec.Meta.ParentRunID != parentRunID || rec.Meta.RootRunID != parentRunID {
			t.Errorf("relayed record tree run=%q parent=%q root=%q: want all %q", rec.Meta.RunID, rec.Meta.ParentRunID, rec.Meta.RootRunID, parentRunID)
		}
		if doneRecords != 1 {
			t.Errorf("parent partition holds %d Done records, want one", doneRecords)
		}
	})
}
