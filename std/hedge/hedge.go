// Package hedge fans a second model attempt out beside a slow primary: a
// timer armed on the primary's time to first body chunk, a second attempt on
// the router's next target, the first body chunk wins and the loser is
// cancelled and charged through the run's ledger.
package hedge

import (
	"container/list"
	"context"
	"iter"
	"sync"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/route"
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
	MetricFired           = "gohan.hedge.fired"
	MetricWon             = "gohan.hedge.won"
	MetricLoserUsage      = "gohan.usage.hedge_loser"
)

// HedgePolicy configures the hedge step.
type HedgePolicy struct {
	// After is the time to first body chunk the primary gets before a
	// second attempt starts. Zero reads the latency source's rolling P90,
	// clamped to DefaultAfterFloor.
	After time.Duration
	// Candidates, when set, is the router's full live candidate view. Its
	// first entry names the primary endpoint; Targets remains the
	// closed-only secondary supplier.
	Candidates func() []types.Model
	// Targets is the router's ordered candidate supplier, read live at
	// admission time. The first candidate whose profile name differs from
	// the in-flight endpoint's is the hedge target.
	Targets func() []types.Model
	// Budget is a token bucket of hedges per base call, capped at one
	// token, refilled by this rate on each base model call.
	Budget float64
	// MaxExtra bounds the extra attempts a single call may start. New
	// clamps values above one to one; zero or negative uses one.
	MaxExtra int
	// BudgetByTag resolves the refill rate from the run's cost tags. When
	// nil, Budget applies. A zero rate never hedges.
	BudgetByTag func(types.CostTags) float64
	// Disabled turns the step off: every call forwards to the next
	// middleware, no token is spent and no extra attempt starts.
	Disabled bool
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
	// elem is this bucket's node in the step's recency list.
	elem *list.Element
}

// bucketTTL retires a per-run bucket idle longer than this, one LRU tail
// entry per spend, so finished runs never accumulate in the map.
const bucketTTL = time.Hour

// maxBuckets bounds the per-run bucket bookkeeping; the least recently
// spent buckets evict first.
const maxBuckets = 1024

type step struct {
	policy  HedgePolicy
	latency func(endpoint string) time.Duration
	tel     types.Telemetry

	mu sync.Mutex
	// lru orders run IDs by their last spend, most recent at the front;
	// one expired or over-capacity tail entry retires per spend.
	lru     list.List
	buckets map[string]*bucket
	now     func() time.Time
}

// New returns the hedge step as model middleware. The step is inert when
// the target supplier offers no endpoint other than the one in flight.
func New(p HedgePolicy, opts ...Option) types.ModelMiddleware {
	return newStep(p, opts...).middleware
}

