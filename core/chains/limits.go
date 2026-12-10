package chains

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

const metricCostPerRun = "gohan.cost.per_run"

// LimitsState accumulates what one run's limit steps spend and warn. A
// run keeps one state across every call its chains make; the tree
// accounting projects the root's Done.Cost from it.
type LimitsState struct {
	mu           sync.Mutex
	cost         float64
	tokens       int64
	inputTokens  int64
	audioSeconds float64
	start        time.Time
	turns        int
	toolUses     int
	warned       map[string]bool
	warnings     []types.LimitWarning
	tree         *treeSpend
	// tokenHub carries the token total a resumed branch shares with its
	// caller's tree; the branch's cost stays its own.
	tokenHub *treeSpend
	subtree  *subtreeSpend
	tel      types.Telemetry

	// branched marks a ledger Branch handed out: its row records its
	// lineage total, while a root ledger records the tree total.
	branched bool

	// inheritedWall is the parent's remaining wall clock a sub-flow
	// branch runs under; zero keeps the branch on its configured limit.
	inheritedWall  time.Duration
	sandboxSeconds float64
	sandboxTree    *treeSpend

	recorded    float64
	hasRecorded bool
}

// LedgerOption adjusts the ledger constructors.
type LedgerOption func(*LimitsState)

// WithCostTelemetry attaches the sink the ledger records gohan.cost.per_run
// on. Without it the ledger emits nothing.
func WithCostTelemetry(tel types.Telemetry) LedgerOption {
	return func(s *LimitsState) { s.tel = tel }
}

// treeSpend is the cost and token total the whole run tree charged; the
// tree's MaxCost and MaxTotalTokens are limits on one shared total, so
// they live apart from the per-run states that add to it.
type treeSpend struct {
	mu     sync.Mutex
	cost   float64
	tokens int64
}

func (t *treeSpend) add(v float64) {
	t.mu.Lock()
	t.cost += v
	t.mu.Unlock()
}

// addBoth moves one charge's cost and tokens under one lock, so no
// reader of the pair sees half a charge.
func (t *treeSpend) addBoth(cost float64, tokens int64) {
	t.mu.Lock()
	t.cost += cost
	t.tokens += tokens
	t.mu.Unlock()
}

func (t *treeSpend) get() float64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cost
}

// getBoth reads the cost and token pair under one lock for the same
// reason.
func (t *treeSpend) getBoth() (float64, int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cost, t.tokens
}

func (t *treeSpend) addTokens(n int64) {
	t.mu.Lock()
	t.tokens += n
	t.mu.Unlock()
}

func (t *treeSpend) getTokens() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.tokens
}

// subtreeSpend is one ledger branch's own spend plus the spend its
// descendant branches charged. The shared tree total mixes every
// concurrent branch, so attribution reads the branch lineage instead.
// seedTokens holds the tokens a resumed branch's row already records:
// every ancestor's row carries that history too, so a kid contributes to
// a parent's token rows only the spend charged after the resume. Cost
// keeps the plain lineage sum the run rows always reported.
type subtreeSpend struct {
	mu         sync.Mutex
	own        float64
	tokens     int64
	seedTokens int64
	kids       []*subtreeSpend
}

func (n *subtreeSpend) addBoth(cost float64, tokens int64) {
	n.mu.Lock()
	n.own += cost
	n.tokens += tokens
	n.mu.Unlock()
}

// restoredTokens reports the token seed the branch resumed with. The seed
// is set before adoption publishes the node and never changes after.
func (n *subtreeSpend) restoredTokens() int64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.seedTokens
}

func (n *subtreeSpend) adopt(kid *subtreeSpend) {
	n.mu.Lock()
	n.kids = append(n.kids, kid)
	n.mu.Unlock()
}

func (n *subtreeSpend) total() float64 {
	n.mu.Lock()
	own, kids := n.own, n.kids
	n.mu.Unlock()
	total := own
	for _, kid := range kids {
		total += kid.total()
	}
	return total
}

