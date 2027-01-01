package gohan

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"iter"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/limit"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

var (
	nrrOwner = types.Principal{Subject: "owner", Tenant: "t1"}
	nrrCtx   = func() context.Context {
		return types.WithPrincipal(context.Background(), nrrOwner)
	}
)

// bookTool is a SideEffect tool: the default batch gate asks for it, so
// the run suspends on HumanApproval before the first execution.
type bookTool struct {
	mu     sync.Mutex
	ranID  []string
	scopes []string
}

func (b *bookTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "book", Effect: types.SideEffect, RequiredScopes: b.scopes}
}

func (b *bookTool) Call(_ context.Context, args jsontext.Value) (types.ToolResult, error) {
	var in struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(args, &in)
	b.record(in.ID)
	return types.ToolResult{Content: []types.Block{types.Text{Text: "booked"}}, Outcome: types.Succeeded}, nil
}

func (b *bookTool) record(id string) {
	b.mu.Lock()
	b.ranID = append(b.ranID, id)
	b.mu.Unlock()
}

func (b *bookTool) ran() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.ranID...)
}

type nrrAllowPolicy struct{}

func (nrrAllowPolicy) ApprovalPolicy(context.Context, types.RiskTier, string, bool) (permission.ApprovalPolicy, error) {
	return permission.ApprovalPolicy{}, nil
}

// costRecordingMW observes the ledger the resumed drive carries in its
// context at each model call.
type costRecordingMW struct {
	mu  sync.Mutex
	saw []float64
}

func (m *costRecordingMW) middleware() types.ModelMiddleware {
	return func(next types.ModelFunc) types.ModelFunc {
		return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			if ls, ok := chains.LimitsStateFrom(ctx); ok {
				m.mu.Lock()
				m.saw = append(m.saw, ls.Cost())
				m.mu.Unlock()
			}
			return next(ctx, req)
		}
	}
}

func (m *costRecordingMW) costs() []float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]float64(nil), m.saw...)
}

// nrrModel scripts the model: one scripted call per tool result the
// history already carries, done after the last one is answered.
type nrrModel struct {
	mu    sync.Mutex
	calls int
	steps []types.ToolUse
}

func (m *nrrModel) Profile() types.ModelProfile {
	return types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}}
}

func (m *nrrModel) Generate(_ context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.mu.Lock()
		m.calls++
		m.mu.Unlock()
		answered := 0
		for _, msg := range req.Messages {
			for _, b := range msg.Blocks {
				if _, ok := b.(types.ToolResult); ok {
					answered++
				}
			}
		}
		if answered >= len(m.steps) {
			yield(types.ModelChunk{Kind: types.DeltaText, Delta: "done"}, nil)
			yield(types.ModelChunk{Finish: types.FinishStop}, nil)
			return
		}
		call := m.steps[answered]
		yield(types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: &call}, nil)
		yield(types.ModelChunk{Finish: types.FinishToolUse}, nil)
	}
}

func (m *nrrModel) reset(steps ...types.ToolUse) {
	m.mu.Lock()
	m.calls = 0
	m.steps = steps
	m.mu.Unlock()
}

// costReportingRuns wraps the runs store so ByID reports the cost the
// record carries, the way a store persisting spend does.
type costReportingRuns struct {
	*stores.MemoryRuns
	cost float64
}

func (s *costReportingRuns) ByID(ctx context.Context, runID string) (stores.Run, error) {
	run, err := s.MemoryRuns.ByID(ctx, runID)
	if err != nil {
		return run, err
	}
	run.Cost = s.cost
	return run, nil
}

// nrrNoteTool is a ReadOnly tool the default gate allows, so its calls
// execute without a suspension.
type nrrNoteTool struct {
	mu     sync.Mutex
	ranID  []string
	scopes []string
}

func (n *nrrNoteTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "note", Effect: types.ReadOnly, RequiredScopes: n.scopes}
}

func (n *nrrNoteTool) Call(_ context.Context, args jsontext.Value) (types.ToolResult, error) {
	var in struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(args, &in)
	n.record(in.ID)
	return types.ToolResult{Content: []types.Block{types.Text{Text: "noted"}}, Outcome: types.Succeeded}, nil
}

func (n *nrrNoteTool) record(id string) {
	n.mu.Lock()
	n.ranID = append(n.ranID, id)
	n.mu.Unlock()
}

func (n *nrrNoteTool) ran() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.ranID...)
}

func nrrStack(t *testing.T, model types.Model, book *bookTool, note *nrrNoteTool, mw *costRecordingMW, runs stores.Runs, extra ...Option) (*Stack, Conversation) {
	t.Helper()
	if runs == nil {
		runs = stores.NewMemoryRuns(
			stores.WithMemoryRunClock(time.Now),
			stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
				p, ok := types.PrincipalFrom(ctx)
				return types.RunInfo{Principal: p}, ok
			}),
		)
	}
	cpOpts := []stores.MemoryCheckpointOption{
		stores.WithMemoryCheckpointClock(time.Now),
		stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
	}
	if cr, ok := runs.(stores.CheckpointRuns); ok {
		cpOpts = append(cpOpts, stores.WithMemoryCheckpointRuns(cr))
	}
	opts := []Option{
		WithStores(stores.Stores{
			SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
			Runs:        runs,
			Checkpoints: stores.NewMemoryCheckpoints(cpOpts...),
		}),
		WithModels(model),
		WithNativeAgent(NativeSpec{
			Request: FlowRequest{Name: "chat"},
			Profile: "native",
			Tools:   []types.Tool{book, note},
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
			},
		}),
	}
	if mw != nil {
		opts = append(opts, WithModelMiddleware(mw.middleware()))
	}
	stack, err := testBuild(append(opts, extra...)...)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	conv, err := NewNativeConversation(stack, "chat",
		WithConversationRuns(runs),
		WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
		WithConversationApprovalPolicy(nrrAllowPolicy{}),
	)
	if err != nil {
		t.Fatalf("new native conversation: %v", err)
	}
	return stack, conv
}

