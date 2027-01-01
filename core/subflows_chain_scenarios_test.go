package gohan

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"iter"
	"math"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	jsonv2 "encoding/json/v2"

	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/limit"
)

// chainReq is the typed input every sub-flow in the scenario chain takes.
type chainReq struct {
	Ask string `json:"ask"`
}

// chainModel scripts one native conversation: one scripted call per tool
// result the history already carries, done after the last one is answered.
type chainModel struct {
	profile string
	steps   []types.ToolUse
	final   string
	usage   types.Usage
	batch   bool

	mu   sync.Mutex
	seen [][]types.ToolResult
}

// recordRequest keeps the tool results a Generate call observed, so a
// scenario can assert what the model actually received.
func (m *chainModel) recordRequest(req types.ModelRequest) {
	var results []types.ToolResult
	for _, msg := range req.Messages {
		for _, b := range msg.Blocks {
			if tr, ok := b.(types.ToolResult); ok {
				results = append(results, tr)
			}
		}
	}
	m.mu.Lock()
	m.seen = append(m.seen, results)
	m.mu.Unlock()
}

func (m *chainModel) lastResults() []types.ToolResult {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.seen) == 0 {
		return nil
	}
	return append([]types.ToolResult(nil), m.seen[len(m.seen)-1]...)
}

func (m *chainModel) Profile() types.ModelProfile {
	return types.ModelProfile{Name: m.profile, Caps: types.Caps{Tools: true}}
}

func (m *chainModel) Generate(_ context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.recordRequest(req)
		answered := 0
		for _, msg := range req.Messages {
			for _, b := range msg.Blocks {
				if _, ok := b.(types.ToolResult); ok {
					answered++
				}
			}
		}
		if m.batch && answered == 0 && len(m.steps) > 0 {
			for i := range m.steps {
				call := m.steps[i]
				if !yield(types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &call}, nil) {
					return
				}
			}
			yield(types.ModelChunk{Finish: types.FinishToolUse, Usage: &m.usage}, nil)
			return
		}
		if answered >= len(m.steps) {
			if !yield(types.ModelChunk{Kind: types.DeltaText, Delta: m.final}, nil) {
				return
			}
			yield(types.ModelChunk{Finish: types.FinishStop, Usage: &m.usage}, nil)
			return
		}
		call := m.steps[answered]
		if !yield(types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &call}, nil) {
			return
		}
		yield(types.ModelChunk{Finish: types.FinishToolUse, Usage: &m.usage}, nil)
	}
}

// chainLeafTool is the suspending leaf: the batch gate asks for its side
// effect before the first execution, so a call without a recorded approval
// parks the run and an approved replay completes it.
type chainLeafTool struct {
	mu          sync.Mutex
	asks        []string
	budgets     []types.RunBudget
	principals  []types.Principal
	credentials []string
	approvers   []string
}

func (l *chainLeafTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "ask_leaf", Effect: types.SideEffect, Description: "asks the human"}
}

func (l *chainLeafTool) Call(ctx context.Context, args jsontext.Value) (types.ToolResult, error) {
	var in chainReq
	if err := jsonv2.Unmarshal(args, &in); err != nil {
		return types.ToolResult{}, err
	}
	l.mu.Lock()
	l.asks = append(l.asks, in.Ask)
	if b, ok := types.RunBudgetFrom(ctx); ok {
		l.budgets = append(l.budgets, b)
	}
	if p, ok := types.PrincipalFrom(ctx); ok {
		l.principals = append(l.principals, p)
	}
	if c, ok := CredentialFrom(ctx); ok {
		l.credentials = append(l.credentials, c.Token)
	}
	if a, ok := types.ApprovalFrom(ctx); ok {
		l.approvers = append(l.approvers, a.Approver.Subject)
	}
	l.mu.Unlock()
	if _, ok := types.ApprovalFrom(ctx); !ok {
		return types.ToolResult{}, SuspendTool(types.AwaitingInput, map[string]string{"ask": in.Ask})
	}
	return types.ToolResult{Content: []types.Block{types.Text{Text: "leaf:" + in.Ask}}, Outcome: types.Succeeded}, nil
}

func (l *chainLeafTool) ran() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.asks...)
}

type chainSiblingTool struct {
	mu   sync.Mutex
	asks []string
}

func (s *chainSiblingTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "sibling_leaf", Effect: types.ReadOnly, Description: "read-only sibling"}
}

func (s *chainSiblingTool) Call(_ context.Context, args jsontext.Value) (types.ToolResult, error) {
	var in chainReq
	if err := jsonv2.Unmarshal(args, &in); err != nil {
		return types.ToolResult{}, err
	}
	s.mu.Lock()
	s.asks = append(s.asks, in.Ask)
	s.mu.Unlock()
	return types.ToolResult{Content: []types.Block{types.Text{Text: "sibling:" + in.Ask}}, Outcome: types.Succeeded}, nil
}

func (s *chainSiblingTool) ran() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.asks...)
}

// chainQueuedTool is a side-effect call that must ask before running, so a
// batch can carry it as a queued approval tail behind a suspended child.
type chainQueuedTool struct {
	mu   sync.Mutex
	asks []string
}

func (q *chainQueuedTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "queued_leaf", Effect: types.SideEffect, Description: "asks after the child"}
}

func (q *chainQueuedTool) Call(_ context.Context, args jsontext.Value) (types.ToolResult, error) {
	var in chainReq
	if err := jsonv2.Unmarshal(args, &in); err != nil {
		return types.ToolResult{}, err
	}
	q.mu.Lock()
	q.asks = append(q.asks, in.Ask)
	q.mu.Unlock()
	return types.ToolResult{Content: []types.Block{types.Text{Text: "queued:" + in.Ask}}, Outcome: types.Succeeded}, nil
}

func (q *chainQueuedTool) ran() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]string(nil), q.asks...)
}

// chainFlow adapts one native conversation to the public Flow face: Send
// and Resume stream, a Suspended event becomes a SuspendError, a Done
// event completes with the accumulated text.
type chainFlow struct {
	stack  *Stack
	spec   string
	adopt  bool
	policy permission.ApprovalPolicySource
	creds  types.CredentialSource
	sessID atomic.Int64
}

func (f *chainFlow) newConv() (Conversation, error) {
	pol := f.policy
	if pol == nil {
		pol = nrrAllowPolicy{}
	}
	opts := []ConversationOption{
		WithConversationRuns(f.stack.stores.Runs),
		WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
		WithConversationApprovalPolicy(pol),
	}
	if f.creds != nil {
		opts = append(opts, WithConversationCredentialSource(f.creds))
	}
	return NewNativeConversation(f.stack, f.spec, opts...)
}

