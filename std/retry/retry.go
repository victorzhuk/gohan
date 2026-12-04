// Package retry retries transient model failures before the first chunk.
// Chunks stream to the consumer as they arrive; once one has been emitted
// a failure is never retried: it surfaces to the router's fallback.
package retry

import (
	"context"
	"errors"
	"iter"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// Policy is frozen: no spec pins these values.
const (
	DefaultMaxRetries = 2
	DefaultBackoff    = 100 * time.Millisecond
	DefaultMaxBackoff = 2 * time.Second
)

type policy struct {
	maxRetries int
	backoff    time.Duration
	maxBackoff time.Duration
}

type Option func(*policy)

// WithMaxRetries sets how many times a retryable failure is re-attempted.
func WithMaxRetries(n int) Option {
	return func(p *policy) { p.maxRetries = n }
}

// WithBackoff sets the base delay of the exponential backoff.
func WithBackoff(d time.Duration) Option {
	return func(p *policy) { p.backoff = d }
}

// WithMaxBackoff caps the exponential backoff delay.
func WithMaxBackoff(d time.Duration) Option {
	return func(p *policy) { p.maxBackoff = d }
}

// Exponential retries transient failures with exponential backoff.
func Exponential(opts ...Option) types.ModelMiddleware {
	return newMiddleware(exponentialDelay, opts)
}

// RetryAfter retries transient failures after the delay the provider
// supplied on the error; without one it waits the base backoff.
func RetryAfter(opts ...Option) types.ModelMiddleware {
	return newMiddleware(retryAfterDelay, opts)
}

// Eligibility is one row of the chains error table.
type Eligibility struct {
	Retry    bool // the same endpoint retries the error
	Failover bool // the call fails over to the next endpoint
}

// Eligible reports the chains error table row for err's class. Wrapped
// errors are found with errors.AsType; ok is false when err carries no
// *types.ModelError.
func Eligible(err error) (Eligibility, bool) {
	me, ok := errors.AsType[*types.ModelError](err)
	if !ok {
		return Eligibility{}, false
	}
	switch me.Class {
	case types.ClassTransient:
		return Eligibility{Retry: true, Failover: true}, true
	case types.ClassRateLimited, types.ClassVersionDrift:
		return Eligibility{Failover: true}, true
	default:
		return Eligibility{}, true
	}
}

func newMiddleware(delay func(*types.ModelError, int, policy) time.Duration, opts []Option) types.ModelMiddleware {
	p := policy{maxRetries: DefaultMaxRetries, backoff: DefaultBackoff, maxBackoff: DefaultMaxBackoff}
	for _, opt := range opts {
		opt(&p)
	}
	return func(next types.ModelFunc) types.ModelFunc {
		return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				for attempt := 0; ; attempt++ {
					var (
						emitted    bool
						attemptErr error
					)
					next(ctx, req)(func(c types.ModelChunk, err error) bool {
						if err != nil {
							attemptErr = err
							return false
						}
						emitted = true
						return yield(c, nil)
					})
					if attemptErr == nil {
						return
					}
					if callerCanceled(ctx, attemptErr) {
						yield(types.ModelChunk{}, attemptErr)
						return
					}
					chunks := 0
					if emitted {
						chunks = 1
					}
					if !retryableBeforeFirstChunk(attemptErr, chunks) || attempt >= p.maxRetries {
						yield(types.ModelChunk{}, attemptErr)
						return
					}
					me, ok := errors.AsType[*types.ModelError](attemptErr)
					if !ok {
						me = &types.ModelError{}
					}
					if !sleep(ctx, delay(me, attempt, p)) {
						yield(types.ModelChunk{}, context.Cause(ctx))
						return
					}
				}
			}
		}
	}
}

// callerCanceled reports whether err is the caller's own cancellation:
// the context has ended and the error is the context's Err or Cause. The
// adapters report the cause and the stream supervisor reports ctx.Err(),
// so both shapes occur. Such an error is the caller's verdict, never a
// retryable provider failure, even when its class says retry.
func callerCanceled(ctx context.Context, err error) bool {
	if ctx.Err() == nil {
		return false
	}
	return errors.Is(err, ctx.Err()) || errors.Is(err, context.Cause(ctx))
}

// retryableBeforeFirstChunk holds the class table: only ClassTransient is
// retried, and only when no chunk was emitted. ClassRateLimited never
// retries on the same endpoint, so it surfaces at once.
func retryableBeforeFirstChunk(err error, chunks int) bool {
	if chunks > 0 {
		return false
	}
	e, ok := Eligible(err)
	return ok && e.Retry
}

func exponentialDelay(_ *types.ModelError, attempt int, p policy) time.Duration {
	d := p.backoff << attempt
	if d > p.maxBackoff || d <= 0 {
		return p.maxBackoff
	}
	return d
}

func retryAfterDelay(me *types.ModelError, _ int, p policy) time.Duration {
	if me.RetryAfter > 0 {
		return me.RetryAfter
	}
	return p.backoff
}

func sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		select {
		case <-ctx.Done():
			return false
		default:
			return true
		}
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}