func (n *subtreeSpend) totalTokens() int64 {
	n.mu.Lock()
	tokens, seed, kids := n.tokens, n.seedTokens, n.kids
	n.mu.Unlock()
	total := tokens + seed
	for _, kid := range kids {
		total += kid.totalTokens() - kid.restoredTokens()
	}
	return total
}

// Branch returns a state that charges the same tree budget as s: every
// descendant's spend accumulates into one shared total, and the cost
// checks on a branch see that total against the hub's MaxCost. Branching
// runs under the parent's lock, so two goroutines starting runs under one
// tree share one tree spend, never two. The lineage node starts from the
// spend the parent already charged, so subtree attribution keeps it.
func (s *LimitsState) Branch() *LimitsState {
	s.mu.Lock()
	t := s.tree
	if t == nil {
		t = &treeSpend{cost: s.cost, tokens: s.tokens}
		s.tree = t
	}
	sb := s.sandboxTree
	if sb == nil {
		sb = &treeSpend{cost: s.sandboxSeconds}
		s.sandboxTree = sb
	}
	node := s.subtree
	if node == nil {
		node = &subtreeSpend{own: s.cost, tokens: s.tokens}
		s.subtree = node
	}
	hub := s.tokenHub
	s.mu.Unlock()
	b := &LimitsState{tree: t, tokenHub: hub, sandboxTree: sb, subtree: &subtreeSpend{}, branched: true}
	node.adopt(b.subtree)
	return b
}

// BranchInherited branches like Branch and additionally caps the branch's
// wall clock at wall, measured from start: a sub-flow must never run
// longer than the budget its caller still holds.
func (s *LimitsState) BranchInherited(wall time.Duration, start time.Time) *LimitsState {
	b := s.Branch()
	b.inheritedWall = wall
	b.start = start
	return b
}

// InheritWall caps the ledger's wall clock at wall, measured from start,
// in place: a resumed drive keeps its counters and its tree instead of
// moving onto a fresh branch that would drop the accrued tally.
func (s *LimitsState) InheritWall(wall time.Duration, start time.Time) {
	s.mu.Lock()
	s.inheritedWall = wall
	s.start = start
	s.mu.Unlock()
}

// ResumeBranch branches s for a run resuming attached to the caller's
// tree. Tokens share the caller's tree total, so the branch's admission
// and settlement see the upstream spend and its own charges reach the
// caller once. Cost stays the branch's own: the resumed run settles
// against its recorded spend, not the caller's tree cost. Its lineage
// starts at the spend the run's row records, and the seed enters no
// tree: the caller's total already carries it. The recorded tokens sit
// in the lineage seed, so an ancestor's token rows add only the spend a
// descendant charged after its resume.
func (s *LimitsState) ResumeBranch(cost float64, tokens int64) *LimitsState {
	s.mu.Lock()
	hub := s.tokenHub
	if hub == nil {
		hub = s.tree
		if hub == nil {
			hub = &treeSpend{cost: s.cost, tokens: s.tokens}
			s.tree = hub
		}
	}
	node := s.subtree
	if node == nil {
		node = &subtreeSpend{own: s.cost, tokens: s.tokens}
		s.subtree = node
	}
	s.mu.Unlock()
	b := &LimitsState{
		cost:     cost,
		tokens:   tokens,
		tokenHub: hub,
		subtree:  &subtreeSpend{own: cost, seedTokens: tokens},
		branched: true,
	}
	node.adopt(b.subtree)
	return b
}

// wallClockLimit is the effective limit a call runs under: the configured
// MaxWallClock clamped to the branch's inherited budget when one exists.
func (s *LimitsState) wallClockLimit(l types.RunLimits) time.Duration {
	if s.inheritedWall > 0 {
		return min(l.MaxWallClock, s.inheritedWall)
	}
	return l.MaxWallClock
}

