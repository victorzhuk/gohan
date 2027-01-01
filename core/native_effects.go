package gohan

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"slices"
	"strings"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// nativeTurnConfig binds one resolved native configuration into the per-turn
// wiring the effects consume: the composed model chain around the selected
// model, the assembler with the resolved PromptSet as the single system
// insertion point, the tool registry, the governed call path through the
// resolved tool chain, the run limits and the batch scheduler strategy.
// The approval gate and the batch reservation hook stay unwired: the run's
// wiring supplies both.
func (s *Stack) nativeTurnConfig(cfg *resolvedNativeConfig) turnConfig {
	toolset := nativeToolset(cfg.tools)
	progress := &progressState{store: s.stores.Runs}
	chain := append(stackSteps(s.middleware), cfg.modelChain...)
	tc := turnConfig{
		// Supervision wraps only the provider, so the chain steps and
		// the middleware above it keep running on the caller's goroutine.
		model:              recordRunCost(withAttemptHandles(s, runModelChain(chain, endpointTerminal(s, cfg.model)))),
		assemble:           collapseBeforeProjections(cfg.profile, withProjections(cfg.contextPolicy, cfg.profile, nativeAssemble(cfg.flow, s.prompts, cfg.assemble, cfg.redactor, cfg.redactionPolicy, s.stores.RedactionMaps, newBlobAssembly(cfg.profile.Name, cfg.model, s.stores)))),
		providerGate:       providerDeclarationGate(cfg),
		compactionFallback: cfg.compactionFallback,
		compactionCount:    cfg.compactionCount,
		estimator:          cfg.estimator,
		compactor:          cfg.contextPolicy.Compactor,
		contextGuard:       cfg.contextGuard,
		compactionAppend:   compactionAppendOf(s.stores.SessionLog),
		compactionAudit:    compactionAuditOf(s.stores.Audit),
		compactionEvents:   compactionEventOf(s.stores.EventLog),
		compactionLoad:     compactionLoadOf(s.stores.SessionLog),
		maxTurns:           cfg.limits.MaxTurns,
		limits:             cfg.limits,
		nativeCfg:          cfg,
		profile:            cfg.profile,
		reasoningVisible:   cfg.profile.Caps.ReasoningVisible,
		specs:              cfg.specs,
		taintPolicy:        cfg.taintPolicy,
		redactor:           cfg.redactor,
		redactionPolicy:    cfg.redactionPolicy,
		instruction:        cloneBlocks(cfg.instruction),
		secrets:            s.secrets,
		clients:            cfg.clients,
		scheduler: runtime.SchedulerConfig{
			EffectOf:    nativeEffectOf(cfg.tools),
			Parallel:    cfg.plan.ParallelTools,
			MaxParallel: effectiveParallelTools(cfg.plan.MaxParallelTools, cfg.limits.MaxParallelTools),
		},
		tools:    progressToolSet{ToolSet: toolset, state: progress},
		exec:     governedToolExec(cfg.toolChain, toolset, specLookup(cfg.specs), cfg.clients),
		verifier: cfg.verifier,
		journal:  s.stores.Journal,

		encodeBackend:  s.encodeBackend,
		compactionMemo: &compactionMemo{},
	}
	tc.modelJournal = len(cfg.tools) == 0
	for _, t := range cfg.tools {
		if e := t.Spec().Effect; e == types.Idempotent || e == types.SideEffect {
			tc.modelJournal = true
			break
		}
	}
	return tc
}

// effectiveParallelTools tightens the strategy and stack cap by the flow's
// resolved MaxParallelTools. A plan that left the cap unset keeps the
// scheduler's sequential floor regardless of the limits, so limits can
// never widen what the strategy resolved.
func effectiveParallelTools(plan, limits int) int {
	if plan < 1 {
		return 1
	}
	if limits > 0 && limits < plan {
		return limits
	}
	return plan
}

