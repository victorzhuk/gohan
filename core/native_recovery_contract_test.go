package gohan

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"iter"
	"slices"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// staleClock gives a runs store a clock the test advances past the lease
// TTL, so a seeded run goes stale on demand.
func staleClock() (func() time.Time, func()) {
	now := time.Unix(0, 0)
	tick := func() time.Time { return now }
	return tick, func() { now = now.Add(2 * stores.LeaseTTL) }
}

func seedNativeHistory(t *testing.T, log stores.SessionLog, sessionID string, msgs ...types.Message) int64 {
	t.Helper()
	ver := int64(0)
	for _, m := range msgs {
		v, err := log.Append(nrrCtx(), sessionID, ver, m)
		if err != nil {
			t.Fatalf("seed history: %v", err)
		}
		ver = v
	}
	return ver
}

func assistantCalls(calls ...types.ToolUse) types.Message {
	msg := types.Message{Role: types.RoleAssistant}
	for _, c := range calls {
		msg.Blocks = append(msg.Blocks, c)
	}
	return msg
}

func resultMsg(results ...types.ToolResult) types.Message {
	msg := types.Message{Role: types.RoleUser}
	for _, r := range results {
		msg.Blocks = append(msg.Blocks, r)
	}
	return msg
}

func countBlocks(t *testing.T, log stores.SessionLog, sessionID string, match func(types.Block) bool) int {
	t.Helper()
	h, err := log.Load(nrrCtx(), sessionID)
	if err != nil {
		t.Fatalf("load history: %v", err)
	}
	n := 0
	for _, m := range h.Messages {
		for _, b := range m.Blocks {
			if match(b) {
				n++
			}
		}
	}
	return n
}

func noteResult(id string) types.ToolResult {
	return types.ToolResult{ID: id, Content: []types.Block{types.Text{Text: "noted " + id}}, Outcome: types.Succeeded}
}

func runState(t *testing.T, runs stores.Runs, runID string) stores.RunState {
	t.Helper()
	rf, ok := runs.(runFinder)
	if !ok {
		t.Fatal("runs store has no by-id reader")
	}
	r, err := rf.ByID(context.Background(), runID)
	if err != nil {
		t.Fatalf("run by id: %v", err)
	}
	return r.State
}

// A stale Running native run re-enters from the durable history: a call
// whose result is already recorded never re-executes, an unresolved call
// runs exactly once, and the re-drive finishes without a phase decode
// failure.
func TestNativeRecoverRunningRun(t *testing.T) {
	model := &nrrModel{}
	book := &bookTool{}
	note := &nrrNoteTool{}
	tick, expire := staleClock()
	runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(tick))
	stack, _ := nrrStack(t, model, book, note, nil, runs, WithRecoveryRuntime("chat", runtime.NewNative()))
	log := stack.stores.SessionLog
	runCtx := types.WithRunInfo(nrrCtx(), types.RunInfo{RunID: "r1"})
	ver := seedNativeHistory(t, log, "s1",
		nlUser("go"),
		stampRuntimeRun(runCtx, assistantCalls(nrrNote("n0"))),
		stampRuntimeRun(runCtx, resultMsg(noteResult("n0"))),
		stampRuntimeRun(runCtx, assistantCalls(nrrNote("n1"))),
	)
	model.reset()
	if _, err := runs.Start(nrrCtx(), stores.Run{SessionID: "s1", RunID: "r1", Flow: "chat", State: stores.Running, Turn: 1, Seq: ver}, stores.LeaseTTL); err != nil {
		t.Fatal(err)
	}
	expire()

	if err := stack.Recover(nrrCtx(), 10); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if ran := note.ran(); len(ran) != 1 || ran[0] != "n1" {
		t.Fatalf("executed = %v, want only the unresolved n1", ran)
	}
	if n := countBlocks(t, log, "s1", func(b types.Block) bool {
		tr, ok := b.(types.ToolResult)
		return ok && tr.ID == "n0"
	}); n != 1 {
		t.Fatalf("n0 results = %d, want the recorded one only", n)
	}
	if n := countBlocks(t, log, "s1", func(b types.Block) bool {
		tr, ok := b.(types.ToolResult)
		return ok && tr.ID == "n1"
	}); n != 1 {
		t.Fatalf("n1 results = %d, want exactly one", n)
	}
	if model.calls != 1 {
		t.Fatalf("model calls = %d, want 1", model.calls)
	}
	if st := runState(t, runs, "r1"); st != stores.Finished {
		t.Fatalf("run state = %v, want Finished", st)
	}
	if ran := book.ran(); len(ran) != 0 {
		t.Fatalf("side effect executed: %v", ran)
	}
}