func suspendToken(t *testing.T, conv Conversation) ResumeToken {
	t.Helper()
	var token ResumeToken
	for ev, err := range conv.Send(nrrCtx(), "s1", nlUser("go")) {
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		if s, ok := ev.(types.Suspended); ok {
			token = s.Token
		}
	}
	if token == "" {
		t.Fatal("Send: no suspension")
	}
	return token
}

func nrrBook(id string) types.ToolUse {
	return types.ToolUse{ID: id, Name: "book", Args: jsontext.Value(`{"id":"` + id + `"}`)}
}

func nrrNote(id string) types.ToolUse {
	return types.ToolUse{ID: id, Name: "note", Args: jsontext.Value(`{"id":"` + id + `"}`)}
}

// A single ask suspends as a human approval carrying the persisted
// request: a fresh conversation over the same stores approves it, the
// tool executes exactly once, and the run finishes. Delivered bytes no
// longer stand in for an approval.
func TestNativeResumeSuspendsAgain(t *testing.T) {
	model := &nrrModel{}
	book := &bookTool{}
	note := &nrrNoteTool{}
	stack, conv := nrrStack(t, model, book, note, nil, nil)
	model.reset(nrrBook("c1"))

	var susp types.Suspended
	for ev, err := range conv.Send(nrrCtx(), "s1", nlUser("go")) {
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		if s, ok := ev.(types.Suspended); ok {
			susp = s
		}
	}
	if susp.Token == "" {
		t.Fatal("Send: no suspension")
	}
	if susp.Reason != types.HumanApproval {
		t.Fatalf("reason = %v, want HumanApproval", susp.Reason)
	}
	if _, ok := susp.Payload.(permission.ApprovalRequest); !ok {
		t.Fatalf("payload %T, want permission.ApprovalRequest", susp.Payload)
	}
	if ran := book.ran(); len(ran) != 0 {
		t.Fatalf("tool ran before approval: %v", ran)
	}

	second, err := NewNativeConversation(stack, "chat",
		WithConversationRuns(stack.stores.Runs),
		WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
		WithConversationApprovalPolicy(nrrAllowPolicy{}),
	)
	if err != nil {
		t.Fatalf("second conversation: %v", err)
	}
	var done bool
	for ev, err := range second.Resume(nrrCtx(), susp.Token, Approve()) {
		if err != nil {
			t.Fatalf("Resume: %v", err)
		}
		if _, ok := ev.(types.Done); ok {
			done = true
		}
	}
	if !done {
		t.Error("Resume: no Done event")
	}
	if ran := book.ran(); len(ran) != 1 || ran[0] != "c1" {
		t.Fatalf("book executions after approval: %v, want [c1] once", ran)
	}
}

// The resumed ledger is seeded from the cost the persisted run record
// reports: the model middleware on the resumed drive sees the spent cost
// already in the ledger the fresh run context carries.
func TestNativeResumeSeedsLedgerFromRecord(t *testing.T) {
	runs := &costReportingRuns{MemoryRuns: stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
			p, ok := types.PrincipalFrom(ctx)
			return types.RunInfo{Principal: p}, ok
		}),
	), cost: 0.05}
	model := &nrrModel{}
	book := &bookTool{}
	note := &nrrNoteTool{}
	mw := &costRecordingMW{}
	_, conv := nrrStack(t, model, book, note, mw, runs)
	model.reset(nrrBook("c1"))

	token := suspendToken(t, conv)
	if len(mw.costs()) == 0 || mw.costs()[0] != 0 {
		t.Fatalf("first drive ledger: %v, want 0 at entry", mw.costs())
	}
	for err := range errors_Resume(nrrCtx(), conv, token) {
		t.Fatalf("Resume: %v", err)
	}
	if len(mw.costs()) < 2 {
		t.Fatalf("resume model calls: %d, want at least one resumed call", len(mw.costs()))
	}
	if got := mw.costs()[len(mw.costs())-1]; got < 0.05 {
		t.Fatalf("resumed ledger: got %v, want at least the seeded 0.05", got)
	}
}

// A run whose record reports no usage resumes with an empty ledger: the
// store record is the only seed, and none is invented.
func TestNativeResumeEmptyRecordStartsEmptyLedger(t *testing.T) {
	model := &nrrModel{}
	book := &bookTool{}
	note := &nrrNoteTool{}
	mw := &costRecordingMW{}
	_, conv := nrrStack(t, model, book, note, mw, nil)
	model.reset(nrrBook("c1"))

	token := suspendToken(t, conv)
	for err := range errors_Resume(nrrCtx(), conv, token) {
		t.Fatalf("Resume: %v", err)
	}
	if len(mw.costs()) < 2 {
		t.Fatalf("resume model calls: %d", len(mw.costs()))
	}
	if got := mw.costs()[len(mw.costs())-1]; got != 0 {
		t.Fatalf("resumed ledger: got %v, want the empty 0 an unreported record yields", got)
	}
}

func errors_Resume(ctx context.Context, conv Conversation, token ResumeToken) <-chan error {
	ch := make(chan error, 8)
	go func() {
		defer close(ch)
		for _, err := range conv.Resume(ctx, token, Approve()) {
			if err != nil {
				ch <- err
			}
		}
	}()
	return ch
}

// nrrScopedCtx carries the originator plus the run identity the fresh
// Send's gate reads its principal from. Resume refuses any caller-supplied
// RunInfo, so the resumed drive's identity can only come from the
// checkpoint and the run record.
func nrrScopedCtx(p types.Principal) context.Context {
	return types.WithRunInfo(types.WithPrincipal(context.Background(), p), types.RunInfo{Flow: "chat", Principal: p})
}