// compactionAppendOf adapts the session log's optional compaction append
// seam to the per-turn binding; nil when the log implements none.
func compactionAppendOf(log stores.SessionLog) func(context.Context, string, int64, types.Message) (int64, error) {
	if a, ok := log.(stores.SessionCompactionAppender); ok {
		return a.AppendCompaction
	}
	return nil
}

// compactionAuditOf returns the audit log's compaction sink, or nil.
func compactionAuditOf(log stores.AuditLog) stores.CompactionAuditAppender {
	if a, ok := log.(stores.CompactionAuditAppender); ok {
		return a
	}
	return nil
}

// compactionEventOf returns the event log's compaction sink, or nil.
func compactionEventOf(log stores.EventLog) stores.CompactionEventAppender {
	if a, ok := log.(stores.CompactionEventAppender); ok {
		return a
	}
	return nil
}

// compactionLoadOf adapts the session log's load seam to the per-turn
// binding the compaction stage reloads through.
func compactionLoadOf(log stores.SessionLog) func(context.Context, string) ([]types.Message, int64, error) {
	return func(ctx context.Context, sessionID string) ([]types.Message, int64, error) {
		h, err := log.Load(ctx, sessionID)
		if err != nil {
			return nil, 0, err
		}
		return h.Messages, h.Version, nil
	}
}

// nativeRun creates one run's effect pair over the bound configuration. The
// two callbacks share the per-run scope, so a turn's pending batch crosses
// from the model effect into the batch effect the way the runtime
// alternates the phases.
func nativeRun(c turnConfig, history, input []types.Message) runtime.AgentRun {
	env := &turnEnv{c: c, msgs: slices.Clone(history)}
	if len(input) > 0 {
		env.msgs = append(env.msgs, input...)
	}
	return runtime.AgentRun{
		Input: input,
		ModelEffect: func(ctx context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
			ctx, err := env.effectCtx(ctx)
			if err != nil {
				return st, nil, runtime.Continue, err
			}
			next, events, status, merr := modelEffect(ctx, st)
			if merr == nil && next.Turn > st.Turn {
				if p := progressStateOf(c); p != nil {
					p.ensure(ctx)
					p.turn = next.Turn
					if perr := p.persist(ctx, p.turn, p.admitted); perr != nil {
						return st, nil, runtime.Continue, fmt.Errorf("record run progress: %w", perr)
					}
				}
			}
			return next, events, status, merr
		},
		BatchEffect: func(ctx context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
			ctx, err := env.effectCtx(ctx)
			if err != nil {
				return st, nil, runtime.Continue, err
			}
			return batchEffect(ctx, st)
		},
	}
}

// nativeAgentRun binds the resolved model, tools, assembler and history
// onto the turn loop nativeRun builds over the loaded history.
func nativeAgentRun(tc turnConfig, cfg *resolvedNativeConfig, hist stores.History) runtime.AgentRun {
	ag := nativeRun(tc, hist.Messages, nil)
	ag.Model = cfg.model
	ag.Tools = cfg.tools
	ag.Assemble = tc.assemble
	ag.History = hist
	return ag
}

// restoringReserve re-admits the durable admitted total on the ledger once,
// before the first batch reserves its own slots: a re-entered drive
// restores every earlier admission instead of only this batch's.
func restoringReserve(ledger *chains.LimitsState, limits types.RunLimits) func(context.Context, int) (context.Context, func(), error) {
	restored := false
	return func(ctx context.Context, n int) (context.Context, func(), error) {
		if !restored {
			restored = true
			if u, ok := admittedToolTotalFrom(ctx); ok && u > 0 {
				if _, _, err := ledger.ReserveBatch(ctx, types.RunLimits{}, u); err != nil {
					return ctx, func() {}, err
				}
			}
		}
		if n == 0 {
			return ctx, func() {}, nil
		}
		rctx, refund, err := ledger.ReserveBatch(ctx, limits, n)
		if err != nil {
			return ctx, func() {}, err
		}
		env := turnEnvFrom(rctx)
		if env == nil {
			return rctx, refund, nil
		}
		p := progressStateOf(env.c)
		if p == nil {
			return rctx, refund, nil
		}
		p.ensure(rctx)
		before := len(p.admitted)
		for i := 0; i < n && i < len(env.calls); i++ {
			id := env.calls[i].ID
			if id != "" && !slices.Contains(p.admitted, id) {
				p.admitted = append(p.admitted, id)
			}
		}
		if perr := p.persist(rctx, p.turn, p.admitted); perr != nil {
			p.admitted = p.admitted[:before]
			refund()
			return ctx, func() {}, fmt.Errorf("record admitted tools: %w", perr)
		}
		return rctx, refund, nil
	}
}

