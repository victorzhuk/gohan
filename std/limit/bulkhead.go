package limit

import (
	"context"
	"fmt"
	"iter"
	"sync"
	"time"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/telemetry"
)

// Bulkhead returns the attempt admission a driver installs over every
// provider attempt through WithAttemptAdmission. Endpoints are keyed by
// profile and provider credential identity, one anonymous endpoint per
// profile when the adapter declares no identity. This is a local in-process
// limiter, not the QuotaPool distributed rate limiter.
func Bulkhead() func(profile types.ModelProfile, credentialID string, next types.ModelFunc) types.ModelFunc {
	return NewRegistry().admit
}

// bulkheadKey names one admission endpoint: the selected profile plus the
// credential identity the attempt uses. An empty identity is the profile's
// shared anonymous key. The key never carries the credential token.
type bulkheadKey struct {
	profile string
	key     string
}

// Registry vends one Endpoint per key and refuses a second positive cap
// that differs from the cap the endpoint was created with. One registry
// per assembled chain: every endpoint attempt through the chain shares
// its endpoint's slots.
type Registry struct {
	mu   sync.Mutex
	ends map[bulkheadKey]*Endpoint
	caps map[bulkheadKey]int
}

// NewRegistry returns an empty admission registry.
func NewRegistry() *Registry {
	return &Registry{ends: make(map[bulkheadKey]*Endpoint)}
}

// AdmissionFor returns the attempt admission for one endpoint: the
// selected profile plus the credential identity. A non-positive
// MaxInFlight disables the cap and returns a nil admission the consumer
// forwards through. A cap conflicting with the endpoint's installed
// ceiling is an error the consumer reports when the attempt is consumed.
// The returned admission acquires on call, so every retry, fallback and
// hedge attempt enters on its own, and the release it hands back gives
// the slot back exactly once.
func (r *Registry) AdmissionFor(profile types.ModelProfile, credentialID string) (Admission, error) {
	if profile.MaxInFlight <= 0 {
		return nil, nil
	}
	end, err := r.endpoint(bulkheadKey{profile: profile.Name, key: credentialID}, profile.MaxInFlight)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (func(), error) {
		queued := time.Now()
		release, acquireErr := end.Acquire(ctx)
		if acquireErr != nil {
			r.recordWait(ctx, profile, queued)
			return nil, acquireErr
		}
		r.recordWait(ctx, profile, queued)
		r.observeInFlight(ctx, profile, end)
		var once sync.Once
		return func() {
			once.Do(func() {
				release()
				r.observeInFlight(ctx, profile, end)
			})
		}, nil
	}, nil
}

// endpoint returns the key's bulkhead, creating it on first use at the
// requested ceiling. A different positive ceiling for an existing key is a
// configuration conflict: the error names the profile and both ceilings,
// never the credential identity.
func (r *Registry) endpoint(key bulkheadKey, ceiling int) (*Endpoint, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.ends[key]
	if ok {
		if r.caps[key] != ceiling {
			return nil, fmt.Errorf("gohan/limit: profile %q: max_in_flight %d conflicts with %d installed for the same endpoint", key.profile, ceiling, r.caps[key])
		}
		return e, nil
	}
	if r.caps == nil {
		r.caps = make(map[bulkheadKey]int)
	}
	r.ends[key] = &Endpoint{slots: make(chan struct{}, ceiling)}
	r.caps[key] = ceiling
	return r.ends[key], nil
}

// admit wraps one provider attempt with its endpoint's bulkhead. A
// non-positive MaxInFlight disables the cap and forwards unchanged.
// Acquisition happens when the attempt's iterator is consumed, so every
// retry, fallback and hedge attempt enters admission on its own, a queued
// wait observes caller cancellation, and the provider never runs for a
// cancelled waiter. The slot is released exactly once on every termination
// path: stream end, provider error, consumer break or cancellation.
func (r *Registry) admit(profile types.ModelProfile, credentialID string, next types.ModelFunc) types.ModelFunc {
	if profile.MaxInFlight <= 0 {
		return next
	}
	end, confErr := r.endpoint(bulkheadKey{profile: profile.Name, key: credentialID}, profile.MaxInFlight)
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			if confErr != nil {
				yield(types.ModelChunk{}, confErr)
				return
			}
			queued := time.Now()
			release, acquireErr := end.Acquire(ctx)
			if acquireErr != nil {
				r.recordWait(ctx, profile, queued)
				yield(types.ModelChunk{}, acquireErr)
				return
			}
			r.recordWait(ctx, profile, queued)
			r.observeInFlight(ctx, profile, end)
			defer func() {
				release()
				r.observeInFlight(ctx, profile, end)
			}()
			for chunk, err := range next(ctx, req) {
				if !yield(chunk, err) {
					return
				}
			}
		}
	}
}

// observeInFlight reports the endpoint occupancy gauge when the run's
// telemetry implements the gauge surface; absent support drops silently.
func (r *Registry) observeInFlight(ctx context.Context, profile types.ModelProfile, end *Endpoint) {
	g, ok := types.TelemetryFrom(ctx).(types.GaugeTelemetry)
	if !ok || g == nil {
		return
	}
	g.Gauge(ctx, telemetry.MetricModelInFlight, float64(end.InFlight()), types.String("profile", profile.Name))
}

// recordWait observes the admission wait in seconds, for the cancelled
// waiters as well as the admitted attempts.
func (r *Registry) recordWait(ctx context.Context, profile types.ModelProfile, queued time.Time) {
	tel := types.TelemetryFrom(ctx)
	if tel == nil {
		return
	}
	tel.Record(ctx, telemetry.MetricModelQueueWait, time.Since(queued).Seconds(), types.String("profile", profile.Name))
}