// A resumed run carries its restored identity into the gate: the scope
// check reads the checkpoint originator's scopes, so an approved call on a
// scope-guarded tool executes even though the resuming caller carries no
// RunInfo.
func TestNativeResumeRestoresRunIdentity(t *testing.T) {
	owner := types.Principal{Subject: "owner", Tenant: "t1", Scopes: []string{"invoice.send"}}
	model := &nrrModel{}
	book := &bookTool{}
	note := &nrrNoteTool{scopes: []string{"invoice.send"}}
	_, conv := nrrStack(t, model, book, note, nil, nil)
	model.reset(nrrBook("c1"), nrrNote("n2"))

	var token ResumeToken
	for ev, err := range conv.Send(nrrScopedCtx(owner), "s1", nlUser("go")) {
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		if s, ok := ev.(types.Suspended); ok {
			token = s.Token
		}
	}
	if token == "" {
		t.Fatal("Send: no suspension")
	}
	if ran := note.ran(); len(ran) != 0 {
		t.Fatalf("note executions before delivery: %v, want none", ran)
	}

	var done bool
	for ev, err := range conv.Resume(nrrCtx(), token, Approve()) {
		if err != nil {
			t.Fatalf("Resume: %v", err)
		}
		if _, ok := ev.(types.Done); ok {
			done = true
		}
	}
	if !done {
		t.Error("Resume: no Done event")
	}
	if ran := note.ran(); len(ran) != 1 || ran[0] != "n2" {
		t.Fatalf("re-issued call executions after resume: %v, want [n2]", ran)
	}
}

// The restored identity governs the replay, not the caller's: an
// originator whose scopes do not cover the tool is denied on the resumed
// drive even when the suspension was reached under a caller-supplied
// identity that carried the scope.
func TestNativeResumeUnscopedOriginatorDenies(t *testing.T) {
	// The caller supplies a scoped run identity, but the transport
	// principal the checkpoint records as originator carries no scope.
	caller := types.Principal{Subject: "owner", Tenant: "t1", Scopes: []string{"invoice.send"}}
	originator := types.Principal{Subject: "owner", Tenant: "t1"}
	model := &nrrModel{}
	book := &bookTool{}
	note := &nrrNoteTool{scopes: []string{"invoice.send"}}
	_, conv := nrrStack(t, model, book, note, nil, nil)
	model.reset(nrrBook("c1"), nrrNote("n2"))
	sendCtx := types.WithRunInfo(
		types.WithPrincipal(context.Background(), originator),
		types.RunInfo{Flow: "chat", Principal: caller},
	)

	var token ResumeToken
	for ev, err := range conv.Send(sendCtx, "s1", nlUser("go")) {
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		if s, ok := ev.(types.Suspended); ok {
			token = s.Token
		}
	}
	if token == "" {
		t.Fatal("Send: no suspension")
	}

	for ev, err := range conv.Resume(nrrCtx(), token, Approve()) {
		if err != nil {
			t.Fatalf("Resume: %v", err)
		}
		_ = ev
	}
	if ran := note.ran(); len(ran) != 0 {
		t.Fatalf("unscoped originator executions after resume: %v, want none", ran)
	}
}

// A recovered drive re-issues the run's identity from stored state, so the
// gate's scope check sees the restored principal: a call the original run
// was allowed executes on the replay, and an originator without the scope
// is denied rather than granted.
func TestRecoveredDriveRestoresRunIdentity(t *testing.T) {
	setup := func(t *testing.T, scopes []string) (*Stack, *nrrNoteTool, stores.Lease, stores.Run, int64) {
		t.Helper()
		owner := types.Principal{Subject: "owner", Tenant: "t1", Scopes: scopes}
		model := &nrrModel{}
		book := &bookTool{}
		note := &nrrNoteTool{scopes: []string{"invoice.send"}}
		stack, _ := nrrStack(t, model, book, note, nil, nil, WithRecoveryRuntime("chat", runtime.NewNative()))
		ver, err := stack.stores.SessionLog.Append(nrrScopedCtx(owner), "s1", 0, nlUser("go"))
		if err != nil {
			t.Fatalf("seed history: %v", err)
		}
		run := stores.Run{SessionID: "s1", RunID: "r1", Flow: "chat", State: stores.Running, Turn: 1, Seq: 1}
		lease, err := stack.stores.Runs.Start(nrrScopedCtx(owner), run, stores.LeaseTTL)
		if err != nil {
			t.Fatalf("seed run: %v", err)
		}
		return stack, note, lease, run, ver
	}

	t.Run("the replayed call executes under the restored identity", func(t *testing.T) {
		stack, note, lease, run, ver := setup(t, []string{"invoice.send"})
		owner := types.Principal{Subject: "owner", Tenant: "t1", Scopes: []string{"invoice.send"}}
		cp := &stores.Checkpoint{SessionID: "s1", RunID: "r1", Flow: "chat", Originator: owner}
		backend, err := json.Marshal(struct {
			Phase string `json:"phase"`
		}{"batch"})
		if err != nil {
			t.Fatalf("encode phase: %v", err)
		}
		st := runtime.State{Backend: backend, Turn: 1, Pending: []types.ToolUse{nrrNote("n1")}, HistoryVersion: ver}
		rctx, cctx, p, err := stack.recoveryContext(nrrScopedCtx(owner), run, st, cp)
		if err != nil {
			t.Fatalf("recovery context: %v", err)
		}
		if err := stack.driveRecovered(rctx, cctx, lease, run, runtime.NewNative(), st, cp, nil, stores.ResumeInput{}, p, NewPreemptor()); err != nil {
			t.Fatalf("driveRecovered: %v", err)
		}
		if ran := note.ran(); len(ran) != 1 || ran[0] != "n1" {
			t.Fatalf("replayed call executions: %v, want [n1]", ran)
		}
	})

	t.Run("an unscoped identity denies instead of grants", func(t *testing.T) {
		stack, note, lease, run, ver := setup(t, nil)
		owner := types.Principal{Subject: "owner", Tenant: "t1"}
		cp := &stores.Checkpoint{SessionID: "s1", RunID: "r1", Flow: "chat", Originator: owner}
		backend, err := json.Marshal(struct {
			Phase string `json:"phase"`
		}{"batch"})
		if err != nil {
			t.Fatalf("encode phase: %v", err)
		}
		st := runtime.State{Backend: backend, Turn: 1, Pending: []types.ToolUse{nrrNote("n1")}, HistoryVersion: ver}
		rctx, cctx, p, err := stack.recoveryContext(nrrScopedCtx(owner), run, st, cp)
		if err != nil {
			t.Fatalf("recovery context: %v", err)
		}
		if err := stack.driveRecovered(rctx, cctx, lease, run, runtime.NewNative(), st, cp, nil, stores.ResumeInput{}, p, NewPreemptor()); err != nil {
			t.Fatalf("driveRecovered: %v", err)
		}
		if ran := note.ran(); len(ran) != 0 {
			t.Fatalf("unscoped replay executions: %v, want none", ran)
		}
	})
}