// progressState carries one run wiring's last persisted progress view:
// the turn and the admitted call ids. The store row seeds it lazily, so a
// resumed drive continues the counters a crash left behind.
type progressState struct {
	store    stores.Runs
	loaded   bool
	turn     int
	admitted []string
}

type progressCarrier interface {
	runProgressState() *progressState
}

type progressToolSet struct {
	ToolSet
	state *progressState
}

func (p progressToolSet) runProgressState() *progressState { return p.state }

func progressStateOf(c turnConfig) *progressState {
	if p, ok := c.tools.(progressCarrier); ok {
		return p.runProgressState()
	}
	return nil
}

type progressByID interface {
	ByID(ctx context.Context, runID string) (stores.Run, error)
}

type progressContextKey struct{}

// withNativeProgress attaches tc's live progress state to ctx so the
// lifecycle suspension captures the same snapshot the effects update.
func withNativeProgress(ctx context.Context, tc *turnConfig) context.Context {
	if tc == nil {
		return ctx
	}
	carrier, ok := tc.tools.(progressCarrier)
	if !ok {
		return ctx
	}
	p := carrier.runProgressState()
	if p == nil {
		return ctx
	}
	return context.WithValue(ctx, progressContextKey{}, p)
}

// progressStateFrom returns the run wiring's live progress state carried by
// ctx, or nil when the drive has none.
func progressStateFrom(ctx context.Context) *progressState {
	p, _ := ctx.Value(progressContextKey{}).(*progressState)
	return p
}

// recordedIDs copies admitted call ids for a progress record: a recorded
// empty list is non-nil, keeping it apart from an absent record.
func recordedIDs(ids []string) []string {
	out := make([]string, len(ids))
	copy(out, ids)
	return out
}

func (p *progressState) ensure(ctx context.Context) {
	if p.loaded {
		return
	}
	rf, ok := p.store.(progressByID)
	if !ok {
		return
	}
	owner, ok := types.WorkspaceOwnerFrom(ctx)
	if !ok || owner.RunID == "" {
		return
	}
	row, err := rf.ByID(ctx, owner.RunID)
	if err != nil {
		return
	}
	p.loaded = true
	p.turn = row.Turn
	p.admitted = slices.Clone(row.AdmittedCalls)
}

func (p *progressState) persist(ctx context.Context, turn int, admitted []string) error {
	if p.store == nil {
		return nil
	}
	rec, ok := p.store.(stores.RunProgressRecorder)
	if !ok {
		return nil
	}
	owner, ok := types.WorkspaceOwnerFrom(ctx)
	if !ok || owner.RunID == "" {
		return nil
	}
	if !p.loaded {
		p.ensure(ctx)
		if !p.loaded {
			// The admitted identities are unknown: an absolute progress
			// write would replace them with an empty list.
			return nil
		}
	}
	var cost float64
	var tokens int64
	if ledger, ok := chains.LimitsStateFrom(ctx); ok {
		cost = ledger.RowCost()
		tokens = ledger.RowTokens()
	}
	return rec.RecordProgress(ctx, stores.Lease{RunID: owner.RunID, Generation: owner.LeaseGeneration}, stores.RunProgress{
		Turn:          turn,
		Cost:          cost,
		Tokens:        tokens,
		AdmittedCalls: slices.Clone(admitted),
	})
}

