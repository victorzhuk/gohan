// Package route routes a model call across endpoints: a circuit breaker per
// endpoint, static and latency-class ordering, and a Fallback middleware that
// fails over before the first chunk. A rate-limited response fails over at
// once; a transient one is retried first by the retry middleware it wraps.
// The successful endpoint is the one whose usage would be charged.
package route

import (
	"sync"
	"time"

	"github.com/victorzhuk/gohan/std/internal/admission"
)

// Frozen: no spec pins these values.
const (
	defaultOpenThreshold = 5
	defaultWindow        = 30 * time.Second
	defaultHalfOpenDelay = 10 * time.Second
)

// Breaker is one endpoint's circuit breaker. It opens after openThreshold
// consecutive rate-limited or transient failures, stays open for the window
// plus the half-open delay, then admits a single probe. A successful probe
// closes it again.
type Breaker struct {
	openThreshold int
	window        time.Duration
	halfOpenDelay time.Duration

	mu         sync.Mutex
	failures   int
	openedAt   time.Time
	probing    bool
	probeOwned bool
}

// BreakerOption configures a Breaker.
type BreakerOption func(*Breaker)

// WithOpenThreshold sets how many consecutive failover-eligible failures open
// the breaker.
func WithOpenThreshold(n int) BreakerOption {
	return func(b *Breaker) { b.openThreshold = n }
}

// WithWindow sets how long the breaker stays fully open.
func WithWindow(d time.Duration) BreakerOption {
	return func(b *Breaker) { b.window = d }
}

// WithHalfOpenDelay sets how long after opening the half-open probe waits.
func WithHalfOpenDelay(d time.Duration) BreakerOption {
	return func(b *Breaker) { b.halfOpenDelay = d }
}

// NewBreaker returns a Breaker with the defaults and any overrides.
func NewBreaker(opts ...BreakerOption) *Breaker {
	b := &Breaker{
		openThreshold: defaultOpenThreshold,
		window:        defaultWindow,
		halfOpenDelay: defaultHalfOpenDelay,
	}
	for _, opt := range opts {
		opt(b)
	}
	return b
}

// ErrAdmissionDenied reports an attempt an endpoint refused before its
// provider was entered: the half-open probe was held or a limiter denied
// admission. The fallback treats it as failover-skippable and records no
// failure.
var ErrAdmissionDenied = admission.ErrAdmissionDenied

// BreakerState is the read-only view of a breaker: Closed admits freely,
// Open refuses, HalfOpen has a probe pending or in flight. Reading it
// consumes no probe.
type BreakerState int

const (
	Closed BreakerState = iota
	Open
	HalfOpen
)

// State reports the breaker's read-only state: Closed under the failure
// threshold, HalfOpen once the window has elapsed, Open otherwise. Reading
// it never consumes the half-open probe.
func (b *Breaker) State() BreakerState {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failures < b.openThreshold {
		return Closed
	}
	if b.probing || time.Since(b.openedAt) >= b.window+b.halfOpenDelay {
		return HalfOpen
	}
	return Open
}

// Lease is one attempt's owned admission to enter an endpoint's provider.
// A lease granted while the breaker was half-open carries the half-open
// probe and owns it: its Settle resolves the probe's outcome exactly once,
// under the breaker lock, and no later call on the same lease can act
// again, so an older outcome can never clear a newer holder's probe.
type Lease struct {
	b     *Breaker
	probe bool
	ended bool
}

// Probe reports whether the lease carries the half-open probe.
func (l *Lease) Probe() bool { return l.probe }

// Admit reports whether an attempt may enter the provider and grants the
// lease for one provider invocation. Under the failure threshold it grants
// freely; an open window or a held probe refuses. A grant made while the
// breaker is half-open carries the half-open probe and owns it until
// Settle or Release.
func (b *Breaker) Admit() (*Lease, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failures < b.openThreshold {
		return &Lease{b: b}, true
	}
	if time.Since(b.openedAt) < b.window+b.halfOpenDelay || b.probing {
		return nil, false
	}
	b.probing = true
	b.probeOwned = true
	return &Lease{b: b, probe: true}, true
}

