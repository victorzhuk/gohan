package main

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"iter"
	"slices"
	"strconv"
	"strings"
	"sync"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/evals"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

// Every identity the offline demo runs under: one flow name, one provider
// profile, one pinned model version, the served version the drift fixture
// reports, and the release identities the shadow comparison attributes its
// rows to.
const (
	reviewFlowName     = "pr_review"
	fixtureProfileName = "scripted"

	pinnedVersion        = "2026-06"
	staleVersion         = "2025-11"
	driftedServedVersion = "2026-07-rc1"

	championReleaseID   = "pr-review-2026.06"
	challengerReleaseID = "pr-review-2026.07"

	baselineScore = 0.90
	passThreshold = 0.70

	summaryBriefMarker = "Hunk findings"
	rubricMarker       = "Review-readiness rubric"

	reviewSummaryText = "Review summary: three hunks judged, no blocker; hunk two needs a second look."

	roSession          = "pr-review-readonly"
	seSession          = "pr-review-sideeffect"
	driftStrictSession = "pr-review-drift-strict"
	driftLooseSession  = "pr-review-drift-loose"
)

// reviewRubric leads every judge call. It stays free of hunk text and of
// the summary marker, so the scripted fixture tells judge calls from the
// summary call by content alone.
const reviewRubric = "Review-readiness rubric: score the hunk from 0 to 1; 1 means safe to merge, below 0.70 means a reviewer must look before merge."

// fixtureHunks is the diff under review. The exact text identifies a hunk
// to the fixture model and to hunkIndex, so an edit here moves every score.
func fixtureHunks() []string {
	return []string{
		"@@ -12,7 +12,9 @@ func apply(r *Review) error {" +
			"\n+\tvalidateAnchor(r.Base)" +
			"\n \treturn r.merge()",
		"@@ -48,6 +48,10 @@ func load(cfg Config) error {" +
			"\n+\tcache.Invalidate(cfg.Set)" +
			"\n \treturn nil",
		"@@ -77,3 +81,8 @@ func main() {" +
			"\n \trun()",
	}
}

// hunkIndex locates a hunk in the fixture diff by its exact text.
func hunkIndex(hunk string) int {
	for i, h := range fixtureHunks() {
		if h == hunk {
			return i
		}
	}
	panic(fmt.Sprintf("pr-review fixture: unknown hunk %q", truncate(hunk)))
}

// suiteRunScores is the score vector one judged-suite run serves, indexed
// by run: hunk two passes only on the second and fourth run, so the
// pass@k estimator has a fraction to estimate.
var suiteRunScores = [][]float64{
	{0.90, 0.60, 0.80},
	{0.90, 0.70, 0.80},
	{0.90, 0.60, 0.80},
	{0.90, 0.70, 0.80},
}

var (
	// championRunScores is the champion release's judged score vector.
	championRunScores = []float64{0.90, 0.70, 0.80}
	// challengerRunScores is the challenger release's: hunk two scores
	// lower, so the shadow rows carry a negative delta there.
	challengerRunScores = []float64{0.90, 0.65, 0.80}
)

func fixtureProfile() types.ModelProfile {
	return types.ModelProfile{
		Name:          fixtureProfileName,
		Version:       pinnedVersion,
		ContextWindow: 8000,
		Caps:          types.Caps{Tools: true, Streaming: true, Constrained: true},
		Pricing:       types.Pricing{Input: 0.001, Output: 0.002},
	}
}

// fixturePrincipal is the demo reviewer.
func fixturePrincipal() types.Principal {
	return types.Principal{Tenant: "local", Subject: "reviewer"}
}

func jsontextArgs(s string) (v jsontext.Value) {
	return jsontext.Value(s)
}

// reviewModel scripts the judged review suite. It is stateless over the
// request text: every judge call is answered with the score its hunk
// carries in scores, the summary call with the fixed summary, so one
// instance serves concurrent children and repeated runs alike.
type reviewModel struct {
	profile types.ModelProfile
	scores  []float64
}

func newReviewModel(scores []float64) *reviewModel {
	return &reviewModel{profile: fixtureProfile(), scores: scores}
}