// effectCtx installs the per-run scope the effects share. The lifecycle
// steps one effect at a time, so the lazy sink lookup never races.
func (env *turnEnv) effectCtx(ctx context.Context) (context.Context, error) {
	if env.sink == nil {
		env.sink, _ = types.SinkFrom(ctx)
	}
	base := withTurnEnv(ctx, env)
	if env.c.secrets != nil {
		base = types.WithSecrets(base, env.c.secrets)
	}
	window, err := env.taintWindow(ctx)
	if err != nil {
		return nil, err
	}
	return types.WithTaintWindow(base, window), nil
}

// taintWindow builds the taint window the batch gate reads. With a
// redactor and a detector policy configured, the window carries the
// post-redaction blocks so a call referencing a pseudonym matches; the
// returned map is discarded because redactModelRequest stays the single
// map writer. A redaction failure fails the effect instead of falling
// back to the raw window.
func (env *turnEnv) taintWindow(ctx context.Context) ([]types.Block, error) {
	raw := rawTaintWindow(env.msgs)
	if env.c.redactor == nil || len(env.c.redactionPolicy.Detectors) == 0 {
		return raw, nil
	}
	ri, _ := types.RunInfoFrom(ctx)
	blocks, _, err := env.c.redactor.Redact(types.WithRunInfo(ctx, ri), raw, env.c.redactionPolicy)
	if err != nil {
		return nil, fmt.Errorf("redact taint window: %w", err)
	}
	return blocks, nil
}

func rawTaintWindow(msgs []types.Message) []types.Block {
	var blocks []types.Block
	for _, msg := range msgs {
		blocks = append(blocks, msg.Blocks...)
	}
	return blocks
}

// recordRunCost reports the run ledger's cumulative cost after one model
// invocation. Charging steps composed inside the chain record too; the
// ledger suppresses repeat emissions at an unchanged cost.
func recordRunCost(next types.ModelFunc) types.ModelFunc {
	return func(ctx context.Context, req types.ModelRequest) (out iter.Seq2[types.ModelChunk, error]) {
		return func(yield func(types.ModelChunk, error) bool) {
			for chunk, err := range next(ctx, req) {
				if !yield(chunk, err) {
					return
				}
			}
			if st, ok := chains.LimitsStateFrom(ctx); ok {
				st.RecordCost(ctx)
			}
		}
	}
}

// runModelChain composes the chain around the model: step 0 outermost, the
// model innermost. A step panic becomes a StepError, matching the tool
// side. At a fallback step the tail after it becomes the context's
// terminal builder, so the candidates the fallback selects re-enter the
// registered steps with the selected endpoint recorded.
func runModelChain(ch chains.ModelChain, next types.ModelFunc) types.ModelFunc {
	for i := len(ch) - 1; i >= 0; i-- {
		step := ch[i]
		use := step.Use
		fallback := step.Kind == chains.KindFallback
		inner := next
		next = func(ctx context.Context, req types.ModelRequest) (out iter.Seq2[types.ModelChunk, error]) {
			defer func() {
				r := recover()
				if r == nil {
					return
				}
				var err error
				if e, isErr := r.(error); isErr {
					err = &chains.StepError{Step: step.Name, Err: e}
				} else {
					err = &chains.StepError{Step: step.Name, Err: fmt.Errorf("%v", r)}
				}
				out = func(yield func(types.ModelChunk, error) bool) {
					yield(types.ModelChunk{}, err)
				}
			}()
			if use == nil {
				return inner(ctx, req)
			}
			callCtx := ctx
			if fallback {
				callCtx = chains.WithAttemptTerminal(ctx, func(m types.Model) types.ModelFunc {
					return func(c context.Context, r types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
						return inner(chains.WithAttemptModel(c, m), r)
					}
				})
			}
			return use(inner)(callCtx, req)
		}
	}
	return next
}