// A durable turn whose calls all carry recorded results re-enters the
// model phase: no second assistant message, no duplicated results, one
// model call finishes the run.
func TestNativeRecoverSettledBatchStartsModelPhase(t *testing.T) {
	model := &nrrModel{}
	note := &nrrNoteTool{}
	tick, expire := staleClock()
	runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(tick))
	stack, _ := nrrStack(t, model, &bookTool{}, note, nil, runs, WithRecoveryRuntime("chat", runtime.NewNative()))
	log := stack.stores.SessionLog
	runCtx := types.WithRunInfo(nrrCtx(), types.RunInfo{RunID: "r1"})
	ver := seedNativeHistory(t, log, "s1",
		nlUser("go"),
		stampRuntimeRun(runCtx, assistantCalls(nrrNote("n0"), nrrNote("n1"))),
		stampRuntimeRun(runCtx, resultMsg(noteResult("n0"), noteResult("n1"))),
	)
	model.reset()
	if _, err := runs.Start(nrrCtx(), stores.Run{SessionID: "s1", RunID: "r1", Flow: "chat", State: stores.Running, Turn: 1, Seq: ver}, stores.LeaseTTL); err != nil {
		t.Fatal(err)
	}
	expire()

	if err := stack.Recover(nrrCtx(), 10); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if model.calls != 1 {
		t.Fatalf("model calls = %d, want 1", model.calls)
	}
	if ran := note.ran(); len(ran) != 0 {
		t.Fatalf("settled calls re-executed: %v", ran)
	}
	if n := countBlocks(t, log, "s1", func(b types.Block) bool {
		_, ok := b.(types.ToolUse)
		return ok
	}); n != 2 {
		t.Fatalf("tool-use blocks = %d, want the original two", n)
	}
	for _, id := range []string{"n0", "n1"} {
		if n := countBlocks(t, log, "s1", func(b types.Block) bool {
			tr, ok := b.(types.ToolResult)
			return ok && tr.ID == id
		}); n != 1 {
			t.Fatalf("%s results = %d, want 1", id, n)
		}
	}
	if st := runState(t, runs, "r1"); st != stores.Finished {
		t.Fatalf("run state = %v, want Finished", st)
	}
}

// An uncommitted read-only turn may repeat its effects, but the persisted
// turn appears once: one assistant message, one result per call.
func TestNativeRecoverReadOnlyUncommittedTurn(t *testing.T) {
	model := &nrrModel{}
	note := &nrrNoteTool{}
	tick, expire := staleClock()
	runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(tick))
	stack, _ := nrrStack(t, model, &bookTool{}, note, nil, runs, WithRecoveryRuntime("chat", runtime.NewNative()))
	log := stack.stores.SessionLog
	ver := seedNativeHistory(t, log, "s1", nlUser("go"))
	model.reset(nrrNote("n1"))
	if _, err := runs.Start(nrrCtx(), stores.Run{SessionID: "s1", RunID: "r1", Flow: "chat", State: stores.Running, Turn: 0, Seq: ver}, stores.LeaseTTL); err != nil {
		t.Fatal(err)
	}
	expire()

	if err := stack.Recover(nrrCtx(), 10); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if ran := note.ran(); len(ran) != 1 || ran[0] != "n1" {
		t.Fatalf("executed = %v, want [n1]", ran)
	}
	if n := countBlocks(t, log, "s1", func(b types.Block) bool {
		tr, ok := b.(types.ToolResult)
		return ok && tr.ID == "n1"
	}); n != 1 {
		t.Fatalf("n1 results = %d, want exactly one", n)
	}
	if st := runState(t, runs, "r1"); st != stores.Finished {
		t.Fatalf("run state = %v, want Finished", st)
	}
}