func newStep(p HedgePolicy, opts ...Option) *step {
	if p.Budget <= 0 {
		p.Budget = DefaultBudget
	}
	if p.MaxExtra <= 0 || p.MaxExtra > 1 {
		p.MaxExtra = 1
	}
	s := &step{policy: p, buckets: make(map[string]*bucket), now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *step) middleware(next types.ModelFunc) types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			if s.policy.Disabled {
				forward(next(ctx, req), yield)
				return
			}
			if info, ok := types.RunInfoFrom(ctx); !ok || info.RunID == "" {
				forward(next(ctx, req), yield)
				return
			}
			if sink := sinkFrom(ctx); sink != nil {
				sink.Record(1, "")
			}
			var targets []types.Model
			if s.policy.Targets != nil {
				targets = s.policy.Targets()
			}
			primary, ok := s.primaryModel(targets)
			if !ok {
				forward(next(ctx, req), yield)
				return
			}
			inflight := primary.Profile()
			if reason, ok := ineligible(req, inflight); ok {
				s.refuse(ctx, reason)
				forward(next(ctx, req), yield)
				return
			}
			if len(s.targets(targets, inflight.Name)) == 0 {
				forward(next(ctx, req), yield)
				return
			}
			if !s.ready(ctx) {
				s.count(ctx, MetricBudgetExhausted)
				forward(next(ctx, req), yield)
				return
			}
			s.run(ctx, req, next, primary, yield)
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

// primaryModel selects the in-flight endpoint: when the policy carries a
// full candidate view its first entry is the primary, otherwise the
// closed-only target view's first entry stands in.
func (s *step) primaryModel(targets []types.Model) (types.Model, bool) {
	if s.policy.Candidates != nil {
		if candidates := s.policy.Candidates(); len(candidates) > 0 {
			return candidates[0], true
		}
	}
	if len(targets) > 0 {
		return targets[0], true
	}
	return nil, false
}

// fireTargets filters the live target view for the secondary attempt: never
// the in-flight endpoint and never a profile the hedge refuses. Each refused
// profile increments gohan.hedge.refused.
func (s *step) fireTargets(ctx context.Context, req types.ModelRequest, candidates []types.Model, inflight string) []types.Model {
	limit := s.policy.MaxExtra
	if limit <= 0 {
		limit = 1
	}
	var out []types.Model
	for _, m := range candidates {
		if m.Profile().Name == inflight {
			continue
		}
		if reason, refused := ineligible(req, m.Profile()); refused {
			s.refuse(ctx, reason)
			continue
		}
		out = append(out, m)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// ready refills the run's bucket by the resolved rate, capped at one, and
// reports whether a hedge token is available without taking it. The
// middleware forwards calls without a run ID before reaching ready, so info
// always carries the bucket key.
func (s *step) ready(ctx context.Context) bool {
	info, _ := types.RunInfoFrom(ctx)
	rate := s.policy.Budget
	if s.policy.BudgetByTag != nil {
		rate = s.policy.BudgetByTag(info.CostTags)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	b := s.buckets[info.RunID]
	if b == nil {
		b = &bucket{tokens: 1, last: now}
		b.elem = s.lru.PushFront(info.RunID)
		s.buckets[info.RunID] = b
	} else {
		s.lru.MoveToFront(b.elem)
		if now.Sub(b.last) > bucketTTL {
			b.tokens = 1
		}
	}
	b.last = now
	// One LRU tail entry retires per call: the expired tail, or the
	// least recently spent entry when this call's insert passed the cap.
	if e := s.lru.Back(); e != nil {
		id := e.Value.(string)
		if len(s.buckets) > maxBuckets || now.Sub(s.buckets[id].last) > bucketTTL {
			delete(s.buckets, id)
			s.lru.Remove(e)
		}
	}
	if rate <= 0 {
		return false
	}
	if b.tokens < 1 {
		b.tokens += rate
	}
	if b.tokens > 1 {
		b.tokens = 1
	}
	return b.tokens >= 1
}

// debit consumes the ready token when the hedge timer fires and a secondary
// starts. It never refills: another call may have spent the token since the
// entry check.
func (s *step) debit(ctx context.Context) bool {
	info, _ := types.RunInfoFrom(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.buckets[info.RunID]
	if b == nil || b.tokens < 1 {
		return false
	}
	b.tokens -= 1
	return true
}

func (s *step) refuse(ctx context.Context, reason string) {
	s.count(ctx, MetricRefused, types.Attr{Key: "reason", Value: reason}, types.Attr{Key: "class", Value: "permanent"})
}

func (s *step) count(ctx context.Context, name string, attrs ...types.Attr) {
	tel := s.tel
	if tel == nil {
		tel = types.TelemetryFrom(ctx)
	}
	if tel == nil {
		return
	}
	tel.Count(ctx, name, 1, attrs...)
}

type item struct {
	chunk types.ModelChunk
	err   error
}

// attempt is one in-flight model attempt: the profile serving it, its
// cancel, its pump channel, the pre-body items held until the winner is
// known, whether its final usage already left through a yield, the last
// usage it reported, and the drain-join channel a started drain goroutine closes.
type attempt struct {
	profile   types.ModelProfile
	cancel    context.CancelFunc
	ch        chan item
	pending   []item
	usage     *types.Usage
	usageSent bool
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
	yield func(types.ModelChunk, error) bool,
) {
	sink := sinkFrom(ctx)
	if sink != nil {
		sink.Record(1, "")
	}

	outer, _ := chains.AttemptFrom(ctx)
	inner := chains.NewAttempt()
	inner.Serve(primary.Profile())
	primaryCtx, secondaryCtx := route.HedgeBranches(ctx)
	pctx, pcancel := context.WithCancel(primaryCtx)
	pctx = chains.WithAttempt(pctx, inner)
	p := &attempt{
		profile: primary.Profile(),
		cancel:  pcancel,
		ch:      make(chan item, 8),
	}
	go stream(next(pctx, req), p.ch)

	timer := time.NewTimer(s.resolveAfter(p.profile.Name))
	var (
		sec      *attempt
		secInner *chains.Attempt
		winner   *attempt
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
		if !inner.Metered() && !p.usageSent {
			name, price := p.profile.Name, p.profile.Pricing
			if prof, ok := inner.Served(); ok {
				name, price = prof.Name, prof.Pricing
			}
			s.charge(ctx, req, p.usage, price, name)
		}
		if sec != nil && !secInner.Metered() && !sec.usageSent {
			name, price := sec.profile.Name, sec.profile.Pricing
			if prof, ok := secInner.Served(); ok {
				name, price = prof.Name, prof.Pricing
			}
			s.charge(ctx, req, sec.usage, price, name)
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

	// decide makes w the winner: the winner's actually served endpoint —
	// for either branch, the endpoint its attempt last served — reaches
	// the outer record, the loser is cancelled and joined, the held
	// pre-body items are forwarded, then the body item and the rest of
	// the winner's stream — until it ends, an error arrives, or the
	// consumer stops. The caller's cancellation takes precedence over every held
	// or buffered item: between the held items, before the winner's body,
	// and on each later item — such a call yields the caller's cause as
	// its only terminal result, and a consumer stop forwards nothing and
	// yields no error.
	decide := func(w *attempt, first item) {
		winner = w
		if w == p {
			if prof, ok := inner.Served(); ok {
				p.profile = prof
			}
		} else if prof, ok := secInner.Served(); ok {
			w.profile = prof
		}
		if outer != nil {
			outer.Serve(w.profile)
		}
		if w != p {
			s.count(ctx, MetricWon, types.Attr{Key: "target", Value: w.profile.Name})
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
		if ctx.Err() != nil {
			yield(types.ModelChunk{}, context.Cause(ctx))
			return
		}
		for _, it := range w.pending {
			if ctx.Err() != nil {
				yield(types.ModelChunk{}, context.Cause(ctx))
				return
			}
			if it.chunk.Usage != nil {
				w.usageSent = true
			}
			if !yield(it.chunk, it.err) {
				return
			}
		}
		if ctx.Err() != nil {
			yield(types.ModelChunk{}, context.Cause(ctx))
			return
		}
		if first.chunk.Usage != nil {
			w.usageSent = true
		}
		if !yield(first.chunk, first.err) {
			return
		}
		for it := range w.ch {
			w.observe(it)
			if ctx.Err() != nil {
				yield(types.ModelChunk{}, context.Cause(ctx))
				return
			}
			if it.err != nil {
				if it.chunk.Usage != nil {
					w.usageSent = true
				}
				yield(it.chunk, it.err)
				return
			}
			if it.chunk.Usage != nil {
				w.usageSent = true
			}
			if !yield(it.chunk, nil) {
				return
			}
		}
		if ctx.Err() != nil {
			yield(types.ModelChunk{}, context.Cause(ctx))
		}
	}

	pc := p.ch
	var sc chan item
	timerC := timer.C
	for {
		// Both attempts ended without a body chunk: nothing won, so the
		// held items surface and a clean secondary error follows. A call
		// cancelled before or between the held items yields the caller's
		// cause instead of the remaining items and any secondary error —
		// the deferred cleanup still drains and charges both attempts —
		// and a consumer stop ends the forwarding before any secondary
		// error.
		if pc == nil && (sec == nil || sc == nil) {
			if ctx.Err() != nil {
				yield(types.ModelChunk{}, context.Cause(ctx))
				return
			}
			if len(p.pending) > 0 {
				if outer != nil {
					if prof, ok := inner.Served(); ok {
						outer.Serve(prof)
					}
				}
			}
			for _, it := range p.pending {
				if ctx.Err() != nil {
					yield(types.ModelChunk{}, context.Cause(ctx))
					return
				}
				if it.chunk.Usage != nil {
					p.usageSent = true
				}
				if !yield(it.chunk, it.err) {
					return
				}
			}
			if sec != nil && len(sec.pending) > 0 {
				if last := sec.pending[len(sec.pending)-1]; last.err != nil && len(p.pending) == 0 {
					if ctx.Err() == nil {
						yield(types.ModelChunk{}, last.err)
						return
					}
				}
			}
			if ctx.Err() != nil {
				yield(types.ModelChunk{}, context.Cause(ctx))
			}
			return
		}
		select {
		case <-ctx.Done():
			yield(types.ModelChunk{}, context.Cause(ctx))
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
				// The live target read re-checks the router's view at fire
				// time: the endpoint the fallback retargeted the primary
				// to is never hedged again, and a target whose breaker
				// left the closed state drops out.
				var live []types.Model
				if s.policy.Targets != nil {
					live = s.policy.Targets()
				}
				liveName := primary.Profile().Name
				if prof, ok := inner.Served(); ok {
					liveName = prof.Name
				}
				fire := s.fireTargets(ctx, req, live, liveName)
				if len(fire) > 0 {
					if !s.debit(ctx) {
						s.count(ctx, MetricBudgetExhausted)
					} else {
						sctx, scancel := context.WithCancel(secondaryCtx)
						secInner = chains.NewAttempt()
						secInner.Serve(fire[0].Profile())
						sctx = chains.WithAttempt(sctx, secInner)
						sctx = route.WithTarget(sctx, fire[0].Profile().Name)
						sec = &attempt{
							profile: fire[0].Profile(),
							cancel:  scancel,
							ch:      make(chan item, 8),
						}
						go stream(next(sctx, req), sec.ch)
						sc = sec.ch
						s.count(ctx, MetricFired, types.Attr{Key: "target", Value: fire[0].Profile().Name})
						if sink != nil {
							sink.Record(2, "")
						}
					}
				}
			}
			timerC = nil
		}
	}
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

func (s *step) resolveAfter(primary string) time.Duration {
	if s.policy.After > 0 {
		return s.policy.After
	}
	if s.latency != nil {
		if d := s.latency(primary); d > 0 {
			if d < DefaultAfterFloor {
				return DefaultAfterFloor
			}
			return d
		}
	}
	return DefaultAfterFloor
}

// charge prices one loser's last reported usage at its served endpoint's
// pricing under the same request-aware cache folding the limit step
// settles with, records the run cost, and reports the settlement to the
// context's usage recorder; without a ledger in the call context or
// without reported usage it does nothing.
func (s *step) charge(ctx context.Context, req types.ModelRequest, usage *types.Usage, p types.Pricing, profile string) {
	st, ok := chains.LimitsStateFrom(ctx)
	if !ok || usage == nil {
		return
	}
	st.SettleUsage(ctx, profile, chains.ApplyCacheUsage(*usage, req), p, true)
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