// withAttemptHandles installs the run's endpoint handles — the terminal
// builder, the admission hook and the successor wrapper — in the call
// context outside the stack middleware, so the outer middleware and every
// routing step share the same handles.
func withAttemptHandles(s *Stack, next types.ModelFunc) types.ModelFunc {
	build := s.attemptTerminalBuilder()
	return func(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		runCtx := chains.WithAttemptTerminal(ctx, build)
		if s.attemptAdmission != nil {
			runCtx = chains.WithAttemptAdmission(runCtx, chains.AttemptAdmission(s.attemptAdmission))
		}
		runCtx = chains.WithAttemptSuccessor(runCtx, s.attemptSuccessorWrapper())
		return next(runCtx, req)
	}
}

// stackSteps lifts the stack middleware into outermost KindUser steps
// named model-middleware-N, with N the middleware's own index. Wiring
// only: the synthetic steps exist at composition time, never in a
// resolved chain or in Explain output. A nil entry is skipped.
func stackSteps(mw []types.ModelMiddleware) chains.ModelChain {
	steps := make(chains.ModelChain, 0, len(mw))
	for i, m := range mw {
		if m == nil {
			continue
		}
		steps = append(steps, chains.Step[types.ModelMiddleware]{
			Name: fmt.Sprintf("model-middleware-%d", i),
			Kind: chains.KindUser,
			Use:  m,
		})
	}
	return steps
}

// governedToolExec runs one call through the resolved tool chain with the
// call's original identity: the chain steps and CallTool never see a zero
// ToolUse. Each step's Applies predicate is evaluated against the call's
// resolved spec; a step that does not govern the call composes over it
// without running. A nil Applies, or an unresolved tool name, keeps the
// step in the composition.
func governedToolExec(ch chains.ToolChain, set ToolSet, lookup func(string) (types.ToolSpec, bool), clientMaps ...map[string]*http.Client) func(context.Context, types.ToolUse) (types.ToolResult, error) {
	var clients map[string]*http.Client
	if len(clientMaps) > 0 {
		clients = clientMaps[0]
	}
	return func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
		spec, haveSpec := lookup(call.Name)
		if client := clients[call.Name]; client != nil && haveSpec {
			ctx = withEgressClient(ctx, client)
		}
		next := func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			return CallTool(ctx, set, call.Name, call.Args)
		}
		for i := len(ch) - 1; i >= 0; i-- {
			step := ch[i]
			use := step.Use
			skip := use != nil && step.Applies != nil && haveSpec && !step.Applies(spec)
			inner := next
			next = func(ctx context.Context, call types.ToolUse) (res types.ToolResult, err error) {
				if skip {
					return inner(ctx, call)
				}
				defer func() {
					r := recover()
					if r == nil {
						return
					}
					if e, isErr := r.(error); isErr {
						err = &chains.StepError{Step: step.Name, Err: e}
						return
					}
					err = &chains.StepError{Step: step.Name, Err: fmt.Errorf("%v", r)}
				}()
				if use == nil {
					return inner(ctx, call)
				}
				return use(inner)(ctx, call)
			}
		}
		return next(ctx, call)
	}
}

// assemblyInput builds the request input one model invocation hands the
// assembler: the resolved instruction, profile and registered tool specs,
// the run identity from the context and the loaded history. The turn input
// stays empty: the native wiring already loaded the input into the
// history. Providers and Filter stay unset; the native path has neither
// capability.
func (env *turnEnv) assemblyInput(ctx context.Context, history []types.Message) types.AssembleInput {
	ri, _ := types.RunInfoFrom(ctx)
	return types.AssembleInput{
		Run:     ri,
		Profile: env.c.profile,
		System:  env.c.instruction,
		Tools:   env.c.specs,
		History: history,
	}
}

// errNoAssembler marks a flow whose definition declared no assembler; the
// assembly cannot build a model request without one.
var errNoAssembler = errors.New("gohan: flow has no assembler")