func (f *chainFlow) nextSession() string {
	return fmt.Sprintf("s-%s-%d", f.spec, f.sessID.Add(1))
}

// runSession names the session one parent run drives the child flow
// through: every call the parent makes in the session shares the child's
// history, so the scripted leaf advances across calls instead of
// restarting its script per call.
func (f *chainFlow) runSession(ctx context.Context) string {
	if info, ok := types.RunInfoFrom(ctx); ok && info.SessionID != "" {
		if f.adopt {
			return info.SessionID
		}
		return info.SessionID + "-" + f.spec
	}
	return f.nextSession()
}

func (f *chainFlow) Invoke(ctx context.Context, in chainReq) (string, error) {
	conv, err := f.newConv()
	if err != nil {
		return "", err
	}
	sess := f.runSession(ctx)
	out, susp, done, err := streamChain(conv.Send(types.WithPrincipal(ctx, nrrOwner), sess, nlUser(in.Ask)))
	if err != nil {
		return "", err
	}
	return chainFlowSignal(f.spec, out, susp, done)
}

func (f *chainFlow) Resume(ctx context.Context, t types.ResumeToken, r stores.ResumeInput) (string, error) {
	conv, err := f.newConv()
	if err != nil {
		return "", err
	}
	out, susp, done, err := streamChain(conv.Resume(types.WithPrincipal(ctx, nrrOwner), t, r))
	if err != nil {
		return "", err
	}
	return chainFlowSignal(f.spec, out, susp, done)
}

// chainFlowSignal projects the streamed terminal state onto the Flow
// contract: a suspension crosses verbatim, a Done completes the flow.
func chainFlowSignal(spec, out string, susp *types.SuspendError, done bool) (string, error) {
	if susp != nil {
		return "", susp
	}
	if !done {
		return "", fmt.Errorf("subflow %s: stream ended without a terminal event", spec)
	}
	return out, nil
}

func streamChain(seq iter.Seq2[Event, error]) (out string, susp *types.SuspendError, done bool, err error) {
	for ev, serr := range seq {
		if serr != nil {
			return "", nil, false, serr
		}
		switch e := ev.(type) {
		case types.TextDelta:
			out += e.Delta
		case types.Suspended:
			susp = &types.SuspendError{Token: e.Token, Reason: e.Reason, Payload: e.Payload, WakeAt: e.WakeAt}
		case types.Done:
			done = true
		}
	}
	return out, susp, done, nil
}

// chainHarness wires the three native conversations over one shared store
// set: LEAF inside MIDDLE inside ROOT, each level exposing the next as a
// sub-flow tool. depth 1 builds the MIDDLE+LEAF pair alone; depth 2 adds
// ROOT and scripts the leaf for a second suspension.
type chainHarness struct {
	stores   stores.Stores
	cps      *stores.MemoryCheckpoints
	leaf     *chainLeafTool
	leafFlow *chainFlow
	midFlow  *chainFlow
	rootFlow *chainFlow
	midModel *chainModel
	policy   permission.ApprovalPolicySource
	creds    types.CredentialSource
}

// chainHarnessOpts tunes one fixture build: the root level's limits, the
// budget bounds the leaf sub-flow call declares, and extra options for the
// outer stack build (recovery runtime registrations and their peers).
// adopt builds one stack per level, the stack whose call boundary starts
// the child run, so a child conversation borrows that boundary row instead
// of rooting its own tree.
type chainHarnessOpts struct {
	rootLimits  func(*types.RunLimits)
	childLimits *types.ChildLimits
	usage       types.Usage
	adopt       bool
	singleAsk   bool
	midSteps    []types.ToolUse
	midBatch    bool
	midTools    []types.Tool
	leafEffect  *types.Effect
	outerOpts   []Option
	policy      permission.ApprovalPolicySource
	creds       types.CredentialSource
	logWrap     func(stores.SessionLog) stores.SessionLog
}