// TreeCost reports the spend the whole run tree charged so far.
func (s *LimitsState) TreeCost() float64 {
	s.mu.Lock()
	t := s.tree
	cost := s.cost
	s.mu.Unlock()
	if t != nil {
		return t.get()
	}
	return cost
}

// TreeTokens reports the tokens the whole run tree charged so far.
func (s *LimitsState) TreeTokens() int64 {
	s.mu.Lock()
	hub, t, tokens := s.tokenHub, s.tree, s.tokens
	s.mu.Unlock()
	if hub != nil {
		return hub.getTokens()
	}
	if t != nil {
		return t.getTokens()
	}
	return tokens
}

// treeTotals reads the tree's cost and token pair under one lock so a
// concurrent branch's charge cannot split it between the checks.
func (s *LimitsState) treeTotals() (float64, int64) {
	s.mu.Lock()
	t, hub, cost, tokens := s.tree, s.tokenHub, s.cost, s.tokens
	s.mu.Unlock()
	if hub != nil {
		c := cost
		if t != nil {
			c = t.get()
		}
		return c, hub.getTokens()
	}
	if t != nil {
		return t.getBoth()
	}
	return cost, tokens
}

// SubtreeCost reports the cost this branch charged plus the cost its
// descendant branches charged. Unlike TreeCost it carries no concurrent
// sibling's spend: budgets read the shared tree, attribution reads the
// branch lineage.
func (s *LimitsState) SubtreeCost() float64 {
	s.mu.Lock()
	node := s.subtree
	cost := s.cost
	s.mu.Unlock()
	if node == nil {
		return cost
	}
	return node.total()
}

// SubtreeTokens reports the tokens this branch charged plus the tokens
// its descendant branches charged. Unlike TreeTokens it carries no
// concurrent sibling's spend: budgets read the shared tree, attribution
// reads the branch lineage.
func (s *LimitsState) SubtreeTokens() int64 {
	s.mu.Lock()
	node := s.subtree
	tokens := s.tokens
	s.mu.Unlock()
	if node == nil {
		return tokens
	}
	return node.totalTokens()
}

// RowTokens reports the token total a run row records for this ledger: a
// root ledger records the tree total, a branch records its own lineage.
func (s *LimitsState) RowTokens() int64 {
	s.mu.Lock()
	node, branched := s.subtree, s.branched
	t := s.tree
	own := s.tokens
	s.mu.Unlock()
	if branched && node != nil {
		return node.totalTokens()
	}
	if t != nil {
		return t.getTokens()
	}
	return own
}

// NewLimitsState returns the accumulator one run shares across its
// chain steps.
func NewLimitsState(opts ...LedgerOption) *LimitsState {
	s := &LimitsState{}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// NewLimitsStateSeeded returns an accumulator whose cost starts at seed,
// the spend the persisted run record already reports. The counters nothing
// seeds start at zero.
func NewLimitsStateSeeded(seed float64, opts ...LedgerOption) *LimitsState {
	s := &LimitsState{cost: seed}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// WithSeedTokens starts the token counters at n, the spent total the
// persisted run record already reports.
func WithSeedTokens(n int64) LedgerOption {
	return func(s *LimitsState) { s.tokens = n }
}

// Cost reports the cost charged so far.
func (s *LimitsState) Cost() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cost
}

// Tokens reports the tokens charged so far.
func (s *LimitsState) Tokens() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokens
}

// InputTokens reports the input tokens charged so far.
func (s *LimitsState) InputTokens() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inputTokens
}

// Warnings reports the LimitWarning values the limit steps emitted.
func (s *LimitsState) Warnings() []types.LimitWarning {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]types.LimitWarning(nil), s.warnings...)
}

