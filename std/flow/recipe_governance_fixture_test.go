package flow

import (
	"context"
	"errors"
	"iter"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

const (
	governanceFlow        = "triage"
	governanceInstruction = "triage instruction"
	governanceMaxTokens   = 64
)

// governancePricing is binary-exact at the documented usages, so {100, 20}
// tokens cost exactly 35 and {120, 10} cost exactly 35: every cost assert
// in the governance scenarios is an equality on exact floats.
var governancePricing = types.Pricing{Input: 0.25, Output: 0.5}

// governanceStepPricing prices every token at 1, so a settled cost of 35
// can only come from the serving profile's pricing, never the step's.
var governanceStepPricing = types.Pricing{Input: 1, Output: 1}

func governanceProfile(name string, caps types.Caps) types.ModelProfile {
	return types.ModelProfile{Name: name, Caps: caps, Pricing: governancePricing}
}

// governanceBounds starts from the test baseline and pins the four fields
// the ledger scenarios reason about.
func governanceBounds(maxCost float64, maxTotalTokens int, softRatio float64) types.RunLimits {
	b := testRunLimits
	b.MaxCost = maxCost
	b.MaxTotalTokens = maxTotalTokens
	b.MaxWallClock = time.Minute
	b.SoftRatio = softRatio
	return b
}

// governanceStack builds a stack whose flow triage runs the given profile
// under limits, with an optional flow model chain step and the caller's
// extra options.
func governanceStack(t *testing.T, profile types.ModelProfile, limits types.RunLimits, policy types.ModelMiddleware, models []types.Model, opts ...gohan.Option) *gohan.Stack {
	t.Helper()
	spec := gohan.NativeSpec{
		Request:      gohan.FlowRequest{Name: governanceFlow},
		Profile:      profile.Name,
		Instruction:  []types.Block{types.Text{Text: governanceInstruction}},
		ModelOptions: types.ModelOptions{MaxTokens: governanceMaxTokens},
	}
	if policy != nil {
		spec.ModelChain = chains.ModelChain{{Name: "policy-probe", Kind: chains.KindUser, Use: policy}}
	}
	s, err := testBuild(append([]gohan.Option{
		gohan.WithModels(models...),
		gohan.WithPrompts(chains.PromptSet{RepairInstruction: "repair the answer"}),
		gohan.WithLimits(governanceFlow, limits),
		gohan.WithNativeAgent(spec),
	}, opts...)...)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return s
}

// otherFlow registers a second flow bound to its own profile, the
// misbinding the selection scenario refuses.
func otherFlow(name, profile string) gohan.Option {
	return gohan.WithNativeAgent(gohan.NativeSpec{
		Request:     gohan.FlowRequest{Name: name},
		Profile:     profile,
		Instruction: []types.Block{types.Text{Text: name + " instruction"}},
	})
}

func deprecatedCallErr(provider string) error {
	return &types.ModelError{Class: types.ClassDeprecated, Provider: provider, Err: errors.New("model_deprecated")}
}

// deprecatedModel is a keyed model whose every call fails deprecated before
// its first chunk, the primary of the redirect scenarios.
func deprecatedModel(name, successor, key string) *keyedModel {
	m := &scriptedModel{profile: types.ModelProfile{Name: name, Successor: successor}}
	m.streams = [][]streamItem{{{err: deprecatedCallErr(name)}}}
	return &keyedModel{scriptedModel: m, key: key}
}

func usageText(text string, u types.Usage) []streamItem {
	return []streamItem{{chunk: types.ModelChunk{Kind: types.DeltaText, Delta: text, Usage: &u}}}
}

// usageModel is a constrained scripted model replaying the caller's
// usage-bearing streams.
func usageModel(name string, streams ...[]streamItem) *scriptedModel {
	m := &scriptedModel{profile: governanceProfile(name, types.Caps{Constrained: true})}
	m.streams = append([][]streamItem(nil), streams...)
	return m
}

// governanceRequest is the one-user-message request the direct RecipeCall
// scenarios send.
func governanceRequest(text string) types.ModelRequest {
	return types.ModelRequest{Messages: []types.Message{{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: text}}}}}
}

func blockText(b types.Block) (string, bool) {
	t, ok := b.(types.Text)
	return t.Text, ok
}