func newChainHarness(t *testing.T, depth int, opts ...func(*chainHarnessOpts)) *chainHarness {
	t.Helper()
	var o chainHarnessOpts
	for _, opt := range opts {
		opt(&o)
	}
	h := &chainHarness{leaf: &chainLeafTool{}, policy: o.policy, creds: o.creds}
	var runs stores.Runs = stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(types.RunInfoFrom),
	)
	cpOpts := []stores.MemoryCheckpointOption{
		stores.WithMemoryCheckpointClock(time.Now),
		stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
	}
	if cr, ok := runs.(stores.CheckpointRuns); ok {
		cpOpts = append(cpOpts, stores.WithMemoryCheckpointRuns(cr))
	}
	h.cps = stores.NewMemoryCheckpoints(cpOpts...)
	var log stores.SessionLog = stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	if o.logWrap != nil {
		log = o.logWrap(log)
	}
	h.stores = stores.Stores{
		SessionLog:  log,
		Runs:        runs,
		Checkpoints: h.cps,
	}
	limits := types.RunLimits{
		MaxTurns: 8, MaxToolCalls: 8, MaxWallClock: time.Minute,
		SoftRatio: 0.8, MaxDepth: 4, MaxParallelChildren: 2, MaxParallelTools: 2,
	}
	if o.rootLimits != nil {
		o.rootLimits(&limits)
	}
	base := []Option{
		WithStores(h.stores),
		WithLimits("root", limits),
		WithLimits("mid", limits),
		WithLimits("leaf", limits),
	}
	// The flows bind their conversation stack after Build: the sub-flow
	// tools exist before the native definitions resolve.
	h.leafFlow = &chainFlow{spec: "leaf", adopt: o.adopt, policy: o.policy, creds: o.creds}
	h.midFlow = &chainFlow{spec: "mid", adopt: o.adopt, policy: o.policy, creds: o.creds}
	leafEffect := types.ReadOnly
	if o.leafEffect != nil {
		leafEffect = *o.leafEffect
	}
	leafOpts := []SubflowOption{WithDescription("leaf flow"), WithChildEffect(leafEffect)}
	if o.childLimits != nil {
		leafOpts = append(leafOpts, WithChildLimits(*o.childLimits))
	}

	leafAsks := []string{"book"}
	if depth > 1 && !o.singleAsk {
		leafAsks = append(leafAsks, "confirm")
	}
	leafSteps := make([]types.ToolUse, 0, len(leafAsks))
	for i, ask := range leafAsks {
		leafSteps = append(leafSteps, types.ToolUse{
			ID:   fmt.Sprintf("l%d", i+1),
			Name: "ask_leaf",
			Args: jsontext.Value(`{"ask":"` + ask + `"}`),
		})
	}
	// The middle level issues one sub-flow call; the leaf's second ask
	// happens inside that one call's leaf conversation.
	midSteps := []types.ToolUse{{
		ID:   "m1",
		Name: "leaf",
		Args: jsontext.Value(`{"ask":"` + leafAsks[0] + `"}`),
	}}
	if len(o.midSteps) > 0 {
		midSteps = o.midSteps
	}
	midTools := func(leafTool types.Tool) []types.Tool {
		return append([]types.Tool{leafTool}, o.midTools...)
	}
	leafModel := &chainModel{profile: "leaf-m", steps: leafSteps, final: "leaf done", usage: o.usage}
	midModel := &chainModel{profile: "mid-m", steps: midSteps, final: "mid done", usage: o.usage, batch: o.midBatch}
	h.midModel = midModel
	leafSpec := NativeSpec{
		Request:  FlowRequest{Name: "leaf"},
		Profile:  "leaf-m",
		Tools:    []types.Tool{h.leaf},
		Assemble: chainAssemble,
	}
	midSpec := func(leafTool types.Tool) NativeSpec {
		return NativeSpec{
			Request:  FlowRequest{Name: "mid"},
			Profile:  "mid-m",
			Tools:    midTools(leafTool),
			Assemble: chainAssemble,
		}
	}
	var rootModel *chainModel
	var rootSpec func(midTool types.Tool) NativeSpec
	if depth > 1 {
		rootModel = &chainModel{
			profile: "root-m",
			steps:   []types.ToolUse{{ID: "r1", Name: "middle", Args: jsontext.Value(`{"ask":"go"}`)}},
			final:   "root done",
			usage:   o.usage,
		}
		rootSpec = func(midTool types.Tool) NativeSpec {
			return NativeSpec{
				Request:  FlowRequest{Name: "root"},
				Profile:  "root-m",
				Tools:    []types.Tool{midTool},
				Assemble: chainAssemble,
			}
		}
		h.rootFlow = &chainFlow{spec: "root", adopt: o.adopt, policy: o.policy, creds: o.creds}
	}

	if o.adopt {
		// Run adoption is scoped to the stack whose call boundary starts
		// the run, so each level converses on the stack that builds its
		// child's tool. The shared store set keeps every row in one tree.
		leafBuild := append([]Option{}, base...)
		leafBuild = append(leafBuild, WithModels(leafModel), WithNativeAgent(leafSpec))
		leafBuild = append(leafBuild, o.outerOpts...)
		leafStack, err := testBuild(leafBuild...)
		if err != nil {
			t.Fatalf("build leaf stack: %v", err)
		}
		h.leafFlow.stack = leafStack
		leafTool, err := leafStack.FlowAsTool("leaf", h.leafFlow, leafOpts...)
		if err != nil {
			t.Fatalf("leaf flow as tool: %v", err)
		}
		midBuild := append([]Option{}, base...)
		midBuild = append(midBuild, WithModels(midModel), WithNativeAgent(midSpec(leafTool)))
		midBuild = append(midBuild, o.outerOpts...)
		midStack, err := testBuild(midBuild...)
		if err != nil {
			t.Fatalf("build mid stack: %v", err)
		}
		h.midFlow.stack = midStack
		if h.rootFlow != nil {
			midTool, err := midStack.FlowAsTool("middle", h.midFlow, WithDescription("middle flow"), WithChildEffect(types.ReadOnly))
			if err != nil {
				t.Fatalf("middle flow as tool: %v", err)
			}
			rootBuild := append([]Option{}, base...)
			rootBuild = append(rootBuild, WithModels(rootModel), WithNativeAgent(rootSpec(midTool)))
			rootBuild = append(rootBuild, o.outerOpts...)
			rootStack, err := testBuild(rootBuild...)
			if err != nil {
				t.Fatalf("build root stack: %v", err)
			}
			h.rootFlow.stack = rootStack
		}
		return h
	}

	inner, err := testBuild(base...)
	if err != nil {
		t.Fatalf("build inner stack: %v", err)
	}
	leafTool, err := inner.FlowAsTool("leaf", h.leafFlow, leafOpts...)
	if err != nil {
		t.Fatalf("leaf flow as tool: %v", err)
	}
	midTool, err := inner.FlowAsTool("middle", h.midFlow, WithDescription("middle flow"), WithChildEffect(types.ReadOnly))
	if err != nil {
		t.Fatalf("middle flow as tool: %v", err)
	}
	buildOpts := append(append([]Option{}, base...), WithModels(leafModel, midModel),
		WithNativeAgent(leafSpec),
		WithNativeAgent(midSpec(leafTool)),
	)
	if h.rootFlow != nil {
		buildOpts = append(buildOpts, WithModels(rootModel), WithNativeAgent(rootSpec(midTool)))
	}
	buildOpts = append(buildOpts, o.outerOpts...)
	outer, err := testBuild(buildOpts...)
	if err != nil {
		t.Fatalf("build outer stack: %v", err)
	}
	h.leafFlow.stack = outer
	h.midFlow.stack = outer
	if h.rootFlow != nil {
		h.rootFlow.stack = outer
	}
	return h
}

func (h *chainHarness) conv(t *testing.T, spec string) Conversation {
	t.Helper()
	pol := h.policy
	if pol == nil {
		pol = nrrAllowPolicy{}
	}
	opts := []ConversationOption{
		WithConversationRuns(h.stores.Runs),
		WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
		WithConversationApprovalPolicy(pol),
	}
	if h.creds != nil {
		opts = append(opts, WithConversationCredentialSource(h.creds))
	}
	conv, err := NewNativeConversation(h.convStack(), spec, opts...)
	if err != nil {
		t.Fatalf("new %s conversation: %v", spec, err)
	}
	return conv
}

func (h *chainHarness) convStack() *Stack {
	if h.rootFlow != nil {
		return h.rootFlow.stack
	}
	return h.midFlow.stack
}

func (h *chainHarness) peek(t *testing.T, tok ResumeToken) stores.Checkpoint {
	t.Helper()
	cp, err := h.cps.Peek(context.Background(), tok)
	if err != nil {
		t.Fatalf("peek checkpoint: %v", err)
	}
	return cp
}