// rejectNthRunResultLog rejects a durable current-run tool-result append
// after skip earlier result appends and advances the run clock there, the
// deterministic shape of a pod dying inside a later batch.
type rejectNthRunResultLog struct {
	*stores.MemorySessionLog
	skip   int
	seen   int
	expire func()
}

func (l *rejectNthRunResultLog) Append(ctx context.Context, sessionID string, expectedVersion int64, msgs ...types.Message) (int64, error) {
	info, active := types.RunInfoFrom(ctx)
	if active && info.RunID != "" && containsToolResult(msgs) {
		l.seen++
		if l.seen == l.skip+1 {
			l.expire()
			return 0, errInjectedResultAppend
		}
	}
	return l.MemorySessionLog.Append(ctx, sessionID, expectedVersion, msgs...)
}

// A resumed run that already appended its first batch result and then
// announced a later batch before crashing recovers that later batch from
// the durable history: recovery keeps the recorded turn, executes the
// unresolved call, and stops at the turn limit without a fresh model turn.
func TestNativeRecoverLaterBatchAfterSettledResume(t *testing.T) {
	tick, expire := staleClock()
	runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(tick))
	log := &rejectNthRunResultLog{
		MemorySessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
		skip:             1,
		expire:           expire,
	}
	cpOpts := []stores.MemoryCheckpointOption{
		stores.WithMemoryCheckpointClock(time.Now),
		stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
		stores.WithMemoryCheckpointRuns(runs),
	}
	model := &nrrModel{}
	model.reset(nrrBook("c1"), nrrNote("c2"))
	book := &bookTool{}
	note := &nrrNoteTool{}
	limits := nativeConvLimits(10)
	limits.MaxTurns = 2
	stack, err := testBuild(
		WithStores(stores.Stores{
			SessionLog:  log,
			Runs:        runs,
			Checkpoints: stores.NewMemoryCheckpoints(cpOpts...),
		}),
		WithModels(model),
		WithNativeAgent(NativeSpec{
			Request: FlowRequest{Name: "chat"},
			Profile: "native",
			Tools:   []types.Tool{book, idempotentNoteTool{nrrNoteTool: note}},
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
			},
		}),
		WithLimits("chat", limits),
		WithRecoveryRuntime("chat", runtime.NewNative()),
	)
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
	var resumeErr error
	for _, err := range conv.Resume(nrrCtx(), token, Approve()) {
		if err != nil {
			resumeErr = err
		}
	}
	if !errors.Is(resumeErr, errInjectedResultAppend) {
		t.Fatalf("Resume err = %v, want the injected later-batch append failure", resumeErr)
	}
	if ran := note.ran(); !slices.Equal(ran, []string{"c2"}) {
		t.Fatalf("note executions after crash = %v, want the live c2 invocation", ran)
	}
	row, err := runs.ByID(nrrCtx(), "r1")
	if err != nil {
		stale, serr := runs.Stale(nrrCtx(), stores.LeaseTTL, 10)
		if serr != nil || len(stale) != 1 {
			t.Fatalf("stale runs = %+v err %v, want the one crashed run", stale, serr)
		}
		row = stale[0]
	}
	if row.State != stores.Resuming {
		t.Fatalf("crashed run state = %v, want stale Resuming", row.State)
	}
	if err := stack.Recover(nrrCtx(), 10); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if model.calls != 2 {
		t.Fatalf("model calls = %d, want 2: recovery replayed the later batch, not a new model turn", model.calls)
	}
	if ran := note.ran(); !slices.Equal(ran, []string{"c2", "c2"}) {
		t.Fatalf("note executions after recovery = %v, want the live and replayed idempotent c2", ran)
	}
	if n := countBlocks(t, log, "s1", func(b types.Block) bool {
		tr, ok := b.(types.ToolResult)
		return ok && tr.ID == "c2"
	}); n != 1 {
		t.Fatalf("c2 results = %d, want exactly one durable result", n)
	}
	hist, err := log.Load(nrrCtx(), "s1")
	if err != nil {
		t.Fatalf("load history: %v", err)
	}
	announcements := 0
	for _, msg := range hist.Messages {
		if msg.Role != types.RoleAssistant {
			continue
		}
		for _, blk := range msg.Blocks {
			if cu, ok := blk.(types.ToolUse); ok && cu.ID == "c2" {
				announcements++
			}
		}
	}
	if announcements != 1 {
		t.Fatalf("c2 durable tool-use announcements = %d, want exactly one", announcements)
	}
	row, err = runs.ByID(nrrCtx(), row.RunID)
	if err != nil {
		t.Fatalf("recovered row: %v", err)
	}
	if row.State != stores.Finished {
		t.Fatalf("recovered run state = %v, want Finished", row.State)
	}
	if row.Turn != 2 {
		t.Fatalf("recovered turn = %d, want the durable turn 2", row.Turn)
	}
}