// RestoreWarnings re-marks the warnings an earlier drive of the same run
// emitted, so a resumed ledger neither re-emits them nor drops them from
// its record. Warnings another run emitted never restore.
func (s *LimitsState) RestoreWarnings(ws []types.LimitWarning) {
	if len(ws) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range ws {
		if s.warned[w.Limit] {
			continue
		}
		if s.warned == nil {
			s.warned = make(map[string]bool)
		}
		s.warned[w.Limit] = true
		s.warnings = append(s.warnings, w)
	}
}

// AccountingSnapshot is a copy of one ledger's counters, free of its lock
// and of the tree pointer: exactly what resume stores.
type AccountingSnapshot struct {
	Cost         float64
	Tokens       int64
	InputTokens  int64
	AudioSeconds float64
	Start        time.Time
	Turns        int
	ToolUses     int
	Warnings     []types.LimitWarning
	TreeCost     float64
	TreeTokens   int64
}

// Snapshot reports the ledger's counters without mutating them.
func (s *LimitsState) Snapshot() AccountingSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := AccountingSnapshot{
		Cost:         s.cost,
		Tokens:       s.tokens,
		InputTokens:  s.inputTokens,
		AudioSeconds: s.audioSeconds,
		Start:        s.start,
		Turns:        s.turns,
		ToolUses:     s.toolUses,
		Warnings:     append([]types.LimitWarning(nil), s.warnings...),
	}
	snap.TreeCost, snap.TreeTokens = s.cost, s.tokens
	if s.tree != nil {
		snap.TreeCost = s.tree.get()
	}
	if s.tokenHub != nil {
		snap.TreeTokens = s.tokenHub.getTokens()
	} else if s.tree != nil {
		snap.TreeTokens = s.tree.getTokens()
	}
	return snap
}

// UsageCost prices one usage record under the ledger's rule: tokens at
// their per-token prices, cache writes at CacheWrite or at CachedInput
// when the pricing socializes them, sandbox seconds at SandboxSecond,
// audio seconds at AudioSecond and provider-executed calls at
// ProviderCall[name]. The limit steps and the judge accounting share it.
func UsageCost(u types.Usage, p types.Pricing) float64 {
	writePrice := p.CacheWrite
	if p.SocializeCacheWrites {
		writePrice = p.CachedInput
	}
	spent := float64(u.InputTokens)*p.Input +
		float64(u.CachedInputTokens)*p.CachedInput +
		float64(u.CacheWriteTokens)*writePrice +
		float64(u.OutputTokens)*p.Output +
		u.SandboxSeconds*p.SandboxSecond +
		u.AudioSeconds*p.AudioSecond
	for name, n := range u.ProviderToolCalls {
		spent += float64(n) * p.ProviderCall[name]
	}
	return spent
}

// usageTokens counts the tokens one usage record reports: input, cached
// input, cache writes and output.
func usageTokens(u types.Usage) int64 {
	return int64(u.InputTokens) + int64(u.CachedInputTokens) + int64(u.CacheWriteTokens) + int64(u.OutputTokens)
}

// charge prices one usage record and adds it to the run's cost. Cache
// writes price at CacheWrite, or at CachedInput when the profile
// socializes them.
func (s *LimitsState) charge(u types.Usage, p types.Pricing) float64 {
	spent := UsageCost(u, p)
	tokens := usageTokens(u)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cost += spent
	s.tokens += tokens
	s.inputTokens += int64(u.InputTokens)
	s.audioSeconds += u.AudioSeconds
	if s.tree != nil {
		s.tree.addBoth(spent, tokens)
	}
	if s.tokenHub != nil {
		s.tokenHub.addTokens(tokens)
	}
	if s.subtree != nil {
		s.subtree.addBoth(spent, tokens)
	}
	return s.cost
}

