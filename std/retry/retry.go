// Package retry retries transient model failures before the first chunk.
// Chunks stream to the consumer as they arrive; once one has been emitted
// a failure is never retried: it surfaces to the router's fallback.
package retry

import (
	"context"
	"errors"
	"iter"
	"net/http"
	"time"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/internal/admission"
)

// Policy is frozen: no spec pins these values.
const (
	DefaultMaxRetries = 2
	DefaultBackoff    = 100 * time.Millisecond
	DefaultMaxBackoff = 2 * time.Second
)

type policy struct {
	maxRetries    int
	backoff       time.Duration
	maxBackoff    time.Duration
	providerDelay bool
	retryHTTP429  bool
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

// WithMaxBackoff caps the exponential backoff delay and any honoured
// Retry-After wait. A nonpositive value restores the default cap.
func WithMaxBackoff(d time.Duration) Option {
	return func(p *policy) { p.maxBackoff = d }
}

// WithProviderDelay makes Exponential honour a positive Retry-After the
// provider supplied on the error, capped like RetryAfter. Without the
// option the exponential schedule ignores error metadata.
func WithProviderDelay() Option {
	return func(p *policy) { p.providerDelay = true }
}

// WithHTTP429Retry makes a response classified as rate limited at HTTP 429
// eligible for same-endpoint retry. In-stream and non-429 quotas still fail over.
func WithHTTP429Retry() Option {
	return func(p *policy) { p.retryHTTP429 = true }
}

// Exponential retries transient failures with exponential backoff. With
// WithProviderDelay, a positive Retry-After on the error replaces one
// exponential wait, capped like RetryAfter.
func Exponential(opts ...Option) types.ModelMiddleware {
	return newMiddleware(exponentialDelay, opts)
}

// RetryAfter retries transient failures after the delay the provider
// supplied on the error, capped at the maximum backoff; without one it
// waits the base backoff.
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
	if p.maxBackoff <= 0 {
		p.maxBackoff = DefaultMaxBackoff
	}
	return func(next types.ModelFunc) types.ModelFunc {
		return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				var lastRetryErr *types.ModelError
				for attempt := 0; ; attempt++ {
					var (
						emitted    bool
						attemptErr error
						errChunk   types.ModelChunk
					)
					next(ctx, req)(func(c types.ModelChunk, err error) bool {
						if err != nil {
							attemptErr = err
							// The adapter reports a measured failure on the
							// terminal chunk. It rides only with the error
							// this attempt surfaces: a retried attempt's
							// usage never reaches the consumer.
							errChunk = c
							return false
						}
						emitted = true
						return yield(c, nil)
					})
					if attemptErr == nil {
						return
					}
					if callerCanceled(ctx, attemptErr) {
						yield(errChunk, attemptErr)
						return
					}
					chunks := 0
					if emitted {
						chunks = 1
					}
					me, ok := errors.AsType[*types.ModelError](attemptErr)
					if !retryableBeforeFirstChunk(attemptErr, chunks, p.retryHTTP429) || attempt >= p.maxRetries {
						// An admission refusal during backoff is no provider
						// failure: surface the prior retryable error so the
						// router can fail over. A suspension or cancellation
						// surfaces unchanged.
						if chunks == 0 && !ok && lastRetryErr != nil && admission.IsRefusal(attemptErr) {
							yield(errChunk, lastRetryErr)
							return
						}
						yield(errChunk, attemptErr)
						return
					}
					if ok {
						lastRetryErr = me
					} else {
						me = &types.ModelError{}
					}
					wait := delay(me, attempt, p)
					if ctx.Err() != nil {
						yield(errChunk, context.Cause(ctx))
						return
					}
					// A wait reaching the deadline ends in cancellation
					// anyway, so the attempt error is the verdict. The
					// post-wait check keeps a timer that fires as the
					// context ends from restarting the call.
					if dl, ok := ctx.Deadline(); ok && !time.Now().Add(wait).Before(dl) {
						yield(errChunk, attemptErr)
						return
					}
					if !sleep(ctx, wait) {
						yield(errChunk, context.Cause(ctx))
						return
					}
					if ctx.Err() != nil {
						yield(errChunk, context.Cause(ctx))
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

func retryableBeforeFirstChunk(err error, chunks int, retryHTTP429 bool) bool {
	if chunks > 0 {
		return false
	}
	if retryHTTP429 {
		if me, ok := errors.AsType[*types.ModelError](err); ok &&
			me.Class == types.ClassRateLimited && me.Status == http.StatusTooManyRequests {
			return true
		}
	}
	e, ok := Eligible(err)
	return ok && e.Retry
}

func exponentialDelay(me *types.ModelError, attempt int, p policy) time.Duration {
	if p.providerDelay {
		if d, ok := cappedRetryAfter(me, p); ok {
			return d
		}
	}
	if p.backoff <= 0 {
		return 0
	}
	d := p.backoff
	for range attempt {
		if d > p.maxBackoff/2 {
			return p.maxBackoff
		}
		d *= 2
	}
	if d > p.maxBackoff {
		return p.maxBackoff
	}
	return d
}

// cappedRetryAfter reports the provider's Retry-After capped at the
// policy maximum; ok is false when the error carries no positive delay.
func cappedRetryAfter(me *types.ModelError, p policy) (time.Duration, bool) {
	if me.RetryAfter > 0 {
		return min(me.RetryAfter, p.maxBackoff), true
	}
	return 0, false
}

func retryAfterDelay(me *types.ModelError, _ int, p policy) time.Duration {
	if d, ok := cappedRetryAfter(me, p); ok {
		return d
	}
	return min(p.backoff, p.maxBackoff)
}

// sleep waits d or the context's end, whichever comes first. It reports
// false only when the context ended; callers still confirm ctx.Err before
// starting new work, since a timer can fire at the instant the context
// ends.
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