func (m *reviewModel) Profile() types.ModelProfile { return m.profile }

func (m *reviewModel) Generate(_ context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		text := requestText(req)
		var chunks []types.ModelChunk
		switch {
		case strings.Contains(text, summaryBriefMarker):
			chunks = turnChunks(`{"summary":"`+reviewSummaryText+`"}`, 30, 20)
		case strings.Contains(text, rubricMarker):
			chunks = turnChunks(`{"score":`+strconv.FormatFloat(m.scoreFor(text), 'f', -1, 64)+`}`, 30, 10)
		default:
			yield(types.ModelChunk{}, fmt.Errorf("pr-review fixture: no scripted turn for %q", truncate(text)))
			return
		}
		for _, c := range chunks {
			if !yield(c, nil) {
				return
			}
		}
	}
}

// scoreFor maps the request's hunk onto its scripted score.
func (m *reviewModel) scoreFor(text string) float64 {
	for i, h := range fixtureHunks() {
		if strings.Contains(text, h) && i < len(m.scores) {
			return m.scores[i]
		}
	}
	panic("pr-review fixture: judge call without a fixture hunk")
}

// driftModel scripts a governed run whose served version drifts from the
// pinned profile version: the final chunk reports the drift in
// Usage.ModelVersion. strict decides whether the profile refuses it.
type driftModel struct {
	profile types.ModelProfile
}

func newDriftModel(strict bool) *driftModel {
	p := fixtureProfile()
	p.Caps.StrictVersion = strict
	return &driftModel{profile: p}
}

func (m *driftModel) Profile() types.ModelProfile { return m.profile }

func (m *driftModel) Generate(_ context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		u := turnUsage(20, 10)
		u.ModelVersion = driftedServedVersion
		if !yield(types.ModelChunk{Kind: types.DeltaText, Delta: "review looks good"}, nil) {
			return
		}
		yield(types.ModelChunk{Finish: types.FinishStop, Usage: u}, nil)
	}
}

// toolScript scripts one governed tool call: the first turn calls
// toolName, the turn after its result closes the run with reply. Stateless
// over the request text, like the other fixture models.
type toolScript struct {
	profile  types.ModelProfile
	toolName string
	toolArgs string
	reply    string
}

func (m *toolScript) Profile() types.ModelProfile { return m.profile }

func (m *toolScript) Generate(_ context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		if requestHasToolResult(req) {
			for _, c := range turnChunks(m.reply, 20, 10) {
				if !yield(c, nil) {
					return
				}
			}
			return
		}
		call := types.ToolUse{ID: m.toolName + "-call", Name: m.toolName, Args: jsontextArgs(m.toolArgs)}
		if !yield(types.ModelChunk{ToolUse: &call}, nil) {
			return
		}
		yield(types.ModelChunk{Finish: types.FinishToolUse, Usage: turnUsage(20, 10)}, nil)
	}
}

func requestHasToolResult(req types.ModelRequest) bool {
	for _, msg := range req.Messages {
		for _, b := range msg.Blocks {
			if _, ok := b.(types.ToolResult); ok {
				return true
			}
		}
	}
	return false
}

func requestText(req types.ModelRequest) string {
	var sb strings.Builder
	for _, m := range req.Messages {
		for _, blk := range m.Blocks {
			if t, ok := blk.(types.Text); ok {
				sb.WriteString(t.Text)
				sb.WriteByte('\n')
			}
		}
	}
	return sb.String()
}

func truncate(s string) string {
	if len(s) <= 48 {
		return s
	}
	return s[:45] + "..."
}

func turnUsage(in, out int) *types.Usage {
	return &types.Usage{InputTokens: in, OutputTokens: out}
}

func turnChunks(delta string, in, out int) []types.ModelChunk {
	return []types.ModelChunk{
		{Kind: types.DeltaText, Delta: delta},
		{Finish: types.FinishStop, Usage: turnUsage(in, out)},
	}
}