func systemText(req types.ModelRequest) string {
	text := ""
	for _, b := range req.System {
		if s, ok := blockText(b); ok {
			text += s
		}
	}
	return text
}

// requestText flattens the system blocks and every message block, so a
// leak assert can scan all prompt content the model received.
func requestText(req types.ModelRequest) string {
	var b strings.Builder
	for _, blk := range req.System {
		if s, ok := blockText(blk); ok {
			b.WriteString(s)
		}
	}
	for _, msg := range req.Messages {
		for _, blk := range msg.Blocks {
			if s, ok := blockText(blk); ok {
				b.WriteString(s)
			}
		}
	}
	return b.String()
}

func usageZero(u types.Usage) bool {
	return u.InputTokens == 0 && u.CachedInputTokens == 0 && u.OutputTokens == 0 && u.CacheWriteTokens == 0
}

func sameCost(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func wantModelError(t *testing.T, err error, class types.ErrorClass, provider string) {
	t.Helper()
	var me *types.ModelError
	if !errors.As(err, &me) {
		t.Fatalf("err = %T (%v), want *types.ModelError", err, err)
	}
	if me.Class != class {
		t.Fatalf("class = %d, want %d (%v)", me.Class, class, err)
	}
	if me.Provider != provider {
		t.Fatalf("provider = %q, want %q (%v)", me.Provider, provider, err)
	}
}

func wantLimitError(t *testing.T, err error, limit string, value float64) {
	t.Helper()
	var le *types.LimitExceededError
	if !errors.As(err, &le) {
		t.Fatalf("err = %T (%v), want *types.LimitExceededError", err, err)
	}
	if le.Limit != limit {
		t.Fatalf("limit = %q, want %q (%v)", le.Limit, limit, err)
	}
	if !sameCost(le.Value, value) {
		t.Fatalf("value = %v, want %v (%v)", le.Value, value, err)
	}
}

// keyedModel declares a credential identity over a scripted model, so the
// admission hook records the identity the stack derives for its attempts.
type keyedModel struct {
	*scriptedModel
	key string
}

func (m *keyedModel) ProviderKeyID() string { return m.key }

type admissionRecord struct {
	profile string
	key     string
}

// admissionProbe records every admission the stack grants, with the
// profile and the credential identity it named.
type admissionProbe struct {
	mu       sync.Mutex
	admitted []admissionRecord
}

func (p *admissionProbe) admit(profile types.ModelProfile, credentialID string, next types.ModelFunc) types.ModelFunc {
	p.mu.Lock()
	p.admitted = append(p.admitted, admissionRecord{profile: profile.Name, key: credentialID})
	p.mu.Unlock()
	return next
}

func (p *admissionProbe) snapshot() []admissionRecord {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]admissionRecord(nil), p.admitted...)
}

// entryProbe records every pass through one middleware position: the
// request, the ledger pointer the context carried, and the order.
type entryProbe struct {
	mu       sync.Mutex
	entries  int
	requests []types.ModelRequest
	ledgers  []*chains.LimitsState
}

func (p *entryProbe) middleware(next types.ModelFunc) types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		p.mu.Lock()
		p.entries++
		p.requests = append(p.requests, req)
		st, _ := chains.LimitsStateFrom(ctx)
		p.ledgers = append(p.ledgers, st)
		p.mu.Unlock()
		return next(ctx, req)
	}
}

func (p *entryProbe) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.entries
}

type spanRecord struct {
	name  string
	start []types.Attr
	end   []types.Attr
	ends  int
}

type metricRecord struct {
	name  string
	n     int64
	attrs []types.Attr
}

type valueRecord struct {
	name  string
	v     float64
	attrs []types.Attr
}

// spanRecorder is a types.Telemetry sink capturing spans, counts and
// records, safe for concurrent emission.
type spanRecorder struct {
	mu     sync.Mutex
	spans  []*spanRecord
	counts []metricRecord
	values []valueRecord
}

func (r *spanRecorder) StartSpan(ctx context.Context, name string, attrs ...types.Attr) (context.Context, func(...types.Attr)) {
	s := &spanRecord{name: name, start: append([]types.Attr(nil), attrs...)}
	r.mu.Lock()
	r.spans = append(r.spans, s)
	r.mu.Unlock()
	return ctx, func(end ...types.Attr) {
		r.mu.Lock()
		defer r.mu.Unlock()
		s.end = append(s.end, end...)
		s.ends++
	}
}

