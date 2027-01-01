// Package notify delivers the runs notice outbox to the stack's Notifier.
// Delivery is at-least-once and unordered: the notice ID is the consumer's
// idempotency key. A delivery that does not succeed stays pending and is
// retried with exponential backoff bounded by a 72 hour budget, after
// which the notice is dropped with a notice_dead audit record.
//
// A notice lane must bind its egress policy: WithEgressPolicy makes the
// dispatcher build its delivery client from the policy with egress.Client.
// A dispatcher cannot also carry an explicit client — the two could
// disagree on which policy governs the lane — so New then fails every
// Deliver and Run with ErrPolicyClientConflict until the composition is
// fixed.
package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/egress"
	"github.com/victorzhuk/gohan/std/notify/webhook"
)

const (
	metricDelivered = "gohan.notice.delivered"
	metricRetried   = "gohan.notice.retried"
	metricDead      = "gohan.notice.dead"
	metricUnrouted  = "gohan.notice.unrouted"
	metricEgress    = "gohan.egress.requests"
)

const (
	// RetryStart and RetryCap bound the exponential backoff: one second
	// doubling to one hour.
	RetryStart = time.Second
	RetryCap   = time.Hour
	// DeadLetterAfter is the total retry budget. A notice the budget
	// exhausts is dropped with the notice_dead audit record, never retried.
	DeadLetterAfter = 72 * time.Hour
	// claimBatch bounds one claim call and claimCeiling bounds the growing
	// claim; the poll cadence of the Run loop.
	claimBatch   = 16
	claimCeiling = 4096
	pollEvery    = time.Second
)

// ClientBinder is a Notifier that returns a copy configured with the
// dispatcher's delivery client, leaving the receiver untouched so lanes
// can share one sink.
type ClientBinder interface {
	BindClient(*http.Client) types.Notifier
}

var _ ClientBinder = (*webhook.Notifier)(nil)

// ErrPolicyClientConflict reports a dispatcher carrying both a
// WithEgressPolicy policy and an explicit client: the two could disagree
// on which policy governs the notice lane.
var ErrPolicyClientConflict = errors.New("gohan: notice dispatcher carries both an egress policy and an explicit client")

// ErrPolicyUnbound reports a non-nil notice sink that cannot accept the
// lane's egress policy: the sink cannot bind the policy-built client, so
// its deliveries would bypass the policy.
var ErrPolicyUnbound = errors.New("gohan: notice sink cannot bind the egress policy")

// Dispatcher claims pending notices from the runs store and hands each to
// the stack's Notifier, acknowledging only on success.
type Dispatcher struct {
	runs     stores.Runs
	sink     types.Notifier
	client   *http.Client
	policy   *types.EgressPolicy
	buildErr error
	tel      types.Telemetry
	logger   *slog.Logger
	clock    func() time.Time
	only     map[types.NoticeKind]bool
	schedule map[string]*attempt
}

// attempt is one notice's retry state: when the budget started and when
// the next delivery is due.
type attempt struct {
	first time.Time
	next  time.Time
	tries int
}

// Option adjusts Dispatcher.
type Option func(*Dispatcher)

// Only restricts delivery to the named notice kinds. An unlisted kind
// stays pending in the outbox.
func Only(kinds ...types.NoticeKind) Option {
	return func(d *Dispatcher) {
		d.only = make(map[types.NoticeKind]bool, len(kinds))
		for _, k := range kinds {
			d.only[k] = true
		}
	}
}

// WithTelemetry binds the counter sink for gohan.notice.* and the notice
// egress metric. A telemetry bound to ctx wins per call.
func WithTelemetry(tel types.Telemetry) Option {
	return func(d *Dispatcher) { d.tel = tel }
}

// WithLogger binds the delivery failure log. The default discards.
func WithLogger(logger *slog.Logger) Option {
	return func(d *Dispatcher) { d.logger = logger }
}

// WithClock replaces the retry clock, so tests drive the backoff without
// waiting.
func WithClock(now func() time.Time) Option {
	return func(d *Dispatcher) { d.clock = now }
}

// WithEgressPolicy binds the lane's delivery policy: the dispatcher builds
// its client with egress.Client from it, so no unchecked client can enter
// the notice lane. A dispatcher must not also carry an explicit client;
// New refuses that composition with ErrPolicyClientConflict. A non-nil
// sink must accept the policy-built client; New refuses one that cannot
// with ErrPolicyUnbound.
func WithEgressPolicy(p types.EgressPolicy) Option {
	return func(d *Dispatcher) { d.policy = &p }
}