// recordCost reports the run's cumulative cost on the telemetry the ledger
// carries, labeled by the run's flow. The emission carries no cost tag
// values and no identity labels. Repeat calls at an unchanged cumulative
// cost emit nothing, so a charge site and the composing path can both
// record without duplicating the metric.
func (s *LimitsState) recordCost(ctx context.Context) {
	s.mu.Lock()
	if s.tel == nil || (s.hasRecorded && s.recorded == s.cost) {
		s.mu.Unlock()
		return
	}
	s.recorded = s.cost
	s.hasRecorded = true
	cost := s.cost
	s.mu.Unlock()
	flow := ""
	attrs := []types.Attr{}
	if ri, ok := types.RunInfoFrom(ctx); ok {
		flow = ri.Flow
		if ri.ReleaseID != "" {
			attrs = append(attrs, types.String(types.KeyRelease, ri.ReleaseID))
		}
		if ri.Variant != "" {
			attrs = append(attrs, types.String(types.KeyVariant, ri.Variant))
		}
	}
	attrs = append(attrs, types.String(types.KeyFlow, flow))
	s.tel.Record(ctx, metricCostPerRun, cost, attrs...)
}

// RecordCost reports the run's cumulative cost on the ledger's telemetry.
// Charging steps that run outside this package call it after they spend.
func (s *LimitsState) RecordCost(ctx context.Context) {
	s.recordCost(ctx)
}

func (s *LimitsState) warn(w types.LimitWarning) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.warned[w.Limit] {
		return false
	}
	if s.warned == nil {
		s.warned = make(map[string]bool)
	}
	s.warned[w.Limit] = true
	s.warnings = append(s.warnings, w)
	return true
}

// afterCharge applies the post-spend checks: the soft-ratio warning once
// per limit, then the hard abort on the shared tree total. Both limits
// warn even when both overrun; the cost abort keeps priority. Fresh
// warnings reach the context's sink outside the ledger lock.
func (s *LimitsState) afterCharge(ctx context.Context, l types.RunLimits) error {
	var (
		fresh []types.LimitWarning
		abort error
	)
	if l.MaxCost > 0 || l.MaxTotalTokens > 0 {
		cost, total := s.treeTotals()
		if l.MaxCost > 0 {
			if l.SoftRatio > 0 && cost >= l.MaxCost*l.SoftRatio {
				w := types.LimitWarning{Limit: "MaxCost", Ratio: cost / l.MaxCost}
				if s.warn(w) {
					fresh = append(fresh, w)
				}
			}
			if cost > l.MaxCost {
				abort = &types.LimitExceededError{Limit: "MaxCost", Value: cost}
			}
		}
		if l.MaxTotalTokens > 0 {
			ratio := float64(total) / float64(l.MaxTotalTokens)
			if l.SoftRatio > 0 && ratio >= l.SoftRatio {
				w := types.LimitWarning{Limit: "MaxTotalTokens", Ratio: ratio}
				if s.warn(w) {
					fresh = append(fresh, w)
				}
			}
			if abort == nil && total > int64(l.MaxTotalTokens) {
				abort = &types.LimitExceededError{Limit: "MaxTotalTokens", Value: float64(total)}
			}
		}
	}
	if sink, ok := types.SinkFrom(ctx); ok {
		for _, w := range fresh {
			sink.Emit(ctx, w)
		}
	}
	return abort
}

// ChargeSandboxSeconds adds one ExecResult's wall seconds to the run
// tree's sandbox ledger, the spend MaxSandboxSeconds bounds.
func (s *LimitsState) ChargeSandboxSeconds(seconds float64) {
	s.mu.Lock()
	s.sandboxSeconds += seconds
	sandbox := s.sandboxTree
	s.mu.Unlock()
	if sandbox != nil {
		sandbox.add(seconds)
	}
}

// TreeSandboxSeconds reports the seconds the whole run tree spent in
// sandboxes so far.
func (s *LimitsState) TreeSandboxSeconds() float64 {
	s.mu.Lock()
	t := s.sandboxTree
	own := s.sandboxSeconds
	s.mu.Unlock()
	if t != nil {
		return t.get()
	}
	return own
}