// progressModel reports token usage on its tool-use response so the live
// run charges a spend the progress record must carry.
type progressModel struct {
	*nrrModel
	usage  types.Usage
	starts []progressStart
}

type progressStart struct {
	cost   float64
	tokens int64
}

func (m *progressModel) Profile() types.ModelProfile {
	return types.ModelProfile{
		Name:    "native",
		Caps:    types.Caps{Tools: true},
		Pricing: types.Pricing{Input: 1, Output: 1},
	}
}

func (m *progressModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		if ledger, ok := chains.LimitsStateFrom(ctx); ok {
			m.starts = append(m.starts, progressStart{cost: ledger.Cost(), tokens: ledger.Tokens()})
			ledger.Charge(m.usage, types.Pricing{Input: 1, Output: 1})
		}
		for chunk, err := range m.nrrModel.Generate(ctx, req) {
			if err != nil {
				yield(chunk, err)
				return
			}
			if chunk.Finish == types.FinishToolUse {
				u := m.usage
				if !yield(types.ModelChunk{Usage: &u}, nil) {
					return
				}
			}
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

// expireTool advances the store clock past the lease TTL from inside the
// batch, leaving the row stale and Running after the terminal write fails.
type expireTool struct {
	expire func()
	runID  string
}

func (e *expireTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "note", Effect: types.ReadOnly}
}

func (e *expireTool) Call(ctx context.Context, _ jsontext.Value) (types.ToolResult, error) {
	if owner, ok := types.WorkspaceOwnerFrom(ctx); ok {
		e.runID = owner.RunID
	}
	e.expire()
	return types.ToolResult{Content: []types.Block{types.Text{Text: "noted"}}, Outcome: types.Succeeded}, nil
}

// A recovered run resumes with the turn count, spend and admitted call
// ids its row recorded live: a drive entered at MaxTurns ends at the
// boundary instead of restarting the model budget, and a drive with slack
// turns starts its ledger from the durable spend before charging again.
func TestNativeMaxTurnsSurvivesRecovery(t *testing.T) {
	t.Run("limits.recovery-keeps-live-progress", func(t *testing.T) {
		liveRun := func(t *testing.T, maxTurns int) (*Stack, *stores.MemoryRuns, *progressModel, *expireTool, stores.Run) {
			t.Helper()
			tick, expire := staleClock()
			runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(tick))
			model := &progressModel{nrrModel: &nrrModel{}, usage: types.Usage{InputTokens: 10, OutputTokens: 5}}
			model.reset(nrrNote("n1"))
			note := &expireTool{expire: expire}
			limits := nativeConvLimits(50)
			limits.MaxTurns = maxTurns
			cpOpts := []stores.MemoryCheckpointOption{
				stores.WithMemoryCheckpointClock(time.Now),
				stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
				stores.WithMemoryCheckpointRuns(runs),
			}
			stack, err := testBuild(
				WithStores(stores.Stores{
					SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
					Runs:        runs,
					Checkpoints: stores.NewMemoryCheckpoints(cpOpts...),
				}),
				WithModels(model),
				WithNativeAgent(NativeSpec{
					Request: FlowRequest{Name: "chat"},
					Profile: "native",
					Tools:   []types.Tool{note},
					Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
						return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
					},
				}),
				WithRecoveryRuntime("chat", runtime.NewNative()),
				WithLimits("chat", limits),
			)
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
			for _, err := range conv.Send(nrrCtx(), "s1", nlUser("go")) {
				_ = err
			}
			if note.runID == "" {
				t.Fatal("tool ran without a workspace owner")
			}
			row, err := runs.ByID(nrrCtx(), note.runID)
			if err != nil {
				t.Fatalf("live row: %v", err)
			}
			if row.State != stores.Running {
				t.Fatalf("live state = %v, want stale Running after the failed terminal write", row.State)
			}
			if row.Turn != 1 || row.Cost <= 0 || row.Tokens <= 0 || !slices.Equal(row.AdmittedCalls, []string{"n1"}) {
				t.Fatalf("live progress = %+v, want turn 1, spend and admitted n1", row)
			}
			return stack, runs, model, note, row
		}

		t.Run("max turns", func(t *testing.T) {
			stack, runs, model, note, _ := liveRun(t, 1)
			model.reset()
			if err := stack.Recover(nrrCtx(), 10); err != nil {
				t.Fatalf("recover: %v", err)
			}
			if model.calls != 0 {
				t.Fatalf("model calls = %d, want the restored turn to stop the budget", model.calls)
			}
			row, err := runs.ByID(nrrCtx(), note.runID)
			if err != nil {
				t.Fatalf("recovered row: %v", err)
			}
			if row.State != stores.Finished {
				t.Fatalf("run state = %v, want Finished", row.State)
			}
			if row.Turn != 1 || row.Cost <= 0 || row.Tokens <= 0 || !slices.Equal(row.AdmittedCalls, []string{"n1"}) {
				t.Fatalf("recovered progress = %+v, want preserved turn, spend and admitted n1", row)
			}
		})

		t.Run("slack turns", func(t *testing.T) {
			stack, runs, model, note, live := liveRun(t, 2)
			model.reset()
			model.starts = nil
			if err := stack.Recover(nrrCtx(), 10); err != nil {
				t.Fatalf("recover: %v", err)
			}
			if model.calls != 1 {
				t.Fatalf("model calls = %d, want one recovered turn", model.calls)
			}
			if len(model.starts) != 1 {
				t.Fatalf("ledger starts = %v, want one recovered turn", model.starts)
			}
			if start := model.starts[0]; start.cost != live.Cost || start.tokens != live.Tokens {
				t.Fatalf("recovered ledger start = %+v, want durable spend cost=%v tokens=%d", start, live.Cost, live.Tokens)
			}
			row, err := runs.ByID(nrrCtx(), note.runID)
			if err != nil {
				t.Fatalf("recovered row: %v", err)
			}
			if row.State != stores.Finished {
				t.Fatalf("run state = %v, want Finished", row.State)
			}
			if row.Turn != 2 || row.Cost <= live.Cost || row.Tokens <= live.Tokens || !slices.Equal(row.AdmittedCalls, []string{"n1"}) {
				t.Fatalf("recovered progress = %+v, want next turn, added spend and admitted n1", row)
			}
		})
	})
}