func (h *chainHarness) runRow(t *testing.T, runID string) stores.Run {
	t.Helper()
	finder, ok := h.stores.Runs.(interface {
		ByID(ctx context.Context, runID string) (stores.Run, error)
	})
	if !ok {
		t.Fatal("runs store carries no ByID finder")
	}
	row, err := finder.ByID(nrrCtx(), runID)
	if err != nil {
		t.Fatalf("read run row %s: %v", runID, err)
	}
	return row
}

func (h *chainHarness) resumeOnce(t *testing.T, spec string, tok ResumeToken) error {
	t.Helper()
	var resumeErr error
	for _, err := range h.conv(t, spec).Resume(nrrCtx(), tok, Approve()) {
		if err != nil {
			resumeErr = err
		}
	}
	return resumeErr
}

func chainStream(t *testing.T, seq iter.Seq2[Event, error]) (out string, susp *types.SuspendError, done bool) {
	t.Helper()
	var err error
	out, susp, done, err = streamChain(seq)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	return out, susp, done
}

func chainAssemble(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
	return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
}

// mustResumeAndComplete resumes one level and asserts the chain settles it:
// the leaf completes, the level settles its sub-flow call, the run finishes.
func (h *chainHarness) mustResumeAndComplete(t *testing.T, spec string, tok ResumeToken) string {
	t.Helper()
	out, susp, done := chainStream(t, h.conv(t, spec).Resume(nrrCtx(), tok, Approve()))
	if susp != nil {
		t.Fatalf("resume surfaced a suspension with token %s", susp.Token)
	}
	if !done {
		t.Fatal("resume ended without Done")
	}
	return out
}

// mustRefuseConsumed presents a token the chain already consumed.
func (h *chainHarness) mustRefuseConsumed(t *testing.T, spec string, tok ResumeToken) {
	t.Helper()
	observed := false
	for _, err := range h.conv(t, spec).Resume(nrrCtx(), tok, Approve()) {
		observed = true
		if !errors.Is(err, types.ErrTokenConsumed) {
			t.Fatalf("resume of consumed token = %v, want ErrTokenConsumed", err)
		}
	}
	if !observed {
		t.Fatalf("resume of consumed token %s succeeded: token was accepted instead of refused with ErrTokenConsumed", tok)
	}
}

type chainApprovalPolicy struct {
	scope    string
	separate bool
}

func (p chainApprovalPolicy) ApprovalPolicy(context.Context, types.RiskTier, string, bool) (permission.ApprovalPolicy, error) {
	return permission.ApprovalPolicy{Scope: p.scope, Quorum: 1, SeparateFromOriginator: p.separate}, nil
}

type chainCredentials struct{}

func (chainCredentials) Credentials(_ context.Context, p types.Principal) (types.Credential, error) {
	return types.Credential{Token: "cred-" + p.Subject}, nil
}