// sandboxSpend reports the tree's sandbox seconds when MaxSandboxSeconds
// is set and the cumulative spend passed it. A zero limit stays unbounded.
func (s *LimitsState) sandboxSpend(l types.RunLimits) (float64, bool) {
	if l.MaxSandboxSeconds <= 0 {
		return 0, false
	}
	if t := s.sandboxTree; t != nil {
		spend := t.get()
		return spend, spend > l.MaxSandboxSeconds
	}
	return s.sandboxSeconds, s.sandboxSeconds > l.MaxSandboxSeconds
}

// Charge prices one usage record and adds it to the run's cost, with the
// cache-write pricing rules the limit steps charge under, and reports
// the new total.
func (s *LimitsState) Charge(u types.Usage, p types.Pricing) float64 {
	return s.charge(u, p)
}

// ApplyCacheUsage folds the assembly cache's outcome mark into a usage
// record: a hit reports the served prefix as CachedInputTokens, a
// repopulating miss as CacheWriteTokens. Each fills its category only
// when the provider reported no cache category at all: the provider's
// own detail is authoritative, and a reported cached read or cache write
// already accounts for the same prefix. Otherwise the mark adds on top
// of the reported counts. An unmarked request changes nothing.
func ApplyCacheUsage(u types.Usage, req types.ModelRequest) types.Usage {
	o, ok := OutcomeOf(req)
	if !ok || o.Tokens <= 0 {
		return u
	}
	if o.Hit {
		if u.CachedInputTokens == 0 && u.CacheWriteTokens == 0 {
			u.CachedInputTokens = o.Tokens
		}
		return u
	}
	if u.CacheWriteTokens == 0 && u.CachedInputTokens == 0 {
		u.CacheWriteTokens = o.Tokens
	}
	return u
}

// ChargeModelCall records one model turn and returns the wall clock the call
// has left. Turns are budgeting counters, not refusals: passing MaxTurns
// only records itself, and the driver ends the run with Done(StopLimit) at
// its effect boundary. Only a hard cost or token overrun, or an expired
// wall clock, aborts before the call.
func (s *LimitsState) ChargeModelCall(l types.RunLimits, now time.Time) (time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.start.IsZero() {
		s.start = now
	}
	if l.MaxCost > 0 {
		cost := s.cost
		if s.tree != nil {
			cost = s.tree.get()
		}
		if cost > l.MaxCost {
			return 0, &types.LimitExceededError{Limit: "MaxCost", Value: cost}
		}
	}
	if l.MaxTotalTokens > 0 {
		total := s.tokens
		if s.tokenHub != nil {
			total = s.tokenHub.getTokens()
		} else if s.tree != nil {
			total = s.tree.getTokens()
		}
		if total > int64(l.MaxTotalTokens) {
			return 0, &types.LimitExceededError{Limit: "MaxTotalTokens", Value: float64(total)}
		}
	}
	if spend, over := s.sandboxSpend(l); over {
		return 0, &types.LimitExceededError{Limit: "MaxSandboxSeconds", Value: spend}
	}
	if l.MaxTurns > 0 {
		s.turns++
	}
	remaining := s.wallClockLimit(l) - now.Sub(s.start)
	if remaining <= 0 {
		return 0, &types.LimitExceededError{Limit: "MaxWallClock", Value: now.Sub(s.start).Seconds()}
	}
	return remaining, nil
}

// AfterCharge applies the post-spend checks: the soft-ratio warning once
// per limit, then the hard abort on the shared tree total.
func (s *LimitsState) AfterCharge(l types.RunLimits) error {
	return s.afterCharge(context.Background(), l)
}

// AfterChargeWithContext applies the same checks and emits each fresh
// warning on the sink the context carries.
func (s *LimitsState) AfterChargeWithContext(ctx context.Context, l types.RunLimits) error {
	return s.afterCharge(ctx, l)
}

