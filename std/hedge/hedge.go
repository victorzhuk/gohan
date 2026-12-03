// Package hedge fans a second model attempt out beside a slow primary: a
// timer armed on the primary's time to first body chunk, a second attempt on
// the router's next target, the first body chunk wins and the loser is
// cancelled and charged through the run's ledger.
package hedge

import (
	"context"
	"iter"
	"sync"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

const (
	// DefaultBudget is the hedge rate the policy carries when Budget is unset.
	DefaultBudget = 0.05
	// DefaultAfterFloor is the lower bound on the resolved timer when After
	// comes from the latency source.
	DefaultAfterFloor = 800 * time.Millisecond
)

// Metric names this package records.
const (
	MetricBudgetExhausted = "gohan.hedge.budget_exhausted"
	MetricRefused         = "gohan.hedge.refused"
	MetricLoserUsage      = "gohan.usage.hedge_loser"
)

// HedgePolicy configures the hedge step.
type HedgePolicy struct {
	// After is the time to first body chunk the primary gets before a
	// second attempt starts. Zero reads the latency source's rolling P90,
	// clamped to DefaultAfterFloor.
	After time.Duration
	// Targets is the router's ordered candidate supplier, read live at
	// admission time. The first candidate whose profile name differs from
	// the in-flight endpoint's is the hedge target.
	Targets func() []types.Model
	// Budget is a token bucket of hedges per base call, capped at one
	// token, refilled by this rate on each base model call.
	Budget float64
	// MaxExtra bounds the extra attempts a single call may start.
	MaxExtra int
	// BudgetByTag resolves the refill rate from the run's cost tags. When
	// nil, Budget applies. A zero rate never hedges.
	BudgetByTag func(types.CostTags) float64
}

// Option configures the hedge step's wiring.
type Option func(*step)

// WithLatency attaches the source the default After reads: the endpoint's
// rolling P90 time to first chunk.
func WithLatency(fn func(endpoint string) time.Duration) Option {
	return func(s *step) { s.latency = fn }
}

// WithTelemetry attaches the sink the refusal and budget counters emit on.
func WithTelemetry(tel types.Telemetry) Option {
	return func(s *step) { s.tel = tel }
}

// Sink records a hedged call's outcome for the driver; it is the core
// types.HedgeSink.
type Sink = types.HedgeSink

// WithSink returns a context carrying the outcome sink.
func WithSink(ctx context.Context, s *Sink) context.Context {
	return types.WithHedgeSink(ctx, s)
}

func sinkFrom(ctx context.Context) *Sink {
	s, _ := types.HedgeSinkFrom(ctx)
	return s
}

type bucket struct {
	tokens float64
	last   time.Time
}

// bucketTTL retires per-run buckets idle longer than this at the next
// spend, so finished runs never accumulate in the map.
const bucketTTL = time.Hour

type step struct {
	policy  HedgePolicy
	latency func(endpoint string) time.Duration
	tel     types.Telemetry

	mu      sync.Mutex
	buckets map[string]*bucket
	now     func() time.Time
}

// New returns the hedge step as model middleware. The step is inert when
// the target supplier offers no endpoint other than the one in flight.
func New(p HedgePolicy, opts ...Option) types.ModelMiddleware {
	if p.Budget <= 0 && p.BudgetByTag == nil {
		p.Budget = DefaultBudget
	}
	s := &step{policy: p, buckets: make(map[string]*bucket), now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s.middleware
}

func (s *step) middleware(next types.ModelFunc) types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			if sink := sinkFrom(ctx); sink != nil {
				sink.Record(1, "")
			}
			targets := []types.Model(nil)
			if s.policy.Targets != nil {
				targets = s.policy.Targets()
			}
			if len(targets) == 0 {
				forward(next(ctx, req), yield)
				return
			}
			inflight := targets[0].Profile()
			if reason, ok := ineligible(req, inflight); ok {
				s.refuse(ctx, reason)
				forward(next(ctx, req), yield)
				return
			}
			extra := s.targets(targets, inflight.Name)
			if len(extra) == 0 {
				forward(next(ctx, req), yield)
				return
			}
			if !s.spend(ctx) {
				s.count(ctx, MetricBudgetExhausted)
				forward(next(ctx, req), yield)
				return
			}
			s.run(ctx, req, next, targets[0], extra, yield)
		}
	}
}

// ineligible reports the permanent refusal reason for a call the hedge may
// not fan out: a provider-executed tool, a non-streaming profile or a batch
// latency class.
func ineligible(req types.ModelRequest, p types.ModelProfile) (string, bool) {
	for _, t := range req.Tools {
		if t.Executor == types.ByProvider {
			return "provider_tool", true
		}
	}
	if !p.Caps.Streaming {
		return "no_streaming", true
	}
	if p.LatencyClass == types.Batch {
		return "batch", true
	}
	return "", false
}

