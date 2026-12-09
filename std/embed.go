package std

import (
	"context"
	"errors"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/retry"
)

// EmbedFunc is one embed call.
type EmbedFunc func(ctx context.Context, req types.EmbedRequest) (types.EmbedResponse, error)

// EmbedMiddleware wraps one embed call.
type EmbedMiddleware func(next EmbedFunc) EmbedFunc

// EmbedTelemetry opens one embeddings span per wrapped call. The adapter
// emits nothing, so a call the adapter splits into sub-batches still
// reports exactly one span. The end attributes record the served usage
// whenever the provider completed input tokens, success or failure alike.
func EmbedTelemetry(profile types.ModelProfile) EmbedMiddleware {
	return func(next EmbedFunc) EmbedFunc {
		return func(ctx context.Context, req types.EmbedRequest) (types.EmbedResponse, error) {
			tel := types.TelemetryFrom(ctx)
			if tel == nil {
				return next(ctx, req)
			}
			sctx, end := tel.StartSpan(ctx, gohan.SpanEmbeddings, types.String(types.KeyModelProfile, profile.Name))
			resp, err := next(sctx, req)
			attrs := []types.Attr{types.String(types.KeyModelEndpoint, profile.Endpoint)}
			if resp.Usage.InputTokens > 0 {
				attrs = append(attrs,
					types.String(types.KeyModelVersion, resp.Usage.ModelVersion),
					types.String(types.KeyModelKeyID, resp.Usage.KeyID),
					types.Int(types.KeyUsageInput, int64(resp.Usage.InputTokens)),
					types.Float(types.KeyCost, chains.UsageCost(types.Usage{InputTokens: resp.Usage.InputTokens}, profile.Pricing)),
				)
			}
			end(attrs...)
			return resp, err
		}
	}
}

// EmbedCost settles the call's usage on the run's ledger. Charging needs
// the run identity and the ledger on the context; outside a run it is a
// no-op and telemetry still observes the call. The settlement never
// refuses on budget, and success and failure charge alike.
func EmbedCost(profile types.ModelProfile) EmbedMiddleware {
	return func(next EmbedFunc) EmbedFunc {
		return func(ctx context.Context, req types.EmbedRequest) (types.EmbedResponse, error) {
			resp, err := next(ctx, req)
			if _, run := types.RunInfoFrom(ctx); run {
				if st, ok := chains.LimitsStateFrom(ctx); ok {
					u := types.Usage{
						InputTokens:  resp.Usage.InputTokens,
						KeyID:        resp.Usage.KeyID,
						ModelVersion: resp.Usage.ModelVersion,
						Estimated:    resp.Usage.Estimated,
					}
					st.SettleUsage(ctx, profile.Name, u, profile.Pricing, resp.Usage.InputTokens > 0)
				}
			}
			return resp, err
		}
	}
}

// EmbedRetry replays a failed call while the failure carries no completed
// usage and its class says the same endpoint can succeed. A failure with
// usage already consumed tokens, so it surfaces as is. The result is the
// last attempt's response and error, unchanged.
func EmbedRetry() EmbedMiddleware {
	return func(next EmbedFunc) EmbedFunc {
		return func(ctx context.Context, req types.EmbedRequest) (types.EmbedResponse, error) {
			for attempt := 0; ; attempt++ {
				resp, err := next(ctx, req)
				if err == nil {
					return resp, nil
				}
				if attempt >= retry.DefaultMaxRetries || resp.Usage.InputTokens != 0 || !embedRetryable(ctx, err) {
					return resp, err
				}
				me, ok := errors.AsType[*types.ModelError](err)
				if !ok {
					me = &types.ModelError{}
				}
				wait := embedDelay(me, attempt)
				// A wait reaching the deadline ends in cancellation
				// anyway, so the attempt error is the verdict.
				if dl, ok := ctx.Deadline(); ok && !time.Now().Add(wait).Before(dl) {
					return resp, err
				}
				embedSleep(ctx, wait)
				// The wait ended with the context, not the timer: no
				// fresh attempt can succeed, so the attempt result
				// stays the verdict.
				if ctx.Err() != nil {
					return resp, err
				}
			}
		}
	}
}

// embedRetryable holds the embed replay table: only ClassTransient
// retries, and a caller's own cancellation is never a provider failure.
func embedRetryable(ctx context.Context, err error) bool {
	if ctx.Err() != nil && (errors.Is(err, ctx.Err()) || errors.Is(err, context.Cause(ctx))) {
		return false
	}
	e, ok := retry.Eligible(err)
	return ok && e.Retry
}

// embedDelay caps every wait at the maximum backoff; the shift wraps for
// large attempt counts, so a wrapped value falls back to the cap too.
func embedDelay(me *types.ModelError, attempt int) time.Duration {
	if me.RetryAfter > 0 {
		return min(me.RetryAfter, retry.DefaultMaxBackoff)
	}
	d := retry.DefaultBackoff << attempt
	if d <= 0 || d > retry.DefaultMaxBackoff {
		return retry.DefaultMaxBackoff
	}
	return d
}

// embedSleep waits d or the context's end, whichever comes first. A
// caller whose context ended mid-wait gets the last attempt's result
// either way, so the verdict needs no distinction here.
func embedSleep(ctx context.Context, d time.Duration) {
	if d <= 0 {
		select {
		case <-ctx.Done():
		default:
		}
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}