// errEncode marks the injected failing encoder of the encode-error tests.
var errEncode = errors.New("encode backend down")

// encodeOn replaces the stack's driver-record encoder with a delegate
// that fails on call failOn only, so a nested chain fails exactly one
// level's continuation.
func encodeOn(stack *Stack, failOn int) {
	var mu sync.Mutex
	calls := 0
	stack.encodeBackend = func(b nativeBackend) (json.RawMessage, error) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == failOn {
			return nil, errEncode
		}
		return encodeNativeBackend(b)
	}
}

func nrrNotices(t *testing.T, runs *stores.MemoryRuns) []types.RunNotice {
	t.Helper()
	out, err := runs.Notices(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// nrrNotice returns the first notice of the kind whose session passes
// the filter, or fails the test with every notice printed.
func nrrNotice(t *testing.T, ns []types.RunNotice, want types.NoticeKind, session func(string) bool) types.RunNotice {
	t.Helper()
	for _, n := range ns {
		if n.Kind == want && (session == nil || session(n.SessionID)) {
			return n
		}
	}
	t.Fatalf("notices %+v: want a %v notice", ns, want)
	return types.RunNotice{}
}

func nrrOwnedRuns() *stores.MemoryRuns {
	return stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
			p, ok := types.PrincipalFrom(ctx)
			return types.RunInfo{Principal: p}, ok
		}),
	)
}