// A stale run whose row carries no admitted progress still executes the
// one pending call inside MaxToolCalls, because history alone does not
// prove an unresolved call was admitted.
func TestNativeRecoveryNilAdmittedProgress(t *testing.T) {
	t.Run("unsettled call reserves one slot and finishes", func(t *testing.T) {
		tick, expire := staleClock()
		runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(tick))
		model := &nrrModel{}
		note := &nrrNoteTool{}
		stack, _ := nrrStack(t, model, &bookTool{}, note, nil, runs,
			WithRecoveryRuntime("chat", runtime.NewNative()),
			WithLimits("chat", nativeConvLimits(1)),
		)
		log := stack.stores.SessionLog
		runCtx := types.WithRunInfo(nrrCtx(), types.RunInfo{RunID: "r1"})
		ver := seedNativeHistory(t, log, "s1",
			nlUser("go"),
			stampRuntimeRun(runCtx, assistantCalls(nrrNote("n1"))),
		)
		model.reset()
		if _, err := runs.Start(nrrCtx(), stores.Run{SessionID: "s1", RunID: "r1", Flow: "chat", State: stores.Running, Turn: 1, Seq: ver}, stores.LeaseTTL); err != nil {
			t.Fatal(err)
		}
		expire()

		if err := stack.Recover(nrrCtx(), 10); err != nil {
			t.Fatalf("recover: %v", err)
		}
		if ran := note.ran(); !slices.Equal(ran, []string{"n1"}) {
			t.Fatalf("executed = %v, want the single pending n1", ran)
		}
		if model.calls != 0 {
			t.Fatalf("model calls = %d, want no model turn past the tool limit", model.calls)
		}
		if st := runState(t, runs, "r1"); st != stores.Finished {
			t.Fatalf("run state = %v, want Finished", st)
		}
	})
	t.Run("settled prior call keeps its slot", func(t *testing.T) {
		tick, expire := staleClock()
		runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(tick))
		model := &nrrModel{}
		note := &nrrNoteTool{}
		stack, _ := nrrStack(t, model, &bookTool{}, note, nil, runs,
			WithRecoveryRuntime("chat", runtime.NewNative()),
			WithLimits("chat", nativeConvLimits(2)),
		)
		log := stack.stores.SessionLog
		runCtx := types.WithRunInfo(nrrCtx(), types.RunInfo{RunID: "r1"})
		ver := seedNativeHistory(t, log, "s1",
			nlUser("go"),
			stampRuntimeRun(runCtx, assistantCalls(nrrNote("n0"))),
			stampRuntimeRun(runCtx, resultMsg(noteResult("n0"))),
			stampRuntimeRun(runCtx, assistantCalls(nrrNote("n1"))),
		)
		model.reset()
		if _, err := runs.Start(nrrCtx(), stores.Run{SessionID: "s1", RunID: "r1", Flow: "chat", State: stores.Running, Turn: 1, Seq: ver}, stores.LeaseTTL); err != nil {
			t.Fatal(err)
		}
		expire()

		if err := stack.Recover(nrrCtx(), 10); err != nil {
			t.Fatalf("recover: %v", err)
		}
		if ran := note.ran(); !slices.Equal(ran, []string{"n1"}) {
			t.Fatalf("executed = %v, want only the unresolved n1", ran)
		}
		if model.calls != 0 {
			t.Fatalf("model calls = %d, want no model turn past the tight tool limit", model.calls)
		}
		for _, id := range []string{"n0", "n1"} {
			if n := countBlocks(t, log, "s1", func(b types.Block) bool {
				tr, ok := b.(types.ToolResult)
				return ok && tr.ID == id
			}); n != 1 {
				t.Fatalf("%s results = %d, want exactly one", id, n)
			}
		}
		row, err := runs.ByID(nrrCtx(), "r1")
		if err != nil {
			t.Fatalf("run row: %v", err)
		}
		if row.State != stores.Finished {
			t.Fatalf("run state = %v, want Finished", row.State)
		}
		if !slices.Equal(row.AdmittedCalls, []string{"n0", "n1"}) {
			t.Fatalf("admitted calls = %v, want the prior settlement and the pending call", row.AdmittedCalls)
		}
	})
	t.Run("legacy unmarked batch is not replayed", func(t *testing.T) {
		tick, expire := staleClock()
		runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(tick))
		model := &nrrModel{}
		note := &nrrNoteTool{}
		stack, _ := nrrStack(t, model, &bookTool{}, note, nil, runs,
			WithRecoveryRuntime("chat", runtime.NewNative()),
		)
		log := stack.stores.SessionLog
		ver := seedNativeHistory(t, log, "s1",
			nlUser("go"),
			assistantCalls(nrrNote("n1")),
		)
		model.reset()
		if _, err := runs.Start(nrrCtx(), stores.Run{SessionID: "s1", RunID: "r1", Flow: "chat", State: stores.Running, Turn: 1, Seq: ver}, stores.LeaseTTL); err != nil {
			t.Fatal(err)
		}
		expire()

		if err := stack.Recover(nrrCtx(), 10); err != nil {
			t.Fatalf("recover: %v", err)
		}
		if ran := note.ran(); len(ran) != 0 {
			t.Fatalf("executed = %v, want no replayed unmarked call", ran)
		}
		if model.calls != 1 {
			t.Fatalf("model calls = %d, want one recovered model turn", model.calls)
		}
		if st := runState(t, runs, "r1"); st != stores.Finished {
			t.Fatalf("run state = %v, want Finished", st)
		}
	})
}

