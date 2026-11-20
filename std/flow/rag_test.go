package flow

import (
	"context"
	"errors"
	"testing"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

type captureFlow struct {
	got [][]types.Block
}

func (f *captureFlow) Invoke(_ context.Context, in []types.Block) ([]types.Block, error) {
	f.got = append(f.got, in)
	return in, nil
}

func (f *captureFlow) Resume(context.Context, types.ResumeToken, stores.ResumeInput) ([]types.Block, error) {
	return nil, errors.New("not used")
}

type fixedVerdictGuard struct {
	d types.Decision[guards.GuardVerdict]
}

func (g fixedVerdictGuard) Decide(context.Context, guards.GuardInput) (types.Decision[guards.GuardVerdict], error) {
	return g.d, nil
}

func withInjectionGuard(d types.Decision[guards.GuardVerdict]) func() {
	old := newInjectionGuard
	newInjectionGuard = fixedVerdictGuard{d}
	return func() { newInjectionGuard = old }
}

func ragFixture(t *testing.T) (gohan.Flow[struct{}, []types.Block], *captureFlow) {
	t.Helper()
	retriever, err := gohan.NewTool("docs", "search the docs",
		func(context.Context, struct{}) (types.ToolResult, error) {
			return types.ToolResult{Content: []types.Block{types.Text{Text: "doc body"}}, Outcome: types.Succeeded}, nil
		},
		gohan.WithEffect(types.ReadOnly),
	)
	if err != nil {
		t.Fatalf("NewTool: %v", err)
	}
	answer := &captureFlow{}
	return RAG[struct{}, []types.Block](&gohan.Stack{}, retriever, answer), answer
}

func TestRAGVerdictConfidence(t *testing.T) {
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{
		Principal: types.Principal{Tenant: "t1", Subject: "u1"},
	})

	t.Run("undecided verdict blocks the retrieval", func(t *testing.T) {
		cases := map[string]types.Decision[guards.GuardVerdict]{
			"zero decision":           {},
			"pass without confidence": {Value: guards.GuardVerdict{Action: guards.Pass}},
		}
		for name, d := range cases {
			t.Run(name, func(t *testing.T) {
				f, answer := ragFixture(t)
				restore := withInjectionGuard(d)
				defer restore()
				_, err := f.Invoke(ctx, struct{}{})
				if answer.got != nil {
					t.Fatalf("answer invoked %d times, want none", len(answer.got))
				}
				var gbe *types.GuardBlockedError
				if !errors.As(err, &gbe) {
					t.Fatalf("err = %v, want *types.GuardBlockedError", err)
				}
				if gbe.Stage != types.StageToolResult {
					t.Fatalf("stage = %v, want StageToolResult", gbe.Stage)
				}
				if gbe.Reason != "undecided guard verdict" {
					t.Fatalf("reason = %q, want undecided guard verdict", gbe.Reason)
				}
			})
		}
	})

	t.Run("decided pass releases the content", func(t *testing.T) {
		f, answer := ragFixture(t)
		restore := withInjectionGuard(types.Decision[guards.GuardVerdict]{
			Value:      guards.GuardVerdict{Action: guards.Pass},
			Confidence: 1,
		})
		defer restore()
		if _, err := f.Invoke(ctx, struct{}{}); err != nil {
			t.Fatalf("invoke: %v", err)
		}
		if len(answer.got) != 1 {
			t.Fatalf("answer invoked %d times, want 1", len(answer.got))
		}
		retrieved := false
		for _, b := range answer.got[0] {
			if text, ok := b.(types.Text); ok && text.Text == "doc body" {
				retrieved = true
			}
		}
		if !retrieved {
			t.Fatalf("blocks = %+v, want the retriever content", answer.got[0])
		}
	})
}