// A suspended batch whose driver record fails to encode ends the run
// failed: the encode error surfaces as an ordinary failure, never as an
// actionable suspension, and no checkpoint token stays behind.
func TestSuspendedBatchEncodeError(t *testing.T) {
	t.Run("runtime.suspended-batch-encode-error-surfaces", func(t *testing.T) {
		t.Run("gate-ask-terminal-failure", func(t *testing.T) {
			model := &nrrModel{}
			book := &bookTool{}
			runs := nrrOwnedRuns()
			stack, conv := nrrStack(t, model, book, &nrrNoteTool{}, nil, runs)
			model.reset(nrrBook("c1"))
			stack.encodeBackend = func(nativeBackend) (json.RawMessage, error) { return nil, errEncode }

			var susp bool
			var sendErr error
			for ev, err := range conv.Send(nrrCtx(), "s1", nlUser("go")) {
				if err != nil {
					sendErr = err
					continue
				}
				if _, ok := ev.(types.Suspended); ok {
					susp = true
				}
			}
			if susp {
				t.Fatal("Send yielded a suspension for a failed continuation encode")
			}
			if sendErr == nil {
				t.Fatal("Send ended without an error")
			}
			if !errors.Is(sendErr, errEncode) {
				t.Fatalf("err = %v: want the encode cause", sendErr)
			}
			if _, isSusp := errors.AsType[*types.SuspendError](sendErr); isSusp {
				t.Fatal("err is a SuspendError: the encode failure must stay terminal")
			}
			if !strings.Contains(sendErr.Error(), "human_approval") {
				t.Fatalf("err = %v: want the suspension reason in the text", sendErr)
			}
			if ran := book.ran(); len(ran) != 0 {
				t.Fatalf("book executions %v: want none before approval", ran)
			}
			failed := nrrNotice(t, nrrNotices(t, runs), types.NoticeFailed, nil)
			row, err := runs.ByID(context.Background(), failed.RunID)
			if err != nil {
				t.Fatal(err)
			}
			if row.State != stores.Failed {
				t.Fatalf("run state %v: want Failed", row.State)
			}
			cps := stack.stores.Checkpoints.(*stores.MemoryCheckpoints)
			if _, _, err := cps.PendingInput(context.Background(), failed.RunID); err == nil {
				t.Fatal("the failed run parked a checkpoint token")
			}
			ready, err := cps.ResumeReady(context.Background(), 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(ready) != 0 {
				t.Fatalf("ResumeReady %+v: want none", ready)
			}
		})

		t.Run("production-encoder-maps-checkpoint-incompatible", func(t *testing.T) {
			model := &nrrModel{}
			runs := nrrOwnedRuns()
			stack, conv := nrrStack(t, model, &bookTool{}, &nrrNoteTool{}, nil, runs)
			model.reset(nrrBook("c1"))
			stack.encodeBackend = func(nativeBackend) (json.RawMessage, error) {
				return encodeNativeBackend(nativeBackend{
					Phase: "batch",
					Driver: &nativeProgress{
						Version: nativeProgressVersion,
						Batch: &nativeBatchContinuation{Results: []types.ToolResult{{
							Content: []types.Block{types.Raw{Value: math.NaN()}},
						}}},
					},
				})
			}
			var sendErr error
			for _, err := range conv.Send(nrrCtx(), "s1", nlUser("go")) {
				if err != nil {
					sendErr = err
				}
			}
			if sendErr == nil {
				t.Fatal("Send ended without an error")
			}
			if !errors.Is(sendErr, types.ErrCheckpointIncompatible) {
				t.Fatalf("err = %v: want the checkpoint-incompatible cause", sendErr)
			}
			if prob := types.ProblemOf(sendErr); prob.Code != types.CodeCheckpointIncompat || prob.Status != 409 {
				t.Fatalf("problem code %q status %d: want checkpoint_incompatible 409", prob.Code, prob.Status)
			}
			if _, isSusp := errors.AsType[*types.SuspendError](sendErr); isSusp {
				t.Fatal("err is a SuspendError: the encode failure must stay terminal")
			}
		})

		t.Run("nested-child-fails-parent-gets-ordinary-result", func(t *testing.T) {
			h := newChainHarness(t, 2)
			encodeOn(h.midFlow.stack, 1)
			ctx := types.WithPrincipal(t.Context(), nrrOwner)
			_, susp, done, err := streamChain(h.conv(t, "root").Send(ctx, "s-enc-child", nlUser("go")))
			if err != nil {
				t.Fatal(err)
			}
			if susp != nil {
				t.Fatalf("suspension %+v: want an ordinary failed sub-flow result", susp)
			}
			if !done {
				t.Fatal("root stream ended without Done")
			}
			ready, err := h.cps.ResumeReady(t.Context(), 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(ready) != 0 {
				t.Fatalf("ResumeReady %+v: want none", ready)
			}
			runs := h.stores.Runs.(*stores.MemoryRuns)
			ns := nrrNotices(t, runs)
			for _, n := range ns {
				if n.Kind == types.NoticeSuspended {
					t.Fatalf("notices %+v: want no suspended notice", ns)
				}
			}
			failed := nrrNotice(t, ns, types.NoticeFailed, nil)
			row, err := runs.ByID(t.Context(), failed.RunID)
			if err != nil {
				t.Fatal(err)
			}
			if row.State != stores.Failed {
				t.Fatalf("run state %v: want Failed", row.State)
			}
			if _, _, err := h.cps.PendingInput(t.Context(), failed.RunID); err == nil {
				t.Fatal("the failed child parked a checkpoint token")
			}
		})

		t.Run("nested-parent-fails-preserves-child-token", func(t *testing.T) {
			h := newChainHarness(t, 2)
			encodeOn(h.midFlow.stack, 2)
			ctx := types.WithPrincipal(t.Context(), nrrOwner)
			_, susp, done, err := streamChain(h.conv(t, "root").Send(ctx, "s-enc-root", nlUser("go")))
			if err != nil {
				t.Fatal(err)
			}
			if susp != nil {
				t.Fatalf("suspension %+v: want an ordinary failed sub-flow result", susp)
			}
			if !done {
				t.Fatal("root stream ended without Done")
			}
			runs := h.stores.Runs.(*stores.MemoryRuns)
			ns := nrrNotices(t, runs)
			midCount, rootCount, leafCount := 0, 0, 0
			var mid, root, leaf types.RunNotice
			for _, n := range ns {
				switch {
				case n.Kind == types.NoticeFailed && strings.HasSuffix(n.SessionID, "-mid"):
					mid, midCount = n, midCount+1
				case n.Kind == types.NoticeFinished && n.SessionID == "s-enc-root":
					root, rootCount = n, rootCount+1
				case n.Kind == types.NoticeSuspended && n.Reason == "HumanApproval":
					leaf, leafCount = n, leafCount+1
				}
			}
			if midCount != 1 || rootCount != 1 || leafCount != 1 {
				t.Fatalf("notices %+v: want one failed -mid notice, one finished s-enc-root notice and one suspended notice", ns)
			}
			for _, w := range []struct {
				n    types.RunNotice
				want stores.RunState
			}{
				{mid, stores.Failed},
				{root, stores.Finished},
				{leaf, stores.Suspended},
			} {
				row, err := runs.ByID(t.Context(), w.n.RunID)
				if err != nil {
					t.Fatal(err)
				}
				if row.State != w.want {
					t.Fatalf("run %s state %v: want %v", w.n.RunID, row.State, w.want)
				}
			}
			tok, err := runs.SuspensionToken(t.Context(), leaf.RunID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.cps.Peek(t.Context(), tok); err != nil {
				t.Fatalf("peek the parked child token: %v", err)
			}
			ready, err := h.cps.ResumeReady(t.Context(), 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(ready) != 0 {
				t.Fatalf("ResumeReady %+v: want none, the parked token is unconsumed", ready)
			}
			for _, n := range []types.RunNotice{mid, root} {
				if _, _, err := h.cps.PendingInput(t.Context(), n.RunID); err == nil {
					t.Fatalf("run %s parked a checkpoint token", n.RunID)
				}
			}
		})

		t.Run("nested-failing-level-is-terminal", func(t *testing.T) {
			h := newChainHarness(t, 1)
			encodeOn(h.midFlow.stack, 2)
			ctx := types.WithPrincipal(t.Context(), nrrOwner)
			_, susp, _, streamErr := streamChain(h.conv(t, "mid").Send(ctx, "s-enc-mid", nlUser("go")))
			if streamErr == nil {
				t.Fatal("mid stream ended without an error")
			}
			if susp != nil {
				t.Fatalf("suspension %+v: the failure must stay terminal", susp)
			}
			if !errors.Is(streamErr, errEncode) {
				t.Fatalf("err = %v: want the encode cause", streamErr)
			}
			if _, isSusp := errors.AsType[*types.SuspendError](streamErr); isSusp {
				t.Fatal("err is a SuspendError: the encode failure must stay terminal")
			}
			if !strings.Contains(streamErr.Error(), "human_approval") {
				t.Fatalf("err = %v: want the suspension reason in the text", streamErr)
			}
			if strings.Contains(streamErr.Error(), "book") {
				t.Fatalf("err = %v: want no leaf ask payload in the text", streamErr)
			}
			runs := h.stores.Runs.(*stores.MemoryRuns)
			ns := nrrNotices(t, runs)
			leafCount := 0
			var leaf types.RunNotice
			for _, n := range ns {
				if n.Kind == types.NoticeSuspended && n.Reason == "HumanApproval" {
					leaf, leafCount = n, leafCount+1
				}
			}
			if leafCount != 1 {
				t.Fatalf("notices %+v: want one parked child ask notice", ns)
			}
			mid := nrrNotice(t, ns, types.NoticeFailed, func(s string) bool { return s == "s-enc-mid" })
			tok, tokErr := runs.SuspensionToken(t.Context(), leaf.RunID)
			if tokErr != nil {
				t.Fatal(tokErr)
			}
			if strings.Contains(streamErr.Error(), string(tok)) {
				t.Fatalf("err = %v: want no child token in the text", streamErr)
			}
			row, err := runs.ByID(t.Context(), mid.RunID)
			if err != nil {
				t.Fatal(err)
			}
			if row.State != stores.Failed {
				t.Fatalf("run state %v: want Failed", row.State)
			}
			leafRow, err := runs.ByID(t.Context(), leaf.RunID)
			if err != nil {
				t.Fatal(err)
			}
			if leafRow.State != stores.Suspended {
				t.Fatalf("leaf run state %v: want Suspended", leafRow.State)
			}
			if _, err := h.cps.Peek(t.Context(), tok); err != nil {
				t.Fatalf("peek the parked child token: %v", err)
			}
			if _, _, err := h.cps.PendingInput(t.Context(), mid.RunID); err == nil {
				t.Fatal("the failed mid run parked a checkpoint token")
			}
		})
	})
}

// rowFailRuns fails the by-id read a resume seeds from while every other
// surface stays live: the store records spend and fences leases, and the
// outage clears on demand.
type rowFailRuns struct {
	*stores.MemoryRuns
	mu   sync.Mutex
	fail bool
}

func (s *rowFailRuns) ByID(ctx context.Context, runID string) (stores.Run, error) {
	s.mu.Lock()
	fail := s.fail
	s.mu.Unlock()
	if fail {
		return stores.Run{}, errors.New("row store down")
	}
	return s.MemoryRuns.ByID(ctx, runID)
}

func (s *rowFailRuns) setFail(fail bool) {
	s.mu.Lock()
	s.fail = fail
	s.mu.Unlock()
}

func rowFailRunsStore() *rowFailRuns {
	return &rowFailRuns{MemoryRuns: stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
			p, ok := types.PrincipalFrom(ctx)
			return types.RunInfo{Principal: p}, ok
		}),
	)}
}

// recorderOnlyRuns records spend and fences resume leases but carries no
// by-id read: the run row takes writes, never a resume seed read.
type recorderOnlyRuns struct {
	stores.Runs
	mem *stores.MemoryRuns
}

func newRecorderOnlyRuns() recorderOnlyRuns {
	mem := stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
			p, ok := types.PrincipalFrom(ctx)
			return types.RunInfo{Principal: p}, ok
		}),
	)
	return recorderOnlyRuns{Runs: mem, mem: mem}
}

