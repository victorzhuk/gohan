package route

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// TestFallbackCallerCancel pins breaker accounting on a caller
// cancellation: the attempt records neither a failure nor a success, so
// the endpoint's failure history survives and one more real failure
// opens the breaker. One case per cancellation shape: the adapters
// report context.Cause(ctx), the stream supervisor reports ctx.Err().
func TestFallbackCallerCancel(t *testing.T) {
	for _, tc := range []struct {
		name string
		ctx  func() (context.Context, error)
	}{
		{"caller-cancel-ctx-err", func() (context.Context, error) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cancel()
			return ctx, context.Canceled
		}},
		{"caller-cancel-cause", func() (context.Context, error) {
			cause := errors.New("caller stopped waiting")
			ctx, cancel := context.WithCancelCause(context.Background())
			defer func() { cancel(nil) }()
			cancel(cause)
			return ctx, cause
		}},
		{"caller-cancel-wrapped-transient-cause", func() (context.Context, error) {
			cause := fmt.Errorf("caller stopped waiting: %w", transientErr("primary"))
			ctx, cancel := context.WithCancelCause(context.Background())
			defer func() { cancel(nil) }()
			cancel(cause)
			return ctx, cause
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, wantErr := tc.ctx()

			primary := newFakeModel("primary", types.Interactive,
				[]streamItem{{err: wantErr}},
				[]streamItem{{err: transientErr("primary")}},
			)
			fallback := newFakeModel("fallback", types.Interactive, okStream("never"))
			breaker := NewBreaker(WithOpenThreshold(3), WithWindow(time.Hour))
			r, err := NewRouter([]types.Model{primary, fallback}, WithBreaker("primary", breaker))
			if err != nil {
				t.Fatalf("NewRouter: %v", err)
			}
			breaker.Record(transientErr("primary"))
			breaker.Record(transientErr("primary"))
			if breaker.State() != Closed {
				t.Fatalf("seeded breaker state = %v, want Closed under the threshold", breaker.State())
			}

			var got error
			for _, streamErr := range Fallback(r, func(m types.Model) types.ModelFunc { return m.Generate })(ctx, types.ModelRequest{}) {
				if streamErr != nil {
					got = streamErr
					break
				}
			}
			if got == nil || !errors.Is(got, wantErr) {
				t.Fatalf("err = %v, want the caller's cancellation %v", got, wantErr)
			}
			if breaker.State() != Closed {
				t.Fatalf("breaker state = %v after the cancelled attempt, want the failure count held at two", breaker.State())
			}
			if primary.calls != 1 {
				t.Fatalf("primary calls = %d, want the cancelled attempt only", primary.calls)
			}
			if fallback.calls != 0 {
				t.Fatalf("fallback calls = %d, want none on a caller cancellation", fallback.calls)
			}

			chunks, err := call(t, r)
			if err != nil {
				t.Fatalf("failover call: %v", err)
			}
			if len(chunks) != 1 || chunks[0].Delta != "never" {
				t.Fatalf("chunks = %v, want the fallback endpoint's stream", chunks)
			}
			if breaker.State() != Open {
				t.Fatalf("breaker state = %v after the third failure, want Open", breaker.State())
			}
		})
	}
}
