package chains

import (
	"context"

	"github.com/victorzhuk/gohan/core/types"
)

// UsageRecorder receives one record per settlement closed on the ledger
// by a context that carries it. A recorder reports only; it never charges.
type UsageRecorder interface {
	RecordUsage(ctx context.Context, rec UsageRecord)
}

// UsageRecord is one settlement. Usage is the settled usage after the
// cache fold and Pricing the pricing it settled at. Profile is the serving
// profile, empty when no step recorded one. Reported is false when the
// call ended without a usage chunk: Usage and Cost are then zero and
// nothing was charged, so absent usage never reads as zero. The record
// never carries a credential identity.
type UsageRecord struct {
	Profile  string
	Usage    types.Usage
	Pricing  types.Pricing
	Cost     float64
	Reported bool
}

type usageRecorderKey struct{}

// WithUsageRecorder carries a usage recorder on the invocation context.
func WithUsageRecorder(ctx context.Context, rec UsageRecorder) context.Context {
	return context.WithValue(ctx, usageRecorderKey{}, rec)
}

// UsageRecorderFrom reports the recorder the context carries. ok is false
// when the context carries no recorder or a nil one.
func UsageRecorderFrom(ctx context.Context) (UsageRecorder, bool) {
	rec, ok := ctx.Value(usageRecorderKey{}).(UsageRecorder)
	return rec, ok && rec != nil
}

// SettleUsage closes one model call on the ledger and reports it. A
// reported usage charges once and records the run cost; an unreported one
// charges nothing. Either way the recorder the context carries receives
// exactly one record, so a charge and its record stay together. The record
// drops the usage's credential identity.
func (s *LimitsState) SettleUsage(ctx context.Context, profile string, u types.Usage, p types.Pricing, reported bool) {
	cost := 0.0
	if reported {
		s.Charge(u, p)
		s.RecordCost(ctx)
		cost = UsageCost(u, p)
	}
	rec, ok := UsageRecorderFrom(ctx)
	if !ok {
		return
	}
	u.KeyID = ""
	rec.RecordUsage(ctx, UsageRecord{Profile: profile, Usage: u, Pricing: p, Cost: cost, Reported: reported})
}