func TestSubflowsChain(t *testing.T) {
	ctx := nrrCtx()

	var (
		h1                *chainHarness
		midToken, leafTk1 ResumeToken
	)
	t.Run("subflows.nested-approval", func(t *testing.T) {
		h1 = newChainHarness(t, 1)
		_, err := h1.midFlow.Invoke(ctx, chainReq{Ask: "book"})
		var susp *types.SuspendError
		if !errors.As(err, &susp) {
			t.Fatalf("invoke err = %v, want SuspendError", err)
		}
		if susp.Token == "" {
			t.Fatal("parent token is empty")
		}
		if susp.Reason != types.HumanApproval {
			t.Fatalf("reason = %v, want HumanApproval", susp.Reason)
		}
		if _, ok := susp.Payload.(permission.ApprovalRequest); !ok {
			t.Fatalf("payload type = %T, want ApprovalRequest", susp.Payload)
		}
		mid := h1.peek(t, susp.Token)
		if mid.Child == "" {
			t.Fatal("parent checkpoint carries no child token")
		}
		leafCp := h1.peek(t, mid.Child)
		if leafCp.Reason != types.HumanApproval {
			t.Fatalf("leaf reason = %v, want HumanApproval", leafCp.Reason)
		}
		if ran := h1.leaf.ran(); len(ran) != 0 {
			t.Fatalf("leaf executed %v before approval", ran)
		}
		midToken, leafTk1 = susp.Token, mid.Child
	})

	t.Run("subflows.nested-resume", func(t *testing.T) {
		h1.mustResumeAndComplete(t, "mid", midToken)
		if ran := h1.leaf.ran(); !slices.Equal(ran, []string{"book"}) {
			t.Fatalf("leaf executions = %v, want [book]", ran)
		}
	})

	t.Run("subflows.nested-tokens-single-use", func(t *testing.T) {
		h1.mustRefuseConsumed(t, "mid", leafTk1)
	})

	var (
		h2                      *chainHarness
		rootTk1, rootTk2        ResumeToken
		midTk1, midTk2, leafTk2 ResumeToken
	)
	t.Run("subflows.suspension-depth-two-chain", func(t *testing.T) {
		h2 = newChainHarness(t, 2)
		_, err := h2.rootFlow.Invoke(ctx, chainReq{Ask: "go"})
		var susp *types.SuspendError
		if !errors.As(err, &susp) {
			t.Fatalf("invoke err = %v, want SuspendError", err)
		}
		if susp.Token == "" || susp.Reason != types.HumanApproval || susp.Payload == nil {
			t.Fatalf("root suspension = %+v, want token, HumanApproval and payload", susp)
		}
		if _, ok := susp.Payload.(permission.ApprovalRequest); !ok {
			t.Fatalf("payload type = %T, want ApprovalRequest", susp.Payload)
		}
		rootTk1 = susp.Token
		midTk1 = h2.peek(t, rootTk1).Child
		leafTk1OfMid := h2.peek(t, midTk1).Child
		if midTk1 == "" || leafTk1OfMid == "" {
			t.Fatalf("chain tokens missing: mid %q leaf %q", midTk1, leafTk1OfMid)
		}
		if midTk1 == rootTk1 || leafTk1OfMid == midTk1 {
			t.Fatal("chain tokens are not distinct")
		}
		if ran := h2.leaf.ran(); len(ran) != 0 {
			t.Fatalf("leaf executed %v before any approval", ran)
		}
	})

	t.Run("subflows.resume-consumes-chain", func(t *testing.T) {
		// The first resume consumes the root token, settles the depth-2
		// leaf's first ask through the chain and stops at the leaf's second
		// ask: the parent re-suspends carrying the depth-1 token.
		_, susp, done := chainStream(t, h2.conv(t, "root").Resume(nrrCtx(), rootTk1, Approve()))
		if done {
			t.Fatal("first resume completed the chain")
		}
		if susp == nil || susp.Token == "" {
			t.Fatal("first resume surfaced no suspension")
		}
		rootTk2 = susp.Token
		if rootTk2 == rootTk1 {
			t.Fatal("re-suspension reused the consumed token")
		}
		midTk2 = h2.peek(t, rootTk2).Child
		leafTk2 = h2.peek(t, midTk2).Child
		if midTk2 == "" || leafTk2 == "" {
			t.Fatalf("second chain tokens missing: mid %q leaf %q", midTk2, leafTk2)
		}
		if ran := h2.leaf.ran(); !slices.Equal(ran, []string{"book"}) {
			t.Fatalf("leaf executions after first resume = %v, want [book]", ran)
		}
		// The second resume completes the depth-2 child, the depth-1 level
		// and the root in one drive.
		out := h2.mustResumeAndComplete(t, "root", rootTk2)
		if out != "root done" {
			t.Fatalf("root out = %q, want root done", out)
		}
		if ran := h2.leaf.ran(); !slices.Equal(ran, []string{"book", "confirm"}) {
			t.Fatalf("leaf executions = %v, want [book confirm]", ran)
		}
	})

	t.Run("subflows.inner-token-consumed-by-chain", func(t *testing.T) {
		h2.mustRefuseConsumed(t, "leaf", leafTk2)
	})

	t.Run("a resumed level keeps its recorded budget", func(t *testing.T) {
		h3 := newChainHarness(t, 2,
			func(o *chainHarnessOpts) {
				o.adopt = true
				o.usage = types.Usage{InputTokens: 5}
				o.rootLimits = func(l *types.RunLimits) { l.MaxWallClock = 10 * time.Minute; l.MaxCost = 1.0 }
				o.childLimits = &types.ChildLimits{MaxWallClock: 4 * time.Minute, CostShare: types.ShareFixed, FixedCost: 0.2}
				o.outerOpts = append(o.outerOpts,
					WithModelMiddleware(limit.Limits(types.RunLimits{}, types.Pricing{Input: 0.01})),
				)
			},
		)
		out, err := h3.rootFlow.Invoke(ctx, chainReq{Ask: "go"})
		var susp *types.SuspendError
		if !errors.As(err, &susp) {
			t.Fatalf("invoke err = %v out = %q leafRan = %v", err, out, h3.leaf.ran())
		}
		rootCp1 := h3.peek(t, susp.Token)
		rootFirst := h3.runRow(t, rootCp1.RunID)
		midCp1 := h3.peek(t, rootCp1.Child)
		leafCp1 := h3.peek(t, midCp1.Child)
		leafFirst := h3.runRow(t, leafCp1.RunID)
		// The first resume replays the leaf's approved ask: the resumed
		// depth-2 level must run under the budget the checkpoint recorded.
		// The leaf's second ask surfaces another suspension; the second
		// resume completes the chain.
		_, rSusp, _ := chainStream(t, h3.conv(t, "root").Resume(nrrCtx(), susp.Token, Approve()))
		if rSusp == nil || rSusp.Token == "" {
			t.Fatal("first resume surfaced no suspension")
		}
		rootCp2 := h3.peek(t, rSusp.Token)
		rootSecond := h3.runRow(t, rootCp2.RunID)
		midCp2 := h3.peek(t, rootCp2.Child)
		leafCp2 := h3.peek(t, midCp2.Child)
		leafSecond := h3.runRow(t, leafCp2.RunID)
		rootDelta := rootSecond.Cost - rootFirst.Cost
		leafDelta := leafSecond.Cost - leafFirst.Cost
		if rootDelta <= 0 || leafDelta <= 0 {
			t.Fatalf("post-resume spend root=%v leaf=%v, want both positive", rootDelta, leafDelta)
		}
		if math.Abs(rootDelta-leafDelta) > 1e-9 {
			t.Fatalf("root post-resume spend = %v, want leaf post-resume spend %v", rootDelta, leafDelta)
		}
		env, _, derr := decodeCheckpoint(rootCp2, runtime.NewNative(), "root")
		if derr != nil {
			t.Fatalf("decode root checkpoint: %v", derr)
		}
		if env.RowCost == nil {
			t.Fatal("root checkpoint row cost is nil")
		}
		if math.Abs(*env.RowCost-rootSecond.Cost) > 1e-9 {
			t.Fatalf("root checkpoint row cost = %v, want run row cost %v", *env.RowCost, rootSecond.Cost)
		}
		finalOut := h3.mustResumeAndComplete(t, "root", rSusp.Token)
		if finalOut != "root done" {
			t.Fatalf("root out = %q, want root done", finalOut)
		}
		// The recorded budget is the derivation the sub-flow boundary made for the leaf call: wall clock and cost from the declared child limits, at the leaf's own depth, one level under the adopted mid run.
		want := types.RunBudget{WallClock: 4 * time.Minute, Cost: 0.2, Depth: 2}
		h3.leaf.mu.Lock()
		got := append([]types.RunBudget(nil), h3.leaf.budgets...)
		h3.leaf.mu.Unlock()
		if len(got) == 0 {
			t.Fatal("resumed leaf drive observed no run budget")
		}
		for i, b := range got {
			if !reflect.DeepEqual(b, want) {
				t.Fatalf("resumed leaf budget[%d] = %+v, want %+v", i, b, want)
			}
		}
	})

	t.Run("flow.chained-resume-keeps-approver", func(t *testing.T) {
		policy := chainApprovalPolicy{scope: "approve:tool", separate: true}
		checkLeaf := func(h *chainHarness, leafSession string, wantApprover types.Principal) {
			t.Helper()
			if ran := h.leaf.ran(); !slices.Equal(ran, []string{"book"}) {
				t.Fatalf("leaf executions = %v, want [book]", ran)
			}
			h.leaf.mu.Lock()
			principals := append([]types.Principal(nil), h.leaf.principals...)
			credentials := append([]string(nil), h.leaf.credentials...)
			approvers := append([]string(nil), h.leaf.approvers...)
			h.leaf.mu.Unlock()
			if len(principals) != 1 || !reflect.DeepEqual(principals[0], nrrOwner) {
				t.Fatalf("leaf principals = %+v, want the originator %+v", principals, nrrOwner)
			}
			if len(credentials) != 1 || credentials[0] != "cred-"+nrrOwner.Subject {
				t.Fatalf("leaf credentials = %v, want cred-%s", credentials, nrrOwner.Subject)
			}
			if len(approvers) != 1 || approvers[0] != wantApprover.Subject {
				t.Fatalf("leaf approvers = %v, want [%s]", approvers, wantApprover.Subject)
			}
			hst, err := h.stores.SessionLog.Load(types.WithPrincipal(context.Background(), nrrOwner), leafSession)
			if err != nil {
				t.Fatalf("load leaf session %s: %v", leafSession, err)
			}
			receipts := 0
			for _, msg := range hst.Messages {
				raw, ok := msg.Meta[ApprovalReceiptKey]
				if !ok {
					continue
				}
				rc, err := decodeReceipt(raw)
				if err != nil {
					t.Fatalf("decode receipt: %v", err)
				}
				receipts++
				if len(rc.Approvers) != 1 || rc.Approvers[0].Subject != wantApprover.Subject {
					t.Fatalf("receipt approvers = %+v, want [%s]", rc.Approvers, wantApprover.Subject)
				}
			}
			if receipts != 1 {
				t.Fatalf("child session carries %d approval receipts, want 1", receipts)
			}
		}
		h := newChainHarness(t, 1, func(o *chainHarnessOpts) {
			o.policy = policy
			o.creds = chainCredentials{}
		})
		_, err := h.midFlow.Invoke(ctx, chainReq{Ask: "book"})
		var susp *types.SuspendError
		if !errors.As(err, &susp) {
			t.Fatalf("invoke err = %v, want SuspendError", err)
		}
		leafToken := h.peek(t, susp.Token).Child
		if leafToken == "" {
			t.Fatal("parent checkpoint carries no child token")
		}
		leafSession := h.peek(t, leafToken).SessionID
		approver := types.Principal{
			Tenant:  nrrOwner.Tenant,
			Subject: "reviewer",
			Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite, "approve:tool"},
		}
		approverCtx := types.WithPrincipal(context.Background(), approver)
		out, rSusp, done := chainStream(t, h.conv(t, "mid").Resume(approverCtx, susp.Token, Approve()))
		if rSusp != nil {
			t.Fatalf("resume surfaced a suspension with token %s", rSusp.Token)
		}
		if !done {
			t.Fatal("resume ended without Done")
		}
		if out != "mid done" {
			t.Fatalf("mid out = %q, want mid done", out)
		}
		checkLeaf(h, leafSession, approver)

		// Crash window: the parent decision was recorded with its own
		// approver, then the resume lease never landed. Recovery forwards
		// that recorded approver to the child while the leaf still runs
		// under the originator identity and records one receipt.
		recordedApprover := types.Principal{
			Tenant:  nrrOwner.Tenant,
			Subject: "recovery-reviewer",
			Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite, "approve:tool"},
		}
		rh := newChainHarness(t, 1, func(o *chainHarnessOpts) {
			o.policy = policy
			o.creds = chainCredentials{}
		})
		_, err = rh.midFlow.Invoke(ctx, chainReq{Ask: "book"})
		var rsusp *types.SuspendError
		if !errors.As(err, &rsusp) {
			t.Fatalf("recovery invoke err = %v, want SuspendError", err)
		}
		parentCp := rh.peek(t, rsusp.Token)
		if parentCp.Child == "" {
			t.Fatal("recovered parent checkpoint carries no child token")
		}
		if parentCp.RunID == "" {
			t.Fatal("recovered parent checkpoint carries no run id")
		}
		recLeafSession := rh.peek(t, parentCp.Child).SessionID
		in := Approve()
		in.Approver = &recordedApprover
		if _, err := rh.stores.Checkpoints.Consume(context.Background(), rsusp.Token, in); err != nil {
			t.Fatalf("record parent decision: %v", err)
		}
		if err := rh.convStack().Recover(context.Background(), 5); err != nil {
			t.Fatalf("recover recorded parent decision: %v", err)
		}
		if row := rh.runRow(t, parentCp.RunID); row.State != stores.Finished {
			t.Fatalf("recovered parent run state = %v, want Finished", row.State)
		}
		checkLeaf(rh, recLeafSession, recordedApprover)
	})

	t.Run("subflows.multicall-child-suspension-resumes", func(t *testing.T) {
		sibling := &chainSiblingTool{}
		queued := &chainQueuedTool{}
		h := newChainHarness(t, 1, func(o *chainHarnessOpts) {
			o.midSteps = []types.ToolUse{
				{ID: "s1", Name: "sibling_leaf", Args: jsontext.Value(`{"ask":"side"}`)},
				{ID: "m1", Name: "leaf", Args: jsontext.Value(`{"ask":"book"}`)},
				{ID: "q1", Name: "queued_leaf", Args: jsontext.Value(`{"ask":"queued"}`)},
			}
			o.midBatch = true
			o.midTools = []types.Tool{sibling, queued}
		})
		_, err := h.midFlow.Invoke(ctx, chainReq{Ask: "book"})
		var susp *types.SuspendError
		if !errors.As(err, &susp) || susp.Token == "" {
			t.Fatalf("invoke err = %v, want SuspendError with a token", err)
		}
		midCp := h.peek(t, susp.Token)
		if midCp.Child == "" {
			t.Fatal("middle checkpoint carries no child token")
		}
		_, st, derr := decodeCheckpoint(midCp, runtime.NewNative(), "mid")
		if derr != nil {
			t.Fatalf("decode middle checkpoint: %v", derr)
		}
		rec, rerr := decodeNativeBackend(st)
		if rerr != nil {
			t.Fatalf("decode driver record: %v", rerr)
		}
		if rec.Driver == nil || rec.Driver.Batch == nil {
			t.Fatalf("middle driver record = %+v, want a batch continuation", rec.Driver)
		}
		batch := rec.Driver.Batch
		if batch.SuspendedCall != "m1" {
			t.Fatalf("suspended call = %q, want m1 (the child call, not position 0)", batch.SuspendedCall)
		}
		if len(batch.Results) != 3 || batch.Results[0].ID != "s1" || batch.Results[0].Outcome != types.Succeeded {
			t.Fatalf("batch results = %+v, want settled s1 sibling in slot 0", batch.Results)
		}
		if batch.Results[1].ID != "" {
			t.Fatalf("suspended slot = %+v, want unresolved m1 without a placeholder", batch.Results[1])
		}
		if batch.Results[2].ID != "" {
			t.Fatalf("queued slot = %+v, want unresolved q1 without a placeholder", batch.Results[2])
		}
		if len(st.Pending) != 2 || st.Pending[0].ID != "m1" || st.Pending[1].ID != "q1" {
			t.Fatalf("pending queue = %+v, want suspended m1 then queued q1", st.Pending)
		}
		if ran := sibling.ran(); !slices.Equal(ran, []string{"side"}) {
			t.Fatalf("sibling executions = %v, want [side]", ran)
		}
		if ran := queued.ran(); len(ran) != 0 {
			t.Fatalf("queued executions = %v, want none before approval", ran)
		}
		hst, err := h.stores.SessionLog.Load(nrrCtx(), midCp.SessionID)
		if err != nil {
			t.Fatalf("load middle session: %v", err)
		}
		results := map[string]int{}
		for _, msg := range hst.Messages {
			for _, b := range msg.Blocks {
				if tr, ok := b.(types.ToolResult); ok {
					results[tr.ID]++
				}
			}
		}
		if results["s1"] != 1 || results["m1"] != 0 || results["q1"] != 0 {
			t.Fatalf("middle session results while suspended = %v, want s1 once and no m1 or q1 placeholder", results)
		}

		_, susp2, done := chainStream(t, h.conv(t, "mid").Resume(nrrCtx(), susp.Token, Approve()))
		if done {
			t.Fatal("first resume completed past the queued approval")
		}
		if susp2 == nil || susp2.Token == "" || susp2.Reason != types.HumanApproval {
			t.Fatalf("first resume suspension = %+v, want queued HumanApproval with token", susp2)
		}
		if _, ok := susp2.Payload.(permission.ApprovalRequest); !ok {
			t.Fatalf("queued suspension payload type = %T, want ApprovalRequest", susp2.Payload)
		}
		if susp2.Token == susp.Token {
			t.Fatal("queued suspension reused the consumed token")
		}
		queuedCp := h.peek(t, susp2.Token)
		_, qst, qerr := decodeCheckpoint(queuedCp, runtime.NewNative(), "mid")
		if qerr != nil {
			t.Fatalf("decode queued checkpoint: %v", qerr)
		}
		qrec, qderr := decodeNativeBackend(qst)
		if qderr != nil {
			t.Fatalf("decode queued driver record: %v", qderr)
		}
		if qrec.Driver == nil || qrec.Driver.Batch == nil {
			t.Fatalf("queued driver record = %+v, want a batch continuation", qrec.Driver)
		}
		qbatch := qrec.Driver.Batch
		if qbatch.SuspendedCall != "" {
			t.Fatalf("queued suspended call = %q, want cleared after settling m1", qbatch.SuspendedCall)
		}
		if qbatch.Ready {
			t.Fatal("queued tail marked ready without approval")
		}
		if len(qbatch.Results) != 3 || qbatch.Results[0].ID != "s1" || qbatch.Results[1].ID != "m1" || qbatch.Results[1].Outcome != types.Succeeded || qbatch.Results[2].ID != "" {
			t.Fatalf("queued batch results = %+v, want settled s1 and m1 with unresolved q1", qbatch.Results)
		}
		if len(qst.Pending) != 1 || qst.Pending[0].ID != "q1" {
			t.Fatalf("queued pending queue = %+v, want only q1", qst.Pending)
		}
		if ran := h.leaf.ran(); !slices.Equal(ran, []string{"book"}) {
			t.Fatalf("leaf executions after first resume = %v, want [book]", ran)
		}
		if ran := sibling.ran(); !slices.Equal(ran, []string{"side"}) {
			t.Fatalf("sibling executions after first resume = %v, want [side] once", ran)
		}
		if ran := queued.ran(); len(ran) != 0 {
			t.Fatalf("queued executions after first resume = %v, want none before approval", ran)
		}
		hst, err = h.stores.SessionLog.Load(nrrCtx(), midCp.SessionID)
		if err != nil {
			t.Fatalf("reload middle session after first resume: %v", err)
		}
		results = map[string]int{}
		for _, msg := range hst.Messages {
			for _, b := range msg.Blocks {
				if tr, ok := b.(types.ToolResult); ok {
					results[tr.ID]++
				}
			}
		}
		if results["s1"] != 1 || results["m1"] != 1 || results["q1"] != 0 {
			t.Fatalf("middle session results after first resume = %v, want s1 and m1 once each and no q1", results)
		}

		out, susp3, done := chainStream(t, h.conv(t, "mid").Resume(nrrCtx(), susp2.Token, Approve()))
		if susp3 != nil || !done || out != "mid done" {
			t.Fatalf("second resume = out %q susp %+v done %v, want mid done", out, susp3, done)
		}
		if ran := h.leaf.ran(); !slices.Equal(ran, []string{"book"}) {
			t.Fatalf("leaf executions = %v, want [book]", ran)
		}
		if ran := sibling.ran(); !slices.Equal(ran, []string{"side"}) {
			t.Fatalf("sibling executions after resume = %v, want [side] once", ran)
		}
		if ran := queued.ran(); !slices.Equal(ran, []string{"queued"}) {
			t.Fatalf("queued executions after resume = %v, want [queued] once", ran)
		}
		gotResults := map[string]string{}
		for _, tr := range h.midModel.lastResults() {
			if len(tr.Content) == 1 {
				if tb, ok := tr.Content[0].(types.Text); ok {
					gotResults[tr.ID] = tb.Text
				}
			}
		}
		if len(gotResults) != 3 || gotResults["s1"] != "sibling:side" || gotResults["m1"] != `"leaf done"` || gotResults["q1"] != "queued:queued" {
			t.Fatalf("parent model results = %v, want s1 sibling:side, m1 %q and q1 queued:queued", gotResults, `"leaf done"`)
		}
		hst, err = h.stores.SessionLog.Load(nrrCtx(), midCp.SessionID)
		if err != nil {
			t.Fatalf("reload middle session: %v", err)
		}
		results = map[string]int{}
		for _, msg := range hst.Messages {
			for _, b := range msg.Blocks {
				if tr, ok := b.(types.ToolResult); ok {
					results[tr.ID]++
				}
			}
		}
		if results["s1"] != 1 || results["m1"] != 1 || results["q1"] != 1 {
			t.Fatalf("middle session results after resume = %v, want s1, m1 and q1 once each", results)
		}
		if row := h.runRow(t, midCp.RunID); row.State != stores.Finished {
			t.Fatalf("middle run state = %v, want Finished", row.State)
		}
	})

	t.Run("approved child suspension keeps queued sibling", func(t *testing.T) {
		sibling := &chainSiblingTool{}
		queued := &chainQueuedTool{}
		leafEffect := types.SideEffect
		h := newChainHarness(t, 1, func(o *chainHarnessOpts) {
			o.midSteps = []types.ToolUse{
				{ID: "s1", Name: "sibling_leaf", Args: jsontext.Value(`{"ask":"side"}`)},
				{ID: "m1", Name: "leaf", Args: jsontext.Value(`{"ask":"book"}`)},
				{ID: "q1", Name: "queued_leaf", Args: jsontext.Value(`{"ask":"queued"}`)},
			}
			o.midBatch = true
			o.midTools = []types.Tool{sibling, queued}
			o.leafEffect = &leafEffect
		})
		_, err := h.midFlow.Invoke(ctx, chainReq{Ask: "book"})
		var susp *types.SuspendError
		if !errors.As(err, &susp) || susp.Token == "" {
			t.Fatalf("invoke err = %v, want SuspendError with a token", err)
		}
		firstCp := h.peek(t, susp.Token)
		if firstCp.Child != "" {
			t.Fatalf("first checkpoint child = %q, want empty before the child runs", firstCp.Child)
		}
		if ran := sibling.ran(); !slices.Equal(ran, []string{"side"}) {
			t.Fatalf("sibling executions = %v, want [side]", ran)
		}
		if ran := h.leaf.ran(); len(ran) != 0 {
			t.Fatalf("leaf executions before approval = %v, want none", ran)
		}

		_, childSusp, done := chainStream(t, h.conv(t, "mid").Resume(nrrCtx(), susp.Token, Approve()))
		if done {
			t.Fatal("approving the child call completed past its own ask")
		}
		if childSusp == nil || childSusp.Token == "" {
			t.Fatalf("approved child suspension = %+v, want a child token", childSusp)
		}
		childCp := h.peek(t, childSusp.Token)
		if childCp.Child == "" {
			t.Fatal("parent checkpoint carries no child token after the approved call suspended")
		}
		_, cst, derr := decodeCheckpoint(childCp, runtime.NewNative(), "mid")
		if derr != nil {
			t.Fatalf("decode child-suspended checkpoint: %v", derr)
		}
		crec, cerr := decodeNativeBackend(cst)
		if cerr != nil {
			t.Fatalf("decode child-suspended driver record: %v", cerr)
		}
		if crec.Driver == nil || crec.Driver.Batch == nil {
			t.Fatalf("child-suspended driver record = %+v, want a batch continuation", crec.Driver)
		}
		if crec.Driver.Batch.SuspendedCall != "m1" {
			t.Fatalf("suspended call = %q, want m1", crec.Driver.Batch.SuspendedCall)
		}
		if len(cst.Pending) != 2 || cst.Pending[0].ID != "m1" || cst.Pending[1].ID != "q1" {
			t.Fatalf("pending queue = %+v, want m1 then q1", cst.Pending)
		}
		if len(crec.Driver.Batch.Results) != 3 || crec.Driver.Batch.Results[0].ID != "s1" ||
			crec.Driver.Batch.Results[0].Outcome != types.Succeeded ||
			crec.Driver.Batch.Results[1].ID != "" || crec.Driver.Batch.Results[2].ID != "" {
			t.Fatalf("batch results = %+v, want settled s1 and unresolved m1 and q1", crec.Driver.Batch.Results)
		}
		if ran := h.leaf.ran(); len(ran) != 0 {
			t.Fatalf("leaf executions while child ask is pending = %v, want none", ran)
		}

		_, queuedSusp, done := chainStream(t, h.conv(t, "mid").Resume(nrrCtx(), childSusp.Token, Approve()))
		if done {
			t.Fatal("approving the child ask completed past the queued sibling")
		}
		if queuedSusp == nil || queuedSusp.Token == "" || queuedSusp.Reason != types.HumanApproval {
			t.Fatalf("queued suspension = %+v, want queued HumanApproval with token", queuedSusp)
		}
		if _, ok := queuedSusp.Payload.(permission.ApprovalRequest); !ok {
			t.Fatalf("queued suspension payload type = %T, want ApprovalRequest", queuedSusp.Payload)
		}
		if ran := h.leaf.ran(); !slices.Equal(ran, []string{"book"}) {
			t.Fatalf("leaf executions after child approval = %v, want [book]", ran)
		}
		if ran := queued.ran(); len(ran) != 0 {
			t.Fatalf("queued executions before its approval = %v, want none", ran)
		}
		queuedCp := h.peek(t, queuedSusp.Token)
		_, qst, qerr := decodeCheckpoint(queuedCp, runtime.NewNative(), "mid")
		if qerr != nil {
			t.Fatalf("decode queued checkpoint: %v", qerr)
		}
		qrec, qderr := decodeNativeBackend(qst)
		if qderr != nil {
			t.Fatalf("decode queued driver record: %v", qderr)
		}
		if qrec.Driver == nil || qrec.Driver.Batch == nil || qrec.Driver.Batch.SuspendedCall != "" {
			t.Fatalf("queued driver record = %+v, want no suspended call once m1 settled", qrec.Driver)
		}
		if len(qst.Pending) != 1 || qst.Pending[0].ID != "q1" {
			t.Fatalf("queued pending queue = %+v, want only q1", qst.Pending)
		}
		if len(qrec.Driver.Batch.Results) != 3 || qrec.Driver.Batch.Results[0].ID != "s1" ||
			qrec.Driver.Batch.Results[1].ID != "m1" || qrec.Driver.Batch.Results[1].Outcome != types.Succeeded ||
			qrec.Driver.Batch.Results[2].ID != "" {
			t.Fatalf("queued batch results = %+v, want settled s1 and m1 with unresolved q1", qrec.Driver.Batch.Results)
		}

		out, finalSusp, done := chainStream(t, h.conv(t, "mid").Resume(nrrCtx(), queuedSusp.Token, Approve()))
		if finalSusp != nil || !done || out != "mid done" {
			t.Fatalf("final resume = out %q susp %+v done %v, want mid done", out, finalSusp, done)
		}
		if ran := sibling.ran(); !slices.Equal(ran, []string{"side"}) {
			t.Fatalf("sibling executions after resume = %v, want [side] once", ran)
		}
		if ran := h.leaf.ran(); !slices.Equal(ran, []string{"book"}) {
			t.Fatalf("leaf executions after resume = %v, want [book] once", ran)
		}
		if ran := queued.ran(); !slices.Equal(ran, []string{"queued"}) {
			t.Fatalf("queued executions after resume = %v, want [queued] once", ran)
		}
		if row := h.runRow(t, firstCp.RunID); row.State != stores.Finished {
			t.Fatalf("middle run state = %v, want Finished", row.State)
		}
	})
}