// fixtureTools are the ReadOnly doubles the governed review runs see; both
// are ReadOnly, so the journal skips them entirely.
func fixtureTools() []types.Tool {
	return []types.Tool{
		gohantest.NewFakeTool("read_diff",
			gohantest.WithToolResult(types.ToolResult{
				ID:      "read_diff-1",
				Outcome: types.Succeeded,
				Content: []types.Block{types.Text{Text: "diff read: 3 hunks"}},
			})),
		gohantest.NewFakeTool("read_style"),
	}
}

// sideEffectTool is the scripted comparison call: one SideEffect tool the
// governed path journals.
func sideEffectTool() *gohantest.FakeTool {
	return gohantest.NewFakeTool("apply_review_label",
		gohantest.WithToolSpec(func(s *types.ToolSpec) { s.Effect = types.SideEffect }),
		gohantest.WithToolResult(types.ToolResult{
			ID:      "apply_review_label-1",
			Outcome: types.Succeeded,
			Content: []types.Block{types.Text{Text: "label applied"}},
		}))
}

var fixtureSpecTable = func() map[string]types.ToolSpec {
	tools := append(fixtureTools(), sideEffectTool())
	table := make(map[string]types.ToolSpec, len(tools))
	for _, t := range tools {
		spec := t.Spec()
		table[spec.Name] = spec
	}
	return table
}()

func specLookup(name string) (types.ToolSpec, bool) {
	spec, ok := fixtureSpecTable[name]
	return spec, ok
}

// fixtureDecider is the review flow's tool policy: every fixture call is
// allowed, and the decision is audited with the call's declared effect, so
// the audit trail shows exactly which effects a run exercised.
type fixtureDecider struct {
	audit *stores.MemoryAuditLog
	flow  string
}

func (d fixtureDecider) Decide(ctx context.Context, inv *permission.ToolInvocation) (types.Decision[permission.Verdict], error) {
	rec := stores.AuditRecord{
		Kind:      stores.AuditToolDecision,
		SessionID: inv.Run.SessionID,
		RunID:     inv.Run.RunID,
		Flow:      d.flow,
		Tool:      inv.Spec.Name,
		Effect:    inv.Spec.Effect,
		Decision:  "allowed",
	}
	if err := d.audit.Append(ctx, rec); err != nil {
		return types.Decision[permission.Verdict]{}, fmt.Errorf("audit tool decision: %w", err)
	}
	return types.Decision[permission.Verdict]{Value: permission.Allow, Confidence: 1}, nil
}

type stackOption func(*stackConfig)

type stackConfig struct {
	model     types.Model
	stores    stores.Stores
	tools     []types.Tool
	toolChain chains.ToolChain
	decider   types.Decider[*permission.ToolInvocation, permission.Verdict]
}

func withModel(m types.Model) stackOption { return func(c *stackConfig) { c.model = m } }

func withStores(s stores.Stores) stackOption { return func(c *stackConfig) { c.stores = s } }

func withTools(tools ...types.Tool) stackOption { return func(c *stackConfig) { c.tools = tools } }

func withToolChain(tc chains.ToolChain) stackOption { return func(c *stackConfig) { c.toolChain = tc } }