// With no checkpoint and no stored session owner, recovery fails closed:
// the reaper's principal and credentials never drive, nothing executes,
// and the run closes Failed with an explicit error.
func TestRecoveryAuthorityMissingOwnerFailsClosed(t *testing.T) {
	model := &nrrModel{}
	book := &bookTool{}
	note := &nrrNoteTool{}
	creds := &recordingCreds{}
	tick, expire := staleClock()
	runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(tick))
	stack, _ := nrrStack(t, model, book, note, nil, runs,
		WithRecoveryRuntime("chat", runtime.NewNative()), WithCredentialSource(creds))
	// No session row: s1 has no owner and no checkpoint survived.
	if _, err := runs.Start(nrrCtx(), stores.Run{SessionID: "s1", RunID: "r1", Flow: "chat", State: stores.Running, Turn: 1, Seq: 0}, stores.LeaseTTL); err != nil {
		t.Fatal(err)
	}
	expire()

	err := stack.Recover(nrrCtx(), 10)
	if err == nil || !errors.Is(err, types.ErrSessionForbidden) {
		t.Fatalf("recover error = %v, want the stored-authority failure", err)
	}
	if got := creds.principals(); len(got) != 0 {
		t.Fatalf("credential source saw %v, want nothing", got)
	}
	if model.calls != 0 || len(note.ran()) != 0 || len(book.ran()) != 0 {
		t.Fatal("recovery executed work without stored authority")
	}
	if st := runState(t, runs, "r1"); st != stores.Failed {
		t.Fatalf("run state = %v, want Failed", st)
	}
}

