package flow

import (
	"errors"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

func TestQuarantine(t *testing.T) {
	t.Run("reports-input-block-origins", func(t *testing.T) {
		m := newConstrainedTextModel("cheap", `{"total": 12}`)
		f := Quarantine[invoice](recipeStack(t, chains.PromptSet{}, m), "cheap")
		got, err := f.Invoke(gohanctx(), []types.Block{
			types.Text{Text: "invoice for June"},
			types.ToolResult{ID: "t1", Outcome: types.Succeeded},
			types.Text{BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginUser, Name: "zhuk"}}, Text: "attach"},
		})
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if got.Value.Total != 12 {
			t.Fatalf("value = %+v, want total 12", got.Value)
		}
		want := []types.Origin{
			{Kind: types.OriginSystem, Name: ""},
			{Kind: types.OriginUser, Name: "zhuk"},
		}
		if len(got.Origins) != len(want) {
			t.Fatalf("origins = %+v, want %+v", got.Origins, want)
		}
		for i, o := range want {
			if got.Origins[i] != o {
				t.Errorf("origin %d = %+v, want %+v", i, got.Origins[i], o)
			}
		}
		if len(m.requests) != 1 || len(m.requests[0].Tools) != 0 {
			t.Fatalf("calls = %d, tools = %v, want one call with no tool", m.calls, m.requests[0].Tools)
		}
	})

	t.Run("validation-failure-refused", func(t *testing.T) {
		m := newTextModel("cheap", `{"total": 0}`)
		f := Quarantine[invoice](recipeStack(t, chains.PromptSet{}, m), "cheap")
		got, err := f.Invoke(gohanctx(), []types.Block{types.Text{Text: "invoice"}})
		if !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("err = %v, want ErrStructuredOutput", err)
		}
		if got.Value != (invoice{}) {
			t.Fatalf("value = %+v, want the zero value refused", got.Value)
		}
	})

	t.Run("no-repair-only-success", func(t *testing.T) {
		m := newTextModel("cheap", `{"total": 0}`, `{"total": 0}`)
		f := Quarantine[invoice](recipeStack(t, chains.PromptSet{}, m), "cheap")
		if _, err := f.Invoke(gohanctx(), []types.Block{types.Text{Text: "invoice"}}); err == nil {
			t.Fatal("Invoke err = nil, want refusal after the repair turns are spent")
		}
		if m.calls != 2 {
			t.Fatalf("model calls = %d, want the bounded attempts", m.calls)
		}
	})

	t.Run("schema-error-refused-before-decode", func(t *testing.T) {
		m := newConstrainedTextModel("cheap", `{"line":{"sku":"X-1","kind":"sale"},"tags":{}}`)
		f := Quarantine[auditedDoc](recipeStack(t, chains.PromptSet{}, m), "cheap")
		before := auditedDecodes.Load()
		got, err := f.Invoke(gohanctx(), []types.Block{types.Text{Text: "invoice"}})
		if !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("err = %v, want ErrStructuredOutput", err)
		}
		if !strings.Contains(err.Error(), `$.line.sku: value "X-1" does not match pattern`) {
			t.Errorf("err %q misses the pattern violation at the field path", err)
		}
		if got.Value.Line.SKU != "" || got.Value.Tags != nil || len(got.Value.Notes) != 0 {
			t.Errorf("value = %+v, want the zero value refused", got.Value)
		}
		if got := auditedDecodes.Load() - before; got != 0 {
			t.Errorf("typed decodes = %d, want the schema error to refuse before any decode", got)
		}
		if m.calls != 2 {
			t.Errorf("model calls = %d, want one call plus the repair", m.calls)
		}
	})
}