func (r *spanRecorder) Count(_ context.Context, name string, n int64, attrs ...types.Attr) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.counts = append(r.counts, metricRecord{name: name, n: n, attrs: append([]types.Attr(nil), attrs...)})
}

func (r *spanRecorder) Record(_ context.Context, name string, v float64, attrs ...types.Attr) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values = append(r.values, valueRecord{name: name, v: v, attrs: append([]types.Attr(nil), attrs...)})
}

func (r *spanRecorder) spansNamed(name string) []*spanRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*spanRecord
	for _, s := range r.spans {
		if s.name == name {
			out = append(out, s)
		}
	}
	return out
}

func (r *spanRecorder) countsNamed(name string) []metricRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []metricRecord
	for _, c := range r.counts {
		if c.name == name {
			out = append(out, c)
		}
	}
	return out
}

func (r *spanRecorder) allAttrs() []types.Attr {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []types.Attr
	for _, s := range r.spans {
		out = append(out, s.start...)
		out = append(out, s.end...)
	}
	for _, c := range r.counts {
		out = append(out, c.attrs...)
	}
	for _, v := range r.values {
		out = append(out, v.attrs...)
	}
	return out
}

func attrString(attrs []types.Attr, key string) (string, bool) {
	for _, a := range attrs {
		if a.Key == key {
			v, _ := a.Value.(string)
			return v, true
		}
	}
	return "", false
}

func attrInt(attrs []types.Attr, key string) (int64, bool) {
	for _, a := range attrs {
		if a.Key == key {
			v, _ := a.Value.(int64)
			return v, true
		}
	}
	return 0, false
}

func attrValueString(a types.Attr) string {
	s, _ := a.Value.(string)
	return s
}

// usageRecorder captures every settlement record the context's recorder
// port receives.
type usageRecorder struct {
	mu      sync.Mutex
	records []chains.UsageRecord
}

func (r *usageRecorder) RecordUsage(_ context.Context, rec chains.UsageRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, rec)
}

func (r *usageRecorder) snapshot() []chains.UsageRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]chains.UsageRecord(nil), r.records...)
}

type guardedKey struct {
	text string
	msgs int
}

// guardedModel selects a script by the request's first user text and its
// message count, so concurrent callers share one model without racing and
// a repair turn selects its own stream.
type guardedModel struct {
	mu       sync.Mutex
	profile  types.ModelProfile
	streams  map[guardedKey][]streamItem
	calls    int
	requests []types.ModelRequest
}

func newGuardedModel(profile types.ModelProfile) *guardedModel {
	return &guardedModel{profile: profile, streams: map[guardedKey][]streamItem{}}
}

func (m *guardedModel) script(text string, msgs int, items ...streamItem) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.streams[guardedKey{text, msgs}] = append([]streamItem(nil), items...)
}

func (m *guardedModel) Profile() types.ModelProfile { return m.profile }

func (m *guardedModel) Generate(_ context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	m.mu.Lock()
	m.calls++
	m.requests = append(m.requests, req)
	items := m.streams[guardedKey{firstUserText(req), len(req.Messages)}]
	m.mu.Unlock()
	return func(yield func(types.ModelChunk, error) bool) {
		for _, item := range items {
			if item.err != nil {
				yield(types.ModelChunk{}, item.err)
				return
			}
			if !yield(item.chunk, nil) {
				return
			}
		}
	}
}

func firstUserText(req types.ModelRequest) string {
	for _, msg := range req.Messages {
		if msg.Role != types.RoleUser {
			continue
		}
		for _, b := range msg.Blocks {
			if t, ok := blockText(b); ok && t != "" {
				return t
			}
		}
	}
	return ""
}

// cancelModel yields one delta and then blocks until the call context is
// done, the cancellation case for the span-lifetime scenario.
type cancelModel struct {
	profile types.ModelProfile
}

func (m *cancelModel) Profile() types.ModelProfile { return m.profile }

func (m *cancelModel) Generate(ctx context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		if !yield(types.ModelChunk{Kind: types.DeltaText, Delta: "partial"}, nil) {
			return
		}
		<-ctx.Done()
	}
}