// ChargeToolCall records one tool call against the tool total and returns
// the wall clock the call has left. Tool calls are budgeting counters, not
// refusals: passing MaxToolCalls only records itself, and ending the run on
// MaxToolCalls belongs to the driver. A call that arrives past its wall
// clock is refused with MaxWallClock; past that check, a tree already over
// its sandbox-seconds budget is refused with MaxSandboxSeconds.
func (s *LimitsState) ChargeToolCall(l types.RunLimits, now time.Time) (time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.start.IsZero() {
		s.start = now
	}
	if l.MaxToolCalls > 0 {
		s.toolUses++
	}
	remaining := s.wallClockLimit(l) - now.Sub(s.start)
	if remaining <= 0 {
		return 0, &types.LimitExceededError{Limit: "MaxWallClock", Value: now.Sub(s.start).Seconds()}
	}
	if spend, over := s.sandboxSpend(l); over {
		return 0, &types.LimitExceededError{Limit: "MaxSandboxSeconds", Value: spend}
	}
	return remaining, nil
}

// WallClockLeft reports the wall clock the run has left without charging
// anything; a call that arrives already past its wall clock or past the
// tree's sandbox-seconds budget is refused.
func (s *LimitsState) WallClockLeft(l types.RunLimits, now time.Time) (time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.start.IsZero() {
		s.start = now
	}
	if spend, over := s.sandboxSpend(l); over {
		return 0, &types.LimitExceededError{Limit: "MaxSandboxSeconds", Value: spend}
	}
	remaining := s.wallClockLimit(l) - now.Sub(s.start)
	if remaining <= 0 {
		return 0, &types.LimitExceededError{Limit: "MaxWallClock", Value: now.Sub(s.start).Seconds()}
	}
	return remaining, nil
}

// ReplayReservation hands one already-admitted call identity a prepaid
// slot without touching the tool total. Core reserves it only for a call
// id a previous drive of the same run admitted, so a replayed call spends
// no budget twice and the cumulative charge stays exact.
func (s *LimitsState) ReplayReservation(ctx context.Context, n int) context.Context {
	return context.WithValue(ctx, batchKey{}, &batchReservation{remaining: n})
}

type batchReservation struct {
	mu        sync.Mutex
	used      int
	remaining int
}

type batchKey struct{}

// ConsumeReservation reports whether ctx carries a batch reservation with a
// slot left, and spends one if it does. A reserved call charges nothing: the
// batch paid for its slots up front.
func (s *LimitsState) ConsumeReservation(ctx context.Context) bool {
	r, ok := ctx.Value(batchKey{}).(*batchReservation)
	if !ok || r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.remaining <= 0 {
		return false
	}
	r.remaining--
	r.used++
	return true
}

// ReserveBatch charges a whole batch against the tool total before any call
// executes. The returned context carries the reservation, so every call the
// batch runs consumes a paid slot instead of charging again; denied and
// suspended calls keep their slots charged. When the batch is refused with
// types.ErrBatchOverrun, the caller invokes the refund and the refusal
// spends nothing.
func (s *LimitsState) ReserveBatch(ctx context.Context, l types.RunLimits, n int) (context.Context, func(), error) {
	s.mu.Lock()
	if l.MaxToolCalls > 0 && n > l.MaxToolCalls-s.toolUses {
		refused := fmt.Errorf("%w: need %d, %d of %d remain", types.ErrBatchOverrun, n, l.MaxToolCalls-s.toolUses, l.MaxToolCalls)
		s.mu.Unlock()
		return ctx, func() {}, refused
	}
	s.toolUses += n
	s.mu.Unlock()
	r := &batchReservation{remaining: n}
	refund := func() {
		r.mu.Lock()
		r.used = 0
		r.remaining = 0
		r.mu.Unlock()
		s.mu.Lock()
		s.toolUses -= n
		s.mu.Unlock()
	}
	return context.WithValue(ctx, batchKey{}, r), refund, nil
}