// targets filters the candidate list: never the in-flight endpoint's name.
func (s *step) targets(candidates []types.Model, inflight string) []types.Model {
	var out []types.Model
	for _, m := range candidates {
		if m.Profile().Name != inflight {
			out = append(out, m)
			if s.policy.MaxExtra > 0 && len(out) >= s.policy.MaxExtra {
				break
			}
		}
	}
	return out
}

// spend takes one token from the run's bucket, refilling by the resolved
// rate and capping at one.
func (s *step) spend(ctx context.Context) bool {
	info, ok := types.RunInfoFrom(ctx)
	if !ok || info.RunID == "" {
		return true
	}
	rate := s.policy.Budget
	if s.policy.BudgetByTag != nil {
		rate = s.policy.BudgetByTag(info.CostTags)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for id, b := range s.buckets {
		if now.Sub(b.last) > bucketTTL {
			delete(s.buckets, id)
		}
	}
	b := s.buckets[info.RunID]
	if b == nil {
		b = &bucket{tokens: 1, last: now}
		s.buckets[info.RunID] = b
	}
	b.last = now
	if rate <= 0 {
		return false
	}
	if b.tokens < 1 {
		b.tokens += rate
	}
	if b.tokens > 1 {
		b.tokens = 1
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens -= 1
	return true
}

func (s *step) refuse(ctx context.Context, reason string) {
	s.count(ctx, MetricRefused, types.Attr{Key: "reason", Value: reason}, types.Attr{Key: "class", Value: "permanent"})
}

func (s *step) count(ctx context.Context, name string, attrs ...types.Attr) {
	if s.tel == nil {
		return
	}
	s.tel.Count(ctx, name, 1, attrs...)
}

type item struct {
	chunk types.ModelChunk
	err   error
}

// attempt is one in-flight model attempt: the profile serving it, its
// cancel, its pump channel, the pre-body items held until the winner is
// known, whether any of its items was forwarded, the last usage it
// reported, and the drain-join channel a started drain goroutine closes.
type attempt struct {
	profile   types.ModelProfile
	cancel    context.CancelFunc
	ch        chan item
	pending   []item
	usage     *types.Usage
	forwarded bool
	drained   chan struct{}
}

func (a *attempt) observe(it item) {
	if it.chunk.Usage != nil {
		u := *it.chunk.Usage
		a.usage = &u
	}
}

// startDrain reads a stopped attempt's remaining items in a goroutine —
// the one reader — and closes drained when the pump exited.
func (a *attempt) startDrain() {
	a.drained = make(chan struct{})
	go func() {
		for it := range a.ch {
			a.observe(it)
		}
		close(a.drained)
	}()
}

// drain joins a started drain goroutine, or reads the pump itself when
// none was started, so every caller returns only after the pump exited
// and the last reported usage is complete.
func (a *attempt) drain() {
	if a.drained != nil {
		<-a.drained
		return
	}
	for it := range a.ch {
		a.observe(it)
	}
}

// run streams the primary and, if no body chunk arrives within the timer,
// a secondary attempt. The first body chunk wins; only the loser is
// cancelled, and its last reported usage is charged once at its served
// endpoint's pricing through the run's ledger, before run returns.
func (s *step) run(
	ctx context.Context,
	req types.ModelRequest,
	next types.ModelFunc,
	primary types.Model,
	extra []types.Model,
	yield func(types.ModelChunk, error) bool,
) {
	sink := sinkFrom(ctx)
	if sink != nil {
		sink.Record(1, "")
	}

	outer, _ := chains.AttemptFrom(ctx)
	inner := chains.NewAttempt()
	inner.Serve(primary.Profile())
	pctx, pcancel := context.WithCancel(ctx)
	pctx = chains.WithAttempt(pctx, inner)
	p := &attempt{
		profile: primary.Profile(),
		cancel:  pcancel,
		ch:      make(chan item, 8),
	}
	go stream(next(pctx, req), p.ch)

	timer := s.arm(extra)
	var (
		sec    *attempt
		winner *attempt
	)
	defer func() {
		timer.Stop()
		p.cancel()
		if sec != nil {
			sec.cancel()
		}
		p.drain()
		if sec != nil {
			sec.drain()
		}
		if !p.forwarded && !inner.Metered() {
			price := p.profile.Pricing
			if prof, ok := inner.Served(); ok {
				price = prof.Pricing
			}
			s.charge(ctx, p.usage, price)
		}
		if sec != nil && sec != winner {
			s.charge(ctx, sec.usage, sec.profile.Pricing)
		}
		if sink != nil {
			n := 1
			name := ""
			if sec != nil {
				n = 2
			}
			if winner != nil {
				name = winner.profile.Name
			}
			sink.Record(n, name)
		}
	}()

	// decide makes w the winner: the winner's served endpoint reaches the
	// outer record, the loser is cancelled and joined, the held pre-body
	// items are forwarded, then the body item and the rest of the
	// winner's stream — until it ends, an error arrives, or the consumer
	// stops.
	decide := func(w *attempt, first item) {
		winner = w
		if w == p {
			if prof, ok := inner.Served(); ok {
				p.profile = prof
			}
		}
		if outer != nil {
			outer.Serve(w.profile)
		}
		if w == p {
			if sec != nil {
				sec.cancel()
				sec.startDrain()
			}
		} else {
			p.cancel()
			p.startDrain()
		}
		if len(w.pending) > 0 {
			w.forwarded = true
		}
		if !flush(w.pending, yield) {
			return
		}
		w.forwarded = true
		if !yield(first.chunk, first.err) {
			return
		}
		w.forwarded = true
		for it := range w.ch {
			if it.err != nil {
				yield(types.ModelChunk{}, it.err)
				return
			}
			if !yield(it.chunk, nil) {
				return
			}
		}
	}

	pc := p.ch
	var sc chan item
	timerC := timer.C
	for {
		// Both attempts ended without a body chunk: nothing won, so the
		// held items surface and a clean secondary error follows. A
		// cancelled call stops before flushing — the deferred cleanup
		// still drains and charges both attempts — and a consumer stop
		// ends the forwarding before any secondary error.
		if pc == nil && (sec == nil || sc == nil) {
			if ctx.Err() != nil {
				return
			}
			if len(p.pending) > 0 {
				p.forwarded = true
				if outer != nil {
					if prof, ok := inner.Served(); ok {
						outer.Serve(prof)
					}
				}
			}
			if !flush(p.pending, yield) {
				return
			}
			if sec != nil && len(sec.pending) > 0 {
				if last := sec.pending[len(sec.pending)-1]; last.err != nil &&
					(len(p.pending) == 0 || p.pending[len(p.pending)-1].err == nil) {
					yield(types.ModelChunk{}, last.err)
				}
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case it, ok := <-pc:
			if !ok {
				pc = nil
				continue
			}
			p.observe(it)
			if it.err == nil && body(it.chunk) {
				decide(p, it)
				return
			}
			p.pending = append(p.pending, it)
		case it, ok := <-sc:
			if !ok {
				sc = nil
				continue
			}
			sec.observe(it)
			if it.err == nil && body(it.chunk) {
				decide(sec, it)
				return
			}
			sec.pending = append(sec.pending, it)
		case <-timerC:
			if sec == nil {
				sctx, scancel := context.WithCancel(ctx)
				secInner := chains.NewAttempt()
				secInner.Serve(extra[0].Profile())
				sctx = chains.WithAttempt(sctx, secInner)
				sec = &attempt{
					profile: extra[0].Profile(),
					cancel:  scancel,
					ch:      make(chan item, 8),
				}
				go stream(extra[0].Generate(sctx, req), sec.ch)
				sc = sec.ch
				if sink != nil {
					sink.Record(2, "")
				}
			}
			timerC = nil
		}
	}
}

// arm resolves the timer for the primary attempt; run stops it on exit;
// a zero-duration policy with no latency source takes the floor.
func (s *step) arm(extra []types.Model) *time.Timer {
	return time.NewTimer(s.resolveAfter(extra))
}

func flush(items []item, yield func(types.ModelChunk, error) bool) bool {
	for _, it := range items {
		if it.err != nil {
			if !yield(types.ModelChunk{}, it.err) {
				return false
			}
			continue
		}
		if !yield(it.chunk, nil) {
			return false
		}
	}
	return true
}

func stream(seq iter.Seq2[types.ModelChunk, error], out chan<- item) {
	defer close(out)
	for c, err := range seq {
		out <- item{chunk: c, err: err}
		if err != nil {
			return
		}
	}
}

func body(c types.ModelChunk) bool {
	return c.Kind == types.DeltaText || c.Kind == types.DeltaToolArgs || c.ToolUse != nil
}

func (s *step) resolveAfter(extra []types.Model) time.Duration {
	if s.policy.After > 0 {
		return s.policy.After
	}
	if s.latency != nil && len(extra) > 0 {
		if d := s.latency(extra[0].Profile().Name); d > 0 {
			if d < DefaultAfterFloor {
				return DefaultAfterFloor
			}
			return d
		}
	}
	return DefaultAfterFloor
}

// charge prices one loser's last reported usage at its served endpoint's
// pricing and records the run cost; without a ledger in the call context
// or without reported usage it does nothing.
func (s *step) charge(ctx context.Context, usage *types.Usage, p types.Pricing) {
	st, ok := chains.LimitsStateFrom(ctx)
	if !ok || usage == nil {
		return
	}
	st.Charge(*usage, p)
	st.RecordCost(ctx)
	if s.tel != nil {
		_, done := s.tel.StartSpan(ctx, "model.hedge.loser", types.Attr{Key: MetricLoserUsage, Value: true})
		done()
	}
}

func forward(seq iter.Seq2[types.ModelChunk, error], yield func(types.ModelChunk, error) bool) {
	for c, err := range seq {
		if !yield(c, err) {
			return
		}
		if err != nil {
			return
		}
	}
}