func (r recorderOnlyRuns) RecordSpend(ctx context.Context, l stores.Lease, cost float64, tokens int64) error {
	return r.mem.RecordSpend(ctx, l, cost, tokens)
}

func (r recorderOnlyRuns) SuspensionToken(ctx context.Context, runID string) (types.ResumeToken, error) {
	return r.mem.SuspensionToken(ctx, runID)
}

func (r recorderOnlyRuns) ResumingCheckpoint(ctx context.Context, runID string, t types.ResumeToken, ttl time.Duration) (stores.Lease, error) {
	return r.mem.ResumingCheckpoint(ctx, runID, t, ttl)
}

// fenceOnlyRuns fences resume leases but carries neither the spend
// recorder nor the by-id read: the store never records spend and never
// answers a seed read.
type fenceOnlyRuns struct {
	stores.Runs
	mem *stores.MemoryRuns
}

func newFenceOnlyRuns() fenceOnlyRuns {
	mem := stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
			p, ok := types.PrincipalFrom(ctx)
			return types.RunInfo{Principal: p}, ok
		}),
	)
	return fenceOnlyRuns{Runs: mem, mem: mem}
}

func (r fenceOnlyRuns) SuspensionToken(ctx context.Context, runID string) (types.ResumeToken, error) {
	return r.mem.SuspensionToken(ctx, runID)
}

func (r fenceOnlyRuns) ResumingCheckpoint(ctx context.Context, runID string, t types.ResumeToken, ttl time.Duration) (stores.Lease, error) {
	return r.mem.ResumingCheckpoint(ctx, runID, t, ttl)
}

func seedTallyOpts() []Option {
	return []Option{
		WithModelMiddleware(limit.Limits(types.RunLimits{}, types.Pricing{})),
		WithLimits("chat", tokenBudgetLimits(1000)),
	}
}

func newSeedTallyStores(runs stores.Runs) (stores.Stores, *stores.MemoryEventLog) {
	cpOpts := []stores.MemoryCheckpointOption{
		stores.WithMemoryCheckpointClock(time.Now),
		stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
	}
	if cr, ok := runs.(stores.CheckpointRuns); ok {
		cpOpts = append(cpOpts, stores.WithMemoryCheckpointRuns(cr))
	}
	st := stores.Stores{
		SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
		Runs:        runs,
		Checkpoints: stores.NewMemoryCheckpoints(cpOpts...),
	}
	events := stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))
	return st, events
}

func peekRowSeed(t *testing.T, stack *Stack, token ResumeToken) *int64 {
	t.Helper()
	cp, err := stack.stores.Checkpoints.(stores.CheckpointResumer).Peek(t.Context(), token)
	if err != nil {
		t.Fatalf("Peek: %v", err)
	}
	env, _, err := decodeCheckpointBindings(cp, "chat")
	if err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	return env.RowTokens
}

func stripRowSeed(t *testing.T, stack *Stack, token ResumeToken) {
	t.Helper()
	resumer := stack.stores.Checkpoints.(stores.CheckpointResumer)
	cp, err := resumer.Peek(t.Context(), token)
	if err != nil {
		t.Fatalf("Peek: %v", err)
	}
	env, _, err := decodeCheckpointBindings(cp, "chat")
	if err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if env.RowTokens == nil {
		t.Fatal("decode envelope: no pinned seed to strip")
	}
	env.RowTokens = nil
	env.RowCost = nil
	data, err := encodeCheckpoint(env)
	if err != nil {
		t.Fatalf("encode legacy envelope: %v", err)
	}
	next := cp
	next.Data = data
	if err := resumer.UpdatePending(t.Context(), token, cp, next); err != nil {
		t.Fatalf("strip seed: %v", err)
	}
}