// AdmitClosed grants a lease only while the breaker is closed: a pinned
// attempt — a hedge secondary that has already chosen its endpoint — never
// takes the half-open probe. Callers acquire it after the attempt's slot
// admission, under the breaker lock.
func (b *Breaker) AdmitClosed() (*Lease, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failures >= b.openThreshold {
		return nil, false
	}
	return &Lease{b: b}, true
}

// Settle resolves one provider invocation's outcome under the breaker lock
// exactly once. Only an owned probe resolves: a failover-eligible failure
// reopens the breaker for its window with the failure count held at the
// threshold, a success closes it, any other genuine error resets the
// count. It reports whether an owned probe was resolved; outcomes of
// leases that no longer own the probe change nothing.
func (l *Lease) Settle(err error) bool {
	if l == nil || !l.probe {
		return false
	}
	b := l.b
	b.mu.Lock()
	defer b.mu.Unlock()
	if l.ended {
		return false
	}
	l.ended = true
	b.probing = false
	b.probeOwned = false
	if err == nil || !failoverEligible(err) {
		b.failures = 0
		return true
	}
	b.openedAt = time.Now()
	return true
}

// Release frees an unsettled lease's probe reservation without touching
// the failure history: a cancelled or stopped attempt leaves the breaker
// half-open and the next contender re-acquires the probe. The first of
// Release and Settle wins; later calls on the same lease change nothing.
func (l *Lease) Release() {
	if l == nil || !l.probe {
		return
	}
	b := l.b
	b.mu.Lock()
	defer b.mu.Unlock()
	if l.ended {
		return
	}
	l.ended = true
	b.probing = false
	b.probeOwned = false
}

// Allow reports whether a call may start on this endpoint: the breaker is
// closed, or the half-open delay has passed and the probe is free. It
// acquires the half-open probe when it grants admission.
func (b *Breaker) Allow() bool {
	ok, _ := b.AllowProbe()
	return ok
}

// AllowProbe reports whether an attempt may enter the provider and whether
// the grant carries the half-open probe. Under the failure threshold it
// grants freely; an open window or a held probe refuses; otherwise it
// grants and holds the probe until ReleaseProbe. The grant is unowned:
// Admit and its Lease resolve outcomes for attempts that account for them.
func (b *Breaker) AllowProbe() (ok, probe bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failures < b.openThreshold {
		return true, false
	}
	elapsed := time.Since(b.openedAt)
	if elapsed < b.window+b.halfOpenDelay || b.probing {
		return false, false
	}
	b.probing = true
	return true, true
}

// ReleaseProbe frees an unowned half-open probe reservation without touching
// the failure history: a cancelled or refused legacy attempt leaves the
// breaker half-open and the next contender re-acquires the probe. A probe an
// owned lease carries settles only through the lease.
func (b *Breaker) ReleaseProbe() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.probeOwned {
		return
	}
	b.probing = false
}

// Record counts a failure. A failover-eligible error (rate-limited,
// transient or version drift) advances the consecutive-failure count; any
// other class resets it. A failed unowned probe reopens the breaker. While
// a lease owns the probe in flight the outcome is stale: the lease settles
// it, and Record changes nothing.
func (b *Breaker) Record(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.probeOwned {
		return
	}
	if !failoverEligible(err) {
		b.failures = 0
		b.probing = false
		return
	}
	if b.failures >= b.openThreshold {
		b.openedAt = time.Now()
		b.probing = false
		return
	}
	b.failures++
	if b.failures >= b.openThreshold {
		b.openedAt = time.Now()
	}
}

// Succeeded closes the breaker after a healthy call or a successful unowned
// probe. While a lease owns the probe in flight the outcome is stale: the
// lease settles it, and Succeeded changes nothing.
func (b *Breaker) Succeeded() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.probeOwned {
		return
	}
	b.failures = 0
	b.probing = false
}