// New builds the dispatcher over the runs outbox, the stack's sink and the
// client the stack resolved from its EgressPolicy; the sender posts every
// notice through a lane-specific copy bound to that client. A lane that
// binds WithEgressPolicy instead gets a dispatcher-built egress client.
// New refuses to carry both a policy and an explicit client: every
// Deliver and Run then fails with ErrPolicyClientConflict until the
// composition is fixed. A non-nil sink that cannot accept the policy
// fails the same way with ErrPolicyUnbound. Without a policy an arbitrary
// sink keeps its own wiring.
func New(runs stores.Runs, sink types.Notifier, client *http.Client, opts ...Option) *Dispatcher {
	d := &Dispatcher{
		runs:     runs,
		sink:     sink,
		client:   client,
		logger:   slog.New(slog.DiscardHandler),
		clock:    time.Now,
		schedule: make(map[string]*attempt),
	}
	for _, opt := range opts {
		opt(d)
	}
	if d.policy != nil {
		if client != nil {
			d.buildErr = ErrPolicyClientConflict
		} else {
			d.client = egress.Client(*d.policy)
		}
	}
	if d.buildErr == nil && d.sink != nil && d.client != nil {
		if binder, ok := d.sink.(ClientBinder); ok {
			if bound := binder.BindClient(d.client); bound != nil {
				d.sink = bound
			} else if d.policy != nil {
				d.buildErr = ErrPolicyUnbound
			}
		} else if d.policy != nil {
			d.buildErr = ErrPolicyUnbound
		}
	}
	return d
}

// Deliver runs one deterministic pass: claim a batch, deliver each due
// notice, acknowledge the ones that succeeded. The pass is what tests and
// the host clock drive; Run wraps it in a loop.
func (d *Dispatcher) Deliver(ctx context.Context) error {
	if d.buildErr != nil {
		return d.buildErr
	}
	if d.sink == nil || d.runs == nil {
		return nil
	}
	notices, err := d.claim(ctx)
	if err != nil {
		return fmt.Errorf("claim notices: %w", err)
	}
	now := d.clock()
	for _, notice := range notices {
		if len(d.only) > 0 && !d.only[notice.Kind] {
			continue
		}
		if att, ok := d.schedule[notice.ID]; ok && now.Before(att.next) {
			continue
		}
		if err := d.deliver(ctx, notice, now); err != nil {
			return err
		}
	}
	return nil
}

// claim pulls pending notices in growing batches up to claimCeiling, so
// parked notices at the head of the outbox cannot hide due ones behind them.
func (d *Dispatcher) claim(ctx context.Context) ([]types.RunNotice, error) {
	var claimed []types.RunNotice
	seen := make(map[string]bool)
	for limit := claimBatch; ; limit = min(limit*2, claimCeiling) {
		batch, err := d.runs.Notices(ctx, limit)
		if err != nil {
			return nil, err
		}
		for _, notice := range batch {
			if seen[notice.ID] {
				continue
			}
			seen[notice.ID] = true
			claimed = append(claimed, notice)
		}
		if len(batch) < limit || limit == claimCeiling {
			return claimed, nil
		}
	}
}