func resumeAbortValue(t *testing.T, conv Conversation, token ResumeToken) float64 {
	t.Helper()
	var resumeErr error
	for _, err := range conv.Resume(nrrCtx(), token, Approve()) {
		if err != nil {
			resumeErr = err
		}
	}
	var over *types.LimitExceededError
	if !errors.As(resumeErr, &over) || over.Limit != "MaxTotalTokens" {
		t.Fatalf("resume err = %v, want *LimitExceededError{Limit: MaxTotalTokens}", resumeErr)
	}
	return over.Value
}

// A transient row read outage must not reset the tally: a checkpoint with
// a captured seed, a captured zero included, resumes across the failing
// read and the replay completes.
func TestNativeResumeCapturedZeroSeedOutlivesRowReadFailure(t *testing.T) {
	runs := rowFailRunsStore()
	model := &nrrModel{}
	book := &bookTool{}
	note := &nrrNoteTool{}
	stack, conv := nrrStack(t, model, book, note, nil, runs)
	model.reset(nrrBook("c1"))

	token := suspendToken(t, conv)
	runs.setFail(true)

	if seed := peekRowSeed(t, stack, token); seed == nil || *seed != 0 {
		t.Fatalf("envelope row seed = %v, want a captured zero", seed)
	}

	var done bool
	for ev, err := range conv.Resume(nrrCtx(), token, Approve()) {
		if err != nil {
			t.Fatalf("Resume: %v", err)
		}
		if _, ok := ev.(types.Done); ok {
			done = true
		}
	}
	if !done {
		t.Fatal("Resume: no Done event")
	}
	if ran := book.ran(); len(ran) != 1 || ran[0] != "c1" {
		t.Fatalf("book executions: %v, want [c1] once", ran)
	}
}

// A legacy envelope reads the run row for its seed: a transient read
// failure refuses the resume before the token is consumed, and the same
// token completes once the store answers again.
func TestNativeResumeLegacySeedRefusesFailingRowRead(t *testing.T) {
	runs := rowFailRunsStore()
	model := &nrrModel{}
	book := &bookTool{}
	note := &nrrNoteTool{}
	stack, conv := nrrStack(t, model, book, note, nil, runs)
	model.reset(nrrBook("c1"))

	token := suspendToken(t, conv)
	stripRowSeed(t, stack, token)

	runs.setFail(true)
	refused := false
	for _, err := range conv.Resume(nrrCtx(), token, Approve()) {
		if err != nil {
			refused = true
			if !strings.Contains(err.Error(), "read run spend") {
				t.Fatalf("Resume refusal = %v, want the failed row read", err)
			}
		}
	}
	if !refused {
		t.Fatal("Resume: no refusal on the failed row read")
	}
	if ran := book.ran(); len(ran) != 0 {
		t.Fatalf("book executions after refusal: %v, want none", ran)
	}
	if _, err := stack.stores.Checkpoints.(stores.CheckpointResumer).Peek(t.Context(), token); err != nil {
		t.Fatalf("Peek after refusal: %v, want the token still pending", err)
	}

	runs.setFail(false)
	var done bool
	for ev, err := range conv.Resume(nrrCtx(), token, Approve()) {
		if err != nil {
			t.Fatalf("second Resume: %v", err)
		}
		if _, ok := ev.(types.Done); ok {
			done = true
		}
	}
	if !done {
		t.Fatal("second Resume: no Done event")
	}
	if ran := book.ran(); len(ran) != 1 || ran[0] != "c1" {
		t.Fatalf("book executions: %v, want [c1] once", ran)
	}
}

// A recorder-only resume keeps the pinned tally: the store records spend
// but carries no by-id read, so the pinned 900 seeds the resumed drive
// and the budget aborts at 1100 on the restored tally.
func TestNativeResumeRecorderOnlyStoreRestoresSeedTally(t *testing.T) {
	runs := newRecorderOnlyRuns()
	st, events := newSeedTallyStores(runs)
	first := gohantest.NewScriptedModel(
		types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
		gohantest.ToolCall("book", map[string]string{"id": "c1"}).WithUsage(types.Usage{InputTokens: 900}),
	)
	stack, conv := tokenBudgetStack(t, first, st, events, seedTallyOpts()...)
	token := suspendToken(t, conv)
	if seed := peekRowSeed(t, stack, token); seed == nil || *seed != 900 {
		t.Fatalf("envelope row seed = %v, want the settled 900", seed)
	}

	resumed := gohantest.NewScriptedModel(
		types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
		gohantest.Text("done").WithUsage(types.Usage{InputTokens: 200}),
	)
	_, conv2 := tokenBudgetStack(t, resumed, st, events, seedTallyOpts()...)
	if got := resumeAbortValue(t, conv2, token); got != 1100 {
		t.Fatalf("resume abort value = %g, want the restored 900 plus 200", got)
	}
}

// A legacy envelope falls back to the run row: the row's settled tally
// seeds the resumed drive and the budget aborts at 1100 on it.
func TestNativeResumeLegacySeedFallsBackToRow(t *testing.T) {
	runs := rowFailRunsStore()
	st, events := newSeedTallyStores(runs)
	first := gohantest.NewScriptedModel(
		types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
		gohantest.ToolCall("book", map[string]string{"id": "c1"}).WithUsage(types.Usage{InputTokens: 900}),
	)
	stack, conv := tokenBudgetStack(t, first, st, events, seedTallyOpts()...)
	token := suspendToken(t, conv)
	if seed := peekRowSeed(t, stack, token); seed == nil || *seed != 900 {
		t.Fatalf("envelope row seed = %v, want the settled 900", seed)
	}
	stripRowSeed(t, stack, token)

	resumed := gohantest.NewScriptedModel(
		types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
		gohantest.Text("done").WithUsage(types.Usage{InputTokens: 200}),
	)
	_, conv2 := tokenBudgetStack(t, resumed, st, events, seedTallyOpts()...)
	if got := resumeAbortValue(t, conv2, token); got != 1100 {
		t.Fatalf("resume abort value = %g, want the row's 900 plus 200", got)
	}
}

