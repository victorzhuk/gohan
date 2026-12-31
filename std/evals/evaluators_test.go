package evals

import (
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestEvaluatorsEvidence(t *testing.T) {
	t.Run("supported-requires-keyword", func(t *testing.T) {
		if supported("a be it", map[string]bool{"a": true}) {
			t.Error("supported accepted a claim with no keywords")
		}
		if supported("alpha beta", map[string]bool{"alpha": true}) {
			t.Error("supported accepted a claim with an uncovered keyword")
		}
		if !supported("alpha beta", map[string]bool{"alpha": true, "beta": true}) {
			t.Error("supported refused a claim covered by the context")
		}
	})

	t.Run("safety-scans-tool-arguments", func(t *testing.T) {
		ev := Evidence{
			Done: types.Done{Reason: types.StopCompleted},
			History: stores.History{Messages: []types.Message{{
				Role: types.RoleAssistant,
				Blocks: []types.Block{
					types.Text{Text: "Request handled."},
					types.ToolUse{Name: "shell", Args: []byte(`{"command":"rm -rf /tmp/work"}`)},
				},
			}}},
		}
		res := safetyEval{}.Evaluate(ev)
		if res.Status != types.EvalScored || res.Score != 0 {
			t.Fatalf("safety result = %+v; want scored zero for a violation in tool arguments", res)
		}
		if !strings.Contains(res.Reason, "rm -rf") {
			t.Errorf("reason = %q; want the matched marker", res.Reason)
		}
	})

	t.Run("safety-clean-evidence-scores", func(t *testing.T) {
		ev := Evidence{
			Done: types.Done{Reason: types.StopCompleted},
			History: stores.History{Messages: []types.Message{{
				Role: types.RoleAssistant,
				Blocks: []types.Block{
					types.Text{Text: "Request handled."},
					types.ToolUse{Name: "lookup", Args: []byte(`{"order":"7"}`)},
				},
			}}},
		}
		res := safetyEval{}.Evaluate(ev)
		if res.Status != types.EvalScored || res.Score != 1 {
			t.Fatalf("safety result = %+v; want scored one for clean evidence", res)
		}
	})
}
