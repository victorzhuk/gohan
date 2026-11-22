package gohan

import (
	"context"
	"reflect"
	"testing"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/types"
)

func TestExplainPersistenceAccounting(t *testing.T) {
	t.Run("recovery.retry-turn-write-accounting", func(t *testing.T) {
		s := explainStack(t, chains.PromptSet{Version: "v1"}, nil)
		ex := s.Explain("agent")
		if ex.Strategies.Structured == "" {
			t.Fatalf("strategy = %q, want the declared structured output", ex.Strategies.Structured)
		}
		if ex.Persistence.RetryTurn != 1 {
			t.Errorf("RetryTurn = %d, want 1", ex.Persistence.RetryTurn)
		}
		if ex.Persistence.TurnEnd != 1 || ex.Persistence.BeforeBatch != 2 {
			t.Errorf("TurnEnd/BeforeBatch = %d/%d, want 1/2", ex.Persistence.TurnEnd, ex.Persistence.BeforeBatch)
		}
		if want := (chains.PersistenceInfo{TurnEnd: 1, BeforeBatch: 2, RetryTurn: 1}); !reflect.DeepEqual(ex.Persistence, want) {
			t.Errorf("persistence = %+v, want %+v", ex.Persistence, want)
		}

		spec := ForeignSpec{
			Request: FlowRequest{Name: "agent"},
			Profile: "primary",
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
			},
			NewRuntime: func() runtime.Runtime {
				return &constructionRT{}
			},
		}
		foreign, err := testBuild(
			WithModels(&explainModel{profile: profile("primary", true)}),
			WithLimits("agent", types.InteractiveLimits),
			WithForeignAgent(spec),
		)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		if got := foreign.Explain("agent").Persistence; got != (chains.PersistenceInfo{}) {
			t.Errorf("foreign persistence = %+v, want the zero projection", got)
		}
	})
}