// A legacy checkpoint over a recorder-backed store without a by-id read
// refuses before the token is consumed instead of silently seeding zero.
func TestNativeResumeLegacySeedRefusesRecorderOnlyStore(t *testing.T) {
	runs := newRecorderOnlyRuns()
	model := &nrrModel{}
	book := &bookTool{}
	note := &nrrNoteTool{}
	stack, conv := nrrStack(t, model, book, note, nil, runs)
	model.reset(nrrBook("c1"))

	token := suspendToken(t, conv)
	if seed := peekRowSeed(t, stack, token); seed == nil || *seed != 0 {
		t.Fatalf("envelope row seed = %v, want a captured zero", seed)
	}
	stripRowSeed(t, stack, token)

	refused := false
	for _, err := range conv.Resume(nrrCtx(), token, Approve()) {
		if err != nil {
			refused = true
			if !strings.Contains(err.Error(), "read run spend") {
				t.Fatalf("Resume refusal = %v, want the missing row read", err)
			}
		}
	}
	if !refused {
		t.Fatal("Resume: no refusal on the missing row read")
	}
	if ran := book.ran(); len(ran) != 0 {
		t.Fatalf("book executions after refusal: %v, want none", ran)
	}
	if _, err := stack.stores.Checkpoints.(stores.CheckpointResumer).Peek(t.Context(), token); err != nil {
		t.Fatalf("Peek after refusal: %v, want the token still pending", err)
	}
}

// A store with neither the spend recorder nor the by-id read keeps the
// legacy behavior: no seed is pinned, and the resumed drive starts from
// zero without a refusal.
func TestNativeResumeNoRecorderLegacyStartsEmpty(t *testing.T) {
	runs := newFenceOnlyRuns()
	model := &nrrModel{}
	book := &bookTool{}
	note := &nrrNoteTool{}
	stack, conv := nrrStack(t, model, book, note, nil, runs)
	model.reset(nrrBook("c1"))

	token := suspendToken(t, conv)
	if seed := peekRowSeed(t, stack, token); seed != nil {
		t.Fatalf("envelope row seed = %v, want none without a recorder", seed)
	}

	var done bool
	for ev, err := range conv.Resume(nrrCtx(), token, Approve()) {
		if err != nil {
			t.Fatalf("Resume: %v", err)
		}
		if _, ok := ev.(types.Done); ok {
			done = true
		}
	}
	if !done {
		t.Fatal("Resume: no Done event")
	}
	if ran := book.ran(); len(ran) != 1 || ran[0] != "c1" {
		t.Fatalf("book executions: %v, want [c1] once", ran)
	}
}

func TestApprovalEditRedaction(t *testing.T) {
	t.Run("lifecycle.approval-edit-redacted", func(t *testing.T) {
		h := newAuthHarness(t)
		token := h.token(t, 1)
		maps := stores.NewMemoryRedactionMaps()
		conv := h.conv(t, &authPolicySource{}, &authCreds{})
		c := conv.(*conversation)
		c.redactor = scenarioRedactor()
		c.redactionPolicy = scenarioPolicy()
		c.redactionMaps = maps
		spec := types.ToolSpec{Name: "book", Risk: types.RiskHigh, Effect: types.SideEffect}
		c.toolSpecs = func(name string) (types.ToolSpec, bool) {
			if name == spec.Name {
				return spec, true
			}
			return types.ToolSpec{}, false
		}

		errs := h.errors(t, conv.Resume(types.WithPrincipal(context.Background(), authOp), token, EditArgs(json.RawMessage(`{"guest":"Ada Lovelace"}`))))
		if len(errs) != 0 {
			t.Fatalf("Resume edit: unexpected error %v", errs)
		}
		cp, err := h.cps.Peek(context.Background(), token)
		if err != nil {
			t.Fatalf("Peek: %v", err)
		}
		if strings.Contains(string(cp.Data), "Ada Lovelace") {
			t.Fatalf("checkpoint data carries the raw edited entity: %s", cp.Data)
		}
		env, _, err := decodeCheckpoint(cp, h.rt, "flights")
		if err != nil {
			t.Fatalf("decode checkpoint: %v", err)
		}
		ctx := types.WithPrincipal(context.Background(), authOwner)
		redactionMap, err := maps.Get(ctx, authOwner.Tenant, "s1")
		if err != nil {
			t.Fatalf("load redaction map: %v", err)
		}
		tokens := make(map[string]string, len(redactionMap.Entries))
		for tok, entry := range redactionMap.Entries {
			tokens[entry.Value] = tok
		}
		replaced, ok := tokens["Ada Lovelace"]
		if !ok {
			t.Fatalf("redaction map = %+v, want an entry for Ada Lovelace", redactionMap)
		}
		if len(env.State.Pending) != 1 {
			t.Fatalf("pending = %+v, want the active ask", env.State.Pending)
		}
		if got := string(env.State.Pending[0].Args); strings.Contains(got, "Ada Lovelace") || !strings.Contains(got, replaced) {
			t.Fatalf("pending args = %s, want token %q", got, replaced)
		}
		if len(env.Approvals) != 1 {
			t.Fatalf("approvals = %+v, want the active ask", env.Approvals)
		}
		if got := string(env.Approvals[0].Call.Args); strings.Contains(got, "Ada Lovelace") || !strings.Contains(got, replaced) {
			t.Fatalf("approval args = %s, want token %q", got, replaced)
		}
		wantFingerprint := ToolFingerprint(spec, json.RawMessage(env.Approvals[0].Call.Args))
		if env.Approvals[0].Fingerprint != wantFingerprint {
			t.Fatalf("approval fingerprint = %q, want %q from the redacted arguments", env.Approvals[0].Fingerprint, wantFingerprint)
		}
		if strings.Contains(string(env.Approvals[0].Fingerprint), "Ada Lovelace") {
			t.Fatalf("approval fingerprint carries the raw entity: %q", env.Approvals[0].Fingerprint)
		}
	})
}