// nativeAssemble applies the resolved assembler and prepends the PromptSet
// block. This is the single prompt insertion point of the native path; a
// set without one model-facing string inserts nothing. A flow without an
// assembler fails the assembly instead of calling a nil function.
func nativeAssemble(
	flow string,
	ps chains.PromptSet,
	assemble func(context.Context, types.AssembleInput) (types.ModelRequest, error),
	redactor types.Redactor,
	policy types.RedactionPolicy,
	maps stores.RedactionMaps,
	blobs blobAssembly,
) func(context.Context, types.AssembleInput) (types.ModelRequest, error) {
	return func(ctx context.Context, in types.AssembleInput) (types.ModelRequest, error) {
		if assemble == nil {
			return types.ModelRequest{}, fmt.Errorf("%w: %q", errNoAssembler, flow)
		}
		req, err := assemble(ctx, in)
		if err != nil {
			return types.ModelRequest{}, err
		}
		if req, err = blobs.resolve(ctx, req); err != nil {
			return types.ModelRequest{}, err
		}
		if redactor != nil && len(policy.Detectors) > 0 {
			req, err = redactModelRequest(ctx, req, in.Run, redactor, policy, maps)
			if err != nil {
				return types.ModelRequest{}, err
			}
		}
		return insertPrompts(req, ps), nil
	}
}

// insertPrompts applies the resolved PromptSet to an assembled request:
// the operator turns are projected and the prompt block is prepended to
// the system blocks. This is the single prompt insertion point of the
// native path, shared with the preview; a set without one model-facing
// string inserts nothing.
func insertPrompts(req types.ModelRequest, ps chains.PromptSet) types.ModelRequest {
	req.Messages = ProjectOperatorTurns(req.Messages, ps.OperatorTurn)
	if block, ok := promptBlock(ps); ok {
		req.System = append([]types.Block{block}, req.System...)
	}
	return req
}

// historyVersionKey carries the assembled history's store version through
// the assembly context, so the projection stage can hand Project an honest
// History identity without a store handle.
type historyVersionKey struct{}

func withHistoryVersion(ctx context.Context, v int64) context.Context {
	return context.WithValue(ctx, historyVersionKey{}, v)
}

func historyVersionFrom(ctx context.Context) int64 {
	v, _ := ctx.Value(historyVersionKey{}).(int64)
	return v
}

// collapseBeforeProjections applies the persisted compaction view before the
// declared projections. The collapse runs even when the projection list is
// empty: the persisted block is already in history, so hiding needs no
// store handle and no declared projection.
func collapseBeforeProjections(
	profile types.ModelProfile,
	next func(context.Context, types.AssembleInput) (types.ModelRequest, error),
) func(context.Context, types.AssembleInput) (types.ModelRequest, error) {
	return func(ctx context.Context, in types.AssembleInput) (types.ModelRequest, error) {
		target := in.Profile.Name
		if target == "" {
			// A caller that assembles without naming its endpoint — the
			// foreign backend runtime does — assembles for this flow's own
			// endpoint, so the resolved profile is the target.
			target = profile.Name
		}
		in.History = collapseCompactionHistory(in.History, target)
		return next(ctx, in)
	}
}

