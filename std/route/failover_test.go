package route

import (
	"errors"
	"fmt"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestFailoverClassification(t *testing.T) {
	t.Run("failover-class-table", func(t *testing.T) {
		tests := []struct {
			name string
			err  error
			want bool
		}{
			{"rate-limited", &types.ModelError{Class: types.ClassRateLimited}, true},
			{"transient", &types.ModelError{Class: types.ClassTransient}, true},
			{"version-drift", &types.ModelError{Class: types.ClassVersionDrift}, true},
			{"auth", &types.ModelError{Class: types.ClassAuth}, false},
			{"permanent", &types.ModelError{Class: types.ClassPermanent}, false},
			{"content-policy", &types.ModelError{Class: types.ClassContentPolicy}, false},
			{"plain error", errors.New("connection reset"), false},
			{"wrapped model error", fmt.Errorf("endpoint call failed: %w", &types.ModelError{Class: types.ClassTransient}), true},
		}
		for _, tc := range tests {
			if got := failoverEligible(tc.err); got != tc.want {
				t.Errorf("%s: failoverEligible = %v, want %v", tc.name, got, tc.want)
			}
		}
	})

	t.Run("failover-stops-after-emitted-chunk", func(t *testing.T) {
		primary := newFakeModel("primary", types.Interactive,
			[]streamItem{textChunk("partial"), {err: transientErr("primary")}},
		)
		secondary := newFakeModel("secondary", types.Interactive, okStream("never"))
		r, err := NewRouter([]types.Model{primary, secondary})
		if err != nil {
			t.Fatalf("NewRouter: %v", err)
		}
		chunks, err := call(t, r)
		if err == nil {
			t.Fatal("transient error after an emitted chunk surfaced nothing")
		}
		me, ok := errors.AsType[*types.ModelError](err)
		if !ok || me.Class != types.ClassTransient {
			t.Fatalf("err = %v, want the primary's transient error surfaced to the caller", err)
		}
		if len(chunks) != 1 || chunks[0].Delta != "partial" {
			t.Fatalf("chunks = %v, want the chunk emitted before the error", chunks)
		}
		if secondary.calls != 0 {
			t.Fatalf("secondary calls = %d, want none: failover never starts after a chunk", secondary.calls)
		}
	})
}