// A consumed checkpoint re-drives as the checkpoint's originator, not as
// the reaper's principal.
func TestNativeRecoveryPreservesCheckpointOriginator(t *testing.T) {
	f := newRecoverFixture(t, "agent")
	creds := &recordingCreds{}
	st, err := testBuild(
		WithStores(stores.Stores{SessionLog: f.log, Runs: f.runs, Checkpoints: f.cps, Journal: f.jnl}),
		WithRecoveryRuntime("agent", f.rt),
		WithCredentialSource(creds),
	)
	if err != nil {
		t.Fatal(err)
	}
	f.seedHistory(t, 1)
	_, lease := f.seedRunLease(t, stores.Run{SessionID: "s1", RunID: "r1", Flow: "agent", State: stores.Running, Turn: 1, Seq: 1})
	tokCtx := types.WithRunInfo(f.reaperCtx(), types.RunInfo{RunID: "r1"})
	token, err := f.cps.Put(WithPrincipal(tokCtx, types.Principal{Subject: "u1", Tenant: "t1"}), stores.Checkpoint{
		RunID:      "r1",
		SessionID:  "s1",
		Originator: types.Principal{Subject: "u1", Tenant: "t1"},
		Data:       mustJSON(t, runtime.State{Turn: 1, HistoryVersion: 1}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.runs.Suspend(f.reaperCtx(), lease, token); err != nil {
		t.Fatal(err)
	}
	if _, err := f.cps.Consume(f.reaperCtx(), token, stores.ResumeInput{}); err != nil {
		t.Fatal(err)
	}
	f.expire()

	if err := st.Recover(f.reaperCtx(), 10); err != nil {
		t.Fatalf("recover: %v", err)
	}
	want := types.Principal{Tenant: "t1", Subject: "u1"}
	got := creds.principals()
	if len(got) != 1 || got[0].Tenant != want.Tenant || got[0].Subject != want.Subject {
		t.Fatalf("credential source saw %v, want the originator %v", got, want)
	}
	infos := f.rt.infos()
	if len(infos) != 1 || infos[0].Principal.Tenant != want.Tenant || infos[0].Principal.Subject != want.Subject {
		t.Fatalf("run principal = %+v, want the originator %v", infos, want)
	}
}
