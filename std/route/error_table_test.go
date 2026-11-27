package route

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/retry"
)

// TestRetryFailoverTable pins the chains error table the retry step and
// the fallback share: retry.Eligible is the one lookup both consult, so a
// class either retries on the endpoint, fails over, or surfaces — never
// two behaviors for one class.
func TestRetryFailoverTable(t *testing.T) {
	t.Run("model.retry-and-failover-obey-error-table", func(t *testing.T) {
		endpointChain := func(m types.Model) types.ModelFunc {
			return retry.Exponential(retry.WithMaxRetries(1), retry.WithBackoff(time.Millisecond))(m.Generate)
		}
		drain := func(r *Router) ([]types.ModelChunk, error) {
			var chunks []types.ModelChunk
			var err error
			for chunk, e := range Fallback(r, endpointChain)(context.Background(), types.ModelRequest{}) {
				if e != nil {
					err = e
					break
				}
				chunks = append(chunks, chunk)
			}
			return chunks, err
		}
		classOf := func(t *testing.T, err error) types.ErrorClass {
			t.Helper()
			me, ok := errors.AsType[*types.ModelError](err)
			if !ok {
				t.Fatalf("err = %v, want a *types.ModelError", err)
			}
			return me.Class
		}

		t.Run("rate-limit-fails-over-without-retry", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				primary := newFakeModel("primary", types.Interactive,
					[]streamItem{{err: rateLimitedErr("primary")}},
				)
				secondary := newFakeModel("secondary", types.Interactive, okStream("ok"))
				r, err := NewRouter([]types.Model{primary, secondary})
				if err != nil {
					t.Fatal(err)
				}
				chunks, err := drain(r)
				if err != nil || len(chunks) == 0 || chunks[0].Delta != "ok" {
					t.Fatalf("chunks = %v err = %v, want the secondary's ok chunk", chunks, err)
				}
				if primary.calls != 1 || secondary.calls != 1 {
					t.Fatalf("calls = %d/%d, want one attempt per endpoint", primary.calls, secondary.calls)
				}
			})
		})

		t.Run("transient-before-first-chunk-retries-then-fails-over", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				primary := newFakeModel("primary", types.Interactive,
					[]streamItem{{err: transientErr("primary")}},
					[]streamItem{{err: transientErr("primary")}},
				)
				secondary := newFakeModel("secondary", types.Interactive, okStream("ok"))
				r, err := NewRouter([]types.Model{primary, secondary})
				if err != nil {
					t.Fatal(err)
				}
				chunks, err := drain(r)
				if err != nil || len(chunks) == 0 || chunks[0].Delta != "ok" {
					t.Fatalf("chunks = %v err = %v, want the secondary's ok chunk", chunks, err)
				}
				if primary.calls != 2 || secondary.calls != 1 {
					t.Fatalf("calls = %d/%d, want one retry then failover", primary.calls, secondary.calls)
				}
			})
		})

		t.Run("transient-after-first-chunk-surfaces", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				primary := newFakeModel("primary", types.Interactive,
					[]streamItem{textChunk("partial"), {err: transientErr("primary")}},
				)
				secondary := newFakeModel("secondary", types.Interactive, okStream("never"))
				r, err := NewRouter([]types.Model{primary, secondary})
				if err != nil {
					t.Fatal(err)
				}
				chunks, err := drain(r)
				if err == nil {
					t.Fatal("err = nil, want the post-chunk transient surfaced")
				}
				if got := classOf(t, err); got != types.ClassTransient {
					t.Fatalf("class = %v, want ClassTransient", got)
				}
				if len(chunks) != 1 || chunks[0].Delta != "partial" {
					t.Fatalf("chunks = %v, want the one partial chunk", chunks)
				}
				if primary.calls != 1 || secondary.calls != 0 {
					t.Fatalf("calls = %d/%d, want no failover after a chunk", primary.calls, secondary.calls)
				}
			})
		})

		t.Run("version-drift-fails-over-without-retry", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				primary := newFakeModel("primary", types.Interactive,
					[]streamItem{{err: &types.ModelError{Class: types.ClassVersionDrift, Provider: "primary"}}},
				)
				secondary := newFakeModel("secondary", types.Interactive, okStream("ok"))
				r, err := NewRouter([]types.Model{primary, secondary})
				if err != nil {
					t.Fatal(err)
				}
				chunks, err := drain(r)
				if err != nil || len(chunks) == 0 || chunks[0].Delta != "ok" {
					t.Fatalf("chunks = %v err = %v, want the secondary's ok chunk", chunks, err)
				}
				if primary.calls != 1 || secondary.calls != 1 {
					t.Fatalf("calls = %d/%d, want drift to fail over without retry", primary.calls, secondary.calls)
				}
			})
		})

		t.Run("wrapped-error-identity", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				primary := newFakeModel("primary", types.Interactive,
					[]streamItem{{err: fmt.Errorf("endpoint call failed: %w", transientErr("primary"))}},
					[]streamItem{{err: fmt.Errorf("endpoint call failed: %w", transientErr("primary"))}},
				)
				rateLimited := fmt.Errorf("endpoint call failed: %w", rateLimitedErr("secondary"))
				secondary := newFakeModel("secondary", types.Interactive,
					[]streamItem{{err: rateLimited}},
				)
				r, err := NewRouter([]types.Model{primary, secondary})
				if err != nil {
					t.Fatal(err)
				}
				_, err = drain(r)
				if !errors.Is(err, rateLimited) {
					t.Fatalf("err = %v, want identity with the wrapped secondary error", err)
				}
				if got := classOf(t, err); got != types.ClassRateLimited {
					t.Fatalf("class = %v, want ClassRateLimited through the wrap", got)
				}
				if primary.calls != 2 || secondary.calls != 1 {
					t.Fatalf("calls = %d/%d, want one retry then failover", primary.calls, secondary.calls)
				}
			})
		})

		t.Run("unlisted-classes-surface", func(t *testing.T) {
			for _, tc := range []struct {
				name string
				err  error
			}{
				{"auth", &types.ModelError{Class: types.ClassAuth, Provider: "primary"}},
				{"context-overflow", &types.ModelError{Class: types.ClassContextOverflow, Provider: "primary"}},
				{"deprecated", &types.ModelError{Class: types.ClassDeprecated, Provider: "primary"}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						primary := newFakeModel("primary", types.Interactive,
							[]streamItem{{err: tc.err}},
						)
						secondary := newFakeModel("secondary", types.Interactive, okStream("never"))
						r, err := NewRouter([]types.Model{primary, secondary})
						if err != nil {
							t.Fatal(err)
						}
						_, err = drain(r)
						if err == nil {
							t.Fatalf("err = nil, want %s surfaced", tc.name)
						}
						if primary.calls != 1 || secondary.calls != 0 {
							t.Fatalf("calls = %d/%d, want the unlisted class to surface", primary.calls, secondary.calls)
						}
					})
				})
			}
		})
	})
}