// Run loops Deliver until ctx is cancelled.
func (d *Dispatcher) Run(ctx context.Context) error {
	if d.buildErr != nil {
		return d.buildErr
	}
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		if err := d.Deliver(ctx); err != nil {
			d.logger.Error("notice delivery pass failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (d *Dispatcher) deliver(ctx context.Context, notice types.RunNotice, now time.Time) error {
	err := d.sink.Notify(ctx, notice)
	switch {
	case err == nil:
		d.count(ctx, metricDelivered, 1, types.String(types.KeyNoticeKind, notice.Kind.String()))
		return d.settle(ctx, notice)
	case errors.Is(err, webhook.ErrUnrouted):
		d.count(ctx, metricUnrouted, 1, types.String("tenant", notice.Tenant))
		return d.settle(ctx, notice)
	}
	var denied types.EgressDenied
	if errors.As(err, &denied) {
		d.refuse(ctx, notice, denied)
		return d.settle(ctx, notice)
	}
	return d.retry(ctx, notice, err, now)
}

// settle acknowledges the notice, ending its retry state with it.
func (d *Dispatcher) settle(ctx context.Context, notice types.RunNotice) error {
	delete(d.schedule, notice.ID)
	if err := d.runs.AckNotice(ctx, notice.ID); err != nil {
		return fmt.Errorf("ack notice %s: %w", notice.ID, err)
	}
	return nil
}

// retry schedules the next attempt on the one backoff schedule; a rate
// limit honors the endpoint's Retry-After instead, clamped to the
// dead-letter deadline. The 72 hour budget is judged from the first
// failure: past it the notice is dropped with the notice_dead audit
// record.
func (d *Dispatcher) retry(ctx context.Context, notice types.RunNotice, err error, now time.Time) error {
	att := d.schedule[notice.ID]
	if att == nil {
		att = &attempt{first: now}
	}
	att.tries++
	if d.expired(att, now) {
		return d.dead(ctx, notice)
	}
	att.next = now.Add(d.delay(err, att.tries))
	// The next attempt never parks past the dead-letter deadline: a huge
	// Retry-After lands on the deadline, where the attempt happens and
	// the budget judge drops the notice.
	if deadline := att.first.Add(DeadLetterAfter); att.next.After(deadline) {
		att.next = deadline
	}
	d.schedule[notice.ID] = att
	d.count(ctx, metricRetried, 1, types.String(types.KeyNoticeKind, notice.Kind.String()))
	d.logger.Warn("notice delivery failed", "notice", notice.ID, "tries", att.tries, "next", att.next.Sub(now), "err", err)
	return nil
}

// expired reports whether the notice's retry budget is spent.
func (d *Dispatcher) expired(att *attempt, now time.Time) bool {
	return now.Sub(att.first) >= DeadLetterAfter
}

// dead drops an exhausted notice with the notice_dead audit record and
// acknowledges it, ending its retry state.
func (d *Dispatcher) dead(ctx context.Context, notice types.RunNotice) error {
	if audit, ok := gohan.AuditLogFrom(ctx); ok {
		rec := stores.AuditRecord{
			Kind:      stores.AuditNoticeDead,
			Tenant:    notice.Tenant,
			SessionID: notice.SessionID,
			RunID:     notice.RunID,
			Reason:    notice.ID,
		}
		if aerr := audit.Append(ctx, rec); aerr != nil {
			d.logger.Error("notice dead-letter audit failed", "notice", notice.ID, "err", aerr)
		}
	}
	d.count(ctx, metricDead, 1, types.String(types.KeyNoticeKind, notice.Kind.String()))
	return d.settle(ctx, notice)
}

// refuse records an egress refusal the policy issued before any
// connection: the audit record carries host and reason only, and the
// notice is acknowledged as undeliverable rather than retried. The 72
// hour notice_dead budget stays reserved for delivery attempts.
func (d *Dispatcher) refuse(ctx context.Context, notice types.RunNotice, denied types.EgressDenied) {
	host := hostOf(denied.URL)
	if audit, ok := gohan.AuditLogFrom(ctx); ok {
		rec := stores.AuditRecord{
			Kind:      stores.AuditEgressDenied,
			Tenant:    notice.Tenant,
			SessionID: notice.SessionID,
			RunID:     notice.RunID,
			Host:      host,
			Reason:    denied.Reason,
		}
		if aerr := audit.Append(ctx, rec); aerr != nil {
			d.logger.Error("notice egress audit failed", "notice", notice.ID, "err", aerr)
		}
	}
	d.count(ctx, metricEgress, 1,
		types.String("tool", "notice"),
		types.String("host", host),
		types.String("decision", "denied"))
}

func (d *Dispatcher) delay(err error, tries int) time.Duration {
	var merr *types.ModelError
	if errors.As(err, &merr) && merr.Class == types.ClassRateLimited && merr.RetryAfter > 0 {
		return merr.RetryAfter
	}
	backoff := RetryStart
	for i := 1; i < tries && backoff < RetryCap; i++ {
		backoff *= 2
	}
	return min(backoff, RetryCap)
}

func (d *Dispatcher) count(ctx context.Context, name string, n int64, attrs ...types.Attr) {
	tel := d.tel
	if tel == nil {
		tel = types.TelemetryFrom(ctx)
	}
	if tel != nil {
		tel.Count(ctx, name, n, attrs...)
	}
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}