// buildStack assembles the demo stack: the scripted review flow registered
// as a native definition over the fixture tools, stores and decider, with
// the profile the recipes bind. The decider defaults to the fixture policy
// over whichever audit log the stores carry.
func buildStack(opts ...stackOption) (*gohan.Stack, stores.Stores, error) {
	cfg := stackConfig{
		model: newReviewModel(championRunScores),
		tools: fixtureTools(),
		stores: stores.Stores{
			SessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
			Audit:      stores.NewMemoryAuditLog(),
		},
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.decider == nil {
		if audit, ok := cfg.stores.Audit.(*stores.MemoryAuditLog); ok {
			cfg.decider = fixtureDecider{audit: audit, flow: reviewFlowName}
		}
	}
	stack, err := gohan.Build(append(std.Defaults(),
		gohan.WithStores(cfg.stores),
		gohan.WithModels(cfg.model),
		gohan.WithLimitBaseline(types.BatchLimits),
		gohan.WithNativeAgent(gohan.NativeSpec{
			Request:   gohan.FlowRequest{Name: reviewFlowName},
			Profile:   fixtureProfileName,
			Assemble:  plainAssemble,
			Tools:     cfg.tools,
			ToolChain: cfg.toolChain,
			Decider:   cfg.decider,
		}),
	)...)
	if err != nil {
		return nil, stores.Stores{}, err
	}
	return stack, cfg.stores, nil
}

func plainAssemble(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
	return types.ModelRequest{Messages: slices.Clone(in.History)}, nil
}

// journalChain is the tool chain the journal comparison installs: the
// shipped journal middleware over the fixture specs, which skip ReadOnly
// tools entirely.
func journalChain(j stores.Journal) chains.ToolChain {
	return chains.ToolChain{{
		Name: "journal",
		Kind: chains.KindJournal,
		Use:  std.Journal(j, std.WithJournalSpecs(specLookup)),
	}}
}

// sendNative drives one governed send over the registered review flow and
// returns the streamed events.
func sendNative(ctx context.Context, stack *gohan.Stack, session, input string) ([]types.Event, error) {
	conv, err := gohan.NewNativeConversation(stack, reviewFlowName,
		gohan.WithConversationRuns(stores.NewMemoryRuns()),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog()),
	)
	if err != nil {
		return nil, err
	}
	ctx = types.WithPrincipal(ctx, fixturePrincipal())
	var events []types.Event
	for ev, err := range conv.Send(ctx, session, types.Message{
		Role:   types.RoleUser,
		Blocks: []types.Block{types.Text{Text: input}},
	}) {
		if err != nil {
			return events, err
		}
		events = append(events, ev)
	}
	return events, nil
}

// driftTelemetry captures the counter events a run emits, so the drift
// comparison reads gohan.model.version_drift without an adapter.
type driftTelemetry struct {
	mu     sync.Mutex
	counts map[string]int64
	attrs  map[string][]types.Attr
}

func newDriftTelemetry() *driftTelemetry {
	return &driftTelemetry{counts: map[string]int64{}, attrs: map[string][]types.Attr{}}
}

func (t *driftTelemetry) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (t *driftTelemetry) Count(_ context.Context, name string, n int64, attrs ...types.Attr) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.counts[name] += n
	t.attrs[name] = append(t.attrs[name], attrs...)
}

func (t *driftTelemetry) Record(_ context.Context, _ string, _ float64, _ ...types.Attr) {}

func (t *driftTelemetry) total(name string) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.counts[name]
}

func (t *driftTelemetry) attr(name, key string) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, a := range t.attrs[name] {
		if a.Key == key {
			v, _ := a.Value.(string)
			return v, true
		}
	}
	return "", false
}

// hunkScorer is the deterministic shadow scorer: it reads the judged score
// the reviewed hunk reports in its outcome history.
type hunkScorer struct{}

func (hunkScorer) Dimension() string { return "pr-review-score" }
func (hunkScorer) Version() string   { return "hunk-score-v1" }

func (hunkScorer) Evaluate(ev evals.Evidence) types.EvalDimensionResult {
	score, ok := findingScore(ev.History)
	if !ok {
		return types.EvalDimensionResult{
			Dimension:     "pr-review-score",
			Status:        types.EvalUnscored,
			Reason:        "no judged score in the outcome history",
			ErrorCategory: types.EvalErrMissingEvidence,
			Evaluator:     "hunk-score-v1",
		}
	}
	return types.EvalDimensionResult{
		Dimension: "pr-review-score",
		Status:    types.EvalScored,
		Score:     score,
		Scale:     types.ScaleUnit,
		Evaluator: "hunk-score-v1",
	}
}

// findingScore reads the score= seam back from the final assistant text.
func findingScore(h stores.History) (float64, bool) {
	var last string
	for _, m := range h.Messages {
		if m.Role != types.RoleAssistant {
			continue
		}
		for _, b := range m.Blocks {
			if t, ok := b.(types.Text); ok {
				last = t.Text
			}
		}
	}
	_, rest, ok := strings.Cut(last, "score=")
	if !ok {
		return 0, false
	}
	token, _, _ := strings.Cut(rest, " ")
	score, err := strconv.ParseFloat(token, 64)
	if err != nil {
		return 0, false
	}
	return score, true
}