// collapseCompactionHistory renders the persisted compaction view of the
// loaded log. It selects the newest Compaction block by append position,
// removes that block from its original message, drops every superseded
// Compaction block and every message the selected block covers, and inserts
// exactly one message carrying the selected summary at the head. A log with
// no Compaction block returns the messages unchanged.
func collapseCompactionHistory(messages []types.Message, target string) []types.Message {
	selected := -1
	var current types.Compaction
	for i, msg := range messages {
		for _, b := range msg.Blocks {
			if c, ok := b.(types.Compaction); ok {
				selected = i
				current = c
			}
		}
	}
	if selected < 0 {
		return messages
	}
	if !opaqueCompactionKept(current, target) {
		// The selected opaque block is bound to another endpoint: drop
		// every compaction block, render no summary and leave the covered
		// messages visible, so the request re-fits through the declared
		// projections and the policy compactor.
		out := make([]types.Message, 0, len(messages))
		for _, msg := range messages {
			if blocks, changed := dropCompactionBlocks(msg); changed {
				if len(blocks) == 0 {
					continue
				}
				msg.Blocks = blocks
			}
			out = append(out, msg)
		}
		return out
	}
	covers := int(current.CoversUpTo)
	if covers > len(messages) {
		covers = len(messages)
	}
	if covers < 0 {
		covers = 0
	}
	out := make([]types.Message, 0, len(messages)-covers+1)
	out = append(out, types.Message{Role: types.RoleSystem, Blocks: current.Summary})
	for i, msg := range messages {
		if i < covers {
			continue
		}
		if blocks, changed := dropCompactionBlocks(msg); changed {
			if len(blocks) == 0 {
				continue
			}
			msg.Blocks = blocks
		}
		out = append(out, msg)
	}
	return out
}

// dropCompactionBlocks removes every Compaction block from one message and
// keeps the message's other blocks and its metadata in place. It reports
// whether the message carried a Compaction block at all.
func dropCompactionBlocks(msg types.Message) ([]types.Block, bool) {
	kept := make([]types.Block, 0, len(msg.Blocks))
	dropped := false
	for _, b := range msg.Blocks {
		if _, ok := b.(types.Compaction); ok {
			dropped = true
			continue
		}
		kept = append(kept, b)
	}
	if !dropped {
		return nil, false
	}
	return kept, true
}

// withProjections applies the resolved policy's projections in declared
// order over a copy of the loaded history before the caller assembler runs.
// An empty projection list keeps the plain path with zero extra work; a
// projection error fails the assembly before any model call.
func withProjections(
	policy stores.ContextPolicy,
	profile types.ModelProfile,
	next func(context.Context, types.AssembleInput) (types.ModelRequest, error),
) func(context.Context, types.AssembleInput) (types.ModelRequest, error) {
	if len(policy.Projections) == 0 {
		return next
	}
	return func(ctx context.Context, in types.AssembleInput) (types.ModelRequest, error) {
		h := stores.History{Messages: slices.Clone(in.History), Version: historyVersionFrom(ctx)}
		for _, p := range policy.Projections {
			ph, err := p.Project(ctx, h, profile)
			if err != nil {
				return types.ModelRequest{}, fmt.Errorf("project history: %w", err)
			}
			h = ph
		}
		in.History = h.Messages
		return next(ctx, in)
	}
}

// ProjectOperatorTurns projects every operator-origin turn with a
// preceding system marker carrying the operator-turn prompt. The
// projection is idempotent: a turn already preceded by its marker passes
// through untouched, so a request that crosses two projections keeps
// exactly one marker per operator turn. An empty marker disables the
// projection.
func ProjectOperatorTurns(messages []types.Message, marker string) []types.Message {
	if marker == "" {
		return messages
	}
	out := make([]types.Message, 0, len(messages)+4)
	for i, msg := range messages {
		if !hasOperatorBlock(msg.Blocks) {
			out = append(out, msg)
			continue
		}
		if i > 0 && isOperatorFence(messages[i-1], marker) {
			out = append(out, msg)
			continue
		}
		out = append(out, operatorFence(marker), msg)
	}
	return out
}

func hasOperatorBlock(blocks []types.Block) bool {
	for _, b := range blocks {
		if b.BlockOrigin().Kind == types.OriginOperator {
			return true
		}
	}
	return false
}

func isOperatorFence(msg types.Message, marker string) bool {
	for _, b := range msg.Blocks {
		if txt, ok := b.(types.Text); ok && txt.BlockOrigin().Kind == types.OriginSystem && txt.Text == marker {
			return true
		}
	}
	return false
}

