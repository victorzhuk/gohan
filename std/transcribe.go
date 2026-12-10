package std

import (
	"context"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

// TranscribeFunc is one transcribe call.
type TranscribeFunc func(ctx context.Context, req types.TranscribeRequest) (types.Transcript, error)

// TranscribeMiddleware wraps one transcribe call.
type TranscribeMiddleware func(next TranscribeFunc) TranscribeFunc

// TranscribeTelemetry opens one transcribe span per wrapped call. The
// adapter emits nothing, so every wrapped call reports exactly one span.
// The end attributes record the served usage whenever the provider
// completed audio seconds, success or failure alike.
func TranscribeTelemetry(profile types.ModelProfile) TranscribeMiddleware {
	return func(next TranscribeFunc) TranscribeFunc {
		return func(ctx context.Context, req types.TranscribeRequest) (types.Transcript, error) {
			tel := types.TelemetryFrom(ctx)
			if tel == nil {
				return next(ctx, req)
			}
			sctx, end := tel.StartSpan(ctx, gohan.SpanTranscribe, types.String(types.KeyModelProfile, profile.Name))
			resp, err := next(sctx, req)
			attrs := []types.Attr{types.String(types.KeyModelEndpoint, profile.Endpoint)}
			if resp.Usage.AudioSeconds > 0 {
				attrs = append(attrs,
					types.String(types.KeyModelVersion, resp.Usage.ModelVersion),
					types.String(types.KeyModelKeyID, resp.Usage.KeyID),
					types.Float(types.KeyUsageAudioSeconds, resp.Usage.AudioSeconds),
					types.Float(types.KeyCost, chains.UsageCost(types.Usage{AudioSeconds: resp.Usage.AudioSeconds}, profile.Pricing)),
				)
			}
			end(attrs...)
			return resp, err
		}
	}
}

// TranscribeCost settles the call's usage on the run's ledger. Charging
// needs the run identity and the ledger on the context; outside a run it
// is a no-op and telemetry still observes the call. The settlement never
// refuses on budget, and success and failure charge alike.
func TranscribeCost(profile types.ModelProfile) TranscribeMiddleware {
	return func(next TranscribeFunc) TranscribeFunc {
		return func(ctx context.Context, req types.TranscribeRequest) (types.Transcript, error) {
			resp, err := next(ctx, req)
			if _, run := types.RunInfoFrom(ctx); run {
				if st, ok := chains.LimitsStateFrom(ctx); ok {
					u := types.Usage{
						AudioSeconds: resp.Usage.AudioSeconds,
						KeyID:        resp.Usage.KeyID,
						ModelVersion: resp.Usage.ModelVersion,
					}
					st.SettleUsage(ctx, profile.Name, u, profile.Pricing, resp.Usage.AudioSeconds > 0)
				}
			}
			return resp, err
		}
	}
}