func operatorFence(marker string) types.Message {
	return types.Message{
		Role: types.RoleUser,
		Blocks: []types.Block{types.Text{
			BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginSystem}},
			Text:      marker,
		}},
	}
}

func redactModelRequest(ctx context.Context, req types.ModelRequest, run types.RunInfo, redactor types.Redactor, policy types.RedactionPolicy, maps stores.RedactionMaps) (types.ModelRequest, error) {
	ctx = types.WithRunInfo(ctx, run)
	blocks := append([]types.Block(nil), req.System...)
	for _, msg := range req.Messages {
		blocks = append(blocks, msg.Blocks...)
	}
	redacted, m, err := redactor.Redact(ctx, blocks, policy)
	if err != nil {
		return types.ModelRequest{}, fmt.Errorf("redact model request: %w", err)
	}
	systemCount := len(req.System)
	req.System = append([]types.Block(nil), redacted[:systemCount]...)
	offset := systemCount
	req.Messages = append([]types.Message(nil), req.Messages...)
	for i := range req.Messages {
		count := len(req.Messages[i].Blocks)
		req.Messages[i].Blocks = append([]types.Block(nil), redacted[offset:offset+count]...)
		offset += count
	}
	old, err := loadRedactionMap(ctx, run, maps)
	if err != nil {
		return types.ModelRequest{}, err
	}
	if len(old.Entries) > 0 {
		if m.Entries == nil {
			m.Entries = make(map[string]types.Entity, len(old.Entries))
		}
		for token, entity := range old.Entries {
			m.Entries[token] = entity
		}
	}
	if err := maps.Put(ctx, run.Principal.Tenant, run.SessionID, m); err != nil {
		return types.ModelRequest{}, fmt.Errorf("store redaction map: %w", err)
	}
	return req, nil
}

func loadRedactionMap(ctx context.Context, run types.RunInfo, maps stores.RedactionMaps) (types.RedactionMap, error) {
	if maps == nil {
		return types.RedactionMap{}, fmt.Errorf("redaction map store missing")
	}
	m, err := maps.Get(ctx, run.Principal.Tenant, run.SessionID)
	if errors.Is(err, stores.ErrRedactionMapNotFound) {
		return types.RedactionMap{Tenant: run.Principal.Tenant, Session: run.SessionID}, nil
	}
	if err != nil {
		return types.RedactionMap{}, fmt.Errorf("load redaction map: %w", err)
	}
	return m, nil
}

// promptBlock renders the model-facing PromptSet strings as one system
// block. Version names the set for hashing, not the model, and stays out.
func promptBlock(ps chains.PromptSet) (types.Text, bool) {
	facing := []string{
		ps.FenceOpen,
		ps.FenceClose,
		ps.DataNotInstructions,
		ps.OutcomeUnknown,
		ps.ReadBackHint,
		ps.OutputRefHint,
		ps.RepairInstruction,
		ps.NotesPreamble,
		ps.OperatorTurn,
	}
	parts := make([]string, 0, len(facing))
	for _, s := range facing {
		if s != "" {
			parts = append(parts, s)
		}
	}
	if len(parts) == 0 {
		return types.Text{}, false
	}
	return types.Text{
		BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginSystem}},
		Text:      strings.Join(parts, "\n"),
	}, true
}

func nativeToolset(tools []types.Tool) ToolSetFunc {
	return func(name string) (types.Tool, bool) {
		for _, t := range tools {
			if t.Spec().Name == name {
				return t, true
			}
		}
		return nil, false
	}
}

// nativeEffectOf resolves a call's effect from the registered tools. An
// unknown name resolves to the zero effect, so the scheduler keeps it
// sequential.
func nativeEffectOf(tools []types.Tool) func(types.ToolUse) types.Effect {
	effects := make(map[string]types.Effect, len(tools))
	for _, t := range tools {
		effects[t.Spec().Name] = t.Spec().Effect
	}
	return func(call types.ToolUse) types.Effect {
		return effects[call.Name]
	}
}
